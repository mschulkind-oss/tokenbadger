package spend

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type fileMeta struct{ Dev, Inode, Size, Mtime, Ctime int64 }

func metadataOf(st os.FileInfo) fileMeta {
	m := fileMeta{Size: st.Size(), Mtime: st.ModTime().UnixNano()}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		m.Dev = int64(s.Dev)
		m.Inode = int64(s.Ino)
		m.Ctime = statChangeTime(s)
	}
	return m
}

type source struct {
	Path, Agent, Workspace string
	ReadPath               string `json:",omitempty"`
	Aliases                []string
	Meta                   fileMeta
	Header                 map[string]any
	Cursor                 int64
	Checkpoint             string
	Stale                  bool
	IngestionReadError     bool `json:",omitempty"`
	IncompleteTail         bool
	EvidenceVersion        int
	Discarding             bool
	DiscardOffset          int64
}
type dirEntry struct {
	Name         string
	Dir, Symlink bool
}
type directory struct {
	Meta    fileMeta
	Entries []dirEntry
}
type discovery struct {
	AuthorizedScope  UsageQuery
	UnsafePaths      []string
	MetadataSources  []source
	MetadataWarnings []Diagnostic
	Sources          []source
	SourceRoots      []string
	Repositories     []string
	Warnings         []Diagnostic
	PathMaps         map[string]string
}

func expand(s string) string {
	if s == "~" {
		h, _ := os.UserHomeDir()
		s = h
	} else if strings.HasPrefix(s, "~/") {
		h, _ := os.UserHomeDir()
		s = filepath.Join(h, strings.TrimPrefix(s, "~/"))
	}
	a, _ := filepath.Abs(s)
	return filepath.Clean(a)
}
func canonical(s string) string {
	s = expand(s)
	p, err := filepath.EvalSymlinks(s)
	if err == nil {
		return p
	}
	return s
}
func within(path string, roots []string) bool {
	for _, r := range roots {
		if path == r || strings.HasPrefix(path, strings.TrimRight(r, "/")+"/") {
			return true
		}
	}
	return false
}
func (e *Engine) discover(ctx context.Context, tx sqlRunner, cfg SourceConfig, stats *ScanStats) (discovery, error) {
	if err := e.validateStateScope(cfg); err != nil {
		return discovery{}, err
	}
	d := discovery{Warnings: []Diagnostic{}, PathMaps: cfg.PathMaps}
	if cfg.DiscoveryIncomplete {
		d.Warnings = append(d.Warnings, Diagnostic{Code: "discovery-incomplete"})
	}
	// Retained cache size must not determine the cost of starting a batch.
	// Only directories reached by authorized traversal are loaded below.
	cache := map[string]directory{}
	var err error
	var last int64
	_ = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='resync'").Scan(&last)
	resync := time.Now().Unix()-last >= 60
	// Cache keys include walk policy; membership is durable across fresh processes.
	var traverse func(string, []string, map[string]bool, map[string]bool, func(string, []dirEntry)) error
	traverse = func(path string, approved []string, prune map[string]bool, seen map[string]bool, visit func(string, []dirEntry)) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		resolved := canonical(path)
		if !within(resolved, approved) {
			d.UnsafePaths = append(d.UnsafePaths, expand(path))
			d.Warnings = append(d.Warnings, Diagnostic{Code: "symlink-outside-root", Path: path})
			return nil
		}
		st, err := os.Stat(path)
		stats.DiscoveryDirsChecked++
		if err != nil || !st.IsDir() {
			code := "unreadable-directory"
			if os.IsNotExist(err) {
				code = "missing-root"
			}
			d.Warnings = append(d.Warnings, Diagnostic{Code: code, Path: path})
			return nil
		}
		meta := metadataOf(st)
		id := fmt.Sprintf("%d:%d", meta.Dev, meta.Inode)
		if seen[id] {
			return nil
		}
		seen[id] = true
		dir, ok := cache[resolved]
		if !ok {
			var raw string
			lookupErr := tx.QueryRowContext(ctx, "SELECT state FROM directories WHERE path=?", resolved).Scan(&raw)
			if lookupErr == nil {
				if err := json.Unmarshal([]byte(raw), &dir); err != nil {
					return err
				}
				cache[resolved], ok = dir, true
			} else if !errors.Is(lookupErr, sql.ErrNoRows) {
				return lookupErr
			}
		}
		if !ok || dir.Meta != meta || resync {
			entries, err := os.ReadDir(path)
			stats.DiscoveryDirsRead++
			if err != nil {
				d.Warnings = append(d.Warnings, Diagnostic{Code: "unreadable-directory", Path: path})
				return nil
			}
			dir = directory{Meta: meta, Entries: []dirEntry{}}
			for _, ent := range entries {
				dir.Entries = append(dir.Entries, dirEntry{ent.Name(), ent.IsDir(), ent.Type()&os.ModeSymlink != 0})
			}
			cache[resolved] = dir
			if _, err = tx.ExecContext(ctx, "INSERT INTO directories(path,state) VALUES(?,?) ON CONFLICT(path) DO UPDATE SET state=excluded.state", resolved, encode(dir)); err != nil {
				return err
			}
		}
		visit(path, dir.Entries)
		for _, ent := range dir.Entries {
			if prune[ent.Name] {
				continue
			}
			child := filepath.Join(path, ent.Name)
			isDir := ent.Dir
			if ent.Symlink {
				target := canonical(child)
				if !within(target, approved) {
					d.UnsafePaths = append(d.UnsafePaths, expand(child))
					d.Warnings = append(d.Warnings, Diagnostic{Code: "symlink-outside-root", Path: child})
					continue
				}
				if st, err := os.Stat(child); err == nil {
					isDir = st.IsDir()
				}
			}
			if isDir {
				if err = traverse(child, approved, prune, seen, visit); err != nil {
					return err
				}
			}
		}
		return nil
	}
	metadataTraverse := func(path string, approved []string, prune map[string]bool, visit func(string, []dirEntry)) error {
		start := len(d.Warnings)
		err := traverse(path, approved, prune, map[string]bool{}, visit)
		for _, w := range d.Warnings[start:] {
			d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unreadable-source", Path: w.Path})
		}
		d.Warnings = d.Warnings[:start]
		return err
	}
	roots := []string{}
	for _, r := range cfg.WorkspaceRoots {
		roots = append(roots, canonical(r))
	}
	repos := map[string]bool{}
	prune := map[string]bool{}
	for _, s := range []string{".git", ".yolo", "node_modules", "__pycache__", ".cache", ".forks", ".pnpm-store", ".venv", ".wharf", ".direnv", "site-packages", "dist-packages"} {
		prune[s] = true
	}
	seen := map[string]bool{}
	scope := encode(cfg.WorkspaceRoots)
	if e.repositoryScope == scope && time.Now().Before(e.repositoryUntil) {
		d.Repositories = append([]string(nil), e.repositories...)
		d.Warnings = append(d.Warnings, e.repositoryWarnings...)
	} else {
		startWarnings := len(d.Warnings)
		for _, root := range cfg.WorkspaceRoots {
			// Explicit workspaces authorize their own retained harness history,
			// even without Git. Nested Git repositories remain discoverable too.
			repos[canonical(root)] = true
			if err = traverse(expand(root), roots, prune, seen, func(base string, entries []dirEntry) {
				for _, ent := range entries {
					if ent.Name == ".git" {
						repos[canonical(base)] = true
					}
				}
			}); err != nil {
				return d, err
			}
		}
		for r := range repos {
			d.Repositories = append(d.Repositories, r)
		}
		sort.Strings(d.Repositories)
		e.repositoryScope = scope
		e.repositoryUntil = time.Now().Add(30 * time.Second)
		e.repositories = append([]string(nil), d.Repositories...)
		e.repositoryWarnings = append([]Diagnostic(nil), d.Warnings[startWarnings:]...)
	}
	type candidate struct{ agent, root, workspace string }
	cs := []candidate{}
	native := cfg.NativeRoots
	if cfg.NativeDefaults {
		h, _ := os.UserHomeDir()
		native = map[string][]string{"pi": {filepath.Join(h, ".pi/agent/sessions")}}
		if _, explicit := cfg.NativeRoots["claude"]; !explicit {
			claudeRoot, rootErr := DefaultClaudeProjectsRoot()
			if rootErr != nil {
				return d, rootErr
			}
			native["claude"] = []string{claudeRoot}
		}
		for agent, roots := range cfg.NativeRoots {
			native[agent] = roots
		}

	}
	d.AuthorizedScope = UsageQuery{ScopeRestricted: true, WorkspaceRoots: cfg.WorkspaceRoots, NativeRoots: native}
	agents := []string{}
	for a := range native {
		agents = append(agents, a)
	}
	sort.Strings(agents)
	approved := []string{}
	for _, a := range agents {
		if a != "claude" && a != "pi" {
			return d, fmt.Errorf("unsupported history agent: %s", a)
		}
		for _, r := range native[a] {
			cs = append(cs, candidate{a, expand(r), ""})
			approved = append(approved, canonical(r))
		}
	}
	for _, repo := range d.Repositories {
		for _, a := range []string{"claude", "pi"} {
			suffix := "claude/projects"
			if a == "pi" {
				suffix = "pi/agent/sessions"
			}
			r := filepath.Join(repo, ".yolo/home", suffix)
			if _, err := os.Stat(r); err != nil {
				continue
			}
			if !within(canonical(r), append([]string{repo}, approved...)) {
				d.UnsafePaths = append(d.UnsafePaths, expand(r))
				d.Warnings = append(d.Warnings, Diagnostic{Code: "symlink-outside-root", Path: r})
				continue
			}
			cs = append(cs, candidate{a, r, repo})
		}
	}
	for _, c := range cs {
		d.SourceRoots = append(d.SourceRoots, canonical(c.root))
		approved = append(approved, canonical(c.root))
	}
	physical := map[string]*source{}
	metadataPhysical := map[string]*source{}
	for _, c := range cs {
		seen = map[string]bool{}
		if err = traverse(c.root, approved, map[string]bool{".git": true, "node_modules": true, "__pycache__": true, ".bedrock-spend": true, ".cloud-usage": true}, seen, func(base string, entries []dirEntry) {
			for _, ent := range entries {
				if ent.Dir || !strings.HasSuffix(ent.Name, ".jsonl") {
					continue
				}
				p := filepath.Join(base, ent.Name)
				st, err := os.Stat(p)
				stats.FilesStatted++
				if err != nil || !st.Mode().IsRegular() {
					d.Warnings = append(d.Warnings, Diagnostic{Code: "unreadable-source", Path: p})
					continue
				}
				target := canonical(p)
				if !within(target, approved) {
					d.UnsafePaths = append(d.UnsafePaths, expand(p))
					d.Warnings = append(d.Warnings, Diagnostic{Code: "symlink-outside-root", Path: p})
					continue
				}
				m := metadataOf(st)
				id := fmt.Sprintf("%d:%d", m.Dev, m.Inode)
				if s, ok := physical[id]; ok {
					s.Aliases = append(s.Aliases, expand(p))
					if s.Agent != c.agent {
						d.Warnings = append(d.Warnings, Diagnostic{Code: "agent-alias-conflict", Path: p})
					}
					if c.workspace != "" && s.Workspace == "" {
						s.Path = target
						s.Workspace = c.workspace
					} else if c.workspace != "" && s.Workspace != c.workspace {
						d.Warnings = append(d.Warnings, Diagnostic{Code: "workspace-alias-conflict", Path: p})
					}
				} else {
					physical[id] = &source{Path: target, Agent: c.agent, Workspace: c.workspace, Aliases: []string{expand(p)}, Meta: m}
				}
			}
		}); err != nil {
			return d, err
		}

		if c.agent == "claude" {
			for _, namespace := range []string{".bedrock-spend", ".cloud-usage"} {
				metadataAgent := "claude-metadata"
				if namespace == ".cloud-usage" {
					metadataAgent = "cloud-usage-metadata"
				}
				reserved := filepath.Join(c.root, namespace)
				// Absence is normal. Directory membership uses the same durable cache and
				// resync policy, but only the direct v1 journal files are parsed.
				if _, statErr := os.Stat(reserved); statErr == nil {
					reservedPrune := map[string]bool{}
					if err = metadataTraverse(reserved, approved, reservedPrune, func(base string, entries []dirEntry) {
						if base != reserved {
							return
						}
						for _, ent := range entries {
							reservedPrune[ent.Name] = true
							if ent.Name != "claude-v1" && !(namespace == ".cloud-usage" && ent.Name == "claude-v2") {
								d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unsupported-version", Path: filepath.Join(base, ent.Name)})
							}
						}
					}); err != nil {
						return d, err
					}
					versions := []string{"claude-v1"}
					if namespace == ".cloud-usage" {
						versions = append(versions, "claude-v2")
					}
					for _, version := range versions {
						versionAgent := metadataAgent
						if version == "claude-v2" {
							versionAgent = "cloud-usage-v2"
						}
						v1 := filepath.Join(reserved, version)
						if _, statErr = os.Stat(v1); statErr == nil {
							v1Prune := map[string]bool{}
							if err = metadataTraverse(v1, approved, v1Prune, func(base string, entries []dirEntry) {
								if base != v1 {
									return
								}
								for _, ent := range entries {
									v1Prune[ent.Name] = true
									if ent.Dir || !strings.HasSuffix(ent.Name, ".jsonl") {
										continue
									}
									p := filepath.Join(base, ent.Name)
									st, statErr := os.Stat(p)
									if stats.ClaudeMetadataScan == nil {
										stats.ClaudeMetadataScan = &ClaudeMetadataScan{}
									}
									stats.ClaudeMetadataScan.FilesStatted++
									if !within(canonical(p), approved) {
										d.UnsafePaths = append(d.UnsafePaths, expand(p))
									}
									if statErr != nil || !st.Mode().IsRegular() || !within(canonical(p), approved) {
										d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unreadable-source", Path: p})
										continue
									}
									m := metadataOf(st)
									id := fmt.Sprintf("%d:%d", m.Dev, m.Inode)
									if s, ok := metadataPhysical[id]; ok {
										s.Aliases = append(s.Aliases, expand(p))
										// Physical workspace copies grant authority independently
										// of which authorized native path was encountered first.
										if s.Workspace == "" && c.workspace != "" {
											s.Workspace = c.workspace
										}
									} else {
										metadataPhysical[id] = &source{Path: canonical(p), Agent: versionAgent, Workspace: c.workspace, Aliases: []string{expand(p)}, Meta: m}
									}
								}
							}); err != nil {
								return d, err
							}
						} else if !os.IsNotExist(statErr) {
							d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unreadable-source", Path: v1})
						}
					}
				} else if !os.IsNotExist(statErr) {
					d.MetadataWarnings = append(d.MetadataWarnings, Diagnostic{Code: "claude-metadata-unreadable-source", Path: reserved})
				}
			}
		}
	}
	for _, s := range physical {
		d.Sources = append(d.Sources, *s)
	}
	for _, s := range metadataPhysical {
		d.MetadataSources = append(d.MetadataSources, *s)
	}
	sort.Slice(d.MetadataSources, func(i, j int) bool { return d.MetadataSources[i].Path < d.MetadataSources[j].Path })
	sort.Slice(d.Sources, func(i, j int) bool { return d.Sources[i].Path < d.Sources[j].Path })
	if len(d.Sources) == 0 {
		d.Warnings = append(d.Warnings, Diagnostic{Code: "no-history-sources", Path: "(discovery)"})
	}
	if resync {
		_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('resync',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", time.Now().Unix())
	}
	return d, err
}
func projectFor(cwd, workspace string, repos []string, maps map[string]string) (*string, *string) {
	mapped := cwd
	if workspace != "" && (cwd == "" || within(cwd, []string{"/workspace"})) {
		mapped = workspace + strings.TrimPrefix(cwd, "/workspace")
	}
	explicit := ""
	ks := []string{}
	for k := range maps {
		ks = append(ks, k)
	}
	sort.Slice(ks, func(i, j int) bool {
		if len(ks[i]) == len(ks[j]) {
			return ks[i] < ks[j]
		}
		return len(ks[i]) > len(ks[j])
	})
	for _, old := range ks {
		if mapped != "" && within(mapped, []string{old}) {
			trimmedOld := strings.TrimRight(old, "/")
			trimmedNew := strings.TrimRight(maps[old], "/")
			mapped = trimmedNew + strings.TrimPrefix(mapped, trimmedOld)
			explicit = expand(maps[old])
			break
		}
	}
	if mapped == "" {
		return nil, nil
	}
	mapped = expand(mapped)
	project := ""
	for _, r := range repos {
		if within(mapped, []string{r}) && len(r) > len(project) {
			project = r
		}
	}
	if project == "" {
		project = explicit
	}
	if project == "" {
		project = workspace
	}
	if project == "" {
		project = mapped
	}
	return ptr(project), ptr(mapped)
}
