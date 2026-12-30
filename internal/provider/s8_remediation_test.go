package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type s8MockHTTPClient func(*http.Request) (*http.Response, error)

func (f s8MockHTTPClient) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestDetectEndpointEventsDetectsInputCacheWriteChange(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	prev := []EndpointInfo{{
		Tag:          "prov-a",
		ProviderName: "Prov A",
		Pricing:      EndpointPricing{InputCacheWrite: 1.0},
	}}
	curr := []EndpointInfo{{
		Tag:          "prov-a",
		ProviderName: "Prov A",
		Pricing:      EndpointPricing{InputCacheWrite: 2.0},
	}}
	events := DetectEndpointEvents("m", prev, curr, now)
	var sawPriceChanged bool
	for _, ev := range events {
		if ev.EventType == "price_changed" {
			sawPriceChanged = true
		}
	}
	if !sawPriceChanged {
		t.Fatalf("expected price_changed event for InputCacheWrite change, got %+v", events)
	}
}

func TestFetchAnalyticsRangeLongBackfillDoesNotBurnSplitDepth(t *testing.T) {
	// A 365-day backfill pre-splits 4 times (>30d -> <=30d). A leaf that
	// truncates 5 times (22.8d -> ... -> 0.71d) would reach depth 9 > 8 if
	// pre-splits consumed maxAnalyticsSplitDepth.
	since := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	until := since.Add(365 * 24 * time.Hour)

	client := s8MockHTTPClient(func(req *http.Request) (*http.Response, error) {
		var body struct {
			TimeRange struct {
				Start string `json:"start"`
				End   string `json:"end"`
			} `json:"time_range"`
		}
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &body)
		s, _ := time.Parse(time.RFC3339, body.TimeRange.Start)
		u, _ := time.Parse(time.RFC3339, body.TimeRange.End)
		if s.Before(since.Add(24*time.Hour)) && u.Sub(s) > 24*time.Hour {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"data":[],"metadata":{"truncated":true}}}`))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"data":[]}}`))}, nil
	})

	out := map[string]*UpstreamGeneration{}
	meta := &AnalyticsSyncMetadata{}
	budget := &analyticsFetchBudget{remaining: 500}
	err := fetchAnalyticsRange(context.Background(), client, "https://example.invalid/analytics", "k", since, until, 0, budget, out, meta, nil)
	if err != nil {
		t.Fatalf("expected 365d backfill with 5-level truncation split to succeed, got %v", err)
	}
}

func TestRequestAnalyticsPairwiseTrackedDateDayAndZeroPrompt(t *testing.T) {
	since := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	until := since.Add(24 * time.Hour)
	client := s8MockHTTPClient(func(req *http.Request) (*http.Response, error) {
		body := `{"data":{"data":[{"generation_id":"g1","provider":"p1","model":"m1","session_id":"s1","date__day":"2026-09-20","tokens_prompt":0,"tokens_completion":5,"total_usage":0.01}]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	gens, truncated, err := requestAnalyticsPairwiseTracked(context.Background(), client, "https://example.invalid/analytics", "k", since, until, &analyticsFetchBudget{remaining: 10}, &AnalyticsSyncMetadata{})
	if err != nil || truncated || len(gens) != 1 {
		t.Fatalf("unexpected result: gens=%d truncated=%v err=%v", len(gens), truncated, err)
	}
	if gens[0].CreatedAt.Format("2006-01-02") != "2026-09-20" {
		t.Fatalf("expected date__day fallback 2026-09-20, got %v", gens[0].CreatedAt)
	}
	if !gens[0].promptTokensKnown() {
		t.Fatalf("expected promptTokensKnown() == true when tokens_prompt:0 is present without cached_tokens")
	}
}

func TestReconcileSessionsNilGenAndStartAutoLoopDoubleStop(t *testing.T) {
	res, err := ReconcileSessions([]*UpstreamGeneration{nil}, nil)
	if err != nil || res == nil {
		t.Fatalf("ReconcileSessions with nil element failed: res=%v err=%v", res, err)
	}

	syncer := NewAutoSyncer(SyncOptions{}, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := syncer.StartAutoLoop(ctx)
	stop()
	stop() // must not panic
}

func TestBuildUpstreamMatrixFoldsAliasedRowsPerDayForMedian(t *testing.T) {
	timing := []UpstreamTimingRow{
		{Day: "2026-09-20", Model: "deepseek-flash", Provider: "deepseek", Requests: 10, Values: map[string]float64{"throughput_p50": 100}},
		{Day: "2026-09-20", Model: "deepseek/deepseek-v4.1-flash", Provider: "deepseek", Requests: 10, Values: map[string]float64{"throughput_p50": 100}},
		{Day: "2026-09-20", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "deepseek", Requests: 10, Values: map[string]float64{"throughput_p50": 100}},
		{Day: "2026-09-21", Model: "deepseek-flash", Provider: "deepseek", Requests: 10, Values: map[string]float64{"throughput_p50": 10}},
		{Day: "2026-09-22", Model: "deepseek-flash", Provider: "deepseek", Requests: 10, Values: map[string]float64{"throughput_p50": 20}},
	}
	res := BuildUpstreamMatrix(timing, nil, TimingMetricSelection{Throughput: "throughput_p50", TTFT: "ttft_p50", CacheHitRate: "cache_hit_rate"}, EraAll, 1)
	if len(res.Cells) != 1 || res.Cells[0].Timing == nil {
		t.Fatalf("expected 1 timing cell, got %+v", res.Cells)
	}
	if res.Cells[0].Timing.ThroughputP50 != 20 {
		t.Fatalf("expected daily-folded median 20, got %v", res.Cells[0].Timing.ThroughputP50)
	}
}
