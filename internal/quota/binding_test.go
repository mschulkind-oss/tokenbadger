package quota

import (
	"testing"
	"time"
)

func TestSelectBindingWindow_ZeroVsHundred(t *testing.T) {
	sessReset := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	weekReset := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	windows := []QuotaWindow{
		{
			Label:         "Session (5h)",
			UsedPercent:   0,
			WindowMinutes: 300,
			ResetsAt:      &sessReset,
			ResetsIn:      "4h 59m",
		},
		{
			Label:         "Weekly (7d)",
			UsedPercent:   100,
			WindowMinutes: 10080,
			ResetsAt:      &weekReset,
			ResetsIn:      "4d 9h",
		},
	}

	got, ok := SelectBindingWindow(windows)
	if !ok || got == nil {
		t.Fatalf("SelectBindingWindow() = (%v, %v), want (window, true)", got, ok)
	}
	if got.Label != "Weekly (7d)" || got.UsedPercent != 100 || got.WindowMinutes != 10080 {
		t.Errorf("got = %+v, want Weekly (7d) at 100%%", got)
	}
}

func TestSelectBindingWindow_HigherSessionBeatsLowerWeekly(t *testing.T) {
	windows := []QuotaWindow{
		{Label: "Session (5h)", UsedPercent: 85, WindowMinutes: 300},
		{Label: "Weekly (7d)", UsedPercent: 20, WindowMinutes: 10080},
	}

	got, ok := SelectBindingWindow(windows)
	if !ok || got == nil {
		t.Fatalf("SelectBindingWindow() = (%v, %v), want (window, true)", got, ok)
	}
	if got.Label != "Session (5h)" || got.UsedPercent != 85 {
		t.Errorf("got = %+v, want Session (5h) at 85%%", got)
	}
}

func TestSelectBindingWindow_TieBrokenByLongestWindowMinutes(t *testing.T) {
	sessReset := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	weekReset := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	windows := []QuotaWindow{
		{Label: "Session (5h)", UsedPercent: 100, WindowMinutes: 300, ResetsAt: &sessReset},
		{Label: "Weekly (7d)", UsedPercent: 100, WindowMinutes: 10080, ResetsAt: &weekReset},
	}

	got, ok := SelectBindingWindow(windows)
	if !ok || got == nil {
		t.Fatalf("SelectBindingWindow() = (%v, %v), want (window, true)", got, ok)
	}
	if got.Label != "Weekly (7d)" || got.WindowMinutes != 10080 {
		t.Errorf("got = %+v, want Weekly (7d) on WindowMinutes tiebreak", got)
	}
}

func TestSelectBindingWindow_TieBrokenByLatestResetsAt(t *testing.T) {
	earlier := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	later := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	windows := []QuotaWindow{
		{Label: "Pool A", UsedPercent: 75, WindowMinutes: 10080, ResetsAt: &earlier},
		{Label: "Pool B", UsedPercent: 75, WindowMinutes: 10080, ResetsAt: &later},
		{Label: "Pool C (no reset)", UsedPercent: 75, WindowMinutes: 10080},
	}

	got, ok := SelectBindingWindow(windows)
	if !ok || got == nil {
		t.Fatalf("SelectBindingWindow() = (%v, %v), want (window, true)", got, ok)
	}
	if got.Label != "Pool B" {
		t.Errorf("got = %+v, want Pool B with latest ResetsAt", got)
	}

	// Non-nil ResetsAt beats nil when first element has nil ResetsAt.
	windows2 := []QuotaWindow{
		{Label: "No reset", UsedPercent: 50, WindowMinutes: 300},
		{Label: "With reset", UsedPercent: 50, WindowMinutes: 300, ResetsAt: &earlier},
	}
	got2, ok := SelectBindingWindow(windows2)
	if !ok || got2 == nil || got2.Label != "With reset" {
		t.Errorf("got2 = (%+v, %v), want With reset", got2, ok)
	}
}

func TestSelectBindingWindow_SingleWindow(t *testing.T) {
	reset := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	windows := []QuotaWindow{
		{Label: "Session", UsedPercent: 42.5, WindowMinutes: 300, ResetsAt: &reset},
	}

	got, ok := SelectBindingWindow(windows)
	if !ok || got == nil {
		t.Fatalf("SelectBindingWindow() = (%v, %v), want (window, true)", got, ok)
	}
	if got.Label != "Session" || got.UsedPercent != 42.5 {
		t.Errorf("got = %+v, want Session 42.5%%", got)
	}

	// Mutating the returned copy must not mutate the input slice.
	got.UsedPercent = 99
	if windows[0].UsedPercent != 42.5 {
		t.Errorf("input slice mutated: got %.1f, want 42.5", windows[0].UsedPercent)
	}
}

func TestSelectBindingWindow_BalanceOnlyAndEmpty(t *testing.T) {
	if got, ok := SelectBindingWindow(nil); ok || got != nil {
		t.Errorf("SelectBindingWindow(nil) = (%+v, %v), want (nil, false)", got, ok)
	}
	if got, ok := SelectBindingWindow([]QuotaWindow{}); ok || got != nil {
		t.Errorf("SelectBindingWindow([]) = (%+v, %v), want (nil, false)", got, ok)
	}

	bal := 18.75
	snap := &QuotaSnapshot{
		Plan:       "openrouter",
		BalanceUSD: &bal,
		Currency:   "USD",
	}
	if got := snap.Binding(); got != nil {
		t.Errorf("balance-only snap.Binding() = %+v, want nil", got)
	}
}

func TestSelectBindingWindow_PercentLessWindows(t *testing.T) {
	later := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)

	// All windows percent-less -> (nil, false).
	allNoPct := []QuotaWindow{
		{Label: "Balance", WindowMinutes: 10080, ResetsAt: &later, NoPercent: true},
		{Label: "Credits", UsedPercent: 100, NoPercent: true},
	}
	if got, ok := SelectBindingWindow(allNoPct); ok || got != nil {
		t.Errorf("all NoPercent = (%+v, %v), want (nil, false)", got, ok)
	}

	// Percent-less window with higher bogus UsedPercent and longer WindowMinutes
	// must be ignored in favor of genuine 0% window.
	mixed := []QuotaWindow{
		{Label: "Percent-less", UsedPercent: 99, WindowMinutes: 10080, ResetsAt: &later, NoPercent: true},
		{Label: "Session (5h)", UsedPercent: 0, WindowMinutes: 300},
	}
	got, ok := SelectBindingWindow(mixed)
	if !ok || got == nil {
		t.Fatalf("mixed = (%v, %v), want (Session, true)", got, ok)
	}
	if got.Label != "Session (5h)" || got.UsedPercent != 0 {
		t.Errorf("got = %+v, want Session (5h) 0%%", got)
	}
}

func TestQuotaSnapshot_BindingHelperAndHeadlinePreservation(t *testing.T) {
	var nilSnap *QuotaSnapshot
	if nilSnap.Binding() != nil {
		t.Errorf("nil.Binding() = %+v, want nil", nilSnap.Binding())
	}

	entry := `{
		"id": "claude",
		"metrics": [
			{"label": "Session", "percent": 0, "window_secs": 18000, "detail": "resets in 4h 59m"},
			{"label": "Weekly", "percent": 100, "window_secs": 604800, "detail": "resets in 5d 2h"}
		]
	}`
	snap := parseSingleEntryWithResolver(t, entry, func(planID string) int { return 300 })

	// HeadlineWindowRule and UsedPercent stay on the configured 5h window for
	// edge-tracker continuity.
	if snap.HeadlineWindowRule != headlineRuleConfigured {
		t.Errorf("HeadlineWindowRule = %q, want %q", snap.HeadlineWindowRule, headlineRuleConfigured)
	}
	if snap.UsedPercent != 0 || snap.WindowMinutes != 300 {
		t.Errorf("headline = %.1f%% / %dm, want 0%% / 300m", snap.UsedPercent, snap.WindowMinutes)
	}

	// BindingWindow / Binding() selects Weekly 100%.
	if snap.BindingWindow == nil {
		t.Fatal("snap.BindingWindow is nil, want Weekly 100%")
	}
	if snap.BindingWindow.Label != "Weekly" || snap.BindingWindow.UsedPercent != 100 || snap.BindingWindow.WindowMinutes != 10080 {
		t.Errorf("snap.BindingWindow = %+v, want Weekly 100%% 10080m", snap.BindingWindow)
	}
	b := snap.Binding()
	if b == nil || b.Label != "Weekly" || b.UsedPercent != 100 {
		t.Errorf("snap.Binding() = %+v, want Weekly 100%%", b)
	}
}
