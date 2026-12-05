package quota

// A metric object that carries window_secs/reset_at/detail but NO percent
// decodes with UsedPercent 0. That 0 is not a measurement -- the ingest guard
// closed exactly this sentinel for window-less rows (absent must mean unknown,
// never 0) -- so a percent-less window must not confer window identity, and an
// entry whose only windows are percent-less must still report no reading. The
// mirror half: a window that genuinely REPORTS percent 0 stays a reading.

import (
	"testing"
	"time"
)

// percentLessMetric is a window object with every signal except percent.
func percentLessMetric() map[string]any {
	return map[string]any{
		"label":       "Session quota",
		"window_secs": float64(5 * 3600),
		"reset_at":    "2026-10-20T12:00:00Z",
		"detail":      "resets in 3h",
	}
}

// zeroPercentMetric is the same object with a genuine percent 0 measurement.
func zeroPercentMetric() map[string]any {
	m := percentLessMetric()
	m["percent"] = float64(0)
	return m
}

// percentLessSnapshot is a row whose only window carries no percent and which
// carries no other identity signal.
func percentLessSnapshot(w QuotaWindow) *QuotaSnapshot {
	return &QuotaSnapshot{
		Plan:        "probe-plan",
		Timestamp:   time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC),
		UsedPercent: 0,
		Windows:     []QuotaWindow{w},
		Source:      "ai-usagebar (ai-usagebar)",
	}
}

// (1) A metric object with only window_secs/reset_at/detail and no percent
// must NOT produce a counting-as-reading window.
func TestPercentLessWindowConfersNoIdentity(t *testing.T) {
	w, ok := quotaWindowFromMetric(percentLessMetric())
	if !ok {
		t.Fatalf("quotaWindowFromMetric dropped the percent-less object entirely, want it retained with presence recorded")
	}
	if w.UsedPercent != 0 {
		t.Fatalf("percent-less window UsedPercent = %v, want the zero value", w.UsedPercent)
	}
	snap := percentLessSnapshot(w)
	if HasWindowIdentity(snap) {
		t.Fatalf("percent-less window confers identity: HasWindowIdentity = true for %+v", snap)
	}
	if IsQuotaReading(snap) {
		t.Fatalf("percent-less window row is a reading: IsQuotaReading = true for %+v", snap)
	}
}

// (2) A genuine percent: 0 window MUST still be a reading.
func TestGenuineZeroPercentWindowIsReading(t *testing.T) {
	w, ok := quotaWindowFromMetric(zeroPercentMetric())
	if !ok {
		t.Fatalf("quotaWindowFromMetric dropped the percent-0 object")
	}
	snap := percentLessSnapshot(w)
	if !HasWindowIdentity(snap) {
		t.Fatalf("genuine percent-0 window lost identity: HasWindowIdentity = false for %+v", snap)
	}
	if !IsQuotaReading(snap) {
		t.Fatalf("genuine percent-0 window lost reading status: IsQuotaReading = false for %+v", snap)
	}
}

// (3a) An entry whose only window is percent-less still reports no reading.
func TestEntryReportsNoReadingWithPercentLessWindow(t *testing.T) {
	em := map[string]any{"metrics": []any{percentLessMetric()}}
	snap := &QuotaSnapshot{Windows: parseQuotaWindows(em)}
	if len(snap.Windows) != 1 {
		t.Fatalf("parseQuotaWindows kept %d windows, want 1", len(snap.Windows))
	}
	if !entryReportsNoReading(em, snap) {
		t.Fatalf("entry with only a percent-less window reports a reading")
	}
}

// (3b) An entry whose window genuinely reports percent 0 reports a reading.
func TestEntryReportsNoReadingWithZeroPercentWindow(t *testing.T) {
	em := map[string]any{"metrics": []any{zeroPercentMetric()}}
	snap := &QuotaSnapshot{Windows: parseQuotaWindows(em)}
	if len(snap.Windows) != 1 {
		t.Fatalf("parseQuotaWindows kept %d windows, want 1", len(snap.Windows))
	}
	if entryReportsNoReading(em, snap) {
		t.Fatalf("entry with a genuine percent-0 window reports no reading")
	}
}
