package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func TestOpenRouterSyncJSONOmitsUnboundedDetails(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": "k", "usage": 1.0}})
		case r.URL.Path == "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/analytics"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"data": []map[string]any{{
						"generation_id":     "gen-compact-1",
						"created_at":        now.Format(time.RFC3339),
						"model":             "openai/gpt-4o:floor",
						"provider_name":     "OtherProvider",
						"total_usage":       0.01,
						"tokens_prompt":     100,
						"tokens_completion": 50,
					}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cost := "0.01"
	sum, err := SyncOpenRouter(context.Background(), SyncOptions{
		DurableDir:    dir,
		OpenRouterURL: srv.URL,
		APIKey:        "sk-or-test",
		ManagementKey: "sk-or-mgmt",
		Client:        srv.Client(),
		Since:         now.Add(-time.Hour),
		Reconcile:     true,
		Observations: []local.Observation{{
			ID:        "gen-compact-1",
			Session:   "sess-compact-1",
			Provider:  "openrouter",
			Model:     "openai/gpt-4o",
			Time:      now,
			ActualUSD: &cost,
		}},
	})
	if err != nil {
		t.Fatalf("SyncOpenRouter: %v", err)
	}
	if sum.Reconciliation == nil || sum.Reconciliation.MatchedTurns != 1 {
		t.Fatalf("expected MatchedTurns=1, got %+v", sum.Reconciliation)
	}
	if sum.Reconciliation.AdherenceStats.UnexpectedHops != 1 || len(sum.Reconciliation.AdherenceStats.Violations) != 1 {
		t.Fatalf("expected in-memory adherence stats preserved, got %+v", sum.Reconciliation.AdherenceStats)
	}

	raw, err := os.ReadFile(filepath.Join(dir, syncSummaryFilename))
	if err != nil {
		t.Fatalf("read openrouter_sync.json: %v", err)
	}
	if strings.Contains(string(raw), `"details"`) {
		t.Fatalf("openrouter_sync.json must omit unbounded details array, got: %s", string(raw))
	}
	if strings.Contains(string(raw), `"violations"`) {
		t.Fatalf("openrouter_sync.json must omit unbounded violations array, got: %s", string(raw))
	}
	if !strings.Contains(string(raw), `"unexpected_hops": 1`) {
		t.Fatalf("openrouter_sync.json must preserve unexpected_hops count, got: %s", string(raw))
	}
}

func TestOpenRouterGenerationsJSONLRotationAndRetention(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	items := make([]*UpstreamGeneration, 0, 12)
	for i := 0; i < 12; i++ {
		items = append(items, &UpstreamGeneration{
			GenerationID:     fmt.Sprintf("gen-%02d", i),
			CreatedAt:        base.Add(time.Duration(i) * time.Minute),
			Model:            "openai/gpt-4o",
			Cost:             0.01,
			TokensPrompt:     100,
			TokensCompletion: 20,
		})
	}

	const maxBytes int64 = 450
	const maxArchives = 2
	if err := atomicWriteJSONLWithLimits(dir, generationsFilename, items, maxBytes, maxArchives); err != nil {
		t.Fatalf("atomicWriteJSONLWithLimits: %v", err)
	}

	activePath := filepath.Join(dir, generationsFilename)
	fi, err := os.Stat(activePath)
	if err != nil {
		t.Fatalf("stat active generations: %v", err)
	}
	if fi.Size() > maxBytes {
		t.Fatalf("active generations size = %d, want <= %d", fi.Size(), maxBytes)
	}

	activeGens, err := readExistingGenerations(activePath)
	if err != nil {
		t.Fatalf("readExistingGenerations(active): %v", err)
	}
	if len(activeGens) == 0 {
		t.Fatal("expected newest generations in active file")
	}
	if activeGens[len(activeGens)-1].GenerationID != "gen-11" {
		t.Fatalf("newest generation = %q, want gen-11", activeGens[len(activeGens)-1].GenerationID)
	}

	if _, err := os.Stat(activePath + ".1"); err != nil {
		t.Fatalf("expected .1 archive: %v", err)
	}
	if _, err := os.Stat(activePath + ".2"); err != nil {
		t.Fatalf("expected .2 archive: %v", err)
	}
	if _, err := os.Stat(activePath + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected .3 archive to be pruned, err=%v", err)
	}
}

func TestOpenRouterGenerationsJSONLSteadyStateNoThrashing(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	makeGen := func(i int) *UpstreamGeneration {
		return &UpstreamGeneration{
			GenerationID:     fmt.Sprintf("gen-%03d", i),
			CreatedAt:        base.Add(time.Duration(i) * time.Minute),
			Model:            "openai/gpt-4o",
			Cost:             0.01,
			TokensPrompt:     100,
			TokensCompletion: 20,
		}
	}

	const maxBytes int64 = 450
	const maxArchives = 2
	activePath := filepath.Join(dir, generationsFilename)

	// Initial write: 8 items (~3 per file -> active=gen-005..007, .1=gen-002..004, .2=gen-000..001).
	initial := make([]*UpstreamGeneration, 0, 8)
	for i := 0; i < 8; i++ {
		initial = append(initial, makeGen(i))
	}
	if err := atomicWriteJSONLWithLimits(dir, generationsFilename, initial, maxBytes, maxArchives); err != nil {
		t.Fatalf("initial atomicWriteJSONLWithLimits: %v", err)
	}

	// Simulate steady-state incremental syncs (1 new generation per sync, reading active file + appending).
	for i := 8; i < 12; i++ {
		existing, err := readExistingGenerations(activePath)
		if err != nil {
			t.Fatalf("sync %d readExistingGenerations: %v", i, err)
		}
		merged := append(existing, makeGen(i))
		if err := atomicWriteJSONLWithLimits(dir, generationsFilename, merged, maxBytes, maxArchives); err != nil {
			t.Fatalf("sync %d atomicWriteJSONLWithLimits: %v", i, err)
		}
	}

	active, err := readExistingGenerations(activePath)
	if err != nil {
		t.Fatalf("readExistingGenerations(active): %v", err)
	}
	arch1, err := readExistingGenerations(activePath + ".1")
	if err != nil {
		t.Fatalf("readExistingGenerations(.1): %v", err)
	}
	arch2, err := readExistingGenerations(activePath + ".2")
	if err != nil {
		t.Fatalf("readExistingGenerations(.2): %v", err)
	}

	if len(active) < 2 || len(arch1) < 2 || len(arch2) < 2 {
		t.Fatalf("expected multi-item archives without thrashing, got active=%d .1=%d .2=%d", len(active), len(arch1), len(arch2))
	}
	if active[len(active)-1].GenerationID != "gen-011" {
		t.Fatalf("newest active = %q, want gen-011", active[len(active)-1].GenerationID)
	}
	// Verify chronological order across .2 -> .1 -> active with no gaps in recent history.
	if arch2[len(arch2)-1].GenerationID >= arch1[0].GenerationID {
		t.Fatalf("expected .2 (%s) older than .1 (%s)", arch2[len(arch2)-1].GenerationID, arch1[0].GenerationID)
	}
	if arch1[len(arch1)-1].GenerationID >= active[0].GenerationID {
		t.Fatalf("expected .1 (%s) older than active (%s)", arch1[len(arch1)-1].GenerationID, active[0].GenerationID)
	}
}

func TestSyncOpenRouterSkipsUnchangedRewriteAndScan(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"label": "k", "usage": 1.0}})
		case r.URL.Path == "/api/v1/activity":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		case strings.HasPrefix(r.URL.Path, "/api/v1/analytics"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"data": []map[string]any{{
						"generation_id":     "gen-steady-1",
						"model":             "openai/gpt-4o",
						"provider":          "OpenAI",
						"tokens_prompt":     100,
						"tokens_completion": 20,
						"cached_tokens":     0,
						"total_usage":       0.01,
						"created_at":        now.Format(time.RFC3339),
					}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	home := t.TempDir()
	opts := SyncOptions{
		DurableDir:    dir,
		OpenRouterURL: srv.URL,
		ManagementKey: "sk-or-mgmt-test",
		Since:         now.Add(-24 * time.Hour),
		Reconcile:     true,
		ScanOptions: &local.Options{
			NoDefaults: true,
			Homes:      []local.Home{{Path: home, Explicit: true}},
		},
	}

	first, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("first SyncOpenRouter: %v", err)
	}
	if first.Reconciliation == nil || first.Reconciliation.TotalUpstreamGenerations != 1 {
		t.Fatalf("unexpected first reconciliation: %+v", first.Reconciliation)
	}

	genPath := filepath.Join(dir, generationsFilename)
	st1, err := os.Stat(genPath)
	if err != nil {
		t.Fatalf("stat generations file: %v", err)
	}
	ino1 := st1.Sys().(*syscall.Stat_t).Ino
	mtime1 := st1.ModTime()

	// Add a matching local observation after the first sync; because the second
	// sync fetches no new/changed generations, it must skip both rewriting
	// openrouter_generations.jsonl and re-running local.Scan.
	claudeDir := filepath.Join(home, ".claude", "projects", "p1")
	if err := os.MkdirAll(claudeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "sess.jsonl"), []byte(`{"type":"assistant","timestamp":"`+now.Format(time.RFC3339)+`","message":{"id":"gen-steady-1","model":"openai/gpt-4o","usage":{"input_tokens":100,"output_tokens":20}}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	second, err := SyncOpenRouter(context.Background(), opts)
	if err != nil {
		t.Fatalf("second SyncOpenRouter: %v", err)
	}
	st2, err := os.Stat(genPath)
	if err != nil {
		t.Fatalf("stat generations file after second sync: %v", err)
	}
	ino2 := st2.Sys().(*syscall.Stat_t).Ino
	if ino2 != ino1 || !st2.ModTime().Equal(mtime1) {
		t.Fatalf("expected openrouter_generations.jsonl not to be rewritten when unchanged (ino %d->%d, mtime %v->%v)", ino1, ino2, mtime1, st2.ModTime())
	}
	if second.Reconciliation == nil || second.Reconciliation.MatchedTurns != 0 {
		t.Fatalf("expected cached prior reconciliation without local.Scan, got %+v", second.Reconciliation)
	}

	// Prove the fixture actually matches when scanned (prevents a false-green
	// MatchedTurns == 0 assertion if local.Scan would have rejected sess.jsonl).
	coldOpts := opts
	coldOpts.DurableDir = t.TempDir()
	cold, err := SyncOpenRouter(context.Background(), coldOpts)
	if err != nil {
		t.Fatalf("cold SyncOpenRouter: %v", err)
	}
	if cold.Reconciliation == nil || cold.Reconciliation.MatchedTurns != 1 {
		t.Fatalf("expected cold scan to match 1 turn, got %+v", cold.Reconciliation)
	}
}

func TestAutoSyncerSyncAsyncRespectsPersistedLastSync(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	last := now.Add(-1 * time.Minute)
	if err := atomicWriteJSON(dir, syncSummaryFilename, &SyncSummary{
		SyncedAt:      last,
		Status:        "success",
		LastAttemptAt: last,
		LastSuccessAt: &last,
	}); err != nil {
		t.Fatalf("write sync summary: %v", err)
	}

	syncer := NewAutoSyncer(SyncOptions{DurableDir: dir}, 15*time.Minute)
	if syncer.SyncAsync(context.Background(), false) {
		t.Fatalf("expected SyncAsync(false) to skip when persisted LastSuccessAt is within interval")
	}
}
