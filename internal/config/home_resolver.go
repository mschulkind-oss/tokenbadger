package config

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// DefaultResolverTimeout bounds each batched home-path resolver invocation.
const DefaultResolverTimeout = 5 * time.Second

// ResolvedHomePath is one translated (workspace, home_rel) -> host_path entry
// returned by a configured home-path resolver.
type ResolvedHomePath struct {
	Workspace string `json:"workspace"`
	HomeRel   string `json:"home_rel"`
	HostPath  string `json:"host_path"`
}

type homePathResolverResponse struct {
	SchemaVersion int                `json:"schema_version"`
	Paths         []ResolvedHomePath `json:"paths"`
}

// ResolveHomePaths invokes each configured resolver once in a batched call:
//
//	<cmd> [args...] --workspace <dir1> [--workspace <dir2>...] --json <home-rel>...
//
// It parses schema_version=1 JSON, realpath-deduplicates host_path entries,
// and ignores missing binaries, timeouts, or non-zero exits without failing.
func ResolveHomePaths(ctx context.Context, resolvers, workspaces, homeRels []string) []ResolvedHomePath {
	ws := uniqueNonEmpty(workspaces)
	rels := uniqueNonEmpty(homeRels)
	if len(resolvers) == 0 || len(ws) == 0 || len(rels) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	baseArgs := make([]string, 0, len(ws)*2+1+len(rels))
	for _, w := range ws {
		baseArgs = append(baseArgs, "--workspace", w)
	}
	baseArgs = append(baseArgs, "--json")
	baseArgs = append(baseArgs, rels...)

	seen := map[string]int{}
	var out []ResolvedHomePath

	for _, rawCmd := range resolvers {
		parts := strings.Fields(rawCmd)
		if len(parts) == 0 {
			continue
		}
		args := make([]string, 0, len(parts)-1+len(baseArgs))
		args = append(args, parts[1:]...)
		args = append(args, baseArgs...)

		tctx, cancel := context.WithTimeout(ctx, DefaultResolverTimeout)
		cmd := exec.CommandContext(tctx, parts[0], args...)
		raw, err := cmd.Output()
		cancel()
		if err != nil {
			continue
		}

		var resp homePathResolverResponse
		if err := json.Unmarshal(raw, &resp); err != nil || resp.SchemaVersion != 1 {
			continue
		}
		for _, p := range resp.Paths {
			hostPath := strings.TrimSpace(p.HostPath)
			if hostPath == "" {
				continue
			}
			canon := canonicalHostPath(hostPath)
			if canon == "" {
				continue
			}
			entry := ResolvedHomePath{
				Workspace: strings.TrimSpace(p.Workspace),
				HomeRel:   strings.TrimSpace(p.HomeRel),
				HostPath:  canon,
			}
			if idx, ok := seen[canon]; ok {
				if out[idx].Workspace == "" && entry.Workspace != "" {
					out[idx] = entry
				}
				continue
			}
			seen[canon] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

// LoadCollectorConfig loads CollectorConfig from the user's config file,
// falling back to DefaultUserConfig().Collector if absent or unreadable.
func LoadCollectorConfig() CollectorConfig {
	if path, err := DefaultConfigPath(); err == nil {
		if cfg, err := LoadUserConfig(path); err == nil && cfg != nil {
			return cfg.Collector
		}
	}
	return DefaultUserConfig().Collector
}

func uniqueNonEmpty(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

func canonicalHostPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return filepath.Clean(abs)
}
