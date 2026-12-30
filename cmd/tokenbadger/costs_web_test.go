package main

// Priced rollup contract tests: the endpoint and the report CLI price the
// same rows through the same Derive function, a tag intersects the window
// and never extends it, and an unknown tag fails closed.

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

const costTagFixture = `{"slug":"streamlake-pinned","label":"Pinned to StreamLake","since":"2026-10-07T18:12:00Z","until":null,"created_by":"owner","created_at":"2026-10-08T00:00:00Z","supersedes":null,"tombstone":false}
`

func writeTagFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	if err := os.WriteFile(path, []byte(costTagFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func costMux(t *testing.T, res local.Result, tagsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	registerCostRoutes(mux, cache, tagsPath, func() []pricing.Subscription { return subs })
	return mux
}

type costEnvelope struct {
	Data struct {
		Totals struct {
			Cost           pricing.Cost `json:"cost"`
			Matched        int          `json:"matched"`
			CostUnknownN   int          `json:"cost_unknown_n"`
			RegimeUnknownN int          `json:"regime_unknown_n"`
		} `json:"totals"`
		Explain pricing.Explain `json:"explain"`
	} `json:"data"`
	Coverage   []any                          `json:"coverage"`
	Warnings   []any                          `json:"warnings"`
	Stale      []any                          `json:"stale"`
	Matched    int                            `json:"matched"`
	Limited    bool                           `json:"limited"`
	SDKLimited bool                           `json:"sdk_limited"`
	Partial    bool                           `json:"partial"`
	AsOf       time.Time                      `json:"as_of"`
	Grain      string                         `json:"grain"`
	N          int                            `json:"n"`
	NUnit      string                         `json:"n_unit"`
	TagScope   []string                       `json:"tag_scope"`
	AgentLink  struct{ CLI, Endpoint string } `json:"agent_link"`
}

func getCost(t *testing.T, mux *http.ServeMux, path string) (*httptest.ResponseRecorder, costEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env costEnvelope
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, rec.Body.String())
		}
	}
	return rec, env
}

func costPath(since, asOf time.Time, tag string) string {
	v := url.Values{}
	v.Set("since", since.UTC().Format(time.RFC3339))
	v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	if tag != "" {
		v.Set("tag", tag)
	}
	return "/api/v1/costs/price?" + v.Encode()
}

// TestCostParityReportAndHTTP is acceptance check 3's machine half: the CLI
// and the endpoint agree on all three components and the snapshot instant.
func TestCostParityReportAndHTTP(t *testing.T) {
	fixture := localfixture.PricedResult()
	subs := []pricing.Subscription{localfixture.Subscription()}
	since := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)

	rec, env := getCost(t, costMux(t, fixture, writeTagFixture(t), subs), costPath(since, asOf, "")+"&card_version=streamlake-floor@2026-10-21")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	rep, code := derive.BuildPricedFromResult(context.Background(), fixture, false, false, asOf,
		provider.Reader{}, derive.CostOptions{
			Enabled: true, CardVersion: "streamlake-floor@2026-10-21", Filter: derive.Filter{Since: since, AsOf: asOf},
			Subscriptions: subs,
		})
	if code != 0 {
		t.Fatalf("report exit %d", code)
	}
	if rep.Local.Cost == nil {
		t.Fatal("report cost block missing")
	}
	want, got := rep.Local.Cost, env.Data.Totals.Cost
	for _, pair := range []struct {
		name string
		a, b *float64
	}{
		{"actual", want.Actual, got.Actual},
		{"shadow", want.Shadow, got.Shadow},
		{"blended", want.Blended, got.Blended},
	} {
		if (pair.a == nil) != (pair.b == nil) {
			t.Fatalf("%s: report %v vs http %v", pair.name, pair.a, pair.b)
		}
		if pair.a != nil && math.Abs(*pair.a-*pair.b) > 0.005 {
			t.Fatalf("%s: report %v vs http %v (differ by more than a cent)", pair.name, *pair.a, *pair.b)
		}
	}
	// PricedResult carries one row the regime table cannot classify, so the
	// total's blended is null with that reason (PA-10): the components that
	// do apply are still priced, and the unknown is counted, never guessed.
	if got.Blended != nil {
		t.Fatalf("an unclassifiable row must poison blended, got %v", *got.Blended)
	}
	if got.Shadow == nil || got.Actual == nil {
		t.Fatalf("applicable components must still be priced: %+v", got)
	}
	if env.Data.Totals.RegimeUnknownN != 1 {
		t.Fatalf("regime_unknown_n = %d, want 1", env.Data.Totals.RegimeUnknownN)
	}
	if rep.Local.RateCardVersion != env.Data.Explain.CardVersion {
		t.Fatalf("card versions differ: %q vs %q", rep.Local.RateCardVersion, env.Data.Explain.CardVersion)
	}
	if rep.AsOf != env.AsOf.UTC().Format(time.RFC3339) {
		t.Fatalf("as_of differs: %q vs %q", rep.AsOf, env.AsOf.UTC().Format(time.RFC3339))
	}
	// Every envelope key is present even where empty (acceptance 5's list).
	if env.Coverage == nil || env.Warnings == nil || env.Stale == nil || env.Grain == "" || env.NUnit == "" {
		t.Fatalf("envelope block incomplete: %+v", env)
	}
	if env.AgentLink.CLI == "" || env.AgentLink.Endpoint == "" {
		t.Fatalf("agent link missing: %+v", env.AgentLink)
	}
	if !strings.HasPrefix(env.AgentLink.Endpoint, "/api/v1/costs/price?") {
		t.Fatalf("agent link endpoint = %q", env.AgentLink.Endpoint)
	}
}

// TestCostPriceTagIntersection proves a tag intersects the window and never
// extends it: an empty intersection is zero rows, not unscoped rows.
func TestCostPriceTagIntersection(t *testing.T) {
	mux := costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil)
	since := time.Date(2026, 10, 7, 18, 12, 0, 0, time.UTC)
	asOf := time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)
	rec, env := getCost(t, mux, costPath(since, asOf, "streamlake-pinned"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if env.Data.Totals.Matched == 0 || env.N == 0 {
		t.Fatalf("in-tag window returned no rows: %+v", env)
	}
	if len(env.TagScope) != 1 || env.TagScope[0] != "streamlake-pinned" {
		t.Fatalf("tag_scope = %v", env.TagScope)
	}

	before := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	beforeAsOf := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	rec, env = getCost(t, mux, costPath(before, beforeAsOf, "streamlake-pinned"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if env.Data.Totals.Matched != 0 || env.N != 0 {
		t.Fatalf("window ending before the tag returned rows: %+v", env.Data.Totals)
	}
}

// TestCostPriceUnknownTagIs400: an unknown tag is a client error, never
// silent all-data (design §5 validation).
func TestCostPriceUnknownTagIs400(t *testing.T) {
	mux := costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil)
	rec, _ := getCost(t, mux, "/api/v1/costs/price?tag=no-such-tag")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// TestCostPriceBareRequestReportsSnapshotAsOf: a call naming neither a bound
// nor a range keeps the pre-R0 open window (PA-12), but it still reports the
// snapshot instant it read — as_of is the collection time, never the zero
// time (plan §7.1).
func TestCostPriceBareRequestReportsSnapshotAsOf(t *testing.T) {
	start := time.Now()
	rec, env := getCost(t, costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil), "/api/v1/costs/price")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if env.AsOf.Before(start.Add(-time.Minute)) || env.AsOf.After(time.Now().Add(time.Minute)) {
		t.Fatalf("as_of = %s, want the snapshot instant this request read", env.AsOf)
	}
	if env.N == 0 {
		t.Fatalf("an open window dropped every fixture row: %+v", env)
	}
}

// TestCostPriceUnknownCardIs400 keeps a pinned card honest: a deep link that
// names a card the build does not carry fails loudly.
func TestCostPriceUnknownCardIs400(t *testing.T) {
	mux := costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil)
	rec, _ := getCost(t, mux, "/api/v1/costs/price?card_version=nope@2026-01-01")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

// TestAgentLinkCLIParsesOnItsVerb is the defect test the plan exists for:
// every emitted command must exit 0 with only the flags its own verb
// defines. A link naming an undefined flag exits 1 with "invalid flags".
func TestAgentLinkCLIParsesOnItsVerb(t *testing.T) {
	mux := costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil)
	since := time.Date(2026, 10, 7, 18, 12, 0, 0, time.UTC)
	asOf := time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)
	_, env := getCost(t, mux, costPath(since, asOf, "streamlake-pinned"))
	fields := strings.Fields(env.AgentLink.CLI)
	if len(fields) < 2 || fields[0] != "tokenbadger" || fields[1] != "report" {
		t.Fatalf("agent link cli = %q", env.AgentLink.CLI)
	}
	// The link's tag resolves through config tags.path (the CLI has no
	// --tags-path flag), so the harness supplies a config that points at the
	// fixture store.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	cfgDir := filepath.Join(home, ".config", "tokenbadger")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := `{"tags":{"path":"` + strings.ReplaceAll(writeTagFixture(t), `\`, `\\`) + `"}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	argv := append(append([]string{}, fields[1:]...), "--no-default-homes", "--cache-dir", t.TempDir())
	var out, diag strings.Builder
	// Exit 1 is the defect this test exists for ("invalid flags"). Exit 2 is
	// the collect contract's partial/insufficient-evidence status: with no
	// homes and an empty cache there is nothing to read, which is partial,
	// not a bad flag.
	if code := run(argv, &out, &diag, provider.Reader{}); code == 1 {
		t.Fatalf("agent link %q exited 1 (invalid flags): %s", env.AgentLink.CLI, diag.String())
	}
}

// TestEnvelopeOnEveryDerivationEndpoint walks the registered envelope
// routes: each returns the plan §7.1 key list, and its agent link's endpoint
// names the same path and query the caller used.
func TestEnvelopeOnEveryDerivationEndpoint(t *testing.T) {
	mux := costMux(t, localfixture.PricedResult(), writeTagFixture(t), nil)
	since := time.Date(2026, 10, 7, 18, 12, 0, 0, time.UTC)
	asOf := time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)
	path := costPath(since, asOf, "streamlake-pinned")
	rec, env := getCost(t, mux, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var keys map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"data", "coverage", "warnings", "matched", "limited", "sdk_limited",
		"partial", "as_of", "profile", "grain", "rate_card_version", "tag_scope",
		"stale", "scope", "n", "n_unit", "subscription_model_version", "agent_link",
	} {
		if _, ok := keys[key]; !ok {
			t.Errorf("envelope is missing %q", key)
		}
	}
	if env.N != env.Data.Totals.Matched || env.Grain == "" || env.NUnit == "" {
		t.Fatalf("n/grain/n_unit disagree with the payload: %+v", env)
	}
	link, err := url.Parse(env.AgentLink.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if link.Path != "/api/v1/costs/price" {
		t.Fatalf("agent link path = %q", link.Path)
	}
	want, _ := url.Parse(path)
	if link.Query().Get("tag") != want.Query().Get("tag") {
		t.Fatalf("agent link query %v does not carry the request's tag", link.Query())
	}
}

func TestWriteCostErrorEscapesJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	payload := `bad","injected":"true`
	writeCostError(rec, payload)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var got map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON from writeCostError: %v\nbody=%s", err, rec.Body.String())
	}
	if len(got) != 1 || got["error"] != payload {
		t.Fatalf("decoded = %+v, want single error=%q", got, payload)
	}
}
