package quota

import (
	"testing"
	"time"
)

func windowTestPoints() []WindowPoint {
	base := time.Date(2026, 10, 17, 5, 21, 51, 0, time.UTC)
	resetA := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	resetB := time.Date(2026, 10, 17, 5, 22, 4, 0, time.UTC)
	pt := func(ts time.Time, pct float64, reset *time.Time) WindowPoint {
		return WindowPoint{Timestamp: ts.UTC().Format(time.RFC3339), UsedPercent: pct, ResetsAt: reset}
	}
	return []WindowPoint{
		pt(base, 47, &resetA),
		pt(base.Add(time.Minute), 47, &resetA),   // flat: no step
		pt(base.Add(2*time.Minute), 48, &resetA), // +1 burn step
		pt(base.Add(3*time.Minute), 96, &resetB), // instance change: reset, not burn
		pt(base.Add(4*time.Minute), 99, &resetB), // +3 burn step
	}
}

func TestWindowStepsFromPoints(t *testing.T) {
	steps := WindowStepsFromPoints("muse-code", "Session quota", 300, windowTestPoints())
	if len(steps) != 3 {
		t.Fatalf("got %d steps, want 3 (flat pair yields none): %+v", len(steps), steps)
	}
	cases := []struct {
		from, to, delta float64
		reset           bool
	}{
		{47, 48, 1, false},
		{48, 96, 48, true},
		{96, 99, 3, false},
	}
	for i, c := range cases {
		s := steps[i]
		if s.FromPercent != c.from || s.ToPercent != c.to || s.DeltaPercent != c.delta || s.IsReset != c.reset {
			t.Errorf("step %d = %+v, want from=%.0f to=%.0f delta=%+.0f reset=%v", i, s, c.from, c.to, c.delta, c.reset)
		}
		if s.DurationSecs != 60 {
			t.Errorf("step %d duration = %.0fs, want 60s", i, s.DurationSecs)
		}
		if s.Plan != "muse-code" || s.Label != "Session quota" || s.WindowMinutes != 300 {
			t.Errorf("step %d lost its window identity: %+v", i, s)
		}
	}
}

func TestWindowStepsFromPointsUnknownInstanceIsNotAReset(t *testing.T) {
	base := time.Date(2026, 10, 17, 5, 21, 51, 0, time.UTC)
	reset := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	points := []WindowPoint{
		{Timestamp: base.UTC().Format(time.RFC3339), UsedPercent: 4},
		{Timestamp: base.Add(time.Minute).UTC().Format(time.RFC3339), UsedPercent: 5, ResetsAt: &reset},
	}
	steps := WindowStepsFromPoints("p", "Weekly", 10080, points)
	if len(steps) != 1 {
		t.Fatalf("got %d steps, want 1: %+v", len(steps), steps)
	}
	if steps[0].IsReset {
		t.Error("absence of identity is not a change of identity: unknown-to-known must not mark a reset")
	}
}

func TestCheckWindowSeriesContinuity(t *testing.T) {
	steps := WindowStepsFromPoints("muse-code", "Session quota", 300, windowTestPoints())
	findings := CheckWindowSeriesContinuity("muse-code", "Session quota", 300, steps)
	if len(findings) != 1 {
		t.Fatalf("got %d findings, want 1 (the +1 is sub-threshold, the +48 is a reset): %+v", len(findings), findings)
	}
	f := findings[0]
	if f.Class != ContinuityWarning || f.DeltaPercent != 3 {
		t.Errorf("finding = %+v, want a WARNING for the +3 in-window step", f)
	}
	if f.Window != "Session quota" {
		t.Errorf("finding window = %q, want the audited window", f.Window)
	}
}

func TestCheckWindowSeriesContinuityStaleSpanFails(t *testing.T) {
	base := time.Date(2026, 10, 17, 5, 21, 51, 0, time.UTC)
	points := []WindowPoint{
		{Timestamp: base.UTC().Format(time.RFC3339), UsedPercent: 10},
		{Timestamp: base.Add(2 * time.Hour).UTC().Format(time.RFC3339), UsedPercent: 96},
	}
	steps := WindowStepsFromPoints("muse-code", "Weekly quota", 10080, points)
	findings := CheckWindowSeriesContinuity("muse-code", "Weekly quota", 10080, steps)
	if len(findings) != 1 || findings[0].Class != ContinuityFailure {
		t.Fatalf("findings = %+v, want one FAILURE for the unmarked 2h +86 jump", findings)
	}
}

func TestWindowStepsToEdgesPreservesScalarSemantics(t *testing.T) {
	steps := WindowStepsFromPoints("muse-code", "Session quota", 300, windowTestPoints())
	edges := WindowStepsToEdges("muse-code", "Session quota", 300, steps)
	if len(edges) != len(steps) {
		t.Fatalf("got %d edges, want %d", len(edges), len(steps))
	}
	if !edges[1].WindowRoll || edges[0].WindowRoll || edges[2].WindowRoll {
		t.Error("only the instance-change step may carry WindowRoll")
	}
	for _, e := range edges {
		if e.Plan != "metamuse-coder" {
			t.Errorf("edge plan = %q, want the normalized id", e.Plan)
		}
		if e.WindowMinutes != 300 || e.HeadlineWindowLabel != "Session quota" {
			t.Errorf("edge lost its window identity: %+v", e)
		}
		if e.Source != "window_series" {
			t.Errorf("edge source = %q, want window_series", e.Source)
		}
	}
}
