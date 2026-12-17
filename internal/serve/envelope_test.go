package serve

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// TestEnvelopeCarriesEveryKey is the plan §7.1 key list, asserted once:
// every key is present even when its value is empty, so "absent" is a
// visible false/[]/null rather than a missing field.
func TestEnvelopeCarriesEveryKey(t *testing.T) {
	asOf := time.Date(2026, 10, 21, 14, 32, 0, 0, time.UTC)
	env := Build(map[string]any{"rows": 1}, Params{
		AsOf:    asOf,
		Profile: "personal",
		Scope:   uistate.Scope{Profile: "personal", Range: uistate.Range24h, Harnesses: []string{"pi"}, Tags: []string{"streamlake-pinned"}},
		Grain:   "sdk", N: 3, NUnit: "sessions",
		RateCardVersion:          "streamlake-floor@2026-10-21",
		SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope:                 []string{"streamlake-pinned"},
		AgentLink:                &AgentLink{CLI: "tokenbadger report --show-cost", Endpoint: "/api/v1/costs/price"},
	})
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"data", "coverage", "warnings", "stale", "matched", "limited",
		"sdk_limited", "partial", "as_of", "profile", "scope", "grain", "n", "n_unit",
		"rate_card_version", "subscription_model_version", "tag_scope", "agent_link",
	} {
		if _, ok := got[key]; !ok {
			t.Errorf("envelope is missing %q", key)
		}
	}
	if got["profile"] != "personal" {
		t.Errorf("profile = %v, want personal", got["profile"])
	}
	if scopeMap, ok := got["scope"].(map[string]any); !ok {
		t.Errorf("scope must be an object, got %T", got["scope"])
	} else if _, ok := scopeMap["harness"].([]any); !ok {
		t.Errorf("scope.harness must be an array, got %T", scopeMap["harness"])
	}
	if got["grain"] != "sdk" || got["n"].(float64) != 3 {
		t.Errorf("grain/n did not survive: %v / %v", got["grain"], got["n"])
	}
	if _, ok := got["coverage"].([]any); !ok {
		t.Errorf("coverage must be an array, got %T", got["coverage"])
	}
}

// TestEnvelopeScopeRoundTrips pins the envelope's scope to the one grammar:
// what a request encoded, the envelope reports back.
func TestEnvelopeScopeRoundTrips(t *testing.T) {
	scope, err := uistate.ParseQuery(map[string][]string{
		"profile": {"all"}, "range": {uistate.RangeToday}, "repo": {"alpha", "beta"},
		"model": {"deepseek-floor"}, "harness": {"pi,claude-code"}, "tag": {"streamlake-pinned"},
		"as_of": {"2026-10-21T00:00:00Z"},
	})
	if err != nil {
		t.Fatal(err)
	}
	env := Build(nil, Params{Profile: scope.Profile, Scope: scope, AsOf: scope.AsOf})
	if env.Profile != "all" {
		t.Errorf("env.Profile = %q, want all", env.Profile)
	}
	view := env.Scope
	if view.Profile != "all" {
		t.Errorf("view.Profile = %q, want all", view.Profile)
	}
	if view.Range != uistate.RangeToday {
		t.Errorf("range = %q, want today", view.Range)
	}
	if len(view.Projects) != 2 || view.Projects[0] != "alpha" {
		t.Errorf("projects = %v", view.Projects)
	}
	if view.AsOf != "2026-10-21T00:00:00Z" {
		t.Errorf("as_of = %q", view.AsOf)
	}
	if len(view.Models) != 1 || view.Models[0] != "deepseek-floor" {
		t.Errorf("models = %v", view.Models)
	}
	if len(view.Harnesses) != 2 || view.Harnesses[0] != "claude-code" || view.Harnesses[1] != "pi" {
		t.Errorf("harnesses = %v", view.Harnesses)
	}
	// The wire form re-parses through the same parser: one grammar.
	round, err := uistate.ParseQuery(map[string][]string{
		"profile": {view.Profile}, "range": {view.Range}, "repo": view.Projects,
		"model": view.Models, "provider": view.Providers, "harness": view.Harnesses,
		"tag": view.Tags, "as_of": {view.AsOf},
	})
	if err != nil {
		t.Fatal(err)
	}
	if round.Profile != scope.Profile || round.Range != scope.Range || len(round.Harnesses) != len(scope.Harnesses) || len(round.Tags) != len(scope.Tags) || !round.AsOf.Equal(scope.AsOf) {
		t.Errorf("scope did not round-trip: %+v vs %+v", round, scope)
	}
}

// TestNilCostSerializesNullNotZero is the null-never-zero rule at the wire:
// an unpriced number is null, and no serializer turns it into 0.
func TestNilCostSerializesNullNotZero(t *testing.T) {
	raw, err := json.Marshal(Build(struct {
		Cost *pricing.Cost `json:"cost"`
	}{Cost: nil}, Params{}))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Data struct {
			Cost *float64 `json:"cost"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Cost != nil {
		t.Fatalf("nil cost became %v", *got.Data.Cost)
	}
	if string(raw) == "" {
		t.Fatal("empty envelope")
	}
}
