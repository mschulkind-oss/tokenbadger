package config

import (
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func isCleanAbsPath(p string) bool {
	if len(p) == 0 || p[0] != '/' {
		return false
	}
	if p == "/" {
		return true
	}
	if p[len(p)-1] == '/' {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] != '/' {
			continue
		}
		if i+1 >= len(p) || p[i+1] == '/' {
			return false
		}
		if p[i+1] == '.' {
			if i+2 == len(p) || p[i+2] == '/' {
				return false
			}
			if p[i+2] == '.' && (i+3 == len(p) || p[i+3] == '/') {
				return false
			}
		}
	}
	return true
}

func pathContains(root, path string) bool {
	if isCleanAbsPath(root) && isCleanAbsPath(path) {
		if root == "/" || path == root {
			return true
		}
		return len(path) > len(root) && path[len(root)] == filepath.Separator && strings.HasPrefix(path, root)
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// canonicalCandidate resolves existing ancestors without requiring new private
// state directories to exist. SafePath separately rejects links in state paths.
func canonicalCandidate(path string) string {
	current := filepath.Clean(path)
	var suffix []string
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path)
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

// StateOverlapsSources retains the stronger live guard, resolving producer
// aliases before refresh. Never call it on cached report/status paths.
func StateOverlapsSources(roots []collector.Root, path string) bool {
	resolved := make([]collector.Root, 0, 2*len(roots))
	for _, root := range roots {
		resolved = append(resolved, root)
		root.Path = canonicalCandidate(root.Path)
		root.Workspace = canonicalCandidate(root.Workspace)
		resolved = append(resolved, root)
	}
	return StateOverlapsSourcesCached(resolved, filepath.Clean(path)) || StateOverlapsSourcesCached(resolved, canonicalCandidate(path))
}

// StateOverlapsSourcesCached performs component-only comparisons: no stat,
// source opens or filesystem canonicalization, including on unavailable producers.
// roots must include retained physical/canonical identities established during
// live authorization, not newly resolved producer aliases. Include native history
// paths as ActivityRegistration roots. Callers MUST separately call SafePath on
// the owned state path (with the appropriate directory argument); this helper is
// a scope comparison, not owned-state validation. Durable siblings are permitted.
func StateOverlapsSourcesCached(roots []collector.Root, path string) bool {
	candidate := filepath.Clean(path)
	for _, root := range roots {
		if root.Path != "" && pathContains(filepath.Clean(root.Path), candidate) {
			return true
		}
		if root.Kind != collector.WorkspaceRegistration || root.Workspace == "" {
			continue
		}
		workspace := filepath.Clean(root.Workspace)
		if !pathContains(workspace, candidate) {
			continue
		}
		rel, _ := filepath.Rel(workspace, candidate)
		parts := strings.Split(rel, string(filepath.Separator))
		for i, part := range parts {
			if part == ".claude" || part == ".pi" {
				return true
			}
			if part == ".yolo" && i+1 < len(parts) && (parts[i+1] == "home" || parts[i+1] == "tokenbadger" || parts[i+1] == "unified-home" || parts[i+1] == "setups") {
				return true
			}
		}
	}
	return false
}
