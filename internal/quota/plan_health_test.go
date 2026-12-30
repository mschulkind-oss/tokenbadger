package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testHealthNow() time.Time {
	return time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)
}

func testSnap(plan string, age time.Duration, pct float64) *QuotaSnapshot {
	return &QuotaSnapshot{
		Plan:          plan,
		Timestamp:     testHealthNow().Add(-age),
		UsedPercent:   pct,
		WindowMinutes: 300,
		Source:        "test",
	}
}

func healthByPlan(h []PlanHealth) map[string]PlanHealth {
	m := map[string]PlanHealth{}
	for _, p := range h {
		m[p.Plan] = p
	}
	return m
}

// Fresh telemetry on every plan is ok, even with no markers at all.
func TestComputePlanHealthFreshOk(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex":   testSnap("openai-codex", 1*time.Minute, 2),
		"metamuse-coder": testSnap("metamuse-coder", 2*time.Minute, 10),
	}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, nil, nil, nil))
	if got["openai-codex"].Status != PlanHealthOK {
		t.Errorf("openai-codex = %q, want ok", got["openai-codex"].Status)
	}
	if got["metamuse-coder"].Status != PlanHealthOK {
		t.Errorf("metamuse-coder = %q, want ok", got["metamuse-coder"].Status)
	}
	if got["metamuse-coder"].LastTelemetryAt == nil {
		t.Error("expected last_telemetry_at to be set")
	}
	if got["metamuse-coder"].AgeSecs == nil {
		t.Error("expected age_secs to be set")
	}
}

// The last_telemetry_at / last_success_at split: a plan whose NEWEST telemetry
// row is a probe-failure sentinel (the ai-usagebar warning glyph) but whose
// earlier row was a real reading must keep the sentinel as last_telemetry_at
// (data recency) and expose the earlier real reading as last_success_at, and it
// stays failing while ticks proceed. A healthy plan's two instants coincide.
func TestComputePlanHealthLastSuccessExcludesSentinel(t *testing.T) {
	now := testHealthNow()
	goodAt := now.Add(-40 * time.Minute)
	sentinelAt := now.Add(-1 * time.Minute)
	latest := map[string]*QuotaSnapshot{
		"openai-codex": testSnap("openai-codex", 1*time.Minute, 2),
		"metamuse-coder": {
			Plan: "metamuse-coder", Timestamp: sentinelAt, UsedPercent: 0,
			RawText: "\u26a0", Source: "",
		},
	}
	lastSuccess := map[string]time.Time{"metamuse-coder": goodAt}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, lastSuccess, nil, nil))

	mm := got["metamuse-coder"]
	if mm.LastTelemetryAt == nil || !mm.LastTelemetryAt.Equal(sentinelAt) {
		t.Fatalf("last_telemetry_at = %v, want the newest (sentinel) row %v", mm.LastTelemetryAt, sentinelAt)
	}
	if mm.LastSuccessfulAt == nil || !mm.LastSuccessfulAt.Equal(goodAt) {
		t.Fatalf("last_success_at = %v, want the earlier good reading %v", mm.LastSuccessfulAt, goodAt)
	}
	if mm.SuccessAgeSecs == nil || *mm.SuccessAgeSecs != 40*60 {
		t.Errorf("success_age_secs = %v, want 2400", mm.SuccessAgeSecs)
	}
	if mm.Status != PlanHealthFailing {
		t.Errorf("status = %q, want failing (no successful reading for 40m while ticks proceed)", mm.Status)
	}

	oc := got["openai-codex"]
	if oc.LastTelemetryAt == nil || oc.LastSuccessfulAt == nil || !oc.LastTelemetryAt.Equal(*oc.LastSuccessfulAt) {
		t.Errorf("healthy plan last_telemetry_at (%v) and last_success_at (%v) must coincide", oc.LastTelemetryAt, oc.LastSuccessfulAt)
	}
}

// LastSuccessfulReadings scans telemetry once and keeps the newest real reading
// row per canonical plan (see IsQuotaReading): a newer failed tick or bare
// percent never masquerades as the last real reading, aliases merge onto the
// registered id, and a plan with only such rows has no successful reading at
// all.
func TestLastSuccessfulReadingsSkipsSentinels(t *testing.T) {
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	path := writeTelemetryFile(t, []string{
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":2,"window_minutes":300,"source":"ai-usagebar","plan_type":"Muse"}`,
		`{"plan":"metamuse-coder","timestamp":"` + base.Add(time.Minute).Format(time.RFC3339Nano) + `","used_percent":0,"source":"","raw_text":"\u26a0"}`,
		`{"plan":"muse-code","timestamp":"` + base.Add(5*time.Minute).Format(time.RFC3339Nano) + `","used_percent":9,"window_minutes":300,"source":"ai-usagebar","plan_type":"Muse"}`,
		`{"plan":"anthropic-claude","timestamp":"` + base.Add(3*time.Minute).Format(time.RFC3339Nano) + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}`,
	})
	got, err := LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got["metamuse-coder"].Equal(base.Add(5 * time.Minute)) {
		t.Errorf("metamuse-coder last success = %v, want %v (alias merged, sentinel skipped)", got["metamuse-coder"], base.Add(5*time.Minute))
	}
	if _, ok := got["muse-code"]; ok {
		t.Errorf("muse-code must merge into the registered id, got its own entry %v", got["muse-code"])
	}
	if _, ok := got["anthropic-claude"]; ok {
		t.Errorf("a plan with only sentinel rows has no successful reading, got %v", got["anthropic-claude"])
	}
}

// A plan whose newest row is a sentinel and that never had a real reading has
// no last_success_at (never a fabricated instant).
func TestComputePlanHealthSentinelOnlyHasNoLastSuccess(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex": testSnap("openai-codex", 1*time.Minute, 2),
		"metamuse-coder": {
			Plan: "metamuse-coder", Timestamp: now.Add(-1 * time.Minute), UsedPercent: 0,
			RawText: "\u26a0",
		},
	}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, nil, nil, nil))
	mm := got["metamuse-coder"]
	if mm.LastTelemetryAt == nil {
		t.Fatal("last_telemetry_at must still name the newest (sentinel) row")
	}
	if mm.LastSuccessfulAt != nil {
		t.Errorf("last_success_at = %v, want nil (never a real reading)", mm.LastSuccessfulAt)
	}
	if mm.Status != PlanHealthFailing {
		t.Errorf("status = %q, want failing", mm.Status)
	}
}

// The incident shape: ticks proceeding (another plan fresh) but this plan has
// tick_skip markers and no successful telemetry for >15m => FAILING, with the
// error text surfaced.
func TestComputePlanHealthFailingWithMarkers(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex": testSnap("openai-codex", 1*time.Minute, 2),
		// metamuse-coder: no successful telemetry at all.
	}
	gaps := []*CollectionGap{
		{Kind: GapKindTickSkip, Plan: "metamuse-coder", Reason: "exit status 2: unknown field 'muse'", Timestamp: now.Add(-2 * time.Minute)},
	}
	debug := []*ProbeDebugRecord{
		{Timestamp: now.Add(-2 * time.Minute), Kind: ProbeDebugKindBulk, Success: false, Error: "exit status 2: unknown field 'muse'"},
	}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, nil, gaps, debug))
	if got["metamuse-coder"].Status != PlanHealthFailing {
		t.Errorf("metamuse-coder = %q, want failing", got["metamuse-coder"].Status)
	}
	if got["metamuse-coder"].LastError == "" {
		t.Error("expected last_error to name the probe failure")
	}
	if got["openai-codex"].Status != PlanHealthOK {
		t.Errorf("openai-codex = %q, want ok", got["openai-codex"].Status)
	}
}

// Stale telemetry with no failure markers while ticks proceed is still
// failing (silent hole); with no fresh telemetry anywhere it is stale, not
// failing, so a fully-stopped daemon does not misreport per-plan breakage.
func TestComputePlanHealthStaleNoMarkers(t *testing.T) {
	now := testHealthNow()
	t.Run("daemon stopped everywhere is stale", func(t *testing.T) {
		latest := map[string]*QuotaSnapshot{
			"openai-codex": testSnap("openai-codex", 60*time.Minute, 2),
		}
		got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex"}, latest, nil, nil, nil))
		if got["openai-codex"].Status != PlanHealthStale {
			t.Errorf("got %q, want stale", got["openai-codex"].Status)
		}
	})
	t.Run("silent hole while ticks proceed is failing", func(t *testing.T) {
		latest := map[string]*QuotaSnapshot{
			"openai-codex":   testSnap("openai-codex", 1*time.Minute, 2),
			"metamuse-coder": testSnap("metamuse-coder", 60*time.Minute, 10),
		}
		got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, nil, nil, nil))
		if got["metamuse-coder"].Status != PlanHealthFailing {
			t.Errorf("got %q, want failing", got["metamuse-coder"].Status)
		}
	})
}

func TestWindowLabelFor(t *testing.T) {
	if got := WindowLabelFor(300, ""); got != "5h" {
		t.Errorf("300m = %q, want 5h", got)
	}
	if got := WindowLabelFor(10080, ""); got != "Weekly" {
		t.Errorf("10080m = %q, want Weekly", got)
	}
	if got := WindowLabelFor(300, "Session"); got != "Session" {
		t.Errorf("source label must win, got %q", got)
	}
	if got := WindowLabelFor(0, ""); got == "" || got == "0m" {
		t.Errorf("0/unknown minutes must be labeled honestly, got %q", got)
	}
}

func writeTelemetryFile(t *testing.T, rows []string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")
	data := ""
	for _, r := range rows {
		data += r + "\n"
	}
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

// Two-window fixture: both windows must appear with their own percent series.
func TestWindowSeriesTwoWindows(t *testing.T) {
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	path := writeTelemetryFile(t, []string{
		`{"plan":"openai-codex","timestamp":"` + base.Format(time.RFC3339) + `","used_percent":2,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":2,"window_minutes":300},{"label":"Weekly","used_percent":4,"window_minutes":10080}]}`,
		`{"plan":"openai-codex","timestamp":"` + base.Add(time.Hour).Format(time.RFC3339) + `","used_percent":3,"window_minutes":300,"source":"t","windows":[{"label":"Session","used_percent":3,"window_minutes":300},{"label":"Weekly","used_percent":5,"window_minutes":10080}]}`,
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339) + `","used_percent":9,"window_minutes":300,"source":"t"}`,
	})
	series, err := WindowSeriesForPlan(path, "openai-codex", time.Time{}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 2 {
		t.Fatalf("expected 2 window series, got %d: %+v", len(series), series)
	}
	byWin := map[int]PlanWindowSeries{}
	for _, s := range series {
		byWin[s.WindowMinutes] = s
	}
	sess, ok := byWin[300]
	if !ok || len(sess.Points) != 2 || sess.Points[1].UsedPercent != 3 {
		t.Errorf("bad Session series: %+v", sess)
	}
	wk, ok := byWin[10080]
	if !ok || len(wk.Points) != 2 || wk.Points[1].UsedPercent != 5 {
		t.Errorf("bad Weekly series: %+v", wk)
	}
	if wk.Label == "" {
		t.Error("series label must be set")
	}
	if sess.SingleWindow {
		t.Error("two-window plan must not be marked single-window")
	}
}

// Metamuse-style fixture: rows carry no windows[] (the source reports one
// window). The API must say so explicitly, keeping the headline window_minutes.
func TestWindowSeriesSingleWindowExplicit(t *testing.T) {
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	path := writeTelemetryFile(t, []string{
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339) + `","used_percent":9,"window_minutes":300,"source":"t"}`,
		`{"plan":"metamuse-coder","timestamp":"` + base.Add(time.Hour).Format(time.RFC3339) + `","used_percent":11,"window_minutes":300,"source":"t"}`,
	})
	series, err := WindowSeriesForPlan(path, "metamuse-coder", time.Time{}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 {
		t.Fatalf("expected explicit single window series, got %+v", series)
	}
	s := series[0]
	if !s.SingleWindow {
		t.Error("metamuse-style rows must be marked as source-reported single window")
	}
	if s.WindowMinutes != 300 {
		t.Errorf("window_minutes = %d, want 300 from headline", s.WindowMinutes)
	}
	if len(s.Points) != 2 || s.Points[1].UsedPercent != 11 {
		t.Errorf("bad points: %+v", s.Points)
	}
}

// Stride sampling plus the unconditional newest-append must never exceed
// maxPoints: 11 points with maxPoints 4 strides by 3 (0,3,6,9) and then
// appends the newest (10), yielding 5 without the strict bound. The fix
// drops the second-to-last point when over, always keeping the newest.
func TestWindowSeriesDownsampleStrictBound(t *testing.T) {
	base := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)
	var rows []string
	for i := 0; i < 11; i++ {
		rows = append(rows, `{"plan":"p","timestamp":"`+base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339)+`","used_percent":`+fmt.Sprintf("%d", i)+`,"window_minutes":300,"source":"t"}`)
	}
	path := writeTelemetryFile(t, rows)
	series, err := WindowSeriesForPlan(path, "p", time.Time{}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 {
		t.Fatalf("expected 1 series, got %+v", series)
	}
	if len(series[0].Points) > 4 {
		t.Errorf("expected at most 4 points, got %d", len(series[0].Points))
	}
	last := series[0].Points[len(series[0].Points)-1]
	if last.UsedPercent != 10 {
		t.Errorf("downsample must always keep the newest point, got %+v", last)
	}
}

// Downsampling must bound points: stride rule keeps every Nth plus the last.
func TestWindowSeriesDownsamples(t *testing.T) {
	base := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)
	var rows []string
	for i := 0; i < 10; i++ {
		rows = append(rows, `{"plan":"p","timestamp":"`+base.Add(time.Duration(i)*time.Minute).Format(time.RFC3339)+`","used_percent":`+itoa(i)+`,"window_minutes":300,"source":"t"}`)
	}
	path := writeTelemetryFile(t, rows)
	series, err := WindowSeriesForPlan(path, "p", time.Time{}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 {
		t.Fatalf("expected 1 series, got %+v", series)
	}
	if len(series[0].Points) > 4 {
		t.Errorf("expected at most 4 points, got %d", len(series[0].Points))
	}
	last := series[0].Points[len(series[0].Points)-1]
	if last.UsedPercent != 9 {
		t.Errorf("downsample must always keep the last point, got %+v", last)
	}
}

func itoa(i int) string {
	return string(rune('0' + i))
}

// ITEM 76: the producer fix keeps a sentinel row out of TrackerState
// LastSnapshots (which holds the last REAL reading and is the edge comparison
// base), so health recency must come from the telemetry record. A run of
// sentinel rows longer than the 15m freshness window - the daemon IS ticking,
// every probe returns the warning glyph - must stay FAILING ("fix the probe
// source"), never STALE ("restart the daemon"). Reading recency from
// LastSnapshots would report stale here, because the last real reading is 20m
// old; this test pins the difference.
func TestPlanHealthReportAllSentinelRunStaysFailing(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	realAt := now.Add(-20 * time.Minute)
	lastSentinel := now.Add(-30 * time.Second)
	plans := []string{"openai-codex", "anthropic-claude"}

	var tel []string
	var stateParts []string
	for _, plan := range plans {
		tel = append(tel, fmt.Sprintf(`{"plan":%q,"timestamp":%q,"used_percent":40,"window_minutes":300,"source":"t"}`,
			plan, realAt.Format(time.RFC3339Nano)))
		stateParts = append(stateParts, fmt.Sprintf(`%q:{"plan":%q,"timestamp":%q,"used_percent":40,"window_minutes":300,"source":"t"}`,
			plan, plan, realAt.Format(time.RFC3339Nano)))
	}
	for ts := realAt.Add(30 * time.Second); !ts.After(lastSentinel); ts = ts.Add(30 * time.Second) {
		for _, plan := range plans {
			tel = append(tel, fmt.Sprintf(`{"plan":%q,"timestamp":%q,"used_percent":0,"source":"","raw_text":%q}`,
				plan, ts.Format(time.RFC3339Nano), probeWarningGlyph))
		}
	}
	state := `{"last_snapshots":{` + strings.Join(stateParts, ",") +
		`},"last_edge_times":{},"updated":"` + lastSentinel.Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(strings.Join(tel, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	report := PlanHealthReportForDir(dir, now)
	got := healthByPlan(report.Health)
	for _, plan := range plans {
		h, ok := got[plan]
		if !ok {
			t.Fatalf("%s missing from health: %+v", plan, report.Health)
		}
		if h.Status != PlanHealthFailing {
			t.Fatalf("%s status = %q, want failing (a fresh sentinel run proves ticks proceed; last real reading is 20m old)", plan, h.Status)
		}
		if h.LastTelemetryAt == nil || !h.LastTelemetryAt.Equal(lastSentinel) {
			t.Errorf("%s last_telemetry_at = %v, want the newest sentinel row %v", plan, h.LastTelemetryAt, lastSentinel)
		}
		if h.LastSuccessfulAt == nil || !h.LastSuccessfulAt.Equal(realAt) {
			t.Errorf("%s last_success_at = %v, want the last real reading %v", plan, h.LastSuccessfulAt, realAt)
		}
	}
}

// A plan with no telemetry row at all has UNKNOWN recency: nil, not zero, not
// now, and not the last real reading's instant from elsewhere.
func TestPlanHealthReportAbsentRowLeavesRecencyUnknown(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	gap := fmt.Sprintf(`{"kind":"tick_skip","plan":"openai-codex","reason":"exit status 2","timestamp":%q,"build_version":"test"}`+"\n",
		now.Add(-time.Minute).Format(time.RFC3339Nano))
	if err := os.WriteFile(filepath.Join(dir, "quota_gaps.jsonl"), []byte(gap), 0o644); err != nil {
		t.Fatal(err)
	}

	got := healthByPlan(PlanHealthReportForDir(dir, now).Health)
	h, ok := got["openai-codex"]
	if !ok {
		t.Fatal("openai-codex must be evaluated from its gap marker")
	}
	if h.LastTelemetryAt != nil {
		t.Errorf("last_telemetry_at = %v, want nil (no telemetry row exists)", h.LastTelemetryAt)
	}
	if h.AgeSecs != nil {
		t.Errorf("age_secs = %v, want nil when recency is unknown", h.AgeSecs)
	}
}

// The tick summary's Success flips to false for a tick whose plans all returned
// no-reading sentinels. That must stay invisible to the marker scan: a
// tick_summary record names no plan (Plan and PlansMissing are empty), so it can
// never mark one plan failing, and healthy plans keep their status.
func TestComputePlanHealthIgnoresTickSummarySuccess(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex":   testSnap("openai-codex", 1*time.Minute, 2),
		"metamuse-coder": testSnap("metamuse-coder", 2*time.Minute, 10),
	}
	lastSuccess := map[string]time.Time{
		"openai-codex":   now.Add(-1 * time.Minute),
		"metamuse-coder": now.Add(-2 * time.Minute),
	}
	debug := []*ProbeDebugRecord{{
		Timestamp:  now.Add(-30 * time.Second),
		Kind:       ProbeDebugKindTickSummary,
		Success:    false,
		PlansTotal: 2,
	}}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex", "metamuse-coder"}, latest, lastSuccess, nil, debug))
	for _, plan := range []string{"openai-codex", "metamuse-coder"} {
		if got[plan].Status != PlanHealthOK {
			t.Errorf("%s = %q, want ok: an unsuccessful tick summary names no plan and must not fail one", plan, got[plan].Status)
		}
	}
}

func TestReadProbeDebugForHealthFiltersOldAndSkipsPayload(t *testing.T) {
	dir := t.TempDir()
	now := testHealthNow()
	since := now.Add(-PlanHealthFailAfter)
	hugePayload := strings.Repeat("x", 16*1024)
	debugPath := filepath.Join(dir, "quota_probe_debug.jsonl")
	lines := []string{
		fmt.Sprintf(`{"timestamp":%q,"kind":"attempt","plan":"claude","success":false,"error":"old fail","payload_full":%q}`, now.Add(-2*time.Hour).Format(time.RFC3339), hugePayload),
		fmt.Sprintf(`{"timestamp":%q,"kind":"attempt","plan":"deepseek","success":true,"payload_full":%q}`, now.Add(-2*time.Minute).Format(time.RFC3339), hugePayload),
		fmt.Sprintf(`{"timestamp":%q,"kind":"attempt","plan":"openai-codex","success":false,"error":"recent fail","payload_full":%q}`, now.Add(-2*time.Minute).Format(time.RFC3339), hugePayload),
	}
	if err := os.WriteFile(debugPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recent, seenPlans, hasAny := readProbeDebugForHealth(debugPath, since)
	if !hasAny {
		t.Fatal("expected hasAny=true")
	}
	if len(recent) != 1 || recent[0].Plan != "openai-codex" || recent[0].Error != "recent fail" {
		t.Fatalf("unexpected recent records: %+v", recent)
	}
	if recent[0].PayloadFull != "" {
		t.Fatalf("expected PayloadFull to be omitted, got %d bytes", len(recent[0].PayloadFull))
	}
	if len(seenPlans) != 3 {
		t.Fatalf("seenPlans = %v, want 3 plans", seenPlans)
	}
}

func TestHealthLogIncrementalCache(t *testing.T) {
	dir := t.TempDir()
	now := testHealthNow()
	since := now.Add(-PlanHealthFailAfter)
	cache := newHealthLogCache()

	debugPath := filepath.Join(dir, "quota_probe_debug.jsonl")
	gapsPath := filepath.Join(dir, "quota_gaps.jsonl")

	d1 := fmt.Sprintf(`{"timestamp":%q,"kind":"attempt","plan":"claude","success":true}`+"\n", now.Add(-2*time.Minute).Format(time.RFC3339))
	g1 := fmt.Sprintf(`{"kind":"tick_skip","plan":"claude","reason":"err1","timestamp":%q}`+"\n", now.Add(-2*time.Minute).Format(time.RFC3339))
	if err := os.WriteFile(debugPath, []byte(d1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gapsPath, []byte(g1), 0o644); err != nil {
		t.Fatal(err)
	}

	recentD, seenD, hasD := cache.readProbeDebug(debugPath, since)
	if !hasD || len(recentD) != 0 || len(seenD) != 1 || seenD[0] != "claude" {
		t.Fatalf("first readProbeDebug = (%v, %v, %v)", recentD, seenD, hasD)
	}
	recentG, seenG, hasG := cache.readGaps(gapsPath, since)
	if !hasG || len(recentG) != 1 || len(seenG) != 1 {
		t.Fatalf("first readGaps = (%v, %v, %v)", recentG, seenG, hasG)
	}

	// Second read on unchanged files must not rescan.
	_, _, _ = cache.readProbeDebug(debugPath, since)
	_, _, _ = cache.readGaps(gapsPath, since)
	cache.mu.Lock()
	if got := cache.debug[filepath.Clean(debugPath)].scanCount; got != 1 {
		cache.mu.Unlock()
		t.Fatalf("debug scanCount after unchanged read = %d, want 1", got)
	}
	if got := cache.gaps[filepath.Clean(gapsPath)].scanCount; got != 1 {
		cache.mu.Unlock()
		t.Fatalf("gaps scanCount after unchanged read = %d, want 1", got)
	}
	cache.mu.Unlock()

	// Append one failure/gap and verify incremental tail read picks it up.
	d2 := fmt.Sprintf(`{"timestamp":%q,"kind":"attempt","plan":"deepseek","success":false,"error":"boom"}`+"\n", now.Add(-time.Minute).Format(time.RFC3339))
	g2 := fmt.Sprintf(`{"kind":"tick_skip","plan":"deepseek","reason":"err2","timestamp":%q}`+"\n", now.Add(-time.Minute).Format(time.RFC3339))
	fD, err := os.OpenFile(debugPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fD.WriteString(d2)
	_ = fD.Close()
	fG, err := os.OpenFile(gapsPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fG.WriteString(g2)
	_ = fG.Close()

	recentD, seenD, _ = cache.readProbeDebug(debugPath, since)
	if len(recentD) != 1 || recentD[0].Plan != "deepseek" || len(seenD) != 2 {
		t.Fatalf("after append readProbeDebug = (%+v, %v)", recentD, seenD)
	}
	recentG, seenG, _ = cache.readGaps(gapsPath, since)
	if len(recentG) != 2 || len(seenG) != 2 {
		t.Fatalf("after append readGaps = (%d, %v)", len(recentG), seenG)
	}
}

func TestHealthLogCacheBoundsColdScanMemory(t *testing.T) {
	dir := t.TempDir()
	now := testHealthNow()
	since := now.Add(-PlanHealthFailAfter)
	cache := newHealthLogCache()

	debugPath := filepath.Join(dir, "quota_probe_debug.jsonl")
	gapsPath := filepath.Join(dir, "quota_gaps.jsonl")

	var dbuf, gbuf strings.Builder
	totalOld := 3 * healthRecentPruneThreshold
	for i := 0; i < totalOld; i++ {
		ts := now.Add(-14*24*time.Hour + time.Duration(i)*5*time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&dbuf, `{"timestamp":%q,"kind":"attempt","plan":"claude","success":false,"error":"old"}`+"\n", ts)
		fmt.Fprintf(&gbuf, `{"kind":"tick_skip","plan":"claude","reason":"old","timestamp":%q}`+"\n", ts)
	}
	for i := 0; i < 2; i++ {
		ts := now.Add(-time.Duration(2-i) * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&dbuf, `{"timestamp":%q,"kind":"attempt","plan":"claude","success":false,"error":"recent"}`+"\n", ts)
		fmt.Fprintf(&gbuf, `{"kind":"tick_skip","plan":"claude","reason":"recent","timestamp":%q}`+"\n", ts)
	}
	if err := os.WriteFile(debugPath, []byte(dbuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gapsPath, []byte(gbuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	recentD, _, _ := cache.readProbeDebug(debugPath, since)
	if len(recentD) != 2 {
		t.Fatalf("readProbeDebug recent len = %d, want 2", len(recentD))
	}
	recentG, _, _ := cache.readGaps(gapsPath, since)
	if len(recentG) != 2 {
		t.Fatalf("readGaps recent len = %d, want 2", len(recentG))
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()
	de := cache.debug[filepath.Clean(debugPath)]
	ge := cache.gaps[filepath.Clean(gapsPath)]
	if len(de.recent) >= totalOld || cap(de.recent) > 2*healthRecentPruneThreshold {
		t.Fatalf("debug cache not bounded: len=%d cap=%d", len(de.recent), cap(de.recent))
	}
	if len(ge.recent) >= totalOld || cap(ge.recent) > 2*healthRecentPruneThreshold {
		t.Fatalf("gaps cache not bounded: len=%d cap=%d", len(ge.recent), cap(ge.recent))
	}
}

func BenchmarkPlanHealthReportForDir(b *testing.B) {
	dir := b.TempDir()
	now := testHealthNow()
	debugPath := filepath.Join(dir, "quota_probe_debug.jsonl")
	telemPath := filepath.Join(dir, "quota_telemetry.jsonl")
	payload := strings.Repeat("p", 4096)
	var dbuf, tbuf strings.Builder
	for i := 0; i < 2000; i++ {
		ts := now.Add(-time.Duration(2000-i) * time.Minute).Format(time.RFC3339)
		fmt.Fprintf(&dbuf, `{"timestamp":%q,"kind":"attempt","plan":"claude","success":true,"payload_full":%q}`+"\n", ts, payload)
		fmt.Fprintf(&tbuf, `{"plan":"claude","timestamp":%q,"used_percent":10,"window_minutes":300}`+"\n", ts)
	}
	if err := os.WriteFile(debugPath, []byte(dbuf.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(telemPath, []byte(tbuf.String()), 0o644); err != nil {
		b.Fatal(err)
	}
	// Warm once so benchmark measures steady-state incremental reads.
	_ = PlanHealthReportForDir(dir, now)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = PlanHealthReportForDir(dir, now)
	}
}

func TestComputePlanHealthRecoversAfterTransientFailure(t *testing.T) {
	now := testHealthNow()
	latest := map[string]*QuotaSnapshot{
		"openai-codex": testSnap("openai-codex", 1*time.Minute, 12),
	}
	lastSuccess := map[string]time.Time{
		"openai-codex": now.Add(-1 * time.Minute),
	}
	gaps := []*CollectionGap{
		{
			Timestamp: now.Add(-5 * time.Minute),
			Plan:      "openai-codex",
			Kind:      "tick_skip",
			Reason:    "transient error",
		},
	}
	got := healthByPlan(ComputePlanHealth(now, []string{"openai-codex"}, latest, lastSuccess, gaps, nil))
	h := got["openai-codex"]
	if h.Status != PlanHealthOK {
		t.Fatalf("status = %q, want ok after newer successful reading", h.Status)
	}
	if h.LastError != "" {
		t.Fatalf("LastError = %q, want empty after recovery", h.LastError)
	}
}
