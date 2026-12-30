package ledger

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func TestWireTokenDriftInclusivePiInput(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, testCatalog(t, "r1", "1"))
	defer s.Close()
	c := fileCursor(t, s, event.Pi, "/pi/drift.jsonl", "ws", "s1", "", false)
	cases := []struct {
		id, provider     string
		wireIn, wireRead int64
		in, read, out    *int64
		wantIn, wantOut  int64
		wantPct          float64
	}{
		{"exact", "openai", 1000, 400, ip(600), ip(400), ip(50), 0, 0, 0},
		{"hidden-by-uncached", "openai", 600, 400, ip(600), ip(400), ip(50), 400, 0, 40},
		{"hidden-by-double-count", "openai", 800, 200, ip(600), ip(400), ip(50), 200, 0, 20},
		{"wire-larger", "openai", 1250, 400, ip(600), ip(400), ip(50), 250, 0, 20},
		{"copilot", "github-copilot", 600, 400, ip(600), ip(400), ip(50), 400, 0, 40},
		{"missing-input", "openai", 1000, 400, nil, ip(400), ip(50), 0, 0, 0},
		{"missing-read", "openai", 1000, 400, ip(600), nil, ip(40), 0, 10, 20},
		{"missing-output", "openai", 1000, 400, ip(600), ip(400), nil, 0, 0, 0},
		{"known-zero", "openai", 1000, 0, ip(600), ip(0), ip(0), 400, 50, 100},
	}
	var lines strings.Builder
	for i, tc := range cases {
		at := t0.Add(time.Duration(i) * time.Second)
		ev := rsp{run: event.RunKey{Harness: event.Pi, Session: "s1"}, id: tc.id, model: "gpt-test", at: at,
			in: tc.in, cr: tc.read, out: tc.out, terminal: true, firstParty: true, noDefaultCounters: true}.ev()
		ev.RequestID = tc.id
		apply(t, s, c, rl(ev))
		fmt.Fprintf(&lines, `{"event_id":%q,"at_ms":%d,"provider":%q,"model":"gpt-test","request_id":%q,"input_tokens":%d,"cache_read_tokens":%d,"output_tokens":50,"agent":"pi"}`+"\n", tc.id, at.UnixMilli(), tc.provider, tc.id, tc.wireIn, tc.wireRead)
	}
	path := filepath.Join(dir, "wire.jsonl")
	if err := os.WriteFile(path, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatal(err)
	}
	cov, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Matched != int64(len(cases)) {
		t.Fatalf("matched %d of %d", cov.Matched, len(cases))
	}
	samples := make(map[string]WireTokenDriftSample)
	for _, sample := range cov.TokenDriftSamples {
		samples[sample.EventID] = sample
	}
	for _, tc := range cases {
		got := samples[tc.id]
		if got.InputDelta != tc.wantIn || got.OutputDelta != tc.wantOut || got.MaxRelDriftPct != tc.wantPct {
			t.Errorf("%s: input/output drift %d/%d (%g%%), want %d/%d (%g%%)", tc.id, got.InputDelta, got.OutputDelta, got.MaxRelDriftPct, tc.wantIn, tc.wantOut, tc.wantPct)
		}
	}
}

func TestWireTokenDriftUncachedRefAndGeminiReasoning(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, testCatalog(t, "r1", "1"))
	defer s.Close()
	c := fileCursor(t, s, event.Pi, "/pi/drift2.jsonl", "ws", "s1", "", false)

	cases := []struct {
		id, provider                       string
		wireIn, wireRead, wireOut, wireRsn int64
		in, read, out                      *int64
		wantIn, wantOut                    int64
		wantPct                            float64
	}{
		// Uncached comparison (110 vs 100 -> delta 10) wins over +cacheRead (110 vs 1000 -> 890, 910 vs 1000 -> 90).
		// MaxRelDriftPct must divide 10 by max(110, 100) = 110, not 1000.
		{"anthropic-uncached", "anthropic", 110, 800, 50, 0, ip(100), ip(900), ip(50), 10, 0, 100.0 * 10.0 / 110.0},
		// Gemini / Antigravity: facts.output includes thinking tokens, wire splits output_tokens + reasoning_tokens.
		{"gemini-thinking-exact", "gemini", 100, 0, 30, 20, ip(100), ip(0), ip(50), 0, 0, 0},
		{"antigravity-thinking-exact", "antigravity", 100, 0, 30, 20, ip(100), ip(0), ip(50), 0, 0, 0},
		{"gemini-thinking-drift", "gemini", 100, 0, 30, 20, ip(100), ip(0), ip(60), 0, 10, 100.0 * 10.0 / 60.0},
	}

	var lines strings.Builder
	for i, tc := range cases {
		at := t0.Add(time.Duration(i) * time.Second)
		ev := rsp{run: event.RunKey{Harness: event.Pi, Session: "s1"}, id: tc.id, model: "gpt-test", at: at,
			in: tc.in, cr: tc.read, out: tc.out, terminal: true, firstParty: true, noDefaultCounters: true}.ev()
		ev.RequestID = tc.id
		apply(t, s, c, rl(ev))
		fmt.Fprintf(&lines, `{"event_id":%q,"at_ms":%d,"provider":%q,"model":"gpt-test","request_id":%q,"input_tokens":%d,"cache_read_tokens":%d,"output_tokens":%d,"reasoning_tokens":%d,"agent":"pi"}`+"\n",
			tc.id, at.UnixMilli(), tc.provider, tc.id, tc.wireIn, tc.wireRead, tc.wireOut, tc.wireRsn)
	}
	path := filepath.Join(dir, "wire2.jsonl")
	if err := os.WriteFile(path, []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.IngestWireJSONL(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReconcileWireEvents(ctx); err != nil {
		t.Fatal(err)
	}
	cov, err := s.WireCoverageSummary(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cov.Matched != int64(len(cases)) {
		t.Fatalf("matched %d of %d", cov.Matched, len(cases))
	}
	samples := make(map[string]WireTokenDriftSample)
	for _, sample := range cov.TokenDriftSamples {
		samples[sample.EventID] = sample
	}
	for _, tc := range cases {
		got := samples[tc.id]
		if got.InputDelta != tc.wantIn || got.OutputDelta != tc.wantOut || math.Abs(got.MaxRelDriftPct-tc.wantPct) > 1e-9 {
			t.Errorf("%s: input/output drift %d/%d (%g%%), want %d/%d (%g%%)", tc.id, got.InputDelta, got.OutputDelta, got.MaxRelDriftPct, tc.wantIn, tc.wantOut, tc.wantPct)
		}
	}
}
