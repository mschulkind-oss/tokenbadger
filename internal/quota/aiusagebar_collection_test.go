package quota

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// setAIUsageBarConfig points the process at a fresh ai-usagebar config.toml so
// a collection test can declare exactly which vendors are enabled, and resets
// the resolver cache so the new file is read immediately. It returns the config
// path so a test can assert a read surface names the file that excluded a plan.
// The cleanup reset keeps the cached config from leaking into the next test in
// the package.
func setAIUsageBarConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write ai-usagebar config: %v", err)
	}
	t.Setenv("AI_USAGEBAR_CONFIG", path)
	ResetAIUsageBarConfigCacheForTest()
	t.Cleanup(ResetAIUsageBarConfigCacheForTest)
	return path
}

// recordingProber answers every plan and remembers which plans the tracker
// polled, so a test can prove a plan was never probed.
type recordingProber struct {
	mu     sync.Mutex
	probed []string
}

func (p *recordingProber) Probe(_ context.Context, plan *Plan) (*QuotaSnapshot, error) {
	p.mu.Lock()
	p.probed = append(p.probed, plan.ID)
	p.mu.Unlock()
	return &QuotaSnapshot{Plan: plan.ID, Timestamp: time.Now().UTC(), UsedPercent: 5, WindowMinutes: 300, Source: "test"}, nil
}

func (p *recordingProber) probedIDs() map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]bool, len(p.probed))
	for _, id := range p.probed {
		out[id] = true
	}
	return out
}

// telemetryPlans returns the canonical plan ids that received a telemetry row.
func telemetryPlans(t *testing.T, tr *Tracker) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(tr.TelemetryLogPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read telemetry: %v", err)
	}
	set := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var snap QuotaSnapshot
		if err := json.Unmarshal([]byte(line), &snap); err != nil {
			t.Fatalf("telemetry row is not valid JSON: %v", err)
		}
		set[NormalizePlanID(snap.Plan)] = true
	}
	return set
}

func assertPlanNotCollected(t *testing.T, tr *Tracker, prober *recordingProber, plan string) {
	t.Helper()
	if prober.probedIDs()[plan] {
		t.Errorf("%s must not be probed when ai-usagebar does not enable it", plan)
	}
	if _, ok := tr.CurrentSnapshots()[plan]; ok {
		t.Errorf("%s must not be recorded in state when ai-usagebar does not enable it", plan)
	}
	if telemetryPlans(t, tr)[plan] {
		t.Errorf("%s must not get a telemetry row when ai-usagebar does not enable it", plan)
	}
	gaps, err := readGapsFile(tr.GapsLogPath(), 0, "")
	if err != nil {
		t.Fatalf("read gaps: %v", err)
	}
	for _, g := range gaps {
		if NormalizePlanID(g.Plan) == plan {
			t.Errorf("an uncollected plan must not leave a gap marker: %+v", g)
		}
	}
}

// A vendor absent from ai-usagebar's vendor map is not collectable: the tick
// must not probe it, must not record it, and must not leave a skip marker.
func TestTickSkipsPlanVendorAbsentFromAIUsageBar(t *testing.T) {
	prober := &recordingProber{}
	tr, _ := debugTestTracker(t, prober)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	assertPlanNotCollected(t, tr, prober, "anthropic-claude")
	if !prober.probedIDs()["openai-codex"] {
		t.Errorf("openai-codex is enabled in ai-usagebar and must still be polled: %v", prober.probedIDs())
	}
}

// A vendor section present but disabled behaves the same as an absent vendor.
func TestTickSkipsPlanSectionDisabledInAIUsageBar(t *testing.T) {
	prober := &recordingProber{}
	tr, _ := debugTestTracker(t, prober)
	setAIUsageBarConfig(t, "[anthropic]\nenabled = false\n"+
		"[openai]\nenabled = true\n"+
		"[antigravity]\nenabled = true\n"+
		"[openrouter]\nenabled = true\n"+
		"[muse-code]\nenabled = true\n"+
		"[deepseek]\nenabled = true\n")

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	assertPlanNotCollected(t, tr, prober, "anthropic-claude")
	if !prober.probedIDs()["openai-codex"] {
		t.Errorf("enabled plans must still be polled: %v", prober.probedIDs())
	}
}

// A vendor that IS enabled keeps collecting exactly as before.
func TestTickCollectsPlanEnabledInAIUsageBar(t *testing.T) {
	prober := &recordingProber{}
	tr, _ := debugTestTracker(t, prober)
	setAIUsageBarConfig(t, "[anthropic]\nenabled = true\n")

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	if !prober.probedIDs()["anthropic-claude"] {
		t.Errorf("anthropic-claude is enabled in ai-usagebar and must be polled: %v", prober.probedIDs())
	}
	snap, ok := tr.CurrentSnapshots()["anthropic-claude"]
	if !ok || snap == nil {
		t.Fatalf("anthropic-claude must be recorded when enabled, got %+v", tr.CurrentSnapshots())
	}
	if snap.UsedPercent != 5 {
		t.Errorf("anthropic-claude used_percent = %v, want the probed 5", snap.UsedPercent)
	}
	if !telemetryPlans(t, tr)["anthropic-claude"] {
		t.Errorf("anthropic-claude must get a telemetry row when enabled")
	}
}

// An unreadable config must NOT disable collection: the previous (collect-all)
// behavior is the fail-safe, so a bad read never silently drops every vendor.
func TestTickCollectsEveryPlanWhenAIUsageBarConfigUnreadable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs /proc/self/mem to simulate an unreadable config")
	}
	t.Setenv("AI_USAGEBAR_CONFIG", "/proc/self/mem")
	ResetAIUsageBarConfigCacheForTest()
	t.Cleanup(ResetAIUsageBarConfigCacheForTest)
	if _, err := LoadAIUsageBarConfig(); err == nil {
		t.Skip("this environment cannot make the ai-usagebar config unreadable")
	}

	prober := &recordingProber{}
	tr, _ := debugTestTracker(t, prober)

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	if !prober.probedIDs()["anthropic-claude"] {
		t.Errorf("an unreadable config must not disable collection: %v", prober.probedIDs())
	}
}

// A readable config with no vendor sections is likewise fail-safe.
func TestTickCollectsEveryPlanWhenAIUsageBarConfigHasNoVendors(t *testing.T) {
	prober := &recordingProber{}
	tr, _ := debugTestTracker(t, prober)
	setAIUsageBarConfig(t, "")

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}

	if !prober.probedIDs()["anthropic-claude"] {
		t.Errorf("a config with no vendors must not disable collection: %v", prober.probedIDs())
	}
}

// writeAnthropicHealthFixture is a durable dir whose only failing plan is
// anthropic-claude (fresh sentinel + a recent tick_skip marker), with
// openai-codex fresh so ticks are visibly proceeding.
func writeAnthropicHealthFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	now := time.Now().UTC()
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	recent := now.Add(-2 * time.Minute).Format(time.RFC3339)
	state := `{"last_snapshots":{` +
		`"openai-codex":{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"source":"t"},` +
		`"anthropic-claude":{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` +
		`},"last_edge_times":{},"updated":"` + fresh + `"}`
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	// openai-codex is fresh in state, so it must be fresh in telemetry too: the
	// daemon appends a row for every reading, and health recency reads the log.
	tel := `{"plan":"openai-codex","timestamp":"` + fresh + `","used_percent":2,"source":"t"}` + "\n" +
		`{"plan":"anthropic-claude","timestamp":"` + fresh + `","used_percent":0,"source":"ai-usagebar","raw_text":"\u26a0"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_telemetry.jsonl"), []byte(tel), 0o644); err != nil {
		t.Fatal(err)
	}
	gaps := `{"kind":"tick_skip","plan":"anthropic-claude","reason":"credentials error","timestamp":"` + recent + `","build_version":"test"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "quota_gaps.jsonl"), []byte(gaps), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// Health is not evaluated for a plan ai-usagebar does not enable: the read side
// must neither report it failing nor count it at all.
func TestPlanHealthForDirOmitsPlanNotEnabledInAIUsageBar(t *testing.T) {
	dir := writeAnthropicHealthFixture(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	health := PlanHealthForDir(dir, time.Now().UTC())

	for _, h := range health {
		if h.Plan == "anthropic-claude" {
			t.Errorf("anthropic-claude must not be health-evaluated when ai-usagebar disables it: %+v", h)
		}
	}
	found := false
	for _, h := range health {
		if h.Plan == "openai-codex" {
			found = true
		}
	}
	if !found {
		t.Errorf("openai-codex is enabled and must still be evaluated: %+v", health)
	}
}

// Control: the same fixture's failing plan is still reported when its vendor is
// enabled, so the exclusion cannot silently swallow real failures.
func TestPlanHealthForDirKeepsFailingPlanEnabledInAIUsageBar(t *testing.T) {
	dir := writeAnthropicHealthFixture(t)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n[anthropic]\nenabled = true\n")

	health := PlanHealthForDir(dir, time.Now().UTC())

	var got *PlanHealth
	for i := range health {
		if health[i].Plan == "anthropic-claude" {
			got = &health[i]
		}
	}
	if got == nil {
		t.Fatalf("anthropic-claude is enabled and must be evaluated: %+v", health)
	}
	if got.Status != PlanHealthFailing {
		t.Errorf("anthropic-claude status = %q, want failing", got.Status)
	}
}

// FilterCollectablePlans is the single resolution point: an absent vendor and a
// disabled section both drop the plan, while a nil (unreadable) or vendor-less
// config leaves every plan collectable.
func TestFilterCollectablePlansVendorGatingAndFailSafe(t *testing.T) {
	plans := []*Plan{
		{ID: "anthropic-claude", Vendor: "anthropic", Enabled: true},
		{ID: "openai-codex", Vendor: "openai", Enabled: true},
	}

	if got := FilterCollectablePlans(plans, nil); len(got) != len(plans) {
		t.Errorf("nil config (unreadable) must keep every plan, got %+v", got)
	}
	if got := FilterCollectablePlans(plans, &AIUsageBarConfig{}); len(got) != len(plans) {
		t.Errorf("vendor-less config must keep every plan, got %+v", got)
	}

	absent := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"openai": {Vendor: "openai", Enabled: true},
	}}
	if got := FilterCollectablePlans(plans, absent); len(got) != 1 || got[0].ID != "openai-codex" {
		t.Errorf("a vendor absent from the config must drop the plan, got %+v", got)
	}

	disabled := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"openai":    {Vendor: "openai", Enabled: true},
		"anthropic": {Vendor: "anthropic", Enabled: false},
	}}
	if got := FilterCollectablePlans(plans, disabled); len(got) != 1 || got[0].ID != "openai-codex" {
		t.Errorf("a disabled section must drop the plan, got %+v", got)
	}
}

// The registry's active list is the gated, collectable set: a vendor removed
// from ai-usagebar is not presented as an active plan.
func TestRegistryCollectablePlansExcludesVendorAbsentFromAIUsageBar(t *testing.T) {
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	got := map[string]bool{}
	for _, p := range reg.CollectablePlans() {
		got[p.ID] = true
	}
	if got["anthropic-claude"] {
		t.Errorf("anthropic-claude must not be an active/collectable plan when ai-usagebar omits it: %v", got)
	}
	if !got["openai-codex"] {
		t.Errorf("openai-codex must stay collectable: %v", got)
	}
}

// FilterCollectablePlanIDs mirrors FilterCollectablePlans on the read side,
// including its fail-safes and the legacy muse alias.
func TestFilterCollectablePlanIDsVendorGatingAndFailSafe(t *testing.T) {
	ids := []string{"anthropic-claude", "openai-codex"}
	if got := FilterCollectablePlanIDs(ids, nil, nil); len(got) != 2 {
		t.Errorf("nil config must keep every id, got %+v", got)
	}
	cfg := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"openai": {Vendor: "openai", Enabled: true},
	}}
	if got := FilterCollectablePlanIDs(ids, cfg, nil); len(got) != 1 || got[0] != "openai-codex" {
		t.Errorf("ids with an absent vendor must be dropped, got %+v", got)
	}
	alias := &AIUsageBarConfig{Vendors: map[string]AIUsageBarVendorStatus{
		"muse": {Vendor: "muse", Enabled: true},
	}}
	if got := FilterCollectablePlanIDs([]string{"muse-code"}, alias, nil); len(got) != 1 {
		t.Errorf("the legacy muse alias must stay collectable, got %+v", got)
	}
}

// A bulk report (ProbeAll) can name a plan ai-usagebar does not enable. The
// tick must neither ingest nor record it, and the attempt record must name the
// drop: plans_found lists what the tool returned while plan_outcomes lists what
// the tick handled, and without the drop named they disagree silently. This is
// the bulk-path twin of the per-plan gate above; the recording prober used
// there implements only Probe, so it never exercises this branch.
func TestTickBulkReportSkipsPlanNotEnabledInAIUsageBar(t *testing.T) {
	now := time.Now().UTC()
	prober := &scriptProber{snaps: []*QuotaSnapshot{
		{Plan: "anthropic-claude", Timestamp: now, UsedPercent: 10, Source: "bulk"},
		{Plan: "openai-codex", Timestamp: now, UsedPercent: 20, WindowMinutes: 300, Source: "bulk"},
	}}
	tr, _ := debugTestTracker(t, prober)
	setAIUsageBarConfig(t, "[openai]\nenabled = true\n")

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
	if _, ok := tr.CurrentSnapshots()["anthropic-claude"]; ok {
		t.Errorf("an excluded bulk entry must not be recorded in state: %+v", tr.CurrentSnapshots())
	}
	tel := telemetryPlans(t, tr)
	if tel["anthropic-claude"] {
		t.Errorf("an excluded bulk entry must not get a telemetry row: %v", tel)
	}
	if !tel["openai-codex"] {
		t.Errorf("an enabled bulk entry must get a telemetry row: %v", tel)
	}

	// A moved percent on the second tick must produce an edge for the enabled
	// plan only, so the drop reaches the edges log too, not just telemetry.
	prober.snaps[1] = &QuotaSnapshot{Plan: "openai-codex", Timestamp: now.Add(time.Minute), UsedPercent: 25, WindowMinutes: 300, Source: "bulk"}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick 2: %v", err)
	}
	edges, err := tr.ReadEdges(0, "")
	if err != nil {
		t.Fatalf("ReadEdges: %v", err)
	}
	sawEnabledEdge := false
	for _, e := range edges {
		if NormalizePlanID(e.Plan) == "anthropic-claude" {
			t.Errorf("an excluded bulk entry must not get an edge: %+v", e)
		}
		if NormalizePlanID(e.Plan) == "openai-codex" {
			sawEnabledEdge = true
		}
	}
	if !sawEnabledEdge {
		t.Errorf("the enabled bulk entry must get an edge, got %+v", edges)
	}

	row := firstBulkDebugRow(t, tr)
	found, outcomes, excluded := bulkRecordPlanSets(t, row)
	for _, want := range []string{"anthropic-claude", "openai-codex"} {
		if !containsString(found, want) {
			t.Errorf("plans_found = %v, want %s", found, want)
		}
	}
	if !containsString(outcomes, "openai-codex") {
		t.Errorf("plan_outcomes = %v, want openai-codex", outcomes)
	}
	if containsString(outcomes, "anthropic-claude") {
		t.Errorf("plan_outcomes = %v, must not carry an entry the tick never ingested", outcomes)
	}
	if !containsString(excluded, "anthropic-claude") {
		t.Errorf("plans_excluded = %v, want the dropped anthropic-claude named", excluded)
	}
	// The accounting invariant the record must satisfy: every plan the bulk
	// report named was either ingested (an outcome row) or explicitly excluded.
	for _, plan := range found {
		if !containsString(outcomes, plan) && !containsString(excluded, plan) {
			t.Errorf("plans_found %v names %s with neither an outcome nor an exclusion entry", found, plan)
		}
	}
}

// firstBulkDebugRow returns the first bulk attempt record, failing when the
// tick wrote none.
func firstBulkDebugRow(t *testing.T, tr *Tracker) map[string]any {
	t.Helper()
	for _, row := range readDebugRecords(t, tr) {
		if row["kind"] == ProbeDebugKindBulk {
			return row
		}
	}
	t.Fatalf("no bulk probe debug row was written")
	return nil
}

// bulkRecordPlanSets reads a bulk record's plans_found, plan_outcomes plan ids,
// and plans_excluded.
func bulkRecordPlanSets(t *testing.T, row map[string]any) (found, outcomes, excluded []string) {
	t.Helper()
	found = append(found, jsonList(row["plans_found"])...)
	outs, _ := row["plan_outcomes"].([]any)
	for _, o := range outs {
		om, _ := o.(map[string]any)
		if p, _ := om["plan"].(string); p != "" {
			outcomes = append(outcomes, NormalizePlanID(p))
		}
	}
	for _, v := range jsonList(row["plans_excluded"]) {
		excluded = append(excluded, NormalizePlanID(v))
	}
	return found, outcomes, excluded
}

func jsonList(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, e := range raw {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func containsString(hay []string, needle string) bool {
	for _, v := range hay {
		if v == needle {
			return true
		}
	}
	return false
}
