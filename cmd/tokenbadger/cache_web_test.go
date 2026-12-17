package main

// Cache endpoint contract tests: the envelope key list, the scope and tag
// filter, the unknown-tag 400 and the no-secrets rule. The endpoint rides the
// shared snapshot cache, so the fixture is injected through the cache's scan
// seam exactly as models_web_test.go does.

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
)

func cacheMux(t *testing.T, res local.Result, tagsPath, generationsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	registerCacheRoutes(mux, cache, tagsPath, generationsPath, func() []pricing.Subscription { return subs })
	return mux
}

// cacheFixtureGenerations writes a generations log whose day-precision
// records are inside the fixture window but older than the freshness bound,
// so the strip must name the log rather than read as zero.
func cacheFixtureGenerations(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	lines := []string{
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","created_at":"2026-10-09T00:00:00Z"}`,
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","created_at":"2026-10-09T00:00:00Z"}`,
		`{"generation_id":"g3","model":"deepseek/deepseek-v4.1-flash:floor","provider":"Together","session_id":"s2","created_at":"2026-10-09T00:00:00Z"}`,
		`{"generation_id":"g4","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s2","created_at":"2026-10-09T00:00:00Z"}`,
	}
	path := filepath.Join(dir, "openrouter_generations.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// cacheFixtureResult is the shared priced fixture plus one pre-tag row, so a
// tag scope has a row to exclude.
func cacheFixtureResult(t *testing.T) local.Result {
	t.Helper()
	res := modelsFixtureResult()
	before, _ := time.Parse(time.RFC3339, "2026-10-01T00:00:00Z")
	input, output, cached := int64(1_000_000), int64(10), int64(0)
	res.Observations = append(res.Observations, local.Observation{
		IdentityKey: "pre-tag", Disposition: "included", Agent: "pi",
		Repo: "alpha", Model: "deepseek-floor", Provider: "streamlake",
		Time: before, Session: "sess-pre",
		Tokens: local.Tokens{
			Input: local.Token{Value: &input}, Output: local.Token{Value: &output},
			CacheRead: local.Token{Value: &cached},
		},
	})
	// A session over the cold-heavy output floor, so the ranking has a row
	// and its hashed key (never the raw id) reaches the payload.
	coldInput, coldOutput, coldCached := int64(1_000), int64(2_000), int64(100)
	inWindow, _ := time.Parse(time.RFC3339, "2026-10-12T05:00:00Z")
	res.Observations = append(res.Observations, local.Observation{
		IdentityKey: "cold-session", Disposition: "included", Agent: "pi",
		Repo: "alpha", Model: "deepseek-floor", Provider: "streamlake",
		Time: inWindow, Session: "sess-cold",
		Tokens: local.Tokens{
			Input: local.Token{Value: &coldInput}, Output: local.Token{Value: &coldOutput},
			CacheRead: local.Token{Value: &coldCached},
		},
	})
	return res
}

type cacheEnvelopeView struct {
	Data     derive.CachePayload `json:"data"`
	Stale    []derive.Stale      `json:"stale"`
	Matched  int                 `json:"matched"`
	Partial  bool                `json:"partial"`
	AsOf     time.Time           `json:"as_of"`
	Grain    string              `json:"grain"`
	N        int                 `json:"n"`
	NUnit    string              `json:"n_unit"`
	TagScope []string            `json:"tag_scope"`
	Agent    struct {
		CLI      string `json:"cli"`
		Endpoint string `json:"endpoint"`
	} `json:"agent_link"`
	RateCardVersion string `json:"rate_card_version"`
}

func getCache(t *testing.T, mux *http.ServeMux, path string) (*httptest.ResponseRecorder, cacheEnvelopeView) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env cacheEnvelopeView
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v\n%s", err, rec.Body.String())
		}
	}
	return rec, env
}

const cacheWindow = "since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z"

// TestCacheEnvelope: every R0 envelope key is present, the one denominator is
// named, n counts additive rows, the generations log is named stale, and the
// agent link reproduces the endpoint.
func TestCacheEnvelope(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	mux := cacheMux(t, res, writeTagFixture(t), cacheFixtureGenerations(t), subs)
	rec, env := getCache(t, mux, "/api/v1/cache?"+cacheWindow)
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
	for _, key := range []string{"bucket_width", "denominator", "buckets", "split", "window",
		"savings", "flapping", "sources", "empty"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("data missing %q", key)
		}
	}
	if env.Data.Denominator != derive.CacheDenominator || env.Data.Window.Denominator != derive.CacheDenominator {
		t.Fatalf("denominator = %q / %q, want %q", env.Data.Denominator, env.Data.Window.Denominator, derive.CacheDenominator)
	}
	if env.NUnit != "rows" || env.N == 0 || env.N != env.Matched {
		t.Fatalf("n_unit=%q n=%d matched=%d", env.NUnit, env.N, env.Matched)
	}
	if env.RateCardVersion != "" {
		t.Fatalf("rate_card_version = %q, want empty when omitted", env.RateCardVersion)
	}
	if len(env.TagScope) != 0 {
		t.Fatalf("tag_scope = %v, want empty", env.TagScope)
	}
	if env.Agent.CLI == "" || !strings.HasPrefix(env.Agent.Endpoint, "/api/v1/cache?") {
		t.Fatalf("agent link = %+v", env.Agent)
	}
	if len(env.Stale) != 1 || env.Stale[0].Source != "openrouter_generations" {
		t.Fatalf("stale = %+v, want the generations log named", env.Stale)
	}
	// The list names the log's newest day too, so a stale log reads as stale
	// in the flapping payload and not only in the strip.
	if env.Data.Flapping.GenerationsAsOf != "2026-10-09T00:00:00Z" {
		t.Fatalf("generations_as_of = %q, want the log's newest day", env.Data.Flapping.GenerationsAsOf)
	}
	if env.Data.Flapping.SessionsTotal != 2 || env.Data.Flapping.SessionsMultiProvider != 1 {
		t.Fatalf("flapping lead = %d/%d, want 2 sessions / 1 multi-provider",
			env.Data.Flapping.SessionsTotal, env.Data.Flapping.SessionsMultiProvider)
	}
	pinnedRec, pinnedEnv := getCache(t, mux, "/api/v1/cache?"+cacheWindow+"&card_version=streamlake-floor@2026-10-21")
	if pinnedRec.Code != http.StatusOK {
		t.Fatalf("pinned status = %d: %s", pinnedRec.Code, pinnedRec.Body.String())
	}
	if pinnedEnv.RateCardVersion != "streamlake-floor@2026-10-21" {
		t.Fatalf("pinned rate_card_version = %q, want streamlake-floor@2026-10-21", pinnedEnv.RateCardVersion)
	}
}

// TestCacheScopeAndTagFilterApplies: the canonical tag scope narrows the
// window and every number, and the pre-tag row is excluded.
func TestCacheScopeAndTagFilterApplies(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	mux := cacheMux(t, res, writeTagFixture(t), cacheFixtureGenerations(t), subs)

	_, untagged := getCache(t, mux, "/api/v1/cache?"+cacheWindow)
	rec, tagged := getCache(t, mux, "/api/v1/cache?"+cacheWindow+"&tag=streamlake-pinned")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if len(tagged.TagScope) != 1 || tagged.TagScope[0] != "streamlake-pinned" {
		t.Fatalf("tag_scope = %v", tagged.TagScope)
	}
	if tagged.Matched >= untagged.Matched {
		t.Fatalf("tagged matched = %d, untagged = %d: the pre-tag row was not excluded",
			tagged.Matched, untagged.Matched)
	}
	if tagged.Data.Window.Input == nil || untagged.Data.Window.Input == nil ||
		*tagged.Data.Window.Input >= *untagged.Data.Window.Input {
		t.Fatalf("tagged input = %v, untagged = %v: the tag window did not narrow the sums",
			tagged.Data.Window.Input, untagged.Data.Window.Input)
	}
}

// TestCacheUnknownTag400: a slug that resolves to no current record is the
// canonical 400, never a silent empty scope.
func TestCacheUnknownTag400(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	mux := cacheMux(t, res, writeTagFixture(t), cacheFixtureGenerations(t), subs)
	rec, _ := getCache(t, mux, "/api/v1/cache?"+cacheWindow+"&tag=no-such-tag")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "unknown_tag") {
		t.Fatalf("body = %s, want unknown_tag", rec.Body.String())
	}
}

// TestCacheNoSecrets: no home path, no raw session id, no prompt/response key
// anywhere in the JSON.
func TestCacheNoSecrets(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	mux := cacheMux(t, res, writeTagFixture(t), cacheFixtureGenerations(t), subs)
	rec, _ := getCache(t, mux, "/api/v1/cache?"+cacheWindow)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, banned := range []string{"/home/", "sess-a", "sess-pre", "prompt", "response", "messages"} {
		if strings.Contains(body, banned) {
			t.Fatalf("payload contains %q", banned)
		}
	}
	if !strings.Contains(body, derive.HashedSessionKey("sess-cold")) {
		t.Fatalf("payload does not carry the hashed session key")
	}
}
