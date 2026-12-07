// Performance web API tests (P3): handler JSON == core JSON for the same
// fixture and filter (the Explore parity pattern extended to the five
// performance sections), bad-param 400s, snapshot headers on scan-backed
// sections, and structured not_fetched for missing upstream logs.
package main

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func perfWebFixture() local.Result {
	f := func(n int64) *int64 { return &n }
	tok := func(v int64) local.Token { return local.Token{Value: f(v), Fidelity: "observed"} }
	mk := func(i int, ms float64) local.SDKObservation {
		t, _ := time.Parse(time.RFC3339, "2026-10-10T01:00:00Z")
		fc := 400.0
		return local.SDKObservation{
			Key: "k", Grain: "sdk_stream_invocation", Model: "m1", Provider: "openrouter", Repo: "alpha",
			Disposition: "included", Outcome: "success",
			Time:           t.Add(time.Duration(i) * time.Minute).UTC(),
			CompletedMS:    &ms,
			FirstContentMS: &fc,
			Tokens: local.Tokens{
				Input: tok(1000), Output: tok(200), CacheRead: tok(100),
				CacheWrite: tok(0), Reasoning: tok(0), Total: tok(1300),
			},
		}
	}
	rows := make([]local.SDKObservation, 0, 6)
	for i, ms := range []float64{2000, 2100, 2200, 2300, 2400, 2500} {
		rows = append(rows, mk(i, ms))
	}
	return local.Result{SDKObservations: rows}
}

func withPerfWebFixture(t *testing.T) {
	t.Helper()
	old := exploreScan
	exploreScan = func(cacheDir string) local.Result { return perfWebFixture() }
	t.Cleanup(func() { exploreScan = old })
}

func getPerf(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestPerformanceWebSpeedParityWithCore(t *testing.T) {
	withPerfWebFixture(t)
	handler := setupTestWebHandler(t)
	path := "/api/v1/performance/speed?grain=sdk"
	rec := getPerf(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.SpeedProfile
	decodeData(t, rec.Body.Bytes(), &httpOut)
	coreOut, err := aggregate.BuildSpeedProfile(perfWebFixture(), aggregate.SpeedFilter{Grain: "sdk"})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if httpOut.SchemaVersion != aggregate.PerformanceSchemaVersion || len(httpOut.Rows) == 0 {
		t.Fatalf("unexpected speed profile: %s", hj)
	}
	if rec.Header().Get("X-Snapshot-At") == "" {
		t.Fatalf("speed response missing X-Snapshot-At")
	}
}

func TestPerformanceWebContextParityWithCore(t *testing.T) {
	withPerfWebFixture(t)
	handler := setupTestWebHandler(t)
	path := "/api/v1/performance/context?grain=sdk"
	rec := getPerf(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.ContextEffect
	decodeData(t, rec.Body.Bytes(), &httpOut)
	coreOut, err := aggregate.BuildContextEffect(perfWebFixture(), aggregate.SpeedFilter{Grain: "sdk"})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if len(httpOut.Cohorts) == 0 || len(httpOut.Bins) != 5 {
		t.Fatalf("unexpected context effect: %s", hj)
	}
	if rec.Header().Get("X-Snapshot-At") == "" {
		t.Fatalf("context response missing X-Snapshot-At")
	}
}

func TestPerformanceWebTTFTParityWithCore(t *testing.T) {
	withPerfWebFixture(t)
	handler := setupTestWebHandler(t)
	path := "/api/v1/performance/ttft?grain=sdk"
	rec := getPerf(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.TTFTDecomposition
	decodeData(t, rec.Body.Bytes(), &httpOut)
	coreOut, err := aggregate.BuildTTFTDecomposition(perfWebFixture(), aggregate.SpeedFilter{Grain: "sdk"})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if len(httpOut.Grains) == 0 || len(httpOut.Grains[0].Rows) == 0 {
		t.Fatalf("unexpected ttft decomposition: %s", hj)
	}
	if rec.Header().Get("X-Snapshot-At") == "" {
		t.Fatalf("ttft response missing X-Snapshot-At")
	}
}

func TestPerformanceWebSpeedRepoFilter(t *testing.T) {
	withPerfWebFixture(t)
	handler := setupTestWebHandler(t)
	// Fixture rows carry Repo "alpha": exact match keeps them ...
	rec := getPerf(t, handler, "/api/v1/performance/speed?grain=sdk&repo=alpha")
	if rec.Code != http.StatusOK {
		t.Fatalf("repo=alpha status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var hit aggregate.SpeedProfile
	decodeData(t, rec.Body.Bytes(), &hit)
	if len(hit.Rows) == 0 {
		t.Fatalf("repo=alpha should keep fixture rows: %s", rec.Body.String())
	}
	// ... while a non-matching repo filters everything out (parity with --repo).
	rec = getPerf(t, handler, "/api/v1/performance/speed?grain=sdk&repo=no-such-repo")
	if rec.Code != http.StatusOK {
		t.Fatalf("repo=no-such-repo status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var miss aggregate.SpeedProfile
	decodeData(t, rec.Body.Bytes(), &miss)
	if len(miss.Rows) != 0 {
		t.Fatalf("repo=no-such-repo should filter all rows: %s", rec.Body.String())
	}
}

func TestPerformanceWebTTFTAndBadParams(t *testing.T) {
	withPerfWebFixture(t)
	handler := setupTestWebHandler(t)
	rec := getPerf(t, handler, "/api/v1/performance/ttft?grain=sdk")
	if rec.Code != http.StatusOK {
		t.Fatalf("ttft status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var ttft aggregate.TTFTDecomposition
	decodeData(t, rec.Body.Bytes(), &ttft)
	if rec.Header().Get("X-Snapshot-At") == "" {
		t.Fatalf("ttft response missing X-Snapshot-At")
	}
	for path, want := range map[string]string{
		"/api/v1/performance/speed?grain=bogus":                                           "grain",
		"/api/v1/performance/context?since=not-a-time":                                    "timestamp_invalid",
		"/api/v1/performance/ttft?era=bogus":                                              "era",
		"/api/v1/performance/providers?era=bogus":                                         "era",
		"/api/v1/performance/matrix?grain=bogus":                                          "grain",
		"/api/v1/performance/speed?since=2026-10-12T00:00:00Z&as_of=2026-10-10T00:00:00Z": "since_not_before_as_of",
	} {
		rec := getPerf(t, handler, path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status %d; expected 400", path, rec.Code)
			continue
		}
		var obj map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &obj); err != nil || obj["error"] == "" {
			t.Errorf("GET %s: want JSON {error}, got %q", path, rec.Body.String())
			continue
		}
		if !strings.Contains(strings.ToLower(obj["error"]), strings.ToLower(want)) {
			t.Errorf("GET %s: error %q should mention %q", path, obj["error"], want)
		}
	}
}

func TestPerformanceWebProvidersOnFixtureLogs(t *testing.T) {
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	handler := servePerformanceProviders(durable, "")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/performance/providers?era=era2", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("providers status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var httpOut aggregate.ProvidersSection
	decodeData(t, rec.Body.Bytes(), &httpOut)
	if httpOut.Status != "ok" || httpOut.Switching == nil {
		t.Fatalf("expected ok providers section: %s", rec.Body.String())
	}
	if httpOut.Switching.SessionsWithMultipleProviders != 0 || httpOut.Switching.Sessions != 1 {
		t.Fatalf("era2 view should see 1 single-provider session: %+v", httpOut.Switching)
	}
}

func TestPerformanceWebProvidersMatrixNotFetched(t *testing.T) {
	handler := setupTestWebHandler(t)
	for section, cmd := range map[string]string{
		"providers": "tokenbadger openrouter sync",
		"matrix":    "tokenbadger openrouter timing",
	} {
		rec := getPerf(t, handler, "/api/v1/performance/"+section)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status %d; expected 200", section, rec.Code)
		}
		var v map[string]any
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("%s: not JSON: %v", section, err)
		}
		if err := json.Unmarshal(env.Data, &v); err != nil {
			t.Fatalf("%s: data block not JSON: %v", section, err)
		}
		if v["status"] != "not_fetched" || v["reason"] == "" {
			t.Fatalf("%s: not a structured not_fetched section: %s", section, rec.Body.String())
		}
		if c, _ := v["command"].(string); !strings.Contains(c, cmd) {
			t.Fatalf("%s: missing fetch command, got %q", section, c)
		}
	}
}

func TestPerformanceWebMatrixOnFixtureLogs(t *testing.T) {
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	handler := servePerformanceMatrix(durable, "")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/performance/matrix?era=era2", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("matrix status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var httpOut aggregate.MatrixSection
	decodeData(t, rec.Body.Bytes(), &httpOut)
	if httpOut.Status != "ok" || len(httpOut.Cells) == 0 {
		t.Fatalf("expected ok matrix section with cells: %s", rec.Body.String())
	}
	// The upstream cache hit rate rides on the timing cell, per day and
	// aggregated; the payload must carry it, not just the CLI text.
	tc := httpOut.Cells[0].Timing
	if tc == nil || tc.CacheHitRate == nil {
		t.Fatalf("matrix payload must carry the upstream cache hit rate: %s", rec.Body.String())
	}
	// Request-weighted mean over the fixture: (0.98x50 + 0.97x60) / 110.
	wantRate := (0.98*50 + 0.97*60) / 110.0
	if tc.CacheHitRate == nil || math.Abs(*tc.CacheHitRate-wantRate) > 1e-12 || len(tc.CacheDays) != 2 {
		t.Fatalf("matrix cache payload wrong: %+v want %v", tc, wantRate)
	}
	if tc.CacheAggregation != provider.CacheAggregationNote {
		t.Fatalf("matrix payload must name the cache combine rule: %+v", tc)
	}
	if tc.CacheDays[0].Requests != 50 || tc.CacheDays[1].Requests != 60 {
		t.Fatalf("per-day weights must ride the payload: %+v", tc.CacheDays)
	}
	// Providers/matrix read log files: no evidence scan, no snapshot header.
	if rec.Header().Get("X-Snapshot-At") != "" {
		t.Fatalf("matrix must not carry X-Snapshot-At (no scan)")
	}
}

func TestPerformanceWebMatrixCacheTokens(t *testing.T) {
	// The generations-grain cached/uncached prompt-token split must ride the
	// matrix payload, with unknown records counted rather than imputed.
	durable := t.TempDir()
	writeCacheTokensFixture(t, durable)
	handler := servePerformanceMatrix(durable, "")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/performance/matrix?era=era2", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("matrix status %d; expected 200 (%s)", rec.Code, rec.Body.String())
	}
	var httpOut aggregate.MatrixSection
	decodeData(t, rec.Body.Bytes(), &httpOut)
	if httpOut.Status != "ok" || len(httpOut.Cells) != 1 {
		t.Fatalf("expected one ok cell: %s", rec.Body.String())
	}
	ct := httpOut.Cells[0].CacheTokens
	if ct == nil {
		t.Fatalf("matrix payload must carry the generations-grain token split: %s", rec.Body.String())
	}
	if ct.CachedTokens != 1300 || ct.PromptTokens != 1500 || ct.UncachedPromptTokens != 200 {
		t.Fatalf("split wrong: %+v", ct)
	}
	if ct.Records != 2 || ct.UnknownRecords != 1 {
		t.Fatalf("unknown records must be counted, not imputed: %+v", ct)
	}
	if !strings.Contains(ct.Source, "not a live analytics fetch") {
		t.Fatalf("the split must name its source as a generations sync, got %q", ct.Source)
	}
	// The timing cell keeps its own upstream rate: the two grains stay apart.
	tc := httpOut.Cells[0].Timing
	wantRate := (0.98*50 + 0.97*60) / 110.0
	if tc == nil || tc.CacheHitRate == nil || math.Abs(*tc.CacheHitRate-wantRate) > 1e-12 {
		t.Fatalf("upstream cache rate must stay the request-weighted timing value: %+v", tc)
	}
}
