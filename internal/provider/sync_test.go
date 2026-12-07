package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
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
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/analytics/query" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)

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

func TestSessionReconciliationMatchingAndBackfill(t *testing.T) {
	tmpDir := t.TempDir()
	cacheFile := filepath.Join(tmpDir, "quota_session_cache.json")

	cache, err := quota.NewSessionCache(cacheFile)
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	// Seed cache with a local turn having an exact ID match
	sessTime := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	turn1 := &quota.CachedTurn{
		Timestamp: sessTime,
		Repo:      "code/demo",
		Role:      "coordinator",
		Provider:  "openrouter",
		Model:     "deepseek-v4.1-flash:floor",
		Input:     1000,
		Output:    100,
		CacheRead: 800,
		Cost:      0.0010,
		ID:        "gen-matched-id",
	}
	cache.BackfillTurn("sess-1", turn1)

	// Seed cache with a local turn in session "sess-2" with matching session ID
	turn2 := &quota.CachedTurn{
		Timestamp: sessTime.Add(10 * time.Second),
		Repo:      "code/demo",
		Role:      "coordinator",
		Provider:  "openrouter",
		Model:     "deepseek/deepseek-v4.1-flash:floor",
		Input:     500,
		Output:    50,
		CacheRead: 400,
		Cost:      0.0006,
		ID:        "different-local-id",
	}
	cache.BackfillTurn("sess-2", turn2)

	// Seed cache with a turn matching only via timestamp window
	turn3 := &quota.CachedTurn{
		Timestamp: sessTime.Add(30 * time.Second),
		Repo:      "code/demo",
		Role:      "coordinator",
		Provider:  "openrouter",
		Model:     "deepseek-floor",
		Input:     700,
		Output:    70,
		CacheRead: 500,
		Cost:      0.0007,
		ID:        "local-time-turn",
	}
	cache.BackfillTurn("sess-3", turn3)
	_ = cache.Save()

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
			// UnmarshalJSON sets this for records read from the log; a literal
			// record must say so itself, because only trusted counts backfill.
			CacheCountsKnown: true,
		},
	}

	recon, err := ReconcileSessions(gens, cache)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}

	if recon.TotalUpstreamGenerations != 4 {
		t.Errorf("expected 4 total generations, got %d", recon.TotalUpstreamGenerations)
	}
	if recon.MatchedTurns != 3 {
		t.Errorf("expected 3 matched turns, got %d", recon.MatchedTurns)
	}
	if recon.BackfilledTurns != 1 {
		t.Errorf("expected 1 backfilled turn, got %d", recon.BackfilledTurns)
	}
	if recon.UnmatchedUpstream != 1 {
		t.Errorf("expected 1 unmatched upstream, got %d", recon.UnmatchedUpstream)
	}

	// Cost variance check
	// Local costs: 0.0010 + 0.0006 + 0.0007 = 0.0023
	// Upstream costs: 0.0011 + 0.0006 + 0.0007 + 0.0020 = 0.0044
	// CostVarianceUSD = 0.0023 - 0.0044 = -0.0021
	expectedVariance := 0.0023 - 0.0044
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

func TestReconcileSkipsBackfillForUnknownCacheCounts(t *testing.T) {
	cache, err := quota.NewSessionCache(filepath.Join(t.TempDir(), "quota_session_cache.json"))
	if err != nil {
		t.Fatalf("failed to create session cache: %v", err)
	}

	ts := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	gens := []*UpstreamGeneration{
		{
			// The pre-marker shape: cached_tokens 0 written for an unreported
			// metric, so the count is unknowable, not a recorded zero.
			GenerationID: "gen-unknown-zero", Model: "deepseek/deepseek-v4.1-flash:floor",
			Provider: "StreamLake", SessionID: "sess-unknown",
			TokensPrompt: 1749, CachedTokens: 0, Cost: 0.001, CreatedAt: ts,
		},
		{
			// A reported zero is a value: the marker makes the count trusted.
			GenerationID: "gen-known-zero", Model: "deepseek/deepseek-v4.1-flash:floor",
			Provider: "StreamLake", SessionID: "sess-known",
			TokensPrompt: 100, CachedTokens: 0, Cost: 0.001, CreatedAt: ts.Add(time.Minute),
			CacheCountsKnown: true,
		},
	}

	recon, err := ReconcileSessions(gens, cache)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.BackfilledTurns != 1 {
		t.Fatalf("only the record with known counts may backfill, got %d", recon.BackfilledTurns)
	}

	backfilled := make(map[string]*quota.CachedTurn)
	for _, st := range cache.AllTurns() {
		backfilled[st.Turn.ID] = st.Turn
	}
	if _, ok := backfilled["gen-unknown-zero"]; ok {
		t.Fatalf("an unknowable cache count must not become a zero-read turn: %+v", backfilled["gen-unknown-zero"])
	}
	known, ok := backfilled["gen-known-zero"]
	if !ok {
		t.Fatalf("a reported zero is a value and must still backfill, got %+v", backfilled)
	}
	if known.CacheRead != 0 {
		t.Fatalf("a reported zero must backfill as zero, got %d", known.CacheRead)
	}
}

func TestProviderAdherenceDetection(t *testing.T) {
	cache, _ := quota.NewSessionCache(filepath.Join(t.TempDir(), "cache.json"))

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

	recon, err := ReconcileSessions(gens, cache)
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

	// Setting OPENROUTER_API_KEY in env resolves both apiKey and mgmtKey fallback.
	t.Setenv("OPENROUTER_API_KEY", "sk-or-env-only")
	apiKey, mgmtKey = ResolveOpenRouterKeys(nil)
	if apiKey != "sk-or-env-only" || mgmtKey != "sk-or-env-only" {
		t.Errorf("expected env key sk-or-env-only, got apiKey=%q mgmtKey=%q", apiKey, mgmtKey)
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
