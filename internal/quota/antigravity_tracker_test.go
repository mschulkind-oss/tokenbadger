package quota

import (
	"bufio"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// antigravityFiveWindows is the live antigravity report shape: two 5h pools
// (Gemini, Claude & GPT OSS) and the weekly pools, including the "Weekly"
// pool that carries Argon.
func antigravityFiveWindows(reset time.Time) []QuotaWindow {
	return []QuotaWindow{
		{Label: "Gemini", WindowMinutes: 300, UsedPercent: 10, ResetsAt: &reset},
		{Label: "Claude & GPT OSS", WindowMinutes: 300, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Gemini", WindowMinutes: 10080, UsedPercent: 20, ResetsAt: &reset},
		{Label: "Claude & GPT OSS", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Weekly", WindowMinutes: 10080, UsedPercent: 30, ResetsAt: &reset},
	}
}

func antigravitySnapshot(ts time.Time, windows []QuotaWindow) *QuotaSnapshot {
	snap := &QuotaSnapshot{
		Plan:                "antigravity",
		Timestamp:           ts,
		UsedPercent:         windows[0].UsedPercent,
		WindowMinutes:       windows[0].WindowMinutes,
		ResetsAt:            windows[0].ResetsAt,
		HeadlineWindowLabel: windows[0].Label,
		HeadlineWindowRule:  headlineRuleConfigured,
		Source:              "ai-usagebar (ai-usagebar)",
		Windows:             windows,
	}
	return snap
}

// readTelemetrySnapshots returns every persisted telemetry row for plan.
func readTelemetrySnapshots(t *testing.T, tr *Tracker, plan string) []*QuotaSnapshot {
	t.Helper()
	f, err := os.Open(tr.telemetryLog)
	if err != nil {
		t.Fatalf("open telemetry: %v", err)
	}
	defer f.Close()
	var out []*QuotaSnapshot
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var s QuotaSnapshot
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatalf("telemetry row: %v", err)
		}
		if s.Plan == plan {
			out = append(out, &s)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every reported window is persisted at full resolution, and a change in a
// non-headline window (the "Weekly" Argon pool) records its own edge even
// though the headline percent did not move.
func TestAntigravityEveryWindowPersistedAndNonHeadlineEdgeRecorded(t *testing.T) {
	base := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	reset := base.Add(5 * time.Hour)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	if edges := tickSnaps(t, tr, prober, antigravitySnapshot(base, antigravityFiveWindows(reset))); len(edges) != 0 {
		t.Fatalf("the first reading must not record an edge, got %+v", edges)
	}

	next := antigravityFiveWindows(reset)
	next[4].UsedPercent = 34 // Weekly (Argon) burns; the headline stays at 10.
	edges := tickSnaps(t, tr, prober, antigravitySnapshot(base.Add(30*time.Second), next))
	if len(edges) != 1 {
		t.Fatalf("a non-headline window change must record exactly one edge, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if !e.WindowSeries || e.HeadlineWindowLabel != "Weekly" || e.WindowMinutes != 10080 || e.FromPercent != 30 || e.ToPercent != 34 {
		t.Fatalf("edge = %+v, want the Weekly 10080 pool 30->34", e)
	}

	rows := readTelemetrySnapshots(t, tr, "antigravity")
	if len(rows) != 2 {
		t.Fatalf("telemetry rows = %d, want 2", len(rows))
	}
	for _, row := range rows {
		if len(row.Windows) != 5 {
			t.Fatalf("telemetry row dropped windows: %+v", row.Windows)
		}
		seen := map[string]bool{}
		for _, w := range row.Windows {
			seen[windowSeriesKey(w.Group, w.Label, w.WindowMinutes)] = true
		}
		for _, want := range []string{"Gemini/300", "Claude & GPT OSS/300", "Gemini/10080", "Claude & GPT OSS/10080", "Weekly/10080"} {
			if !seen[want] {
				t.Fatalf("telemetry row missing window %s: %+v", want, row.Windows)
			}
		}
	}
}

// The antigravity correlate join attributes AGY session tokens to the recorded
// edges instead of reporting zero, splits them per model, and reports the
// per-label percent the edges burned.
