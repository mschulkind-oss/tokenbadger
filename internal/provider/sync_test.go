package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func TestOpenRouterFetchKeyInfo(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/key" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		resp := map[string]any{
			"data": map[string]any{
				"label":           "production-test",
				"usage":           14.255,
				"limit":           100.0,
				"limit_remaining": 85.745,
				"is_free_tier":    false,
				"rate_limit": map[string]any{
					"requests": 60,
					"interval": "10s",
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	ctx := context.Background()
	ki, err := FetchKeyInfo(ctx, ts.Client(), ts.URL, "test-key")
	if err != nil {
		t.Fatalf("FetchKeyInfo failed: %v", err)
	}

	if ki.Label != "production-test" {
		t.Errorf("expected label production-test, got %q", ki.Label)
	}
	if ki.UsageUSD != 14.255 {
		t.Errorf("expected usage 14.255, got %v", ki.UsageUSD)
	}
	if ki.LimitRemaining == nil || *ki.LimitRemaining != 85.745 {
		t.Errorf("expected limit remaining 85.745, got %v", ki.LimitRemaining)
	}
	if ki.RateLimit == nil || ki.RateLimit.Requests != 60 || ki.RateLimit.Interval != "10s" {
		t.Errorf("unexpected rate limit: %+v", ki.RateLimit)
	}
}

func TestOpenRouterFetchActivity(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/activity" {
			http.NotFound(w, r)
			return
		}
		resp := map[string]any{
			"data": []any{
				map[string]any{
					"date":     "2026-10-09 00:00:00",
					"model":    "deepseek/deepseek-v4.1-flash:floor",
					"usage":    "0.054000",
					"requests": 15,
				},
				map[string]any{
					"date":     "2026-10-10 00:00:00",
					"model":    "deepseek/deepseek-v4.1-flash:floor",
					"usage":    0.112,
					"requests": 30,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	ctx := context.Background()
	since, _ := time.Parse("2006-01-02", "2026-10-10")
	activity, err := FetchActivity(ctx, ts.Client(), ts.URL, "mgmt-key", since)
	if err != nil {
		t.Fatalf("FetchActivity failed: %v", err)
	}

	if len(activity) != 1 {
		t.Fatalf("expected 1 activity day after filter, got %d", len(activity))
	}
	if activity[0].Date != "2026-10-10" || activity[0].Requests != 30 {
		t.Errorf("unexpected activity record: %+v", activity[0])
	}
}

func TestOpenRouterFetchAnalyticsGenerations(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/analytics/query" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if dims, _ := req["dimensions"].([]any); len(dims) > 3 {
			http.Error(w, "too many dimensions", http.StatusBadRequest)
			return
		}

		resp := map[string]any{
			"data": map[string]any{
				"data": []any{
					map[string]any{
						"generation_id":     "gen-test-1",
						"model":             "deepseek/deepseek-v4.1-flash:floor",
						"provider":          "StreamLake",
						"session_id":        "01a1274b-eaf5-7574-9e01-e0a4546873ac",
						"tokens_prompt":     1500,
						"tokens_completion": 200,
						"cached_tokens":     1200,
						"total_usage":       0.00145,
						"created_at":        "2026-10-10T19:30:51Z",
					},
				},
				"metadata": map[string]any{
					"row_count": 1,
					"truncated": false,
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer ts.Close()

	ctx := context.Background()
	now := time.Now().UTC()
	gens, err := FetchAnalyticsGenerations(ctx, ts.Client(), ts.URL, "mgmt-key", now.Add(-24*time.Hour), now)
	if err != nil {
		t.Fatalf("FetchAnalyticsGenerations failed: %v", err)
	}

	if len(gens) != 1 {
		t.Fatalf("expected 1 generation, got %d", len(gens))
	}
	if requests.Load() != 3 {
		t.Fatalf("expected three pairwise queries, got %d", requests.Load())
	}
	g := gens[0]
	if g.GenerationID != "gen-test-1" || g.Provider != "StreamLake" || g.TokensPrompt != 1500 || g.CachedTokens != 1200 {
		t.Errorf("unexpected generation data: %+v", g)
	}
}

func TestOpenRouterSyncAtomicFiles(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"usage":           5.0,
					"limit_remaining": 45.0,
				},
			})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []any{
					map[string]any{
						"date":     "2026-10-10",
						"model":    "deepseek/deepseek-v4.1-flash:floor",
						"usage":    0.05,
						"requests": 10,
					},
				},
			})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"data": []any{
						map[string]any{
							"generation_id":     "gen-sync-101",
							"model":             "deepseek/deepseek-v4.1-flash:floor",
							"provider":          "StreamLake",
							"session_id":        "session-abc-123",
							"tokens_prompt":     800,
							"tokens_completion": 120,
							"cached_tokens":     600,
							"total_usage":       0.0008,
							"created_at":        "2026-10-10T12:00:00Z",
						},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "mock-key",
		ManagementKey: "mock-mgmt-key",
		Client:        ts.Client(),
	}

	summary, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("SyncOpenRouter failed: %v", err)
	}

	if summary.GenerationsCount != 1 || summary.TotalCostUSD != 0.0008 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// Verify openrouter_generations.jsonl file
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	data, err := os.ReadFile(genFile)
	if err != nil {
		t.Fatalf("failed reading generations file: %v", err)
	}
	if !strings.Contains(string(data), "gen-sync-101") || !strings.Contains(string(data), "StreamLake") {
		t.Fatalf("generations file contents missing expected records: %s", string(data))
	}

	// Verify openrouter_sync.json file
	syncFile := filepath.Join(tmpDir, "openrouter_sync.json")
	syncData, err := os.ReadFile(syncFile)
	if err != nil {
		t.Fatalf("failed reading sync summary file: %v", err)
	}
	if !strings.Contains(string(syncData), "gen-sync-101") && !strings.Contains(string(syncData), "success") {
		t.Fatalf("sync summary file missing expected content: %s", string(syncData))
	}
}

// syncSummaryFields runs one sync over a seeded generations log plus the one
// reported analytics row gen-fresh, and returns the fields persisted to
// openrouter_sync.json: the account total is judged by what the file carries,
// not by an in-memory value the file might disagree with.
func syncSummaryFields(t *testing.T, seeded []string) map[string]json.RawMessage {
	t.Helper()
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_generations.jsonl"),
		[]byte(strings.Join(seeded, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/analytics/query" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{
					map[string]any{
						"generation_id":     "g-fresh",
						"model":             "deepseek/deepseek-v4.1-flash:floor",
						"provider":          "StreamLake",
						"session_id":        "s1",
						"tokens_prompt":     500,
						"tokens_completion": 50,
						"cached_tokens":     400,
						"total_usage":       0.001,
						"created_at":        "2026-10-10T12:00:00Z",
					},
				},
			},
		})
	}))
	defer ts.Close()

	if _, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "mock-key",
		ManagementKey: "mock-mgmt-key",
		Client:        ts.Client(),
	}); err != nil {
		t.Fatalf("SyncOpenRouter failed: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatalf("failed reading sync summary file: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("bad sync summary: %v", err)
	}
	return fields
}

func TestSyncSummaryTotalCachedTokensUnknownNotZero(t *testing.T) {
	t.Run("an unknowable record makes the total unknown", func(t *testing.T) {
		fields := syncSummaryFields(t, []string{
			`{"generation_id":"g-known","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
			// The old writer stored this zero for a metric the analytics row
			// never reported, so the record's cache volume is unrecorded: it
			// must not contribute a zero to the account total.
			`{"generation_id":"g-old-zero","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1749,"cached_tokens":0,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		})
		if _, ok := fields["total_cached_tokens"]; ok {
			t.Fatalf("a total summed over an unknowable record must be absent, got %s",
				fields["total_cached_tokens"])
		}
		var unknown int
		if err := json.Unmarshal(fields["cached_tokens_unknown_records"], &unknown); err != nil || unknown != 1 {
			t.Fatalf("the summary must report how many records made the total unknown, got %s (err %v)",
				fields["cached_tokens_unknown_records"], err)
		}
	})

	t.Run("a reported zero counts as zero", func(t *testing.T) {
		fields := syncSummaryFields(t, []string{
			`{"generation_id":"g-known","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
			// The marker proves the analytics row carried cached_tokens, so
			// this zero is a value: it must not make the total unknown.
			`{"generation_id":"g-reported-zero","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"cached_tokens":0,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		})
		var total int64
		if err := json.Unmarshal(fields["total_cached_tokens"], &total); err != nil || total != 1200 {
			t.Fatalf("a reported zero must count as zero (800+0+400 from the fresh row), got %s (err %v)",
				fields["total_cached_tokens"], err)
		}
		if _, ok := fields["cached_tokens_unknown_records"]; ok {
			t.Fatalf("no record is unknowable, so the marker must be omitted, got %s",
				fields["cached_tokens_unknown_records"])
		}
	})
}

func TestSyncSummaryTotalTokensPromptUnknownNotZero(t *testing.T) {
	t.Run("an absent prompt count makes the total unknown", func(t *testing.T) {
		fields := syncSummaryFields(t, []string{
			`{"generation_id":"g-known","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
			// The writer omits tokens_prompt when the analytics row never
			// carried it, so this record's prompt volume is unrecorded: it
			// must not contribute a zero to the account total.
			`{"generation_id":"g-absent","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_completion":50,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		})
		if _, ok := fields["total_tokens_prompt"]; ok {
			t.Fatalf("a total summed over an unknowable record must be absent, got %s",
				fields["total_tokens_prompt"])
		}
		var unknown int
		if err := json.Unmarshal(fields["prompt_tokens_unknown_records"], &unknown); err != nil || unknown != 1 {
			t.Fatalf("the summary must report how many records made the total unknown, got %s (err %v)",
				fields["prompt_tokens_unknown_records"], err)
		}
	})

	t.Run("the old writer's placeholder zero makes the total unknown", func(t *testing.T) {
		fields := syncSummaryFields(t, []string{
			`{"generation_id":"g-known","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
			// Without the write-time marker this zero cannot be told from the
			// zero the old writer stored for a metric the analytics row never
			// reported, so the record's prompt volume is unknowable.
			`{"generation_id":"g-old-zero","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":0,"cached_tokens":800,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		})
		if _, ok := fields["total_tokens_prompt"]; ok {
			t.Fatalf("a total summed over an unknowable record must be absent, got %s",
				fields["total_tokens_prompt"])
		}
		var unknown int
		if err := json.Unmarshal(fields["prompt_tokens_unknown_records"], &unknown); err != nil || unknown != 1 {
			t.Fatalf("the summary must report how many records made the total unknown, got %s (err %v)",
				fields["prompt_tokens_unknown_records"], err)
		}
	})

	t.Run("a reported zero counts as zero", func(t *testing.T) {
		fields := syncSummaryFields(t, []string{
			`{"generation_id":"g-known","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"cached_tokens":800,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
			// The marker proves the analytics row carried tokens_prompt, so
			// this zero is a value: it must not make the total unknown.
			`{"generation_id":"g-reported-zero","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":0,"cached_tokens":0,"cache_counts_reported":true,"cost":0.001,"created_at":"2026-10-08T11:00:00Z"}`,
		})
		var total int64
		if err := json.Unmarshal(fields["total_tokens_prompt"], &total); err != nil || total != 1500 {
			t.Fatalf("a reported zero must count as zero (1000+0+500 from the fresh row), got %s (err %v)",
				fields["total_tokens_prompt"], err)
		}
		if _, ok := fields["prompt_tokens_unknown_records"]; ok {
			t.Fatalf("no record is unknowable, so the marker must be omitted, got %s",
				fields["prompt_tokens_unknown_records"])
		}
	})
}

func strPtr(s string) *string { return &s }

func TestFetchAnalyticsPairwiseRejectsMetricMismatch(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		dims, _ := req["dimensions"].([]any)
		dim, _ := dims[1].(string)
		row := map[string]any{
			"generation_id": "gen-conflict", "model": "m", "provider": "p", "session_id": "s",
			"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50, "total_usage": 0.001,
		}
		if dim == "model" {
			row["tokens_completion"] = 11
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": false, "row_count": 1},
			"data":     []any{row},
		}})
	}))
	defer ts.Close()

	budget := &analyticsFetchBudget{remaining: 3}
	_, truncated, err := requestAnalyticsPairwise(context.Background(), ts.Client(), ts.URL, "key",
		map[string]string{"start": "2026-10-10T00:00:00Z", "end": "2026-10-11T00:00:00Z"}, budget)
	if err != nil {
		t.Fatalf("requestAnalyticsPairwise failed: %v", err)
	}
	if !truncated {
		t.Fatal("expected metric conflict to be rejected as incomplete, not silently joined")
	}
}

func TestSessionReconciliationMatchingAndBackfill(t *testing.T) {
	sessTime := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	obs := []local.Observation{
		{
			ID:        "gen-matched-id",
			Session:   "sess-1",
			Time:      sessTime,
			Repo:      "code/demo",
			Provider:  "openrouter",
			Model:     "deepseek-v4.1-flash:floor",
			ActualUSD: strPtr("0.0010"),
		},
		{
			ID:        "different-local-id",
			Session:   "sess-2",
			Time:      sessTime.Add(10 * time.Second),
			Repo:      "code/demo",
			Provider:  "openrouter",
			Model:     "deepseek/deepseek-v4.1-flash:floor",
			ActualUSD: strPtr("0.0006"),
		},
		{
			ID:        "local-time-turn",
			Session:   "sess-3",
			Time:      sessTime.Add(30 * time.Second),
			Repo:      "code/demo",
			Provider:  "openrouter",
			Model:     "deepseek-floor",
			ActualUSD: strPtr("0.0007"),
		},
	}

	gens := []*UpstreamGeneration{
		{
			GenerationID:     "gen-matched-id",
			Model:            "deepseek/deepseek-v4.1-flash:floor",
			Provider:         "StreamLake",
			SessionID:        "sess-1",
			TokensPrompt:     1000,
			TokensCompletion: 100,
			CachedTokens:     800,
			Cost:             0.0011, // slight variance: 0.0010 local vs 0.0011 upstream
			CreatedAt:        sessTime,
		},
		{
			GenerationID:     "gen-sess-match",
			Model:            "deepseek/deepseek-v4.1-flash:floor",
			Provider:         "StreamLake",
			SessionID:        "sess-2",
			TokensPrompt:     500,
			TokensCompletion: 50,
			CachedTokens:     400,
			Cost:             0.0006,
			CreatedAt:        sessTime.Add(12 * time.Second),
		},
		{
			GenerationID:     "gen-window-match",
			Model:            "deepseek-floor",
			Provider:         "StreamLake",
			SessionID:        "unmatched-session",
			TokensPrompt:     700,
			TokensCompletion: 70,
			CachedTokens:     500,
			Cost:             0.0007,
			CreatedAt:        sessTime.Add(35 * time.Second), // within 5 seconds of turn3
		},
		{
			GenerationID:     "gen-unlogged-missing",
			Model:            "deepseek/deepseek-v4.1-flash:floor",
			Provider:         "StreamLake",
			SessionID:        "sess-unlogged",
			TokensPrompt:     2000,
			TokensCompletion: 300,
			CachedTokens:     1500,
			Cost:             0.0020,
			CreatedAt:        sessTime.Add(2 * time.Hour),
			CacheCountsKnown: true,
		},
	}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}

	if recon.TotalUpstreamGenerations != 4 {
		t.Errorf("expected 4 total generations, got %d", recon.TotalUpstreamGenerations)
	}
	if recon.MatchedTurns != 1 {
		t.Errorf("expected only the exact-ID match, got %d matched turns", recon.MatchedTurns)
	}
	if recon.UnmatchedUpstream != 3 {
		t.Errorf("expected 3 unmatched upstream generations without heuristic pairing, got %d", recon.UnmatchedUpstream)
	}

	// Cost variance uses only the exact-ID match.
	expectedVariance := 0.0010 - 0.0044
	diff := recon.CostVarianceUSD - expectedVariance
	if diff < -0.00001 || diff > 0.00001 {
		t.Errorf("expected cost variance ~%f, got %f", expectedVariance, recon.CostVarianceUSD)
	}

	// Provider Adherence check: all 4 are floor models routed to StreamLake
	if recon.AdherenceStats.TotalFloorRequests != 4 {
		t.Errorf("expected 4 floor requests, got %d", recon.AdherenceStats.TotalFloorRequests)
	}
	if recon.AdherenceStats.UnexpectedHops != 0 {
		t.Errorf("expected 0 unexpected hops, got %d", recon.AdherenceStats.UnexpectedHops)
	}
	if recon.AdherenceStats.AdherenceRate == nil || *recon.AdherenceStats.AdherenceRate != 1.0 {
		t.Errorf("expected 100%% adherence rate, got %+v", recon.AdherenceStats.AdherenceRate)
	}
}

func TestReconcileSessionsClassifiesNormalExactIDMatch(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	prompt, completion := int64(1000), int64(100)
	gens := []*UpstreamGeneration{{
		GenerationID: "gen-normal",
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "StreamLake",
		Cost:         0.0020,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        "gen-normal",
		Time:      t0,
		ActualUSD: strPtr("0.0020"),
		Tokens: local.Tokens{
			Input:  local.Token{Value: &prompt},
			Output: local.Token{Value: &completion},
		},
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 1 || recon.NormalMatchedTurns != 1 {
		t.Errorf("expected 1 total and 1 normal match, got matched=%d normal=%d", recon.MatchedTurns, recon.NormalMatchedTurns)
	}
	if recon.ZeroLocalUsageMatches != 0 || recon.ZeroLocalUsageMatchCostUSD != 0 {
		t.Errorf("expected no zero-local-usage matches, got count=%d cost=%f", recon.ZeroLocalUsageMatches, recon.ZeroLocalUsageMatchCostUSD)
	}
	if recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
		t.Errorf("expected no unmatched rows, got unmatched=%d provider_only=%d", recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}

	data, err := json.Marshal(recon)
	if err != nil {
		t.Fatalf("marshal reconciliation: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("unmarshal reconciliation: %v", err)
	}
	if payload["normal_matched_turns"] != float64(1) {
		t.Errorf("expected normal_matched_turns=1 in JSON, got %v", payload["normal_matched_turns"])
	}
	if _, ok := payload["zero_local_usage_matches"]; ok {
		t.Errorf("expected zero_local_usage_matches omitted, got %v", payload["zero_local_usage_matches"])
	}
	if _, ok := payload["provider_only_unmatched"]; ok {
		t.Errorf("expected provider_only_unmatched omitted, got %v", payload["provider_only_unmatched"])
	}
}

func TestReconcileSessionsClassifiesExactIDZeroLocalUsageAbort(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	zero := int64(0)
	gens := []*UpstreamGeneration{{
		GenerationID: "gen-abort",
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "DeepInfra",
		Cost:         0.001340,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        "gen-abort",
		Time:      t0,
		ActualUSD: strPtr("0"),
		Tokens: local.Tokens{
			Input:     local.Token{Value: &zero},
			Output:    local.Token{Value: &zero},
			CacheRead: local.Token{Value: &zero},
		},
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 1 {
		t.Errorf("expected abort to remain an exact-ID match, got %d matched turns", recon.MatchedTurns)
	}
	if recon.NormalMatchedTurns != 0 || recon.ZeroLocalUsageMatches != 1 {
		t.Errorf("expected normal=0 zero-local=1, got normal=%d zero-local=%d", recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches)
	}
	if diff := recon.ZeroLocalUsageMatchCostUSD - 0.001340; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("expected zero-local-usage match cost 0.001340, got %f", recon.ZeroLocalUsageMatchCostUSD)
	}
	if recon.TotalLocalEstimatedCost != 0 || recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
		t.Errorf("unexpected totals: local=%f unmatched=%d provider_only=%d", recon.TotalLocalEstimatedCost, recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}

	data, err := json.Marshal(recon)
	if err != nil {
		t.Fatalf("marshal reconciliation: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("unmarshal reconciliation: %v", err)
	}
	if payload["zero_local_usage_matches"] != float64(1) {
		t.Errorf("expected zero_local_usage_matches=1 in JSON, got %v", payload["zero_local_usage_matches"])
	}
	if payload["zero_local_usage_match_cost_usd"] != 0.001340 {
		t.Errorf("expected zero_local_usage_match_cost_usd=0.001340 in JSON, got %v", payload["zero_local_usage_match_cost_usd"])
	}
}

func TestReconcileSessionsZeroCostWithLocalUsageIsNormalMatch(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	prompt := int64(50)
	gens := []*UpstreamGeneration{{
		GenerationID: "gen-free",
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "StreamLake",
		Cost:         0.0,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        "gen-free",
		Time:      t0,
		ActualUSD: strPtr("0"),
		Tokens:    local.Tokens{Input: local.Token{Value: &prompt}},
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.NormalMatchedTurns != 1 || recon.ZeroLocalUsageMatches != 0 {
		t.Errorf("expected zero-cost match with local usage to stay normal, got normal=%d zero-local=%d", recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches)
	}
}

func TestReconcileSessionsClassifiesProviderOnlyUnmatched(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	gens := []*UpstreamGeneration{{
		GenerationID: "gen-provider-only",
		Model:        "deepseek/deepseek-v4.1-flash:floor",
		Provider:     "StreamLake",
		Cost:         0.0020,
		CreatedAt:    t0,
	}}
	obs := []local.Observation{{
		ID:        "gen-unrelated-local",
		Time:      t0,
		ActualUSD: strPtr("0.0020"),
	}}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.MatchedTurns != 0 || recon.NormalMatchedTurns != 0 || recon.ZeroLocalUsageMatches != 0 {
		t.Errorf("expected no matches, got matched=%d normal=%d zero-local=%d", recon.MatchedTurns, recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches)
	}
	if recon.UnmatchedUpstream != 1 || recon.ProviderOnlyUnmatched != 1 {
		t.Errorf("expected 1 provider-only unmatched, got unmatched=%d provider_only=%d", recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}

	data, err := json.Marshal(recon)
	if err != nil {
		t.Fatalf("marshal reconciliation: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("unmarshal reconciliation: %v", err)
	}
	if payload["provider_only_unmatched"] != float64(1) || payload["unmatched_upstream"] != float64(1) {
		t.Errorf("expected provider-only unmatched in JSON, got provider_only=%v unmatched=%v", payload["provider_only_unmatched"], payload["unmatched_upstream"])
	}
}

func TestReconcileSessionsAbsentOrUnavailableLocalCountersClassifyZeroLocalUsage(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	prompt := int64(10)
	cases := []struct {
		name       string
		actualUSD  *string
		tokens     local.Tokens
		wantZero   int
		wantNormal int
	}{
		{
			name:       "absent tokens and absent cost",
			wantZero:   1,
			wantNormal: 0,
		},
		{
			name:       "absent tokens and unparseable cost",
			actualUSD:  strPtr("not-a-number"),
			wantZero:   1,
			wantNormal: 0,
		},
		{
			name:       "nonzero usage with absent cost stays normal",
			tokens:     local.Tokens{Input: local.Token{Value: &prompt}},
			wantZero:   0,
			wantNormal: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gens := []*UpstreamGeneration{{
				GenerationID: "gen-absent-counters",
				Model:        "deepseek/deepseek-v4.1-flash:floor",
				Provider:     "DeepInfra",
				Cost:         0.001340,
				CreatedAt:    t0,
			}}
			obs := []local.Observation{{
				ID:        "gen-absent-counters",
				Time:      t0,
				ActualUSD: tc.actualUSD,
				Tokens:    tc.tokens,
			}}

			recon, err := ReconcileSessions(gens, obs)
			if err != nil {
				t.Fatalf("ReconcileSessions failed: %v", err)
			}
			if recon.MatchedTurns != 1 || recon.NormalMatchedTurns != tc.wantNormal || recon.ZeroLocalUsageMatches != tc.wantZero {
				t.Errorf("matched=%d normal=%d zero-local=%d, want matched=1 normal=%d zero-local=%d",
					recon.MatchedTurns, recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches, tc.wantNormal, tc.wantZero)
			}
			if tc.wantZero == 1 {
				if diff := recon.ZeroLocalUsageMatchCostUSD - 0.001340; diff < -1e-9 || diff > 1e-9 {
					t.Errorf("expected zero-local-usage match cost 0.001340, got %f", recon.ZeroLocalUsageMatchCostUSD)
				}
			}
			if !recon.ClassificationConsistent() {
				t.Errorf("classification counts are inconsistent: %+v", recon)
			}
		})
	}
}

func TestReconcileSessionsMixedPartitionSumsZeroLocalUsageCost(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	prompt, completion, zero := int64(1000), int64(100), int64(0)
	gens := []*UpstreamGeneration{
		{GenerationID: "gen-normal-1", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", Cost: 0.0020, CreatedAt: t0},
		{GenerationID: "gen-normal-2", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", Cost: 0.0030, CreatedAt: t0},
		{GenerationID: "gen-abort-explicit", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "DeepInfra", Cost: 0.0010, CreatedAt: t0},
		{GenerationID: "gen-abort-unavailable", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "Inferact", Cost: 0.0005, CreatedAt: t0},
		{GenerationID: "gen-provider-only", Model: "deepseek/deepseek-v4.1-flash:floor", Provider: "StreamLake", Cost: 0.0040, CreatedAt: t0},
	}
	obs := []local.Observation{
		{
			ID:        "gen-normal-1",
			Time:      t0,
			ActualUSD: strPtr("0.0020"),
			Tokens:    local.Tokens{Input: local.Token{Value: &prompt}, Output: local.Token{Value: &completion}},
		},
		{
			ID:        "gen-normal-2",
			Time:      t0,
			ActualUSD: strPtr("0.0030"),
			Tokens:    local.Tokens{Input: local.Token{Value: &prompt}},
		},
		{
			ID:        "gen-abort-explicit",
			Time:      t0,
			ActualUSD: strPtr("0"),
			Tokens:    local.Tokens{Input: local.Token{Value: &zero}, Output: local.Token{Value: &zero}, Total: local.Token{Value: &zero}},
		},
		{
			ID:   "gen-abort-unavailable",
			Time: t0,
		},
		{
			ID:        "gen-local-only",
			Time:      t0,
			ActualUSD: strPtr("0.0100"),
		},
	}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.TotalUpstreamGenerations != 5 || recon.MatchedTurns != 4 || recon.NormalMatchedTurns != 2 || recon.ZeroLocalUsageMatches != 2 {
		t.Errorf("unexpected partition: total=%d matched=%d normal=%d zero-local=%d",
			recon.TotalUpstreamGenerations, recon.MatchedTurns, recon.NormalMatchedTurns, recon.ZeroLocalUsageMatches)
	}
	if diff := recon.ZeroLocalUsageMatchCostUSD - 0.0015; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("expected zero-local-usage match cost 0.0015, got %f", recon.ZeroLocalUsageMatchCostUSD)
	}
	if recon.UnmatchedUpstream != 1 || recon.ProviderOnlyUnmatched != 1 {
		t.Errorf("expected 1 unmatched and 1 provider-only, got unmatched=%d provider_only=%d", recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
	}
	if diff := recon.TotalLocalEstimatedCost - 0.0050; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("expected total local cost 0.0050, got %f", recon.TotalLocalEstimatedCost)
	}
	if diff := recon.TotalUpstreamBilledCost - 0.0105; diff < -1e-9 || diff > 1e-9 {
		t.Errorf("expected total upstream cost 0.0105, got %f", recon.TotalUpstreamBilledCost)
	}
	if !recon.ClassificationConsistent() {
		t.Errorf("classification counts are inconsistent: %+v", recon)
	}
}

func TestReconciliationClassificationConsistent(t *testing.T) {
	cases := []struct {
		name   string
		recon  *ReconciliationResult
		wantOK bool
	}{
		{
			name:   "new consistent summary",
			recon:  &ReconciliationResult{TotalUpstreamGenerations: 3, MatchedTurns: 2, NormalMatchedTurns: 1, ZeroLocalUsageMatches: 1, UnmatchedUpstream: 1, ProviderOnlyUnmatched: 1},
			wantOK: true,
		},
		{
			name:   "new empty summary",
			recon:  &ReconciliationResult{},
			wantOK: true,
		},
		{
			name:   "legacy summary with matches",
			recon:  &ReconciliationResult{TotalUpstreamGenerations: 3, MatchedTurns: 2, UnmatchedUpstream: 1},
			wantOK: false,
		},
		{
			name:   "legacy summary with unmatched only",
			recon:  &ReconciliationResult{TotalUpstreamGenerations: 1, UnmatchedUpstream: 1},
			wantOK: false,
		},
		{
			name:   "nil summary",
			recon:  nil,
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.recon.ClassificationConsistent(); got != tc.wantOK {
				t.Errorf("ClassificationConsistent() = %t, want %t", got, tc.wantOK)
			}
		})
	}
}

func TestReconcileSessionsEmptyResultOmitsClassificationFields(t *testing.T) {
	recon, err := ReconcileSessions(nil, nil)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	data, err := json.Marshal(recon)
	if err != nil {
		t.Fatalf("marshal reconciliation: %v", err)
	}
	for _, field := range []string{"normal_matched_turns", "zero_local_usage_matches", "zero_local_usage_match_cost_usd", "provider_only_unmatched"} {
		if strings.Contains(string(data), field) {
			t.Errorf("empty reconciliation JSON should omit %s: %s", field, data)
		}
	}
}

func TestProviderAdherenceDetection(t *testing.T) {
	gens := []*UpstreamGeneration{
		{
			GenerationID: "gen-lake",
			Model:        "deepseek/deepseek-v4.1-flash:floor",
			Provider:     "StreamLake",
			Cost:         0.001,
		},
		{
			GenerationID: "gen-hop-1",
			Model:        "deepseek/deepseek-v4.1-flash:floor",
			Provider:     "Together",
			Cost:         0.001,
		},
		{
			GenerationID: "gen-hop-2",
			Model:        "deepseek-floor",
			Provider:     "Fireworks",
			Cost:         0.001,
		},
	}

	recon, err := ReconcileSessions(gens, nil)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}

	if recon.AdherenceStats.TotalFloorRequests != 3 {
		t.Errorf("expected 3 floor requests, got %d", recon.AdherenceStats.TotalFloorRequests)
	}
	if recon.AdherenceStats.StreamLakeCount != 1 {
		t.Errorf("expected 1 StreamLake routed, got %d", recon.AdherenceStats.StreamLakeCount)
	}
	if recon.AdherenceStats.UnexpectedHops != 2 {
		t.Errorf("expected 2 unexpected hops, got %d", recon.AdherenceStats.UnexpectedHops)
	}
	if len(recon.AdherenceStats.Violations) != 2 {
		t.Errorf("expected 2 violation records, got %d", len(recon.AdherenceStats.Violations))
	}
}

func TestParseDotEnvAndKeyResolution(t *testing.T) {
	tmpDir := t.TempDir()
	envPath := filepath.Join(tmpDir, ".env")
	envContent := `
# Comment line
OPENROUTER_MANAGEMENT_KEY="mgmt-test-key-123"
OPENROUTER_API_KEY='api-test-key-456'
OTHER_KEY=something
`
	if err := os.WriteFile(envPath, []byte(envContent), 0600); err != nil {
		t.Fatalf("failed to write .env: %v", err)
	}

	parsed, err := ParseDotEnv(envPath)
	if err != nil {
		t.Fatalf("ParseDotEnv failed: %v", err)
	}
	if parsed["OPENROUTER_MANAGEMENT_KEY"] != "mgmt-test-key-123" {
		t.Errorf("unexpected mgmt key: %q", parsed["OPENROUTER_MANAGEMENT_KEY"])
	}
	if parsed["OPENROUTER_API_KEY"] != "api-test-key-456" {
		t.Errorf("unexpected api key: %q", parsed["OPENROUTER_API_KEY"])
	}

	// Test ResolveOpenRouterKeys is env-only and ignores .env files
	dummyLookup := func(k string) string { return "" }
	apiKey, mgmtKey := ResolveOpenRouterKeys(dummyLookup, tmpDir)
	if apiKey != "" || mgmtKey != "" {
		t.Errorf("expected ResolveOpenRouterKeys to ignore .env file, got apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
	}

	envLookup := func(k string) string {
		switch k {
		case "OPENROUTER_API_KEY":
			return "env-api-key"
		case "OPENROUTER_MANAGEMENT_KEY":
			return "env-mgmt-key"
		default:
			return ""
		}
	}
	apiKey, mgmtKey = ResolveOpenRouterKeys(envLookup, tmpDir)
	if apiKey != "env-api-key" || mgmtKey != "env-mgmt-key" {
		t.Errorf("ResolveOpenRouterKeys env lookup failed: apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
	}
}

func TestResolveOpenRouterKeysEnvOnlyIgnoresFiles(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_MANAGEMENT_KEY", "")

	// Seed ~/.config/tokenbadger/env
	cfgDir := filepath.Join(tmpHome, ".config", "tokenbadger")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatalf("failed to create cfgDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "env"), []byte(`export OPENROUTER_API_KEY="sk-or-tokenbadger-test"`), 0600); err != nil {
		t.Fatalf("failed to write env: %v", err)
	}

	// Seed ~/.config/tokenbadger/config.json
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"openrouter":{"api_key":"sk-or-config-json","management_key":"sk-or-config-mgmt"}}`), 0600); err != nil {
		t.Fatalf("failed to write config.json: %v", err)
	}

	// Seed Pi auth.json
	piDir := filepath.Join(tmpHome, ".pi", "agent")
	if err := os.MkdirAll(piDir, 0700); err != nil {
		t.Fatalf("failed to create piDir: %v", err)
	}
	t.Setenv("PI_AGENT_DIR", piDir)
	if err := os.WriteFile(filepath.Join(piDir, "auth.json"), []byte(`{"providers":{"openrouter":{"apiKey":"sk-or-pi-auth"}}}`), 0600); err != nil {
		t.Fatalf("failed to write auth.json: %v", err)
	}

	// nil lookup uses process env, which has no OpenRouter keys: all file sources must be ignored.
	apiKey, mgmtKey := ResolveOpenRouterKeys(nil)
	if apiKey != "" || mgmtKey != "" {
		t.Errorf("expected empty keys when env vars are unset (files must not be scraped), got apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
	}

	// Setting OPENROUTER_API_KEY in env resolves apiKey only: a management
	// slot must not be inferred from an ordinary key.
	t.Setenv("OPENROUTER_API_KEY", "sk-or-env-only")
	apiKey, mgmtKey = ResolveOpenRouterKeys(nil)
	if apiKey != "sk-or-env-only" || mgmtKey != "" {
		t.Errorf("expected env API key only, got apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
	}

	// Setting only OPENROUTER_MANAGEMENT_KEY still fills apiKey so key-compatible
	// CLI surfaces keep working.
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_MANAGEMENT_KEY", "sk-or-mgmt-only")
	apiKey, mgmtKey = ResolveOpenRouterKeys(nil)
	if apiKey != "sk-or-mgmt-only" || mgmtKey != "sk-or-mgmt-only" {
		t.Errorf("expected env management key fallback for apiKey, got apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
	}
}

func TestAutoSyncer(t *testing.T) {
	syncer := NewAutoSyncer(SyncOptions{
		APIKey: "test-api-key",
	}, 10*time.Minute)

	if syncer.interval != 10*time.Minute {
		t.Fatalf("expected 10m interval, got %v", syncer.interval)
	}

	defaultSyncer := NewAutoSyncer(SyncOptions{}, 0)
	if defaultSyncer.interval != 15*time.Minute {
		t.Fatalf("expected 15m default interval, got %v", defaultSyncer.interval)
	}

	// Manually set lastSync to recent
	syncer.mu.Lock()
	syncer.lastSync = time.Now()
	syncer.mu.Unlock()

	// Should not trigger when not force and not due
	triggered := syncer.SyncAsync(context.Background(), false)
	if triggered {
		t.Fatalf("expected SyncAsync to return false when not due")
	}

	// StartAutoLoop should run and return a clean stop function
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := syncer.StartAutoLoop(ctx)
	stop()
}

func TestClassifySyncErrorCategories(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"auth 401", &HTTPStatusError{StatusCode: 401}, SyncErrorAuth},
		{"auth 403", &HTTPStatusError{StatusCode: 403}, SyncErrorAuth},
		{"rate limited", &HTTPStatusError{StatusCode: 429}, SyncErrorRateLimited},
		{"http status", &HTTPStatusError{StatusCode: 500}, SyncErrorHTTPStatus},
		{"timeout", context.DeadlineExceeded, SyncErrorTimeout},
		{"truncated", ErrAnalyticsTruncated, SyncErrorTruncated},
		{"missing key", errors.New("no OpenRouter API key found; please set OPENROUTER_MANAGEMENT_KEY or OPENROUTER_API_KEY in environment or .env"), SyncErrorMissingKey},
		{"invalid response", errors.New("invalid key response format"), SyncErrorInvalidResponse},
		{"write error", errors.New("failed writing sync summary: disk full"), SyncErrorWrite},
		{"unknown", errors.New("something else"), SyncErrorUnknown},
	}
	for _, tc := range cases {
		if got := ClassifySyncError(tc.err); got != tc.want {
			t.Errorf("%s: ClassifySyncError = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := ClassifySyncError(nil); got != "" {
		t.Errorf("nil error category = %q, want empty", got)
	}
}

func TestAnalyticsTruncationDetection(t *testing.T) {
	cases := []struct {
		name     string
		data     map[string]any
		rowCount int
		want     bool
	}{
		{"metadata truncated", map[string]any{"metadata": map[string]any{"truncated": true, "row_count": 1}}, 1, true},
		{"row_count mismatch", map[string]any{"metadata": map[string]any{"truncated": false, "row_count": 5}}, 1, true},
		{"malformed truncated", map[string]any{"metadata": map[string]any{"truncated": "yes"}}, 1, true},
		{"row limit without metadata", map[string]any{}, analyticsQueryLimit, true},
		{"complete metadata", map[string]any{"metadata": map[string]any{"truncated": false, "row_count": 1}}, 1, false},
		{"legacy missing metadata small page", map[string]any{}, 3, false},
	}
	for _, tc := range cases {
		if got := analyticsResponseTruncated(tc.data, tc.rowCount); got != tc.want {
			t.Errorf("%s: analyticsResponseTruncated = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestSyncOpenRouterFailurePersistsHealthPreservesDataAndRecovers(t *testing.T) {
	var mode atomic.Int32 // 0 = gen-1 success, 1 = all endpoints 500, 2 = gen-2 success
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			if mode.Load() == 1 {
				http.Error(w, "upstream failure", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"label": "test-label", "usage": 5.0, "limit_remaining": 45.0,
			}})
		case "/api/v1/activity":
			if mode.Load() == 1 {
				http.Error(w, "upstream failure", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"date": "2026-10-10", "model": "deepseek/deepseek-v4.1-flash:floor", "usage": 0.05, "requests": 10},
			}})
		case "/api/v1/analytics/query":
			m := mode.Load()
			if m == 1 {
				http.Error(w, "upstream failure", http.StatusInternalServerError)
				return
			}
			id := "gen-1"
			cost := 0.001
			stamp := "2026-10-10T12:00:00Z"
			if m == 2 {
				id = "gen-2"
				cost = 0.002
				stamp = "2026-10-11T12:00:00Z"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": id, "model": "deepseek/deepseek-v4.1-flash:floor",
					"provider": "StreamLake", "session_id": "session-1",
					"tokens_prompt": 1000, "tokens_completion": 100, "cached_tokens": 800,
					"total_usage": cost, "created_at": stamp,
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "super-secret-key",
		ManagementKey: "super-secret-key",
		Client:        ts.Client(),
	}
	first, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("first sync failed: %v", err)
	}
	if first.Status != "success" || first.GenerationsCount != 1 || first.LastSuccessAt == nil {
		t.Fatalf("unexpected first summary: %+v", first)
	}
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	genBefore, err := os.ReadFile(genFile)
	if err != nil {
		t.Fatal(err)
	}
	firstSuccess := *first.LastSuccessAt
	time.Sleep(2 * time.Millisecond)

	mode.Store(1)
	failed, err := SyncOpenRouter(context.Background(), opts)
	if err == nil {
		t.Fatal("expected failure on upstream 500")
	}
	if failed == nil || failed.Status != "error" || failed.LastErrorCategory != SyncErrorHTTPStatus || failed.LastErrorComponent != SyncComponentAnalytics {
		t.Fatalf("unexpected failure summary: %+v err=%v", failed, err)
	}
	if len(failed.ComponentErrors) != 3 ||
		failed.ComponentErrors[0].Component != SyncComponentKey || failed.ComponentErrors[0].Category != SyncErrorHTTPStatus ||
		failed.ComponentErrors[1].Component != SyncComponentActivity || failed.ComponentErrors[1].Category != SyncErrorHTTPStatus ||
		failed.ComponentErrors[2].Component != SyncComponentAnalytics || failed.ComponentErrors[2].Category != SyncErrorHTTPStatus {
		t.Fatalf("all component failures not preserved: %+v", failed.ComponentErrors)
	}
	if failed.LastSuccessAt == nil || !failed.LastSuccessAt.Equal(firstSuccess) {
		t.Fatalf("failure must preserve last success %v, got %v", firstSuccess, failed.LastSuccessAt)
	}
	if !failed.LastAttemptAt.After(firstSuccess) {
		t.Fatalf("failure must advance last attempt, got %v vs first success %v", failed.LastAttemptAt, firstSuccess)
	}
	if failed.ConsecutiveFailures != 1 {
		t.Fatalf("consecutive failures = %d, want 1", failed.ConsecutiveFailures)
	}
	if failed.GenerationsCount != first.GenerationsCount || failed.TotalCostUSD != first.TotalCostUSD {
		t.Fatalf("prior aggregate data not preserved: first=%+v failed=%+v", first, failed)
	}
	if failed.KeyInfo == nil || failed.KeyInfo.Label != first.KeyInfo.Label || len(failed.Activity) != len(first.Activity) {
		t.Fatalf("prior key/activity data not preserved: %+v", failed)
	}
	genAfterFail, err := os.ReadFile(genFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(genAfterFail) != string(genBefore) {
		t.Fatalf("failed sync modified generations file:\nbefore=%s\nafter=%s", genBefore, genAfterFail)
	}
	syncFile := filepath.Join(tmpDir, "openrouter_sync.json")
	raw, err := os.ReadFile(syncFile)
	if err != nil {
		t.Fatalf("failure health not persisted: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-key") || strings.Contains(string(raw), "gen-1") {
		t.Fatalf("persisted health leaked credential or raw generation ID: %s", raw)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Status != "error" || persisted.LastErrorCategory != SyncErrorHTTPStatus ||
		persisted.LastSuccessAt == nil || !persisted.LastSuccessAt.Equal(firstSuccess) ||
		persisted.ConsecutiveFailures != 1 || persisted.GenerationsCount != 1 {
		t.Fatalf("persisted failure health mismatch: %+v", persisted)
	}
	if len(persisted.ComponentErrors) != 3 ||
		persisted.ComponentErrors[0].Component != SyncComponentKey ||
		persisted.ComponentErrors[1].Component != SyncComponentActivity ||
		persisted.ComponentErrors[2].Component != SyncComponentAnalytics {
		t.Fatalf("persisted component failures not preserved: %+v", persisted.ComponentErrors)
	}

	time.Sleep(2 * time.Millisecond)
	mode.Store(2)
	recovered, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("recovery sync failed: %v", err)
	}
	if recovered.Status != "success" || recovered.LastErrorCategory != "" || recovered.LastErrorComponent != "" || len(recovered.ComponentErrors) != 0 {
		t.Fatalf("recovery did not clear error health: %+v", recovered)
	}
	if recovered.ConsecutiveFailures != 0 {
		t.Fatalf("recovery consecutive failures = %d, want 0", recovered.ConsecutiveFailures)
	}
	if recovered.LastSuccessAt == nil || !recovered.LastSuccessAt.After(firstSuccess) {
		t.Fatalf("recovery did not advance last success: %v", recovered.LastSuccessAt)
	}
	if gens, err := readExistingGenerations(genFile); err != nil || recovered.GenerationsCount != 2 || len(gens) != 2 {
		t.Fatalf("recovery did not preserve existing generations and add new: %+v err=%v", recovered, err)
	}
}

func TestSyncOpenRouterPartialKeyFailureSurfacesAndPreservesPriorKey(t *testing.T) {
	var mode atomic.Int32 // 0 success, 1 key 500, 2 success again
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			if mode.Load() == 1 {
				http.Error(w, "key endpoint unavailable", http.StatusInternalServerError)
				return
			}
			label := "label-one"
			if mode.Load() == 2 {
				label = "label-two"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": label, "usage": 5.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"date": "2026-10-10", "model": "deepseek/deepseek-v4.1-flash:floor", "usage": 0.01, "requests": 2},
			}})
		case "/api/v1/analytics/query":
			n := mode.Load()
			id := "gen-p1"
			if n == 1 {
				id = "gen-p2"
			} else if n == 2 {
				id = "gen-p3"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": id, "model": "deepseek/deepseek-v4.1-flash:floor",
					"provider": "StreamLake", "session_id": "session-1",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
					"total_usage": 0.001, "created_at": "2026-10-10T12:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	}
	if _, err := SyncOpenRouter(context.Background(), opts); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	mode.Store(1)
	partial, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("key-only failure must stay non-fatal for generations sync: %v", err)
	}
	if partial.Status != "partial_error" || partial.LastErrorCategory != SyncErrorHTTPStatus || partial.LastErrorComponent != SyncComponentKey {
		t.Fatalf("partial error not surfaced: %+v", partial)
	}
	if partial.KeyInfo == nil || partial.KeyInfo.Label != "label-one" {
		t.Fatalf("prior key info not preserved: %+v", partial.KeyInfo)
	}
	if partial.GenerationsCount != 2 {
		t.Fatalf("new generations not merged on partial error: %+v", partial)
	}
	mode.Store(2)
	recovered, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("recovery failed: %v", err)
	}
	if recovered.Status != "success" || recovered.LastErrorCategory != "" || recovered.LastErrorComponent != "" {
		t.Fatalf("recovery did not clear partial error: %+v", recovered)
	}
	if recovered.KeyInfo == nil || recovered.KeyInfo.Label != "label-two" {
		t.Fatalf("recovered key info not refreshed: %+v", recovered.KeyInfo)
	}
}

func TestFetchAnalyticsGenerationsSplitsTruncatedRange(t *testing.T) {
	var requests atomic.Int32
	since := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	until := since.Add(24 * time.Hour)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		tr, _ := req["time_range"].(map[string]any)
		start, _ := time.Parse(time.RFC3339, tr["start"].(string))
		end, _ := time.Parse(time.RFC3339, tr["end"].(string))
		if end.Sub(start) > 12*time.Hour {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": true, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-truncated-outer", "model": "m", "provider": "p",
					"session_id": "s", "tokens_prompt": 1, "tokens_completion": 1,
					"cached_tokens": 0, "total_usage": 0.001, "created_at": start.Format(time.RFC3339),
				}},
			}})
			return
		}
		id := "gen-b"
		created := start.Add(time.Hour)
		if start.Equal(since) {
			id = "gen-a"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": false, "row_count": 1},
			"data": []any{map[string]any{
				"generation_id": id, "model": "m", "provider": "p", "session_id": "s",
				"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
				"total_usage": 0.001, "created_at": created.Format(time.RFC3339),
			}},
		}})
	}))
	defer ts.Close()

	gens, meta, err := FetchAnalyticsGenerationsWithMetadata(context.Background(), ts.Client(), ts.URL, "mgmt-key", since, until)
	if err != nil {
		t.Fatalf("FetchAnalyticsGenerations failed: %v", err)
	}
	if len(gens) != 2 || gens[0].GenerationID != "gen-a" || gens[1].GenerationID != "gen-b" {
		t.Fatalf("expected complete split leaves gen-a/gen-b, got %+v", gens)
	}
	if got := requests.Load(); got < 3 {
		t.Fatalf("expected range split requests >= 3, got %d", got)
	}
	if meta == nil || meta.WindowComplete == nil || !*meta.WindowComplete || meta.TotalFetched != 2 {
		t.Fatalf("split metadata not complete: %+v", meta)
	}
	var sawTruncated, sawCompleteLeaf bool
	for _, q := range meta.Queries {
		if q.RowCount == nil || q.QueryTimeMS == nil {
			t.Fatalf("query metadata missing row count or time: %+v", q)
		}
		if q.Truncated != nil && *q.Truncated {
			sawTruncated = true
			if q.IDSetMatch != nil {
				t.Fatalf("truncated query must not claim ID-set match: %+v", q)
			}
		}
		if q.Truncated != nil && !*q.Truncated {
			sawCompleteLeaf = true
			if q.IDSetMatch == nil || !*q.IDSetMatch {
				t.Fatalf("complete leaf query must record ID-set match: %+v", q)
			}
		}
	}
	if !sawTruncated || !sawCompleteLeaf {
		t.Fatalf("expected both truncated outer and complete leaf query metadata: %+v", meta.Queries)
	}
}

func TestFetchAnalyticsGenerationsSplitsOversizeDateRange(t *testing.T) {
	var requests atomic.Int32
	until := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	since := until.Add(-63 * 24 * time.Hour)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		tr, _ := req["time_range"].(map[string]any)
		start, _ := time.Parse(time.RFC3339, tr["start"].(string))
		end, _ := time.Parse(time.RFC3339, tr["end"].(string))
		if end.Sub(start) > 31*24*time.Hour {
			http.Error(w, `{"error":{"message":"time_range exceeds maximum of 31 days"}}`, http.StatusBadRequest)
			return
		}
		_ = n
		id := fmt.Sprintf("gen-%d", start.Unix())
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": false, "row_count": 1},
			"data": []any{map[string]any{
				"generation_id": id, "model": "deepseek/deepseek-v4.1-flash:floor", "provider": "p", "session_id": "s",
				"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
				"total_usage": 0.001, "created_at": start.Format(time.RFC3339),
			}},
		}})
	}))
	defer ts.Close()

	gens, err := FetchAnalyticsGenerations(context.Background(), ts.Client(), ts.URL, "mgmt-key", since, until)
	if err != nil {
		t.Fatalf("FetchAnalyticsGenerations failed: %v", err)
	}
	if len(gens) != 4 {
		t.Fatalf("expected four bounded leaves for 63 days, got %d", len(gens))
	}
}

func TestSyncOpenRouterUnresolvedTruncationIsIncompleteAndPreservesPrior(t *testing.T) {
	var truncated atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			if truncated.Load() {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"metadata": map[string]any{"truncated": true, "row_count": 1},
					"data": []any{map[string]any{
						"generation_id": "gen-partial", "model": "m", "provider": "p",
						"session_id": "s", "tokens_prompt": 1, "tokens_completion": 1,
						"cached_tokens": 0, "total_usage": 0.001, "created_at": "2026-10-10T01:00:00Z",
					}},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-complete", "model": "m", "provider": "p",
					"session_id": "s", "tokens_prompt": 100, "tokens_completion": 10,
					"cached_tokens": 50, "total_usage": 0.001, "created_at": "2026-10-10T01:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	}
	first, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	genBefore, _ := os.ReadFile(genFile)

	truncated.Store(true)
	// A 30-second window is below the minimum split size, so truncation cannot
	// converge and must surface as an explicit incomplete state.
	opts.Since = time.Now().UTC().Add(-30 * time.Second)
	incomplete, err := SyncOpenRouter(context.Background(), opts)
	if !errors.Is(err, ErrAnalyticsTruncated) {
		t.Fatalf("expected ErrAnalyticsTruncated, got %v", err)
	}
	if incomplete.Status != "incomplete" || !incomplete.Incomplete || !incomplete.Truncated ||
		incomplete.LastErrorCategory != SyncErrorTruncated || incomplete.LastErrorComponent != SyncComponentAnalytics {
		t.Fatalf("unexpected incomplete summary: %+v", incomplete)
	}
	if incomplete.LastSuccessAt == nil || first.LastSuccessAt == nil || !incomplete.LastSuccessAt.Equal(*first.LastSuccessAt) {
		t.Fatalf("incomplete attempt must preserve last success: %+v", incomplete)
	}
	if incomplete.GenerationsCount != 1 || incomplete.TotalCostUSD != first.TotalCostUSD {
		t.Fatalf("incomplete attempt must preserve prior aggregates: %+v", incomplete)
	}
	genAfter, _ := os.ReadFile(genFile)
	if string(genAfter) != string(genBefore) {
		t.Fatalf("incomplete truncated attempt modified generations file")
	}
	raw, _ := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if !strings.Contains(string(raw), `"incomplete": true`) || !strings.Contains(string(raw), `"truncated": true`) {
		t.Fatalf("incomplete state not persisted: %s", raw)
	}
	am := incomplete.AnalyticsMetadata
	if am == nil || am.WindowComplete == nil || *am.WindowComplete {
		t.Fatalf("incomplete analytics metadata missing or claimed complete: %+v", am)
	}
	if am.TotalFetched != 0 || len(am.Queries) == 0 {
		t.Fatalf("incomplete analytics metadata mismatch: %+v", am)
	}
	if am.Queries[0].Truncated == nil || !*am.Queries[0].Truncated || am.Queries[0].RowCount == nil || *am.Queries[0].RowCount != 1 {
		t.Fatalf("incomplete query metadata mismatch: %+v", am.Queries[0])
	}
	if !strings.Contains(string(raw), `"analytics_metadata"`) || !strings.Contains(string(raw), `"window_complete": false`) {
		t.Fatalf("analytics metadata not persisted on incomplete sync: %s", raw)
	}
	if strings.Contains(string(raw), "gen-partial") || strings.Contains(string(raw), "test-key") {
		t.Fatalf("incomplete summary leaked IDs or key: %s", raw)
	}
}

func waitAutoSyncerIdle(t *testing.T, s *AutoSyncer) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		idle := !s.syncing
		s.mu.Unlock()
		if idle {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("AutoSyncer did not become idle")
}

func TestAutoSyncerHealthPersistenceFailureAndRecovery(t *testing.T) {
	var mode atomic.Int32 // 0 success gen-a, 1 all 500, 2 success gen-b
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			if mode.Load() == 1 {
				http.Error(w, "fail", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			if mode.Load() == 1 {
				http.Error(w, "fail", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			if mode.Load() == 1 {
				http.Error(w, "fail", http.StatusInternalServerError)
				return
			}
			id := "gen-auto-a"
			stamp := "2026-10-10T12:00:00Z"
			if mode.Load() == 2 {
				id = "gen-auto-b"
				stamp = "2026-10-11T12:00:00Z"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": id, "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
					"total_usage": 0.001, "created_at": stamp,
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
		Observations:  []local.Observation{},
	}
	syncer := NewAutoSyncer(opts, 10*time.Minute)
	var mu sync.Mutex
	var seen []string
	syncer.SetResultHandler(func(sum *SyncSummary, err error) {
		mu.Lock()
		defer mu.Unlock()
		if sum != nil {
			seen = append(seen, sum.Status+":"+sum.LastErrorCategory)
		}
	})
	if !syncer.SyncAsync(context.Background(), true) {
		t.Fatal("expected forced sync to trigger")
	}
	waitAutoSyncerIdle(t, syncer)
	if got := syncer.Health(time.Now()).Status; got != "ok" {
		t.Fatalf("health after success = %q, want ok", got)
	}
	if got := syncer.Health(time.Now().Add(3 * time.Hour)).Status; got != "stale" {
		t.Fatalf("health after age = %q, want stale", got)
	}
	prevSuccess := syncer.LastSyncTime()
	if prevSuccess.IsZero() {
		t.Fatal("last sync time not updated")
	}

	mode.Store(1)
	time.Sleep(2 * time.Millisecond)
	if !syncer.SyncAsync(context.Background(), true) {
		t.Fatal("expected forced failure sync to trigger")
	}
	waitAutoSyncerIdle(t, syncer)
	res := syncer.LastResult()
	if res == nil || res.Status != "error" || res.LastErrorCategory != SyncErrorHTTPStatus {
		t.Fatalf("failure result not exposed: %+v", res)
	}
	if !syncer.LastSyncTime().Equal(prevSuccess) {
		t.Fatalf("failure moved last success: got %v want %v", syncer.LastSyncTime(), prevSuccess)
	}
	health := syncer.Health(time.Now())
	if health.Status != "error" || health.LastErrorCategory != SyncErrorHTTPStatus || health.ConsecutiveFailures != 1 {
		t.Fatalf("unexpected failure health: %+v", health)
	}
	mu.Lock()
	sawFailure := len(seen) >= 1 && strings.HasPrefix(seen[len(seen)-1], "error:")
	mu.Unlock()
	if !sawFailure {
		t.Fatalf("result handler did not observe failure: %v", seen)
	}

	// A fresh AutoSyncer must expose the persisted health without syncing first.
	restarted := NewAutoSyncer(opts, 10*time.Minute)
	restartedHealth := restarted.Health(time.Now())
	if restartedHealth.Status != "error" || restartedHealth.LastErrorCategory != SyncErrorHTTPStatus ||
		restartedHealth.LastSuccessAt == nil || !restartedHealth.LastSuccessAt.Equal(prevSuccess) {
		t.Fatalf("persisted health not loaded after restart: %+v", restartedHealth)
	}
	if lr := restarted.LastResult(); lr == nil || lr.Status != "error" {
		t.Fatalf("persisted result not loaded after restart: %+v", lr)
	}
	if !restarted.LastSyncTime().Equal(prevSuccess) {
		t.Fatalf("persisted last success not loaded: got %v want %v", restarted.LastSyncTime(), prevSuccess)
	}

	mode.Store(2)
	time.Sleep(2 * time.Millisecond)
	if !syncer.SyncAsync(context.Background(), true) {
		t.Fatal("expected forced recovery sync to trigger")
	}
	waitAutoSyncerIdle(t, syncer)
	recovered := syncer.LastResult()
	if recovered == nil || recovered.Status != "success" || recovered.LastErrorCategory != "" {
		t.Fatalf("recovery result not exposed: %+v", recovered)
	}
	if !syncer.LastSyncTime().After(prevSuccess) {
		t.Fatalf("recovery did not advance last success: %v", syncer.LastSyncTime())
	}
	health = syncer.Health(time.Now())
	if health.Status != "ok" || health.LastErrorCategory != "" || health.ConsecutiveFailures != 0 {
		t.Fatalf("unexpected recovered health: %+v", health)
	}
	if gens, err := readExistingGenerations(filepath.Join(tmpDir, "openrouter_generations.jsonl")); err != nil || len(gens) != 2 {
		t.Fatalf("recovery did not preserve/add generations: got %d err=%v", len(gens), err)
	}
}

func TestSyncOpenRouterPersistsAnalyticsMetadataComplete(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 2.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-meta-complete", "model": "m", "provider": "p",
					"session_id": "s", "tokens_prompt": 100, "tokens_completion": 10,
					"cached_tokens": 50, "total_usage": 0.001, "created_at": "2026-10-10T02:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	since := time.Now().UTC().Add(-24 * time.Hour)
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         since,
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "super-secret-key",
		ManagementKey: "super-secret-key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	am := summary.AnalyticsMetadata
	if am == nil || am.WindowComplete == nil || !*am.WindowComplete {
		t.Fatalf("complete analytics metadata missing: %+v", am)
	}
	if !am.WindowStart.Equal(since) || !am.WindowEnd.After(since) {
		t.Fatalf("requested window mismatch: %+v", am)
	}
	if am.TotalFetched != 1 || len(am.Queries) != 3 {
		t.Fatalf("fetched/query metadata mismatch: %+v", am)
	}
	wantDims := []string{"provider", "model", "session_id"}
	for i, q := range am.Queries {
		if q.Dimension != wantDims[i] {
			t.Fatalf("query %d dimension = %q, want %q", i, q.Dimension, wantDims[i])
		}
		if q.RowCount == nil || *q.RowCount != 1 {
			t.Fatalf("query %d row count = %v, want 1", i, q.RowCount)
		}
		if q.Truncated == nil || *q.Truncated {
			t.Fatalf("query %d truncated = %v, want false", i, q.Truncated)
		}
		if q.IDSetMatch == nil || !*q.IDSetMatch {
			t.Fatalf("query %d id_set_match = %v, want true", i, q.IDSetMatch)
		}
		if q.QueryTimeMS == nil || *q.QueryTimeMS < 0 {
			t.Fatalf("query %d query_time_ms = %v, want recorded", i, q.QueryTimeMS)
		}
		if q.Start.IsZero() || q.End.IsZero() {
			t.Fatalf("query %d missing requested range: %+v", i, q)
		}
	}

	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "gen-meta-complete") || strings.Contains(string(raw), "super-secret-key") {
		t.Fatalf("sync summary leaked generation ID or key: %s", raw)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.AnalyticsMetadata == nil || persisted.AnalyticsMetadata.WindowComplete == nil ||
		!*persisted.AnalyticsMetadata.WindowComplete || persisted.AnalyticsMetadata.TotalFetched != 1 ||
		len(persisted.AnalyticsMetadata.Queries) != 3 {
		t.Fatalf("persisted analytics metadata mismatch: %+v", persisted.AnalyticsMetadata)
	}
}

func TestReadLegacySyncSummaryWithoutAnalyticsMetadata(t *testing.T) {
	tmpDir := t.TempDir()
	legacy := `{
  "synced_at": "2026-10-10T00:00:00Z",
  "since": "2026-10-08T00:00:00Z",
  "status": "success",
  "generations_count": 3,
  "total_cost_usd": 0.02,
  "generations_file": "/tmp/old/openrouter_generations.jsonl"
}`
	if err := os.WriteFile(filepath.Join(tmpDir, "openrouter_sync.json"), []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	summary := readSyncSummaryFile(tmpDir)
	if summary == nil {
		t.Fatal("legacy summary did not load")
	}
	if summary.Status != "success" || summary.GenerationsCount != 3 {
		t.Fatalf("legacy summary fields not preserved: %+v", summary)
	}
	if summary.LastSuccessAt == nil || !summary.LastSuccessAt.Equal(summary.SyncedAt) {
		t.Fatalf("legacy summary last-success compatibility broken: %+v", summary)
	}
	if summary.AnalyticsMetadata != nil {
		t.Fatalf("legacy summary must not invent analytics metadata: %+v", summary.AnalyticsMetadata)
	}
}

func checkComponentFailures(t *testing.T, label string, got []SyncComponentFailure, want []SyncComponentFailure) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: component failures = %+v, want %+v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: component failure[%d] = %+v, want %+v", label, i, got[i], want[i])
		}
	}
}

func TestSyncOpenRouterPreservesAllComponentFailureCategories(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			http.Error(w, "forbidden", http.StatusForbidden)
		case "/api/v1/activity":
			http.Error(w, "slow down", http.StatusTooManyRequests)
		case "/api/v1/analytics/query":
			http.Error(w, "upstream failure", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "api-key",
		ManagementKey: "mgmt-key",
		Client:        ts.Client(),
	})
	if err == nil {
		t.Fatal("expected analytics failure")
	}
	if summary == nil || summary.Status != "error" ||
		summary.LastErrorCategory != SyncErrorHTTPStatus || summary.LastErrorComponent != SyncComponentAnalytics {
		t.Fatalf("deterministic primary failure not set: %+v", summary)
	}
	want := []SyncComponentFailure{
		{Component: SyncComponentKey, Category: SyncErrorAuth},
		{Component: SyncComponentActivity, Category: SyncErrorRateLimited},
		{Component: SyncComponentAnalytics, Category: SyncErrorHTTPStatus},
	}
	checkComponentFailures(t, "summary", summary.ComponentErrors, want)

	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatalf("failed reading persisted summary: %v", err)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("bad persisted summary: %v", err)
	}
	checkComponentFailures(t, "persisted", persisted.ComponentErrors, want)
	if persisted.LastErrorCategory != SyncErrorHTTPStatus || persisted.LastErrorComponent != SyncComponentAnalytics {
		t.Fatalf("persisted primary failure mismatch: %+v", persisted)
	}
}

func TestSyncOpenRouterPartialErrorPreservesBothNonFatalComponents(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case "/api/v1/activity":
			http.Error(w, "rate limited", http.StatusTooManyRequests)
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-partial-components", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 1, "cached_tokens": 0,
					"total_usage": 0.001, "created_at": "2026-10-10T12:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "api-key",
		ManagementKey: "mgmt-key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("non-fatal component failure should not fail sync: %v", err)
	}
	if summary.Status != "partial_error" ||
		summary.LastErrorCategory != SyncErrorAuth || summary.LastErrorComponent != SyncComponentKey {
		t.Fatalf("partial error primary mismatch: %+v", summary)
	}
	checkComponentFailures(t, "summary", summary.ComponentErrors, []SyncComponentFailure{
		{Component: SyncComponentKey, Category: SyncErrorAuth},
		{Component: SyncComponentActivity, Category: SyncErrorRateLimited},
	})

	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatalf("failed reading persisted summary: %v", err)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("bad persisted summary: %v", err)
	}
	checkComponentFailures(t, "persisted", persisted.ComponentErrors, []SyncComponentFailure{
		{Component: SyncComponentKey, Category: SyncErrorAuth},
		{Component: SyncComponentActivity, Category: SyncErrorRateLimited},
	})
}

func TestSyncOpenRouterMissingManagementKeyClassifiesMissingKey(t *testing.T) {
	var activityCalls atomic.Int32
	var analyticsCalls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			if got := r.Header.Get("Authorization"); got != "Bearer api-only-secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": "api-key-label", "usage": 1.0}})
		case "/api/v1/activity":
			activityCalls.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case "/api/v1/analytics/query":
			analyticsCalls.Add(1)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "api-only-secret",
		Lookup:        func(string) string { return "" },
		Client:        ts.Client(),
	})
	if err == nil {
		t.Fatal("expected missing management key failure")
	}
	if !errors.Is(err, errMissingManagementKey) {
		t.Fatalf("expected errMissingManagementKey, got %v", err)
	}
	if activityCalls.Load() != 0 || analyticsCalls.Load() != 0 {
		t.Fatalf("management-only endpoints called with API key alone: activity=%d analytics=%d",
			activityCalls.Load(), analyticsCalls.Load())
	}
	if summary == nil || summary.Status != "error" ||
		summary.LastErrorCategory != SyncErrorMissingKey || summary.LastErrorComponent != SyncComponentAnalytics {
		t.Fatalf("missing management key not classified as missing_key: %+v", summary)
	}
	if summary.KeyInfo == nil || summary.KeyInfo.Label != "api-key-label" {
		t.Fatalf("key-info fetch with API key should still work: %+v", summary.KeyInfo)
	}
	checkComponentFailures(t, "summary", summary.ComponentErrors, []SyncComponentFailure{
		{Component: SyncComponentActivity, Category: SyncErrorMissingKey},
		{Component: SyncComponentAnalytics, Category: SyncErrorMissingKey},
	})

	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatalf("failed reading persisted summary: %v", err)
	}
	if strings.Contains(string(raw), "api-only-secret") {
		t.Fatalf("persisted health leaked credential: %s", raw)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatalf("bad persisted summary: %v", err)
	}
	checkComponentFailures(t, "persisted", persisted.ComponentErrors, []SyncComponentFailure{
		{Component: SyncComponentActivity, Category: SyncErrorMissingKey},
		{Component: SyncComponentAnalytics, Category: SyncErrorMissingKey},
	})
}

func TestAutoSyncerRespectsReconcileOption(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-auto-reconcile", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 1, "cached_tokens": 0,
					"total_usage": 0.001, "created_at": "2026-10-10T12:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	for _, tc := range []struct {
		name      string
		reconcile bool
	}{
		{name: "disabled", reconcile: false},
		{name: "enabled", reconcile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			syncer := NewAutoSyncer(SyncOptions{
				Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
				DurableDir:    t.TempDir(),
				OpenRouterURL: ts.URL,
				APIKey:        "api-key",
				ManagementKey: "mgmt-key",
				Reconcile:     tc.reconcile,
				Observations:  []local.Observation{},
				Client:        ts.Client(),
			}, time.Hour)
			if !syncer.SyncAsync(context.Background(), true) {
				t.Fatal("expected forced sync to trigger")
			}
			waitAutoSyncerIdle(t, syncer)
			res := syncer.LastResult()
			if res == nil || res.Status != "success" {
				t.Fatalf("auto sync did not succeed: %+v", res)
			}
			if gotReconciled := res.Reconciliation != nil; gotReconciled != tc.reconcile {
				t.Fatalf("reconciliation=%t, want configured reconcile=%t", gotReconciled, tc.reconcile)
			}
		})
	}
}

func TestAutoSyncerSyncAsyncRespectsCallerContext(t *testing.T) {
	started := make(chan struct{})
	var startOnce sync.Once
	canceled := make(chan struct{})
	var cancelOnce sync.Once
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
			cancelOnce.Do(func() { close(canceled) })
		case <-time.After(time.Second):
			http.Error(w, "request was not canceled", http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	syncer := NewAutoSyncer(SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    t.TempDir(),
		OpenRouterURL: ts.URL,
		APIKey:        "api-key",
		ManagementKey: "mgmt-key",
		Client:        ts.Client(),
	}, time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	if !syncer.SyncAsync(ctx, true) {
		t.Fatal("expected forced sync to trigger")
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("sync request did not start")
	}
	cancel()
	waitAutoSyncerIdle(t, syncer)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("caller context cancellation did not abort the in-flight request")
	}

	if syncer.SyncAsync(ctx, true) {
		t.Fatal("expected already-canceled context not to trigger sync")
	}
}

func TestDefaultSyncTimeoutCoversHistoricalBackfill(t *testing.T) {
	if DefaultSyncTimeout < 5*time.Minute {
		t.Fatalf("DefaultSyncTimeout = %v, want at least 5m for historical backfills", DefaultSyncTimeout)
	}
}

func TestSyncOpenRouterResumesInterruptedBackfillFromProgress(t *testing.T) {
	since := time.Now().UTC().Add(-59 * 24 * time.Hour)
	leftStart := since.UTC().Format(time.RFC3339)
	var failSecondLeaf atomic.Bool
	failSecondLeaf.Store(true)

	var mu sync.Mutex
	var queries []string
	var rightStart string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				Metrics   []string `json:"metrics"`
				TimeRange struct {
					Start string `json:"start"`
					End   string `json:"end"`
				} `json:"time_range"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			// Best-effort attempts provenance queries are not generation
			// queries and do not count toward the leaf/query sequence under test.
			if len(req.Metrics) == 1 && req.Metrics[0] == "total_request_count" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"metadata": map[string]any{"truncated": false, "row_count": 0},
					"data":     []any{},
				}})
				return
			}
			mu.Lock()
			queries = append(queries, req.TimeRange.Start)
			isRight := req.TimeRange.Start != leftStart
			if isRight && failSecondLeaf.Load() {
				rightStart = req.TimeRange.Start
				mu.Unlock()
				http.Error(w, "second leaf unavailable", http.StatusInternalServerError)
				return
			}
			mu.Unlock()

			id := "gen-left"
			stamp := "2026-10-10T12:00:00Z"
			if isRight {
				id = "gen-right"
				stamp = "2026-11-10T12:00:00Z"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": id, "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
					"total_usage": 0.001, "created_at": stamp,
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	opts := SyncOptions{
		Since:         since,
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	}
	failed, err := SyncOpenRouter(context.Background(), opts)
	if err == nil {
		t.Fatal("expected first attempt to fail on second leaf")
	}
	if failed == nil || failed.Status != "error" || failed.LastErrorCategory != SyncErrorHTTPStatus {
		t.Fatalf("unexpected failed summary: %+v", failed)
	}
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	if _, err := os.Stat(genFile); !os.IsNotExist(err) {
		t.Fatalf("failed attempt wrote generations file: %v", err)
	}
	mu.Lock()
	gotRightStart := rightStart
	firstQueries := append([]string(nil), queries...)
	mu.Unlock()
	if gotRightStart == "" || len(firstQueries) != 4 {
		t.Fatalf("first attempt queries = %v, right start = %q; want 4 queries with failing second leaf", firstQueries, gotRightStart)
	}
	progress := readSyncProgress(tmpDir)
	if progress == nil {
		t.Fatal("failed attempt did not persist progress cursor")
	}
	if progress.Cursor.UTC().Format(time.RFC3339) != gotRightStart {
		t.Fatalf("progress cursor = %v, want %s", progress.Cursor, gotRightStart)
	}
	progressRows, err := readExistingGenerations(filepath.Join(tmpDir, syncProgressRowsFilename))
	if err != nil || len(progressRows) != 1 || progressRows[0].GenerationID != "gen-left" {
		t.Fatalf("progress rows = %+v err=%v, want only gen-left", progressRows, err)
	}

	failSecondLeaf.Store(false)
	mu.Lock()
	queries = nil
	mu.Unlock()
	resumed, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("resume attempt failed: %v", err)
	}
	if resumed.Status != "success" || resumed.GenerationsCount != 2 {
		t.Fatalf("unexpected resumed summary: %+v", resumed)
	}
	if resumed.AnalyticsMetadata == nil || resumed.AnalyticsMetadata.WindowComplete == nil ||
		!*resumed.AnalyticsMetadata.WindowComplete || resumed.AnalyticsMetadata.TotalFetched != 2 {
		t.Fatalf("resumed analytics metadata mismatch: %+v", resumed.AnalyticsMetadata)
	}
	if am := resumed.AnalyticsMetadata; am == nil || !am.WindowStart.Equal(since) {
		t.Fatalf("resumed metadata window start = %v, want %v", am.WindowStart, since)
	}
	mu.Lock()
	resumedQueries := append([]string(nil), queries...)
	mu.Unlock()
	if len(resumedQueries) != 3 || resumedQueries[0] != gotRightStart {
		t.Fatalf("resumed queries = %v, want leaf starting at %s", resumedQueries, gotRightStart)
	}
	gens, err := readExistingGenerations(genFile)
	if err != nil || len(gens) != 2 {
		t.Fatalf("merged generations = %d err=%v, want 2", len(gens), err)
	}
	for _, name := range []string{syncProgressFilename, syncProgressRowsFilename} {
		if _, err := os.Stat(filepath.Join(tmpDir, name)); !os.IsNotExist(err) {
			t.Fatalf("progress file %s still present after success: %v", name, err)
		}
	}
}

func TestSyncOpenRouterDiscardsStaleProgressForDifferentWindow(t *testing.T) {
	now := time.Now().UTC()
	staleRows := `{"generation_id":"gen-stale","model":"m","provider":"p","session_id":"s","tokens_prompt":1,"tokens_completion":1,"cached_tokens":0,"total_usage":0.001,"created_at":"2026-10-01T00:00:00Z"}` + "\n"
	tmpDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmpDir, syncProgressFilename), []byte(fmt.Sprintf(
		`{"window_start":%q,"cursor":%q}`, now.Add(-10*24*time.Hour).Format(time.RFC3339), now.Add(-5*24*time.Hour).Format(time.RFC3339))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, syncProgressRowsFilename), []byte(staleRows), 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var firstQueryStart string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				TimeRange struct {
					Start string `json:"start"`
				} `json:"time_range"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			if firstQueryStart == "" {
				firstQueryStart = req.TimeRange.Start
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-fresh", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
					"total_usage": 0.001, "created_at": now.Format(time.RFC3339),
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	since := now.Add(-24 * time.Hour)
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         since,
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	mu.Lock()
	gotStart := firstQueryStart
	mu.Unlock()
	if gotStart != since.UTC().Format(time.RFC3339) {
		t.Fatalf("first query start = %s, want requested since %s", gotStart, since.UTC().Format(time.RFC3339))
	}
	if summary.GenerationsCount != 1 {
		t.Fatalf("generations count = %d, want 1 (stale progress must not mix in)", summary.GenerationsCount)
	}
	gens, err := readExistingGenerations(filepath.Join(tmpDir, generationsFilename))
	if err != nil || len(gens) != 1 || gens[0].GenerationID != "gen-fresh" {
		t.Fatalf("generations = %+v err=%v, want only gen-fresh", gens, err)
	}
	if _, err := os.Stat(filepath.Join(tmpDir, syncProgressFilename)); !os.IsNotExist(err) {
		t.Fatalf("stale progress not cleared: %v", err)
	}
}

func TestSyncOpenRouterDiscardsStaleProgressForPartialOverlap(t *testing.T) {
	now := time.Now().UTC()
	staleRows := `{"generation_id":"gen-old","model":"m","provider":"p","session_id":"s","tokens_prompt":1,"tokens_completion":1,"cached_tokens":0,"total_usage":0.001,"created_at":"` + now.Add(-30*24*time.Hour).Format(time.RFC3339) + `"}` + "\n"
	tmpDir := t.TempDir()
	// Saved progress covers [now-60d, now-10d); the requested since (now-20d)
	// starts inside that window, so the saved rows include pre-since records.
	if err := os.WriteFile(filepath.Join(tmpDir, syncProgressFilename), []byte(fmt.Sprintf(
		`{"window_start":%q,"cursor":%q}`, now.Add(-60*24*time.Hour).Format(time.RFC3339), now.Add(-10*24*time.Hour).Format(time.RFC3339))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, syncProgressRowsFilename), []byte(staleRows), 0600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var firstQueryStart string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				TimeRange struct {
					Start string `json:"start"`
				} `json:"time_range"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			if firstQueryStart == "" {
				firstQueryStart = req.TimeRange.Start
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-new", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 100, "tokens_completion": 10, "cached_tokens": 50,
					"total_usage": 0.001, "created_at": now.Add(-time.Hour).Format(time.RFC3339),
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	since := now.Add(-20 * 24 * time.Hour)
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         since,
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	mu.Lock()
	gotStart := firstQueryStart
	mu.Unlock()
	if gotStart != since.UTC().Format(time.RFC3339) {
		t.Fatalf("first query start = %s, want requested since %s (stale progress must not resume)", gotStart, since.UTC().Format(time.RFC3339))
	}
	if summary.GenerationsCount != 1 {
		t.Fatalf("generations count = %d, want 1 (pre-since progress rows must not mix in)", summary.GenerationsCount)
	}
	gens, err := readExistingGenerations(filepath.Join(tmpDir, generationsFilename))
	if err != nil || len(gens) != 1 || gens[0].GenerationID != "gen-new" {
		t.Fatalf("generations = %+v err=%v, want only gen-new", gens, err)
	}
	for _, name := range []string{syncProgressFilename, syncProgressRowsFilename} {
		if _, err := os.Stat(filepath.Join(tmpDir, name)); !os.IsNotExist(err) {
			t.Fatalf("stale progress file %s not cleared: %v", name, err)
		}
	}
}

func TestAutoSyncerUsesConfiguredTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			http.Error(w, "request was not canceled", http.StatusInternalServerError)
		}
	}))
	defer ts.Close()

	syncer := NewAutoSyncer(SyncOptions{
		Since:         time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC),
		DurableDir:    t.TempDir(),
		OpenRouterURL: ts.URL,
		APIKey:        "api-key",
		ManagementKey: "mgmt-key",
		Client:        ts.Client(),
		Timeout:       50 * time.Millisecond,
	}, time.Hour)

	start := time.Now()
	if !syncer.SyncAsync(context.Background(), true) {
		t.Fatal("expected forced sync to trigger")
	}
	waitAutoSyncerIdle(t, syncer)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("configured timeout did not bound auto-sync attempt: elapsed %v", elapsed)
	}
	res := syncer.LastResult()
	if res == nil || res.Status != "error" || res.LastErrorCategory != SyncErrorTimeout {
		t.Fatalf("unexpected timeout result: %+v", res)
	}
}

func TestFetchAnalyticsGenerationsRecordsQueryAndRowProvenance(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/analytics/query" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
			"metadata": map[string]any{"truncated": false, "row_count": 1, "total_request_count": 4},
			"data": []any{map[string]any{
				"generation_id": "gen-provenance", "model": "m", "provider": "p",
				"session_id": "s", "tokens_prompt": 100, "tokens_completion": 10,
				"cached_tokens": 50, "total_usage": 0.001, "created_at": "2026-10-10T02:00:00Z",
			}},
		}})
	}))
	defer ts.Close()

	since := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	gens, meta, err := FetchAnalyticsGenerationsWithMetadata(context.Background(), ts.Client(), ts.URL, "mgmt-key", since, since.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("FetchAnalyticsGenerationsWithMetadata failed: %v", err)
	}
	if len(gens) != 1 {
		t.Fatalf("generations = %d, want 1", len(gens))
	}
	g := gens[0]
	if g.FetchSource != FetchSourceOpenRouterAnalytics || g.FetchCoverage != CoverageComplete || g.FetchedAt == nil {
		t.Fatalf("row fetch provenance missing: %+v", g)
	}
	if meta.FetchSource != FetchSourceOpenRouterAnalytics || meta.Coverage != CoverageComplete ||
		meta.FetchedAt == nil || meta.TotalFetched != 1 {
		t.Fatalf("sync fetch provenance missing: %+v", meta)
	}
	if len(meta.Queries) != 3 {
		t.Fatalf("queries = %d, want 3", len(meta.Queries))
	}
	for i, q := range meta.Queries {
		if q.FetchSource != FetchSourceOpenRouterAnalytics || q.Coverage != CoverageComplete || q.FetchedAt == nil {
			t.Fatalf("query %d fetch provenance missing: %+v", i, q)
		}
		if q.TotalRequestCount == nil || *q.TotalRequestCount != 4 {
			t.Fatalf("query %d total_request_count = %v, want 4", i, q.TotalRequestCount)
		}
		if q.IDSetMatch == nil || !*q.IDSetMatch || q.Truncated == nil || *q.Truncated {
			t.Fatalf("query %d completeness malformed: %+v", i, q)
		}
	}
}

func TestAnalyticsQueryTotalRequestCountAndCoverageLabels(t *testing.T) {
	metaCases := []struct {
		name string
		data map[string]any
		rows []any
		want *int64
	}{
		{
			name: "metadata value",
			data: map[string]any{"metadata": map[string]any{"total_request_count": "7"}},
			rows: []any{map[string]any{"generation_id": "g"}},
			want: int64Ptr(7),
		},
		{
			name: "row sum fallback",
			data: map[string]any{"metadata": map[string]any{}},
			rows: []any{
				map[string]any{"total_request_count": 2},
				map[string]any{"total_request_count": "3"},
			},
			want: int64Ptr(5),
		},
		{
			name: "missing row metric is unknown",
			data: map[string]any{"metadata": map[string]any{}},
			rows: []any{
				map[string]any{"total_request_count": 2},
				map[string]any{"generation_id": "g"},
			},
			want: nil,
		},
		{
			name: "absent is unknown",
			data: map[string]any{"metadata": map[string]any{}},
			rows: []any{map[string]any{"generation_id": "g"}},
			want: nil,
		},
	}
	for _, tc := range metaCases {
		t.Run(tc.name, func(t *testing.T) {
			got := analyticsQueryTotalRequestCount(tc.data, tc.rows)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("total_request_count = %d, want nil", *got)
				}
				return
			}
			if got == nil || *got != *tc.want {
				t.Fatalf("total_request_count = %v, want %d", got, *tc.want)
			}
		})
	}

	tr := true
	fa := false
	cases := []struct {
		name string
		q    AnalyticsQueryMetadata
		want string
	}{
		{name: "id set mismatch", q: AnalyticsQueryMetadata{Truncated: &fa, IDSetMatch: &fa}, want: CoverageMismatch},
		{name: "complete match", q: AnalyticsQueryMetadata{Truncated: &fa, IDSetMatch: boolPtr(true)}, want: CoverageComplete},
		{name: "truncated", q: AnalyticsQueryMetadata{Truncated: &tr}, want: CoverageTruncated},
		{name: "unknown flags", q: AnalyticsQueryMetadata{}, want: CoverageUnknown},
		{name: "truncated only match", q: AnalyticsQueryMetadata{IDSetMatch: boolPtr(true)}, want: CoverageUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := analyticsQueryCoverageLabel(tc.q); got != tc.want {
				t.Fatalf("coverage = %q, want %q", got, tc.want)
			}
		})
	}
	if got := analyticsSyncCoverageLabel(nil); got != CoverageUnknown {
		t.Fatalf("nil sync coverage = %q, want unknown", got)
	}
	if got := analyticsSyncCoverageLabel(&tr); got != CoverageComplete {
		t.Fatalf("complete sync coverage = %q, want complete", got)
	}
	if got := analyticsSyncCoverageLabel(&fa); got != CoverageIncomplete {
		t.Fatalf("incomplete sync coverage = %q, want incomplete", got)
	}
}

func TestSyncOpenRouterPersistsAttemptsProvenance(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				Metrics []string `json:"metrics"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if len(req.Metrics) == 1 && req.Metrics[0] == "total_request_count" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"metadata": map[string]any{"truncated": false, "row_count": 2},
					"data": []any{
						map[string]any{"model": "m", "provider": "p", "total_request_count": 4},
						map[string]any{"model": "m", "provider": "q", "total_request_count": 6},
					},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-attempts", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 1, "cached_tokens": 0,
					"total_usage": 0.001, "created_at": "2026-10-10T02:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	since := time.Now().UTC().Add(-2 * time.Hour)
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         since,
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "key",
		ManagementKey: "key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if summary.Status != "success" || summary.AnalyticsMetadata == nil {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	am := summary.AnalyticsMetadata
	if am.Coverage != CoverageComplete || am.FetchSource != FetchSourceOpenRouterAnalytics || am.FetchedAt == nil {
		t.Fatalf("sync provenance missing: %+v", am)
	}
	if am.Attempts == nil {
		t.Fatal("attempts provenance missing")
	}
	a := am.Attempts
	if a.TotalRequestCount == nil || *a.TotalRequestCount != 10 {
		t.Fatalf("attempts total_request_count = %v, want 10", a.TotalRequestCount)
	}
	if a.RowCount == nil || *a.RowCount != 2 || a.Truncated == nil || *a.Truncated ||
		a.Coverage != CoverageComplete || a.FetchSource != FetchSourceOpenRouterAnalytics || a.FetchedAt == nil {
		t.Fatalf("attempts metadata malformed: %+v", a)
	}

	raw, err := os.ReadFile(filepath.Join(tmpDir, "openrouter_sync.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"attempts"`) || !strings.Contains(string(raw), `"total_request_count": 10`) {
		t.Fatalf("sync summary missing attempts provenance: %s", raw)
	}
	var persisted SyncSummary
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.AnalyticsMetadata == nil || persisted.AnalyticsMetadata.Attempts == nil ||
		persisted.AnalyticsMetadata.Attempts.TotalRequestCount == nil ||
		*persisted.AnalyticsMetadata.Attempts.TotalRequestCount != 10 {
		t.Fatalf("persisted attempts provenance mismatch: %+v", persisted.AnalyticsMetadata)
	}
	if persisted.AnalyticsMetadata.Coverage != CoverageComplete ||
		persisted.AnalyticsMetadata.FetchSource != FetchSourceOpenRouterAnalytics ||
		persisted.AnalyticsMetadata.FetchedAt == nil {
		t.Fatalf("persisted sync provenance mismatch: %+v", persisted.AnalyticsMetadata)
	}
	for _, q := range persisted.AnalyticsMetadata.Queries {
		if q.Coverage != CoverageComplete || q.FetchSource != FetchSourceOpenRouterAnalytics || q.FetchedAt == nil {
			t.Fatalf("persisted query provenance mismatch: %+v", q)
		}
	}
}

func TestSyncOpenRouterAttemptsProvenanceTruncatedRemainsAdditive(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				Metrics []string `json:"metrics"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if len(req.Metrics) == 1 && req.Metrics[0] == "total_request_count" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"metadata": map[string]any{"truncated": true, "row_count": 1},
					"data":     []any{map[string]any{"model": "m", "provider": "p", "total_request_count": 1}},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-truncated-attempts", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 1, "cached_tokens": 0,
					"total_usage": 0.001, "created_at": "2026-10-10T02:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Now().UTC().Add(-2 * time.Hour),
		DurableDir:    t.TempDir(),
		OpenRouterURL: ts.URL,
		APIKey:        "key",
		ManagementKey: "key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if summary.Status != "success" || summary.AnalyticsMetadata == nil || summary.AnalyticsMetadata.Attempts == nil {
		t.Fatalf("truncated attempts changed sync status or vanished: %+v", summary)
	}
	a := summary.AnalyticsMetadata.Attempts
	if a.Coverage != CoverageTruncated || a.Truncated == nil || !*a.Truncated {
		t.Fatalf("truncated attempts coverage wrong: %+v", a)
	}
	if a.TotalRequestCount != nil {
		t.Fatalf("truncated attempts must not persist a partial total: %d", *a.TotalRequestCount)
	}
}

func TestLegacyGenerationJSONLWithoutFetchProvenance(t *testing.T) {
	tmpDir := t.TempDir()
	genFile := filepath.Join(tmpDir, "openrouter_generations.jsonl")
	legacy := `{"generation_id":"gen-legacy","model":"m","provider":"p","session_id":"s","tokens_prompt":10,"tokens_completion":2,"cached_tokens":4,"total_tokens":12,"cost":0.001,"created_at":"2026-10-09T02:00:00Z"}` + "\n"
	if err := os.WriteFile(genFile, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	before := ReadGenerationsLog(tmpDir)
	if len(before) != 1 {
		t.Fatalf("legacy generations = %d, want 1", len(before))
	}
	if before[0].FetchSource != "" || before[0].FetchCoverage != "" || before[0].FetchedAt != nil {
		t.Fatalf("legacy row invented fetch provenance: %+v", before[0])
	}
	legacyBlob, err := json.Marshal(before[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"fetch_source", "fetch_coverage", "fetched_at"} {
		if strings.Contains(string(legacyBlob), `"`+key+`"`) {
			t.Fatalf("legacy row re-marshal invented %s: %s", key, legacyBlob)
		}
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			var req struct {
				Metrics []string `json:"metrics"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if len(req.Metrics) == 1 && req.Metrics[0] == "total_request_count" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"metadata": map[string]any{"truncated": false, "row_count": 0},
					"data":     []any{},
				}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-new", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 2, "cached_tokens": 4,
					"total_usage": 0.002, "created_at": "2026-10-10T02:00:00Z",
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	_, err = SyncOpenRouter(context.Background(), SyncOptions{
		Since:         time.Now().UTC().Add(-2 * time.Hour),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "key",
		ManagementKey: "key",
		Client:        ts.Client(),
	})
	if err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	after := ReadGenerationsLog(tmpDir)
	if len(after) != 2 {
		t.Fatalf("merged generations = %d, want 2", len(after))
	}
	byID := map[string]*UpstreamGeneration{}
	for _, g := range after {
		byID[g.GenerationID] = g
	}
	if got := byID["gen-legacy"]; got == nil || got.FetchSource != "" || got.FetchCoverage != "" || got.FetchedAt != nil {
		t.Fatalf("legacy row gained invented provenance after merge: %+v", got)
	}
	if got := byID["gen-new"]; got == nil || got.FetchSource != FetchSourceOpenRouterAnalytics ||
		got.FetchCoverage != CoverageComplete || got.FetchedAt == nil {
		t.Fatalf("new row missing fetch provenance after merge: %+v", got)
	}
	raw, err := os.ReadFile(genFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("generations JSONL lines = %d, want 2", len(lines))
	}
	if strings.Contains(lines[0], `"fetch_source"`) || strings.Contains(lines[0], `"fetch_coverage"`) || strings.Contains(lines[0], `"fetched_at"`) {
		t.Fatalf("legacy row unexpectedly rewritten with provenance: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"fetch_source":"openrouter_analytics_query"`) ||
		!strings.Contains(lines[1], `"fetch_coverage":"complete"`) ||
		!strings.Contains(lines[1], `"fetched_at"`) {
		t.Fatalf("new row provenance not persisted additively: %s", lines[1])
	}
}

func int64Ptr(v int64) *int64 { return &v }

func boolPtr(v bool) *bool { return &v }

func TestSyncOpenRouter_IncrementalSinceStillReconcilesHistoricalSessions(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpHome, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmpHome, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmpHome, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmpHome, ".cache"))
	t.Setenv("YOLO_SESSION_HOMES", "")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(tmpHome, ".pi", "agent"))
	t.Setenv("CODEX_HOME", filepath.Join(tmpHome, ".codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmpHome, ".claude"))

	// Write a historical Pi session (Dec 10) with an OpenRouter responseId.
	sessDir := filepath.Join(tmpHome, ".pi", "agent", "sessions", "--proj--")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	histID := "gen-hist-20261210-abc123"
	piLine := fmt.Sprintf(`{"type":"message","timestamp":"2026-12-10T12:00:00Z","message":{"role":"assistant","provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","responseId":%q,"usage":{"input":100,"output":20,"cacheRead":0,"totalTokens":120,"cost":{"total":0.001}}}}`, histID)
	if err := os.WriteFile(filepath.Join(sessDir, "hist.jsonl"), []byte(piLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	durableDir := t.TempDir()
	// Pre-seed openrouter_generations.jsonl with the historical Dec 10 generation.
	seedLine := fmt.Sprintf(`{"generation_id":%q,"model":"deepseek/deepseek-v4.1-flash-20261214","provider":"Morph","created_at":"2026-12-10T00:00:00Z","tokens_prompt":100,"tokens_completion":20,"total_tokens":120,"cost":0.001}`, histID)
	if err := os.WriteFile(filepath.Join(durableDir, generationsFilename), []byte(seedLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_, _ = w.Write([]byte(`{"data":{"label":"test","usage":0.001}}`))
		case "/api/v1/activity":
			_, _ = w.Write([]byte(`{"data":[]}`))
		case "/api/v1/analytics/query":
			_, _ = w.Write([]byte(`{"data":{"data":[]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Incremental sync window (e.g. last 2 hours of Dec 16), well after Dec 10.
	since := time.Date(2026, 12, 16, 16, 0, 0, 0, time.UTC)
	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         since,
		Reconcile:     true,
		DurableDir:    durableDir,
		ScanOptions:   &local.Options{NoDefaults: true, Homes: []local.Home{{Path: tmpHome, Explicit: true}}, Since: since},
		OpenRouterURL: srv.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
	})
	if err != nil {
		t.Fatalf("SyncOpenRouter failed: %v", err)
	}
	if summary.Reconciliation == nil {
		t.Fatal("expected Reconciliation summary")
	}
	if summary.Reconciliation.MatchedTurns != 1 {
		t.Fatalf("MatchedTurns = %d, want 1 (historical Dec 10 session should reconcile even when opts.Since is incremental Dec 16)", summary.Reconciliation.MatchedTurns)
	}
}

func TestReadExistingGenerationsAndSyncAbortOnReadError(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing file is not an error.
	gens, err := readExistingGenerations(filepath.Join(tmpDir, "missing.jsonl"))
	if err != nil || len(gens) != 0 {
		t.Fatalf("missing file: got (%d, %v), want (0, nil)", len(gens), err)
	}

	// Oversized line (> 4 MiB scanner max) must return an error, not a truncated slice.
	genFile := filepath.Join(tmpDir, generationsFilename)
	oversized := `{"generation_id":"gen-old","model":"m","created_at":"2026-12-10T00:00:00Z"}` + "\n" +
		strings.Repeat("x", 4*1024*1024+16) + "\n"
	if err := os.WriteFile(genFile, []byte(oversized), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readExistingGenerations(genFile); err == nil {
		t.Fatal("expected scanner error on oversized line in readExistingGenerations")
	}

	now := time.Now().UTC()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"usage": 1.0}})
		case "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case "/api/v1/analytics/query":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"metadata": map[string]any{"truncated": false, "row_count": 1},
				"data": []any{map[string]any{
					"generation_id": "gen-new", "model": "m", "provider": "p", "session_id": "s",
					"tokens_prompt": 10, "tokens_completion": 5, "cached_tokens": 0,
					"total_usage": 0.001, "created_at": now.Add(-time.Minute).Format(time.RFC3339),
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	summary, err := SyncOpenRouter(context.Background(), SyncOptions{
		Since:         now.Add(-time.Hour),
		DurableDir:    tmpDir,
		OpenRouterURL: ts.URL,
		APIKey:        "test-key",
		ManagementKey: "test-mgmt-key",
		Client:        ts.Client(),
	})
	if err == nil {
		t.Fatalf("expected SyncOpenRouter to fail on generations read error, got summary=%+v", summary)
	}
	raw, readBackErr := os.ReadFile(genFile)
	if readBackErr != nil {
		t.Fatal(readBackErr)
	}
	if string(raw) != oversized {
		t.Fatal("SyncOpenRouter overwrote existing generations file despite read error")
	}
}

func TestReadTimingLogAndMergeAbortOnReadError(t *testing.T) {
	tmpDir := t.TempDir()

	// Missing file is not an error.
	rows, err := readTimingLog(filepath.Join(tmpDir, TimingLogFile))
	if err != nil || len(rows) != 0 {
		t.Fatalf("missing timing file: got (%d, %v), want (0, nil)", len(rows), err)
	}

	// Oversized line (> 1 MiB scanner max) must abort mergeTimingLog without overwriting.
	timingFile := filepath.Join(tmpDir, TimingLogFile)
	oversized := `{"provider":"p","model":"m","day":"2026-12-10"}` + "\n" +
		strings.Repeat("x", 1024*1024+16) + "\n"
	if err := os.WriteFile(timingFile, []byte(oversized), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTimingLog(timingFile); err == nil {
		t.Fatal("expected scanner error on oversized line in readTimingLog")
	}
	if _, err := mergeTimingLog(tmpDir, []UpstreamTimingRow{{Provider: "p2", Model: "m2", Day: "2026-12-11"}}); err == nil {
		t.Fatal("expected mergeTimingLog to fail when existing timing log cannot be read")
	}
	raw, readBackErr := os.ReadFile(timingFile)
	if readBackErr != nil {
		t.Fatal(readBackErr)
	}
	if string(raw) != oversized {
		t.Fatal("mergeTimingLog overwrote existing timing log despite read error")
	}
}
