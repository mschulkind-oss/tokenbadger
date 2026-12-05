package quota

import (
	"testing"
	"time"
)

// fabricatedResetEdge builds one edge of a plan series. isReset is passed
// explicitly because the tracker sets it from delta < 0, so a real reset and a
// sentinel-rendered 0 look identical on the row except for the reversal that
// follows.
func fabricatedResetEdge(plan, id string, from, to float64, end time.Time) *EdgeRecord {
	return &EdgeRecord{
		Plan:         plan,
		EdgeID:       id,
		FromPercent:  from,
		ToPercent:    to,
		DeltaPercent: to - from,
		IsReset:      to < from,
		StartTime:    end.Add(-30 * time.Second),
		EndTime:      end,
		DurationSecs: 30,
	}
}

// The live 2026-10-16T01:51:44Z blip: openai-codex 100->0 then 0->100 one poll
// later. The reset edge is a sentinel 0% written as a reading; the pair is
// fabricated, and the Edge Continuity Audit skips every reset edge so nothing
// else reports it.
func TestCheckFabricatedResets_SingleTickBlip(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-16T01:51:44.597582762Z")
	recoverAt := mustParseTime(t, "2026-10-16T01:52:14.923952678Z")
	edges := []*EdgeRecord{
		fabricatedResetEdge("openai-codex", "reset", 100, 0, resetAt),
		fabricatedResetEdge("openai-codex", "recover", 0, 100, recoverAt),
	}
	got := CheckFabricatedResets(edges)
	if len(got) != 1 {
		t.Fatalf("expected 1 fabricated reset pair, got %d (%+v)", len(got), got)
	}
	f := got[0]
	if f.Plan != "openai-codex" || f.ResetEdgeID != "reset" || f.RecoveryEdgeID != "recover" {
		t.Fatalf("finding must name the plan and both edges, got %+v", f)
	}
	if f.FromPercent != 100 || f.RecoveredPercent != 100 {
		t.Fatalf("finding must carry the collapsed and recovered values, got %+v", f)
	}
}

// The live 2026-10-13T17:17:30Z config-error epoch: openrouter 83->0, then
// 0->85 at 17:55:33Z. The recovery is 2283.4s later because no-reading rows
// write telemetry but no edges, so the epoch is a hole in the edge log.
func TestCheckFabricatedResets_ConfigErrorEpoch(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-13T17:17:30.594563463Z")
	recoverAt := mustParseTime(t, "2026-10-13T17:55:33.973844647Z")
	edges := []*EdgeRecord{
		fabricatedResetEdge("openrouter", "reset", 83, 0, resetAt),
		fabricatedResetEdge("openrouter", "recover", 0, 85, recoverAt),
	}
	got := CheckFabricatedResets(edges)
	if len(got) != 1 {
		t.Fatalf("expected the 38m config-error pair to be reported, got %d (%+v)", len(got), got)
	}
	if span := got[0].SpanSecs; span < 2283 || span > 2284 {
		t.Fatalf("finding must carry the observed span, got %.1fs", span)
	}
}

// A genuine provider reset restarts the window at 0% and the next edge is the
// burn observed since: live antigravity 100->0 then 0->1.
func TestCheckFabricatedResets_GenuineResetBurnFromZero(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-15T03:12:08.604662934Z")
	recoverAt := mustParseTime(t, "2026-10-15T03:42:08.604662934Z")
	edges := []*EdgeRecord{
		fabricatedResetEdge("antigravity", "reset", 100, 0, resetAt),
		fabricatedResetEdge("antigravity", "burn", 0, 1, recoverAt),
	}
	if got := CheckFabricatedResets(edges); len(got) != 0 {
		t.Fatalf("a genuine reset followed by real burn must not be reported, got %+v", got)
	}
}

// A low-percent genuine reset is numerically indistinguishable from a
// spring-back by value alone: live metamuse-coder 2->0 then 0->1. The check
// therefore only judges a collapse from a reading well above the drift
// tolerance.
func TestCheckFabricatedResets_LowPercentResetIsNotJudged(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-15T19:11:13.963745269Z")
	recoverAt := mustParseTime(t, "2026-10-15T19:17:13.933806312Z")
	edges := []*EdgeRecord{
		fabricatedResetEdge("metamuse-coder", "reset", 2, 0, resetAt),
		fabricatedResetEdge("metamuse-coder", "burn", 0, 1, recoverAt),
	}
	if got := CheckFabricatedResets(edges); len(got) != 0 {
		t.Fatalf("a 2%% reset cannot be separated from its own burn, got %+v", got)
	}
}

// The four antigravity 13->0->13 rows at 2026-10-15T21:11-21:25Z are recorded
// resets_at re-bases: both edges carry window_roll, so the pair compares two
// different windows and is not a fabricated reading.
func TestCheckFabricatedResets_WindowRollPairIsNotFabricated(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-15T21:11:14.190399721Z")
	recoverAt := mustParseTime(t, "2026-10-15T21:12:14.033984364Z")
	reset := fabricatedResetEdge("antigravity", "reset", 13, 0, resetAt)
	recover := fabricatedResetEdge("antigravity", "roll", 0, 13, recoverAt)
	reset.WindowRoll = true
	recover.WindowRoll = true
	if got := CheckFabricatedResets([]*EdgeRecord{reset, recover}); len(got) != 0 {
		t.Fatalf("a window_roll-marked pair re-measured a different window, got %+v", got)
	}
}

// A gap_recovery-marked recovery accumulated its delta over a collection hole,
// so its value is not the next observation of the same window.
func TestCheckFabricatedResets_GapRecoveryIsNotFabricated(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-16T01:51:44.614578893Z")
	recoverAt := mustParseTime(t, "2026-10-18T20:41:50.614578893Z")
	reset := fabricatedResetEdge("metamuse-coder", "reset", 90, 0, resetAt)
	recover := fabricatedResetEdge("metamuse-coder", "gap", 0, 90, recoverAt)
	recover.GapRecovery = true
	if got := CheckFabricatedResets([]*EdgeRecord{reset, recover}); len(got) != 0 {
		t.Fatalf("a gap_recovery-marked recovery is not a spring-back, got %+v", got)
	}
}

// A recovery outside the pair window is not "the next observation": a genuine
// window's burn can restore the prior percent over hours.
func TestCheckFabricatedResets_RecoveryBeyondWindowIsNotReported(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-15T03:12:08.604662934Z")
	recoverAt := resetAt.Add(FabricatedResetPairWindow + 30*time.Second)
	edges := []*EdgeRecord{
		fabricatedResetEdge("antigravity", "reset", 100, 0, resetAt),
		fabricatedResetEdge("antigravity", "late", 0, 100, recoverAt),
	}
	if got := CheckFabricatedResets(edges); len(got) != 0 {
		t.Fatalf("a recovery past %s is outside one observation, got %+v", FabricatedResetPairWindow, got)
	}
}

// The pair is judged on the canonical plan series, so a reset recorded under an
// alias and its recovery under the registered id still pair up, and input order
// never matters.
func TestCheckFabricatedResets_AliasSeriesAndOrder(t *testing.T) {
	resetAt := mustParseTime(t, "2026-10-16T19:24:40.936144135Z")
	recoverAt := resetAt.Add(30 * time.Second)
	edges := []*EdgeRecord{
		fabricatedResetEdge("metamuse-coder", "recover", 0, 45, recoverAt),
		fabricatedResetEdge("muse-code", "reset", 45, 0, resetAt),
	}
	got := CheckFabricatedResets(edges)
	if len(got) != 1 {
		t.Fatalf("expected the aliased pair to be reported once, got %d (%+v)", len(got), got)
	}
	if got[0].Plan != "metamuse-coder" {
		t.Fatalf("finding must name the canonical plan, got %q", got[0].Plan)
	}
}

// The drift tolerance is measured, not guessed: the largest observed
// spring-back drift is 2pp (openrouter 83->85) and the smallest observed
// post-reset burn away from the prior value is 6pp (muse-code 9->3), so the
// tolerance sits inside that gap.
func TestCheckFabricatedResets_DriftTolerance(t *testing.T) {
	base := mustParseTime(t, "2026-10-16T14:24:40.744980971Z")
	within := []*EdgeRecord{
		fabricatedResetEdge("openrouter", "reset", 40, 0, base),
		fabricatedResetEdge("openrouter", "recover", 0, 43, base.Add(30*time.Second)),
	}
	if got := CheckFabricatedResets(within); len(got) != 1 {
		t.Fatalf("a 3pp drift is inside the tolerance, got %d", len(got))
	}
	beyond := []*EdgeRecord{
		fabricatedResetEdge("openrouter", "reset", 40, 0, base),
		fabricatedResetEdge("openrouter", "recover", 0, 44, base.Add(30*time.Second)),
	}
	if got := CheckFabricatedResets(beyond); len(got) != 0 {
		t.Fatalf("a 4pp drift is outside the tolerance, got %+v", got)
	}
}
