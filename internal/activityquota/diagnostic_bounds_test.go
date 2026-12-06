package activityquota

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCorruptOnlyHistoryDiagnosticBounds(t *testing.T) {
	for _, lines := range []int{501, 50000} {
		dir := t.TempDir()
		now := time.Now().UTC()
		path := filepath.Join(dir, "observations-"+now.Format("2006-01-02")+".jsonl")
		before := []byte(strings.Repeat("{}\n", lines))
		if err := os.WriteFile(path, before, 0600); err != nil {
			t.Fatal(err)
		}
		s, h := ReadRetained(dir, now)
		sb, _ := json.Marshal(s)
		hb, _ := json.Marshal(h)
		if len(s.Diagnostics) > 500 || len(h.Diagnostics) > 500 || len(sb) > maxSnapshotBytes || len(hb) > maxHistoryBytes {
			t.Errorf("unbounded diagnostics: lines=%d count=%d snapshot=%d history=%d", lines, len(s.Diagnostics), len(sb), len(hb))
		}
		count := 0
		for _, d := range h.Diagnostics {
			if d.Code == "history-malformed" {
				count += d.Count
			}
		}
		if count != lines {
			t.Errorf("malformed count=%d want%d", count, lines)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("retained reader changed journal", err)
		}
	}
}

func TestDiagnosticsOnlyProjectionCannotExceedWireBounds(t *testing.T) {
	ds := []Diagnostic{{Code: "history-malformed", Count: diagnosticCountLimit()}, {Code: "history-malformed", Count: 1}}
	for i := 0; i < 600; i++ {
		ds = append(ds, Diagnostic{Code: fmt.Sprintf("private-%s-%d", strings.Repeat("x", 9000), i), Count: 1})
	}
	s := Initial("live", "unavailable")
	s.Diagnostics = ds
	h := History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: s.GeneratedAt, Observations: []Observation{}, Diagnostics: ds}
	s, h = boundedProjection(s, h)
	sb, _ := json.Marshal(s)
	hb, _ := json.Marshal(h)
	if len(sb) > maxSnapshotBytes || len(hb) > maxHistoryBytes || len(s.Diagnostics) > 500 || len(h.Diagnostics) > 500 {
		t.Fatal("diagnostics-only projection exceeds limits")
	}
	if !s.Retention.Truncated || !h.Truncated || bytes.Contains(sb, []byte("private-")) {
		t.Fatal("unsafe diagnostic projection")
	}
	for _, d := range s.Diagnostics {
		if d.Count < 0 || d.Count > diagnosticCountLimit() {
			t.Fatal("unsafe count")
		}
	}
	if s.Diagnostics[0].Count != diagnosticCountLimit() {
		t.Fatal("count overflow", s.Diagnostics)
	}
}
