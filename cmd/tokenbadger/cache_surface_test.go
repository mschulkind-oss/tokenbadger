package main

// The Cache surface's static gates: the page is mounted in the one nav/URL
// grammar with no page-local parameter, the retired Cache Lifetimes markup and
// its fetcher are gone, the surface carries no smoothing control, grade or
// insight sentence, and no file has a zero fallback. The renderers themselves
// are exercised by the node suites in web/static.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readCacheStatic(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("web", "static", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read real static file %s: %v", path, err)
	}
	return string(raw)
}

// TestCachePageMountedInTheGrammar: #/cache is a real page — nav entry, panel,
// the canonical scope as its only state, the fetch/render branch — and the
// Cache Lifetimes panel it replaces is gone from the markup and the app.
func TestCachePageMountedInTheGrammar(t *testing.T) {
	html := readCacheStatic(t, "index.html")
	app := readCacheStatic(t, "app.js")
	urlState := readCacheStatic(t, "url_state.js")

	for _, want := range []string{
		`data-tab="tab-cache" data-nav="cache" href="#/cache">Cache</a>`,
		`<section id="tab-cache" class="tab-panel">`,
		`id="cache-freshness"`,
		`id="cache-body"`,
		`<script src="cache.js"></script>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// cache.js must load before app.js uses CacheView.
	if strings.Index(html, `src="cache.js"`) > strings.Index(html, `src="app.js"`) {
		t.Errorf("cache.js loads after app.js")
	}
	// The retired Cache Lifetimes panel and its vendor selector are gone.
	for _, gone := range []string{"Cache Lifetimes", "cache-vendor-filter", "stat-cache-halflife", "cache-decay-tbody"} {
		if strings.Contains(html, gone) {
			t.Errorf("index.html still ships the retired lifetimes markup %q", gone)
		}
	}
	for _, gone := range []string{"fetchCacheLifetimes", "renderCacheLifetimes", "cacheVendorFilter"} {
		if strings.Contains(app, gone) {
			t.Errorf("app.js still carries the retired lifetimes path %q", gone)
		}
	}

	for _, want := range []string{
		"cache: 'tab-cache'",            // NAV_ROUTES
		"cache: 'Cache'",                // NAV_TITLES
		"case 'tab-cache'",              // pageHashFor
		"U.encodeScope('cache', scope)", // the canonical scope is the page's state
		"/api/v1/cache",                 // the one endpoint
		"CacheView.render(body, data",   // the renderer is the shipped source
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	if !strings.Contains(app, "targetId === 'tab-cache'") {
		t.Errorf("app.js does not fetch on Cache activation")
	}
	// A band click writes the canonical tag scope and nothing else (PA-9).
	if !strings.Contains(app, "setScopeField('cache', 'tag', [slug], fetchCache)") {
		t.Errorf("app.js band click does not write the canonical tag scope")
	}
	if !strings.Contains(urlState, "cache: {},") {
		t.Errorf("url_state.js still registers a page-local param for #/cache")
	}
	scope := urlState[strings.Index(urlState, "function parseScope"):strings.Index(urlState, "function encodeScope")]
	if strings.Contains(scope, "'vendor'") {
		t.Errorf("parseScope reads the retired vendor key")
	}
}

// TestCacheSurfaceNoSmoothingNoGrade: the page ships one line over one
// denominator, and none of the widgets the design forbids.
func TestCacheSurfaceNoSmoothingNoGrade(t *testing.T) {
	js := readCacheStatic(t, "cache.js")
	for _, banned := range []string{"smoothing", "movingAverage", "moving_average", "healthGrade", "health_grade", "insight"} {
		if strings.Contains(js, banned) {
			t.Errorf("cache.js carries the forbidden control/claim %q", banned)
		}
	}
	for _, want := range []string{
		"model.denominator",  // the denominator is printed, not restated
		"cache-bands",        // tag bands are shaded regions
		"cache-split-cached", // the split stacks cached above uncached
		"cache-lower-bound",  // switches are labeled a lower bound
		"cache-candidates",   // the tier-2 note
	} {
		if !strings.Contains(js, want) {
			t.Errorf("cache.js missing %q", want)
		}
	}
	// The trend draws no mean-of-buckets rate: the window rate is the
	// payload's field, never a client-side average.
	if strings.Contains(js, "reduce(") || strings.Contains(js, "/ points.length") {
		t.Errorf("cache.js computes a rate from the buckets")
	}
}

// TestNoZeroForUnknownCache is the static half of null-never-zero on the Cache
// surface: no zero-dollar or zero-percent fallback anywhere in the renderers.
func TestNoZeroForUnknownCache(t *testing.T) {
	js := readCacheStatic(t, "cache.js")
	for _, banned := range []string{"$0.00", "'0%'", "|| 0)", "|| 0;", "pct || 0"} {
		if strings.Contains(js, banned) {
			t.Errorf("cache.js contains %q: unknown must render as unknown, never a zero", banned)
		}
	}
	for _, want := range []string{"UNKNOWN", "null_reason", "shadowReason"} {
		if !strings.Contains(js, want) {
			t.Errorf("cache.js missing the unknown path %q", want)
		}
	}
}
