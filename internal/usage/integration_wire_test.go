package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Explicit fixture regeneration only; the ordinary test verifies real Go producer shape.
func TestIntegrationProducerWire(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	o := Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite"), Timezone: "Asia/Kolkata", Now: func() time.Time { return now }}
	if _, err := Refresh(context.Background(), roots, o); err != nil {
		t.Fatal(err)
	}
	s, _, err := ReadReport(context.Background(), roots, o)
	if err != nil {
		t.Fatal(err)
	}
	if s.Timezone != "Asia/Kolkata" || s.Cache == nil {
		t.Fatal("missing cross-layer fields")
	}
	if dest := os.Getenv("ACTIVITY_WIRE_FIXTURE"); dest != "" {
		b, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(dest, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
