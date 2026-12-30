package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func coldCacheTestCatalog(t *testing.T) *price.Catalog {
	t.Helper()
	// Per million tokens: input=$3, cache_read=$0.30, cw5m=$3.75, cw1h=$6.00.
	c, err := price.Load([]byte(`{
		"revision": "cold-test-r1",
		"per_tokens": 1000000,
		"entries": [
			{
				"model": "anthropic.claude-sonnet-4",
				"route": "global",
				"tier": "standard",
				"effective_from": "2026-01-01",
				"input": "3",
				"output": "15",
				"cache_read": "0.30",
				"cache_write": {"5m": "3.75", "1h": "6"},
				"rate_id": "sonnet4-global"
			},
			{
				"model": "anthropic.claude-opus-4",
				"route": "global",
				"tier": "standard",
				"effective_from": "2026-01-01",
				"input": "15",
				"output": "75",
				"cache_read": "1.50",
				"cache_write": {"5m": "18.75", "1h": "30"},
				"rate_id": "opus4-global"
			}
		],
		"provider_entries": [
			{
				"model": "gpt-9",
				"route": "copilot",
				"tier": "standard",
				"effective_from": "2026-01-01",
				"input": "2",
				"output": "8",
				"cache_read": "0.20",
				"cache_write": {"5m": "2.50"},
				"rate_id": "copilot-gpt9"
			}
		]
	}`))
	if err != nil {
		t.Fatalf("load cold-cache test catalog: %v", err)
	}
	return c
}

func TestColdCacheEmptyAndNoTransitions(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{})
	if err != nil {
		t.Fatalf("empty ColdCacheAttribution: %v", err)
	}
	if rep.Events != 0 || rep.RebuildCostPico != 0 || rep.RebuildCostUSD != 0 {
		t.Fatalf("expected zero report, got %+v", rep)
	}
	if len(rep.ByCause) != 0 || len(rep.TopSessions) != 0 || len(rep.TopWorkspaces) != 0 {
		t.Fatalf("expected empty slices on zero events, got %+v", rep)
	}
	raw, err := json.Marshal(rep)
	if err != nil || !json.Valid(raw) {
		t.Fatalf("invalid json: %v %s", err, raw)
	}

	// Insert two warm turns that stay warm (cache_read stays >= 25% of prev warm_tokens).
	c := fileCursor(t, s, event.Claude, "/p/warm.jsonl", "/ws/warm", "s-warm", "", false)
	k := claudeKey("s-warm", "")
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	apply(t, s, c,
		rl(rsp{run: k, id: "w1", model: "claude-sonnet-4", at: base, in: ip(500), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(100), terminal: true}.ev()),
		rl(rsp{run: k, id: "w2", model: "claude-sonnet-4", at: base.Add(30 * time.Second), in: ip(200), cr: ip(9000), w5: ip(1000), w1: ip(0), out: ip(100), terminal: true}.ev()),
	)

	rep, err = s.ColdCacheAttribution(ctx, ColdCacheOptions{})
	if err != nil {
		t.Fatalf("warm ColdCacheAttribution: %v", err)
	}
	if rep.Events != 0 {
		t.Fatalf("expected 0 cold-cache events for warm turns, got %d", rep.Events)
	}
}

func TestColdCacheAllCausesAndPriority(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	// 1. model_switch + priority over retry storm / build / idle.
	// Also tests turn-2 miss after large initial cache_write (w5 + w1 + un >= 2000).
	c1 := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "/ws/alpha", "s1", "", false)
	k1 := claudeKey("s1", "")
	apply(t, s, c1,
		rl(rsp{run: k1, id: "s1-t1", model: "claude-sonnet-4", at: base, in: ip(100), cr: ip(0), w5: ip(2000), w1: ip(2000), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k1, id: "s1-t2", model: "claude-opus-4", at: base.Add(10 * time.Minute), in: ip(100), cr: ip(500), w5: ip(4000), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)
	// Add both a 429 wire event and high CPU resource sample in [s1-t1, s1-t2]; model_switch must win!
	insertTestWireEvent(t, s, "we-s1-429", base.Add(1*time.Minute).UnixMilli(), "anthropic", "claude-opus-4", i64p(50), i64p(500), 429, "claude", "/ws/alpha", "claude", 101, nil)
	if _, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{AtMS: base.Add(2 * time.Minute).UnixMilli(), Scope: ResourceScopeAgent, ScopeID: "claude", CPUPct: 120.0, MemRSSBytes: 1024},
	}); err != nil {
		t.Fatalf("insert resource sample: %v", err)
	}

	// 2. provider_retry_storm + priority over local_build_or_test.
	c2 := fileCursor(t, s, event.Claude, "/p/s2.jsonl", "/ws/alpha", "s2", "", false)
	k2 := claudeKey("s2", "")
	t2Base := base.Add(1 * time.Hour)
	apply(t, s, c2,
		rl(rsp{run: k2, id: "s2-t1", model: "claude-sonnet-4", at: t2Base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k2, id: "s2-t2", model: "claude-sonnet-4", at: t2Base.Add(5 * time.Minute), in: ip(100), cr: ip(100), w5: ip(8000), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)
	insertTestWireEvent(t, s, "we-s2-503", t2Base.Add(2*time.Minute).UnixMilli(), "anthropic", "claude-sonnet-4", i64p(40), i64p(400), 503, "claude", "/ws/alpha", "claude", 102, nil)
	if _, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{AtMS: t2Base.Add(3 * time.Minute).UnixMilli(), Scope: ResourceScopeHost, ScopeID: "host", CPUPct: 180.0, MemRSSBytes: 2048},
	}); err != nil {
		t.Fatalf("insert resource sample: %v", err)
	}

	// 3. local_build_or_test (gap >= 4m30s, agent sample >= 50% CPU).
	c3 := fileCursor(t, s, event.Claude, "/p/s3.jsonl", "/ws/beta", "s3", "", false)
	k3 := claudeKey("s3", "")
	t3Base := base.Add(2 * time.Hour)
	apply(t, s, c3,
		rl(rsp{run: k3, id: "s3-t1", model: "claude-sonnet-4", at: t3Base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k3, id: "s3-t2", model: "claude-sonnet-4", at: t3Base.Add(6 * time.Minute), in: ip(5000), cr: ip(0), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)
	if _, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{AtMS: t3Base.Add(2 * time.Minute).UnixMilli(), Scope: ResourceScopeAgent, ScopeID: "claude", CPUPct: 60.0, MemRSSBytes: 1024},
		{AtMS: t3Base.Add(3 * time.Minute).UnixMilli(), Scope: ResourceScopeHost, ScopeID: "host", CPUPct: 10.0, MemRSSBytes: 1024},
	}); err != nil {
		t.Fatalf("insert resource sample: %v", err)
	}

	// 4. context_compaction (gap < 4m30s, prompt drops by >= 30%).
	c4 := fileCursor(t, s, event.Claude, "/p/s4.jsonl", "/ws/beta", "s4", "", false)
	k4 := claudeKey("s4", "")
	t4Base := base.Add(3 * time.Hour)
	apply(t, s, c4,
		rl(rsp{run: k4, id: "s4-t1", model: "claude-sonnet-4", at: t4Base, in: ip(500), cr: ip(20000), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k4, id: "s4-t2", model: "claude-sonnet-4", at: t4Base.Add(2 * time.Minute), in: ip(100), cr: ip(0), w5: ip(6000), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)

	// 5. human_idle:
	//    5a) gap >= 4m30s with low-CPU resource samples.
	//    5b) gap >= 15m without resource samples.
	c5 := fileCursor(t, s, event.Claude, "/p/s5.jsonl", "/ws/gamma", "s5", "", false)
	k5 := claudeKey("s5", "")
	t5Base := base.Add(4 * time.Hour)
	apply(t, s, c5,
		rl(rsp{run: k5, id: "s5-t1", model: "claude-sonnet-4", at: t5Base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k5, id: "s5-t2", model: "claude-sonnet-4", at: t5Base.Add(6 * time.Minute), in: ip(100), cr: ip(0), w5: ip(9000), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k5, id: "s5-t3", model: "claude-sonnet-4", at: t5Base.Add(26 * time.Minute), in: ip(100), cr: ip(0), w5: ip(9000), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)
	if _, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{AtMS: t5Base.Add(2 * time.Minute).UnixMilli(), Scope: ResourceScopeHost, ScopeID: "host", CPUPct: 5.0, MemRSSBytes: 1024},
	}); err != nil {
		t.Fatalf("insert resource sample: %v", err)
	}

	// 6. unknown:
	//    6a) 4m30s <= gap < 15m without resource_samples.
	//    6b) gap < 4m30s without model_switch/retry/compaction.
	c6 := fileCursor(t, s, event.Claude, "/p/s6.jsonl", "/ws/delta", "s6", "", false)
	k6 := claudeKey("s6", "")
	t6Base := base.Add(5 * time.Hour)
	apply(t, s, c6,
		rl(rsp{run: k6, id: "s6-t1", model: "claude-sonnet-4", at: t6Base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k6, id: "s6-t2", model: "claude-sonnet-4", at: t6Base.Add(8 * time.Minute), in: ip(100), cr: ip(0), w5: ip(10000), w1: ip(0), out: ip(50), terminal: true}.ev()),
		rl(rsp{run: k6, id: "s6-t3", model: "claude-sonnet-4", at: t6Base.Add(10 * time.Minute), in: ip(100), cr: ip(0), w5: ip(9000), w1: ip(0), out: ip(50), terminal: true}.ev()),
	)

	// Verify via OpenReadOnly as well as Store.
	r, err := OpenReadOnly(ctx, dir, coldCacheTestCatalog(t))
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()

	rep, err := r.ColdCacheAttribution(ctx, ColdCacheOptions{Top: 10})
	if err != nil {
		t.Fatalf("ColdCacheAttribution: %v", err)
	}

	if rep.Events != 8 {
		t.Fatalf("events = %d, want 8", rep.Events)
	}
	if rep.UnpricedEvents != 0 {
		t.Fatalf("unpriced_events = %d, want 0", rep.UnpricedEvents)
	}
	if rep.RebuildCostPico <= 0 || rep.RebuildCostUSD <= 0 {
		t.Fatalf("expected positive rebuild cost, got pico=%d usd=%f", rep.RebuildCostPico, rep.RebuildCostUSD)
	}

	gotByCause := make(map[string]int)
	var shareSum float64
	for _, cs := range rep.ByCause {
		gotByCause[cs.Cause] = cs.Events
		shareSum += cs.SharePct
	}
	wantByCause := map[string]int{
		CauseModelSwitch:       1,
		CauseProviderRetry:     1,
		CauseLocalBuildOrTest:  1,
		CauseContextCompaction: 1,
		CauseHumanIdle:         2,
		CauseUnknown:           2,
	}
	for k, want := range wantByCause {
		if gotByCause[k] != want {
			t.Errorf("cause %s: got %d events, want %d", k, gotByCause[k], want)
		}
	}
	if shareSum < 99.9 || shareSum > 100.1 {
		t.Errorf("cause share_pct sum = %f, want ~100.0", shareSum)
	}
	if len(rep.TopSessions) == 0 || len(rep.TopWorkspaces) == 0 {
		t.Fatalf("expected non-empty top sessions and workspaces")
	}
}

func TestColdCacheRebuildCostAndUnpriced(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	// Priced event: sonnet-4, curr has cw5m=4000 (3.75/1M vs 0.30/1M = 3.45/1M delta).
	// 4000 tokens * (3.75 - 0.30) / 1e6 * 1e12 = 4000 * 3.45 * 1e6 = 13_800_000_000 pico ($0.0138).
	c1 := fileCursor(t, s, event.Claude, "/p/p1.jsonl", "/ws/p1", "p1", "", false)
	k1 := claudeKey("p1", "")
	apply(t, s, c1,
		rl(rsp{run: k1, id: "p1-1", model: "claude-sonnet-4", at: base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k1, id: "p1-2", model: "claude-sonnet-4", at: base.Add(20 * time.Minute), in: ip(100), cr: ip(0), w5: ip(4000), w1: ip(0), out: ip(10), terminal: true}.ev()),
	)

	// Unpriced event: unknown model.
	c2 := fileCursor(t, s, event.Claude, "/p/p2.jsonl", "/ws/p2", "p2", "", false)
	k2 := claudeKey("p2", "")
	apply(t, s, c2,
		rl(rsp{run: k2, id: "p2-1", model: "claude-unknown-99", at: base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k2, id: "p2-2", model: "claude-unknown-99", at: base.Add(20 * time.Minute), in: ip(100), cr: ip(0), w5: ip(4000), w1: ip(0), out: ip(10), terminal: true}.ev()),
	)

	// Top=1 limits TopSessions and TopWorkspaces to 1.
	rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{Top: 1})
	if err != nil {
		t.Fatalf("ColdCacheAttribution: %v", err)
	}
	if rep.Events != 2 {
		t.Fatalf("events = %d, want 2", rep.Events)
	}
	if rep.UnpricedEvents != 1 {
		t.Fatalf("unpriced_events = %d, want 1", rep.UnpricedEvents)
	}
	const wantPico = int64(13_800_000_000)
	if rep.RebuildCostPico != wantPico {
		t.Fatalf("rebuild_cost_pico = %d, want %d", rep.RebuildCostPico, wantPico)
	}
	if len(rep.TopSessions) != 1 || rep.TopSessions[0].SessionID != "p1" {
		t.Fatalf("top_sessions = %+v, want [p1]", rep.TopSessions)
	}
	if len(rep.TopWorkspaces) != 1 || rep.TopWorkspaces[0].Workspace != "/ws/p1" {
		t.Fatalf("top_workspaces = %+v, want [/ws/p1]", rep.TopWorkspaces)
	}
}

func TestColdCacheAttribution_MultiRequestFactNotDuplicated(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	base := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	c := fileCursor(t, s, event.Pi, "/p/cold.jsonl", "/ws/cold", "multi-req-cold", "", false)
	k := event.RunKey{Harness: event.Pi, Session: "multi-req-cold"}

	ev1 := rsp{
		run: k, id: "turn-1", model: "claude-sonnet-4",
		at: base, in: ip(100), cr: ip(10000), w5: ip(0), w1: ip(0), out: ip(10), terminal: true,
	}.ev()
	ev1.Kind = event.ResponseKindAssistant
	ev2 := rsp{
		run: k, id: "compaction-cold", model: "claude-sonnet-4",
		at: base.Add(20 * time.Minute), in: ip(200), cr: ip(0), w5: ip(4000), w1: ip(0), out: ip(500), terminal: true,
	}.ev()
	ev2.Kind = event.ResponseKindAssistant
	ev2.RequestID = "cold-req-3"
	ev2.ExtraRequestIDs = []string{"cold-req-1", "cold-req-2"}
	apply(t, s, c, rl(ev1), rl(ev2))

	wireLines := strings.Join([]string{
		fmt.Sprintf(`{"event_id":"wc-1","at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4","request_id":"cold-req-1","input_tokens":50,"output_tokens":100,"cache_write_tokens":1000,"duration_ms":3000,"http_status":200,"pid":9002,"comm":"pi","agent":"pi","cwd":"/ws/cold"}`, base.Add(19*time.Minute+40*time.Second).UnixMilli()),
		fmt.Sprintf(`{"event_id":"wc-2","at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4","request_id":"cold-req-2","input_tokens":50,"output_tokens":150,"cache_write_tokens":1500,"duration_ms":4000,"http_status":200,"pid":9002,"comm":"pi","agent":"pi","cwd":"/ws/cold"}`, base.Add(19*time.Minute+50*time.Second).UnixMilli()),
		fmt.Sprintf(`{"event_id":"wc-3","at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4","request_id":"cold-req-3","input_tokens":100,"output_tokens":250,"cache_write_tokens":1500,"duration_ms":5000,"http_status":200,"pid":9002,"comm":"pi","agent":"pi","cwd":"/ws/cold"}`, base.Add(20*time.Minute).UnixMilli()),
	}, "\n") + "\n"
	wirePath := filepath.Join(t.TempDir(), "wire-usage.jsonl")
	if err := os.WriteFile(wirePath, []byte(wireLines), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}

	rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{})
	if err != nil {
		t.Fatalf("ColdCacheAttribution: %v", err)
	}
	if rep.Events != 1 {
		t.Fatalf("Events = %d, want 1 (must not duplicate cold-cache fact across 3 stage wire matches)", rep.Events)
	}
	// 4000 tokens * (3.75 - 0.30) / 1e6 * 1e12 = 13_800_000_000 pico ($0.0138).
	const wantPico = int64(13_800_000_000)
	if rep.RebuildCostPico != wantPico {
		t.Fatalf("RebuildCostPico = %d, want %d", rep.RebuildCostPico, wantPico)
	}
}

func TestColdCacheAttribution_UnsplitGuardRunPartitionAndReset(t *testing.T) {
	ctx := context.Background()
	const wantPico = int64(13_800_000_000)

	t.Run("unsplit_not_double_counted", func(t *testing.T) {
		s := openAt(t, stateDir(t), coldCacheTestCatalog(t))
		defer s.Close()

		res, err := s.db.ExecContext(ctx,
			`INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES ('claude', 's-unsplit', '', 'main', '/ws')`)
		if err != nil {
			t.Fatal(err)
		}
		runID, _ := res.LastInsertId()
		base := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC).UnixMilli()
		for i, tc := range []struct {
			id        string
			at        int64
			cr, w5, u int64
		}{
			{"t1", base, 10000, 0, 0},
			{"t2", base + 20*60*1000, 0, 4000, 4000},
		} {
			if _, err := s.db.ExecContext(ctx, `
				INSERT INTO facts (
					harness, response_id, run_id, workspace, role, at_ms, model,
					terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
					priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
				) VALUES ('claude', ?, ?, '/ws', 'main', ?, 'claude-sonnet-4', 1, 100, 10, ?, ?, 0, ?, 1, 0, 'cold-test-r1', 1, '', 'metered', '')`,
				tc.id, runID, tc.at, tc.cr, tc.w5, tc.u); err != nil {
				t.Fatalf("insert %d: %v", i, err)
			}
		}

		rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Events != 1 || rep.RebuildCostPico != wantPico {
			t.Fatalf("got Events=%d RebuildCostPico=%d, want 1 and %d", rep.Events, rep.RebuildCostPico, wantPico)
		}
	})

	t.Run("interleaved_runs_same_session_isolated", func(t *testing.T) {
		s := openAt(t, stateDir(t), coldCacheTestCatalog(t))
		defer s.Close()

		c := fileCursor(t, s, event.Claude, "/p/sub.jsonl", "/ws/sub", "s-shared", "", false)
		mainKey := claudeKey("s-shared", "")
		subKey := claudeKey("s-shared", "worker-1")
		base := time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)
		apply(t, s, c,
			rl(rsp{run: mainKey, id: "m1", model: "claude-sonnet-4", at: base, in: ip(100), cr: ip(20000), out: ip(10), terminal: true}.ev()),
			rl(rsp{run: subKey, id: "w1", model: "claude-sonnet-4", at: base.Add(10 * time.Second), in: ip(100), cr: ip(0), w5: ip(5000), out: ip(10), terminal: true}.ev()),
			rl(rsp{run: mainKey, id: "m2", model: "claude-sonnet-4", at: base.Add(20 * time.Second), in: ip(100), cr: ip(21000), out: ip(10), terminal: true}.ev()),
		)

		rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Events != 0 {
			t.Fatalf("Events = %d, want 0 across interleaved independent runs", rep.Events)
		}
	})

	t.Run("non_terminal_excluded_and_compaction_resets", func(t *testing.T) {
		s := openAt(t, stateDir(t), coldCacheTestCatalog(t))
		defer s.Close()

		res, err := s.db.ExecContext(ctx,
			`INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES ('pi', 's-reset', '', 'main', '/ws')`)
		if err != nil {
			t.Fatal(err)
		}
		runID, _ := res.LastInsertId()
		base := time.Date(2026, 12, 22, 3, 0, 0, 0, time.UTC).UnixMilli()
		for _, tc := range []struct {
			id       string
			at       int64
			terminal int
			kind     string
			cr, w5   int64
		}{
			{"a1", base, 1, "assistant", 20000, 0},
			{"comp", base + 1000, 1, "compaction", 1000, 0},
			{"nonterm", base + 2000, 0, "assistant", 0, 5000},
			{"a2", base + 3000, 1, "assistant", 0, 5000},
		} {
			if _, err := s.db.ExecContext(ctx, `
				INSERT INTO facts (
					harness, response_id, run_id, workspace, role, at_ms, model,
					terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
					priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
				) VALUES ('pi', ?, ?, '/ws', 'main', ?, 'claude-sonnet-4', ?, 100, 10, ?, ?, 0, 0, 1, 0, 'cold-test-r1', 1, '', 'metered', ?)`,
				tc.id, runID, tc.at, tc.terminal, tc.cr, tc.w5, tc.kind); err != nil {
				t.Fatal(err)
			}
		}

		rep, err := s.ColdCacheAttribution(ctx, ColdCacheOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if rep.Events != 0 {
			t.Fatalf("Events = %d, want 0 after compaction reset and non-terminal exclusion", rep.Events)
		}
	})
}
