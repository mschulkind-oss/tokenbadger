package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func TestMigrateV8ToV9(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: true}.ev()),
	)
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, RecordedAt: t0}); err != nil {
		t.Fatalf("RecordVerdict: %v", err)
	}
	before := snap(t, s)
	g := gen(t, s)
	s.Close()

	// Downgrade to schema 8 by dropping wire_events and setting user_version = 8.
	path := filepath.Join(dir, FileName)
	rawDB(t, path,
		`DROP TABLE wire_events`,
		`PRAGMA user_version = 8`,
	)
	if _, err := OpenReadOnly(ctx, dir, cat); err == nil {
		t.Fatal("reader opened a schema 8 ledger")
	}

	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if wantGen := g + int64(SchemaVersion-8); gen(t, s) != wantGen {
		t.Errorf("generation = %d, want %d", gen(t, s), wantGen)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v8"); err != nil {
		t.Errorf("backup .bak-v8 missing: %v", err)
	}
	if got := q1(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'wire_events_matched_unique'`); got != "0" {
		t.Errorf("legacy wire_events_matched_unique index should be dropped in v16: got %s", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'wire_events_matched_heuristic_unique'`); got != "1" {
		t.Errorf("wire_events_matched_heuristic_unique index missing: got %s", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'wire_events_matched_fact_req_unique'`); got != "1" {
		t.Errorf("wire_events_matched_fact_req_unique index missing: got %s", got)
	}

	// Reopening is idempotent and does not bump generation again.
	g2 := gen(t, s)
	s.Close()
	s = openAt(t, dir, cat)
	if gen(t, s) != g2 {
		t.Errorf("reopen bumped generation: %d -> %d", g2, gen(t, s))
	}

	// Enforce CHECK (timing_grain = 'ebpf_wire') in SQLite.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO wire_events (event_id, at_ms, provider, model, timing_grain, ingested_at_ms) VALUES ('bad', 1000, 'anthropic', 'claude-test-1', 'sdk', 1000)`); err == nil {
		t.Error("expected CHECK constraint failure for timing_grain = 'sdk'")
	}

	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly after migration: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !v.OK {
		t.Errorf("Verify failed: %+v", v.Differences)
	}
}

func TestParseWireEventLine(t *testing.T) {
	t.Run("minimal valid and deterministic event_id", func(t *testing.T) {
		line := `{"at_ms":1700000000123,"provider":"Anthropic","model":"claude-test-1","request_id":"req_1","pid":42,"input_tokens":100,"output_tokens":20}`
		ev1, err := ParseWireEventLine([]byte(line))
		if err != nil {
			t.Fatalf("ParseWireEventLine: %v", err)
		}
		ev2, err := ParseWireEventLine([]byte(line))
		if err != nil {
			t.Fatalf("ParseWireEventLine repeat: %v", err)
		}
		if ev1.EventID == "" || len(ev1.EventID) != 32 || ev1.EventID != ev2.EventID {
			t.Fatalf("event_id = %q vs %q", ev1.EventID, ev2.EventID)
		}
		if ev1.SchemaVersion != 1 || ev1.TimingGrain != WireTimingGrain || ev1.Provider != "anthropic" {
			t.Fatalf("unexpected normalized fields: %+v", ev1)
		}
	})

	t.Run("explicit schema, timing_grain, path query strip, unknown provider", func(t *testing.T) {
		line := `{"schema_version":1,"timing_grain":"ebpf_wire","at_ms":1700000000123,"provider":"custom-llm","model":"m1","input_tokens":5,"ttft_ms":120,"duration_ms":450,"http_status":200,"host":"api.example.com","path":"/v1/messages?beta=true","agent":"claude"}`
		ev, err := ParseWireEventLine([]byte(line))
		if err != nil {
			t.Fatalf("ParseWireEventLine: %v", err)
		}
		if ev.Provider != "unknown" || ev.Path != "/v1/messages" || *ev.TTFTMS != 120 || *ev.DurationMS != 450 {
			t.Fatalf("unexpected event: %+v", ev)
		}
	})

	t.Run("64 KiB cap", func(t *testing.T) {
		prefix := `{"at_ms":1700000000000,"provider":"openai","model":"gpt-test","input_tokens":1,"extra":"`
		suffix := `"}`
		exact := prefix + strings.Repeat("a", MaxWireLineBytes-len(prefix)-len(suffix)) + suffix
		if len(exact) != MaxWireLineBytes {
			t.Fatalf("test setup len = %d", len(exact))
		}
		if _, err := ParseWireEventLine([]byte(exact)); err != nil {
			t.Fatalf("exact 64KiB line failed: %v", err)
		}
		tooBig := exact + " "
		if _, err := ParseWireEventLine([]byte(tooBig)); !errors.Is(err, ErrWireOversize) {
			t.Fatalf("oversize err = %v, want %v", err, ErrWireOversize)
		}
	})

	t.Run("forbidden keys without payload echo", func(t *testing.T) {
		canary := "SUPER_SECRET_CANARY_VALUE_999"
		for _, key := range []string{"Authorization", "x-api-key", "prompt", "messages", "body", "output_text"} {
			line := fmt.Sprintf(`{"at_ms":1700000000000,"provider":"anthropic","model":"claude-test-1","input_tokens":10,"%s":%q}`, key, canary)
			_, err := ParseWireEventLine([]byte(line))
			if !errors.Is(err, ErrWireForbidden) {
				t.Fatalf("key %s: err = %v, want %v", key, err, ErrWireForbidden)
			}
			if strings.Contains(err.Error(), canary) {
				t.Fatalf("error leaked canary payload: %v", err)
			}
		}
	})

	t.Run("schema and timing_grain and usage validation", func(t *testing.T) {
		cases := []struct {
			name string
			line string
		}{
			{"bad schema_version", `{"schema_version":2,"at_ms":1000,"provider":"openai","model":"m","input_tokens":1}`},
			{"bad schema", `{"schema":0,"at_ms":1000,"provider":"openai","model":"m","input_tokens":1}`},
			{"bad timing_grain", `{"timing_grain":"sdk","at_ms":1000,"provider":"openai","model":"m","input_tokens":1}`},
			{"zero usage 200", `{"at_ms":1000,"provider":"openai","model":"m","http_status":200}`},
			{"negative tokens", `{"at_ms":1000,"provider":"openai","model":"m","input_tokens":-1,"output_tokens":5}`},
			{"bad host", `{"at_ms":1000,"provider":"openai","model":"m","input_tokens":1,"host":"user@api.openai.com"}`},
			{"missing model", `{"at_ms":1000,"provider":"openai","input_tokens":1}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ParseWireEventLine([]byte(tc.line)); err == nil {
					t.Fatalf("expected error for %s", tc.name)
				}
			})
		}
		// 0 tokens with HTTP 429 is valid.
		if _, err := ParseWireEventLine([]byte(`{"at_ms":1000,"provider":"openai","model":"m","http_status":429}`)); err != nil {
			t.Fatalf("http 429 with 0 tokens should be valid: %v", err)
		}
	})
}

func TestIngestWireJSONL(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Missing file.
	missingRes, err := s.IngestWireJSONL(ctx, filepath.Join(dir, "absent.jsonl"))
	if err != nil || !missingRes.Missing {
		t.Fatalf("missing file: res=%+v err=%v", missingRes, err)
	}

	// Symlink refused via O_NOFOLLOW.
	target := filepath.Join(dir, "real.jsonl")
	if err := os.WriteFile(target, []byte(`{"at_ms":1700000000000,"provider":"anthropic","model":"claude-test-1","input_tokens":1000}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, link); err == nil {
		t.Fatal("expected symlink to be refused by O_NOFOLLOW")
	}

	// Incremental ingest with partial trailing line, forbidden line, oversize line, malformed line.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	oversizeLine := `{"at_ms":1700000000000,"provider":"openai","model":"m","input_tokens":1,"pad":"` + strings.Repeat("x", MaxWireLineBytes+100) + `"}`
	part1 := strings.Join([]string{
		`{"at_ms":1700000001000,"provider":"anthropic","model":"claude-test-1","request_id":"r1","input_tokens":1000000,"output_tokens":0,"agent":"claude"}`,
		`{"at_ms":1700000002000,"provider":"anthropic","model":"unlisted-model","input_tokens":50,"output_tokens":10,"agent":"curl"}`,
		`{"at_ms":1700000003000,"provider":"openai","model":"m","input_tokens":1,"authorization":"secret"}`,
		oversizeLine,
		`not-json`,
		`{"at_ms":1700000004000,"provider":"anthropic","model":"claude-test-1"`, // incomplete trailing line
	}, "\n")
	if err := os.WriteFile(wirePath, []byte(part1), 0o600); err != nil {
		t.Fatal(err)
	}

	res1, err := s.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		t.Fatalf("IngestWireJSONL part1: %v", err)
	}
	if res1.Ingested != 2 || res1.SkippedForbidden != 1 || res1.SkippedOversize != 1 || res1.SkippedMalformed != 1 {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// Re-ingesting without changes is a no-op.
	resRepeat, err := s.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		t.Fatalf("IngestWireJSONL repeat: %v", err)
	}
	if resRepeat.Ingested != 0 || resRepeat.Duplicates != 0 {
		t.Fatalf("expected no-op on repeat, got %+v", resRepeat)
	}

	// Complete the trailing line and append.
	f, err := os.OpenFile(wirePath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`,"input_tokens":500,"output_tokens":50}` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	res2, err := s.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		t.Fatalf("IngestWireJSONL part2: %v", err)
	}
	if res2.Ingested != 1 {
		t.Fatalf("expected 1 ingested from completed line, got %+v", res2)
	}

	// Verify pricing of claude-test-1 (1M input at $1/M = 1e12 pico) vs unlisted-model (priced=0).
	if got := q1(t, s, `SELECT priced || '|' || cost_pico FROM wire_events WHERE request_id = 'r1'`); got != "1|1000000000000" {
		t.Errorf("priced row = %s, want 1|1000000000000", got)
	}
	if got := q1(t, s, `SELECT priced || '|' || cost_pico FROM wire_events WHERE agent = 'curl'`); got != "0|0" {
		t.Errorf("unlisted row = %s, want 0|0", got)
	}

	// Rotation / truncation resets offset and deduplicates via INSERT OR IGNORE.
	rotated := strings.Join([]string{
		`{"at_ms":1700000001000,"provider":"anthropic","model":"claude-test-1","request_id":"r1","input_tokens":1000000,"output_tokens":0,"agent":"claude"}`,
		`{"at_ms":1700000005000,"provider":"anthropic","model":"claude-test-1","request_id":"r2","input_tokens":200,"output_tokens":20,"agent":"pi"}`,
		"",
	}, "\n")
	if err := os.WriteFile(wirePath, []byte(rotated), 0o600); err != nil {
		t.Fatal(err)
	}
	resRot, err := s.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		t.Fatalf("IngestWireJSONL rotated: %v", err)
	}
	if resRot.Ingested != 1 || resRot.Duplicates != 1 {
		t.Fatalf("rotated res = %+v, want ingested=1 duplicates=1", resRot)
	}

	// Per-path cursor isolation: ingesting a second file does not clobber wirePath's cursor.
	otherPath := filepath.Join(dir, "other.jsonl")
	if err := os.WriteFile(otherPath, []byte(`{"at_ms":1700000006000,"provider":"openai","model":"m","input_tokens":10}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resOther, err := s.IngestWireJSONL(ctx, otherPath)
	if err != nil || resOther.Ingested != 1 {
		t.Fatalf("otherPath res = %+v err = %v", resOther, err)
	}
	if got := q1(t, s, `SELECT count(*) FROM meta WHERE key LIKE 'wire_cursor:%'`); got != "2" {
		t.Errorf("expected 2 separate wire_cursor keys, got %s", got)
	}
}

func TestReconcileWireEventsAndCoverageSummary(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Seed two transcript facts:
	// f1: request_id = "req_exact"
	// f2: no request_id, model = "claude-test-1", at = t0 + 10s, input = 200, output = 30
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	t1 := t0
	t2 := t0.Add(10 * time.Second)
	ev1 := rsp{run: k, id: "m1", model: "claude-test-1", at: t1, in: ip(100), out: ip(10), terminal: true}.ev()
	ev1.RequestID = "req_exact"
	apply(t, s, c,
		rl(ev1),
		rl(rsp{run: k, id: "m2", model: "claude-test-1", at: t2, in: ip(200), out: ip(30), terminal: true}.ev()),
	)
	beforeSnap := snap(t, s)

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := []string{
		// 1. Matches f1 by request_id.
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-test-1","request_id":"req_exact","input_tokens":100,"output_tokens":10,"agent":"claude"}`, t1.UnixMilli()),
		// 2. Duplicate wire observation for same req_exact: must NOT double-match f1 (stays unlogged).
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-test-1","request_id":"req_exact","pid":99,"input_tokens":100,"output_tokens":10,"agent":"claude"}`, t1.UnixMilli()+1),
		// 3. Matches f2 by heuristic (+2s within ±5s, same model/in/out).
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-test-1","input_tokens":200,"output_tokens":30,"agent":"claude"}`, t2.Add(2*time.Second).UnixMilli()),
		// 4. Unlogged priced call (e.g. ad-hoc curl script, 1M input = $1.00).
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-test-1","input_tokens":1000000,"output_tokens":0,"agent":"curl"}`, t2.Add(30*time.Second).UnixMilli()),
		// 5. Unlogged unpriced call.
		fmt.Sprintf(`{"at_ms":%d,"provider":"openai","model":"unlisted-m","input_tokens":50,"output_tokens":5,"agent":"python"}`, t2.Add(40*time.Second).UnixMilli()),
	}
	if err := os.WriteFile(wirePath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}

	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 1 || rec.MatchedHeuristic != 1 || rec.UnloggedTotal != 3 {
		t.Fatalf("unexpected reconcile result: %+v", rec)
	}

	// Verify facts, minute_usage, run_totals were untouched.
	if afterSnap := snap(t, s); !reflect.DeepEqual(afterSnap, beforeSnap) {
		t.Errorf("ReconcileWireEvents mutated transcript tables!\nbefore: %+v\nafter:  %+v", beforeSnap, afterSnap)
	}

	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil || !v.OK {
		t.Fatalf("Verify after reconcile: ok=%v err=%v diffs=%+v", v.OK, err, v.Differences)
	}

	// Coverage summary on Reader and Store.
	sumR, err := r.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatalf("Reader.WireCoverageSummary: %v", err)
	}
	sumS, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatalf("Store.WireCoverageSummary: %v", err)
	}
	if !reflect.DeepEqual(sumR, sumS) {
		t.Fatalf("Reader vs Store summary mismatch: %+v vs %+v", sumR, sumS)
	}
	if sumR.Total != 5 || sumR.Matched != 2 || sumR.MatchedRequestID != 1 || sumR.MatchedHeuristic != 1 || sumR.Unlogged != 3 {
		t.Fatalf("unexpected summary counts: %+v", sumR)
	}
	if sumR.CoveragePct != 40.0 {
		t.Errorf("coverage_pct = %v, want 40.0", sumR.CoveragePct)
	}
	if sumR.UnloggedCostPico != 1_000_120_000_000 || sumR.UnloggedUSD != 1.00012 || sumR.UnpricedUnlogged != 1 {
		t.Errorf("unexpected unlogged cost/unpriced: %+v", sumR)
	}
	if len(sumR.ByAgent) != 3 || len(sumR.ByProvider) != 2 || len(sumR.ByModel) != 2 {
		t.Errorf("unexpected breakdown lengths: agent=%d prov=%d model=%d", len(sumR.ByAgent), len(sumR.ByProvider), len(sumR.ByModel))
	}

	// Empty window reports 0.0% coverage.
	empty, err := r.WireCoverageSummary(ctx, t2.Add(time.Hour).UnixMilli(), t2.Add(2*time.Hour).UnixMilli())
	if err != nil {
		t.Fatalf("empty window summary: %v", err)
	}
	if empty.Total != 0 || empty.CoveragePct != 0.0 {
		t.Errorf("expected 0 total and 0.0%% coverage, got %+v", empty)
	}
}

func TestReconcileWireEventsCachedInputAndStreamingDuration(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Simulate a Pi GitHub Copilot transcript fact: input is uncached (5000), cache_read is 90000,
	// and timestamp is recorded at response completion (25.2s after request start).
	c := fileCursor(t, s, event.Pi, "/pi/copilot.jsonl", "ws", "s1", "", false)
	tStart := time.Date(2026, 12, 8, 2, 0, 0, 0, time.UTC)
	tEnd := tStart.Add(25200 * time.Millisecond)
	apply(t, s, c, rl(rsp{
		run:      event.RunKey{Harness: event.Pi, Session: "s1"},
		id:       "pi:copilot-1",
		model:    "gemini-4-neon",
		at:       tEnd,
		in:       ip(5000),
		cr:       ip(90000),
		out:      ip(320),
		terminal: true,
	}.ev()))

	// Wire event from Copilot reports prompt_tokens = 95000 (uncached + cached),
	// cache_read_tokens = 90000, at_ms = request start, duration_ms = 25000.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	line := fmt.Sprintf(
		`{"at_ms":%d,"provider":"github-copilot","model":"gemini-4-neon","request_id":"00000-uuid-1","input_tokens":95000,"output_tokens":320,"cache_read_tokens":90000,"duration_ms":25000,"agent":"pi"}`+"\n",
		tStart.UnixMilli(),
	)
	if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedHeuristic != 1 || rec.UnloggedTotal != 0 {
		t.Fatalf("expected cached-input + streaming-duration heuristic match, got %+v", rec)
	}
}

func TestUnloggedWireSummaryAndPerformance(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	baseTime := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	base := baseTime.UnixMilli()
	// Seed one matching fact so ReconcileWireEvents marks req-ok-1 matched.
	c := fileCursor(t, s, event.Pi, "/pi/unlogged.jsonl", "ws", "s1", "", false)
	apply(t, s, c, rl(rsp{
		run:      event.RunKey{Harness: event.Pi, Session: "s1"},
		id:       "pi:matched-1",
		model:    "gemini-4-neon",
		at:       baseTime.Add(2400 * time.Millisecond),
		in:       ip(1000),
		cr:       ip(9000),
		out:      ip(200),
		terminal: true,
	}.ev()))

	lines := strings.Join([]string{
		fmt.Sprintf(`{"at_ms":%d,"provider":"github-copilot","model":"gemini-4-neon","request_id":"req-ok-1","http_status":200,"input_tokens":10000,"output_tokens":200,"cache_read_tokens":9000,"ttft_ms":400,"duration_ms":2400,"agent":"pi"}`, base),
		fmt.Sprintf(`{"at_ms":%d,"provider":"github-copilot","model":"gemini-4-neon","request_id":"req-ok-2","http_status":200,"input_tokens":2000,"output_tokens":400,"cache_read_tokens":8000,"ttft_ms":800,"duration_ms":4800,"agent":"pi"}`, base+10000),
		fmt.Sprintf(`{"at_ms":%d,"provider":"github-copilot","model":"gemini-4-neon","request_id":"req-429","http_status":429,"input_tokens":0,"output_tokens":0,"ttft_ms":0,"duration_ms":350,"agent":"pi"}`, base+20000),
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req-503","http_status":503,"input_tokens":0,"output_tokens":0,"ttft_ms":0,"duration_ms":1200,"agent":"claude"}`, base+30000),
	}, "\n") + "\n"

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}

	unlogged, err := s.UnloggedWireSummary(ctx, base, base+60000)
	if err != nil {
		t.Fatalf("UnloggedWireSummary: %v", err)
	}
	if unlogged.Requests != 3 {
		t.Fatalf("expected 3 unlogged requests (excluding matched req-ok-1), got %d", unlogged.Requests)
	}

	perf, err := s.WirePerformanceSummary(ctx, base, base+60000, "", "")
	if err != nil {
		t.Fatalf("WirePerformanceSummary: %v", err)
	}
	if perf.Grain != "ebpf_wire" {
		t.Fatalf("expected grain ebpf_wire, got %q", perf.Grain)
	}
	if perf.TotalRequests != 4 || perf.OKRequests != 2 || perf.ErrorRequests != 2 || perf.HTTP429Count != 1 || perf.HTTP5xxCount != 1 {
		t.Fatalf("unexpected totals: %+v", perf)
	}
	if perf.WastedRetryMS != 1550 {
		t.Fatalf("expected WastedRetryMS=1550, got %d", perf.WastedRetryMS)
	}
	if len(perf.Rows) != 2 {
		t.Fatalf("expected 2 model rows, got %d", len(perf.Rows))
	}
	cop := perf.Rows[0]
	if cop.Provider != "github-copilot" || cop.P50TTFTMS == nil || *cop.P50TTFTMS != 400 || cop.P95TTFTMS == nil || *cop.P95TTFTMS != 800 {
		t.Fatalf("unexpected copilot row: %+v", cop)
	}
	if cop.CacheHitPct == nil || *cop.CacheHitPct < 94.4 || *cop.CacheHitPct > 94.5 {
		t.Fatalf("expected ~94.44%% cache hit (17000/18000), got %v", cop.CacheHitPct)
	}
}

func TestWirePerformanceSummary_InclusiveVsAdditiveCacheHitPct(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()

	base := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	lines := strings.Join([]string{
		// Inclusive provider (github-copilot): input_tokens=8000 includes cache_read_tokens=8000 -> 100% cache hit.
		fmt.Sprintf(`{"at_ms":%d,"provider":"github-copilot","model":"gpt-5","request_id":"r-cop","http_status":200,"input_tokens":8000,"output_tokens":100,"cache_read_tokens":8000,"ttft_ms":100,"duration_ms":500}`, base),
		// Additive provider (anthropic): input_tokens=2000 + cache_read_tokens=8000 = 10000 -> 80% cache hit.
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-test-1","request_id":"r-ant","http_status":200,"input_tokens":2000,"output_tokens":100,"cache_read_tokens":8000,"ttft_ms":100,"duration_ms":500}`, base+1000),
	}, "\n") + "\n"
	wirePath := filepath.Join(t.TempDir(), "wire-usage.jsonl")
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatal(err)
	}
	perf, err := s.WirePerformanceSummary(ctx, base, base+10000, "", "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, r := range perf.Rows {
		if r.CacheHitPct != nil {
			got[r.Provider] = *r.CacheHitPct
		}
	}
	if got["github-copilot"] != 100.0 {
		t.Fatalf("github-copilot CacheHitPct = %v, want 100.0", got["github-copilot"])
	}
	if got["anthropic"] != 80.0 {
		t.Fatalf("anthropic CacheHitPct = %v, want 80.0", got["anthropic"])
	}
}

func TestWirePerformanceSummaryNullableTiming(t *testing.T) {
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	ctx := context.Background()

	baseTime := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	base := baseTime.UnixMilli()

	// Non-streaming or error wire events omit ttft_ms and/or duration_ms, storing SQL NULL.
	lines := strings.Join([]string{
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req-null-both","http_status":200,"input_tokens":100,"output_tokens":50,"agent":"claude"}`, base),
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req-null-ttft","http_status":200,"input_tokens":100,"output_tokens":50,"duration_ms":1000,"agent":"claude"}`, base+1000),
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req-null-err","http_status":502,"input_tokens":0,"output_tokens":0,"agent":"claude"}`, base+2000),
		fmt.Sprintf(`{"at_ms":%d,"provider":"anthropic","model":"claude-sonnet-4-5","request_id":"req-full","http_status":200,"input_tokens":100,"output_tokens":50,"ttft_ms":200,"duration_ms":1200,"agent":"claude"}`, base+3000),
	}, "\n") + "\n"

	wirePath := filepath.Join(dir, "wire-nullable.jsonl")
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}

	perf, err := s.WirePerformanceSummary(ctx, base, base+10000, "", "")
	if err != nil {
		t.Fatalf("WirePerformanceSummary with NULL timing: %v", err)
	}
	if perf.TotalRequests != 4 || perf.OKRequests != 3 || perf.ErrorRequests != 1 || perf.HTTP5xxCount != 1 {
		t.Fatalf("unexpected totals: %+v", perf)
	}
	if len(perf.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(perf.Rows))
	}
	row := perf.Rows[0]
	if row.P50TTFTMS == nil || *row.P50TTFTMS != 200 {
		t.Fatalf("expected P50TTFTMS=200 (only non-null/positive TTFT), got %v", row.P50TTFTMS)
	}
	if row.P50DurationMS == nil || *row.P50DurationMS != 1000 {
		t.Fatalf("expected P50DurationMS=1000, got %v", row.P50DurationMS)
	}
}

func explainPlan(t *testing.T, s *Store, query string, args ...any) string {
	t.Helper()
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		lines = append(lines, detail)
	}
	return strings.Join(lines, "\n")
}

func TestReconcileWireEventsQueryPlansUseIndexes(t *testing.T) {
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	p1 := explainPlan(t, s, `SELECT r.fact_id
FROM requests r
WHERE r.request_id = ?
  AND r.fact_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = r.fact_id)
ORDER BY r.fact_id ASC`, "req_123")
	if !strings.Contains(p1, "requests_request_id") {
		t.Errorf("Pass 1 query plan does not use requests_request_id index:\n%s", p1)
	}

	p2 := explainPlan(t, s, `SELECT f.id
FROM facts f
WHERE f.at_ms IS NOT NULL
  AND f.at_ms >= ? AND f.at_ms <= ?
  AND (lower(f.model) = lower(?) OR lower(f.wire_model) = lower(?))
  AND (
    COALESCE(f.input, 0) = ?
    OR (COALESCE(f.input, 0) + COALESCE(f.cache_read, 0) = ? AND COALESCE(f.cache_read, 0) = ?)
  )
  AND COALESCE(f.output, 0) = ?
  AND NOT EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = f.id)
ORDER BY ABS(f.at_ms - ?) ASC, f.id ASC`, int64(1000), int64(20000), "claude-test-1", "claude-test-1", int64(100), int64(100), int64(0), int64(20), int64(10000))
	if !strings.Contains(p2, "facts_at_ms") {
		t.Errorf("Pass 2 query plan does not use facts_at_ms index:\n%s", p2)
	}

	p3 := explainPlan(t, s, `SELECT event_id
FROM wire_events
WHERE request_id != '' AND request_id = ? AND matched_fact_id IS NULL AND reconcile_checked = 1
ORDER BY at_ms ASC, event_id ASC`, "req_123")
	if !strings.Contains(p3, "wire_events_request_id") {
		t.Errorf("Phase B Delta Pass 1 query plan does not use wire_events_request_id index:\n%s", p3)
	}

	p4 := explainPlan(t, s, `SELECT event_id, at_ms, COALESCE(duration_ms, 0), model, input_tokens, cache_read_tokens, output_tokens
FROM wire_events INDEXED BY wire_events_unmatched
WHERE matched_fact_id IS NULL AND reconcile_checked = 1
  AND at_ms >= ? AND at_ms <= ?
ORDER BY ABS(at_ms - ?) ASC, event_id ASC`, int64(1000), int64(20000), int64(10000))
	if !strings.Contains(p4, "wire_events_unmatched") {
		t.Errorf("Phase B Delta Pass 2 query plan does not use wire_events_unmatched index:\n%s", p4)
	}
}

func TestReconcileWireEventsScaleAndIncremental(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Seed 2,000 facts + 2,000 requests + 1,000 unmatched wire events (representing pi subagents
	// with no transcripts) so a full-scan regression would be orders of magnitude slower.
	base := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC).UnixMilli()
	if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		if _, err := tx.ExecContext(ctx, `INSERT INTO runs (id, harness, session_id, agent_id, role, workspace) VALUES (1, 'claude', 's-scale', '', 'main', 'ws')`); err != nil {
			return false, err
		}
		fStmt, err := tx.PrepareContext(ctx, `INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model, input, output, cache_read, priced, catalog_revision) VALUES ('claude', ?, 1, 'ws', 'main', ?, 'claude-test-1', 'claude-test-1', ?, ?, 0, 1, 'r1')`)
		if err != nil {
			return false, err
		}
		defer fStmt.Close()
		rStmt, err := tx.PrepareContext(ctx, `INSERT INTO requests (harness, request_id, fact_id, twin, at_ms, model) VALUES ('claude', ?, ?, 1, ?, 'claude-test-1')`)
		if err != nil {
			return false, err
		}
		defer rStmt.Close()
		for i := 0; i < 2000; i++ {
			at := base + int64(i)*1000
			res, err := fStmt.ExecContext(ctx, fmt.Sprintf("resp-%d", i), at, 100+i, 20)
			if err != nil {
				return false, err
			}
			fid, _ := res.LastInsertId()
			if _, err := rStmt.ExecContext(ctx, fmt.Sprintf("req-fact-%d", i), fid, at); err != nil {
				return false, err
			}
		}
		wStmt, err := tx.PrepareContext(ctx, `INSERT INTO wire_events (event_id, at_ms, provider, model, request_id, input_tokens, output_tokens, timing_grain, ingested_at_ms) VALUES (?, ?, 'anthropic', 'claude-test-1', ?, ?, ?, 'ebpf_wire', ?)`)
		if err != nil {
			return false, err
		}
		defer wStmt.Close()
		for i := 0; i < 1000; i++ {
			at := base + int64(i)*1000 + 500
			reqID := fmt.Sprintf("req-unmatched-%d", i)
			if i == 0 {
				reqID = "req-fact-1999" // matches Pass 1
			}
			if _, err := wStmt.ExecContext(ctx, fmt.Sprintf("ev-%04d", i), at, reqID, 90000+i, 77, base); err != nil {
				return false, err
			}
		}
		// One event that will only match later when a delayed fact arrives via request_id.
		if _, err := wStmt.ExecContext(ctx, "ev-late-req", base+5000000, "req-late-1", 555, 44, base); err != nil {
			return false, err
		}
		// One event that will only match later when a delayed fact arrives via heuristic.
		if _, err := wStmt.ExecContext(ctx, "ev-late-heur", base+6000000, "", 777, 88, base); err != nil {
			return false, err
		}
		return true, nil
	}); err != nil {
		t.Fatalf("seed scale data: %v", err)
	}

	start := time.Now()
	rec1, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents #1: %v", err)
	}
	if rec1.MatchedRequestID != 1 || rec1.UnloggedTotal != 1001 {
		t.Fatalf("pass #1 = %+v, want MatchedRequestID=1 UnloggedTotal=1001", rec1)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("ReconcileWireEvents #1 took %v, want < 5s", elapsed)
	}
	if got := q1(t, s, `SELECT value FROM meta WHERE key = 'wire_reconcile_max_fact_id'`); got != "2000" {
		t.Errorf("wire_reconcile_max_fact_id = %q, want 2000", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM wire_events WHERE matched_fact_id IS NULL AND reconcile_checked = 1`); got != "1001" {
		t.Errorf("reconcile_checked unmatched = %s, want 1001", got)
	}

	// Second pass with no new facts and no new wire events must be a fast no-op
	// and must not bump generation.
	gBefore := gen(t, s)
	start2 := time.Now()
	rec2, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents #2: %v", err)
	}
	if rec2.MatchedRequestID != 0 || rec2.MatchedHeuristic != 0 || rec2.UnloggedTotal != 1001 {
		t.Fatalf("pass #2 = %+v, want 0 matches and 1001 unlogged", rec2)
	}
	if gen(t, s) != gBefore {
		t.Errorf("no-op ReconcileWireEvents bumped generation: %d -> %d", gBefore, gen(t, s))
	}
	if elapsed := time.Since(start2); elapsed > 200*time.Millisecond {
		t.Errorf("no-op ReconcileWireEvents #2 took %v, want < 200ms", elapsed)
	}

	// Now ingest two late transcript facts (one matching by request_id, one by heuristic)
	// and verify incremental delta reconciliation still matches the previously checked events.
	if err := s.write(ctx, func(tx *sql.Tx) (bool, error) {
		res1, err := tx.ExecContext(ctx, `INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model, input, output, cache_read, priced, catalog_revision) VALUES ('claude', 'resp-late-req', 1, 'ws', 'main', ?, 'claude-test-1', 'claude-test-1', 555, 44, 0, 1, 'r1')`, base+5000100)
		if err != nil {
			return false, err
		}
		fid1, _ := res1.LastInsertId()
		if _, err := tx.ExecContext(ctx, `INSERT INTO requests (harness, request_id, fact_id, twin, at_ms, model) VALUES ('claude', 'req-late-1', ?, 1, ?, 'claude-test-1')`, fid1, base+5000100); err != nil {
			return false, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO facts (harness, response_id, run_id, workspace, role, at_ms, model, wire_model, input, output, cache_read, priced, catalog_revision) VALUES ('claude', 'resp-late-heur', 1, 'ws', 'main', ?, 'claude-test-1', 'claude-test-1', 777, 88, 0, 1, 'r1')`, base+6000200); err != nil {
			return false, err
		}
		return true, nil
	}); err != nil {
		t.Fatalf("insert late facts: %v", err)
	}

	rec3, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents #3: %v", err)
	}
	if rec3.MatchedRequestID != 1 || rec3.MatchedHeuristic != 1 || rec3.UnloggedTotal != 999 {
		t.Fatalf("pass #3 = %+v, want MatchedRequestID=1 MatchedHeuristic=1 UnloggedTotal=999", rec3)
	}
}

func TestMigrateV10ToV11(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: true}.ev()),
	)
	before := snap(t, s)
	g := gen(t, s)
	s.Close()

	// Downgrade to schema 10: drop the v11 indexes and reconcile_checked column, set user_version = 10.
	path := filepath.Join(dir, FileName)
	rawDB(t, path,
		`DROP INDEX IF EXISTS requests_request_id`,
		`DROP INDEX IF EXISTS facts_at_ms`,
		`DROP INDEX IF EXISTS wire_events_unmatched`,
		`DROP INDEX IF EXISTS wire_events_unchecked`,
		`ALTER TABLE wire_events DROP COLUMN reconcile_checked`,
		`PRAGMA user_version = 10`,
	)

	// Pre-v11 read-only open is refused when SchemaVersion >= 12.
	if _, err := OpenReadOnly(ctx, dir, cat); err == nil {
		t.Fatal("reader opened a schema 10 ledger")
	}

	// Reopening read-write migrates v10 -> v11.
	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if wantGen := g + int64(SchemaVersion-10); gen(t, s) != wantGen {
		t.Errorf("generation = %d, want %d", gen(t, s), wantGen)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v10"); err != nil {
		t.Errorf("backup .bak-v10 missing: %v", err)
	}
	for _, idx := range []string{"requests_request_id", "facts_at_ms", "wire_events_unmatched", "wire_events_unchecked"} {
		if got := q1(t, s, fmt.Sprintf(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = '%s'`, idx)); got != "1" {
			t.Errorf("index %s missing after v10->v11 migration", idx)
		}
	}

	// Reopening is idempotent and does not bump generation again.
	g2 := gen(t, s)
	s.Close()
	s = openAt(t, dir, cat)
	if gen(t, s) != g2 {
		t.Errorf("reopen bumped generation: %d -> %d", g2, gen(t, s))
	}
}

func TestWireCoverageSummary_TranscriptCoverageAndTokenDrift(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Seed 3 local facts:
	// - m1: matched by request_id with OpenAI/Copilot combined prompt_tokens (input + cache_read) -> ZERO drift
	// - m2: matched by request_id with genuine output + input token drift -> DRIFTED
	// - m3: NOT captured on the wire at all -> TranscriptMissed
	// - m4: aborted/error zero-token turn -> excluded from TranscriptTotal/TranscriptMissed
	c := fileCursor(t, s, event.Claude, "/p/audit.jsonl", "ws", "s-audit", "", false)
	k := claudeKey("s-audit", "")
	ev1 := rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(100), cr: ip(900), out: ip(50), terminal: true}.ev()
	ev1.RequestID = "req-ok"
	ev2 := rsp{run: k, id: "m2", model: "claude-test-1", at: t0.Add(10 * time.Second), in: ip(200), out: ip(80), terminal: true}.ev()
	ev2.RequestID = "req-drift"
	ev3 := rsp{run: k, id: "m3", model: "claude-test-1", at: t0.Add(20 * time.Second), in: ip(300), out: ip(40), terminal: true}.ev()
	ev3.RequestID = "req-missed"
	ev4 := rsp{run: k, id: "m4", model: "claude-test-1", at: t0.Add(25 * time.Second), in: ip(0), cr: ip(0), out: ip(0), terminal: true}.ev()
	ev4.RequestID = "req-aborted-zero"
	apply(t, s, c, rl(ev1), rl(ev2), rl(ev3), rl(ev4))

	// Ingest 3 wire events: req-ok (exact after cache_read normalization), req-drift (drifted), plus 1 unlogged wire event.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := strings.Join([]string{
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-ok","at_ms":%d,"provider":"copilot","model":"claude-test-1","request_id":"req-ok","input_tokens":1000,"output_tokens":50,"cache_read_tokens":900,"timing_grain":"ebpf_wire","agent":"claude"}`, t0.UnixMilli()),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-drift","at_ms":%d,"provider":"anthropic","model":"claude-test-1","request_id":"req-drift","input_tokens":225,"output_tokens":100,"timing_grain":"ebpf_wire","agent":"claude"}`, t0.Add(10*time.Second).UnixMilli()),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-unlogged","at_ms":%d,"provider":"anthropic","model":"claude-test-1","request_id":"req-unlogged","input_tokens":500,"output_tokens":20,"timing_grain":"ebpf_wire","agent":"pi"}`, t0.Add(30*time.Second).UnixMilli()),
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}

	cov, err := s.WireCoverageSummary(ctx, t0.Add(-time.Second).UnixMilli(), t0.Add(60*time.Second).UnixMilli())
	if err != nil {
		t.Fatalf("WireCoverageSummary: %v", err)
	}

	// Wire -> transcript checks
	if cov.Total != 3 || cov.Matched != 2 || cov.Unlogged != 1 {
		t.Fatalf("wire->transcript = total:%d matched:%d unlogged:%d, want 3/2/1", cov.Total, cov.Matched, cov.Unlogged)
	}

	// Transcript -> wire checks
	if cov.TranscriptTotal != 3 || cov.TranscriptCaptured != 2 || cov.TranscriptMissed != 1 {
		t.Fatalf("transcript->wire = total:%d captured:%d missed:%d, want 3/2/1", cov.TranscriptTotal, cov.TranscriptCaptured, cov.TranscriptMissed)
	}
	if cov.WireCapturePct < 66.0 || cov.WireCapturePct > 67.0 {
		t.Fatalf("WireCapturePct = %.2f, want ~66.67", cov.WireCapturePct)
	}
	if len(cov.MissedByHarness) != 1 || cov.MissedByHarness[0].Key != "claude" || cov.MissedByHarness[0].Missed != 1 {
		t.Fatalf("MissedByHarness = %+v, want claude missed=1", cov.MissedByHarness)
	}
	if len(cov.MissedByModel) != 1 || cov.MissedByModel[0].Key != "claude-test-1" || cov.MissedByModel[0].Missed != 1 {
		t.Fatalf("MissedByModel = %+v, want claude-test-1 missed=1", cov.MissedByModel)
	}

	// Token drift checks: w-ok has ZERO drift (prompt_tokens=1000 == input 100 + cache_read 900); w-drift has in_delta=25, out_delta=20 -> total=45.
	if cov.TokenDriftCount != 1 || cov.TokenDriftMaxDelta != 45 {
		t.Fatalf("token drift = count:%d max:%d, want 1/45 (samples=%+v)", cov.TokenDriftCount, cov.TokenDriftMaxDelta, cov.TokenDriftSamples)
	}
	if len(cov.TokenDriftSamples) != 1 || cov.TokenDriftSamples[0].EventID != "w-drift" || cov.TokenDriftSamples[0].InputDelta != 25 || cov.TokenDriftSamples[0].OutputDelta != 20 {
		t.Fatalf("TokenDriftSamples = %+v", cov.TokenDriftSamples)
	}
}

func TestPriceWireEvent_ProviderRouteAndBackfill(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := embedded(t)
	s := openAt(t, dir, cat)
	defer s.Close()

	// Ingest an unlogged github-copilot wire event using a real model in the embedded
	// provider catalog (gpt-6.1-sol) with combined prompt_tokens = input + cache_read.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	line := fmt.Sprintf(`{"schema_version":1,"event_id":"w-cop-1","at_ms":%d,"provider":"github-copilot","model":"gpt-6.1-sol","request_id":"req-cop-1","input_tokens":10000,"output_tokens":500,"cache_read_tokens":8000,"timing_grain":"ebpf_wire","agent":"pi"}`+"\n", t0.UnixMilli())
	if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}

	cov, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatalf("WireCoverageSummary: %v", err)
	}
	if cov.UnpricedUnlogged != 0 || cov.UnloggedCostPico <= 0 {
		t.Fatalf("expected github-copilot wire event to be priced via PriceRoute, got unpriced=%d cost_pico=%d", cov.UnpricedUnlogged, cov.UnloggedCostPico)
	}

	// Simulate an older unpriced row (from before PriceRoute support) and verify RepriceUnpricedWireEvents backfills it.
	if _, err := s.db.ExecContext(ctx, `UPDATE wire_events SET priced = 0, cost_pico = 0, rate_id = '' WHERE event_id = 'w-cop-1'`); err != nil {
		t.Fatal(err)
	}
	var genBefore int64
	if err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&genBefore); err != nil {
		t.Fatal(err)
	}
	n, err := s.RepriceUnpricedWireEvents(ctx)
	if err != nil {
		t.Fatalf("RepriceUnpricedWireEvents: %v", err)
	}
	if n != 1 {
		t.Fatalf("RepriceUnpricedWireEvents updated %d rows, want 1", n)
	}
	var genAfter int64
	if err := s.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&genAfter); err != nil {
		t.Fatal(err)
	}
	if genAfter <= genBefore {
		t.Fatalf("generation after RepriceUnpricedWireEvents = %d, want > %d", genAfter, genBefore)
	}
	cov2, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatalf("WireCoverageSummary after backfill: %v", err)
	}
	if cov2.UnpricedUnlogged != 0 || cov2.UnloggedCostPico != cov.UnloggedCostPico {
		t.Fatalf("backfilled cost_pico = %d (unpriced=%d), want %d (unpriced=0)", cov2.UnloggedCostPico, cov2.UnpricedUnlogged, cov.UnloggedCostPico)
	}
}

func TestReconcileWireEvents_PiRequestIDExactMatch(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := embedded(t)
	s := openAt(t, dir, cat)
	defer s.Close()

	// Apply a pi github-copilot response carrying RequestID from providerResponse.headers['x-request-id'].
	c := fileCursor(t, s, event.Pi, "/p/pi-reqid.jsonl", "ws", "pi-s1", "", false)
	ev := rsp{
		run:      event.RunKey{Harness: event.Pi, Session: "pi-s1"},
		id:       "pi-s1:m1",
		model:    "gpt-6.1-sol",
		at:       t0,
		in:       ip(2000),
		cr:       ip(8000),
		out:      ip(500),
		terminal: true,
	}.ev()
	ev.OtherProvider = "github-copilot"
	ev.RequestID = "00000-b22b9ae0-8824-4920-87f5-c661df276764"
	apply(t, s, c, rl(ev))

	// Ingest a wire event with the exact same x-request-id and intentionally different timestamp
	// (>5m away) so ONLY exact request_id matching (not heuristic) can link them.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	line := fmt.Sprintf(`{"schema_version":1,"event_id":"w-pi-exact","at_ms":%d,"provider":"github-copilot","model":"gpt-6.1-sol","request_id":"00000-b22b9ae0-8824-4920-87f5-c661df276764","input_tokens":10000,"output_tokens":500,"cache_read_tokens":8000,"timing_grain":"ebpf_wire","agent":"pi"}`+"\n", t0.Add(10*time.Minute).UnixMilli())
	if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 1 || rec.MatchedHeuristic != 0 || rec.UnloggedTotal != 0 {
		t.Fatalf("ReconcileWireEvents = %+v, want MatchedRequestID=1 MatchedHeuristic=0 UnloggedTotal=0", rec)
	}

	// Verify ledger integrity rules remain clean with pi rows in requests.
	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !v.OK {
		t.Fatalf("Verify not OK: %+v", v.Differences)
	}
}

func openRouterPiLine(id, responseID string, at time.Time, in, out int64) []byte {
	responsePart := ""
	if responseID != "" {
		responsePart = `,"responseId":"` + responseID + `"`
	}
	return []byte(fmt.Sprintf(`{"type":"message","id":"%s","timestamp":%q,"message":{"role":"assistant","provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","stopReason":"stop","usage":{"input":%d,"output":%d}%s,"providerResponse":{"captured":true,"status":200,"headers":{}}}}`,
		id, at.Format(time.RFC3339Nano), in, out, responsePart))
}

func TestReconcileWireEvents_OpenRouterResponseIDExactMatch(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	const gen = "gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt"
	c := fileCursor(t, s, event.Pi, "/p/pi-or.jsonl", "ws", "pi-or", "", false)
	piCtx := event.FileContext{Harness: event.Pi, Session: "pi-or"}
	l := extract.PiLine(piCtx, openRouterPiLine("m1", gen, t0, 10000, 500))
	if len(l.Responses) != 1 || l.Responses[0].RequestID != gen {
		t.Fatalf("PiLine response = %+v", l)
	}
	apply(t, s, c, l)
	beforeSnap := snap(t, s)

	var factID int64
	if err := s.db.QueryRow(`SELECT fact_id FROM requests WHERE harness = 'pi' AND request_id = ?`, gen).Scan(&factID); err != nil {
		t.Fatalf("requests row for generation ID: %v", err)
	}
	if factID == 0 {
		t.Fatal("requests.fact_id is zero")
	}

	// Wire observation 24 hours away: only exact request_id matching can link these.
	wireAt := t0.Add(24 * time.Hour)
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	line := fmt.Sprintf(`{"schema_version":1,"at_ms":%d,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":%q,"input_tokens":10000,"output_tokens":500,"timing_grain":"ebpf_wire","host":"openrouter.ai","path":"/api/v1/chat/completions"}`+"\n", wireAt.UnixMilli(), gen)
	if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 1 || rec.MatchedHeuristic != 0 || rec.UnloggedTotal != 0 {
		t.Fatalf("ReconcileWireEvents = %+v, want MatchedRequestID=1 MatchedHeuristic=0 UnloggedTotal=0", rec)
	}
	if got := q1(t, s, `SELECT match_method FROM wire_events WHERE matched_fact_id = ?`, factID); got != "request_id" {
		t.Fatalf("match_method = %q, want request_id", got)
	}
	if afterSnap := snap(t, s); !reflect.DeepEqual(afterSnap, beforeSnap) {
		t.Errorf("ReconcileWireEvents mutated transcript tables!\nbefore: %+v\nafter:  %+v", beforeSnap, afterSnap)
	}

	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil || !v.OK {
		t.Fatalf("Verify: ok=%v err=%v diffs=%+v", v.OK, err, v.Differences)
	}
}

func TestReconcileWireEvents_OpenRouterDuplicateGenerationIDs(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	const gen = "gen-1765000100-ZyXwVu9876543210TsRqPoNmLkJiHg"
	// Forked/copied Pi sessions report the same generation ID; requests keeps the first fact only.
	c1 := fileCursor(t, s, event.Pi, "/p/pi-fork-1.jsonl", "ws", "pi-fork-1", "", false)
	c2 := fileCursor(t, s, event.Pi, "/p/pi-fork-2.jsonl", "ws", "pi-fork-2", "", false)
	l1 := extract.PiLine(event.FileContext{Harness: event.Pi, Session: "pi-fork-1"}, openRouterPiLine("m1", gen, t0, 10000, 500))
	l2 := extract.PiLine(event.FileContext{Harness: event.Pi, Session: "pi-fork-2"}, openRouterPiLine("m1", gen, t0, 10000, 500))
	apply(t, s, c1, l1)
	apply(t, s, c2, l2)

	var firstFactID int64
	if err := s.db.QueryRow(`SELECT fact_id FROM requests WHERE harness = 'pi' AND request_id = ?`, gen).Scan(&firstFactID); err != nil {
		t.Fatalf("requests row: %v", err)
	}
	if got := q1(t, s, `SELECT count(*) FROM requests WHERE harness = 'pi' AND request_id = ?`, gen); got != "1" {
		t.Fatalf("requests rows for duplicate generation ID = %s, want 1", got)
	}

	// Two wire observations with the same generation ID, far outside the heuristic window.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := []string{
		fmt.Sprintf(`{"event_id":"w-or-1","at_ms":%d,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":%q,"input_tokens":10000,"output_tokens":500}`, t0.Add(24*time.Hour).UnixMilli(), gen),
		fmt.Sprintf(`{"event_id":"w-or-2","at_ms":%d,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":%q,"input_tokens":10000,"output_tokens":500}`, t0.Add(25*time.Hour).UnixMilli(), gen),
		// Legacy empty request_id row: stays unlogged rather than guessed.
		fmt.Sprintf(`{"event_id":"w-legacy","at_ms":%d,"provider":"openrouter","model":"legacy-model","input_tokens":7,"output_tokens":3}`, t0.Add(26*time.Hour).UnixMilli()),
	}
	if err := os.WriteFile(wirePath, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 1 || rec.MatchedHeuristic != 0 || rec.UnloggedTotal != 2 {
		t.Fatalf("ReconcileWireEvents = %+v, want MatchedRequestID=1 MatchedHeuristic=0 UnloggedTotal=2", rec)
	}
	if got := q1(t, s, `SELECT event_id FROM wire_events WHERE matched_fact_id = ?`, firstFactID); got != "w-or-1" {
		t.Fatalf("matched event_id = %q, want w-or-1 (first unclaimed)", got)
	}
	if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w-or-2'`); got != "0" {
		t.Fatalf("duplicate wire event matched fact %s, want unmatched", got)
	}
	if got := q1(t, s, `SELECT COALESCE(matched_fact_id, 0) FROM wire_events WHERE event_id = 'w-legacy'`); got != "0" {
		t.Fatalf("legacy empty-ID wire event matched fact %s, want unmatched", got)
	}
}

func TestWireEventIDDeterminismIncludesOpenRouterRequestID(t *testing.T) {
	withID := `{"at_ms":1700000000123,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":"gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt","input_tokens":100,"output_tokens":20}`
	withoutID := `{"at_ms":1700000000123,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":"","input_tokens":100,"output_tokens":20}`
	a, err := ParseWireEventLine([]byte(withID))
	if err != nil {
		t.Fatalf("ParseWireEventLine: %v", err)
	}
	again, err := ParseWireEventLine([]byte(withID))
	if err != nil {
		t.Fatalf("ParseWireEventLine repeat: %v", err)
	}
	b, err := ParseWireEventLine([]byte(withoutID))
	if err != nil {
		t.Fatalf("ParseWireEventLine empty id: %v", err)
	}
	if len(a.EventID) != 32 || a.EventID != again.EventID {
		t.Fatalf("event_id not deterministic: %q vs %q", a.EventID, again.EventID)
	}
	if a.EventID == b.EventID {
		t.Fatalf("event_id ignored request_id: %q", a.EventID)
	}
}

func TestReconcileWireEvents_OpenRouterConflictingIDsNoHeuristicMatch(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, testCatalog(t, "r1", "1"))
	defer s.Close()

	const genA = "gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt"
	const genB = "gen-1765000200-MnOpQrStUvWxYz0123456789AbCdEf"
	c := fileCursor(t, s, event.Pi, "/p/pi-conflict.jsonl", "ws", "pi-conflict", "", false)
	l := extract.PiLine(event.FileContext{Harness: event.Pi, Session: "pi-conflict"}, openRouterPiLine("m1", genA, t0, 10000, 500))
	apply(t, s, c, l)

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	line := fmt.Sprintf(`{"event_id":"w-conflict","at_ms":%d,"provider":"openrouter","model":"deepseek/deepseek-v4.1-flash-1214","request_id":%q,"input_tokens":10000,"output_tokens":500}`, t0.Add(time.Second).UnixMilli(), genB)
	if err := os.WriteFile(wirePath, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 0 || rec.MatchedHeuristic != 0 || rec.UnloggedTotal != 1 {
		t.Fatalf("ReconcileWireEvents = %+v, want no match (conflicting generation IDs)", rec)
	}
}

func TestReconcileWireEvents_BedrockEventStreamPricingAndRequestID(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))
	defer s.Close()

	// Seed a Bedrock fact with a matching request record (x-amzn-requestid).
	c := fileCursor(t, s, event.Pi, "/p/bedrock-session.jsonl", "ws", "bedrock-s1", "", false)
	in, out, cr := int64(1200), int64(340), int64(48000)
	ev := rsp{
		run:      event.RunKey{Harness: event.Pi, Session: "bedrock-s1"},
		id:       "bedrock-s1:m1",
		model:    "global.anthropic.claude-sonnet-5-5",
		at:       t0,
		in:       &in,
		out:      &out,
		cr:       &cr,
		bedrock:  true,
		terminal: true,
	}.ev()
	ev.RequestID = "amzn-req-converse-1"
	apply(t, s, c, rl(ev))

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := strings.Join([]string{
		fmt.Sprintf(`{"event_id":"w-br-1","at_ms":%d,"provider":"bedrock","model":"global.anthropic.claude-sonnet-5-5","request_id":"amzn-req-converse-1","input_tokens":1200,"output_tokens":340,"cache_read_tokens":48000,"cache_write_tokens":0,"ttft_ms":180,"duration_ms":900,"http_status":200,"agent":"pi"}`, t0.Add(500*time.Millisecond).UnixMilli()),
		fmt.Sprintf(`{"event_id":"w-br-unlogged","at_ms":%d,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"amzn-req-unlogged-2","input_tokens":5000,"output_tokens":500,"cache_read_tokens":20000,"cache_write_tokens":0,"ttft_ms":210,"duration_ms":1200,"http_status":200,"agent":"pi"}`, t0.Add(5*time.Second).UnixMilli()),
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	ing, err := s.IngestWireJSONL(ctx, wirePath)
	if err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	if ing.Ingested != 2 {
		t.Fatalf("Ingested = %d, want 2", ing.Ingested)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 1 || rec.UnloggedTotal != 1 {
		t.Fatalf("ReconcileWireEvents = %+v, want 1 exact request_id match and 1 unlogged", rec)
	}

	// Verify both Bedrock wire events were priced cleanly by the embedded Bedrock catalog.
	var pricedCount int
	var unloggedCost int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(CASE WHEN matched_fact_id IS NULL THEN cost_pico ELSE 0 END), 0) FROM wire_events WHERE priced = 1`).Scan(&pricedCount, &unloggedCost); err != nil {
		t.Fatal(err)
	}
	if pricedCount != 2 || unloggedCost <= 0 {
		t.Fatalf("pricedCount=%d unloggedCost=%d, want 2 priced Bedrock wire events with positive unlogged cost", pricedCount, unloggedCost)
	}
}

func TestReconcileWireEvents_HeuristicMatchesDotHyphenModelVersions(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Phase A Pass 2: fact exists before wire event (dot "claude-haiku-5.5" vs wire hyphen "claude-haiku-5-5").
	c := fileCursor(t, s, event.Claude, "/p/pi.jsonl", "ws", "s-dot-hyphen", "", false)
	k := claudeKey("s-dot-hyphen", "")
	ev1 := rsp{run: k, id: "m1", model: "claude-haiku-5.5", at: t0.Add(8 * time.Second), in: ip(26371), out: ip(2604), terminal: true}.ev()
	apply(t, s, c, rl(ev1))

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := strings.Join([]string{
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-phase-a","at_ms":%d,"duration_ms":8000,"provider":"github-copilot","model":"claude-haiku-5-5","request_id":"req-compaction-1","input_tokens":26371,"output_tokens":2604,"cache_read_tokens":0,"timing_grain":"ebpf_wire","agent":"pi"}`, t0.UnixMilli()),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-delta","at_ms":%d,"duration_ms":6000,"provider":"github-copilot","model":"claude-haiku-5-5","request_id":"req-compaction-2","input_tokens":41412,"output_tokens":1757,"cache_read_tokens":0,"timing_grain":"ebpf_wire","agent":"pi"}`, t0.Add(30*time.Second).UnixMilli()),
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec1, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents (pass 1): %v", err)
	}
	if rec1.MatchedHeuristic != 1 {
		t.Fatalf("pass 1 MatchedHeuristic = %d, want 1 (claude-haiku-5.5 <-> claude-haiku-5-5)", rec1.MatchedHeuristic)
	}

	// Delta Pass 2: wire event already checked, then fact arrives later without request_id.
	ev2 := rsp{run: k, id: "m2", model: "claude-haiku-5.5", at: t0.Add(36 * time.Second), in: ip(41412), out: ip(1757), terminal: true}.ev()
	apply(t, s, c, rl(ev2))

	rec2, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents (pass 2): %v", err)
	}
	if rec2.MatchedHeuristic != 1 || rec2.UnloggedTotal != 0 {
		t.Fatalf("pass 2 = %+v, want MatchedHeuristic=1 and UnloggedTotal=0", rec2)
	}
}

func TestParseWireEventLine_AntigravityProvider(t *testing.T) {
	line := `{"schema_version":1,"event_id":"w-agy-1","at_ms":1765865400150,"duration_ms":150,"provider":"antigravity","model":"gemini-3.5-pro","request_id":"req-agy-123","input_tokens":1200,"output_tokens":340,"cache_read_tokens":800,"reasoning_tokens":90,"timing_grain":"ebpf_wire","agent":"agy"}`
	ev, err := ParseWireEventLine([]byte(line))
	if err != nil {
		t.Fatalf("ParseWireEventLine(antigravity): %v", err)
	}
	if ev.Provider != "antigravity" || ev.Agent != "agy" || ev.Model != "gemini-3.5-pro" {
		t.Fatalf("unexpected parsed event: %+v", ev)
	}
}

func TestReconcileWireEvents_AntigravityEffortSuffixAndReasoningSplit(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	// Phase A Pass 2: Antigravity transcript records uncached input + cache_read,
	// combined output+reasoning, and model effort suffix ("gemini-4-neon-medium"),
	// while wire records total promptTokenCount (in+cr), split output/reasoning,
	// and modelVersion ("gemini-4-neon").
	c := fileCursor(t, s, event.Antigravity, "/p/transcript.jsonl", "ws", "s-agy", "", false)
	k := event.RunKey{Harness: event.Antigravity, Session: "s-agy"}
	ev1 := rsp{run: k, id: "m1", model: "gemini-4-neon-medium", at: t0, in: ip(2223), cr: ip(258690), out: ip(1125), terminal: true}.ev()
	apply(t, s, c, rl(ev1))

	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := strings.Join([]string{
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-agy-a","at_ms":%d,"duration_ms":2000,"provider":"antigravity","model":"gemini-4-neon","request_id":"","input_tokens":260913,"output_tokens":588,"cache_read_tokens":258690,"reasoning_tokens":537,"timing_grain":"ebpf_wire","agent":"agy"}`, t0.UnixMilli()),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-agy-delta","at_ms":%d,"duration_ms":1500,"provider":"antigravity","model":"gemini-4-neon","request_id":"","input_tokens":10500,"output_tokens":300,"cache_read_tokens":10000,"reasoning_tokens":200,"timing_grain":"ebpf_wire","agent":"agy"}`, t0.Add(30*time.Second).UnixMilli()),
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec1, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents (pass 1): %v", err)
	}
	if rec1.MatchedHeuristic != 1 {
		t.Fatalf("pass 1 MatchedHeuristic = %d, want 1", rec1.MatchedHeuristic)
	}

	// Delta Pass 2: wire event already checked, then fact arrives later.
	ev2 := rsp{run: k, id: "m2", model: "gemini-4-neon-high", at: t0.Add(31 * time.Second), in: ip(500), cr: ip(10000), out: ip(500), terminal: true}.ev()
	apply(t, s, c, rl(ev2))

	rec2, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents (pass 2): %v", err)
	}
	if rec2.MatchedHeuristic != 1 || rec2.UnloggedTotal != 0 {
		t.Fatalf("pass 2 = %+v, want MatchedHeuristic=1 and UnloggedTotal=0", rec2)
	}
}

func TestPriceWireEvent_AntigravitySplitsCacheAndAddsReasoning(t *testing.T) {
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "10")
	s := openAt(t, dir, cat)
	defer s.Close()

	// claude-test-1 has input=10, output=2, cache_read=1 per 1M tokens in testCatalog.
	// With input_tokens=1000000 (includes 800000 cache_read), output_tokens=300000, reasoning_tokens=200000:
	// uncached_in = 200000 * 10 = 2_000_000 USD*1e-6 -> 2e6 * 1e6 pico = 2_000_000_000_000 pico
	// cache_read  = 800000 * 1  = 800_000   USD*1e-6 -> 800_000_000_000 pico
	// out+reas    = 500000 * 2  = 1_000_000 USD*1e-6 -> 1_000_000_000_000 pico
	// total = 3_800_000_000_000 pico ($3.80)
	ev := &WireEvent{
		Provider:        "antigravity",
		Model:           "claude-test-1",
		InputTokens:     1_000_000,
		CacheReadTokens: 800_000,
		OutputTokens:    300_000,
		ReasoningTokens: 200_000,
	}
	s.priceWireEvent(ev)
	if !ev.Priced {
		t.Fatalf("expected Priced=true, got false")
	}
	const wantPico = int64(3_800_000_000_000)
	if ev.CostPico != wantPico {
		t.Fatalf("CostPico = %d, want %d", ev.CostPico, wantPico)
	}
}

func TestPriceWireEvent_Gemini4AntigravityAndBackfill(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := embedded(t)
	s := openAt(t, dir, cat)
	defer s.Close()

	// gemini-4-neon (published-2026-11-19): input $3/1M, output $15/1M, cache_read $0.15/1M.
	// With provider="antigravity", input_tokens=1_000_000 (includes 800_000 cache_read),
	// output_tokens=300_000, reasoning_tokens=200_000:
	//   uncached_in = 200_000 * $3/1M     = $0.60
	//   cache_read  = 800_000 * $0.15/1M  = $0.12
	//   out+reas    = 500_000 * $15/1M    = $7.50
	//   total = $8.22 = 8_220_000_000_000 pico
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC).UnixMilli()
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	lines := strings.Join([]string{
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-g4-neon","at_ms":%d,"provider":"antigravity","model":"gemini-4-neon","input_tokens":1000000,"output_tokens":300000,"cache_read_tokens":800000,"reasoning_tokens":200000,"timing_grain":"ebpf_wire","agent":"agy"}`, at),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-g4-neon-med","at_ms":%d,"provider":"antigravity","model":"gemini-4-neon-medium","input_tokens":100000,"output_tokens":1000,"cache_read_tokens":50000,"reasoning_tokens":500,"timing_grain":"ebpf_wire","agent":"agy"}`, at+1000),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-g4-hydro","at_ms":%d,"provider":"gemini","model":"gemini-4-hydrogen","input_tokens":100000,"output_tokens":1000,"cache_read_tokens":50000,"timing_grain":"ebpf_wire","agent":"gemini"}`, at+2000),
		fmt.Sprintf(`{"schema_version":1,"event_id":"w-g4-carb","at_ms":%d,"provider":"antigravity","model":"gemini-4-carbon","input_tokens":100000,"output_tokens":1000,"cache_read_tokens":50000,"timing_grain":"ebpf_wire","agent":"agy"}`, at+3000),
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}

	cov, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatalf("WireCoverageSummary: %v", err)
	}
	if cov.UnpricedUnlogged != 0 {
		t.Fatalf("expected all gemini-4-* wire events to be priced, got unpriced=%d", cov.UnpricedUnlogged)
	}

	var neonPico int64
	var neonRate string
	if err := s.db.QueryRowContext(ctx, `SELECT cost_pico, rate_id FROM wire_events WHERE event_id = 'w-g4-neon'`).Scan(&neonPico, &neonRate); err != nil {
		t.Fatal(err)
	}
	const wantNeonPico = int64(8_220_000_000_000)
	if neonPico != wantNeonPico || neonRate == "" {
		t.Fatalf("w-g4-neon cost_pico=%d rate_id=%q, want %d and non-empty rate_id", neonPico, neonRate, wantNeonPico)
	}

	// Simulate an older unpriced row and verify ReconcileWireEvents backfills it
	// (including reasoning_tokens).
	if _, err := s.db.ExecContext(ctx, `UPDATE wire_events SET priced = 0, cost_pico = 0, rate_id = '' WHERE event_id = 'w-g4-neon'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM meta WHERE key = 'wire_reprice_catalog_rev'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	var backfilledPico int64
	if err := s.db.QueryRowContext(ctx, `SELECT cost_pico FROM wire_events WHERE event_id = 'w-g4-neon'`).Scan(&backfilledPico); err != nil {
		t.Fatal(err)
	}
	if backfilledPico != wantNeonPico {
		t.Fatalf("backfilled w-g4-neon cost_pico = %d, want %d", backfilledPico, wantNeonPico)
	}
}

// TestReconcileWireEvents_MultiRequestCompaction verifies that a single aggregated multi-stage
// Pi compaction fact with multiple explicit stage request_ids matches all of its stage wire
// events via request_id without creating duplicate facts, without double-counting cost or
// fact coverage denominators, and while keeping heuristic matching strictly 1-to-1.
func TestReconcileWireEvents_MultiRequestCompaction(t *testing.T) {
	ctx := context.Background()
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := stateDir(t)
	s := openAt(t, dir, cat)
	defer s.Close()

	// Exact two-request compaction numbers from TOKENBADGER-20 c67 (fact 2094627):
	// stage 1 (153962 in / 2949 out) + stage 2 (33275 in / 1462 out) = 187237 in / 4411 out.
	atFact := time.UnixMilli(1797812590674).UTC()
	inTot, outTot, crTot, cwTot := int64(187237), int64(4411), int64(0), int64(0)
	cur := fileCursor(t, s, event.Pi, "/tmp/pi-compaction.jsonl", "/workspace/demo", "sess-comp", "", false)
	apply(t, s, cur, event.Line{
		Responses: []event.Response{{
			Run:             event.RunKey{Harness: event.Pi, Session: "sess-comp"},
			ID:              "sess-comp:2c7b6e38",
			At:              atFact,
			HasTime:         true,
			Model:           "gemini-4-neon",
			OtherProvider:   "github-copilot",
			Terminal:        true,
			Tokens:          price.Tokens{Input: &inTot, Output: &outTot, CacheRead: &crTot, CacheWriteUnsplit: &cwTot},
			RequestID:       "00000-stage-final",
			ExtraRequestIDs: []string{"00000-stage-1"},
			Kind:            event.ResponseKindCompaction,
		}},
	})

	// Single aggregated fact only (no extra additive facts / no double billing).
	if got := q1(t, s, `SELECT count(*) FROM facts`); got != "1" {
		t.Fatalf("facts count = %s, want 1", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM requests WHERE harness = 'pi'`); got != "2" {
		t.Fatalf("requests count = %s, want 2", got)
	}

	// Ingest both stage wire events + one unrelated wire event without request_id near the same timestamp.
	wirePath := filepath.Join(dir, "wire-usage.jsonl")
	wireLines := strings.Join([]string{
		`{"at_ms":1797812555940,"provider":"github-copilot","model":"gemini-4-neon","request_id":"00000-stage-1","input_tokens":153962,"output_tokens":2949,"cache_read_tokens":0,"cache_write_tokens":0,"reasoning_tokens":886,"duration_ms":20000,"http_status":200,"host":"127.0.0.1","path":"/provider/github-copilot/chat/completions","pid":641991,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
		`{"at_ms":1797812579462,"provider":"github-copilot","model":"gemini-4-neon","request_id":"00000-stage-final","input_tokens":33275,"output_tokens":1462,"cache_read_tokens":0,"cache_write_tokens":0,"reasoning_tokens":54,"duration_ms":10000,"http_status":200,"host":"127.0.0.1","path":"/provider/github-copilot/chat/completions","pid":641991,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
		`{"at_ms":1797812585000,"provider":"github-copilot","model":"gemini-4-neon","request_id":"","input_tokens":187237,"output_tokens":4411,"cache_read_tokens":0,"cache_write_tokens":0,"reasoning_tokens":0,"duration_ms":5000,"http_status":200,"host":"127.0.0.1","path":"/provider/github-copilot/chat/completions","pid":641991,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath, []byte(wireLines), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	rec, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}
	if rec.MatchedRequestID != 2 || rec.MatchedHeuristic != 0 || rec.UnloggedTotal != 1 {
		t.Fatalf("ReconcileWireEvents = %+v, want MatchedRequestID=2 MatchedHeuristic=0 UnloggedTotal=1", rec)
	}

	// Both stage wire events point to the same single fact_id; the 3rd unrelated event remains unmatched.
	if got := q1(t, s, `SELECT count(DISTINCT matched_fact_id) FROM wire_events WHERE matched_fact_id IS NOT NULL`); got != "1" {
		t.Fatalf("distinct matched_fact_id = %s, want 1", got)
	}
	if got := q1(t, s, `SELECT count(*) FROM wire_events WHERE match_method = 'request_id'`); got != "2" {
		t.Fatalf("request_id matched wire_events = %s, want 2", got)
	}

	// Fact coverage denominators must count the single aggregated fact ONCE (not twice!).
	cov, err := s.WireCoverageSummary(ctx, 1797812500000, 1797812700000)
	if err != nil {
		t.Fatalf("WireCoverageSummary: %v", err)
	}
	if cov.TranscriptTotal != 1 || cov.TranscriptCaptured != 1 || cov.TranscriptMissed != 0 {
		t.Fatalf("Transcript coverage = total:%d captured:%d missed:%d, want 1/1/0",
			cov.TranscriptTotal, cov.TranscriptCaptured, cov.TranscriptMissed)
	}
	if cov.Matched != 2 || cov.MatchedRequestID != 2 || cov.MatchedHeuristic != 0 || cov.Unlogged != 1 {
		t.Fatalf("Wire coverage = matched:%d req:%d heur:%d unlogged:%d, want 2/2/0/1",
			cov.Matched, cov.MatchedRequestID, cov.MatchedHeuristic, cov.Unlogged)
	}

	// Also cover >=3-request Bedrock compaction with cache writes (TOKENBADGER-20 c70:
	// 3 stage requests summing to 416 input / 13214 output / 0 cacheRead / 224561 cacheWrite),
	// with wire events ingested BEFORE the fact arrives (exercising Delta Pass 1).
	wirePath2 := filepath.Join(dir, "wire-usage-bedrock.jsonl")
	wireLines2 := strings.Join([]string{
		`{"at_ms":1797819200000,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"amzn-stage-1","input_tokens":140,"output_tokens":4000,"cache_read_tokens":0,"cache_write_tokens":80000,"duration_ms":12000,"http_status":200,"host":"bedrock-runtime.us-east-1.amazonaws.com","path":"/model/global.openai.gpt-6.1-sol/converse-stream","pid":2325217,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
		`{"at_ms":1797819215000,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"amzn-stage-2","input_tokens":136,"output_tokens":4214,"cache_read_tokens":0,"cache_write_tokens":74561,"duration_ms":11000,"http_status":200,"host":"bedrock-runtime.us-east-1.amazonaws.com","path":"/model/global.openai.gpt-6.1-sol/converse-stream","pid":2325217,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
		`{"at_ms":1797819230000,"provider":"bedrock","model":"global.openai.gpt-6.1-sol","request_id":"amzn-stage-3","input_tokens":140,"output_tokens":5000,"cache_read_tokens":0,"cache_write_tokens":70000,"duration_ms":10000,"http_status":200,"host":"bedrock-runtime.us-east-1.amazonaws.com","path":"/model/global.openai.gpt-6.1-sol/converse-stream","pid":2325217,"comm":"pi","agent":"pi","timing_grain":"ebpf_wire"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(wirePath2, []byte(wireLines2), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath2); err != nil {
		t.Fatalf("IngestWireJSONL bedrock: %v", err)
	}
	// First reconcile marks the 3 Bedrock wire events checked-unmatched before the fact exists.
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents pre-fact: %v", err)
	}

	bIn, bOut, bCR, bCW := int64(416), int64(13214), int64(0), int64(224561)
	apply(t, s, cur, event.Line{
		Responses: []event.Response{{
			Run:             event.RunKey{Harness: event.Pi, Session: "sess-comp"},
			ID:              "sess-comp:56f41221",
			At:              time.UnixMilli(1797819242000).UTC(),
			HasTime:         true,
			Model:           "openai.gpt-6.1-sol",
			Bedrock:         true,
			Terminal:        true,
			Tokens:          price.Tokens{Input: &bIn, Output: &bOut, CacheRead: &bCR, CacheWriteUnsplit: &bCW},
			RequestID:       "amzn-stage-3",
			ExtraRequestIDs: []string{"amzn-stage-1", "amzn-stage-2"},
			Kind:            event.ResponseKindCompaction,
		}},
	})
	rec2, err := s.ReconcileWireEvents(ctx)
	if err != nil {
		t.Fatalf("ReconcileWireEvents post-fact: %v", err)
	}
	if rec2.MatchedRequestID != 3 || rec2.MatchedHeuristic != 0 {
		t.Fatalf("post-fact Bedrock ReconcileWireEvents = %+v, want MatchedRequestID=3 MatchedHeuristic=0", rec2)
	}
	cov2, err := s.WireCoverageSummary(ctx, 1797819100000, 1797819300000)
	if err != nil {
		t.Fatalf("WireCoverageSummary bedrock: %v", err)
	}
	if cov2.TranscriptTotal != 1 || cov2.TranscriptCaptured != 1 || cov2.TranscriptMissed != 0 {
		t.Fatalf("Bedrock transcript coverage = %d/%d/%d, want 1/1/0",
			cov2.TranscriptTotal, cov2.TranscriptCaptured, cov2.TranscriptMissed)
	}
	if cov2.Matched != 3 || cov2.MatchedRequestID != 3 || cov2.Unlogged != 0 || cov2.UnloggedCostPico != 0 {
		t.Fatalf("Bedrock wire coverage = matched:%d req:%d unlogged:%d unloggedCost:%d, want 3/3/0/0",
			cov2.Matched, cov2.MatchedRequestID, cov2.Unlogged, cov2.UnloggedCostPico)
	}
}

func TestWireCoverageSummary_ZeroTokenFactsSeparatedFromMissed(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), coldCacheTestCatalog(t))
	defer s.Close()

	base := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	c := fileCursor(t, s, event.Pi, "/p/zero.jsonl", "/ws/zero", "zero-tok-sess", "", false)
	k := event.RunKey{Harness: event.Pi, Session: "zero-tok-sess"}

	// Fact 1: real token-bearing turn captured on the wire.
	f1 := rsp{
		run: k, id: "real-turn", model: "gemini-4-neon",
		at: base, in: ip(1000), out: ip(200), terminal: true,
	}.ev()
	f1.OtherProvider = "github-copilot"
	f1.RequestID = "req-real-1"

	// Fact 2: zero-token aborted/empty turn (0 input, 0 output, 0 cache) — yeet-tap intentionally drops 2xx 0-token turns.
	f2 := rsp{
		run: k, id: "zero-turn", model: "gemini-4-neon",
		at: base.Add(10 * time.Second), in: ip(0), out: ip(0), cr: ip(0), terminal: true,
	}.ev()
	f2.OtherProvider = "github-copilot"
	f2.RequestID = "req-zero-2"

	apply(t, s, c, rl(f1), rl(f2))

	wirePath := filepath.Join(t.TempDir(), "wire-usage.jsonl")
	line := fmt.Sprintf(`{"event_id":"w-real-1","at_ms":%d,"provider":"github-copilot","model":"gemini-4-neon","request_id":"req-real-1","input_tokens":1000,"output_tokens":200,"http_status":200,"pid":1111,"comm":"pi","agent":"pi","cwd":"/ws/zero"}`+"\n",
		base.UnixMilli())
	if err := os.WriteFile(wirePath, []byte(line), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := s.IngestWireJSONL(ctx, wirePath); err != nil {
		t.Fatalf("IngestWireJSONL: %v", err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatalf("ReconcileWireEvents: %v", err)
	}

	sum, err := s.WireCoverageSummary(ctx, base.Add(-time.Minute).UnixMilli(), base.Add(time.Minute).UnixMilli())
	if err != nil {
		t.Fatalf("WireCoverageSummary: %v", err)
	}
	if sum.TranscriptZeroToken != 1 {
		t.Fatalf("TranscriptZeroToken = %d, want 1", sum.TranscriptZeroToken)
	}
	if sum.TranscriptTotal != 1 || sum.TranscriptCaptured != 1 || sum.TranscriptMissed != 0 {
		t.Fatalf("Transcript coverage = total=%d captured=%d missed=%d, want 1/1/0 (zero-token fact must not count as missed capture)",
			sum.TranscriptTotal, sum.TranscriptCaptured, sum.TranscriptMissed)
	}
	if sum.WireCapturePct != 100 {
		t.Fatalf("WireCapturePct = %.2f, want 100", sum.WireCapturePct)
	}
}
