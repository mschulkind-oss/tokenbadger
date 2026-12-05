package main

// Chrome contract: the freshness strip is always visible, no shipped JS
// carries a built-in era literal, and the dollar formatter never renders
// $0.00 for an unknown.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readStaticFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("web", "static", name))
	if err != nil {
		t.Fatalf("read real static file %s: %v", name, err)
	}
	return string(raw)
}

// TestNoHiddenCoverage is acceptance check 5's second half: every surface's
// freshness strip is chrome and is never hidden with display:none. R6 replaced
// the single Explore strip with one per surface, so the check names all six.
func TestNoHiddenCoverage(t *testing.T) {
	html := readStaticFile(t, "index.html")
	for _, name := range []string{"brief", "projects", "models", "coordination", "cache", "sessions"} {
		id := name + "-freshness"
		idx := strings.Index(html, `id="`+id+`"`)
		if idx < 0 {
			t.Fatalf("index.html carries no %s strip", id)
		}
		start := strings.LastIndex(html[:idx], "<")
		end := strings.Index(html[idx:], ">")
		if start < 0 || end < 0 {
			t.Fatalf("%s tag is malformed", id)
		}
		tag := html[start : idx+end]
		if strings.Contains(tag, "display:none") || strings.Contains(tag, "hidden") {
			t.Fatalf("%s is hidden: %s", id, tag)
		}
	}
}

// TestNoEraLiteralInStatic is acceptance check 6's UI half: the built-in
// era split is gone from shipped code. A routing era is owner data and
// arrives as a tag.
func TestNoEraLiteralInStatic(t *testing.T) {
	dir := filepath.Join("web", "static")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") || strings.HasSuffix(e.Name(), ".test.mjs") {
			continue
		}
		body := strings.ToLower(readStaticFile(t, e.Name()))
		if strings.Contains(body, "era1") || strings.Contains(body, "era2") {
			t.Errorf("%s still carries a built-in era literal", e.Name())
		}
	}
	html := strings.ToLower(readStaticFile(t, "index.html"))
	if strings.Contains(html, "era1") || strings.Contains(html, "era2") {
		t.Error("index.html still carries a built-in era literal")
	}
}

// TestNoZeroForUnknownCost: the money formatter renders an unknown for a
// null dollar and has no $0.00 fallback, in every shipped script — the
// plan's "No $0 for unknown — anywhere" covers the reachable formatter in
// app.js, not only provenance.js.
func TestNoZeroForUnknownCost(t *testing.T) {
	js := readStaticFile(t, "provenance.js")
	if !strings.Contains(js, "'cost unknown'") {
		t.Error("provenance.js does not render 'cost unknown' for an unpriced number")
	}
	if !strings.Contains(js, "blended_usd === null") {
		t.Error("the provenance formatter does not test for a null blended dollar")
	}
	// R6 deleted the Explore cost cell that app.js used to format; every
	// surviving surface renders dollars through provenance.js, so the
	// reachable formatter is the one asserted above and app.js must not
	// keep a second, drifting formatter or coerce a null point to 0.
	app := readStaticFile(t, "app.js")
	if strings.Contains(app, "function formatUSD(") {
		t.Error("app.js still carries a second dollar formatter beside provenance.js")
	}
	if strings.Contains(app, "(cval(gr) || 0)") {
		t.Error("the cost series still coerces a null point to 0")
	}
	// No shipped script may carry a $0.00 literal.
	entries, err := os.ReadDir(filepath.Join("web", "static"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") || strings.HasSuffix(e.Name(), ".test.mjs") {
			continue
		}
		if strings.Contains(readStaticFile(t, e.Name()), "$0.00") {
			t.Errorf("%s carries a $0.00 literal: unknown must never render as zero", e.Name())
		}
	}
}
