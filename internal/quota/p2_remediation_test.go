package quota

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubExperimentRunner struct {
	fn func(ctx context.Context, req ProbeRequest) (ProbeResponse, error)
}

func (s stubExperimentRunner) RunProbe(ctx context.Context, req ProbeRequest) (ProbeResponse, error) {
	return s.fn(ctx, req)
}

type stubExperimentReader struct {
	fn func(ctx context.Context, accountID string) (WindowState, error)
}

func (s stubExperimentReader) ReadWindowState(ctx context.Context, accountID string) (WindowState, error) {
	return s.fn(ctx, accountID)
}

func TestP2CacheExperimentUnmeasuredOnAbortAndZeroDF(t *testing.T) {
	// 1. Exactly numParams (4) observations => df == 0 => must be unmeasured.
	obs4 := []ProbeObservation{
		{Response: ProbeResponse{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 0, CacheWriteTokens: 0}, DeltaS: 0.01},
		{Response: ProbeResponse{InputTokens: 200, OutputTokens: 10, CacheReadTokens: 100, CacheWriteTokens: 0}, DeltaS: 0.02},
		{Response: ProbeResponse{InputTokens: 100, OutputTokens: 50, CacheReadTokens: 0, CacheWriteTokens: 100}, DeltaS: 0.03},
		{Response: ProbeResponse{InputTokens: 300, OutputTokens: 20, CacheReadTokens: 200, CacheWriteTokens: 50}, DeltaS: 0.04},
	}
	fit4 := fitQuotaWeights(obs4)
	if fit4.State != "unmeasured" || fit4.UnmeasuredReason != "insufficient_observations" {
		t.Fatalf("expected unmeasured/insufficient_observations for n=4, got %+v", fit4)
	}

	// 2. Aborted experiment with >=5 observations must remain unmeasured.
	base := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	reads := 0
	reader := stubExperimentReader{fn: func(ctx context.Context, accountID string) (WindowState, error) {
		reads++
		// Probe 1..5 clean, then before probe 6 jump by 0.20 (outside traffic contamination).
		frac := float64(reads/2) * 0.02
		if reads == 11 {
			frac += 0.25
		}
		return WindowState{Fraction: frac, ResetsAt: base.Add(5 * time.Hour)}, nil
	}}
	runner := stubExperimentRunner{fn: func(ctx context.Context, req ProbeRequest) (ProbeResponse, error) {
		return ProbeResponse{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 50, CacheWriteTokens: 20}, nil
	}}
	cfg := ExperimentConfig{
		AccountID: "acct-1",
		Model:     "claude-sonnet-4-5",
	}
	res, err := RunCacheQuotaExperiment(context.Background(), cfg, reader, runner)
	if err != nil {
		t.Fatalf("RunCacheQuotaExperiment error: %v", err)
	}
	if res.Status != ExperimentStatusAborted {
		t.Fatalf("expected aborted status, got %s", res.Status)
	}
	if res.Fit.State != "unmeasured" || res.Fit.UnmeasuredReason != "window_contamination_outside_traffic" {
		t.Fatalf("expected unmeasured fit on abort, got %+v", res.Fit)
	}
}

func TestP2NativeProberRejectsNonFiniteFloats(t *testing.T) {
	now := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	for _, raw := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		if got := parseHTTPRetryAfter(raw, now); got != nil {
			t.Fatalf("parseHTTPRetryAfter(%q) = %v, want nil", raw, *got)
		}
		if _, err := parseFlexibleFloat(json.RawMessage(`"` + raw + `"`)); err == nil {
			t.Fatalf("parseFlexibleFloat(%q) = nil error, want non-finite error", raw)
		}
	}
}

func TestP2ConsumptionWithinWindowRebaseWithoutWindowRoll(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 1, 0, 0, 0, time.UTC)
	r1 := t0.Add(5 * time.Hour)
	r2 := t0.Add(10 * time.Hour)
	edges := []*EdgeRecord{
		{
			Plan:         "claude",
			StartTime:    t0,
			EndTime:      t0.Add(time.Minute),
			FromPercent:  10,
			ToPercent:    20,
			DeltaPercent: 10,
			ResetsAt:     &r1,
		},
		{
			Plan:         "claude",
			StartTime:    t0.Add(2 * time.Minute),
			EndTime:      t0.Add(3 * time.Minute),
			FromPercent:  20,
			ToPercent:    35,
			DeltaPercent: 15,
			WindowRoll:   false, // legacy edge missing WindowRoll despite ResetsAt rebase
			ResetsAt:     &r2,
		},
	}
	got := ConsumptionWithinWindow(edges)
	if got != 10 {
		t.Fatalf("ConsumptionWithinWindow = %v, want 10 (re-base jump must not count as burn)", got)
	}
}

func TestP2TelemetryCompactionNoExponentialDecayAndPersistBackoff(t *testing.T) {
	// 1. Time-bucketed compaction avoids 13^k exponential decay of older rows.
	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	var rows []telemetryRow
	// Simulate 4 waves of telemetry reaching telemetryCompactThreshold.
	totalWaves := 4
	rowsPerWave := telemetryCompactThreshold - telemetryKeepRecentRows
	ts := base
	for w := 0; w < totalWaves; w++ {
		for i := 0; i < rowsPerWave; i++ {
			ts = ts.Add(time.Second)
			rows = append(rows, telemetryRow{Timestamp: ts, UsedPercent: 10})
		}
		if len(rows) >= telemetryCompactThreshold {
			rows = compactTelemetryPlanRows(rows)
		}
	}
	// Count how many rows remain in the first wave's time span.
	wave1End := base.Add(time.Duration(rowsPerWave) * time.Second)
	wave1Count := 0
	for _, r := range rows {
		if !r.Timestamp.After(wave1End) {
			wave1Count++
		}
	}
	// With 4 equal-duration waves and 500 target points, wave 1 should retain ~125 points (not <=5 from 13^3 decay).
	if wave1Count < 50 {
		t.Fatalf("wave1 retained only %d rows after %d compactions (exponential decay)", wave1Count, totalWaves)
	}

	// 2. persistLocked backs off on transient write error without permanently disabling cache.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	c := &TelemetryScanCache{
		cacheDir: blocker,
		enabled:  true,
		entries:  map[string]*telemetrySummary{},
	}
	e := &telemetrySummary{offset: 100, plans: map[string][]telemetryRow{}}
	c.persistLocked(filepath.Join(tmp, "tel.jsonl"), e)
	if !c.enabled {
		t.Fatalf("c.enabled became false on transient write error")
	}
	if c.persistBackoffUntil.IsZero() {
		t.Fatalf("expected persistBackoffUntil to be set after write failure")
	}
}

func TestP2NativeProbeAllTimeoutAndDeepSeekNonUSD(t *testing.T) {
	if nativeProbeAllTimeout < agyUsageTimeout {
		t.Fatalf("nativeProbeAllTimeout (%v) < agyUsageTimeout (%v)", nativeProbeAllTimeout, agyUsageTimeout)
	}

	body := []byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"50.00"}]}`)
	snap, err := parseDeepSeekQuota("deepseek", time.Now().UTC(), body)
	if err != nil {
		t.Fatalf("parseDeepSeekQuota failed: %v", err)
	}
	if snap.Currency != "CNY" {
		t.Fatalf("Currency = %q, want CNY", snap.Currency)
	}
	if snap.BalanceUSD != nil {
		t.Fatalf("BalanceUSD = %v, want nil for CNY", *snap.BalanceUSD)
	}

	tr := &Tracker{}
	cny := 50.0
	cny2 := 40.0
	p := &QuotaSnapshot{Plan: "deepseek", Currency: "CNY", BalanceUSD: &cny}
	q := &QuotaSnapshot{Plan: "deepseek", Currency: "CNY", BalanceUSD: &cny2}
	if tr.isEdgeTransition(p, q) {
		t.Fatalf("isEdgeTransition should ignore non-USD BalanceUSD")
	}
}

func TestP2ServiceUnitQuotingAndInstallWriteErrors(t *testing.T) {
	unit, _ := generateUnitWithLaunchPath(UnitOptions{
		ExecPath:    "/tmp/dir with 'quotes' & spaces/tokenbadger",
		WorkingDir:  "/tmp",
		DbDir:       "/tmp/db",
		IntervalSec: 120,
		UseYoloHost: true,
	})
	shBody := strings.SplitN(unit, "' _ ", 2)[0]
	if strings.Contains(shBody, "dir with 'quotes'") {
		t.Fatalf("unit interpolated unquoted execPath into sh -c: %s", unit)
	}
	if !strings.Contains(unit, `exec "$1" quota watch`) {
		t.Fatalf("expected positional $1 exec in unit, got: %s", unit)
	}

	// Unwritable durable dir must return an error.
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "file")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOKENBADGER_DB_DIR", filepath.Join(blocker, "subdir"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	if _, err := InstallWithOptions(InstallOptions{ExecPath: "/bin/true", WorkingDir: tmp, DbDir: tmp}); err == nil {
		t.Fatalf("expected InstallWithOptions to fail when durable dir cannot be created")
	}
}

func TestP2TrackerTickPeriodicTaskCancellationAndNoOverlap(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", tmp)
	reg, err := NewRegistry(filepath.Join(tmp, "quota.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewTracker(reg, noopProber{})
	if err != nil {
		t.Fatal(err)
	}

	var active atomic.Int32
	var maxActive atomic.Int32
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{})
	tr.RegisterPeriodicTask("slow", time.Millisecond, func(ctx context.Context) {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		active.Add(-1)
		close(cancelled)
	})

	ctx, cancel := context.WithCancel(context.Background())
	if _, err := tr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	time.Sleep(5 * time.Millisecond)
	if _, err := tr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := maxActive.Load(); got != 1 {
		t.Fatalf("expected at most 1 concurrent task execution, got %d", got)
	}
	cancel()
	select {
	case <-cancelled:
	case <-time.After(2 * time.Second):
		t.Fatalf("periodic task did not observe context cancellation")
	}
}

func TestP2GapsZeroUpdatedStateAndReadGapsLock(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", tmp)
	reg, err := NewRegistry(filepath.Join(tmp, "quota.json"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewTracker(reg, NewDefaultProber(nil))
	if err != nil {
		t.Fatal(err)
	}
	tr.state = &TrackerState{LastSnapshots: map[string]*QuotaSnapshot{}} // Updated is zero
	if err := tr.flagStaleRestart("claude", nil, time.Now().UTC()); err != nil {
		t.Fatalf("flagStaleRestart failed: %v", err)
	}
	gaps, err := tr.ReadGaps(10, "")
	if err != nil {
		t.Fatalf("ReadGaps failed: %v", err)
	}
	if len(gaps) != 0 {
		t.Fatalf("expected 0 gaps for zero Updated timestamp, got %d", len(gaps))
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = tr.ReadGaps(10, "")
	}()
	go func() {
		defer wg.Done()
		tr.SetDurableDir(tmp)
	}()
	wg.Wait()
}

func TestP2ApplyPlanEraFilterStableNormalizesAndPicksLatest(t *testing.T) {
	t1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	eras := []PlanEra{
		{Plan: "antigravity", Tier: "ai-ultra-20x", Since: t1.Format(time.RFC3339)},
		{Plan: "antigravity", Tier: "ai-pro", Since: t2.Format(time.RFC3339)},
		{Plan: "antigravity", Tier: "ai-ultra-20x", Since: t3.Format(time.RFC3339)},
	}

	edges := []*EdgeRecord{
		{Plan: "antigravity", StartTime: t1.Add(time.Hour), EndTime: t1.Add(time.Hour)},
		{Plan: "antigravity", StartTime: t3.Add(time.Hour), EndTime: t3.Add(time.Hour)},
	}
	filtered, win, err := ApplyPlanEraFilter(edges, "antigravity", eras, "Ultra 20x", false)
	if err != nil {
		t.Fatalf("ApplyPlanEraFilter failed: %v", err)
	}
	if win == nil || !win.Since.Equal(t3) {
		t.Fatalf("expected latest matching era %v, got %+v", t3, win)
	}
	if len(filtered) != 1 || !filtered[0].EndTime.Equal(t3.Add(time.Hour)) {
		t.Fatalf("expected only t3 edge, got %+v", filtered)
	}
}
