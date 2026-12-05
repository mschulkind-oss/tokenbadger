package quota

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// TestFabricatedResetLiveLogMeasurement is a manual harness that runs the
// fabricated-reset audit over a real quota_edges.jsonl and prints every pair it
// flags, so the check's false-positive rate can be re-measured against live
// data before and after adoption. See
// docs/qa/fabricated-reset-audit.md for the recorded run and the classification
// of each pair.
//
// It reads FABRICATED_RESET_MEASURE_SRC (an edge log path) and prints MEASURE
// lines, then skips unless the variable is set, so the ordinary suite never
// depends on host data.
func TestFabricatedResetLiveLogMeasurement(t *testing.T) {
	src := os.Getenv("FABRICATED_RESET_MEASURE_SRC")
	if src == "" {
		t.Skip("set FABRICATED_RESET_MEASURE_SRC to an edge log to run the measurement")
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatalf("FABRICATED_RESET_MEASURE_SRC: %v", err)
	}
	defer f.Close()

	var edges []*EdgeRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	var legacy, malformed int
	for scanner.Scan() {
		var edge EdgeRecord
		if err := json.Unmarshal(scanner.Bytes(), &edge); err != nil {
			malformed++
			continue
		}
		// The legacy pre-plan schema is the one carrying previous_percent; the
		// reader folds those rows into openai-codex, so they stay in the series
		// and are only counted here.
		var legacyShape struct {
			PreviousPercent *float64 `json:"previous_percent"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &legacyShape); err == nil && legacyShape.PreviousPercent != nil {
			legacy++
		}
		edges = append(edges, &edge)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", src, err)
	}

	findings := CheckFabricatedResets(edges)
	fmt.Printf("MEASURE scanned=%d legacy_schema=%d malformed=%d flagged=%d\n", len(edges), legacy, malformed, len(findings))
	for _, fd := range findings {
		fmt.Printf("MEASURE pair plan=%s from=%.0f recovered=%.0f reset_at=%s recovered_at=%s span_secs=%.1f reset_edge=%s recovery_edge=%s\n",
			fd.Plan, fd.FromPercent, fd.RecoveredPercent,
			fd.ResetAt.UTC().Format("2006-01-02T15:04:05.000Z"),
			fd.RecoveredAt.UTC().Format("2006-01-02T15:04:05.000Z"),
			fd.SpanSecs, fd.ResetEdgeID, fd.RecoveryEdgeID)
	}
}
