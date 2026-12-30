package activity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestP2CoordinatorEvictsStaleEntriesAndCapsRetryAfter(t *testing.T) {
	huge := 9999999.0
	got := computeClaude429Backoff(1, &huge)
	if got != claude429RetryAfterCap {
		t.Fatalf("computeClaude429Backoff = %v, want cap %v", got, claude429RetryAfterCap)
	}

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	state := claudeCoordState{
		Entries: map[string]claudeCoordEntry{
			"stale": {
				ObservedAt:    now.Add(-25 * time.Hour),
				NextAllowedAt: now.Add(-25 * time.Hour),
				BackoffUntil:  now.Add(-25 * time.Hour),
				RawBody:       []byte(`{"five_hour":{"utilization":10}}`),
			},
			"fresh": {
				ObservedAt:    now.Add(-1 * time.Hour),
				NextAllowedAt: now.Add(-30 * time.Minute),
				RawBody:       []byte(`{"five_hour":{"utilization":20}}`),
			},
		},
	}
	pruneCoordState(&state, now)
	if _, ok := state.Entries["stale"]; ok {
		t.Fatalf("expected stale entry to be evicted")
	}
	if _, ok := state.Entries["fresh"]; !ok {
		t.Fatalf("expected fresh entry to be retained")
	}
}

func TestP2RecentObservationsFiltersOutOfOrderSlice(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -(RetentionDays + 1))
	obs := []Observation{
		{ID: "new-1", ObservedAt: now.Add(-time.Hour)},
		{ID: "old-1", ObservedAt: old},
		{ID: "new-2", ObservedAt: now.Add(-2 * time.Hour)},
	}
	got := recentObservations(obs, now)
	if len(got) != 2 || got[0].ID != "new-1" || got[1].ID != "new-2" {
		t.Fatalf("recentObservations = %+v, want [new-1 new-2]", got)
	}
}

func TestP2JournalReplayTruncatedLineAndMissingNewline(t *testing.T) {
	dir := t.TempDir()
	j := &journal{dir: dir}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	line1, _ := json.Marshal(Observation{SchemaVersion: SchemaVersion, ID: "obs-1", ObservedAt: now.Add(-2 * time.Minute)})
	line2, _ := json.Marshal(Observation{SchemaVersion: SchemaVersion, ID: "obs-2", ObservedAt: now.Add(-1 * time.Minute)})

	// 1. Two files where the first lacks a trailing newline.
	f1 := filepath.Join(dir, "observations-2026-12-29.jsonl")
	f2 := filepath.Join(dir, "observations-2026-12-30.jsonl")
	if err := os.WriteFile(f1, line1, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, append(line2, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	obs, err := j.replay(now)
	if err != nil {
		t.Fatalf("j.replay failed: %v", err)
	}
	if len(obs) != 2 {
		t.Fatalf("expected 2 observations across concatenated files, got %d (diags=%+v)", len(obs), j.diagnostics)
	}
	for _, d := range j.diagnostics {
		if d.Code == "history-malformed" {
			t.Fatalf("unexpected history-malformed diagnostic: %+v", j.diagnostics)
		}
	}

	// 2. Single file larger than maxReplayBytes (start > 0 mid-line) must not emit history-malformed.
	dir2 := t.TempDir()
	j2 := &journal{dir: dir2}
	bigFile := filepath.Join(dir2, "observations-2026-12-30.jsonl")
	pad := strings.Repeat("x", 1024)
	row, _ := json.Marshal(Observation{SchemaVersion: SchemaVersion, ID: "big-row", AccountLabel: pad, ObservedAt: now})
	row = append(row, '\n')
	f, err := os.OpenFile(bigFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	// Write ~17 MiB (> 16 MiB maxReplayBytes)
	count := (maxReplayBytes / len(row)) + 200
	for i := 0; i < count; i++ {
		if _, err := f.Write(row); err != nil {
			f.Close()
			t.Fatal(err)
		}
	}
	f.Close()

	obs2, err := j2.replay(now)
	if err != nil {
		t.Fatalf("j2.replay failed: %v", err)
	}
	if !j2.truncated {
		t.Fatalf("expected j2.truncated == true for >maxReplayBytes file")
	}
	if len(obs2) == 0 {
		t.Fatalf("expected replayed observations from tail of >maxReplayBytes file")
	}
	for _, d := range j2.diagnostics {
		if d.Code == "history-malformed" {
			t.Fatalf("unexpected history-malformed diagnostic on truncated replay: %+v", j2.diagnostics)
		}
	}
}
