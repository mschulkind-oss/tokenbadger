package quota

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func groupedWindows(reset time.Time, gemWeekly, tpWeekly, tp5h float64) []QuotaWindow {
	return []QuotaWindow{
		{Label: "5-Hour", Group: "Claude & GPT Models", WindowMinutes: 300, UsedPercent: tp5h, ResetsAt: &reset},
		{Label: "Weekly", Group: "Gemini Models", WindowMinutes: 10080, UsedPercent: gemWeekly, ResetsAt: &reset},
		{Label: "Weekly", Group: "Claude & GPT Models", WindowMinutes: 10080, UsedPercent: tpWeekly, ResetsAt: &reset},
	}
}

// Antigravity reports a "Weekly" 10080-minute window in two pools. The two are
// distinct series: a poll where nothing moved records no edge, and a move in
// one pool is diffed against that pool's own previous value, never the other's.
func TestWindowSeriesKeyedByGroup(t *testing.T) {
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	reset := base.Add(48 * time.Hour)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	mk := func(ts time.Time, ws []QuotaWindow) *QuotaSnapshot {
		s := antigravitySnapshot(ts, ws)
		s.HeadlineWindowRule = headlineRuleShortest
		s.HeadlineWindowGroup = ws[0].Group
		return s
	}

	tickSnaps(t, tr, prober, mk(base, groupedWindows(reset, 100, 16, 4)))

	// Nothing moved: the pools differ (100 vs 16) but each equals itself.
	if edges := tickSnaps(t, tr, prober, mk(base.Add(30*time.Second), groupedWindows(reset, 100, 16, 4))); len(edges) != 0 {
		t.Fatalf("unchanged pools must record no edge, got %+v", edges)
	}

	// Only the 3p weekly moves: exactly one edge, 16 -> 17, tagged with its group.
	edges := tickSnaps(t, tr, prober, mk(base.Add(60*time.Second), groupedWindows(reset, 100, 17, 4)))
	if len(edges) != 1 {
		t.Fatalf("want exactly one edge for the moved pool, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if e.WindowGroup != "Claude & GPT Models" || e.FromPercent != 16 || e.ToPercent != 17 || e.WindowRoll {
		t.Fatalf("edge = %+v, want Claude & GPT weekly 16->17 without window_roll", e)
	}
}

func TestWindowSeriesKeyIncludesGroup(t *testing.T) {
	a := windowSeriesKey("Gemini Models", "Weekly", 10080)
	b := windowSeriesKey("Claude & GPT Models", "Weekly", 10080)
	if a == b {
		t.Fatalf("keys collide: %q", a)
	}
	if got := windowSeriesKey("", "Gemini", 300); got != "Gemini/300" {
		t.Fatalf("ungrouped key = %q, want legacy Gemini/300", got)
	}
}

func TestWindowSeriesForPlanSeparatesGroups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	t1 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)
	r1 := t1.Add(48 * time.Hour)
	body := `{"plan":"antigravity","timestamp":"` + t1.Format(time.RFC3339) + `","used_percent":4,"window_minutes":300,"headline_window_label":"5-Hour","headline_window_group":"Claude & GPT Models","windows":[` +
		`{"group":"Gemini Models","label":"Weekly","window_minutes":10080,"used_percent":50,"resets_at":"` + r1.Format(time.RFC3339) + `"},` +
		`{"group":"Claude & GPT Models","label":"Weekly","window_minutes":10080,"used_percent":15,"resets_at":"` + r1.Format(time.RFC3339) + `"}]}` + "\n" +
		`{"plan":"antigravity","timestamp":"` + t2.Format(time.RFC3339) + `","used_percent":4,"window_minutes":300,"headline_window_label":"5-Hour","headline_window_group":"Claude & GPT Models","windows":[` +
		`{"group":"Gemini Models","label":"Weekly","window_minutes":10080,"used_percent":52,"resets_at":"` + r1.Format(time.RFC3339) + `"},` +
		`{"group":"Claude & GPT Models","label":"Weekly","window_minutes":10080,"used_percent":16,"resets_at":"` + r1.Format(time.RFC3339) + `"}]}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := WindowSeriesForPlan(path, "antigravity", time.Time{}, 0)
	if err != nil {
		t.Fatalf("WindowSeriesForPlan: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d series, want 2 separate grouped series: %+v", len(got), got)
	}
	byGroup := map[string]PlanWindowSeries{}
	for _, s := range got {
		byGroup[s.Group] = s
	}
	if len(byGroup["Gemini Models"].Points) != 2 || byGroup["Gemini Models"].Points[0].UsedPercent != 50 || byGroup["Gemini Models"].Points[1].UsedPercent != 52 {
		t.Errorf("Gemini Models series = %+v", byGroup["Gemini Models"])
	}
	if len(byGroup["Claude & GPT Models"].Points) != 2 || byGroup["Claude & GPT Models"].Points[0].UsedPercent != 15 || byGroup["Claude & GPT Models"].Points[1].UsedPercent != 16 {
		t.Errorf("Claude & GPT Models series = %+v", byGroup["Claude & GPT Models"])
	}
}

func TestWindowSeriesGroupedRoundTripEdgesRollsAndAudit(t *testing.T) {
	base := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	r1 := base.Add(48 * time.Hour)
	r2 := base.Add(7 * 24 * time.Hour)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	mk := func(ts time.Time, gemReset time.Time, gemWeekly, tpWeekly, tp5h float64) *QuotaSnapshot {
		ws := []QuotaWindow{
			{Label: "5-Hour", Group: "Claude & GPT Models", WindowMinutes: 300, UsedPercent: tp5h, ResetsAt: &r1},
			{Label: "Weekly", Group: "Gemini Models", WindowMinutes: 10080, UsedPercent: gemWeekly, ResetsAt: &gemReset},
			{Label: "Weekly", Group: "Claude & GPT Models", WindowMinutes: 10080, UsedPercent: tpWeekly, ResetsAt: &r1},
		}
		s := antigravitySnapshot(ts, ws)
		s.HeadlineWindowRule = headlineRuleShortest
		s.HeadlineWindowGroup = ws[0].Group
		return s
	}

	tickSnaps(t, tr, prober, mk(base, r1, 50, 15, 4))
	tickSnaps(t, tr, prober, mk(base.Add(time.Minute), r1, 55, 18, 4))
	// Gemini Models rolls 55 -> 0 with a new reset; Claude & GPT Models advances 18 -> 20.
	// Poll through the reset-confirmation window so the drop is confirmed.
	tickSnaps(t, tr, prober, mk(base.Add(2*time.Minute), r2, 0, 20, 4))
	tickSnaps(t, tr, prober, mk(base.Add(3*time.Minute), r2, 0, 20, 4))
	tickSnaps(t, tr, prober, mk(base.Add(4*time.Minute), r2, 0, 20, 4))
	tickSnaps(t, tr, prober, mk(base.Add(5*time.Minute), r2, 0, 20, 4))
	tickSnaps(t, tr, prober, mk(base.Add(6*time.Minute), r2, 0, 20, 4))

	edges, err := tr.ReadEdges(0, "antigravity")
	if err != nil {
		t.Fatalf("ReadEdges: %v", err)
	}
	if len(edges) != 4 {
		t.Fatalf("ReadEdges got %d edges, want 4: %+v", len(edges), edges)
	}

	MarkWindowRolls(edges)
	var gemRollCount, claudeRollCount int
	for _, e := range edges {
		switch e.WindowGroup {
		case "Gemini Models":
			if e.FromPercent == 55 && e.ToPercent == 0 {
				if !e.WindowRoll {
					t.Errorf("Gemini Models 55->0 drop not marked WindowRoll: %+v", e)
				}
				gemRollCount++
			} else if e.WindowRoll {
				t.Errorf("unexpected WindowRoll on Gemini Models edge: %+v", e)
			}
		case "Claude & GPT Models":
			if e.WindowRoll {
				claudeRollCount++
				t.Errorf("unexpected WindowRoll on Claude & GPT Models edge: %+v", e)
			}
		default:
			t.Errorf("unexpected WindowGroup %q on edge: %+v", e.WindowGroup, e)
		}
	}
	if gemRollCount != 1 || claudeRollCount != 0 {
		t.Fatalf("roll counts: gem=%d claude=%d, want 1 and 0", gemRollCount, claudeRollCount)
	}

	series, err := WindowSeriesForPlan(tr.TelemetryLogPath(), "antigravity", time.Time{}, 0)
	if err != nil {
		t.Fatalf("WindowSeriesForPlan: %v", err)
	}
	if len(series) != 4 {
		t.Fatalf("WindowSeriesForPlan got %d series, want 4: %+v", len(series), series)
	}

	resets, err := CheckEarlyResets(tr.TelemetryLogPath(), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(resets) != 0 {
		t.Fatalf("CheckEarlyResets got %d findings, want 0: %+v", len(resets), resets)
	}
}
