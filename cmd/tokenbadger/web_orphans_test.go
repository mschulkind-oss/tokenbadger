package main

// Orphan contract: every route the server registers has a
// consumer. A consumer is a UI caller in web/static/*.js, a CLI parity command
// (serve.AgentLink in cmd/tokenbadger/*.go), or a named agent contract in
// docs/reference/tokenbadger-architecture.md. Reference tables no longer count.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var routeLiteral = regexp.MustCompile(`mux\.HandleFunc\("(/[^"]*)"`)

// registeredRoutes reads every non-test file in this package and returns the
// route literals passed to mux.HandleFunc, sorted.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var routes []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range routeLiteral.FindAllStringSubmatch(string(raw), -1) {
			routes = append(routes, m[1])
		}
	}
	sort.Strings(routes)
	return routes
}

func TestEveryEndpointHasConsumer(t *testing.T) {
	routes := registeredRoutes(t)
	if len(routes) < 18 {
		t.Fatalf("found %d route literals; the registration scan is broken", len(routes))
	}

	// 1. UI callers in web/static/*.js (excluding *.test.mjs).
	var uiCorpus strings.Builder
	static, err := filepath.Glob(filepath.Join("web", "static", "*.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range static {
		if strings.HasSuffix(p, ".test.mjs") {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		uiCorpus.Write(raw)
		uiCorpus.WriteString("\n")
	}

	// 2. CLI parity commands (serve.AgentLink in non-test Go files).
	var cliCorpus strings.Builder
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if strings.Contains(line, "AgentLink") {
				cliCorpus.WriteString(line)
				cliCorpus.WriteString("\n")
			}
		}
	}

	// 3. Named agent contracts in docs/reference/tokenbadger-architecture.md.
	archRaw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "tokenbadger-architecture.md"))
	if err != nil {
		t.Fatalf("read architecture reference doc: %v", err)
	}
	archDoc := string(archRaw)

	ui := uiCorpus.String()
	cli := cliCorpus.String()
	for _, route := range routes {
		needle := route
		if i := strings.Index(route, "{"); i >= 0 {
			needle = route[:i]
		}
		inUI := strings.Contains(ui, needle)
		inCLI := strings.Contains(cli, needle)
		inContract := strings.Contains(archDoc, needle)
		if !inContract && strings.HasPrefix(needle, "/api/v1/") {
			short := strings.TrimPrefix(needle, "/api/v1/")
			inContract = strings.Contains(archDoc, "`"+short+"`")
		}
		if !inUI && !inCLI && !inContract {
			t.Errorf("orphan endpoint %s: no UI caller in web/static/*.js, no CLI parity AgentLink, and no named agent contract in docs/reference/tokenbadger-architecture.md", route)
		}
	}
}
