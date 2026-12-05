package quota

// A probe-failure or no-reading snapshot is not a quota reading. These tests pin
// the producer fix on the exact historical shapes: the 2026-10-16T01:51:44Z
// single-tick blip (all six plans wrote the warning glyph between two identical
// readings), the 2026-10-13 sentinel run (last real openrouter 83, recovery 85),
// and the metamuse-coder zero placeholders before its first real reading. They
// also pin the other half of the distinction: a plan that genuinely REPORTS 0%
// is a reading and must still edge.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sentinelReading builds the row the probe writes when it cannot read a source:
// used_percent 0, no window, and the warning glyph in raw_text (the shape of the
// 2026-10-16T01:51:44Z rows).
func sentinelReading(plan string, ts time.Time) *QuotaSnapshot {
	return &QuotaSnapshot{
		Plan:        plan,
		Timestamp:   ts,
		UsedPercent: 0,
		Source:      "ai-usagebar (ai-usagebar)",
		RawText:     probeWarningGlyph,
		RawTooltip:  "config.toml: line 22, column 2: unknown field `muse`",
	}
}

func realReading(plan string, ts time.Time, pct float64, windowMinutes int) *QuotaSnapshot {
	snap := &QuotaSnapshot{Plan: plan, Timestamp: ts, UsedPercent: pct, WindowMinutes: windowMinutes, Source: "ai-usagebar (ai-usagebar)"}
	if windowMinutes == 0 {
		// A plan with no window (openrouter's credit balance) carries its
		// reading as money, which is its window identity.
		bal := 17.01
		snap.BalanceUSD = &bal
	}
	return snap
}

// tickSnaps runs one Tick serving exactly these snapshots from the bulk prober.
func tickSnaps(t *testing.T, tr *Tracker, prober *scriptProber, snaps ...*QuotaSnapshot) []*EdgeRecord {
	t.Helper()
	prober.snaps = snaps
	edges, err := tr.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick: %v", err)
	}
	return edges
}

func mustNoEdges(t *testing.T, tr *Tracker, plan, why string) {
	t.Helper()
	rows, err := tr.ReadEdges(0, plan)
	if err != nil {
		t.Fatalf("ReadEdges: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("%s: edges log holds %d row(s): %+v", why, len(rows), rows)
	}
}

// The 2026-10-16 incident shape: one sentinel tick between two identical
// readings. codex was 100 before the sentinel and 100 after it, so the recorded
// 100->0 and 0->100 pair measured the sentinel blip, not consumption.
func TestSentinelBlipBetweenIdenticalReadingsRecordsNoEdge(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 14, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("openai-codex", base, 100, 10080))
	if edges := tickSnaps(t, tr, prober, sentinelReading("openai-codex", base.Add(30*time.Second))); len(edges) != 0 {
		t.Fatalf("the sentinel tick must record no edge, got %+v", edges)
	}
	// The sentinel must not have replaced the comparison base.
	if got := tr.CurrentSnapshots()["openai-codex"]; got == nil || got.UsedPercent != 100 || !got.Timestamp.Equal(base) {
		t.Fatalf("last snapshot after the sentinel = %+v, want the real 100%% reading at %v", got, base)
	}
	if edges := tickSnaps(t, tr, prober, realReading("openai-codex", base.Add(60*time.Second), 100, 10080)); len(edges) != 0 {
		t.Fatalf("100 -> sentinel -> 100 must record no edge, got %+v", edges)
	}
	mustNoEdges(t, tr, "openai-codex", "a sentinel blip between identical readings")
}

// The 2026-10-13 17:17-17:55 shape: a long run of sentinel rows every 30s
// between two identical real readings. antigravity was 40 before the run and 40
// after it, and the old code recorded a 0->40 burn.
func TestSentinelRunBetweenIdenticalReadingsRecordsNoEdge(t *testing.T) {
	base := time.Date(2026, 10, 13, 17, 17, 0, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("antigravity", base, 40, 300))
	for i := 1; i <= 30; i++ { // 15 minutes of sentinel rows
		if edges := tickSnaps(t, tr, prober, sentinelReading("antigravity", base.Add(time.Duration(i)*30*time.Second))); len(edges) != 0 {
			t.Fatalf("sentinel row %d recorded an edge: %+v", i, edges)
		}
	}
	if edges := tickSnaps(t, tr, prober, realReading("antigravity", base.Add(31*30*time.Second), 40, 300)); len(edges) != 0 {
		t.Fatalf("40 -> 15m of sentinels -> 40 must record no edge, got %+v", edges)
	}
	mustNoEdges(t, tr, "antigravity", "a 15-minute sentinel run between identical readings")
}

// The same run with a real move underneath: openrouter was 83 at the last real
// reading and 85 on recovery. Exactly one edge must be recorded, measuring the
// real +2 rather than the 0->85 the sentinel base produced.
func TestSentinelRunMeasuresOnlyTheRealMove(t *testing.T) {
	base := time.Date(2026, 10, 13, 17, 17, 0, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("openrouter", base, 83, 0))
	for i := 1; i <= 30; i++ {
		tickSnaps(t, tr, prober, sentinelReading("openrouter", base.Add(time.Duration(i)*30*time.Second)))
	}
	edges := tickSnaps(t, tr, prober, realReading("openrouter", base.Add(31*30*time.Second), 85, 0))
	if len(edges) != 1 {
		t.Fatalf("83 -> sentinels -> 85 must record exactly one edge, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if e.FromPercent != 83 || e.ToPercent != 85 || e.DeltaPercent != 2 {
		t.Fatalf("edge = %.0f->%.0f (delta %.0f), want 83->85 (delta +2)", e.FromPercent, e.ToPercent, e.DeltaPercent)
	}
	if !e.GapRecovery {
		t.Error("a move spanning a 15m hole must be marked gap_recovery, not single-poll burn")
	}
	if !e.StartTime.Equal(base) {
		t.Errorf("edge starts at %v, want the last REAL reading %v", e.StartTime, base)
	}
}

// The metamuse-coder shape: 25 minutes of zero placeholders before the first
// real reading. The first real reading must not be recorded as a 0->4 burn.
func TestFirstRealReadingAfterSentinelRunRecordsNoBurn(t *testing.T) {
	base := time.Date(2026, 10, 16, 0, 30, 0, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	for i := 0; i < 50; i++ { // 25 minutes, no real reading yet
		tickSnaps(t, tr, prober, sentinelReading("metamuse-coder", base.Add(time.Duration(i)*30*time.Second)))
	}
	if got := tr.CurrentSnapshots()["metamuse-coder"]; got != nil {
		t.Fatalf("a sentinel must never seed the comparison base, got %+v", got)
	}
	if edges := tickSnaps(t, tr, prober, realReading("metamuse-coder", base.Add(25*time.Minute), 4, 300)); len(edges) != 0 {
		t.Fatalf("first real reading after placeholders must not burn, got %+v", edges)
	}
	mustNoEdges(t, tr, "metamuse-coder", "a first real reading after zero placeholders")
}

// The other half of the distinction: antigravity genuinely sits at 0% for hours,
// so a REPORTED 0 is a reading and must produce a normal edge.
func TestReportedZeroPercentStillRecordsEdge(t *testing.T) {
	base := time.Date(2026, 10, 17, 18, 30, 0, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("antigravity", base, 40, 300))
	edges := tickSnaps(t, tr, prober, realReading("antigravity", base.Add(30*time.Second), 0, 300))
	if len(edges) != 1 {
		t.Fatalf("a reported 0%% must record one edge, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if e.FromPercent != 40 || e.ToPercent != 0 || e.DeltaPercent != -40 || !e.IsReset {
		t.Fatalf("edge = %.0f->%.0f (delta %.0f, reset %v), want 40->0 (delta -40, reset true)", e.FromPercent, e.ToPercent, e.DeltaPercent, e.IsReset)
	}
	if e.GapRecovery {
		t.Error("a routine 30s poll must not be marked gap_recovery")
	}
}

// Telemetry is the record that health recency and last-success scanning read, so
// a sentinel row must still be appended even though it is not a reading.
func TestSentinelSnapshotStillAppendsTelemetry(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 44, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	if edges := tickSnaps(t, tr, prober, sentinelReading("openai-codex", base)); len(edges) != 0 {
		t.Fatalf("sentinel tick recorded an edge: %+v", edges)
	}
	raw, err := os.ReadFile(tr.TelemetryLogPath())
	if err != nil {
		t.Fatalf("read telemetry: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("telemetry rows = %d, want the one appended sentinel row", len(lines))
	}
	for _, want := range []string{`"plan":"openai-codex"`, `"used_percent":0`, `"raw_text":"` + probeWarningGlyph + `"`} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("sentinel telemetry row %q must carry %s", lines[0], want)
		}
	}
	if got := tr.CurrentSnapshots()["openai-codex"]; got != nil {
		t.Fatalf("sentinel must not become a snapshot, got %+v", got)
	}
}

// Parse side: a multi-entry report whose entry names a probe error carries no
// quota signal. It must come back marked with the one existing sentinel marker,
// with the entry's own error as the tooltip.
func TestParseAIUsageBarReportMarksErrorEntryAsProbeFailure(t *testing.T) {
	snap := parseSingleEntry(t, `{"id":"metamuse-coder","display_name":"Muse Code","status":"error","error":"`+unknownFieldMuseStderr+`","metrics":[],"sections":[]}`)

	if !IsProbeFailureSnapshot(snap) {
		t.Fatalf("a failed entry must parse as a probe failure, got raw_text %q", snap.RawText)
	}
	if snap.RawTooltip != unknownFieldMuseStderr {
		t.Errorf("raw_tooltip = %q, want the entry error %q", snap.RawTooltip, unknownFieldMuseStderr)
	}
	if snap.UsedPercent != 0 || len(snap.Windows) != 0 {
		t.Errorf("failed entry = %.0f%% with %d windows, want no reading", snap.UsedPercent, len(snap.Windows))
	}
}

// Parse side: an entry that carries no error and no quota signal at all (the
// zero-placeholder shape) is a no-reading too.
func TestParseAIUsageBarReportMarksSignalLessEntryAsProbeFailure(t *testing.T) {
	snap := parseSingleEntry(t, `{"id":"deepseek","display_name":"DeepSeek","status":"ready","error":null,"metrics":[],"sections":[]}`)

	if !IsProbeFailureSnapshot(snap) {
		t.Fatalf("an entry with no quota signal must parse as a probe failure, got raw_text %q", snap.RawText)
	}
}

// Parse side: a genuine 0% reading keeps its zero and is NOT a sentinel. This is
// the reported-vs-absent distinction: antigravity reports percent 0 with a real
// window length and reset instant.
func TestParseAIUsageBarReportKeepsReportedZeroAsReading(t *testing.T) {
	snap := parseSingleEntry(t, `{"id":"antigravity","display_name":"Antigravity","status":"ready","error":null,"metrics":[{"label":"Claude & GPT OSS","percent":0,"value":"0%","headline":"percent","window_secs":18000,"reset_at":"2026-10-17T18:37:33Z","detail":"Resets in 4h 59m"}],"sections":[]}`)

	if IsProbeFailureSnapshot(snap) {
		t.Fatalf("a reported 0%% is a reading, got sentinel raw_text %q", snap.RawText)
	}
	if snap.UsedPercent != 0 {
		t.Errorf("used_percent = %.0f, want the reported 0", snap.UsedPercent)
	}
	if snap.WindowMinutes != 300 || len(snap.Windows) != 1 {
		t.Errorf("window = %d minutes with %d windows, want the reported 5h window", snap.WindowMinutes, len(snap.Windows))
	}
}

// End to end on the real failure entry: parsed -> ingested must leave no edge
// and no comparison base, so the recovery is measured against the last real
// reading.
func TestParsedFailureEntryNeverBecomesAReading(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 14, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	realSnap := realReading("metamuse-coder", base, 2, 300)
	tickSnaps(t, tr, prober, realSnap)

	sentinel := parseSingleEntry(t, `{"id":"metamuse-coder","display_name":"Muse Code","status":"error","error":"`+unknownFieldMuseStderr+`","metrics":[],"sections":[]}`)
	sentinel.Timestamp = base.Add(30 * time.Second)
	if edges := tickSnaps(t, tr, prober, sentinel); len(edges) != 0 {
		t.Fatalf("the parsed failure entry recorded an edge: %+v", edges)
	}
	edges := tickSnaps(t, tr, prober, realReading("metamuse-coder", base.Add(60*time.Second), 2, 300))
	if len(edges) != 0 {
		t.Fatalf("2 -> failed tick -> 2 must record no edge, got %+v", edges)
	}
}

// Parse side: the legacy single-vendor text format has no entries, so its own
// text decides whether there is a reading. Non-glyph text with no percent and
// no monetary reading is a no-reading; before this guard it returned a snapshot
// with used_percent 0 whose raw_text was not the glyph, so the ingest guard
// never saw it.
func TestParseAIUsageBarSingleVendorNoSignalMarksProbeFailure(t *testing.T) {
	const tooltip = "ai-usagebar config error"
	snap, err := parseAIUsageBarOutput([]byte(`{"text":"No quota data","tooltip":"`+tooltip+`"}`), "openai-codex", "openai", nil)
	if err != nil {
		t.Fatalf("a no-reading text must parse as a sentinel, not an error: %v", err)
	}
	if !IsProbeFailureSnapshot(snap) {
		t.Fatalf("raw_text = %q, want the probe-failure glyph", snap.RawText)
	}
	if snap.RawTooltip != tooltip {
		t.Errorf("raw_tooltip = %q, want the tooltip kept (%q)", snap.RawTooltip, tooltip)
	}
}

// The live deepseek shape: a dollar balance with no percentage IS a reading, so
// the no-reading guard must not mark it.
func TestParseAIUsageBarSingleVendorBalanceIsNotProbeFailure(t *testing.T) {
	snap, err := parseAIUsageBarOutput([]byte(`{"text":"<span foreground='#e5c07b'>$17.46</span>","tooltip":""}`), "deepseek", "deepseek", nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if IsProbeFailureSnapshot(snap) {
		t.Fatalf("a balance reading must not be a sentinel, got raw_text %q", snap.RawText)
	}
	if snap.BalanceUSD == nil || *snap.BalanceUSD != 17.46 {
		t.Errorf("balance = %v, want 17.46", snap.BalanceUSD)
	}
}

// The live openai-codex shape: a percentage with no monetary reading IS a
// reading, so the no-reading guard must not mark it.
func TestParseAIUsageBarSingleVendorPercentIsNotProbeFailure(t *testing.T) {
	snap, err := parseAIUsageBarOutput([]byte(`{"text":"100% · 2d 20h ⏸","tooltip":""}`), "openai-codex", "openai", nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if IsProbeFailureSnapshot(snap) {
		t.Fatalf("a percent reading must not be a sentinel, got raw_text %q", snap.RawText)
	}
	if snap.UsedPercent != 100 {
		t.Errorf("used_percent = %v, want 100", snap.UsedPercent)
	}
}

// A sentinel persisted in quota_state.json before the producer fix (live:
// anthropic-claude's glyph row) must not seed the comparison base, or the first
// real reading after deploy writes one more fabricated 0->X edge.
func TestPersistedProbeFailureSentinelSeedsNoComparisonBase(t *testing.T) {
	base := time.Date(2026, 10, 17, 22, 58, 9, 0, time.UTC)
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	state := `{"last_snapshots":{` +
		`"anthropic-claude":{"plan":"anthropic-claude","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"source":"ai-usagebar","raw_text":"` + probeWarningGlyph + `"}` +
		`},"last_edge_times":{},"updated":"` + base.Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(dbDir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	prober := &scriptProber{}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetPollInterval(30 * time.Second)

	if edges := tickSnaps(t, tr, prober, realReading("anthropic-claude", base.Add(time.Minute), 55, 300)); len(edges) != 0 {
		t.Fatalf("a persisted sentinel must not seed the comparison base, got %d edge(s): %.0f->%.0f", len(edges), edges[0].FromPercent, edges[0].ToPercent)
	}
	mustNoEdges(t, tr, "anthropic-claude", "a first real reading after a persisted sentinel")
}

// The control: a persisted REAL reading still seeds the comparison base, so the
// sentinel drop cannot silently discard legitimate state.
func TestPersistedRealReadingStillSeedsComparisonBase(t *testing.T) {
	base := time.Date(2026, 10, 17, 22, 58, 9, 0, time.UTC)
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":40,"window_minutes":10080,"source":"ai-usagebar"}` +
		`},"last_edge_times":{},"updated":"` + base.Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(dbDir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	prober := &scriptProber{}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetPollInterval(30 * time.Second)

	edges := tickSnaps(t, tr, prober, realReading("openai-codex", base.Add(time.Minute), 41, 10080))
	if len(edges) != 1 {
		t.Fatalf("a persisted real reading must seed the base, got %d edge(s): %+v", len(edges), edges)
	}
	if e := edges[0]; e.FromPercent != 40 || e.ToPercent != 41 {
		t.Errorf("edge = %.0f->%.0f, want the seeded 40->41", e.FromPercent, e.ToPercent)
	}
}

// lastTickSummaryRow returns the newest tick_summary debug record as a map.
func lastTickSummaryRow(t *testing.T, tr *Tracker) map[string]any {
	t.Helper()
	var last map[string]any
	for _, row := range readDebugRecords(t, tr) {
		if kind, _ := row["kind"].(string); kind == ProbeDebugKindTickSummary {
			last = row
		}
	}
	if last == nil {
		t.Fatalf("no %s record in the probe debug log", ProbeDebugKindTickSummary)
	}
	return last
}

// jsonInt reads a numeric debug-log field; an omitted field is 0.
func jsonInt(row map[string]any, key string) int {
	if v, ok := row[key].(float64); ok {
		return int(v)
	}
	return 0
}

// A tick whose every probe returned a no-reading sentinel measured nothing, so
// its summary must not claim Success: the summary's own contract says a tick
// that produced no evidence is not a success. Before this, a sentinel counted as
// a successful plan and the summary said success: true.
func TestTickSummaryDoesNotCountSentinelsAsSuccess(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 44, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	var snaps []*QuotaSnapshot
	for id := range DefaultPlans() {
		snaps = append(snaps, sentinelReading(id, base))
	}
	tickSnaps(t, tr, prober, snaps...)

	row := lastTickSummaryRow(t, tr)
	if success, _ := row["success"].(bool); success {
		t.Fatalf("a tick whose every plan returned a sentinel must not report success: %v", row)
	}
	if got := jsonInt(row, "plans_succeeded"); got != 0 {
		t.Errorf("plans_succeeded = %d, want 0: a sentinel carries no reading", got)
	}
	// The plan is still named per plan, so the totals' third bucket drops
	// nothing silently.
	named := false
	outcomes, _ := row["plan_outcomes"].([]any)
	for _, o := range outcomes {
		if om, ok := o.(map[string]any); ok && om["decision"] == EdgeDecisionProbeMiss {
			named = true
		}
	}
	if !named {
		t.Errorf("the sentinel plans must still be named per plan as %s: %v", EdgeDecisionProbeMiss, outcomes)
	}
}

// The control: one real reading is evidence, so the same tick reports success
// and counts exactly that plan.
func TestTickSummaryCountsRealReadingAsSuccess(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 44, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	var snaps []*QuotaSnapshot
	for id := range DefaultPlans() {
		if id == "openai-codex" {
			snaps = append(snaps, realReading(id, base, 40, 300))
			continue
		}
		snaps = append(snaps, sentinelReading(id, base))
	}
	tickSnaps(t, tr, prober, snaps...)

	row := lastTickSummaryRow(t, tr)
	if success, _ := row["success"].(bool); !success {
		t.Fatalf("a tick with one real reading must report success: %v", row)
	}
	if got := jsonInt(row, "plans_succeeded"); got != 1 {
		t.Errorf("plans_succeeded = %d, want 1 (the one real reading)", got)
	}
}

// TickSummary.Total is the tick's own plan total, so it counts the plans that
// returned a no-reading sentinel. Before this, Total was succeeded+failed while
// the same tick's plans_total included the sentinel bucket, and the start-up
// line printed "1 of 1 plan probe(s) failed" for a tick that probed six.
func TestTickSummaryTotalAgreesWithPlansTotal(t *testing.T) {
	base := time.Date(2026, 10, 16, 1, 51, 44, 0, time.UTC)

	cases := []struct {
		name      string
		realPlan  string // empty means every plan is a sentinel
		succeeded int
	}{
		{name: "all sentinel", succeeded: 0},
		{name: "mixed", realPlan: "openai-codex", succeeded: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			prober := &scriptProber{}
			tr := newGapTestTracker(t, prober)
			tr.SetPollInterval(30 * time.Second)

			var snaps []*QuotaSnapshot
			for id := range DefaultPlans() {
				if id == c.realPlan {
					snaps = append(snaps, realReading(id, base, 40, 300))
					continue
				}
				snaps = append(snaps, sentinelReading(id, base))
			}
			tickSnaps(t, tr, prober, snaps...)

			sum := tr.LastTickSummary()
			row := lastTickSummaryRow(t, tr)
			if sum.Succeeded != c.succeeded || sum.Failed != 0 {
				t.Fatalf("summary = %+v, want %d succeeded and 0 failed", sum, c.succeeded)
			}
			if sum.Total != len(snaps) {
				t.Errorf("Total = %d, want %d (every plan the tick ingested, sentinels included)", sum.Total, len(snaps))
			}
			if plansTotal := jsonInt(row, "plans_total"); sum.Total != plansTotal {
				t.Errorf("Total = %d but the same tick's plans_total = %d", sum.Total, plansTotal)
			}
		})
	}
}
