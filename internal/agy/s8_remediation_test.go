package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func TestDiscoverBrainDirsRejectsNestedTraversal(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	outside := filepath.Join(root, "outside", "brain")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ws, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	profPath := filepath.Join(root, "profile.json")
	profBytes, err := json.Marshal(map[string]any{"workspaces": []string{ws}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profPath, profBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cfg := config.CollectorConfig{
		ExtraSubHomes: []string{"sub/../../outside/brain", "sub/.."},
	}
	got, err := DiscoverBrainDirsWithConfig(profPath, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range got {
		if strings.Contains(b.Path, "outside") {
			t.Fatalf("expected nested traversal ExtraSubHomes to be rejected, got %+v", got)
		}
	}
}

func TestScanBrainDirFallsBackFromCorruptFullTranscriptAndReadsCacheOnly(t *testing.T) {
	brain := t.TempDir()
	convDir := filepath.Join(brain, "conv-1", ".system_generated", "logs")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Corrupt transcript_full.jsonl
	if err := os.WriteFile(filepath.Join(convDir, "transcript_full.jsonl"), []byte("not json\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Valid transcript.jsonl with a cache_read_tokens-only line
	valid := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T10:00:00Z","cache_read_tokens":42}` + "\n"
	if err := os.WriteFile(filepath.Join(convDir, "transcript.jsonl"), []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}

	from := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)
	intervals := []dayInterval{{Start: from, End: to}}
	pt := &projectTotals{buckets: make([]bucketTotals, 1)}

	if err := scanBrainDir(brain, from, to, intervals, pt, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if pt.buckets[0].cacheRead != 42 {
		t.Fatalf("expected fallback to transcript.jsonl and cacheRead=42, got %+v", pt.buckets[0])
	}
}

func TestBuildModelAttributionIndexUsesQuotaTimestampFallback(t *testing.T) {
	// Bare statusline payloads without received_at, using quota.reset_time + reset_in_seconds to derive ObservedAt.
	input := strings.Join([]string{
		`{"conversation_id":"c1","model":{"id":"model-b"},"quota":{"m":{"reset_time":"2026-09-20T12:00:00Z","reset_in_seconds":60}}}`,
		`{"conversation_id":"c1","model":{"id":"model-a"},"quota":{"m":{"reset_time":"2026-09-20T12:00:00Z","reset_in_seconds":3600}}}`,
	}, "\n") + "\n"

	got := BuildModelAttributionIndex(strings.NewReader(input))
	if got["c1"] != "model-a" {
		t.Fatalf("expected earliest quota-derived timestamp to pick model-a, got %q (%+v)", got["c1"], got)
	}
}
