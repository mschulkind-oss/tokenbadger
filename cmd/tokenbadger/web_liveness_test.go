package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// fixedProber returns per-plan snapshots/errors with fixture timestamps,
// unlike quota.MockProber which rewrites Timestamp to the wall clock.
type fixedProber struct {
	snaps map[string]*quota.QuotaSnapshot
	errs  map[string]error
}

func (f *fixedProber) Probe(_ context.Context, plan *quota.Plan) (*quota.QuotaSnapshot, error) {
	if err, ok := f.errs[plan.ID]; ok {
		return nil, err
	}
	if s, ok := f.snaps[plan.ID]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, fmt.Errorf("no fixture snapshot for plan %s", plan.ID)
}

var livenessFixedNow = time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)

// livenessTestRegistry builds a registry rooted in a temp durable dir and
// neutralises host AI Usage Bar filtering (empty config => no vendors =>
// the builder's filter is inactive), so every registered plan is returned.
func livenessTestRegistry(t *testing.T, intervalSec ...int) (*quota.Registry, string) {
	t.Helper()
	// The AIUsageBar config cache is process-global: reset it so this
	// test's AI_USAGEBAR_CONFIG is what gets loaded, and so the empty
	// config resolved here cannot leak into (and mask failures in)
	// later tests in the same process.
	quota.ResetAIUsageBarConfigCacheForTest()
	t.Cleanup(quota.ResetAIUsageBarConfigCacheForTest)
	tmpDir := t.TempDir()
	emptyCfg := filepath.Join(tmpDir, "ai-usagebar-empty.toml")
	if err := os.WriteFile(emptyCfg, []byte(""), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AI_USAGEBAR_CONFIG", emptyCfg)
	cfgPath := filepath.Join(tmpDir, "config.json")
	cfgJSON := fmt.Sprintf(`{"durable_dir": %q}`, tmpDir)
	if len(intervalSec) > 0 && intervalSec[0] > 0 {
		cfgJSON = fmt.Sprintf(`{"durable_dir": %q, "interval_sec": %d}`, tmpDir, intervalSec[0])
	}
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := quota.NewRegistry(cfgPath)
	if err != nil {
		t.Fatalf("registry: %v", err)
	}
	return reg, tmpDir
}

func writeTrackerState(t *testing.T, dir string, snaps map[string]*quota.QuotaSnapshot) {
	t.Helper()
	st := quota.TrackerState{LastSnapshots: snaps, LastEdgeTimes: map[string]time.Time{}, Updated: livenessFixedNow}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), data, 0644); err != nil {
		t.Fatal(err)
	}
}

func planByID(t *testing.T, resp CurrentQuotaResponse, id string) PlanStatusView {
	t.Helper()
	for _, p := range resp.Plans {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("plan %q not in response (plans: %v)", id, resp.Plans)
	return PlanStatusView{}
}

// Fresh: durable state holds a snapshot within 3x the watch interval.
func TestQuotaLivenessFresh(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow.Add(-30 * time.Second), UsedPercent: 10, WindowMinutes: 300, Source: "fixture"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "openai-codex")
	lv := pv.Liveness
	if lv.Status != "fresh" || lv.ProberStatus != "cached" {
		t.Fatalf("liveness = %+v, want fresh/cached", lv)
	}
	if lv.LastSeen == nil || *lv.LastSeen != livenessFixedNow.Add(-30*time.Second).Format(time.RFC3339) {
		t.Fatalf("last_seen = %v, want fixture snapshot time", lv.LastSeen)
	}
	if lv.LastSeenAgeSeconds == nil || *lv.LastSeenAgeSeconds != 30 {
		t.Fatalf("age = %v, want 30", lv.LastSeenAgeSeconds)
	}
	if lv.StaleAfterSeconds != 90 {
		t.Fatalf("stale_after_seconds = %v, want default 90 (3x30s)", lv.StaleAfterSeconds)
	}
}

// Stale: tracker state holds a snapshot older than 3x the 30s watch interval
// (90s); last_seen comes from that snapshot.
func TestQuotaLivenessStaleFromCachedSnapshot(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	staleAt := livenessFixedNow.Add(-10 * time.Minute)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: staleAt, UsedPercent: 42, WindowMinutes: 10080, Source: "tracker-state"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "openai-codex")
	lv := pv.Liveness
	if lv.Status != "stale" {
		t.Fatalf("status = %q, want stale (liveness %+v)", lv.Status, lv)
	}
	if lv.ProberStatus != "cached" {
		t.Fatalf("prober = %q, want cached", lv.ProberStatus)
	}
	if lv.LastSeen == nil || *lv.LastSeen != staleAt.Format(time.RFC3339) {
		t.Fatalf("last_seen = %v, want %s", lv.LastSeen, staleAt.Format(time.RFC3339))
	}
	if lv.LastSeenAgeSeconds == nil || *lv.LastSeenAgeSeconds != 600 {
		t.Fatalf("age = %v, want 600", lv.LastSeenAgeSeconds)
	}
}

// Never-probed: no tracker snapshot exists. last_seen and age must be JSON
// null — never a fabricated 1970 epoch zero.
func TestQuotaLivenessNeverProbed(t *testing.T) {
	reg, _ := livenessTestRegistry(t)
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "openai-codex")
	lv := pv.Liveness
	if lv.Status != "never_probed" || lv.ProberStatus != "no_reading" {
		t.Fatalf("liveness = %+v, want never_probed/no_reading", lv)
	}
	if lv.LastSeen != nil || lv.LastSeenAgeSeconds != nil {
		t.Fatalf("never-probed must carry nulls, got last_seen=%v age=%v", lv.LastSeen, lv.LastSeenAgeSeconds)
	}
	raw, err := json.Marshal(pv)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	lvWire, ok := wire["liveness"].(map[string]any)
	if !ok {
		t.Fatalf("wire plan missing liveness object: %s", raw)
	}
	if v, present := lvWire["last_seen"]; !present || v != nil {
		t.Fatalf("wire last_seen = %v (present %v), want explicit null", v, present)
	}
	if s, _ := lvWire["last_seen"].(string); s == "1970-01-01T00:00:00Z" {
		t.Fatal("never-probed rendered as epoch zero")
	}
}

// Additive shape: two per-plan keys are additive, "liveness" and
// "used_percent_known" (the no-reading marker); every pre-existing field keeps
// its name and, for a fixture plan, its value.
func TestQuotaLivenessAdditiveShape(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow, UsedPercent: 18.5, WindowMinutes: 300, Source: "fixture"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "openai-codex")
	raw, err := json.Marshal(pv)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	legacy := []string{"id", "name", "vendor", "plan_type", "used_percent", "source", "pacing", "last_probe_duration_secs"}
	for _, k := range legacy {
		if _, ok := wire[k]; !ok {
			t.Errorf("legacy key %q missing from wire plan: %s", k, raw)
		}
	}
	additive := map[string]bool{"liveness": true, "used_percent_known": true}
	for k := range wire {
		if additive[k] {
			continue
		}
		found := false
		for _, lk := range legacy {
			if k == lk {
				found = true
			}
		}
		// omitempty legacy keys may appear; anything else is a shape change.
		if !found && k != "resets_in" && k != "resets_at" && k != "reset_credit" && k != "credit_balance_usd" && k != "error" {
			t.Errorf("unexpected non-legacy key %q in wire plan", k)
		}
	}
	if wire["id"] != "openai-codex" || wire["used_percent"] != 18.5 || wire["source"] != "fixture" {
		t.Errorf("legacy values changed: %s", raw)
	}
	if known, ok := wire["used_percent_known"]; !ok || known != true {
		t.Errorf("a real reading must carry used_percent_known:true, got %v (present %v): %s", known, ok, raw)
	}
}

// Registry-configured interval: a registry loaded with interval_sec=120
// derives stale_after=360s, so a 100s-old snapshot is still fresh.
func TestQuotaLivenessIntervalFromRegistry(t *testing.T) {
	reg, dir := livenessTestRegistry(t, 120)
	if got := reg.IntervalSec(); got != 120 {
		t.Fatalf("Registry.IntervalSec = %d, want 120", got)
	}
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow.Add(-100 * time.Second), UsedPercent: 10, WindowMinutes: 300, Source: "fixture"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	lv := planByID(t, resp, "openai-codex").Liveness
	if lv.StaleAfterSeconds != 360 {
		t.Fatalf("stale_after_seconds = %v, want 360 (3x120s)", lv.StaleAfterSeconds)
	}
	if lv.Status != "fresh" {
		t.Fatalf("status = %q, want fresh at 100s old under 360s threshold", lv.Status)
	}
	// Boundary: age == derived threshold is fresh, just past it is stale. The
	// snapshot carries a window identity so it is a reading, which is what the
	// threshold is judged on.
	snap := &quota.QuotaSnapshot{Plan: "openai-codex", Timestamp: livenessFixedNow.Add(-360 * time.Second), WindowMinutes: 300}
	if got := planLiveness(livenessFixedNow, snap, nil, nil, false, 360*time.Second).Status; got != "fresh" {
		t.Fatalf("age==threshold status = %q, want fresh", got)
	}
	snap.Timestamp = livenessFixedNow.Add(-361 * time.Second)
	if got := planLiveness(livenessFixedNow, snap, nil, nil, false, 360*time.Second).Status; got != "stale" {
		t.Fatalf("age>threshold status = %q, want stale", got)
	}
}

// Daemon override: the `quota watch --interval` value plumbed through the
// builder wins over the (default) registry config.
func TestQuotaLivenessIntervalOverride(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow.Add(-100 * time.Second), UsedPercent: 10, WindowMinutes: 300, Source: "fixture"},
	})
	resp := buildCurrentQuotaResponseAtWithInterval(reg, livenessFixedNow, 120)
	lv := planByID(t, resp, "openai-codex").Liveness
	if lv.StaleAfterSeconds != 360 || lv.Status != "fresh" {
		t.Fatalf("liveness = %+v, want fresh with stale_after 360 under 120s override", lv)
	}
}

// Future-stamped snapshot (prober clock ahead of the captured response
// instant) is clamped: last_seen never exceeds the response timestamp.
func TestQuotaLivenessFutureSnapshotClamped(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow.Add(5 * time.Minute), UsedPercent: 10, WindowMinutes: 300, Source: "fixture"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	lv := planByID(t, resp, "openai-codex").Liveness
	if lv.LastSeen == nil || *lv.LastSeen > resp.Timestamp {
		t.Fatalf("last_seen = %v, want <= response timestamp %s", lv.LastSeen, resp.Timestamp)
	}
	if lv.LastSeenAgeSeconds == nil || *lv.LastSeenAgeSeconds != 0 {
		t.Fatalf("age = %v, want 0 for clamped future snapshot", lv.LastSeenAgeSeconds)
	}
}

// ProberReason is a fixed vocabulary; raw error text (paths, secrets)
// never reaches the wire.
func TestQuotaLivenessProberReasonVocabulary(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("open /home/user/.secret/token: permission denied"), "probe_error"},
		{fmt.Errorf("probe failed: context deadline exceeded"), "probe_timeout"},
		{context.DeadlineExceeded, "probe_timeout"},
		{quota.ErrUnsupportedPlan, "no_reading"},
		{quota.ErrToolNotFound, "no_reading"},
		{fmt.Errorf("no suitable probe found for plan x"), "no_reading"},
		{nil, ""},
	}
	for _, c := range cases {
		if got := proberReason(c.err); got != c.want {
			t.Errorf("proberReason(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow, UsedPercent: 42, WindowMinutes: 10080, Source: "tracker-state"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	lv := planByID(t, resp, "openai-codex").Liveness
	if lv.ProberStatus != "cached" {
		t.Fatalf("cached fallback prober = %q, want cached", lv.ProberStatus)
	}
}

// WS deltas: a fresh->stale liveness crossing with an unchanged gauge
// still emits a delta; a repeat poll with no crossing does not.
func TestDeltaHubQuotaLivenessTransitionDelta(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC().Add(-10 * time.Minute), UsedPercent: 18.5, WindowMinutes: 300, Source: "fixture"},
	})
	hub := NewDeltaHub(DeltaHubOptions{Registry: reg, DurableDir: dir})
	hub.lastQuotaPlans["openai-codex"] = 18.5
	hub.lastQuotaLiveness["openai-codex"] = "fresh"
	changed := hub.checkQuotaDeltas(context.Background())
	found := false
	for _, p := range changed {
		if p.ID == "openai-codex" && p.Liveness.Status == "stale" {
			found = true
		}
	}
	if !found {
		t.Fatalf("fresh->stale crossing emitted no delta: %+v", changed)
	}
	if again := hub.checkQuotaDeltas(context.Background()); len(again) != 0 {
		t.Fatalf("unchanged stale poll emitted deltas: %+v", again)
	}
}

// newReadingKnownHub builds a hub whose only fixture is an antigravity
// snapshot written to quota_state.json, and returns a setter (swap the
// durable snapshot between polls) plus a poll that returns just that plan's
// deltas.
func newReadingKnownHub(t *testing.T, snap *quota.QuotaSnapshot) (func(*quota.QuotaSnapshot), func() []PlanStatusView) {
	t.Helper()
	reg, dir := livenessTestRegistry(t)
	setSnap := func(s *quota.QuotaSnapshot) {
		t.Helper()
		writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{"antigravity": s})
	}
	setSnap(snap)
	hub := NewDeltaHub(DeltaHubOptions{Registry: reg, DurableDir: dir})
	hub.InitBaseline(context.Background())
	poll := func() []PlanStatusView {
		t.Helper()
		var out []PlanStatusView
		for _, p := range hub.checkQuotaDeltas(context.Background()) {
			if p.ID == "antigravity" {
				out = append(out, p)
			}
		}
		return out
	}
	return setSnap, poll
}

// WS deltas: a plan can stop carrying a reading without its percent moving.
// antigravity sits at a reported 0% for hours and then writes sentinel rows
// that also hold 0, so the value comparison alone emitted nothing and an
// already-rendered live 0.0% card outlived the reading it claimed. The
// payload's own used_percent_known flag is the change signal: a flip in either
// direction is a delta, and an unchanged real 0% still is not.
func TestDeltaHubQuotaReadingKnownFlipToNoReadingEmits(t *testing.T) {
	now := time.Now().UTC()
	setSnap, poll := newReadingKnownHub(t, &quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar",
	})

	// A genuine 0% is a reading, so an unchanged one is not a change.
	if d := poll(); len(d) != 0 {
		t.Fatalf("unchanged real 0%% emitted %d delta(s): %+v", len(d), d)
	}

	// real -> no-reading at the same percent: exactly one delta, carrying the
	// no-reading flag and no pace.
	setSnap(&quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0",
	})
	d := poll()
	if len(d) != 1 {
		t.Fatalf("real->no-reading at an unchanged percent emitted %d delta(s), want 1: %+v", len(d), d)
	}
	if d[0].UsedPercentKnown || d[0].UsedPercent != 0 || d[0].Pacing != nil {
		t.Fatalf("the flip must carry the no-reading payload, got %+v", d[0])
	}
	if again := poll(); len(again) != 0 {
		t.Fatalf("an unchanged sentinel poll emitted deltas: %+v", again)
	}

	// A real 0% still takes the ordinary percent-change path.
	setSnap(&quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 3, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar",
	})
	d = poll()
	if len(d) != 1 || !d[0].UsedPercentKnown || d[0].UsedPercent != 3 {
		t.Fatalf("a real 0%%->3%% move must emit one real delta, got %+v", d)
	}
}

// The reverse flip: a plan that starts on a no-reading sentinel and then
// reports a real 0% must re-emit, so a card parked on unknown goes live again.
func TestDeltaHubQuotaReadingKnownFlipToRealEmits(t *testing.T) {
	now := time.Now().UTC()
	setSnap, poll := newReadingKnownHub(t, &quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0",
	})
	if d := poll(); len(d) != 0 {
		t.Fatalf("unchanged sentinel poll emitted %d delta(s): %+v", len(d), d)
	}

	setSnap(&quota.QuotaSnapshot{
		Plan: "antigravity", Timestamp: now, UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar",
	})
	d := poll()
	if len(d) != 1 {
		t.Fatalf("no-reading->real emitted %d delta(s), want 1: %+v", len(d), d)
	}
	if !d[0].UsedPercentKnown || d[0].UsedPercent != 0 || d[0].Pacing == nil {
		t.Fatalf("the recovery must carry the real 0%% reading and its pace, got %+v", d[0])
	}
	if again := poll(); len(again) != 0 {
		t.Fatalf("an unchanged real 0%% poll emitted deltas: %+v", again)
	}
}

// Handler-level: GET /api/v1/quota/current serves the same liveness block
// (the WS hub calls the same builder, so WS payloads match by construction).
func TestQuotaLivenessHandler(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: time.Now().UTC(), UsedPercent: 18.5, WindowMinutes: 300, Source: "mock"},
	})
	sessionCache, _ := quota.NewSessionCache(filepath.Join(t.TempDir(), "session_cache.json"))
	handler := NewWebHandler(WebServerOptions{Registry: reg, SessionCache: sessionCache})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/quota/current", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	var resp CurrentQuotaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	pv := planByID(t, resp, "openai-codex")
	if pv.Liveness.Status != "fresh" || pv.Liveness.LastSeen == nil {
		t.Fatalf("handler liveness = %+v, want fresh with last_seen", pv.Liveness)
	}
}

// A live probe can itself return a no-reading sentinel. Its used_percent is a
// zero value, so the page rendered a measured 0.0% gauge; the payload now says
// which it is, because that is the only thing the page can key on.
func TestCurrentQuotaPayloadMarksNoReadingSentinel(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow, UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0"},
		"antigravity":  {Plan: "antigravity", Timestamp: livenessFixedNow, UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)

	sentinel := planByID(t, resp, "openai-codex")
	if sentinel.UsedPercentKnown {
		t.Errorf("a no-reading sentinel must be marked unknown: %+v", sentinel)
	}
	if sentinel.UsedPercent != 0 {
		t.Errorf("the field keeps its zero value; the flag carries the distinction, got %v", sentinel.UsedPercent)
	}
	if sentinel.Pacing != nil {
		t.Errorf("a no-reading plan must carry no pace, got %+v", sentinel.Pacing)
	}
	raw, err := json.Marshal(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"used_percent_known":false`) {
		t.Errorf("payload = %s, want the always-present used_percent_known:false", raw)
	}

	// The counter-case: antigravity genuinely reports 0% for hours, so a real
	// reading keeps its flag, its number, and its pace.
	real := planByID(t, resp, "antigravity")
	if !real.UsedPercentKnown {
		t.Errorf("a reported 0%% is a reading, got %+v", real)
	}
	if real.UsedPercent != 0 || real.Pacing == nil {
		t.Errorf("a reported 0%% must keep its zero and its pace, got %v / %+v", real.UsedPercent, real.Pacing)
	}
}

// A live probe row that reports a bare percent with no window identity is a
// no-reading on ingest, so the payload must not present it as a measurement
// either: used_percent_known is false and no pace is derived from the value.
func TestCurrentQuotaPayloadMarksIdentitylessRowUnknown(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"deepseek": {Plan: "deepseek", Timestamp: livenessFixedNow, UsedPercent: 40, Source: "ai-usagebar"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)

	pv := planByID(t, resp, "deepseek")
	if pv.UsedPercentKnown {
		t.Errorf("an identity-less row must be marked unknown: %+v", pv)
	}
	if pv.Pacing != nil {
		t.Errorf("a no-reading plan must carry no pace, got %+v", pv.Pacing)
	}
}

// livenessJSON renders a PlanLiveness block for a failure message: the wire
// shape is the evidence, not a Go pointer address.
func livenessJSON(lv PlanLiveness) string {
	raw, err := json.Marshal(lv)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// A probe-failure sentinel is not a reading. anthropic-claude is all-sentinel
// in the live log (12,243 rows, never a real one), and the liveness block
// reported its newest sentinel as a reading: fresh, age 0, prober ok, with the
// sentinel's own instant as last_seen. A probe that runs and returns nothing
// proves a tick, not that the plan was seen.
func TestQuotaLivenessSentinelOnlyPlanHasNoLastSeen(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	sentinelAt := livenessFixedNow.Add(-5 * time.Second)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"anthropic-claude": {Plan: "anthropic-claude", Timestamp: sentinelAt, UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "anthropic-claude")
	lv := pv.Liveness
	if lv.LastSeen != nil || lv.LastSeenAgeSeconds != nil {
		t.Fatalf("a sentinel-only plan reported liveness %s, want null last_seen and age (the sentinel instant is not a reading)", livenessJSON(lv))
	}
	if lv.Status != "never_probed" {
		t.Fatalf("status = %q, want never_probed for a plan that never carried a reading (liveness %s)", lv.Status, livenessJSON(lv))
	}
	if lv.ProberStatus != "no_reading" {
		t.Fatalf("prober_status = %q, want no_reading for a probe that returned no reading (liveness %s)", lv.ProberStatus, livenessJSON(lv))
	}
	if pv.UsedPercentKnown {
		t.Fatalf("the no-reading marker is unchanged by liveness: used_percent_known = %v", pv.UsedPercentKnown)
	}
	raw, err := json.Marshal(pv)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	lvWire, ok := wire["liveness"].(map[string]any)
	if !ok {
		t.Fatalf("wire plan missing liveness object: %s", raw)
	}
	if v, present := lvWire["last_seen"]; !present || v != nil {
		t.Fatalf("wire last_seen = %v (present %v), want explicit null: %s", v, present, raw)
	}
}

// A no-reading tick is judged on the last REAL reading on record: a recent one
// keeps the plan fresh at that reading's timestamp, an old one reports stale,
// and neither reports the sentinel's own instant.
func TestQuotaLivenessSentinelJudgedOnLastRealReading(t *testing.T) {
	cases := []struct {
		name       string
		lastReal   time.Time
		wantStatus string
		wantAge    float64
	}{
		{"recent real reading", livenessFixedNow.Add(-30 * time.Second), "fresh", 30},
		{"old real reading", livenessFixedNow.Add(-20 * time.Minute), "stale", 1200},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reg, dir := livenessTestRegistry(t)
			writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
				"openai-codex": {Plan: "openai-codex", Timestamp: c.lastReal, UsedPercent: 12, WindowMinutes: 10080, Source: "tracker-state"},
			})
			resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
			pv := planByID(t, resp, "openai-codex")
			lv := pv.Liveness
			if lv.Status != c.wantStatus {
				t.Fatalf("status = %q, want %q (liveness %s)", lv.Status, c.wantStatus, livenessJSON(lv))
			}
			if lv.LastSeen == nil || *lv.LastSeen != c.lastReal.Format(time.RFC3339) {
				t.Fatalf("liveness %s, want last_seen = the last real reading %s", livenessJSON(lv), c.lastReal.Format(time.RFC3339))
			}
			if lv.LastSeenAgeSeconds == nil || *lv.LastSeenAgeSeconds != c.wantAge {
				t.Fatalf("age = %v, want %v (the age of the last real reading)", lv.LastSeenAgeSeconds, c.wantAge)
			}
			if lv.ProberStatus == "ok" {
				t.Fatalf("prober_status = ok in read-only web tier (liveness %+v)", lv)
			}
			if !pv.UsedPercentKnown {
				t.Fatalf("durable real reading must keep used_percent_known:true, got %+v", pv)
			}
		})
	}
}

// The counter-case: a genuine 0% is a reading here exactly as everywhere else
// (presence, not value). antigravity reports 0% across its windows for hours,
// so it must stay fresh at its own reading's timestamp with prober ok.
func TestQuotaLivenessGenuineZeroReadingStaysFresh(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	readAt := livenessFixedNow.Add(-30 * time.Second)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"antigravity": {
			Plan: "antigravity", Timestamp: readAt, UsedPercent: 0, WindowMinutes: 300,
			ResetsIn: "Resets in 4h 59m", Source: "ai-usagebar",
			Windows: []quota.QuotaWindow{
				{Label: "Gemini", UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m"},
				{Label: "Claude & GPT OSS", UsedPercent: 0, WindowMinutes: 300, ResetsIn: "Resets in 4h 59m"},
				{Label: "Gemini", UsedPercent: 3, WindowMinutes: 10080, ResetsIn: "Resets in 3d 14h"},
				{Label: "Claude & GPT OSS", UsedPercent: 15, WindowMinutes: 10080, ResetsIn: "Resets in 5d 15h"},
			},
		},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	pv := planByID(t, resp, "antigravity")
	lv := pv.Liveness
	if lv.Status != "fresh" || lv.ProberStatus != "cached" {
		t.Fatalf("a genuine 0%% reading must stay fresh/cached, got %+v", lv)
	}
	if lv.LastSeen == nil || *lv.LastSeen != readAt.Format(time.RFC3339) {
		t.Fatalf("last_seen = %v, want the reading's own instant %s", lv.LastSeen, readAt.Format(time.RFC3339))
	}
	if lv.LastSeenAgeSeconds == nil || *lv.LastSeenAgeSeconds != 30 {
		t.Fatalf("age = %v, want 30", lv.LastSeenAgeSeconds)
	}
	if !pv.UsedPercentKnown || pv.UsedPercent != 0 || pv.Pacing == nil {
		t.Fatalf("the 0%% reading keeps its flag, its zero, and its pace: %+v", pv)
	}
}

// The sentinel rule lives in planLiveness itself, so no caller can hand it a
// probe-failure sentinel and get a fresh reading back.
func TestPlanLivenessSentinelIsNotAReading(t *testing.T) {
	sentinel := &quota.QuotaSnapshot{Plan: "anthropic-claude", Timestamp: livenessFixedNow, UsedPercent: 0, RawText: "\u26a0"}
	lv := planLiveness(livenessFixedNow, sentinel, nil, nil, false, 90*time.Second)
	if lv.Status != "never_probed" || lv.ProberStatus != "no_reading" || lv.LastSeen != nil || lv.LastSeenAgeSeconds != nil {
		t.Fatalf("liveness = %s, want never_probed/no_reading with null last_seen and age", livenessJSON(lv))
	}
	// Even a sentinel passed as the recorded fallback reading is not a reading.
	lv = planLiveness(livenessFixedNow, sentinel, sentinel, nil, false, 90*time.Second)
	if lv.LastSeen != nil || lv.Status == "fresh" {
		t.Fatalf("liveness = %s, want no last_seen from a sentinel fallback", livenessJSON(lv))
	}
}

// The payload draws one reading judgement, and its two expressions must agree:
// used_percent_known is false exactly when liveness saw no reading. An
// identity-less row (a bare percent with no window identity) is a no-reading on
// ingest, so its instant cannot be the instant a plan looks fresh at either --
// last_seen stays at the newest recorded reading, or stays null when that
// fallback is not a reading too.
func TestCurrentQuotaPayloadNoReadingTickNeverReportsFresh(t *testing.T) {
	tickAt := livenessFixedNow.Add(-5 * time.Second)
	recordedAt := livenessFixedNow.Add(-4 * time.Minute)
	cases := []struct {
		name         string
		snap         *quota.QuotaSnapshot
		recorded     *quota.QuotaSnapshot
		wantKnown    bool
		wantStatus   string
		wantProber   string
		wantLastSeen string // "" means last_seen and its age must be null
	}{
		{
			name:       "identity-less tick with no recorded reading",
			snap:       &quota.QuotaSnapshot{Plan: "deepseek", Timestamp: tickAt, UsedPercent: 40, Source: "ai-usagebar"},
			wantStatus: "never_probed",
			wantProber: "no_reading",
		},
		{
			name:         "recorded real reading stays stale at its own instant",
			recorded:     &quota.QuotaSnapshot{Plan: "deepseek", Timestamp: recordedAt, UsedPercent: 38, WindowMinutes: 300, Source: "tracker-state"},
			wantKnown:    true,
			wantStatus:   "stale",
			wantProber:   "cached",
			wantLastSeen: recordedAt.Format(time.RFC3339),
		},
		{
			name:         "a real reading stays fresh at its own instant",
			snap:         &quota.QuotaSnapshot{Plan: "deepseek", Timestamp: tickAt, UsedPercent: 40, WindowMinutes: 300, Source: "ai-usagebar"},
			wantKnown:    true,
			wantStatus:   "fresh",
			wantProber:   "cached",
			wantLastSeen: tickAt.Format(time.RFC3339),
		},
		{
			name:         "a genuine zero reading stays fresh and known",
			snap:         &quota.QuotaSnapshot{Plan: "antigravity", Timestamp: tickAt, UsedPercent: 0, WindowMinutes: 300, Source: "ai-usagebar"},
			wantKnown:    true,
			wantStatus:   "fresh",
			wantProber:   "cached",
			wantLastSeen: tickAt.Format(time.RFC3339),
		},
		{
			name:       "a sentinel reports never_probed",
			snap:       &quota.QuotaSnapshot{Plan: "anthropic-claude", Timestamp: tickAt, UsedPercent: 0, Source: "ai-usagebar", RawText: "\u26a0"},
			wantStatus: "never_probed",
			wantProber: "no_reading",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reg, dir := livenessTestRegistry(t)
			snapToWrite := c.snap
			if c.recorded != nil {
				snapToWrite = c.recorded
			}
			writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{snapToWrite.Plan: snapToWrite})
			resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
			pv := planByID(t, resp, snapToWrite.Plan)
			lv := pv.Liveness

			// The invariant, asserted on the assembled payload: a tick that
			// carried no reading cannot make the plan fresh at that tick's
			// instant, and cannot report the probe ok.
			if !pv.UsedPercentKnown {
				if lv.Status == "fresh" && (lv.LastSeen == nil || *lv.LastSeen == tickAt.Format(time.RFC3339)) {
					t.Fatalf("used_percent_known=false but liveness reports fresh at %v (liveness %s)", lv.LastSeen, livenessJSON(lv))
				}
				if lv.ProberStatus == "ok" {
					t.Fatalf("used_percent_known=false but prober_status=ok (liveness %s)", livenessJSON(lv))
				}
			}
			if pv.UsedPercentKnown != c.wantKnown {
				t.Errorf("used_percent_known = %v, want %v", pv.UsedPercentKnown, c.wantKnown)
			}
			if lv.Status != c.wantStatus || lv.ProberStatus != c.wantProber {
				t.Errorf("liveness = %s, want status %q prober_status %q", livenessJSON(lv), c.wantStatus, c.wantProber)
			}
			if c.wantLastSeen == "" {
				if lv.LastSeen != nil || lv.LastSeenAgeSeconds != nil {
					t.Errorf("last_seen/age = %v/%v, want nulls (liveness %s)", lv.LastSeen, lv.LastSeenAgeSeconds, livenessJSON(lv))
				}
				return
			}
			if lv.LastSeen == nil || *lv.LastSeen != c.wantLastSeen {
				t.Errorf("last_seen = %v, want %s (liveness %s)", lv.LastSeen, c.wantLastSeen, livenessJSON(lv))
			}
		})
	}
}

func TestCurrentQuotaResponseLabelsDurableStateAge(t *testing.T) {
	reg, dir := livenessTestRegistry(t)
	writeTrackerState(t, dir, map[string]*quota.QuotaSnapshot{
		"openai-codex": {Plan: "openai-codex", Timestamp: livenessFixedNow.Add(-45 * time.Second), UsedPercent: 15, WindowMinutes: 300, Source: "tracker-state"},
	})
	resp := buildCurrentQuotaResponseAt(reg, livenessFixedNow)
	if resp.StateUpdated == nil || *resp.StateUpdated != livenessFixedNow.Format(time.RFC3339) {
		t.Fatalf("state_updated = %v, want %s", resp.StateUpdated, livenessFixedNow.Format(time.RFC3339))
	}
	if resp.StateAgeSeconds == nil || *resp.StateAgeSeconds != 0 {
		t.Fatalf("state_age_seconds = %v, want 0", resp.StateAgeSeconds)
	}
	pv := planByID(t, resp, "openai-codex")
	if pv.Liveness.LastSeenAgeSeconds == nil || *pv.Liveness.LastSeenAgeSeconds != 45 {
		t.Fatalf("plan last_seen_age_seconds = %v, want 45", pv.Liveness.LastSeenAgeSeconds)
	}
}

func TestRunQuotaWatchRefusesMissingConfigAndHeldLock(t *testing.T) {
	// 1. Missing quota_config.json -> refuses to start.
	dir1 := t.TempDir()
	reg1, err := quota.NewRegistry(filepath.Join(dir1, "quota_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr1, err := quota.NewTracker(reg1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out1, diag1 strings.Builder
	if code := runQuotaWatch([]string{"--web=false"}, &out1, &diag1, tr1); code == 0 || !strings.Contains(diag1.String(), "quota_config.json") {
		t.Fatalf("expected missing quota_config.json refusal, code=%d diag=%q", code, diag1.String())
	}

	// 2. Held recorder lock -> refuses to start naming holder.
	dir2 := t.TempDir()
	cfgPath2 := filepath.Join(dir2, "quota_config.json")
	if err := os.WriteFile(cfgPath2, []byte(`{"durable_dir": "`+dir2+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	reg2, err := quota.NewRegistry(cfgPath2)
	if err != nil {
		t.Fatal(err)
	}
	tr2, err := quota.NewTracker(reg2, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := quota.AcquireRecorderLock(dir2)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	var out2, diag2 strings.Builder
	if code := runQuotaWatch([]string{"--web=false"}, &out2, &diag2, tr2); code == 0 || !strings.Contains(diag2.String(), "pid=") {
		t.Fatalf("expected held-lock refusal naming holder pid, code=%d diag=%q", code, diag2.String())
	}
}
