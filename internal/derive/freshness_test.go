package derive

import (
	"testing"
	"time"
)

func at(t *testing.T, v string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, v)
	if err != nil {
		t.Fatalf("parse %q: %v", v, err)
	}
	return ts.UTC()
}

// TestFreshnessStaleGenerationLog: the live-mount symptom — a generations
// log whose newest record is 8 days old is named stale, and the source is
// named rather than rendered as a zero reading.
func TestFreshnessStaleGenerationLog(t *testing.T) {
	asOf := at(t, "2026-10-21T00:00:00Z")
	newest := at(t, "2026-10-13T00:00:00Z")
	stale := Freshness(asOf, []Source{
		{Name: "quota", Newest: ptrTime(t, "2026-10-20T23:00:00Z"), Bound: BoundQuota},
		{Name: "generations", Newest: &newest, Bound: BoundGenerations},
	})
	if len(stale) != 1 {
		t.Fatalf("stale = %+v, want only generations", stale)
	}
	if stale[0].Source != "generations" || stale[0].Newest == nil || !stale[0].Newest.Equal(newest) {
		t.Fatalf("stale[0] = %+v", stale[0])
	}
	if stale[0].BoundHours != 72 {
		t.Fatalf("bound_hours = %d, want 72", stale[0].BoundHours)
	}
}

// TestFreshnessExactlyAtBoundIsFresh: the bound is inclusive; one second
// past it is stale.
func TestFreshnessExactlyAtBoundIsFresh(t *testing.T) {
	asOf := at(t, "2026-10-21T00:00:00Z")
	exact := asOf.Add(-BoundGenerations)
	if got := Freshness(asOf, []Source{{Name: "generations", Newest: &exact, Bound: BoundGenerations}}); len(got) != 0 {
		t.Fatalf("exactly at bound reported stale: %+v", got)
	}
	past := asOf.Add(-BoundGenerations - time.Second)
	if got := Freshness(asOf, []Source{{Name: "generations", Newest: &past, Bound: BoundGenerations}}); len(got) != 1 {
		t.Fatalf("one second past bound reported fresh")
	}
}

// TestFreshnessNoRecordsIsStale: nothing to show is not zero usage.
func TestFreshnessNoRecordsIsStale(t *testing.T) {
	asOf := at(t, "2026-10-21T00:00:00Z")
	got := Freshness(asOf, []Source{{Name: "sessions", Bound: BoundSessionEvidence}})
	if len(got) != 1 || got[0].Newest != nil {
		t.Fatalf("stale = %+v", got)
	}
}

// TestFreshnessStripPartial: exit-2 evidence is partial, and the envelope
// must say so instead of showing a complete-looking number.
func TestFreshnessStripPartial(t *testing.T) {
	if !PartialFromExit(2) {
		t.Fatal("exit 2 must render partial")
	}
	if PartialFromExit(0) || PartialFromExit(1) {
		t.Fatal("only exit 2 is partial evidence")
	}
}

func ptrTime(t *testing.T, v string) *time.Time {
	t.Helper()
	ts := at(t, v)
	return &ts
}
