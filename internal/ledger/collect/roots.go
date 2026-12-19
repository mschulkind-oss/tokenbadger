package collect

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// HistoryRoots lists design §4.1's roots for the registered workspaces and native roots.
func HistoryRoots(workspaces []string, native map[string][]string) []Root {
	return HistoryRootsWithConfig(workspaces, native, config.CollectorConfig{})
}

// HistoryRootsWithConfig lists history roots for workspaces and native roots,
// expanding configured ExtraSubHomes across native host $HOME / discovered home
// roots and resolving workspace home-rel paths via configured HomePathResolvers.
func HistoryRootsWithConfig(workspaces []string, native map[string][]string, cfg config.CollectorConfig) []Root {
	var out []Root
	// A jail home is W/.yolo/home, a setup's W/.yolo/setups/<setup>/home, or the
	// home all of a workspace's setups share, W/.yolo/unified-home, which keeps the
	// harness directories under their dotted names.
	jail := []struct {
		h       event.Harness
		tail    string
		unified string
		layout  string
	}{
		{event.Claude, filepath.Join("home", "claude", "projects"), filepath.Join("unified-home", ".claude", "projects"), ""},
		{event.Pi, filepath.Join("home", "pi", "agent", "sessions"), filepath.Join("unified-home", ".pi", "agent", "sessions"), ""},
		{event.Pi, filepath.Join("home", "pi", "agent", "work-control"), filepath.Join("unified-home", ".pi", "agent", "work-control"), LayoutWorkControl},
		{event.Antigravity, filepath.Join("home", "gemini", "antigravity-cli", "brain"), filepath.Join("unified-home", ".gemini", "antigravity-cli", "brain"), ""},
		{event.Antigravity, filepath.Join("home", "gemini", "antigravity", "brain"), filepath.Join("unified-home", ".gemini", "antigravity", "brain"), ""},
	}
	var validSubs []string
	for _, rawSub := range cfg.ExtraSubHomes {
		if s := strings.TrimSpace(rawSub); s != "" && !filepath.IsAbs(s) && !strings.HasPrefix(s, "..") {
			validSubs = append(validSubs, s)
		}
	}

	for _, w := range workspaces {
		if w == "" {
			continue
		}
		for _, j := range jail {
			out = append(out, Root{Path: filepath.Join(w, ".yolo", j.tail), Harness: j.h, Workspace: w, Base: w, Layout: j.layout})
			out = append(out, Root{Path: filepath.Join(w, ".yolo", j.unified), Harness: j.h, Workspace: w, Base: w, Layout: j.layout})
			pattern := filepath.Join(escapeGlob(w), ".yolo", "setups", "*", escapeGlob(j.tail))
			matches, _ := filepath.Glob(pattern)
			sort.Strings(matches)
			for _, m := range matches {
				out = append(out, Root{Path: m, Harness: j.h, Workspace: w, Base: w, Layout: j.layout})
			}
		}
		for _, sub := range validSubs {
			for _, homeDir := range []string{
				filepath.Join(w, ".yolo", "unified-home"),
				filepath.Join(w, ".yolo", "home"),
			} {
				p := filepath.Join(homeDir, filepath.FromSlash(sub))
				out = append(out, subHomeCollectRoots(p, sub, w, w)...)
			}
		}
	}

	if len(validSubs) > 0 {
		if userHome, err := os.UserHomeDir(); err == nil && userHome != "" {
			for _, sub := range validSubs {
				p := filepath.Join(userHome, filepath.FromSlash(sub))
				out = append(out, subHomeCollectRoots(p, sub, "", p)...)
			}
		}
	}

	if len(cfg.HomePathResolvers) > 0 && len(workspaces) > 0 {
		homeRels := []string{
			".claude/projects",
			".pi/agent/sessions",
			".pi/agent/work-control",
			".gemini/antigravity-cli/brain",
			".gemini/antigravity/brain",
		}
		homeRels = append(homeRels, validSubs...)
		for _, r := range config.ResolveHomePaths(context.Background(), cfg.HomePathResolvers, workspaces, homeRels) {
			out = append(out, subHomeCollectRoots(r.HostPath, r.HomeRel, r.Workspace, r.HostPath)...)
		}
	}

	for _, h := range []event.Harness{event.Claude, event.Pi, event.Antigravity} {
		for _, p := range native[string(h)] {
			if p == "" {
				continue
			}
			out = append(out, Root{Path: p, Harness: h, Base: p})
		}
	}
	return out
}

func subHomeCollectRoots(basePath, subHome, workspace, baseDir string) []Root {
	norm := strings.TrimSuffix(filepath.ToSlash(filepath.Clean(subHome)), "/")
	switch {
	case strings.HasSuffix(norm, "/antigravity-cli/brain"), norm == "antigravity-cli/brain",
		strings.HasSuffix(norm, "/antigravity/brain"), norm == "antigravity/brain":
		return []Root{{Path: basePath, Harness: event.Antigravity, Workspace: workspace, Base: baseDir}}
	case strings.HasSuffix(norm, "/antigravity-cli"), norm == "antigravity-cli",
		strings.HasSuffix(norm, "/antigravity"), norm == "antigravity":
		return []Root{{Path: filepath.Join(basePath, "brain"), Harness: event.Antigravity, Workspace: workspace, Base: baseDir}}
	case strings.HasSuffix(norm, "/.gemini"), norm == ".gemini",
		strings.HasSuffix(norm, "/gemini"), norm == "gemini":
		return []Root{
			{Path: filepath.Join(basePath, "antigravity-cli", "brain"), Harness: event.Antigravity, Workspace: workspace, Base: baseDir},
			{Path: filepath.Join(basePath, "antigravity", "brain"), Harness: event.Antigravity, Workspace: workspace, Base: baseDir},
		}
	case strings.HasSuffix(norm, "/.claude/projects"), norm == ".claude/projects",
		strings.HasSuffix(norm, "/claude/projects"), norm == "claude/projects":
		return []Root{{Path: basePath, Harness: event.Claude, Workspace: workspace, Base: baseDir}}
	case strings.HasSuffix(norm, "/.claude"), norm == ".claude",
		strings.HasSuffix(norm, "/claude"), norm == "claude":
		return []Root{{Path: filepath.Join(basePath, "projects"), Harness: event.Claude, Workspace: workspace, Base: baseDir}}
	case strings.HasSuffix(norm, "/.pi/agent/sessions"), norm == ".pi/agent/sessions",
		strings.HasSuffix(norm, "/pi/agent/sessions"), norm == "pi/agent/sessions":
		return []Root{{Path: basePath, Harness: event.Pi, Workspace: workspace, Base: baseDir}}
	case strings.HasSuffix(norm, "/.pi/agent/work-control"), norm == ".pi/agent/work-control",
		strings.HasSuffix(norm, "/pi/agent/work-control"), norm == "pi/agent/work-control":
		return []Root{{Path: basePath, Harness: event.Pi, Workspace: workspace, Base: baseDir, Layout: LayoutWorkControl}}
	case strings.HasSuffix(norm, "/.pi"), norm == ".pi",
		strings.HasSuffix(norm, "/pi"), norm == "pi":
		return []Root{
			{Path: filepath.Join(basePath, "agent", "sessions"), Harness: event.Pi, Workspace: workspace, Base: baseDir},
			{Path: filepath.Join(basePath, "agent", "work-control"), Harness: event.Pi, Workspace: workspace, Base: baseDir, Layout: LayoutWorkControl},
		}
	default:
		return []Root{
			{Path: filepath.Join(basePath, ".claude", "projects"), Harness: event.Claude, Workspace: workspace, Base: baseDir},
			{Path: filepath.Join(basePath, ".pi", "agent", "sessions"), Harness: event.Pi, Workspace: workspace, Base: baseDir},
			{Path: filepath.Join(basePath, ".pi", "agent", "work-control"), Harness: event.Pi, Workspace: workspace, Base: baseDir, Layout: LayoutWorkControl},
			{Path: filepath.Join(basePath, ".gemini", "antigravity-cli", "brain"), Harness: event.Antigravity, Workspace: workspace, Base: baseDir},
			{Path: filepath.Join(basePath, ".gemini", "antigravity", "brain"), Harness: event.Antigravity, Workspace: workspace, Base: baseDir},
		}
	}
}

func escapeGlob(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)
	return r.Replace(p)
}

// canonical resolves symlinks and returns an absolute clean path.
func canonical(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

// within reports whether path equals base or lies under it; both must be clean.
func within(path, base string) bool {
	if path == base {
		return true
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// activeRoot is a root whose canonical path passed the containment check.
type activeRoot struct {
	Root
	canon string // canonical root path, walked and watched
	base  string // canonical base
}

// resolveRoots keeps the roots whose canonical path stays inside their canonical base.
// It also returns the paths of the roots that are present but were not kept: a
// symlink whose target is missing or lies outside the base. Such a root has not
// been deleted, so the files tracked under it are unreadable, not gone.
func resolveRoots(roots []Root) ([]activeRoot, map[string]bool) {
	var out []activeRoot
	unresolved := map[string]bool{}
	seen := map[string]int{}
	for _, r := range roots {
		if r.Path == "" || r.Base == "" {
			continue
		}
		base, err := canonical(r.Base)
		if err != nil {
			continue
		}
		canon, err := canonical(r.Path)
		if err != nil || !within(canon, base) {
			if _, lerr := os.Lstat(r.Path); lerr == nil {
				unresolved[r.Path] = true
			}
			continue
		}
		key := string(r.Harness) + "\x00" + r.Layout + "\x00" + canon
		ar := activeRoot{Root: r, canon: canon, base: base}
		if i, ok := seen[key]; ok {
			if out[i].Workspace == "" && r.Workspace != "" {
				out[i] = ar
			}
			continue
		}
		seen[key] = len(out)
		out = append(out, ar)
	}
	return out, unresolved
}
