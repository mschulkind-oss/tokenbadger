package main

// Orphan contract (R6 acceptance check 4a): every route the server registers
// has a consumer. A consumer is either a surface fetch in web/static/*.js or a
// documented CLI/JSON agent contract in docs/reference/internal-cli.md. R6
// retired the measurement panels and kept their endpoints, so for those the
// reference doc is the only consumer left.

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
	if len(routes) < 20 {
		t.Fatalf("found %d route literals; the registration scan is broken", len(routes))
	}
	var consumers strings.Builder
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
		consumers.Write(raw)
		consumers.WriteString("\n")
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "internal-cli.md"))
	if err != nil {
		t.Fatalf("read the CLI reference that consumes the retained endpoints: %v", err)
	}
	consumers.Write(doc)
	corpus := consumers.String()
	for _, route := range routes {
		needle := route
		// A wildcard route is consumed by the literal prefix its caller
		// concatenates onto: /api/v1/sessions/ + key.
		if i := strings.Index(route, "{"); i >= 0 {
			needle = route[:i]
		}
		if !strings.Contains(corpus, needle) {
			t.Errorf("orphan endpoint %s: no consumer in web/static/*.js and none in docs/reference/internal-cli.md", route)
		}
	}
}
