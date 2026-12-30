package ledger

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func insertTestWireEvent(t *testing.T, s *Store, id string, atMS int64, provider, model string, ttftMS, durMS *int64, status int, agent, cwd, comm string, pid int64, matchedFactID *int64) {
	t.Helper()
	ctx := context.Background()
	var ttftVal, durVal, matchedVal any
	if ttftMS != nil {
		ttftVal = *ttftMS
	}
	if durMS != nil {
		durVal = *durMS
	}
	if matchedFactID != nil {
		matchedVal = *matchedFactID
	}
	matchMethod := ""
	if matchedFactID != nil {
		matchMethod = "request_id"
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO wire_events (
  event_id, at_ms, provider, model, ttft_ms, duration_ms, timing_grain,
  http_status, pid, comm, agent, cwd, matched_fact_id, match_method, ingested_at_ms
) VALUES (?, ?, ?, ?, ?, ?, 'ebpf_wire', ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, atMS, provider, model, ttftVal, durVal,
		status, pid, comm, agent, cwd, matchedVal, matchMethod, atMS)
	if err != nil {
		t.Fatalf("insert wire_event %s: %v", id, err)
	}
}

func i64p(v int64) *int64 { return &v }

func TestEfficiencyEmptyAndSingleEvent(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Empty window: no NaN, nil percentages, resource_coverage false, null sub-fields.
	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{})
	if err != nil {
		t.Fatalf("empty SessionTimeBreakdown: %v", err)
	}
	if rep.Sessions != 0 || rep.ActiveMS != 0 || rep.IdleMS != 0 {
		t.Fatalf("expected zero counts on empty DB, got %+v", rep)
	}
	if rep.TimingSource != "facts_only" {
		t.Fatalf("timing_source = %q, want facts_only", rep.TimingSource)
	}
	if rep.ResourceCoverage {
		t.Fatalf("expected resource_coverage=false on empty DB")
	}
	if rep.LocalComputeMS != nil || rep.LocalWaitMS != nil {
		t.Fatalf("expected nil local_compute_ms/local_wait_ms, got %v / %v", rep.LocalComputeMS, rep.LocalWaitMS)
	}
	if rep.TTFTPct != nil || rep.StreamingPct != nil || rep.RetryPct != nil || rep.LocalExecPct != nil {
		t.Fatalf("expected nil percentage fields on empty DB")
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal empty report: %v", err)
	}
	if !json.Valid(raw) {
		t.Fatalf("invalid JSON: %s", raw)
	}

	// Single-event wire-enriched session + one undated fact.
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "/ws", "s1", "", false)
	k := claudeKey("s1", "")
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: base, in: ip(100), out: ip(20), terminal: true}.ev()),
		rl(rsp{run: k, id: "m_undated", model: "claude-test-1", undated: true, in: ip(50), out: ip(5), terminal: true}.ev()),
	)
	var factID int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM facts WHERE response_id = 'm1'`).Scan(&factID); err != nil {
		t.Fatalf("query fact id: %v", err)
	}
	atMS := base.UnixMilli()
	insertTestWireEvent(t, s, "w1", atMS, "anthropic", "claude-test-1", i64p(300), i64p(1500), 200, "claude", "/ws", "claude", 101, &factID)

	rep, err = s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{})
	if err != nil {
		t.Fatalf("single-event SessionTimeBreakdown: %v", err)
	}
	if rep.Sessions != 1 || rep.UndatedExcluded != 1 {
		t.Fatalf("sessions=%d undated=%d, want 1/1", rep.Sessions, rep.UndatedExcluded)
	}
	if rep.TimingSource != "wire_enriched" {
		t.Fatalf("timing_source = %q, want wire_enriched", rep.TimingSource)
	}
	if rep.TTFTMS != 300 || rep.StreamingMS != 1200 || rep.RetryMS != 0 || rep.LocalExecMS != 0 || rep.IdleMS != 0 || rep.ActiveMS != 1500 {
		t.Fatalf("unexpected single-event breakdown: %+v", rep)
	}
	if rep.TTFTPct == nil || math.Abs(*rep.TTFTPct-20.0) > 1e-6 {
		t.Fatalf("ttft_pct = %v, want 20.0", rep.TTFTPct)
	}
	if rep.StreamingPct == nil || math.Abs(*rep.StreamingPct-80.0) > 1e-6 {
		t.Fatalf("streaming_pct = %v, want 80.0", rep.StreamingPct)
	}
}

func TestEfficiencyFactsOnlyFallback(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "/ws", "s1", "", false)
	k := claudeKey("s1", "")
	base := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: base, in: ip(100), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: "claude-test-1", at: base.Add(30 * time.Second), in: ip(100), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m3", model: "claude-test-1", at: base.Add(30*time.Second + 20*time.Minute), in: ip(100), out: ip(10), terminal: true}.ev()),
	)

	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{})
	if err != nil {
		t.Fatalf("facts-only SessionTimeBreakdown: %v", err)
	}
	if rep.TimingSource != "facts_only" || rep.WireCoveragePct != 0 {
		t.Fatalf("timing_source=%q wire_cov=%.1f, want facts_only / 0", rep.TimingSource, rep.WireCoveragePct)
	}
	if rep.TTFTMS != 0 || rep.StreamingMS != 0 || rep.RetryMS != 0 {
		t.Fatalf("expected zero fabricated ttft/streaming/retry, got %+v", rep)
	}
	if rep.LocalExecMS != 30_000 || rep.IdleMS != 20*60_000 || rep.ActiveMS != 30_000 {
		t.Fatalf("local_exec=%d idle=%d active=%d, want 30000 / 1200000 / 30000", rep.LocalExecMS, rep.IdleMS, rep.ActiveMS)
	}
}

func TestEfficiencyParallelOverlapSweepAndRetries(t *testing.T) {
	// Pure timeline test for overlapping parallel spans + 429 retry + backoff + overnight idle.
	events := []timelineEvent{
		// Turn 1: [0, 1000) 200 OK, ttft=200 -> ttft [0,200), stream [200,1000)
		{AtMS: 1000, DurationMS: 1000, TTFTMS: 200, HTTPStatus: 200, Provider: "anthropic", Model: "claude-sonnet", HasWire: true},
		// Overlapping parallel turn 2: [500, 1500) 200 OK, ttft=300 -> ttft [500,800), stream [800,1500)
		// Sweep: [0,200)=200 ttft, [200,500)=300 stream, [500,800)=300 ttft (beats stream), [800,1500)=700 stream.
		// Total so far: ttft=500, stream=1000, active=1500.
		{AtMS: 1500, DurationMS: 1000, TTFTMS: 300, HTTPStatus: 200, Provider: "anthropic", Model: "claude-sonnet", HasWire: true},
		// Gap [1500, 3500) = 2000ms local_exec.
		// Turn 3: [3500, 4000) 429 retry -> 500ms retry.
		{AtMS: 4000, DurationMS: 500, HTTPStatus: 429, Provider: "anthropic", Model: "claude-sonnet", HasWire: true},
		// Gap [4000, 9000) = 5000ms <= 60s after 429 same (provider, model) -> 5000ms retry backoff.
		// Turn 4: [9000, 10000) 200 OK, missing TTFT -> 1000ms stream, MissingTTFTCount=1.
		{AtMS: 10000, DurationMS: 1000, TTFTMS: 0, HTTPStatus: 200, Provider: "anthropic", Model: "claude-sonnet", HasWire: true},
		// Gap [10000, 10000 + 20*60*1000) = 20m > 15m -> idle_ms = 1_200_000.
		// Turn 5: [1210000, 1211000) 200 OK, ttft=400 -> 400ms ttft, 600ms stream.
		{AtMS: 1211000, DurationMS: 1000, TTFTMS: 400, HTTPStatus: 200, Provider: "anthropic", Model: "claude-sonnet", HasWire: true},
	}

	part := partitionSessionTimeline(events, DefaultIdleThresholdMS, DefaultRetryBackoffMaxMS)
	if part.TTFTMS != 900 {
		t.Fatalf("ttft_ms = %d, want 900", part.TTFTMS)
	}
	if part.StreamingMS != 2600 {
		t.Fatalf("streaming_ms = %d, want 2600", part.StreamingMS)
	}
	if part.RetryMS != 5500 {
		t.Fatalf("retry_ms = %d, want 5500", part.RetryMS)
	}
	if part.LocalExecMS != 2000 {
		t.Fatalf("local_exec_ms = %d, want 2000", part.LocalExecMS)
	}
	if part.IdleMS != 20*60*1000 {
		t.Fatalf("idle_ms = %d, want %d", part.IdleMS, 20*60*1000)
	}
	if part.ActiveMS != 900+2600+5500+2000 {
		t.Fatalf("active_ms = %d, want 11000", part.ActiveMS)
	}
	if part.MissingTTFTCount != 1 {
		t.Fatalf("missing_ttft_count = %d, want 1", part.MissingTTFTCount)
	}
}

func TestEfficiencyAbsorbRetriesSyntheticAndResources(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Transcript session s1 with 2 facts separated by two local_exec gaps:
	// gap 1: [10_000, 20_000) -> high CPU resource sample (compute)
	// gap 2: [21_000, 31_000) -> low CPU resource sample (wait)
	// plus an absorbed 429 retry at 21_500 (dur=500 -> [21_000, 21_500)) before fact 2 at 25_000!
	// Wait: let's keep it crystal clear:
	// Fact 1 (matched wire): [9000, 10000) 200 OK, ttft=200
	// Gap 1: [10000, 20000) -> 10_000ms local_exec (compute sample at 15000: cpu_pct=85)
	// Fact 2 (matched wire): [20000, 21000) 200 OK, ttft=200
	// Unmatched 429 absorbed into s1: [25000, 25500) -> gap [21000, 25000) is 4000ms local_exec (wait sample at 23000: cpu_pct=5)
	// Fact 3 (matched wire): [26500, 27500) 200 OK, ttft=200 -> gap [25500, 26500) is 1000ms retry backoff!
	base := int64(1_700_000_000_000)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "/ws/proj", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: time.UnixMilli(base + 10000).UTC(), in: ip(100), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: "claude-test-1", at: time.UnixMilli(base + 21000).UTC(), in: ip(100), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m3", model: "claude-test-1", at: time.UnixMilli(base + 27500).UTC(), in: ip(100), out: ip(10), terminal: true}.ev()),
	)
	var f1, f2, f3 int64
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM facts WHERE response_id='m1'`).Scan(&f1)
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM facts WHERE response_id='m2'`).Scan(&f2)
	_ = s.db.QueryRowContext(ctx, `SELECT id FROM facts WHERE response_id='m3'`).Scan(&f3)

	insertTestWireEvent(t, s, "w1", base+10000, "anthropic", "claude-test-1", i64p(200), i64p(1000), 200, "claude", "/ws/proj", "claude", 10, &f1)
	insertTestWireEvent(t, s, "w2", base+21000, "anthropic", "claude-test-1", i64p(200), i64p(1000), 200, "claude", "/ws/proj", "claude", 10, &f2)
	insertTestWireEvent(t, s, "w_retry", base+25000, "anthropic", "claude-test-1", nil, i64p(500), 429, "claude", "/ws/proj", "claude", 10, nil)
	insertTestWireEvent(t, s, "w3", base+27500, "anthropic", "claude-test-1", i64p(200), i64p(1000), 200, "claude", "/ws/proj", "claude", 10, &f3)

	// Remaining unmatched wire events: one with agent+cwd, one fallback with comm+pid.
	insertTestWireEvent(t, s, "wu1", base+40000, "openai", "gpt-5", i64p(100), i64p(1000), 200, "codex", "/ws/other", "codex", 20, nil)
	insertTestWireEvent(t, s, "wu2", base+50000, "openai", "gpt-5", i64p(150), i64p(500), 200, "", "", "curl", 30, nil)

	if _, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{AtMS: base + 15000, Scope: ResourceScopeAgent, ScopeID: "claude", CPUPct: 85.0, MemRSSBytes: 1024, ActiveProcs: 1},
		{AtMS: base + 23000, Scope: ResourceScopeAgent, ScopeID: "claude", CPUPct: 5.0, MemRSSBytes: 1024, ActiveProcs: 1},
	}); err != nil {
		t.Fatalf("InsertResourceSamples: %v", err)
	}

	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{})
	if err != nil {
		t.Fatalf("SessionTimeBreakdown: %v", err)
	}
	if rep.Sessions != 3 {
		t.Fatalf("sessions = %d, want 3 (1 transcript + 2 synthetic)", rep.Sessions)
	}
	if !rep.ResourceCoverage {
		t.Fatalf("expected resource_coverage=true")
	}
	if rep.BySession[0].SessionID != "s1" || rep.BySession[0].AbsorbedRetryEvents != 1 {
		t.Fatalf("expected s1 with 1 absorbed retry, got %+v", rep.BySession[0])
	}
	s1 := rep.BySession[0]
	if s1.LocalExecMS != 14000 || s1.RetryMS != 1500 || s1.TTFTMS != 600 || s1.StreamingMS != 2400 {
		t.Fatalf("unexpected s1 timings: %+v", s1)
	}
	if s1.LocalComputeMS == nil || *s1.LocalComputeMS != 10000 || s1.LocalWaitMS == nil || *s1.LocalWaitMS != 4000 {
		t.Fatalf("unexpected s1 compute/wait: compute=%v wait=%v", s1.LocalComputeMS, s1.LocalWaitMS)
	}
	if !rep.BySession[1].Synthetic || !rep.BySession[2].Synthetic {
		t.Fatalf("expected synthetic sessions 1 and 2")
	}
	// Check comm+pid fallback session ID.
	if rep.BySession[2].SessionID != "wire:curl:pid-30#1" {
		t.Fatalf("fallback session_id = %q, want wire:curl:pid-30#1", rep.BySession[2].SessionID)
	}
}

func TestEfficiencyRequestedProviderCoverage(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()
	k := event.RunKey{Harness: event.Pi, Session: "p"}
	c := fileCursor(t, s, event.Pi, "/q/p.jsonl", "ws", "p", "", false)
	response := func(id, provider string, offset time.Duration) event.Line {
		r := rsp{run: k, id: id, model: "gpt-5", at: t0.Add(offset), out: ip(10), terminal: true, firstParty: true}.ev()
		r.OtherProvider = provider
		return rl(r)
	}
	apply(t, s, c, event.Line{Header: &event.Header{Session: "p"}},
		response("matched", "openai-codex", 0), response("unmatched", "openai-codex", time.Second),
		response("api", "openai", 2*time.Second), response("other", "github-copilot", 3*time.Second))
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM facts WHERE response_id='matched'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	insertTestWireEvent(t, s, "w", t0.UnixMilli(), "openai", "gpt-5", i64p(30), i64p(100), 200, "pi", "ws", "pi", 1, &id)
	insertTestWireEvent(t, s, "synthetic", t0.UnixMilli(), "anthropic", "claude", i64p(10), i64p(50), 200, "claude", "other", "claude", 2, nil)
	for _, tc := range []struct {
		provider      string
		events, facts int
		coverage      float64
		ttft          int64
		source        string
	}{
		{"OpenAI-Codex", 2, 2, 50, 30, "wire_enriched"},
		{"openai", 1, 1, 0, 0, "facts_only"},
		{"missing", 0, 0, 0, 0, "facts_only"},
		{"anthropic", 1, 0, 0, 10, "wire_enriched"},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{Provider: tc.provider})
			if err != nil {
				t.Fatal(err)
			}
			if rep.TranscriptFacts != tc.facts || rep.Events != tc.events || rep.WireCoveragePct != tc.coverage || rep.TTFTMS != tc.ttft || rep.TimingSource != tc.source {
				t.Fatalf("facts=%d events=%d coverage=%v ttft=%d source=%s", rep.TranscriptFacts, rep.Events, rep.WireCoveragePct, rep.TTFTMS, rep.TimingSource)
			}
		})
	}
}

func TestEfficiencyMatchedWireWindow(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "/ws", "s1", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: "claude", at: t0, firstParty: true, out: ip(10), terminal: true}.ev()))
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM facts`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	base := t0.UnixMilli()
	insertTestWireEvent(t, s, "w", base+1, "anthropic", "claude", i64p(10), i64p(50), 200, "claude", "/ws", "claude", 1, &id)
	check := func() {
		t.Helper()
		rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{SinceMS: base, UntilMS: base + 1, Provider: "anthropic"})
		if err != nil {
			t.Fatal(err)
		}
		if rep.TranscriptFacts != 1 || rep.Events != 1 || rep.WireCoveragePct != 0 || rep.ActiveMS != 0 || rep.TimingSource != "facts_only" {
			t.Fatalf("out-of-window wire changed breakdown: %+v", rep)
		}
	}
	check()
	insertTestWireEvent(t, s, "other", base, "openai", "gpt-5", i64p(10), i64p(50), 200, "pi", "other", "pi", 2, nil)
	check()
	if _, err := s.db.ExecContext(ctx, `UPDATE wire_events SET at_ms = ? WHERE event_id = 'w'`, base-1); err != nil {
		t.Fatal(err)
	}
	check()
	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{SinceMS: base - 1, UntilMS: base + 1, Provider: "anthropic"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.TranscriptFacts != 1 || rep.WireCoveragePct != 100 || rep.ActiveMS != 50 || rep.TimingSource != "wire_enriched" {
		t.Fatalf("wire at inclusive start should count: %+v", rep)
	}
}

func TestSessionTimeBreakdown_MultiRequestFactDenominatorAndStageTimings(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, coldCacheTestCatalog(t))
	defer s.Close()

	base := time.Date(2026, 12, 21, 1, 0, 0, 0, time.UTC)
	c := fileCursor(t, s, event.Pi, "/p/eff.jsonl", "/ws/eff", "multi-req-eff", "", false)
	k := event.RunKey{Harness: event.Pi, Session: "multi-req-eff"}

	// One aggregated multi-request compaction fact with 3 distinct stage request IDs.
	ev := rsp{
		run:      k,
		id:       "compaction-3-stage",
		model:    "gpt-6.1-sol",
		bedrock:  true,
		at:       base.Add(45 * time.Second),
		in:       ip(416),
		out:      ip(13214),
		w5:       ip(224561),
		terminal: true,
	}.ev()
	ev.RequestID = "req-stage-3"
	ev.ExtraRequestIDs = []string{"req-stage-1", "req-stage-2"}
	apply(t, s, c, rl(ev))

	// Three distinct stage wire events matching the single aggregated fact via exact request_id.
	// Wire at_ms is request START (llm_parser.js: req.startedAtMs), so:
	//   stage 1: [base+10s, base+20s] (duration 10s, ttft 1s)
	//   stage 2: [base+25s, base+37s] (duration 12s, ttft 2s)
	//   stage 3: [base+45s, base+60s] (duration 15s, ttft 3s)
	// Inter-stage gaps: (25-20) + (45-37) = 5s + 8s = 13,000ms.
	// Total active/wall span: [base+10s, base+60s] = 50,000ms.
	wireLines := strings.Join([]string{
		fmt.Sprintf(`{"event_id":"w-s1","at_ms":%d,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"req-stage-1","input_tokens":100,"output_tokens":4000,"cache_write_tokens":200000,"ttft_ms":1000,"duration_ms":10000,"http_status":200,"pid":9001,"comm":"pi","agent":"pi","cwd":"/ws/eff"}`, base.Add(10*time.Second).UnixMilli()),
		fmt.Sprintf(`{"event_id":"w-s2","at_ms":%d,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"req-stage-2","input_tokens":150,"output_tokens":4200,"cache_write_tokens":15000,"ttft_ms":2000,"duration_ms":12000,"http_status":200,"pid":9001,"comm":"pi","agent":"pi","cwd":"/ws/eff"}`, base.Add(25*time.Second).UnixMilli()),
		fmt.Sprintf(`{"event_id":"w-s3","at_ms":%d,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"req-stage-3","input_tokens":166,"output_tokens":5014,"cache_write_tokens":9561,"ttft_ms":3000,"duration_ms":15000,"http_status":200,"pid":9001,"comm":"pi","agent":"pi","cwd":"/ws/eff"}`, base.Add(45*time.Second).UnixMilli()),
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

	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{
		SinceMS: base.Add(-time.Minute).UnixMilli(),
		UntilMS: base.Add(2 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SessionTimeBreakdown: %v", err)
	}
	if rep.TranscriptFacts != 1 {
		t.Fatalf("TranscriptFacts = %d, want 1 (must not multiply by 3 stage wire matches)", rep.TranscriptFacts)
	}
	if rep.WireCoveragePct != 100 {
		t.Fatalf("WireCoveragePct = %.2f, want 100", rep.WireCoveragePct)
	}
	// All 3 stage wire requests must be preserved in timing (10s + 12s + 15s = 37s total; 6s TTFT + 31s streaming).
	if rep.Events != 3 {
		t.Fatalf("Events = %d, want 3 (all 3 stage wire requests preserved)", rep.Events)
	}
	if rep.TTFTMS != 6000 {
		t.Fatalf("TTFTMS = %d, want 6000 (sum of all 3 stage TTFTs)", rep.TTFTMS)
	}
	if rep.StreamingMS != 31000 {
		t.Fatalf("StreamingMS = %d, want 31000 (sum of all 3 stage streaming durations)", rep.StreamingMS)
	}
	if rep.LocalExecMS != 13000 {
		t.Fatalf("LocalExecMS = %d, want 13000 (5s + 8s inter-stage gaps from start+duration intervals)", rep.LocalExecMS)
	}
	if rep.WallClockMS != 50000 || rep.ActiveMS != 50000 {
		t.Fatalf("WallClockMS=%d ActiveMS=%d, want 50000/50000 for [base+10s, base+60s]", rep.WallClockMS, rep.ActiveMS)
	}
	if len(rep.BySession) != 1 {
		t.Fatalf("len(BySession) = %d, want 1", len(rep.BySession))
	}
	wantFirst := base.Add(10 * time.Second).UnixMilli()
	wantLast := base.Add(60 * time.Second).UnixMilli()
	if rep.BySession[0].FirstMS != wantFirst || rep.BySession[0].LastMS != wantLast {
		t.Fatalf("session bounds = [%d, %d], want [%d, %d]", rep.BySession[0].FirstMS, rep.BySession[0].LastMS, wantFirst, wantLast)
	}

	// Window edge: [base+25s, base+46s) includes stage 2 (start=25s) and stage 3 (start=45s), excludes stage 1 (start=10s).
	edgeRep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{
		SinceMS: base.Add(25 * time.Second).UnixMilli(),
		UntilMS: base.Add(46 * time.Second).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SessionTimeBreakdown(edge): %v", err)
	}
	if edgeRep.TranscriptFacts != 1 || edgeRep.Events != 2 || edgeRep.LocalExecMS != 8000 || edgeRep.WallClockMS != 35000 {
		t.Fatalf("window edge breakdown = %+v, want TranscriptFacts=1 Events=2 LocalExecMS=8000 WallClockMS=35000", edgeRep)
	}

	// Missing duration on a multi-stage wire event: treated as instantaneous at wire.at_ms (no negative/shifted interval).
	if _, err := s.db.ExecContext(ctx, `UPDATE wire_events SET duration_ms = NULL, ttft_ms = NULL WHERE event_id = 'w-s2'`); err != nil {
		t.Fatalf("UPDATE w-s2: %v", err)
	}
	missRep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{
		SinceMS: base.Add(-time.Minute).UnixMilli(),
		UntilMS: base.Add(2 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("SessionTimeBreakdown(missing dur): %v", err)
	}
	// Intervals: [10,20], [25,25], [45,60] -> gaps 5s + 20s = 25s, LLM wait 10s + 15s = 25s, wall 50s.
	if missRep.TranscriptFacts != 1 || missRep.Events != 3 || missRep.TTFTMS != 4000 || missRep.StreamingMS != 21000 || missRep.LocalExecMS != 25000 || missRep.WallClockMS != 50000 {
		t.Fatalf("missing-duration breakdown = %+v, want TranscriptFacts=1 Events=3 TTFT=4000 Stream=21000 LocalExec=25000 Wall=50000", missRep)
	}
}

func TestEfficiency_SyntheticWireSessionStartTimestamps(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()

	base := int64(1_700_000_000_000)
	// w1: [1000, 3000) (start=1000, dur=2000, ttft=300)
	// w2: [4000, 5000) (start=4000, dur=1000, ttft=200)
	// Gap between w1 end (3000) and w2 start (4000) is 1000ms <= IdleThresholdMS (1500ms).
	insertTestWireEvent(t, s, "ws1", base+1000, "openai", "gpt-5", i64p(300), i64p(2000), 200, "codex", "/ws/syn", "codex", 42, nil)
	insertTestWireEvent(t, s, "ws2", base+4000, "openai", "gpt-5", i64p(200), i64p(1000), 200, "codex", "/ws/syn", "codex", 42, nil)

	rep, err := s.SessionTimeBreakdown(ctx, SessionTimeBreakdownOptions{IdleThresholdMS: 1500})
	if err != nil {
		t.Fatalf("SessionTimeBreakdown: %v", err)
	}
	if rep.Sessions != 1 || !rep.BySession[0].Synthetic {
		t.Fatalf("expected 1 synthetic session, got %+v", rep.BySession)
	}
	got := rep.BySession[0]
	if got.TTFTMS != 500 || got.StreamingMS != 2500 || got.LocalExecMS != 1000 || got.ActiveMS != 4000 {
		t.Fatalf("unexpected synthetic timings: %+v", got)
	}
}
