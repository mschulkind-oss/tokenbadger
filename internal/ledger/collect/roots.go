package collect

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// HistoryRoots lists design §4.1's roots for the registered workspaces and native roots.
func HistoryRoots(workspaces []string, native map[string][]string) []Root {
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
			agentSub := strings.TrimPrefix(j.unified, "unified-home"+string(filepath.Separator))
			agentPattern := filepath.Join(escapeGlob(w), ".yolo", "durable", "agent-homes", "*", escapeGlob(agentSub))
			agentMatches, _ := filepath.Glob(agentPattern)
			sort.Strings(agentMatches)
			for _, m := range agentMatches {
				out = append(out, Root{Path: m, Harness: j.h, Workspace: w, Base: w, Layout: j.layout})
			}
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
