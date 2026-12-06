package activityquota

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRetainedWireLimitsPreserveJournal(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	var journal bytes.Buffer
	for i := 0; i < 4000; i++ {
		o := Observation{SchemaVersion: 1, ID: fmt.Sprintf("run-%d", i), RunID: "run", Provider: "claude", AccountKey: fmt.Sprintf("claude-%d", i%800), AccountLabel: "Retained account", Identity: "unverified", StartedAt: now, ObservedAt: now, NextAttemptAt: now, Status: "ok", Edges: []Edge{}, Windows: []Window{}}
		for k := 0; k < 5; k++ {
			o.Windows = append(o.Windows, Window{ID: fmt.Sprintf("window-%d", k), Label: "Allowance window"})
		}
		b, _ := json.Marshal(o)
		journal.Write(b)
		journal.WriteByte('\n')
	}
	path := filepath.Join(dir, "observations-"+now.Format("2006-01-02")+".jsonl")
	if err := os.WriteFile(path, journal.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)
	s, h := ReadRetained(dir, now)
	sb, _ := json.Marshal(s)
	hb, _ := json.Marshal(h)
	t.Logf("bounded snapshot=%d history=%d retained=%d", len(sb), len(hb), len(h.Observations))
	live := &Service{}
	live.store(s, h)
	if !bytes.Equal(sb, live.JSON()) || !bytes.Equal(hb, live.HistoryJSON()) {
		t.Fatal("live and retained projection differ")
	}
	if len(sb) > maxSnapshotBytes || len(hb) > maxHistoryBytes {
		t.Fatalf("unbounded snapshot=%d history=%d", len(sb), len(hb))
	}
	if !h.Truncated || !s.Retention.Truncated {
		t.Fatal("missing truncation")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("journal changed")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("reader wrote state or lock")
	}
}

func TestRetainedDoesNotCreateState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	s, h := ReadRetained(dir, time.Now())
	if s.Status != "unavailable" || len(h.Observations) != 0 {
		t.Fatal("expected explicit unavailable")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("reader created state")
	}
}
