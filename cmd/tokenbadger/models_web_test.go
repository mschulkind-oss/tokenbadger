package main

// Models endpoint contract tests: the envelope key list, the scope and tag
// filter, the page-local param validation, the shipped-readiness mapping and
// the no-secrets rule. The endpoint rides the shared snapshot cache, so the
// fixture is injected through the cache's scan seam exactly as
// costs_web_test.go does.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

func modelsMux(t *testing.T, res local.Result, tagsPath, generationsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	registerModelRoutes(mux, cache, tagsPath, generationsPath, func() []pricing.Subscription { return subs })
	return mux
}

// modelsFixtureResult is the shared priced fixture with session keys and five
// timed rows in one grain: the ledger's speed row-group is then real and its
// grain can be asserted rather than inferred from an empty payload.
func modelsFixtureResult() local.Result {
	res := localfixture.PricedResult()
	for i := range res.Observations {
		res.Observations[i].Session = "sess-" + string(rune('a'+i))
	}
	start, _ := time.Parse(time.RFC3339, "2026-10-12T04:00:00Z")
	for i := 0; i < 5; i++ {
		e2e := int64(1000 + i*10)
		first := float64(50 + i)
		input, output := int64(100), int64(200)
		res.Observations = append(res.Observations, local.Observation{
			IdentityKey: "timed-" + string(rune('a'+i)), Disposition: "included", Agent: "pi",
			Repo: "alpha", Model: "deepseek-floor", Provider: "streamlake",
			Time: start.Add(time.Duration(i) * time.Minute),
			Tokens: local.Tokens{
				Input:  local.Token{Value: &input, Fidelity: "observed"},
				Output: local.Token{Value: &output, Fidelity: "observed"},
			},
			TokStats: &local.TokStats{E2EMS: &e2e, FirstDeltaMS: &first},
		})
	}
	return res
}

type modelsEnvelopeView struct {
	Data     derive.ModelsPayload `json:"data"`
	Stale    []derive.Stale       `json:"stale"`
	Matched  int                  `json:"matched"`
	Partial  bool                 `json:"partial"`
	AsOf     time.Time            `json:"as_of"`
	Grain    string               `json:"grain"`
	N        int                  `json:"n"`
	NUnit    string               `json:"n_unit"`
	TagScope []string             `json:"tag_scope"`
	Warnings []struct {
		Code   string `json:"code"`
		Source string `json:"source"`
	} `json:"warnings"`
	AgentLink struct {
		CLI      string `json:"cli"`
		Endpoint string `json:"endpoint"`
	} `json:"agent_link"`
	RateCardVersion          string `json:"rate_card_version"`
	SubscriptionModelVersion string `json:"subscription_model_version"`
}

func getModels(t *testing.T, mux *http.ServeMux, path string) (*httptest.ResponseRecorder, modelsEnvelopeView) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env modelsEnvelopeView
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v\n%s", err, rec.Body.String())
		}
	}
	return rec, env
}

const modelsWindow = "since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z"

// TestModelsEnvelope: every R0 envelope key is present, the one grain is
// named, n counts ledger rows, the generations log is named stale when
// unreadable, and the readiness slot is a mapped state rather than a number.
func TestModelsEnvelope(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := modelsMux(t, res, "", "", subs)
	rec, env := getModels(t, mux, "/api/v1/models?"+modelsWindow+"&grain=tokstats&sense=shadow")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(top))
	for k := range top {
		got = append(got, k)
	}
	sort.Strings(got)
	want := append([]string{}, envelopeKeys...)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("envelope keys = %v, want %v", got, want)
	}

	var data map[string]json.RawMessage
	if err := json.Unmarshal(top["data"], &data); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"window", "bucket_width", "mix", "ledger", "waste", "providers",
		"readiness", "window_cost", "known_cost", "cost_unknown_models", "sources", "empty"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("data missing %q", key)
		}
	}

	if env.NUnit != "models" || env.N != len(env.Data.Ledger) {
		t.Fatalf("n_unit=%q n=%d ledger=%d", env.NUnit, env.N, len(env.Data.Ledger))
	}
	if env.Grain != "tokstats" {
		t.Fatalf("grain = %q, want tokstats", env.Grain)
	}
	for _, row := range env.Data.Ledger {
		if row.Speed.Grain != "" && row.Speed.Grain != "tokstats" {
			t.Fatalf("row %q speed grain = %q, want the one named grain", row.Family, row.Speed.Grain)
		}
	}
	if !env.AsOf.Equal(time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("as_of = %s", env.AsOf)
	}
	if len(env.TagScope) != 0 {
		t.Fatalf("tag_scope = %v, want empty", env.TagScope)
	}
	if len(env.Stale) != 1 || env.Stale[0].Source != "openrouter_generations" {
		t.Fatalf("stale = %+v, want the generations log named", env.Stale)
	}
	if !strings.HasPrefix(env.AgentLink.CLI, "tokenbadger models ") ||
		!strings.HasPrefix(env.AgentLink.Endpoint, "/api/v1/models?") {
		t.Fatalf("agent_link = %+v", env.AgentLink)
	}
	if env.RateCardVersion != "" || env.SubscriptionModelVersion == "" {
		t.Fatalf("versions = %q/%q, want empty/non-empty", env.RateCardVersion, env.SubscriptionModelVersion)
	}
	if len(env.Data.Sources) != 4 {
		t.Fatalf("sources = %+v, want mix/ledger/waste/providers", env.Data.Sources)
	}
	for panel, src := range env.Data.Sources {
		if src.CLI == "" || src.Endpoint == "" {
			t.Fatalf("source %q = %+v", panel, src)
		}
	}
	if env.Data.WindowCost.Explain == nil {
		t.Fatal("window_cost has no explain block")
	}
	if env.Data.Readiness.Claimable {
		t.Fatalf("readiness = %+v, want a named gap for an unshipped comparison", env.Data.Readiness)
	}
	if env.Data.Readiness.Field == "" || env.Data.Readiness.Text == "" || len(env.Data.Readiness.Gaps) == 0 {
		t.Fatalf("readiness = %+v, want field, text and a shipped gap", env.Data.Readiness)
	}
	pinnedRec, pinnedEnv := getModels(t, mux, "/api/v1/models?"+modelsWindow+"&grain=tokstats&sense=shadow&card_version=streamlake-floor@2026-10-21")
	if pinnedRec.Code != http.StatusOK {
		t.Fatalf("pinned status = %d: %s", pinnedRec.Code, pinnedRec.Body.String())
	}
	if pinnedEnv.RateCardVersion != "streamlake-floor@2026-10-21" {
		t.Fatalf("pinned rate_card_version = %q, want streamlake-floor@2026-10-21", pinnedEnv.RateCardVersion)
	}
}

// TestModelsScopeAndTagFilterApplies: project= narrows the ledger and tag=
// intersects the window, so no bucketed pass mixes populations.
func TestModelsScopeAndTagFilterApplies(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := modelsMux(t, res, writeModelsTagFixture(t), "", subs)

	_, all := getModels(t, mux, "/api/v1/models?"+modelsWindow)
	_, beta := getModels(t, mux, "/api/v1/models?"+modelsWindow+"&project=beta")
	if beta.Matched >= all.Matched {
		t.Fatalf("project=beta matched %d, want fewer than %d", beta.Matched, all.Matched)
	}
	for _, row := range beta.Data.Ledger {
		if row.Family == "gpt-5.1-codex" {
			t.Fatalf("project=beta ledger still carries alpha's %q", row.Family)
		}
	}

	_, tagged := getModels(t, mux, "/api/v1/models?"+modelsWindow+"&tag=mid")
	if tagged.Data.Window.Since != "2026-10-11T00:00:00Z" {
		t.Fatalf("window since = %q, want the tag's own start", tagged.Data.Window.Since)
	}
	if len(tagged.TagScope) != 1 || tagged.TagScope[0] != "mid" {
		t.Fatalf("tag_scope = %v", tagged.TagScope)
	}
	if tagged.Matched >= all.Matched {
		t.Fatalf("tag=mid matched %d, want fewer than %d", tagged.Matched, all.Matched)
	}
}

func writeModelsTagFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	line := `{"slug":"mid","label":"Mid window","since":"2026-10-11T00:00:00Z","until":null,"created_by":"owner","created_at":"2026-10-11T00:00:00Z","supersedes":null,"tombstone":false}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestModelsUnknownTag400: an unknown tag fails closed, like costs/projects.
func TestModelsUnknownTag400(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := modelsMux(t, res, writeModelsTagFixture(t), "", subs)
	rec, _ := getModels(t, mux, "/api/v1/models?tag=nope")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown_tag") {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// TestModelsInvalidGrain400: the page-local grain is an allowlist, never a
// pass-through that silently resolves to something else.
func TestModelsInvalidGrain400(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := modelsMux(t, res, "", "", subs)
	rec, _ := getModels(t, mux, "/api/v1/models?grain=merged")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_grain") {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// TestModelsInvalidSense400: one ranking never mixes the two cost senses, so
// an unknown sense is a 400 rather than a silent default.
func TestModelsInvalidSense400(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := modelsMux(t, res, "", "", subs)
	rec, _ := getModels(t, mux, "/api/v1/models?sense=blended")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_sense") {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// TestModelsNoSecrets: the payload carries no home paths, session keys or
// content fields.
func TestModelsNoSecrets(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	res.Observations[0].Session = "raw-session-id"
	res.Observations[0].Home = "/home/agent/private"
	mux := modelsMux(t, res, "", "", subs)
	rec, _ := getModels(t, mux, "/api/v1/models?"+modelsWindow)
	body := rec.Body.String()
	for _, banned := range []string{"/home/", "raw-session-id", `"prompt"`, `"response"`} {
		if strings.Contains(body, banned) {
			t.Fatalf("payload contains %q", banned)
		}
	}
}

func TestModelsAdherenceWindowed(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	dir := t.TempDir()
	gensPath := filepath.Join(dir, "openrouter_generations.jsonl")
	// 2 StreamLake records inside modelsWindow (2026-10-01..2026-10-13) and
	// 2 non-StreamLake records outside modelsWindow (2026-09-25).
	lines := strings.Join([]string{
		`{"generation_id":"g1","model":"zai/glm-4.5:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cached_tokens":0,"total_tokens":150,"cost":0.01,"created_at":"2026-10-10T01:00:00Z"}`,
		`{"generation_id":"g2","model":"zai/glm-4.5:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cached_tokens":0,"total_tokens":150,"cost":0.01,"created_at":"2026-10-10T02:00:00Z"}`,
		`{"generation_id":"g3","model":"zai/glm-4.5:floor","provider":"OtherProvider","session_id":"s2","tokens_prompt":100,"tokens_completion":50,"cached_tokens":0,"total_tokens":150,"cost":0.01,"created_at":"2026-09-25T01:00:00Z"}`,
		`{"generation_id":"g4","model":"zai/glm-4.5:floor","provider":"OtherProvider","session_id":"s2","tokens_prompt":100,"tokens_completion":50,"cached_tokens":0,"total_tokens":150,"cost":0.01,"created_at":"2026-09-25T02:00:00Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(gensPath, []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := modelsMux(t, res, "", gensPath, subs)
	rec, env := getModels(t, mux, "/api/v1/models?"+modelsWindow)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if env.Data.Providers.FloorRequests != 2 || env.Data.Providers.Adherent != 2 {
		t.Fatalf("adherence = floor:%d adherent:%d, want FloorRequests=2 Adherent=2 (unwindowed records leaked)",
			env.Data.Providers.FloorRequests, env.Data.Providers.Adherent)
	}
}

func TestModelsMultiProjectSpeedFilter(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	completed := 1000.0
	ts := time.Date(2026, 10, 12, 5, 0, 0, 0, time.UTC)
	outTok := int64(100)
	res.SDKObservations = append(res.SDKObservations,
		local.SDKObservation{
			Grain:       "sdk-stream",
			Outcome:     "success",
			Time:        ts,
			Repo:        "gamma",
			Model:       "gamma-only-model",
			Provider:    "openrouter",
			CompletedMS: &completed,
			Tokens:      local.Tokens{Output: local.Token{Value: &outTok}},
		},
		local.SDKObservation{
			Grain:       "sdk-stream",
			Outcome:     "success",
			Time:        ts,
			Repo:        "alpha",
			Model:       "alpha-speed-model",
			Provider:    "openrouter",
			CompletedMS: &completed,
			Tokens:      local.Tokens{Output: local.Token{Value: &outTok}},
		},
	)

	mux := modelsMux(t, res, "", "", subs)
	rec, env := getModels(t, mux, "/api/v1/models?"+modelsWindow+"&grain=sdk&project=alpha&project=beta")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, row := range env.Data.EndpointHealth.Rows {
		if row.ModelFamily == "gamma-only-model" {
			t.Fatalf("multi-project speed filter leaked out-of-scope model %q", row.ModelFamily)
		}
	}

	// Verify modelsSpeedFilter preserves multi-value slices and tag bounds directly.
	t1 := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	f := modelsSpeedFilter(uistate.Scope{
		Projects:  []string{"alpha", "beta"},
		Models:    []string{"m1", "m2"},
		Providers: []string{"p1", "p2"},
	}, modelsResolved{TagSince: t1, TagUntil: t2}, "sdk")
	if len(f.Projects) != 2 || len(f.Models) != 2 || len(f.Providers) != 2 || !f.TagSince.Equal(t1) || !f.TagUntil.Equal(t2) {
		t.Fatalf("modelsSpeedFilter stripped multi-value scope or tag bounds: %+v", f)
	}
}
