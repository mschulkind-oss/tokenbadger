package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNestedAccountingStateOverlap(t *testing.T) {
	w, roots := workspace(t)
	path := filepath.Join(w, "repo", ".yolo", "home", "claude", "projects", "state", "usage.sqlite")
	if _, err := ownedDatabase(roots, Options{Database: path}); err == nil {
		t.Fatal("accepted accounting inside nested producer")
	}
}

// Frontend executes this producer test with an explicit private destination.
// Inputs and output are synthetic; no credentials or provider calls are involved.
func TestFocusedDecimalProducerWire(t *testing.T) {
	w, roots := workspace(t)
	header := map[string]any{"type": "session", "version": 3, "id": "decimal-session", "cwd": w}
	rows := []map[string]any{header}
	for i, exponent := range []string{"1e-200", "1e-4096"} {
		stamp := "2026-10-09T12:00:00Z"
		usage := map[string]any{"input": 1, "output": 1, "cacheRead": 0, "cacheWrite": 0, "cost": map[string]any{"total": json.Number(exponent)}}
		rows = append(rows, map[string]any{"type": "message", "id": string(rune('a' + i)), "timestamp": stamp, "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": usage}})
		rows = append(rows, map[string]any{"type": "compaction", "id": string(rune('c' + i)), "timestamp": stamp, "usage": usage})
	}
	writeRows(t, filepath.Join(w, ".yolo/home/pi/agent/sessions/decimals.jsonl"), rows...)
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite"), Timezone: "UTC", Now: func() time.Time { return time.Date(2026, 10, 9, 15, 0, 0, 0, time.UTC) }}
	if _, err := Refresh(context.Background(), roots, o); err != nil {
		t.Fatal(err)
	}
	s, _, err := ReadReport(context.Background(), roots, o)
	if err != nil {
		t.Fatal(err)
	}
	cost := s.Windows.Today.ClientCost
	expected := "0." + strings.Repeat("0", 199) + "2" + strings.Repeat("0", 3895) + "2"
	if cost.Records != 4 || cost.Missing != 0 || cost.KnownUSD != expected {
		t.Fatalf("cost records=%d missing=%d digits=%d, expected=%d", cost.Records, cost.Missing, len(cost.KnownUSD), len(expected))
	}
	if dest := os.Getenv("ACTIVITY_DECIMAL_WIRE_FIXTURE"); dest != "" {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
