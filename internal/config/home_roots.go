package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Home describes a single agent-home or workspace-home directory to scan.
type Home struct {
	Issue           string `json:"-"`
	Path            string `json:"-"`
	Repo            string `json:"repo"`
	Label           string `json:"label"`
	Explicit        bool   `json:"-"`
	WorkspaceScoped bool   `json:"-"`
}

// HomesFromRoots expands each existing collector root into concrete agent
// homes. A root may hold agent-configuration homes ($HOME/.claude), workspace
// homes (.yolo/home, .yolo/unified-home, and .pi), yolo setup homes
// (.yolo/setups/<name>/home), host yolo-jail agent homes
// (.local/share/yolo-jail/agents/<agent>/home/<instance>), a dotfiles repo
// (.dotfiles), and code/projects/workspaces repo trees whose .yolo/home,
// .yolo/unified-home, .pi, setup homes, and declared worktrees are scanned.
// Derived homes that are absent are skipped; only the roots themselves are
// reported as missing (by DefaultHomes) when they do not exist.
func HomesFromRoots(roots []string) []Home {
	return HomesFromRootsWithConfig(roots, CollectorConfig{})
}

type homeCandidateBase struct {
	path            string
	repo            string
	label           string
	workspaceScoped bool
}

// HomesFromRootsWithConfig expands collector roots using configured
// ExtraSubHomes and HomePathResolvers in addition to the standard layouts.
func HomesFromRootsWithConfig(roots []string, cfg CollectorConfig) []Home {
	userHome, _ := os.UserHomeDir()
	homes := []Home{}
	var bases []homeCandidateBase
	var workspaces []string
	wsRepo := map[string]string{}

	addWS := func(ws, repo string) {
		clean := filepath.Clean(ws)
		if _, ok := wsRepo[clean]; !ok {
			wsRepo[clean] = repo
			workspaces = append(workspaces, clean)
		}
	}

	for _, root := range roots {
		hs, bs, wss := rootHomes(root, userHome)
		homes = append(homes, hs...)
		bases = append(bases, bs...)
		for _, w := range wss {
			addWS(w.path, w.repo)
		}
	}

	var validSubs []string
	for _, rawSub := range cfg.ExtraSubHomes {
		if validateRelativeSubHome(rawSub) == nil {
			validSubs = append(validSubs, strings.TrimSpace(rawSub))
		}
	}
	if len(validSubs) > 0 {
		for _, b := range bases {
			for _, sub := range validSubs {
				p := filepath.Join(b.path, filepath.FromSlash(sub))
				if isRealDir(p) {
					homes = append(homes, Home{
						Path:            p,
						Repo:            b.repo,
						Label:           b.label + "/sub/" + sub,
						WorkspaceScoped: b.workspaceScoped,
					})
				}
			}
		}
	}

	if len(cfg.HomePathResolvers) > 0 && len(workspaces) > 0 {
		homeRels := []string{
			".claude",
			".codex",
			".pi",
			".gemini",
			".copilot",
			".opencode",
			".local/share/muse/sessions",
		}
		homeRels = append(homeRels, validSubs...)
		resolved := ResolveHomePaths(context.Background(), cfg.HomePathResolvers, workspaces, homeRels)
		for _, r := range resolved {
			if !isRealDir(r.HostPath) {
				continue
			}
			repo := "LOCAL"
			label := "resolved"
			wsScoped := false
			if r.Workspace != "" {
				wsScoped = true
				cleanWS := filepath.Clean(r.Workspace)
				if known, ok := wsRepo[cleanWS]; ok && known != "" {
					repo = known
					label = known
				} else {
					repo = filepath.Base(cleanWS)
					label = repo
				}
			}
			homes = append(homes, Home{
				Path:            r.HostPath,
				Repo:            repo,
				Label:           label + "/resolved/" + r.HomeRel,
				WorkspaceScoped: wsScoped,
			})
		}
	}

	return dedupHomes(homes)
}

func dedupHomes(homes []Home) []Home {
	seen := make(map[string]int, len(homes))
	out := make([]Home, 0, len(homes))
	for _, h := range homes {
		if h.Issue != "" || h.Path == "" {
			out = append(out, h)
			continue
		}
		canon := canonicalHostPath(h.Path)
		if idx, ok := seen[canon]; ok {
			if !out[idx].WorkspaceScoped && h.WorkspaceScoped {
				out[idx] = h
			}
			continue
		}
		seen[canon] = len(out)
		out = append(out, h)
	}
	return out
}

// rootHomes expands one existing root. Agent-configuration dotdirs are labelled
// host/<agent> unless the root is the process user's own home, which is local.
func rootHomes(root, userHome string) ([]Home, []homeCandidateBase, []homeCandidateBase) {
	label := filepath.Base(root)
	repo, role := "LOCAL", "local"
	if filepath.Clean(root) != filepath.Clean(userHome) {
		repo, role = "HOST", "host"
	}
	homes := []Home{}
	bases := []homeCandidateBase{{path: root, repo: repo, label: label}}
	workspaces := []homeCandidateBase{{path: root, repo: repo, label: label}}
	for _, name := range []string{"claude", "codex", "pi", "gemini", "copilot", "opencode"} {
		p := filepath.Join(root, "."+name)
		if isRealDir(p) {
			homes = append(homes, Home{Path: p, Repo: repo, Label: role + "/" + name})
		}
	}
	if p := filepath.Join(root, ".yolo", "home"); isRealDir(p) {
		homes = append(homes, Home{Path: p, Repo: "LOCAL", Label: label + "-home"})
		bases = append(bases, homeCandidateBase{path: p, repo: "LOCAL", label: label + "-home"})
	}
	if p := filepath.Join(root, ".yolo", "unified-home"); isRealDir(p) {
		homes = append(homes, Home{Path: p, Repo: "LOCAL", Label: label + "-unified-home"})
		bases = append(bases, homeCandidateBase{path: p, repo: "LOCAL", label: label + "-unified-home"})
	}
	if p := filepath.Join(root, ".dotfiles"); isRealDir(p) {
		bases = append(bases, homeCandidateBase{path: p, repo: "DOTFILES", label: "dotfiles"})
	}
	if p := filepath.Join(root, ".dotfiles", ".yolo", "home"); isRealDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles"})
		bases = append(bases, homeCandidateBase{path: p, repo: "DOTFILES", label: "dotfiles"})
	}
	if p := filepath.Join(root, ".dotfiles", ".yolo", "unified-home"); isRealDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles-unified"})
		bases = append(bases, homeCandidateBase{path: p, repo: "DOTFILES", label: "dotfiles-unified"})
	}
	if p := filepath.Join(root, ".dotfiles", ".pi"); isRealDir(p) {
		homes = append(homes, Home{Path: p, Repo: "DOTFILES", Label: "dotfiles/repo-pi"})
	}
	// yolo setup homes: .yolo/setups/<name>/home and
	// .dotfiles/.yolo/setups/<name>/home. The Muse Code client keeps its
	// sessions under these homes, and yolo binds its own agent homes there,
	// so they are scanned like any other home.
	for _, h := range setupHomes(filepath.Join(root, ".yolo", "setups"), "LOCAL", label) {
		homes = append(homes, h)
		bases = append(bases, homeCandidateBase{path: h.Path, repo: h.Repo, label: h.Label})
	}
	for _, h := range setupHomes(filepath.Join(root, ".dotfiles", ".yolo", "setups"), "DOTFILES", label) {
		homes = append(homes, h)
		bases = append(bases, homeCandidateBase{path: h.Path, repo: h.Repo, label: h.Label})
	}
	for _, h := range yoloJailHomes(root, "LOCAL", label) {
		homes = append(homes, h)
		bases = append(bases, homeCandidateBase{path: h.Path, repo: h.Repo, label: h.Label})
	}
	// workspaces holds yolo workspaces, which carry a `.yolo/home` like any
	// repo checkout and keep their agent stores there.
	for _, group := range []string{"code", "projects", "workspaces"} {
		gh, gb, gw := repoGroupHomes(filepath.Join(root, group), group)
		homes = append(homes, gh...)
		bases = append(bases, gb...)
		workspaces = append(workspaces, gw...)
	}
	wh, wb, ww := worktreeHomes(root, "LOCAL")
	homes = append(homes, wh...)
	bases = append(bases, wb...)
	workspaces = append(workspaces, ww...)
	return homes, bases, workspaces
}

// repoGroupHomes expands the repo trees under one code/projects/workspaces
// group directory, skipping a group that is absent on this host.
func repoGroupHomes(groupDir, group string) ([]Home, []homeCandidateBase, []homeCandidateBase) {
	homes := []Home{}
	var bases []homeCandidateBase
	var workspaces []homeCandidateBase
	dirs, err := os.ReadDir(groupDir)
	if err != nil {
		if !os.IsNotExist(err) {
			homes = append(homes, Home{Label: group, Issue: "discovery_failure"})
		}
		return homes, bases, workspaces
	}
	if len(dirs) > 512 {
		homes = append(homes, Home{Label: group, Issue: "discovery_bound"})
		dirs = dirs[:512]
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		repo := filepath.Join(groupDir, d.Name())
		// A repository may be a symlink to a directory: a host that relocates
		// repos to another filesystem and links them back under ~/code keeps
		// the same repo. Its stores may not be links; isRealDir below still rejects
		// a symlinked .yolo/home or .pi.
		if !d.IsDir() {
			if st, err := os.Stat(repo); err != nil || !st.IsDir() {
				continue
			}
		}
		label := group + "/" + d.Name()
		bases = append(bases, homeCandidateBase{path: repo, repo: label, label: label, workspaceScoped: true})
		workspaces = append(workspaces, homeCandidateBase{path: repo, repo: label, label: label, workspaceScoped: true})
		wh, wb, ww := worktreeHomes(repo, label)
		homes = append(homes, wh...)
		bases = append(bases, wb...)
		workspaces = append(workspaces, ww...)
		for _, sub := range []struct {
			dir   string
			label string
		}{
			{"home", label},
			{"unified-home", label + "-unified"},
		} {
			if p := filepath.Join(repo, ".yolo", sub.dir); isRealDir(p) {
				homes = append(homes, Home{Path: p, Repo: label, Label: sub.label})
				bases = append(bases, homeCandidateBase{path: p, repo: label, label: sub.label, workspaceScoped: true})
			}
		}
		// A repo that runs yolo keeps its setup homes under its own .yolo, the
		// same shape a root does. Skipping them hid every AGY brain transcript
		// in a repo that has no `.yolo/home` of its own.
		for _, h := range setupHomes(filepath.Join(repo, ".yolo", "setups"), label, label) {
			homes = append(homes, h)
			bases = append(bases, homeCandidateBase{path: h.Path, repo: h.Repo, label: h.Label, workspaceScoped: true})
		}
		for _, h := range setupHomes(filepath.Join(repo, ".dotfiles", ".yolo", "setups"), "DOTFILES", label) {
			homes = append(homes, h)
			bases = append(bases, homeCandidateBase{path: h.Path, repo: h.Repo, label: h.Label, workspaceScoped: true})
		}
		if p := filepath.Join(repo, ".pi"); isRealDir(p) {
			homes = append(homes, Home{Path: p, Repo: label, Label: label + "/repo-pi"})
		}
	}
	return homes, bases, workspaces
}

// setupHomes expands one `.yolo/setups` directory into the agent homes of the
// setups inside it: `<setups>/<name>/home`. A missing or unreadable directory
// yields nothing, so a root or repo without setups is not an error.
func setupHomes(baseDir, repo, label string) []Home {
	if !isRealDir(baseDir) {
		return nil
	}
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return nil
	}
	var homes []Home
	for _, e := range entries {
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
			continue
		}
		p := filepath.Join(baseDir, e.Name(), "home")
		if isRealDir(p) {
			homes = append(homes, Home{Path: p, Repo: repo, Label: label + "-setup-" + e.Name()})
		}
	}
	return homes
}

// yoloJailHomes expands `<root>/.local/share/yolo-jail/agents/<agent>/home/<instance>`
// into concrete agent homes without walking `<root>`. Every directory along the
// path must be a real directory (not a symlink).
func yoloJailHomes(root, repo, label string) []Home {
	cur := root
	for _, seg := range []string{".local", "share", "yolo-jail", "agents"} {
		cur = filepath.Join(cur, seg)
		if !isRealDir(cur) {
			return nil
		}
	}
	agents, err := os.ReadDir(cur)
	if err != nil {
		return nil
	}
	var homes []Home
	for _, agent := range agents {
		if !agent.IsDir() || agent.Type()&os.ModeSymlink != 0 {
			continue
		}
		homeDir := filepath.Join(cur, agent.Name(), "home")
		if !isRealDir(homeDir) {
			continue
		}
		instances, err := os.ReadDir(homeDir)
		if err != nil {
			continue
		}
		for _, inst := range instances {
			if !inst.IsDir() || inst.Type()&os.ModeSymlink != 0 {
				continue
			}
			p := filepath.Join(homeDir, inst.Name())
			if isRealDir(p) {
				homes = append(homes, Home{
					Path:  p,
					Repo:  repo,
					Label: label + "/yolo-jail/" + agent.Name() + "/" + inst.Name(),
				})
			}
		}
	}
	return homes
}

// isRealDir reports whether path is a real directory (not a symlink).
func isRealDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0
}

// Only declared worktree containers are inspected; repository contents are never searched.
func worktreeHomes(repo, label string) ([]Home, []homeCandidateBase, []homeCandidateBase) {
	out := []Home{}
	var bases []homeCandidateBase
	var workspaces []homeCandidateBase
	for _, rel := range []string{".pi/worktrees", ".claude/worktrees", ".yolo/durable/worktrees"} {
		root := filepath.Join(repo, rel)
		st, e := os.Lstat(root)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_failure"})
			continue
		}
		dirs, e := os.ReadDir(root)
		if e != nil {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_failure"})
			continue
		}
		if len(dirs) > 512 {
			out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_bound"})
			dirs = dirs[:512]
		}
		for _, d := range dirs {
			if !d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				continue
			}
			type wtPath struct {
				path    string
				wtLabel string
			}
			paths := []wtPath{{path: filepath.Join(root, d.Name()), wtLabel: label + "/worktree/" + d.Name()}}
			if d.Name() == "pi-subagents" {
				entries, e := os.ReadDir(paths[0].path)
				if e == nil {
					if len(entries) > 512 {
						entries = entries[:512]
						out = append(out, Home{Repo: label, Label: label + "/" + rel, Issue: "discovery_bound"})
					}
					for _, entry := range entries {
						if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
							paths = append(paths, wtPath{
								path:    filepath.Join(paths[0].path, entry.Name()),
								wtLabel: label + "/worktree/" + d.Name() + "/" + entry.Name(),
							})
						}
					}
				}
			}
			for _, item := range paths {
				p, wtLabel := item.path, item.wtLabel
				bases = append(bases, homeCandidateBase{path: p, repo: label, label: wtLabel, workspaceScoped: true})
				workspaces = append(workspaces, homeCandidateBase{path: p, repo: label, label: wtLabel, workspaceScoped: true})
				for _, store := range []string{".pi", ".yolo/home", ".yolo/unified-home"} {
					candidate := filepath.Join(p, store)
					if st, e := os.Lstat(candidate); e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
						out = append(out, Home{Path: candidate, Repo: label, Label: wtLabel + "/" + store})
						if store != ".pi" {
							bases = append(bases, homeCandidateBase{path: candidate, repo: label, label: wtLabel + "/" + store, workspaceScoped: true})
						}
					}
				}
			}
		}
	}
	return out, bases, workspaces
}
