package main

// Orphan contract: every /api/v1/* route registered in internal/server has a
// consumer in frontend/src/ (production TS/TSX) or a retained endpoint
// contract in docs/reference/internal-cli.md.

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var v1RouteLiteral = regexp.MustCompile(`"(/api/v1/[^"?]+)"`)

// registeredV1Routes reads every non-test Go file in internal/server and
// cmd/tokenbadger and returns the unique /api/v1/* route literals, sorted.
func registeredV1Routes(t *testing.T) []string {
	t.Helper()
	dirs := []string{
		filepath.Join("..", "..", "internal", "server"),
		".",
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range v1RouteLiteral.FindAllStringSubmatch(string(raw), -1) {
				route := m[1]
				if route == "/api/v1/" {
					continue
				}
				seen[route] = true
			}
		}
	}
	routes := make([]string, 0, len(seen))
	for r := range seen {
		routes = append(routes, r)
	}
	sort.Strings(routes)
	return routes
}

func TestEveryEndpointHasConsumer(t *testing.T) {
	routes := registeredV1Routes(t)
	if len(routes) < 18 {
		t.Fatalf("found %d /api/v1/* route literals in internal/server; the registration scan is broken", len(routes))
	}

	// 1. UI callers in frontend/src/ (excluding *.test.ts / *.test.tsx).
	var uiCorpus strings.Builder
	frontendSrc := filepath.Join("..", "..", "frontend", "src")
	err := filepath.WalkDir(frontendSrc, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if (!strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".tsx")) ||
			strings.HasSuffix(name, ".test.ts") || strings.HasSuffix(name, ".test.tsx") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		uiCorpus.Write(raw)
		uiCorpus.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatalf("walk frontend/src: %v", err)
	}

	// 2. Retained endpoint contracts in docs/reference/internal-cli.md.
	cliDocRaw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "internal-cli.md"))
	if err != nil {
		t.Fatalf("read internal-cli.md: %v", err)
	}
	cliDoc := string(cliDocRaw)
	ui := uiCorpus.String()

	for _, route := range routes {
		if !strings.Contains(ui, route) && !strings.Contains(cliDoc, route) {
			t.Errorf("orphan endpoint %s: no UI caller in frontend/src/ and no retained contract in docs/reference/internal-cli.md", route)
		}
	}
}
