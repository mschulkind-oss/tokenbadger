package main

// The envelope gate (design §6, plan §7.1): every registered /api/v1/
// derivation route answers with the one key list, and the canonical scope
// it parsed is echoed back. The route list is walked, not sampled, so a
// route that forgets the envelope fails here.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// envelopeKeys is the plan §7.1 key list stated once.
var envelopeKeys = []string{
	"data", "coverage", "warnings", "matched", "limited", "sdk_limited",
	"partial", "as_of", "profile", "grain", "rate_card_version", "tag_scope",
	"stale", "scope", "n", "n_unit", "subscription_model_version", "agent_link",
}

// decodeData unwraps the envelope's data block: a test that wants the core
// payload reads data, and an envelope assertion reads the rest.
func decodeData(t *testing.T, body []byte, v any) {
	t.Helper()
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("handler JSON invalid: %v\n%s", err, body)
	}
	if len(env.Data) == 0 {
		t.Fatalf("response carries no data block: %s", body)
	}
	if err := json.Unmarshal(env.Data, v); err != nil {
		t.Fatalf("data block invalid: %v\n%s", err, body)
	}
}

// derivationMux registers every derivation family over one fixture scan, so
// the route list below is the real registration, not a copy of it.
func derivationMux(t *testing.T) *http.ServeMux {
	t.Helper()
	fixture := localfixture.PricedResult()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return fixture },
	}
	tagsPath := writeTagFixture(t)
	subs := func() []pricing.Subscription { return []pricing.Subscription{localfixture.Subscription()} }
	mux := http.NewServeMux()
	registerProjectRoutes(mux, cache, tagsPath, subs)
	registerBriefRoutes(mux, cache, tagsPath, "", subs)
	registerModelRoutes(mux, cache, tagsPath, "", subs)
	registerCacheRoutes(mux, cache, tagsPath, "", subs)
	registerCoordinationRoutes(mux, cache, tagsPath, subs)
	registerSessionRoutes(mux, cache, tagsPath, subs)
	registerCostRoutes(mux, cache, tagsPath, subs)
	registerTagsRoutes(mux, tagsPath)
	return mux
}

// derivationRoutes is every registered /api/v1/ derivation route, with the
// window pinned so the fixture is inside it.
func derivationRoutes() []string {
	window := "since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z"
	return []string{
		"/api/v1/brief?" + window,
		"/api/v1/projects/summary?" + window,
		"/api/v1/models?grain=sdk&" + window,
		"/api/v1/cache?" + window,
		"/api/v1/coordination/rollups?" + window,
		"/api/v1/coordination/runs?" + window,
		"/api/v1/sessions?" + window,
		"/api/v1/costs/price?" + window,
		"/api/v1/tags",
	}
}

// TestEnvelopeOnEveryDerivationRoute is acceptance check 5's machine half:
// every route carries the plan §7.1 key list plus the scope, grain and n it
// actually answered with, and its agent link names the request it came from.
func TestEnvelopeOnEveryDerivationRoute(t *testing.T) {
	mux := derivationMux(t)
	for _, path := range derivationRoutes() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status %d: %s", path, rec.Code, rec.Body.String())
			continue
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Errorf("GET %s: invalid JSON: %v", path, err)
			continue
		}
		for _, key := range envelopeKeys {
			if _, ok := env[key]; !ok {
				t.Errorf("GET %s: envelope is missing %q", path, key)
			}
		}
		scope, ok := env["scope"].(map[string]any)
		if !ok {
			t.Errorf("GET %s: scope is not an object: %v", path, env["scope"])
		} else if _, ok := scope["range"]; !ok {
			t.Errorf("GET %s: scope carries no range: %v", path, scope)
		}
		if grain, _ := env["grain"].(string); grain == "" || grain == "all" {
			t.Errorf("GET %s: grain = %q (an envelope names one grain)", path, grain)
		}
		if unit, _ := env["n_unit"].(string); unit == "" {
			t.Errorf("GET %s: n_unit is empty", path)
		}
		link, ok := env["agent_link"].(map[string]any)
		if !ok {
			t.Errorf("GET %s: agent_link missing", path)
			continue
		}
		if cli, _ := link["cli"].(string); cli == "" {
			t.Errorf("GET %s: agent_link.cli is empty", path)
		}
		want, _ := url.Parse(path)
		got, err := url.Parse(link["endpoint"].(string))
		if err != nil {
			t.Errorf("GET %s: agent_link.endpoint invalid: %v", path, err)
			continue
		}
		if got.Path != want.Path {
			t.Errorf("GET %s: agent_link.endpoint path %q", path, got.Path)
			continue
		}
		for key, values := range want.Query() {
			if got.Query().Get(key) != values[0] {
				t.Errorf("GET %s: agent_link.endpoint drops %s=%q (%s)", path, key, values[0], got.String())
			}
		}
	}
}

// TestScopeRejectedOnEveryDerivationRoute is acceptance checks 1 and 8 on
// the server side: every route obeys the global scope, so `last-seen` and
// an unknown tag are 400s (never silent all-data) and a valid scope is
// echoed in the envelope. Without the scope parsing this test cannot fail
// the right way: the old handlers answered 200 for both.
func TestScopeRejectedOnEveryDerivationRoute(t *testing.T) {
	mux := derivationMux(t)
	paths := []string{
		"/api/v1/brief",
		"/api/v1/projects/summary",
		"/api/v1/models",
		"/api/v1/cache",
		"/api/v1/coordination/rollups",
		"/api/v1/coordination/runs",
		"/api/v1/sessions",
		"/api/v1/costs/price",
	}
	sep := func(path string) string {
		if strings.Contains(path, "?") {
			return "&"
		}
		return "?"
	}
	for _, base := range paths {
		for _, tc := range []struct {
			query, wantErr string
		}{
			{"range=last-seen", "last_seen_client_only"},
			{"tag=no-such-tag", "unknown_tag"},
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, base+sep(base)+tc.query, nil))
			if rec.Code != http.StatusBadRequest {
				t.Errorf("GET %s%s%s status %d, want 400: %s", base, sep(base), tc.query, rec.Code, rec.Body.String())
				continue
			}
			if !strings.Contains(rec.Body.String(), tc.wantErr) {
				t.Errorf("GET %s%s%s error %q, want %q", base, sep(base), tc.query, rec.Body.String(), tc.wantErr)
			}
		}
		// A valid scope is applied and echoed, not dropped.
		query := "range=8h&tag=streamlake-pinned&as_of=2026-10-13T00:00:00Z"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, base+sep(base)+query, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s%s%s status %d, want 200: %s", base, sep(base), query, rec.Code, rec.Body.String())
			continue
		}
		var env struct {
			AsOf  time.Time `json:"as_of"`
			Scope struct {
				Range string   `json:"range"`
				Since string   `json:"since"`
				Tags  []string `json:"tag"`
				AsOf  string   `json:"as_of"`
			} `json:"scope"`
			TagScope []string `json:"tag_scope"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Errorf("GET %s: invalid JSON: %v", base, err)
			continue
		}
		// The 8h preset names the width even with no lower bound pinned, so
		// every route prices 2026-10-12T16:00Z..2026-10-13T00:00Z and reports
		// the preset it applied. The tag's lifetime cannot widen that window;
		// it intersects it.
		wantRange, wantSince := "8h", ""
		if env.Scope.Range != wantRange {
			t.Errorf("GET %s: scope.range = %q, want %q", base, env.Scope.Range, wantRange)
		}
		if env.Scope.Since != wantSince {
			t.Errorf("GET %s: scope.since = %q, want %q", base, env.Scope.Since, wantSince)
		}
		if len(env.Scope.Tags) != 1 || env.Scope.Tags[0] != "streamlake-pinned" {
			t.Errorf("GET %s: scope.tag = %v, want the requested tag", base, env.Scope.Tags)
		}
		if len(env.TagScope) != 1 || env.TagScope[0] != "streamlake-pinned" {
			t.Errorf("GET %s: tag_scope = %v", base, env.TagScope)
		}
		if env.Scope.AsOf != "2026-10-13T00:00:00Z" {
			t.Errorf("GET %s: scope.as_of = %q, want the pinned instant", base, env.Scope.AsOf)
		}
	}
}

// TestPinnedWindowScopeOnEveryRoute: `since`/`as_of` with no `range` token is
// the shape an agent copies from the CLI, and `uistate` parses it into the
// default 24h preset with only `as_of` pinned. The handlers filter on the
// pinned bounds, so the envelope must report those bounds — `range=custom`
// with `since` — or the scope block prices 7d of rows as a 24h window (the
// misreport 3010d50 fixed for the Brief). A preset whose own width the handler
// applied keeps its name, so `range=8h` is not relabelled.
func TestPinnedWindowScopeOnEveryRoute(t *testing.T) {
	mux, _ := scopeMux(t, localfixture.PricedResult())
	for _, path := range []string{"/api/v1/projects/summary", "/api/v1/costs/price"} {
		for _, tc := range []struct {
			query, wantRange, wantSince, wantAsOf string
		}{
			// Pinned lower bound: the window the handler priced, spelled the
			// way the CLI spells it.
			{"since=2026-10-10T00:00:00Z&as_of=2026-10-12T08:00:00Z", "custom", "2026-10-10T00:00:00Z", "2026-10-12T08:00:00Z"},
			// A preset keeps its own name: range plus as_of already names it.
			{"range=8h&as_of=2026-10-12T08:00:00Z", "8h", "", "2026-10-12T08:00:00Z"},
		} {
			env := scopeProbe(t, mux, path, tc.query)
			if env.Matched == 0 {
				t.Errorf("GET %s?%s: matched = 0, so no window was priced", path, tc.query)
			}
			if env.Scope.Range != tc.wantRange {
				t.Errorf("GET %s?%s: scope.range = %q, want %q", path, tc.query, env.Scope.Range, tc.wantRange)
			}
			if env.Scope.Since != tc.wantSince {
				t.Errorf("GET %s?%s: scope.since = %q, want %q", path, tc.query, env.Scope.Since, tc.wantSince)
			}
			if env.Scope.AsOf != tc.wantAsOf {
				t.Errorf("GET %s?%s: scope.as_of = %q, want %q", path, tc.query, env.Scope.AsOf, tc.wantAsOf)
			}
		}
	}
}

// TestNamedRangeWithAsOfOnlyPricesThatWidth: `range=8h&as_of=X` names a width
// and no lower bound, so the handler must price X-8h..X (PA-12) and report the
// preset it applied. Before the fix the bound branch left `since` open: every
// fixture row priced, while the envelope claimed `8h` with `since:""` — a
// report of a window the handler never used. The same request with the width
// spelled as `since` prices the same rows; the open `as_of`-only window prices
// strictly more, which is the exclusion this asserts.
func TestNamedRangeWithAsOfOnlyPricesThatWidth(t *testing.T) {
	fixture := localfixture.PricedResult()
	mux, _ := scopeMux(t, fixture)
	const since, asOf = "2026-10-12T00:00:00Z", "2026-10-12T08:00:00Z"

	inWindow := 0
	for _, o := range fixture.Observations {
		if !o.Time.Before(scopeAt(t, since)) && !o.Time.After(scopeAt(t, asOf)) {
			inWindow++
		}
	}
	if inWindow == 0 || inWindow == len(fixture.Observations) {
		t.Fatalf("fixture cannot distinguish the window: %d of %d rows inside", inWindow, len(fixture.Observations))
	}

	for _, path := range []string{"/api/v1/brief", "/api/v1/projects/summary", "/api/v1/costs/price"} {
		preset := scopeProbe(t, mux, path, "range=8h&as_of="+asOf)
		pinned := scopeProbe(t, mux, path, "since="+since+"&as_of="+asOf)
		open := scopeProbe(t, mux, path, "as_of="+asOf)

		if preset.Matched != inWindow {
			t.Errorf("GET %s?range=8h&as_of=%s: matched = %d, want the %d rows in %s..%s",
				path, asOf, preset.Matched, inWindow, since, asOf)
		}
		if preset.Matched != pinned.Matched {
			t.Errorf("GET %s: range+as_of priced %d rows, the same window spelled as since priced %d",
				path, preset.Matched, pinned.Matched)
		}
		if open.Matched <= preset.Matched {
			t.Errorf("GET %s: the open as_of-only window priced %d rows, not more than the 8h window's %d",
				path, open.Matched, preset.Matched)
		}
		if preset.Scope.Range != "8h" || preset.Scope.Since != "" || preset.Scope.AsOf != asOf {
			t.Errorf("GET %s?range=8h&as_of=%s: scope = %+v, want range 8h, no since, as_of %s",
				path, asOf, preset.Scope, asOf)
		}
		if pinned.Scope.Range != "custom" || pinned.Scope.Since != since {
			t.Errorf("GET %s?since=%s: scope = %+v, want range custom, since %s", path, since, pinned.Scope, since)
		}
	}
}

// scopeScope is the envelope fields a window claim is made of.
type scopeScope struct {
	Range string `json:"range"`
	Since string `json:"since"`
	AsOf  string `json:"as_of"`
}

// scopeEnv is the envelope slice these tests read: what was priced and what
// the payload says was priced.
type scopeEnv struct {
	Matched int        `json:"matched"`
	Scope   scopeScope `json:"scope"`
}

// scopeMux registers the three consumers that price a window from one scope,
// over one fixture and one tag store.
func scopeMux(t *testing.T, fixture local.Result) (*http.ServeMux, string) {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return fixture },
	}
	tagsPath := writeTagFixture(t)
	subs := func() []pricing.Subscription { return []pricing.Subscription{localfixture.Subscription()} }
	mux := http.NewServeMux()
	registerProjectRoutes(mux, cache, tagsPath, subs)
	registerCostRoutes(mux, cache, tagsPath, subs)
	registerBriefRoutes(mux, cache, tagsPath, "", subs)
	return mux, tagsPath
}

func scopeProbe(t *testing.T, mux *http.ServeMux, path, query string) scopeEnv {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s?%s status %d: %s", path, query, rec.Code, rec.Body.String())
	}
	var env scopeEnv
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("GET %s?%s: invalid JSON: %v", path, query, err)
	}
	return env
}

// TestEnvelopeOnRetainedQuotaDiagnosticRoutes proves criterion 1: all seven
// retained quota/doctor diagnostic endpoints emit internal/serve envelopes.
func TestEnvelopeOnRetainedQuotaDiagnosticRoutes(t *testing.T) {
	handler := setupTestWebHandler(t)
	routes := []string{
		"/api/v1/system/doctor",
		"/api/v1/quota/current",
		"/api/v1/quota/edges",
		"/api/v1/quota/analysis?plan=metamuse-coder",
		"/api/v1/quota/correlate",
		"/api/v1/quota/cache-lifetimes?vendor=meta",
		"/api/v1/quota/sources",
	}
	for _, path := range routes {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status %d: %s", path, rec.Code, rec.Body.String())
			continue
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Errorf("GET %s: invalid JSON: %v", path, err)
			continue
		}
		for _, key := range envelopeKeys {
			if _, ok := env[key]; !ok {
				t.Errorf("GET %s: envelope missing %q", path, key)
			}
		}
	}
}

func scopeAt(t *testing.T, ts string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatalf("bad fixture timestamp %q: %v", ts, err)
	}
	return parsed.UTC()
}
