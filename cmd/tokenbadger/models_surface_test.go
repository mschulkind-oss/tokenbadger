package main

// The Models surface's static gates: the page is mounted in the one nav/URL
// grammar, the readiness slot lives in the answer area (never a banner or a
// collapsible), and no surface file carries a zero-dollar fallback. The
// renderers themselves are exercised by the node suites in web/static.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readModelsStatic(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join("web", "static", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read real static file %s: %v", path, err)
	}
	return string(raw)
}

// TestModelsReadinessInAnswerArea: the slot renders inside the ledger card
// and below the waste ranking, as text with the compare command, and never
// as a banner or a collapsible.
func TestModelsReadinessInAnswerArea(t *testing.T) {
	js := readModelsStatic(t, "models.js")
	if strings.Contains(js, "details") || strings.Contains(js, "summary") {
		t.Fatalf("models.js renders a collapsible; the readiness slot is never one")
	}
	for _, want := range []string{
		"function renderReadiness",         // the one slot renderer
		"renderReadiness(doc, payload, o)", // mounted in the ledger
		"No head-to-head:",                 // the copy pattern
		"r.compare",                        // the compare command is rendered verbatim
		"agent-link-cli",                   // copyable via the agent-link shape
		"models-readiness-text",            // text, not a number
	} {
		if !strings.Contains(js, want) {
			t.Errorf("models.js missing %q", want)
		}
	}
	// The ledger mounts the slot after its table (the answer area), and the
	// waste card mounts it below its ranking.
	ledger := js[strings.Index(js, "function renderLedger"):strings.Index(js, "function wasteCaption")]
	if !strings.Contains(ledger, "renderReadiness") {
		t.Fatalf("the ledger does not mount the readiness slot")
	}
	waste := js[strings.Index(js, "function renderWaste"):strings.Index(js, "function bandLayout")]
	if !strings.Contains(waste, "renderReadiness") {
		t.Fatalf("the waste ranking does not mount the readiness slot")
	}
	// The slot's text is the payload's: the renderer never builds a number
	// for the gap.
	if strings.Contains(js, "readiness.n.toFixed") || strings.Contains(js, "readiness.n +") {
		t.Fatalf("models.js derives a number for the readiness gap")
	}
}

// TestNoZeroForUnknownModelsCost is the static half of the null-never-zero
// rule on the Models surface: no zero-dollar fallback and no hand-formatted
// two-decimal dollar anywhere in the page's renderers.
func TestNoZeroForUnknownModelsCost(t *testing.T) {
	js := readModelsStatic(t, "models.js")
	for _, banned := range []string{"0.00", "$0.00", "cost || 0", "|| 0)"} {
		if strings.Contains(js, banned) {
			t.Fatalf("models.js contains %q: unknown must render as unknown, never a zero", banned)
		}
	}
	for _, want := range []string{"UNKNOWN", "null_reason", "insufficient_n"} {
		if !strings.Contains(js, want) {
			t.Errorf("models.js missing the unknown path %q", want)
		}
	}
}

// TestModelsPageMountedInTheGrammar: #/models is a real page — nav entry,
// panel, PAGES entry with its three page-local params, and the fetch/render
// branch. The R2 first-seen event already links it (derive's test).
func TestModelsPageMountedInTheGrammar(t *testing.T) {
	html := readModelsStatic(t, "index.html")
	app := readModelsStatic(t, "app.js")
	urlState := readModelsStatic(t, "url_state.js")

	for _, want := range []string{
		`data-tab="tab-models" data-nav="models" href="#/models"`,
		`<section id="tab-models" class="tab-panel">`,
		`id="models-grain"`,
		`id="models-sense"`,
		`data-models-mode="pct"`,
		`data-models-mode="abs"`,
		`id="models-body"`,
		`<script src="models.js"></script>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// models.js must load before app.js uses ModelsView.
	if strings.Index(html, `src="models.js"`) > strings.Index(html, `src="app.js"`) {
		t.Errorf("models.js loads after app.js")
	}
	for _, want := range []string{
		"models: 'tab-models'",         // NAV_ROUTES
		"models: 'Models'",             // NAV_TITLES
		"case 'tab-models'",            // pageHashFor + applyPageState
		"U.encodePage('models'",        // both URL layers in one hash
		"/api/v1/models",               // the one endpoint
		"ModelsView.render(body, data", // the renderer is the shipped source
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js missing %q", want)
		}
	}
	if !strings.Contains(app, "targetId === 'tab-models'") {
		t.Errorf("app.js does not fetch on Models activation")
	}
	// The Abs/% toggle is static markup: syncModelsControls paints its state
	// and initModels binds it once, so both must query the same selector.
	if strings.Count(app, "[data-models-mode]") < 2 {
		t.Errorf("app.js does not both bind and sync [data-models-mode]")
	}
	if !strings.Contains(urlState, "'models'") || !strings.Contains(urlState, "grain: { def: '' }") ||
		!strings.Contains(urlState, "sense: { def: 'shadow', allow: ['shadow', 'actual'] }") ||
		!strings.Contains(urlState, "hide: { def: '' }") {
		t.Errorf("url_state.js does not register the Models page and its page-local params")
	}
	// The canonical grammar never learns the page-local keys.
	scope := urlState[strings.Index(urlState, "function parseScope"):strings.Index(urlState, "function encodeScope")]
	for _, key := range []string{"'grain'", "'sense'", "'hide'"} {
		if strings.Contains(scope, key) {
			t.Errorf("parseScope reads the page-local key %s", key)
		}
	}
}
