package quota

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// scriptProber is a controllable Prober/AllProber for collection-gap tests:
// err forces every probe to fail, snaps are served by both bulk and
// single-plan paths in plan order.
type scriptProber struct {
	snaps []*QuotaSnapshot
	err   error
}

func (s *scriptProber) Probe(_ context.Context, plan *Plan) (*QuotaSnapshot, error) {
	if s.err != nil {
		return nil, s.err
	}
	for _, snap := range s.snaps {
		if snap.Plan == plan.ID {
			return snap, nil
		}
	}
	return nil, errors.New("no snapshot for plan " + plan.ID)
}

func (s *scriptProber) ProbeAll(_ context.Context) ([]*QuotaSnapshot, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.snaps, nil
}

func newGapTestTracker(t *testing.T, prober Prober) *Tracker {
	t.Helper()
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	return tr
}

func readGapRows(t *testing.T, tr *Tracker) []CollectionGap {
	t.Helper()
	raw, err := os.ReadFile(tr.GapsLogPath())
	if err != nil {
		t.Fatalf("read gaps log: %v", err)
	}
	var gaps []CollectionGap
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var g CollectionGap
		if err := json.Unmarshal([]byte(line), &g); err != nil {
			t.Fatalf("gap row is not valid JSON: %v", err)
		}
		gaps = append(gaps, g)
	}
	return gaps
}

// A per-tick probe error/timeout must leave a durable skip marker instead of
// a silent hole: LastSnapshots stays untouched AND the skip is recorded.
func TestTick_ProbeErrorAppendsSkipMarker(t *testing.T) {
	tr := newGapTestTracker(t, &scriptProber{err: errors.New("context deadline exceeded")})

	edges, _ := tr.Tick(context.Background())
	if len(edges) != 0 {
		t.Fatalf("failing tick must record no edges, got %d", len(edges))
	}
	if len(tr.CurrentSnapshots()) != 0 {
		t.Fatalf("failing tick must leave LastSnapshots untouched")
	}

	gaps := readGapRows(t, tr)
	found := false
	for _, g := range gaps {
		if g.Kind == GapKindTickSkip && g.Reason != "" && !g.Timestamp.IsZero() {
			found = true
		}
	}
	if !found {
		t.Fatalf("no tick_skip marker with reason+timestamp in gaps log: %+v", gaps)
	}
}

// The first successful poll after a restart/state-loss cannot edge, and the
// possibly-missed transition must be visible: a stale prev snapshot
// (>3x poll interval) records a restart marker without fabricating an edge.
func TestTick_StalePrevSnapshotFlagsRestartWithoutEdge(t *testing.T) {
	now := time.Now().UTC()
	prober := &scriptProber{snaps: []*QuotaSnapshot{
		{Plan: "openai-codex", Timestamp: now, UsedPercent: 40.0, WindowMinutes: 10080, Source: "test"},
	}}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	// Simulate a restart: the previous snapshot predates the poll by 26h,
	// far beyond the 3x30s staleness threshold.
	stale := &QuotaSnapshot{Plan: "openai-codex", Timestamp: now.Add(-26 * time.Hour), UsedPercent: 40.0, WindowMinutes: 10080, Source: "test"}
	tr.state.LastSnapshots["openai-codex"] = stale

	edges, _ := tr.Tick(context.Background())
	if len(edges) != 0 {
		t.Fatalf("identical percent across a restart must not fabricate an edge, got %+v", edges)
	}

	gaps := readGapRows(t, tr)
	found := false
	for _, g := range gaps {
		if g.Kind == GapKindRestartStale && g.Plan == "openai-codex" && g.GapSecs > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("no restart_stale marker with age in gaps log: %+v", gaps)
	}
}

// A fresh prev snapshot (within 3x poll interval) must NOT record a restart
// marker: steady-state ticks stay marker-free.
func TestTick_FreshPrevSnapshotRecordsNoRestartMarker(t *testing.T) {
	now := time.Now().UTC()
	prober := &scriptProber{snaps: []*QuotaSnapshot{
		{Plan: "openai-codex", Timestamp: now, UsedPercent: 41.0, WindowMinutes: 10080, Source: "test"},
	}}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)
	tr.state.LastSnapshots["openai-codex"] = &QuotaSnapshot{
		Plan: "openai-codex", Timestamp: now.Add(-30 * time.Second), UsedPercent: 40.0, WindowMinutes: 10080, Source: "test",
	}

	edges, _ := tr.Tick(context.Background())
	if len(edges) != 1 {
		t.Fatalf("genuine 40->41 transition must still edge, got %d", len(edges))
	}
	// Other enabled plans have no scripted snapshot, so they correctly get
	// tick_skip markers; the fresh openai-codex comparison itself must not
	// record a restart marker.
	for _, g := range readGapRows(t, tr) {
		if g.Kind == GapKindRestartStale {
			t.Fatalf("fresh tick must record no restart marker: %+v", g)
		}
	}
}

// ComputeTelemetryGaps flags only spans longer than the threshold: a 26h
// outage surfaces, routine 30s poll spacing does not.
func TestComputeTelemetryGaps_FlagsOnlyOverThreshold(t *testing.T) {
	base := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	stamps := []time.Time{
		base,
		base.Add(30 * time.Second),
		base.Add(60 * time.Second),
		base.Add(26 * time.Hour), // multi-hour telemetry outage
		base.Add(26*time.Hour + 30*time.Second),
	}
	gaps := ComputeTelemetryGaps(stamps, 5*time.Minute)
	if len(gaps) != 1 {
		t.Fatalf("expected exactly 1 telemetry gap, got %+v", gaps)
	}
	if gaps[0].Kind != GapKindTelemetry {
		t.Fatalf("gap kind = %q, want %q", gaps[0].Kind, GapKindTelemetry)
	}
	if gaps[0].GapSecs < 25*3600 {
		t.Fatalf("gap duration under-reported: %.0fs", gaps[0].GapSecs)
	}
}

// TelemetryGaps reads the durable telemetry log so multi-hour collection
// outages (4x >=8h in the live log, worst 26h) are surfaced, not silent.
func TestTelemetryGaps_SurfacesOutageFromLog(t *testing.T) {
	tr := newGapTestTracker(t, &scriptProber{})
	base := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	tr.appendTelemetry(&QuotaSnapshot{Plan: "openai-codex", Timestamp: base, Source: "test"})
	tr.appendTelemetry(&QuotaSnapshot{Plan: "openai-codex", Timestamp: base.Add(8 * time.Hour), Source: "test"})

	gaps, err := tr.TelemetryGaps(5 * time.Minute)
	if err != nil {
		t.Fatalf("TelemetryGaps: %v", err)
	}
	if len(gaps) != 1 {
		t.Fatalf("expected 1 telemetry gap from the log, got %+v", gaps)
	}
	if gaps[0].GapSecs < 7*3600 {
		t.Fatalf("gap duration under-reported: %.0fs", gaps[0].GapSecs)
	}
}
