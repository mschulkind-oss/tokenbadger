package provider

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSelectTimingMetricsByName(t *testing.T) {
	available := []string{
		"request_count", "total_usage", "tokens_prompt",
		"avg_throughput", "time_to_first_token",
		"generation_time", "cache_hit_rate",
	}
	sel, err := SelectTimingMetrics(available)
	if err != nil {
		t.Fatalf("select failed: %v", err)
	}
	if sel.Throughput != "avg_throughput" || sel.TTFT != "time_to_first_token" ||
		sel.GenerationTime != "generation_time" || sel.CacheHitRate != "cache_hit_rate" {
		t.Fatalf("unexpected selection: %+v", sel)
	}
	// p50 preferred over avg when both advertised.
	sel2, err := SelectTimingMetrics([]string{
		"avg_throughput", "throughput_p50", "ttft",
		"generation_time", "cache_hit_rate",
	})
	if err != nil {
		t.Fatalf("select failed: %v", err)
	}
	if sel2.Throughput != "throughput_p50" {
		t.Fatalf("expected p50 throughput preference, got %q", sel2.Throughput)
	}
}

func TestSelectTimingMetricsFailSoft(t *testing.T) {
	_, err := SelectTimingMetrics([]string{"request_count", "total_usage"})
	if err == nil {
		t.Fatal("expected fail-soft error when timing metrics absent")
	}
	for _, want := range []string{"throughput", "time_to_first_token", "generation_time", "cache_hit_rate"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error should name missing class %q, got: %v", want, err)
		}
	}
}

func TestParseAnalyticsMetaShapes(t *testing.T) {
	objPayload := map[string]any{"data": map[string]any{"metrics": []any{
		map[string]any{"name": "avg_throughput"},
		map[string]any{"id": "time_to_first_token"},
	}}}
	names, _, err := ParseAnalyticsMeta(objPayload)
	if err != nil {
		t.Fatalf("object shape failed: %v", err)
	}
	if len(names) != 2 {
		t.Fatalf("expected 2 names, got %v", names)
	}
	strPayload := map[string]any{"metrics": []any{"generation_time", "cache_hit_rate"}}
	names, _, err = ParseAnalyticsMeta(strPayload)
	if err != nil || len(names) != 2 {
		t.Fatalf("string shape failed: %v %v", names, err)
	}
	if _, _, err = ParseAnalyticsMeta(map[string]any{}); err == nil {
		t.Fatal("expected error for metric-less meta")
	}
}

func switchingFixture() []*UpstreamGeneration {
	ts := func(s string) time.Time {
		t, _ := time.Parse(time.RFC3339, s)
		return t
	}
	return []*UpstreamGeneration{
		{GenerationID: "e1a", SessionID: "sess-era1", Model: "deepseek/deepseek-v4.1-flash", Provider: "Together", CreatedAt: ts("2026-10-06T10:00:00Z"), Cost: 0.001},
		{GenerationID: "e1b", SessionID: "sess-era1", Model: "deepseek/deepseek-v4.1-flash", Provider: "Fireworks", CreatedAt: ts("2026-10-06T10:01:00Z"), Cost: 0.002},
		{GenerationID: "e1c", SessionID: "sess-era1", Model: "deepseek/deepseek-v4.1-flash", Provider: "Fireworks", CreatedAt: ts("2026-10-06T10:02:00Z"), Cost: 0.001},
		{GenerationID: "e2a", SessionID: "sess-era2", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: ts("2026-10-08T10:00:00Z"), Cost: 0.001},
		{GenerationID: "e2b", SessionID: "sess-era2", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: ts("2026-10-08T10:01:00Z"), Cost: 0.001},
		{GenerationID: "e2c", SessionID: "sess-era2b", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: ts("2026-10-08T11:00:00Z"), Cost: 0.001},
		// Era boundary: exactly at cutoff belongs to era2.
		{GenerationID: "e2d", SessionID: "sess-boundary", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: EraCutoff, Cost: 0.001},
		{GenerationID: "nonad", SessionID: "", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: ts("2026-10-08T12:00:00Z"), Cost: 0.001},
		{GenerationID: "nonad2", SessionID: "", Model: "deepseek/deepseek-v4.1-flash", Provider: "Together", CreatedAt: ts("2026-10-06T12:00:00Z"), Cost: 0.001},
	}
}

func TestAnalyzeSwitchingEraSplit(t *testing.T) {
	gens := switchingFixture()
	era1 := AnalyzeSwitching(gens, Era1)
	if era1.Sessions != 1 || era1.TotalSwitches != 1 || era1.SessionsWithMultipleProviders != 1 {
		t.Fatalf("era1 mismatch: %+v", era1)
	}
	if era1.EmptySessionCount != 1 {
		t.Fatalf("era1 should exclude+count 1 empty session id, got %d", era1.EmptySessionCount)
	}
	era2 := AnalyzeSwitching(gens, Era2)
	if era2.Sessions != 3 {
		t.Fatalf("era2 should see 3 sessions incl boundary, got %d", era2.Sessions)
	}
	if era2.TotalSwitches != 0 || era2.SessionsWithMultipleProviders != 0 {
		t.Fatalf("era2 expects ~0 switches, got %+v", era2)
	}
	if era2.EmptySessionCount != 1 {
		t.Fatalf("era2 should exclude+count 1 empty session id, got %d", era2.EmptySessionCount)
	}
	if era2.Adherence.TotalFloorRequests != 4 || era2.Adherence.StreamLakeCount != 4 {
		t.Fatalf("era2 adherence should be 4/4 StreamLake, got %+v", era2.Adherence)
	}
	all := AnalyzeSwitching(gens, EraAll)
	if all.Sessions != 4 || all.EmptySessionCount != 2 {
		t.Fatalf("era all mismatch: %+v", all)
	}
}

func TestAnalyzeSwitchingShares(t *testing.T) {
	gens := switchingFixture()
	stats := AnalyzeSwitching(gens, Era1)
	if len(stats.ProviderShare) == 0 {
		t.Fatal("expected provider share cells")
	}
	var total float64
	for _, c := range stats.ProviderShare {
		if c.Day != "2026-10-06" {
			t.Fatalf("unexpected share day %q", c.Day)
		}
		total += c.Share
	}
	if total < 0.999 || total > 1.001 {
		t.Fatalf("day/model shares should sum to 1, got %f", total)
	}
}

func TestBuildUpstreamMatrixSourcesSeparate(t *testing.T) {
	sel := TimingMetricSelection{
		Throughput: "avg_throughput", TTFT: "time_to_first_token",
		GenerationTime: "generation_time", CacheHitRate: "cache_hit_rate",
	}
	timing := []UpstreamTimingRow{
		{Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-08", Requests: 50,
			Values: map[string]float64{"avg_throughput": 90, "time_to_first_token": 0.4, "generation_time": 1.2, "cache_hit_rate": 0.98}},
		{Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-09", Requests: 60,
			Values: map[string]float64{"avg_throughput": 100, "time_to_first_token": 0.5, "generation_time": 1.1, "cache_hit_rate": 0.97}},
		{Provider: "Together", Model: "deepseek/deepseek-v4.1-flash", Day: "2026-10-06", Requests: 2,
			Values: map[string]float64{"avg_throughput": 40, "time_to_first_token": 1.4, "generation_time": 3.0, "cache_hit_rate": 0.2}},
	}
	cells := BuildUpstreamMatrix(timing, switchingFixture(), sel, EraAll, 5).Cells
	if len(cells) == 0 {
		t.Fatal("expected matrix cells")
	}
	byKey := map[string]UpstreamMatrixCell{}
	for _, c := range cells {
		byKey[c.ModelFamily+"\x00"+c.Provider] = c
	}
	sl, ok := byKey["deepseek-v4.1-flash\x00StreamLake"]
	if !ok || sl.Timing == nil || sl.Generations == nil {
		t.Fatalf("StreamLake cell should carry both labeled sources: %+v", sl)
	}
	if sl.Timing.Requests != 110 || sl.Timing.DaysCovered != 2 {
		t.Fatalf("timing agg wrong: %+v", sl.Timing)
	}
	if sl.Timing.Source == sl.Generations.Source {
		t.Fatal("timing and generation sources must stay labeled separately")
	}
	if sl.Status != "ok" {
		t.Fatalf("well-fed cell should be ok, got %q", sl.Status)
	}
	tg, ok := byKey["deepseek-v4.1-flash\x00Together"]
	if !ok {
		t.Fatal("expected Together cell")
	}
	if tg.Status != "insufficient_data" {
		t.Fatalf("2-request cell should be insufficient_data, got %+v", tg)
	}
	// Era2 default view must not contain Era 1 Together timing.
	era2 := BuildUpstreamMatrix(timing, switchingFixture(), sel, Era2, 5)
	for _, c := range era2.Cells {
		if strings.EqualFold(c.Provider, "Together") && c.Timing != nil {
			t.Fatalf("era2 view must not carry Era 1 Together timing: %+v", c)
		}
	}
}

func TestTimingLogMergeAndPrivatePerms(t *testing.T) {
	dir := t.TempDir()
	rows := []UpstreamTimingRow{
		{Provider: "StreamLake", Model: "m", Day: "2026-10-09", Requests: 3, Values: map[string]float64{"a": 1}},
		{Provider: "StreamLake", Model: "m", Day: "2026-10-08", Requests: 5, Values: map[string]float64{"a": 2}},
	}
	n, err := mergeTimingLog(dir, rows)
	if err != nil || n != 2 {
		t.Fatalf("merge failed: %v %d", err, n)
	}
	// Overwrite one key + add one key.
	n, err = mergeTimingLog(dir, []UpstreamTimingRow{
		{Provider: "StreamLake", Model: "m", Day: "2026-10-09", Requests: 9, Values: map[string]float64{"a": 3}},
		{Provider: "Other", Model: "m", Day: "2026-10-09", Requests: 1, Values: map[string]float64{"a": 4}},
	})
	if err != nil || n != 3 {
		t.Fatalf("re-merge failed: %v %d", err, n)
	}
	stored := ReadTimingLog(dir)
	if len(stored) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(stored))
	}
	if stored[0].Provider != "Other" || stored[1].Day != "2026-10-08" || stored[2].Requests != 9 {
		t.Fatalf("rows not sorted/merged by provider x model x day: %+v", stored)
	}
	fi, err := os.Stat(filepath.Join(dir, TimingLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("timing log must be private (0600), got %o", fi.Mode().Perm())
	}
}

func TestTimingLogNeverStoresCredentials(t *testing.T) {
	dir := t.TempDir()
	secret := "sk-or-fake-secret-12345"
	_, err := mergeTimingLog(dir, []UpstreamTimingRow{
		{Provider: "StreamLake", Model: "m", Day: "2026-10-09", Requests: 1, Values: map[string]float64{"avg_throughput": 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, TimingLogFile))
	if strings.Contains(string(data), secret) {
		t.Fatal("timing log must never contain credential values")
	}
	// Sync path must not persist the key either: run against a mock server
	// with the secret as the management key and grep the durable dir.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/analytics/meta":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"metrics": []any{
				"request_count", "avg_throughput", "time_to_first_token", "generation_time", "cache_hit_rate"}}})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"provider": "StreamLake", "model": "m", "created_at__day": "2026-10-09 00:00:00",
					"request_count": 4, "avg_throughput": 90.0, "time_to_first_token": 0.4,
					"generation_time": 1.1, "cache_hit_rate": 0.98}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	_, err = SyncUpstreamTiming(context.Background(), TimingSyncOptions{
		Days: 3, DurableDir: dir, OpenRouterURL: ts.URL,
		Lookup: func(k string) string {
			if k == "OPENROUTER_MANAGEMENT_KEY" {
				return secret
			}
			return ""
		},
		Client: ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if strings.Contains(string(b), secret) {
			t.Fatalf("durable file %s contains credential value", e.Name())
		}
	}
}

func TestSyncUpstreamTimingNoAuth(t *testing.T) {
	_, err := SyncUpstreamTiming(context.Background(), TimingSyncOptions{
		Days: 3, DurableDir: t.TempDir(),
		Lookup: func(k string) string { return "" },
	})
	var noAuth *NoUpstreamKeyError
	if !errors.As(err, &noAuth) {
		t.Fatalf("expected *NoUpstreamKeyError, got %v", err)
	}
	if !strings.Contains(err.Error(), "not_fetched") || !strings.Contains(err.Error(), "tokenbadger openrouter timing --days 3") {
		t.Fatalf("typed error must carry not_fetched + exact command, got: %v", err)
	}
}

func TestSyncUpstreamTimingRequiresManagementKey(t *testing.T) {
	var called atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		http.Error(w, "unexpected", http.StatusUnauthorized)
	}))
	defer ts.Close()

	_, err := SyncUpstreamTiming(context.Background(), TimingSyncOptions{
		Days: 3, DurableDir: t.TempDir(), OpenRouterURL: ts.URL, Client: ts.Client(),
		Lookup: func(k string) string {
			if k == "OPENROUTER_API_KEY" {
				return "api-key-only"
			}
			return ""
		},
	})
	var noAuth *NoUpstreamKeyError
	if !errors.As(err, &noAuth) {
		t.Fatalf("expected *NoUpstreamKeyError without management key, got %v", err)
	}
	if called.Load() {
		t.Fatal("management-only analytics endpoint called with an ordinary API key")
	}
}

func TestFetchUpstreamTimingStrictness(t *testing.T) {
	sel := TimingMetricSelection{
		Throughput: "avg_throughput", TTFT: "time_to_first_token",
		GenerationTime: "generation_time", CacheHitRate: "cache_hit_rate",
	}
	row := map[string]any{
		"provider": "StreamLake", "model": "m", "created_at__day": "2026-10-09 00:00:00",
		"request_count": 4, "avg_throughput": 90.0, "time_to_first_token": 0.4,
		"generation_time": 1.1, "cache_hit_rate": 0.98,
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/analytics/query" {
			http.NotFound(w, r)
			return
		}
		// Truncated page must be rejected.
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": true, "row_count": 1},
			"data":     []any{row}}})
	}))
	defer ts.Close()
	_, err := FetchUpstreamTiming(context.Background(), ts.Client(), ts.URL, "k", sel,
		time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 11, 0, 0, 0, 0, time.UTC))
	if err == nil || !strings.Contains(err.Error(), "incomplete_provider_data") {
		t.Fatalf("expected strict truncated rejection, got %v", err)
	}
}

func TestAnalyzeSwitchingDayPrecisionCaveat(t *testing.T) {
	midnight, _ := time.Parse("2006-01-02", "2026-10-08")
	gens := []*UpstreamGeneration{
		{GenerationID: "d1", SessionID: "day-sess", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", CreatedAt: midnight},
		{GenerationID: "d2", SessionID: "day-sess", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "Together", CreatedAt: midnight},
	}
	stats := AnalyzeSwitching(gens, Era2)
	if stats.SessionsWithMultipleProviders != 1 {
		t.Fatalf("order-free multi-provider must be 1, got %+v", stats)
	}
	if stats.DayPrecisionRecords != 2 {
		t.Fatalf("expected 2 day-precision records, got %+v", stats)
	}
	if !strings.Contains(stats.SwitchesCaveat, "order-dependent lower-bound") {
		t.Fatalf("switches must carry the order caveat, got %q", stats.SwitchesCaveat)
	}
}

func TestAnalyzeSwitchingAdherenceZeroZeroNull(t *testing.T) {
	ts := func(s string) time.Time {
		tm, _ := time.Parse(time.RFC3339, s)
		return tm
	}
	gens := []*UpstreamGeneration{
		{GenerationID: "n1", SessionID: "s", Model: "deepseek/deepseek-v4.1-flash", Provider: "Together", CreatedAt: ts("2026-10-06T10:00:00Z")},
	}
	stats := AnalyzeSwitching(gens, Era1)
	if stats.Adherence.TotalFloorRequests != 0 {
		t.Fatalf("expected 0 floor requests, got %+v", stats.Adherence)
	}
	if stats.Adherence.AdherenceRate != nil {
		t.Fatalf("0/0 adherence must be null, never 100%%, got %v", *stats.Adherence.AdherenceRate)
	}
	b, _ := json.Marshal(stats.Adherence)
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if rate, ok := v["adherence_rate"]; !ok || rate != nil {
		t.Fatalf("JSON adherence_rate must be explicit null, got %v", v)
	}
}

func TestAnalyzeSwitchingSpanningSessions(t *testing.T) {
	ts := func(s string) time.Time {
		tm, _ := time.Parse(time.RFC3339, s)
		return tm
	}
	gens := []*UpstreamGeneration{
		{GenerationID: "s1", SessionID: "span", Model: "m", Provider: "Together", CreatedAt: ts("2026-10-06T10:00:00Z")},
		{GenerationID: "s2", SessionID: "span", Model: "m:floor", Provider: "StreamLake", CreatedAt: ts("2026-10-08T10:00:00Z")},
		{GenerationID: "o1", SessionID: "oneside", Model: "m", Provider: "Together", CreatedAt: ts("2026-10-06T11:00:00Z")},
	}
	if got := AnalyzeSwitching(gens, Era1).SpanningSessions; got != 1 {
		t.Fatalf("era1 view should report 1 spanning session, got %d", got)
	}
	if got := AnalyzeSwitching(gens, EraAll).SpanningSessions; got != 1 {
		t.Fatalf("all view should report 1 spanning session, got %d", got)
	}
}

func TestBuildUpstreamMatrixCutoffDayExcluded(t *testing.T) {
	sel := TimingMetricSelection{
		Throughput: "avg_throughput", TTFT: "time_to_first_token",
		GenerationTime: "generation_time", CacheHitRate: "cache_hit_rate",
	}
	vals := map[string]float64{"avg_throughput": 90, "time_to_first_token": 0.4, "generation_time": 1.2, "cache_hit_rate": 0.98}
	timing := []UpstreamTimingRow{
		{Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-07", Requests: 10, Values: vals},
		{Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-08", Requests: 50, Values: vals},
	}
	era2 := BuildUpstreamMatrix(timing, nil, sel, Era2, 5)
	if era2.ExcludedCutoffDayRows != 1 {
		t.Fatalf("era2 must exclude+count the cutoff day, got %+v", era2)
	}
	for _, c := range era2.Cells {
		if c.Timing != nil && c.Timing.Requests != 50 {
			t.Fatalf("cutoff-day requests leaked into era2 timing: %+v", c.Timing)
		}
	}
	era1 := BuildUpstreamMatrix(timing, nil, sel, Era1, 5)
	if era1.ExcludedCutoffDayRows != 1 {
		t.Fatalf("era1 must exclude+count the cutoff day, got %+v", era1)
	}
	all := BuildUpstreamMatrix(timing, nil, sel, EraAll, 5)
	if all.ExcludedCutoffDayRows != 0 {
		t.Fatalf("unfiltered view must not exclude, got %+v", all)
	}
	for _, c := range all.Cells {
		if c.Timing != nil && c.Timing.Requests != 60 {
			t.Fatalf("all view should keep both days: %+v", c.Timing)
		}
	}
}

func TestUpstreamModelFamilyExactAliases(t *testing.T) {
	for _, m := range []string{
		"deepseek/deepseek-v4.1-flash:floor",
		"deepseek-floor",
		"deepseek/deepseek-v4.1-flash",
	} {
		if got := upstreamModelFamily(m); got != "deepseek-v4.1-flash" {
			t.Fatalf("alias %q must map exactly, got %q", m, got)
		}
	}
	// Substring lookalikes must pass through unchanged: no substring matching.
	for _, m := range []string{
		"prefix-deepseek/deepseek-v4.1-flash-suffix",
		"xdeepseek-floor",
		"deepseek/deepseek-v4.1-flash:floor-extra",
	} {
		if got := upstreamModelFamily(m); got != m {
			t.Fatalf("lookalike %q must pass through, got %q", m, got)
		}
	}
}

func TestTimingCellAggregationLabeled(t *testing.T) {
	sel := TimingMetricSelection{
		Throughput: "avg_throughput", TTFT: "time_to_first_token",
		GenerationTime: "generation_time", CacheHitRate: "cache_hit_rate",
	}
	vals := map[string]float64{"avg_throughput": 90, "time_to_first_token": 0.4, "generation_time": 1.2, "cache_hit_rate": 0.98}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{
		{Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-08", Requests: 50, Values: vals},
	}, nil, sel, Era2, 5)
	if len(res.Cells) != 1 || res.Cells[0].Timing == nil {
		t.Fatalf("expected one timed cell, got %+v", res)
	}
	if res.Cells[0].Timing.Aggregation != "median-of-daily-aggregates (unweighted)" {
		t.Fatalf("timing aggregate unlabeled: %+v", res.Cells[0].Timing)
	}
	if TimingAggregationNote != "median-of-daily-aggregates (unweighted)" {
		t.Fatalf("aggregation constant drifted: %q", TimingAggregationNote)
	}
}

// cacheSel is the metric selection the timing fetch uses; cache_hit_rate is
// the upstream prompt-cache reuse ratio.
func cacheSel() TimingMetricSelection {
	return TimingMetricSelection{
		Throughput: "avg_throughput", TTFT: "time_to_first_token",
		GenerationTime: "generation_time", CacheHitRate: "cache_hit_rate",
	}
}

func cacheRow(provider, day string, requests int64, throughput, cache float64) UpstreamTimingRow {
	return UpstreamTimingRow{
		Provider: provider, Model: "deepseek/deepseek-v4.1-flash:floor", Day: day, Requests: requests,
		Values: map[string]float64{
			"avg_throughput": throughput, "time_to_first_token": 0.4,
			"generation_time": 1.2, "cache_hit_rate": cache,
		},
		CacheHitRate: &cache,
	}
}

func TestParseUpstreamTimingRetainsCacheHitRate(t *testing.T) {
	payload := map[string]any{"data": map[string]any{
		"metadata": map[string]any{"truncated": false, "row_count": 1},
		"data": []any{map[string]any{
			"provider": "StreamLake", "model": "deepseek/deepseek-v4.1-flash:floor",
			"created_at__day": "2026-10-08", "request_count": 10,
			"avg_throughput": 90.0, "time_to_first_token": 0.4,
			"generation_time": 1.2, "cache_hit_rate": 0.98,
		}},
	}}
	rows, err := parseUpstreamTiming(payload, cacheSel())
	if err != nil || len(rows) != 1 {
		t.Fatalf("parse failed: %v rows=%d", err, len(rows))
	}
	if rows[0].CacheHitRate == nil || *rows[0].CacheHitRate != 0.98 {
		t.Fatalf("the fetched cache_hit_rate must be retained typed, got %+v", rows[0])
	}
	// The raw values map stays populated for readers of the older shape.
	if rows[0].Values["cache_hit_rate"] != 0.98 {
		t.Fatalf("values map lost cache_hit_rate: %+v", rows[0].Values)
	}
}

func TestTimingCellCarriesUpstreamCacheHitRate(t *testing.T) {
	timing := []UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-09", 60, 100, 0.94),
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.98),
		cacheRow("StreamLake", "2026-10-10", 40, 95, 0.96),
	}
	res := BuildUpstreamMatrix(timing, nil, cacheSel(), Era2, 5)
	if len(res.Cells) != 1 || res.Cells[0].Timing == nil {
		t.Fatalf("expected one timed cell, got %+v", res)
	}
	tc := res.Cells[0].Timing
	// Request-weighted mean: (0.94x60 + 0.98x50 + 0.96x40) / 150.
	want := (0.94*60 + 0.98*50 + 0.96*40) / 150.0
	if tc.CacheHitRate == nil || math.Abs(*tc.CacheHitRate-want) > 1e-12 {
		t.Fatalf("cache hit rate must be the request-weighted mean (%v), got %v", want, FormatCacheHitRate(tc.CacheHitRate))
	}
	if tc.CacheMetric != "cache_hit_rate" {
		t.Fatalf("cache metric name lost: %+v", tc)
	}
	if tc.CacheAggregation != CacheAggregationNote || CacheAggregationNote != "request-weighted-mean-of-daily-ratios" {
		t.Fatalf("the cache combine rule must be named in the payload: %+v", tc)
	}
	if len(tc.CacheDays) != 3 || tc.CacheDays[0].Day != "2026-10-08" || tc.CacheDays[2].Day != "2026-10-10" {
		t.Fatalf("per-day cache values must be listed in day order: %+v", tc.CacheDays)
	}
	if tc.CacheDays[1].CacheHitRate != 0.94 || tc.CacheDays[1].Requests != 60 {
		t.Fatalf("per-day cache value wrong: %+v", tc.CacheDays[1])
	}
}

func TestTimingCellCacheHitRateVolumeWeighted(t *testing.T) {
	// Two days: one high-volume day at 98% and one tiny day at 0%. The cell is
	// a request-weighted mean, so the headline is ~98%, not the lower of the
	// two middle days (0%) and not a day-count median.
	timing := []UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 60000, 90, 0.98),
		cacheRow("StreamLake", "2026-10-09", 50, 90, 0.0),
	}
	tc := BuildUpstreamMatrix(timing, nil, cacheSel(), Era2, 5).Cells[0].Timing
	want := (0.98*60000 + 0.0*50) / 60050.0
	if tc.CacheHitRate == nil || math.Abs(*tc.CacheHitRate-want) > 1e-12 {
		t.Fatalf("the headline must be volume-weighted (%v), got %v", want, FormatCacheHitRate(tc.CacheHitRate))
	}
	if got := FormatCacheHitRate(tc.CacheHitRate); got == "0.0%" || got == "49.0%" {
		t.Fatalf("a 50-request day must not swing a 60,000-request cell, got %q", got)
	}
	// Equal volumes are the unweighted mean, never the lower middle day.
	equal := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 100, 90, 0.98),
		cacheRow("StreamLake", "2026-10-09", 100, 90, 0.10),
	}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if equal.CacheHitRate == nil || math.Abs(*equal.CacheHitRate-0.54) > 1e-12 {
		t.Fatalf("equal weights must average the two days (0.54), got %v", FormatCacheHitRate(equal.CacheHitRate))
	}
}

func TestTimingCellCacheDaysDedupedPerDay(t *testing.T) {
	// Two slugs that alias to one family on the same day must fold into one
	// day: the per-day list and DaysCovered count days, never rows.
	short := cacheRow("StreamLake", "2026-10-08", 10, 90, 0.10)
	short.Model = "deepseek-floor"
	timing := []UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 90, 90, 0.90),
		short,
		cacheRow("StreamLake", "2026-10-09", 50, 90, 0.50),
	}
	tc := BuildUpstreamMatrix(timing, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if len(tc.CacheDays) != 2 || tc.DaysCovered != 2 {
		t.Fatalf("cache days must count days, matching days_covered: days=%+v covered=%d", tc.CacheDays, tc.DaysCovered)
	}
	if tc.CacheDays[0].Day != "2026-10-08" || tc.CacheDays[0].Requests != 100 {
		t.Fatalf("the aliased day must fold into one weighted value: %+v", tc.CacheDays[0])
	}
	if math.Abs(tc.CacheDays[0].CacheHitRate-0.82) > 1e-12 {
		t.Fatalf("the day value must be weighted within the day (0.82), got %v", tc.CacheDays[0].CacheHitRate)
	}
	if len(tc.CacheDays) > tc.DaysCovered {
		t.Fatalf("cache days (%d) can never exceed days covered (%d)", len(tc.CacheDays), tc.DaysCovered)
	}
}

func TestTimingCellCacheRateWithoutRequestsUnknown(t *testing.T) {
	// A ratio with no request count has no weight, so it cannot enter a
	// request-weighted headline: unknown, never an unweighted fallback.
	tc := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 0, 90, 0.98),
	}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if tc.CacheHitRate != nil || len(tc.CacheDays) != 0 {
		t.Fatalf("an unweighted ratio must read unknown, got %v %+v", FormatCacheHitRate(tc.CacheHitRate), tc.CacheDays)
	}
}

func TestTimingCellCacheHitRateLegacyValuesFallback(t *testing.T) {
	// A timing record written before the typed field carries only Values: the
	// stored value is a genuine upstream reading and must render, not unknown.
	var legacy UpstreamTimingRow
	line := `{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":50,` +
		`"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98}}`
	if err := json.Unmarshal([]byte(line), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.CacheHitRate != nil {
		t.Fatalf("a record without the typed field must decode with it unset, got %v", *legacy.CacheHitRate)
	}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{legacy}, nil, cacheSel(), Era2, 5)
	tc := res.Cells[0].Timing
	if tc.CacheHitRate == nil || *tc.CacheHitRate != 0.98 {
		t.Fatalf("a legacy row must surface its stored ratio, got %v", FormatCacheHitRate(tc.CacheHitRate))
	}
	if got := FormatCacheHitRate(tc.CacheHitRate); got != "98.0%" {
		t.Fatalf("a legacy row must render its real percentage, got %q", got)
	}
	if len(tc.CacheDays) != 1 || tc.CacheDays[0].Day != "2026-10-08" || tc.CacheDays[0].CacheHitRate != 0.98 {
		t.Fatalf("a legacy row must list its day: %+v", tc.CacheDays)
	}

	// A row with no cache value anywhere is unknown, not 0% and not 100%.
	absent := UpstreamTimingRow{
		Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-09", Requests: 50,
		Values: map[string]float64{"avg_throughput": 90, "time_to_first_token": 0.4, "generation_time": 1.2},
	}
	tc = BuildUpstreamMatrix([]UpstreamTimingRow{absent}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if tc.CacheHitRate != nil {
		t.Fatalf("a row without a stored ratio must surface unknown, got %v", FormatCacheHitRate(tc.CacheHitRate))
	}
	if len(tc.CacheDays) != 0 {
		t.Fatalf("a row without a stored ratio must list no cache days: %+v", tc.CacheDays)
	}
	if got := FormatCacheHitRate(tc.CacheHitRate); got != "unknown" {
		t.Fatalf("unknown must render as unknown, got %q", got)
	}
	blob, err := json.Marshal(tc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), `"cache_hit_rate":null`) {
		t.Fatalf("unknown cache rate must serialize as null: %s", blob)
	}
	if strings.Contains(string(blob), `"cache_hit_rate":0`) || strings.Contains(string(blob), `"cache_hit_rate":1`) {
		t.Fatalf("unknown must never serialize as 0 or 1: %s", blob)
	}
	// A recorded zero is a value, not unknown: only a missing datum is unknown.
	zero := 0.0
	row := cacheRow("StreamLake", "2026-10-09", 50, 90, zero)
	zeroCell := BuildUpstreamMatrix([]UpstreamTimingRow{row}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if zeroCell.CacheHitRate == nil || *zeroCell.CacheHitRate != 0 {
		t.Fatalf("a recorded 0.0 is a value, got %v", FormatCacheHitRate(zeroCell.CacheHitRate))
	}
	if got := FormatCacheHitRate(zeroCell.CacheHitRate); got != "0.0%" {
		t.Fatalf("a recorded zero renders as 0.0%%, got %q", got)
	}

	// The typed field is authoritative when both are present: a stale Values
	// entry must not override the value the fetch wrote.
	divergent := func(typed float64) UpstreamTimingRow {
		return UpstreamTimingRow{
			Provider: "StreamLake", Model: "deepseek/deepseek-v4.1-flash:floor", Day: "2026-10-10", Requests: 50,
			Values: map[string]float64{
				"avg_throughput": 90, "time_to_first_token": 0.4,
				"generation_time": 1.2, "cache_hit_rate": 0.10,
			},
			CacheHitRate: &typed,
		}
	}
	tc = BuildUpstreamMatrix([]UpstreamTimingRow{divergent(0.90)}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if got := FormatCacheHitRate(tc.CacheHitRate); got != "90.0%" {
		t.Fatalf("the typed ratio must win over a stale Values entry, got %q", got)
	}
	// A genuine typed zero is a value, not "absent": it must not fall back
	// to a stale Values entry either.
	tc = BuildUpstreamMatrix([]UpstreamTimingRow{divergent(0.00)}, nil, cacheSel(), Era2, 5).Cells[0].Timing
	if got := FormatCacheHitRate(tc.CacheHitRate); got != "0.0%" {
		t.Fatalf("a typed zero must not fall back to Values, got %q", got)
	}
}

func TestUpstreamCacheHitRateNotPooledAcrossGrains(t *testing.T) {
	// The cache ratio is an upstream timing aggregate: generations carry
	// cached-token counts, but no rate may enter this cell and the generation
	// cell must expose no rate to pool with.
	day, _ := time.Parse(time.RFC3339, "2026-10-08T10:00:00Z")
	gens := []*UpstreamGeneration{{
		GenerationID: "g1", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake",
		SessionID: "s1", TokensPrompt: 200, CachedTokens: 100, Cost: 0.01, CreatedAt: day,
	}}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, gens, cacheSel(), Era2, 5)
	if len(res.Cells) != 1 {
		t.Fatalf("expected one cell, got %+v", res)
	}
	tc := res.Cells[0].Timing
	if tc.CacheHitRate == nil || *tc.CacheHitRate != 0.9 {
		t.Fatalf("cache rate must be the upstream timing value alone, got %v", FormatCacheHitRate(tc.CacheHitRate))
	}
	gt := reflect.TypeOf(GenerationCell{})
	for i := 0; i < gt.NumField(); i++ {
		name := strings.ToLower(gt.Field(i).Name)
		if strings.Contains(name, "cache") || strings.Contains(name, "hitrate") {
			t.Fatalf("GenerationCell must not carry a cache rate to pool: field %q", gt.Field(i).Name)
		}
	}
	if CacheHitRateNote == "" || !strings.Contains(CacheHitRateNote, "not the local session hit rate") {
		t.Fatalf("cache grain must be labeled as upstream, got %q", CacheHitRateNote)
	}
}

func TestUpstreamCacheHitRateExcludesCutoffDay(t *testing.T) {
	timing := []UpstreamTimingRow{
		cacheRow("StreamLake", CutoffDay, 10, 90, 0.10),
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.98),
		cacheRow("StreamLake", "2026-10-09", 60, 95, 0.96),
	}
	era2 := BuildUpstreamMatrix(timing, nil, cacheSel(), Era2, 5)
	if era2.ExcludedCutoffDayRows != 1 {
		t.Fatalf("era2 must exclude+count the cutoff day, got %d", era2.ExcludedCutoffDayRows)
	}
	tc := era2.Cells[0].Timing
	// The two era2 days are 0.98 over 50 requests and 0.96 over 60; the cutoff
	// day's 0.10 over 10 requests must not enter the weighted mean.
	want := (0.98*50 + 0.96*60) / 110.0
	if tc.CacheHitRate == nil || math.Abs(*tc.CacheHitRate-want) > 1e-12 {
		t.Fatalf("cutoff-day cache value leaked into era2: %v want %v", FormatCacheHitRate(tc.CacheHitRate), want)
	}
	if len(tc.CacheDays) != 2 {
		t.Fatalf("era2 cache days must exclude the cutoff day: %+v", tc.CacheDays)
	}
	for _, d := range tc.CacheDays {
		if d.Day == CutoffDay {
			t.Fatalf("cutoff day must not appear in cache days: %+v", tc.CacheDays)
		}
	}
}

// cacheTokensGen builds one synced generation record that reported both
// tokens_prompt and cached_tokens.
func cacheTokensGen(id, provider string, created time.Time, prompt, cached int64) *UpstreamGeneration {
	return &UpstreamGeneration{
		GenerationID: id, Model: "deepseek/deepseek-v4.1-flash:floor", Provider: provider,
		SessionID: "s1", TokensPrompt: prompt, CachedTokens: cached, Cost: 0.001,
		CreatedAt: created, CacheCountsKnown: true,
	}
}

func cacheTokenTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func TestGenerationCacheTokensSplit(t *testing.T) {
	gens := []*UpstreamGeneration{
		cacheTokensGen("g1", "StreamLake", cacheTokenTime("2026-10-08T10:00:00Z"), 1000, 900),
		cacheTokensGen("g2", "StreamLake", cacheTokenTime("2026-10-09T10:00:00Z"), 500, 400),
	}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, gens, cacheSel(), Era2, 5)
	ct := res.Cells[0].CacheTokens
	if ct == nil {
		t.Fatalf("records with counts must produce a token split: %+v", res.Cells[0])
	}
	// Cached and total prompt tokens are reported separately, with the implied
	// uncached remainder; the total is never presented as cached.
	if ct.PromptTokens != 1500 || ct.CachedTokens != 1300 || ct.UncachedPromptTokens != 200 {
		t.Fatalf("split must be cached=1300 prompt=1500 uncached=200, got %+v", ct)
	}
	if ct.Records != 2 || ct.UnknownRecords != 0 {
		t.Fatalf("both records reported counts: %+v", ct)
	}
	if ct.CachedShare == nil || *ct.CachedShare != 1300.0/1500.0 {
		t.Fatalf("cached share must be cached/prompt, got %s", FormatCachedShare(ct.CachedShare))
	}
	if ct.Source != CacheTokensNote || !strings.Contains(ct.Source, "not a live analytics fetch") {
		t.Fatalf("the split must name its source as a generations sync, got %q", ct.Source)
	}
	if len(ct.Days) != 2 || ct.Days[0].Day != "2026-10-08" || ct.Days[1].Day != "2026-10-09" {
		t.Fatalf("per-day split must be listed in day order: %+v", ct.Days)
	}
	if ct.Days[0].CachedTokens != 900 || ct.Days[0].PromptTokens != 1000 || ct.Days[0].UncachedPromptTokens != 100 {
		t.Fatalf("first day split wrong: %+v", ct.Days[0])
	}
	blob, err := json.Marshal(res.Cells[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"prompt_tokens":1500`, `"cached_tokens":1300`, `"uncached_prompt_tokens":200`} {
		if !strings.Contains(string(blob), want) {
			t.Fatalf("payload must carry %s: %s", want, blob)
		}
	}
}

func TestGenerationCacheTokensUnknownNotZero(t *testing.T) {
	dir := t.TempDir()
	lines := []string{
		// counts recorded
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":900,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
		// written before the count was persisted: unknown, never zero
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":400,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		// a reported zero is a value, not unknown: the marker proves the
		// analytics row carried the metric
		`{"generation_id":"g3","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"cached_tokens":0,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-09T10:00:00Z"}`,
		// the old writer stored a zero for an unreported metric: without the
		// marker the zero is unknowable and must read unknown, not zero
		`{"generation_id":"g4","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1749,"cached_tokens":0,"cost":0.001,"created_at":"2026-10-09T11:00:00Z"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "openrouter_generations.jsonl"),
		[]byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gens := ReadGenerationsLog(dir)
	if len(gens) != 4 {
		t.Fatalf("expected 4 records, got %d", len(gens))
	}
	known := make(map[string]bool, len(gens))
	for _, g := range gens {
		known[g.GenerationID] = g.CacheCountsKnown
	}
	if !known["g1"] || known["g2"] || !known["g3"] || known["g4"] {
		t.Fatalf("only records that prove the count was reported are known: %+v", known)
	}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, gens, cacheSel(), Era2, 5)
	ct := res.Cells[0].CacheTokens
	if ct == nil {
		t.Fatalf("known records must still produce a split: %+v", res.Cells[0])
	}
	// The two records whose counts cannot be trusted are excluded and counted,
	// never imputed as zero cached tokens or as a prompt total.
	if ct.Records != 2 || ct.UnknownRecords != 2 {
		t.Fatalf("records=2 unknown=2 expected, got %+v", ct)
	}
	if ct.PromptTokens != 1100 || ct.CachedTokens != 900 || ct.UncachedPromptTokens != 200 {
		t.Fatalf("split must ignore the unknown record: %+v", ct)
	}

	// No record reporting both counts: the whole block is unknown (null), and
	// nothing fabricates a zero volume.
	unknownOnly := []*UpstreamGeneration{{
		GenerationID: "u1", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake",
		SessionID: "s1", TokensPrompt: 500, Cost: 0.001, CreatedAt: cacheTokenTime("2026-10-08T10:00:00Z"),
	}}
	cell := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, unknownOnly, cacheSel(), Era2, 5).Cells[0]
	if cell.CacheTokens != nil {
		t.Fatalf("a cell without counts must read unknown, got %+v", cell.CacheTokens)
	}
	blob, err := json.Marshal(cell)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blob), `"cache_tokens":null`) {
		t.Fatalf("unknown token split must serialize as null: %s", blob)
	}
	if strings.Contains(string(blob), `"cached_tokens":0`) || strings.Contains(string(blob), `"prompt_tokens":500`) {
		t.Fatalf("unknown must never serialize as a zero or imputed volume: %s", blob)
	}
}

func TestGenerationCacheCountsPresenceRoundTrip(t *testing.T) {
	// Presence is visible only at the analytics boundary. A row without
	// cached_tokens must persist without the key and re-read as unknown, while
	// a reported zero must persist with the key and re-read as a value.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": false, "row_count": 2},
			"data": []any{
				map[string]any{
					"generation_id": "g-unreported", "model": "deepseek/deepseek-v4.1-flash:floor",
					"provider": "StreamLake", "session_id": "s1",
					"tokens_prompt": 1749, "tokens_completion": 10, "total_usage": 0.001,
					"created_at": "2026-10-08T10:00:00Z",
				},
				map[string]any{
					"generation_id": "g-zero", "model": "deepseek/deepseek-v4.1-flash:floor",
					"provider": "StreamLake", "session_id": "s1",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 0, "total_usage": 0.001,
					"created_at": "2026-10-08T11:00:00Z",
				},
			},
		}})
	}))
	defer ts.Close()
	now := time.Now().UTC()
	gens, err := FetchAnalyticsGenerations(context.Background(), ts.Client(), ts.URL, "mgmt-key", now.Add(-24*time.Hour), now)
	if err != nil || len(gens) != 2 {
		t.Fatalf("fetch failed: %v rows=%d", err, len(gens))
	}
	dir := t.TempDir()
	if err := atomicWriteJSONL(dir, "openrouter_generations.jsonl", gens); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "openrouter_generations.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("bad persisted line: %s", line)
		}
		var id string
		_ = json.Unmarshal(row["generation_id"], &id)
		lines[id] = line
	}
	if lines["g-unreported"] == "" || lines["g-zero"] == "" {
		t.Fatalf("both records must persist: %v", lines)
	}
	if strings.Contains(lines["g-unreported"], `"cached_tokens"`) {
		t.Fatalf("an unreported count must not persist as a key: %s", lines["g-unreported"])
	}
	if !strings.Contains(lines["g-zero"], `"cached_tokens":0`) ||
		!strings.Contains(lines["g-zero"], `"cache_counts_reported":true`) {
		t.Fatalf("a reported zero must persist with its provenance: %s", lines["g-zero"])
	}

	back := make(map[string]*UpstreamGeneration)
	for _, g := range ReadGenerationsLog(dir) {
		back[g.GenerationID] = g
	}
	if len(back) != 2 {
		t.Fatalf("expected 2 records back, got %d", len(back))
	}
	if back["g-unreported"].CacheCountsKnown {
		t.Fatalf("an unreported count must re-read as unknown: %+v", back["g-unreported"])
	}
	if !back["g-zero"].CacheCountsKnown || back["g-zero"].CachedTokens != 0 {
		t.Fatalf("a reported zero must re-read as a value: %+v", back["g-zero"])
	}
	// The unknown record must not fabricate a zero-cached cell.
	cell := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, []*UpstreamGeneration{back["g-unreported"]}, cacheSel(), Era2, 5).Cells[0]
	if cell.CacheTokens != nil {
		t.Fatalf("a cell whose only record reported no counts must read unknown: %+v", cell.CacheTokens)
	}
	blob, err := json.Marshal(cell)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), `"cached_tokens":0`) {
		t.Fatalf("unknown must never serialize as a zero: %s", blob)
	}
}

func TestGenerationCacheTokensNotPooledWithTiming(t *testing.T) {
	// The timing cell's cache rate is an upstream ratio; the token split is a
	// generations-grain volume. A 10% generations split must not move the
	// 90% upstream rate, and the two live on separate structs.
	gens := []*UpstreamGeneration{
		cacheTokensGen("g1", "StreamLake", cacheTokenTime("2026-10-08T10:00:00Z"), 1000, 100),
	}
	res := BuildUpstreamMatrix([]UpstreamTimingRow{
		cacheRow("StreamLake", "2026-10-08", 50, 90, 0.9),
	}, gens, cacheSel(), Era2, 5)
	cell := res.Cells[0]
	if cell.Timing == nil || cell.Timing.CacheHitRate == nil || *cell.Timing.CacheHitRate != 0.9 {
		t.Fatalf("upstream cache rate must stay 0.9, got %v", FormatCacheHitRate(cell.Timing.CacheHitRate))
	}
	if cell.CacheTokens == nil || cell.CacheTokens.CachedShare == nil || *cell.CacheTokens.CachedShare != 0.1 {
		t.Fatalf("generations split must stay 10%%: %+v", cell.CacheTokens)
	}
	if cell.CacheTokens.Source == cell.Timing.Source {
		t.Fatalf("the two cache sources must stay distinct: %q", cell.CacheTokens.Source)
	}
	// Nothing can be pooled across the grains: the timing cell carries no token
	// volume and the generation cell carries no cache datum.
	tt := reflect.TypeOf(TimingCell{})
	for i := 0; i < tt.NumField(); i++ {
		if name := strings.ToLower(tt.Field(i).Name); strings.Contains(name, "token") {
			t.Fatalf("TimingCell must not carry a token volume to pool: field %q", tt.Field(i).Name)
		}
	}
	gt := reflect.TypeOf(GenerationCell{})
	for i := 0; i < gt.NumField(); i++ {
		if name := strings.ToLower(gt.Field(i).Name); strings.Contains(name, "cache") {
			t.Fatalf("GenerationCell must not carry a cache datum to pool: field %q", gt.Field(i).Name)
		}
	}
}

func TestGenerationCacheTokensExcludesCutoffDay(t *testing.T) {
	// The cutoff calendar day straddles both eras, so an era-filtered view
	// excludes it on the generations side too and counts the exclusion, even
	// for records timestamped after the 18:12 cutoff instant.
	gens := []*UpstreamGeneration{
		cacheTokensGen("c1", "StreamLake", cacheTokenTime("2026-10-07T12:00:00Z"), 100, 10),
		cacheTokensGen("c2", "StreamLake", cacheTokenTime("2026-10-07T20:00:00Z"), 100, 20),
		cacheTokensGen("e2", "StreamLake", cacheTokenTime("2026-10-08T10:00:00Z"), 1000, 900),
	}
	era2 := BuildUpstreamMatrix(nil, gens, cacheSel(), Era2, 5)
	if era2.ExcludedCutoffDayGenerations != 2 {
		t.Fatalf("era2 must exclude+count both cutoff-day records, got %d", era2.ExcludedCutoffDayGenerations)
	}
	ct := era2.Cells[0].CacheTokens
	if ct == nil || ct.PromptTokens != 1000 || ct.CachedTokens != 900 {
		t.Fatalf("cutoff-day generations leaked into era2: %+v", ct)
	}
	for _, d := range ct.Days {
		if d.Day == CutoffDay {
			t.Fatalf("cutoff day must not appear in the token split days: %+v", ct.Days)
		}
	}
	era1 := BuildUpstreamMatrix(nil, gens, cacheSel(), Era1, 5)
	if era1.ExcludedCutoffDayGenerations != 2 {
		t.Fatalf("era1 must exclude+count the cutoff day too, got %d", era1.ExcludedCutoffDayGenerations)
	}
	all := BuildUpstreamMatrix(nil, gens, cacheSel(), EraAll, 5)
	if all.ExcludedCutoffDayGenerations != 0 {
		t.Fatalf("the unfiltered view must not exclude, got %d", all.ExcludedCutoffDayGenerations)
	}
	if all.Cells[0].CacheTokens == nil || all.Cells[0].CacheTokens.PromptTokens != 1200 {
		t.Fatalf("the unfiltered view must keep every day: %+v", all.Cells[0].CacheTokens)
	}
}
