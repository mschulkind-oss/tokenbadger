package ledger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/extract"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

var genAt = time.Date(2026, 11, 16, 15, 4, 5, 123e6, time.UTC)

// ledgerPair opens a writer and a reader on one fresh state directory.
func ledgerPair(t testing.TB) (*Store, *Reader) {
	t.Helper()
	dir := stateDir(t)
	cat := embedded(t)
	s := openAt(t, dir, cat)
	r, err := OpenReadOnly(context.Background(), dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	r.now = func() time.Time { return genAt }
	r.weights = testWeights(t)
	t.Cleanup(func() { r.Close() })
	return s, r
}

// applyDisk reads one history file whole and applies it as one batch.
func applyDisk(t testing.TB, s *Store, workspace, path string, fc event.FileContext, kind FileKind) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	c := fileCursor(t, s, fc.Harness, path, workspace, fc.Session, fc.Agent, fc.Subagent)
	c.Kind = kind
	c.Consumed, c.Size, c.State = int64(len(body)), int64(len(body)), Current
	b := Batch{Cursor: c}
	if kind == SidecarKind {
		sc, err := extract.ClaudeSidecar(fc, body)
		if err != nil {
			t.Fatal(err)
		}
		b.Sidecar = &sc
	} else {
		for _, line := range bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n")) {
			if fc.Harness == event.Pi {
				b.Lines = append(b.Lines, extract.PiLine(fc, line))
			} else {
				b.Lines = append(b.Lines, extract.ClaudeLine(fc, line))
			}
		}
	}
	if _, err := s.Apply(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func applyClaudeTree(t testing.TB, s *Store, workspace string, at time.Time) ledgertest.Tree {
	t.Helper()
	tree := ledgertest.WriteClaudeTree(t, t.TempDir(), at)
	applyDisk(t, s, workspace, tree.Main, event.FileContext{Harness: event.Claude, Session: tree.Session}, Transcript)
	for agent, path := range tree.Agents {
		fc := event.FileContext{Harness: event.Claude, Session: tree.Session, Agent: agent, Subagent: true}
		applyDisk(t, s, workspace, path, fc, Transcript)
		applyDisk(t, s, workspace, strings.TrimSuffix(path, ".jsonl")+".meta.json", fc, SidecarKind)
	}
	return tree
}

const (
	piParentID = "11111111-1111-4111-8111-111111111111"
	piChildID  = "22222222-2222-4222-8222-222222222222"
)

func sp(s string) *string { return &s }

func inst(t time.Time) *wire.Instant { i := wire.Instant(t.UTC()); return &i }

// use builds an expected Usage; costUSD is set only when nothing is unpriced.
func use(n, in, out, cr, w5, w1, un int64, known string, unpriced, nonTerm, unknown, routeA, inferred, provUnk int64) wire.Usage {
	u := wire.Usage{Responses: n, Tokens: wire.Tokens{Input: in, Output: out, CacheRead: cr, CacheWrite5m: w5, CacheWrite1h: w1,
		CacheWriteUnsplit: un}, KnownCostUSD: known, Unpriced: unpriced, NonTerminal: nonTerm, UnknownCounter: unknown,
		RouteAssumed: routeA, DurationInferred: inferred, ProviderUnknown: provUnk,
		Subscription: wire.Subscription{KnownCostUSD: "0", CostUSD: sp("0")}}
	if unpriced == 0 {
		u.CostUSD = sp(known)
	}
	return u
}

// withSub adds an expected subscription block of plain subscription responses, which are neither priced nor unpriced.
func withSub(u wire.Usage, n, in, out, cr, w5, w1, un, nonTerm, unknown int64) wire.Usage {
	u.Subscription = wire.Subscription{Responses: n, Tokens: wire.Tokens{Input: in, Output: out, CacheRead: cr,
		CacheWrite5m: w5, CacheWrite1h: w1, CacheWriteUnsplit: un}, NonTerminal: nonTerm, UnknownCounter: unknown,
		KnownCostUSD: "0", CostUSD: sp("0")}
	return u
}

var zeroUse = use(0, 0, 0, 0, 0, 0, 0, "0", 0, 0, 0, 0, 0, 0)

func jsonEq(t *testing.T, what string, got, want any) {
	t.Helper()
	g, _ := json.MarshalIndent(got, "", " ")
	w, _ := json.MarshalIndent(want, "", " ")
	if !bytes.Equal(g, w) {
		t.Errorf("%s:\ngot  %s\nwant %s", what, g, w)
	}
}

func wantErr(t *testing.T, err error, status int, code string) {
	t.Helper()
	var we *wire.Error
	if !errors.As(err, &we) || we.Status != status || we.Code != code {
		t.Fatalf("error %v, want %d %s", err, status, code)
	}
}

// Hand-computed from the fixture and the catalog's global standard rates. The three launch responses carry
// no Bedrock evidence, so they are the coordinator's subscription responses: counted, never priced.
var (
	treeCoordUse   = withSub(use(3, 2700, 1280, 6300, 350, 350, 0, "0.079155", 0, 0, 0, 0, 0, 0), 3, 3, 3, 0, 0, 0, 0, 0, 3)
	treeSonnetUse  = use(2, 220, 100, 1200, 60, 30, 0, "0.00183", 0, 0, 0, 0, 0, 0)
	treeHaikuUse   = use(2, 440, 200, 2400, 120, 60, 0, "0.000195", 0, 0, 0, 0, 0, 0)
	treeOpusUse    = use(2, 660, 300, 3600, 180, 90, 0, "0.01098", 0, 0, 0, 0, 0, 0)
	treeWorkersUse = use(6, 1320, 600, 7200, 360, 180, 0, "0.013005", 0, 0, 0, 0, 0, 0)
	treeSumUse     = withSub(use(9, 4020, 1880, 13500, 710, 530, 0, "0.09216", 0, 0, 0, 0, 0, 0), 3, 3, 3, 0, 0, 0, 0, 0, 3)
)

func treeCoverage() wire.Coverage {
	return wire.Coverage{Workspaces: []string{"ws"}, Responses: wire.CoverageCounts{UnknownCounter: 3, Subscription: 3},
		UnpricedReasons: map[string]int64{},
		Statement:       wire.CoverageStatement}
}

func TestSessionGoldenClaudeTree(t *testing.T) {
	s, r := ledgerPair(t)
	tree := applyClaudeTree(t, s, "ws", t0)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: tree.Session})
	if err != nil {
		t.Fatal(err)
	}
	sec := func(n float64) *wire.Instant { return inst(t0.Add(time.Duration(n * float64(time.Second)))) }
	worker := func(id, alias, model string, first float64, u wire.Usage) wire.Run {
		return wire.Run{Role: "worker", SessionID: tree.Session, AgentID: sp(id), AgentType: sp("general-purpose"),
			Depth: ip(1), LinkEvidence: sp("launch-record"), RequestedAlias: sp(alias), RequestedEffort: sp("medium"),
			ResolvedModel: sp(model), ObservedModels: []string{model}, FirstResponseAt: sec(first),
			LastResponseAt: sec(first + 1), Scope: "new", InRange: u, BeforeRange: zeroUse, Flags: []string{}}
	}
	want := wire.Session{
		Header: wire.Header{Version: wire.Version, Generation: gen(t, s), GeneratedAt: wire.Instant(genAt), ListEstimate: true,
			Range: wire.Range{Source: "session"}, Coverage: treeCoverage()},
		SessionID: tree.Session, Harness: "claude", Workspace: "ws",
		Segments: []wire.Segment{
			{Model: fable, Start: *sec(0), End: *sec(30), Responses: 5, KnownCostUSD: "0.0778", CostUSD: sp("0.0778"), Subscription: 3},
			{Model: "claude-sonnet-5-5", Start: *sec(40), End: *sec(40), Responses: 1, KnownCostUSD: "0.001355", CostUSD: sp("0.001355")},
		},
		Runs: []wire.Run{
			{Role: "coordinator", SessionID: tree.Session, ObservedModels: []string{fable, "claude-sonnet-5-5"},
				FirstResponseAt: sec(0), LastResponseAt: sec(40), Scope: "coordinator", InRange: treeCoordUse,
				BeforeRange: zeroUse, Flags: []string{"several-observed-models"}},
			worker("a0000000000000001", "sonnet", "claude-sonnet-5-5", 51, treeSonnetUse),
			worker("a0000000000000002", "haiku", "claude-haiku-5-5", 61, treeHaikuUse),
			worker("a0000000000000003", "opus", "claude-opus-5-5", 71, treeOpusUse),
		},
		Totals:              wire.Totals{Coordinator: treeCoordUse, NewWorkers: treeWorkersUse, ContinuingWorkers: zeroUse, Sum: treeSumUse},
		LaunchesNoUsage:     []wire.PendingLaunch{},
		ConcurrentUnlinked:  []wire.UnlinkedSession{},
		UnlinkedWorkerCalls: zeroUse,
	}
	jsonEq(t, "session", got, want)
}

func TestCoordinatorsGoldenClaudeTree(t *testing.T) {
	s, r := ledgerPair(t)
	tree := applyClaudeTree(t, s, "ws", t0)
	// A session without workers is not a coordinator.
	c := fileCursor(t, s, event.Claude, "/p/lone.jsonl", "ws", "lone", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("lone", ""), id: "lone1", model: fable, at: t0.Add(time.Minute), out: ip(1), terminal: true}.ev()))

	got, err := r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Source: "explicit"})
	if err != nil {
		t.Fatal(err)
	}
	cov := treeCoverage()
	cov.Responses.RouteAssumed++
	want := wire.Coordinators{
		Header: wire.Header{Version: wire.Version, Generation: gen(t, s), GeneratedAt: wire.Instant(genAt), ListEstimate: true,
			Range: wire.Range{From: inst(t0.Add(-time.Hour)), To: inst(t0.Add(time.Hour)), Source: "explicit"}, Coverage: cov},
		Sessions: []wire.CoordinatorSession{{
			SessionID: tree.Session, Harness: "claude", Workspace: "ws",
			FirstResponseAt: inst(t0), LastResponseAt: inst(t0.Add(72 * time.Second)),
			Coordinator:         wire.SideUsage{Usage: treeCoordUse, Models: []string{fable, "claude-sonnet-5-5"}},
			Workers:             wire.SideUsage{Usage: treeWorkersUse, Models: []string{"claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5"}},
			WorkerCount:         3,
			UnlinkedWorkerCalls: zeroUse,
			Flags: map[string]int64{"older-than-catalog": 0, "request-not-recorded": 0, "resolved-differs-from-observed": 0,
				"several-observed-models": 1},
		}},
	}
	jsonEq(t, "coordinators", got, want)

	// A range holding only the coordinator's last response still lists it, with only in-range sums.
	got, err = r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(35 * time.Second), To: t0.Add(45 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].Coordinator.Responses != 1 || got.Sessions[0].Workers.Responses != 0 ||
		got.Sessions[0].WorkerCount != 0 || got.Sessions[0].Coordinator.Models[0] != "claude-sonnet-5-5" {
		t.Errorf("narrow range: %+v", got.Sessions)
	}
	got, err = r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(time.Hour), To: t0.Add(2 * time.Hour)})
	if err != nil || len(got.Sessions) != 0 || got.Sessions == nil {
		t.Errorf("empty range: %+v %v", got.Sessions, err)
	}
	got, _ = r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour), Workspace: "other"})
	if len(got.Sessions) != 0 || got.Workspace == nil || *got.Workspace != "other" || !reflect.DeepEqual(got.Coverage.Workspaces, []string{"other"}) {
		t.Errorf("workspace filter: %+v %+v", got.Sessions, got.Coverage)
	}
}

func TestPiWorkerHasNoRecordedRequest(t *testing.T) {
	s, r := ledgerPair(t)
	parent, child := ledgertest.WritePiTree(t, t.TempDir(), t0)
	applyDisk(t, s, "ws", child, event.FileContext{Harness: event.Pi, Session: piChildID, Subagent: true}, Transcript)
	applyDisk(t, s, "ws", parent, event.FileContext{Harness: event.Pi, Session: piParentID}, Transcript)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: piParentID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Runs) != 2 || got.Harness != "pi" {
		t.Fatalf("runs %+v", got.Runs)
	}
	w := got.Runs[1]
	if w.SessionID != piChildID || w.AgentID != nil || w.ParentAgentID != nil || w.LinkEvidence == nil ||
		*w.LinkEvidence != "session-header" || !reflect.DeepEqual(w.Flags, []string{"request-not-recorded"}) ||
		w.InRange.Responses != 2 || w.Scope != "new" {
		t.Errorf("pi worker %+v", w)
	}
	if got.Runs[0].InRange.Responses != 4 || got.Totals.Sum.Responses != 6 {
		t.Errorf("pi totals %+v", got.Totals)
	}
	co, err := r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0.Add(-time.Hour), To: t0.Add(time.Hour)})
	if err != nil || len(co.Sessions) != 1 || co.Sessions[0].Flags["request-not-recorded"] != 1 || co.Sessions[0].WorkerCount != 1 {
		t.Errorf("pi coordinators %+v %v", co.Sessions, err)
	}
}

// scopeLedger builds a coordinator that switches from Fable to Opus at t0+15m, with workers on both sides.
func scopeLedger(t *testing.T) (*Store, *Reader) {
	s, r := ledgerPair(t)
	min := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }
	main, a, b, c := claudeKey("s", ""), claudeKey("s", "a"), claudeKey("s", "b"), claudeKey("s", "c")
	resp := func(k event.RunKey, id, model string, at time.Time) event.Line {
		return rl(rsp{run: k, id: id, model: model, at: at, out: ip(10), terminal: true}.ev())
	}
	cur := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, cur,
		resp(main, "m1", fable, min(0)), resp(main, "m2", fable, min(10)),
		resp(main, "m3", "claude-opus-5-5", min(15)), resp(main, "m4", "claude-opus-5-5", min(30)),
		event.Line{Launches: []event.Launch{
			{Parent: main, ToolUseID: "tu-x", Alias: "haiku", AgentType: "Explore", At: min(5), HasTime: true},
			{Parent: main, ToolUseID: "tu-b", Alias: "haiku", AgentType: "general-purpose", At: min(15), HasTime: true},
			{Parent: main, ToolUseID: "tu-c", Alias: "sonnet", At: min(1), HasTime: true},
		}},
		event.Line{Results: []event.LaunchResult{
			{Parent: main, ToolUseID: "tu-b", ChildAgent: "b", ResolvedModel: "us.anthropic.claude-haiku-5-5-v1:0"},
			{Parent: main, ToolUseID: "tu-c", ChildAgent: "c", ResolvedModel: "claude-sonnet-5-5"},
		}},
	)
	ca := fileCursor(t, s, event.Claude, "/p/s/subagents/agent-a.jsonl", "ws", "s", "a", true)
	apply(t, s, ca, resp(a, "a1", "claude-sonnet-5-5", min(1)), resp(a, "a2", "claude-sonnet-5-5", min(20)),
		rl(rsp{run: a, id: "a-undated", model: "claude-sonnet-5-5", undated: true, out: ip(10), terminal: true}.ev()))
	cb := fileCursor(t, s, event.Claude, "/p/s/subagents/agent-b.jsonl", "ws", "s", "b", true)
	apply(t, s, cb, resp(b, "b1", "claude-haiku-5-5", min(16)), resp(b, "b2", "claude-haiku-5-5", min(40)))
	cc := fileCursor(t, s, event.Claude, "/p/s/subagents/agent-c.jsonl", "ws", "s", "c", true)
	apply(t, s, cc, resp(c, "c1", "claude-fable-5-1", min(2)))

	for _, u := range []struct {
		ws, session string
		at          time.Time
	}{{"ws", "u", min(17)}, {"ws", "v", min(-120)}, {"other", "x", min(17)}} {
		cu := fileCursor(t, s, event.Claude, "/p/"+u.session+".jsonl", u.ws, u.session, "", false)
		apply(t, s, cu, resp(claudeKey(u.session, ""), u.session+"1", fable, u.at))
	}
	return s, r
}

// One default-token response with output 10 at the given model's global standard rates.
const (
	fableResp  = "0.0005"   // 10*8 + 10*40 + 100*0.2 per million
	opusResp   = "0.00026"  // 10*4 + 10*20 + 100*0.2
	sonnetResp = "0.00013"  // 10*2 + 10*10 + 100*0.1
	haikuResp  = "0.000007" // 10*0.1 + 10*0.5 + 100*0.01
)

func defaultUse(n int64, known string) wire.Usage {
	return use(n, 10*n, 10*n, 100*n, 0, 0, 0, known, 0, 0, 0, n, 0, 0)
}

func checkScopes(t *testing.T, got wire.Session) {
	t.Helper()
	byAgent := map[string]wire.Run{}
	for _, run := range got.Runs {
		id := ""
		if run.AgentID != nil {
			id = *run.AgentID
		}
		byAgent[id] = run
	}
	cases := []struct {
		agent, scope    string
		inRange, before int64
		flags           []string
	}{
		{"", "coordinator", 2, 2, []string{"several-observed-models"}},
		{"a", "continuing", 1, 1, []string{"request-not-recorded"}},
		{"b", "new", 2, 0, []string{}},
		{"c", "outside", 0, 1, []string{"older-than-catalog", "resolved-differs-from-observed"}},
	}
	for _, c := range cases {
		run := byAgent[c.agent]
		if run.Scope != c.scope || run.InRange.Responses != c.inRange || run.BeforeRange.Responses != c.before ||
			!reflect.DeepEqual(run.Flags, c.flags) {
			t.Errorf("run %q: scope %s in %d before %d flags %v", c.agent, run.Scope, run.InRange.Responses,
				run.BeforeRange.Responses, run.Flags)
		}
	}
	if order := []string{got.Runs[0].Scope, *got.Runs[1].AgentID, *got.Runs[2].AgentID, *got.Runs[3].AgentID}; !reflect.DeepEqual(order, []string{"coordinator", "a", "c", "b"}) {
		t.Errorf("run order %v", order)
	}
	jsonEq(t, "totals", got.Totals, wire.Totals{
		Coordinator:       defaultUse(2, "0.00052"),
		NewWorkers:        defaultUse(2, "0.000014"),
		ContinuingWorkers: defaultUse(1, sonnetResp),
		Sum:               defaultUse(5, "0.000664"),
	})
	jsonEq(t, "concurrent unlinked", got.ConcurrentUnlinked, []wire.UnlinkedSession{{SessionID: "u", Harness: "claude",
		FirstResponseAt: inst(t0.Add(17 * time.Minute)), LastResponseAt: inst(t0.Add(17 * time.Minute)), InRange: defaultUse(1, fableResp)}})
	jsonEq(t, "launches without usage", got.LaunchesNoUsage, []wire.PendingLaunch{{At: inst(t0.Add(5 * time.Minute)),
		RequestedAlias: sp("haiku"), AgentType: sp("Explore")}})
	if len(got.Segments) != 2 || got.Segments[1].Model != "claude-opus-5-5" || time.Time(got.Segments[1].Start) != t0.Add(15*time.Minute) {
		t.Errorf("segments %+v", got.Segments)
	}
}

func TestSessionNewVersusContinuingAcrossFrom(t *testing.T) {
	_, r := scopeLedger(t)
	from := t0.Add(15 * time.Minute)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", From: &from})
	if err != nil {
		t.Fatal(err)
	}
	if got.Range.Source != "explicit" || time.Time(*got.Range.From) != from || got.Range.To != nil || got.SinceModel != nil {
		t.Errorf("range %+v", got.Range)
	}
	checkScopes(t, got)
	if got.Coverage.Responses.Undated != 1 {
		t.Errorf("undated %d", got.Coverage.Responses.Undated)
	}
}

func TestSessionSinceModelSwitch(t *testing.T) {
	_, r := scopeLedger(t)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", SinceModel: "global.anthropic.claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Range.Source != "sinceModel" || time.Time(*got.Range.From) != t0.Add(15*time.Minute) || *got.SinceModel != "global.anthropic.claude-opus-5-5" {
		t.Errorf("range %+v", got.Range)
	}
	checkScopes(t, got)

	// An explicit from wins over sinceModel.
	from := t0.Add(25 * time.Minute)
	got, err = r.Session(context.Background(), wire.SessionQuery{Session: "s", SinceModel: "claude-opus-5-5", From: &from})
	if err != nil || got.Range.Source != "explicit" || time.Time(*got.Range.From) != from || got.Totals.Coordinator.Responses != 1 {
		t.Errorf("explicit from: %+v %v", got.Range, err)
	}
}

func TestSessionSinceModelNotObserved(t *testing.T) {
	_, r := scopeLedger(t)
	_, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", SinceModel: "claude-haiku-5-5"})
	wantErr(t, err, 400, "since-model-not-observed")
}

func TestSessionRefusals(t *testing.T) {
	s, r := scopeLedger(t)
	_, err := r.Session(context.Background(), wire.SessionQuery{Session: "nope"})
	wantErr(t, err, 404, "session-not-found")
	_, err = r.Session(context.Background(), wire.SessionQuery{Session: "s", RepriceAs: "mystery-model"})
	wantErr(t, err, 400, "reprice-model-not-in-catalog")
	pc := fileCursor(t, s, event.Pi, "/p/s-pi.jsonl", "ws", "s", "", false)
	apply(t, s, pc, rl(rsp{run: event.RunKey{Harness: event.Pi, Session: "s"}, id: "s:1", model: fable, at: t0, out: ip(1)}.ev()))
	_, err = r.Session(context.Background(), wire.SessionQuery{Session: "s"})
	wantErr(t, err, 400, "harness-required")
	if got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", Harness: event.Pi}); err != nil || got.Harness != "pi" {
		t.Errorf("pi session: %v", err)
	}
}

func TestSessionScenarioIsLabeled(t *testing.T) {
	_, r := scopeLedger(t)
	from := t0.Add(15 * time.Minute)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", From: &from, RepriceAs: "claude-haiku-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	jsonEq(t, "scenario", got.Scenario, &wire.Scenario{Label: wire.ScenarioLabel, Model: "claude-haiku-5-5",
		At: *inst(t0.Add(40 * time.Minute)), KnownCostUSD: "0.000035", CostUSD: sp("0.000035"), UnpricedReasons: map[string]int64{}})
	if got.Totals.Sum.KnownCostUSD != "0.000664" {
		t.Errorf("scenario changed recorded cost: %s", got.Totals.Sum.KnownCostUSD)
	}
	to := t0.Add(35 * time.Minute)
	got, _ = r.Session(context.Background(), wire.SessionQuery{Session: "s", From: &from, To: &to, RepriceAs: "claude-haiku-5-5"})
	if got.Scenario == nil || time.Time(got.Scenario.At) != to || got.Scenario.KnownCostUSD != "0.000028" {
		t.Errorf("scenario at range end: %+v", got.Scenario)
	}
	got, _ = r.Session(context.Background(), wire.SessionQuery{Session: "s"})
	if got.Scenario != nil {
		t.Error("scenario without repriceAs")
	}
}

func TestScenarioSkipsCompactionFailed(t *testing.T) {
	s, r := ledgerPair(t)
	k := event.RunKey{Harness: event.Pi, Session: "s"}
	c := fileCursor(t, s, event.Pi, "/p/s.jsonl", "ws", "s", "", false)
	okEv := rsp{run: k, id: "m1", model: fable, at: t0, out: ip(10), terminal: true}.ev()
	failEv := rsp{run: k, id: "m2", model: fable, at: t0.Add(time.Second), in: ip(100), out: ip(50), terminal: true}.ev()
	failEv.Kind = event.ResponseKindCompactionFailed
	apply(t, s, c, rl(okEv), rl(failEv))

	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", RepriceAs: "claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	sc := got.Scenario
	if sc == nil {
		t.Fatal("expected scenario")
	}
	if sc.CostUSD != nil || sc.Unpriced != 1 || !reflect.DeepEqual(sc.UnpricedReasons, map[string]int64{"failed-attempt": 1}) {
		t.Errorf("scenario = %+v", sc)
	}
	if sc.KnownCostUSD != "0.00026" {
		t.Errorf("KnownCostUSD = %s, want 0.00026", sc.KnownCostUSD)
	}
}

func TestCostNullWhenAnythingUnpriced(t *testing.T) {
	s, r := ledgerPair(t)
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: fable, at: t0, out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: "mystery-model", at: t0.Add(time.Second), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m3", model: fable, at: t0.Add(2 * time.Second), terminal: true}.ev()), // output unknown
	)
	got, err := r.Session(context.Background(), wire.SessionQuery{Session: "s", RepriceAs: "claude-opus-5-5"})
	if err != nil {
		t.Fatal(err)
	}
	u := got.Totals.Coordinator
	if u.CostUSD != nil || u.KnownCostUSD != fableResp || u.Unpriced != 2 || u.UnknownCounter != 1 {
		t.Errorf("usage %+v", u)
	}
	if len(got.Segments) != 3 || got.Segments[0].CostUSD == nil || got.Segments[1].CostUSD != nil || got.Segments[2].CostUSD != nil {
		t.Errorf("segments %+v", got.Segments)
	}
	sc := got.Scenario
	if sc.CostUSD != nil || sc.Unpriced != 1 || !reflect.DeepEqual(sc.UnpricedReasons, map[string]int64{"missing-token-count": 1}) ||
		sc.KnownCostUSD != "0.00052" {
		t.Errorf("scenario %+v", sc)
	}
	if !reflect.DeepEqual(got.Coverage.UnpricedReasons, map[string]int64{"missing-token-count": 1, "model-not-in-catalog": 1}) {
		t.Errorf("reasons %v", got.Coverage.UnpricedReasons)
	}
	b, _ := json.Marshal(u)
	if !strings.Contains(string(b), `"costUSD":null`) {
		t.Errorf("json %s", b)
	}
}

func TestUndatedOnlyInWholeSessionAndCoverage(t *testing.T) {
	s, r := ledgerPair(t)
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c, rl(rsp{run: k, id: "m1", model: fable, at: t0, out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: fable, undated: true, out: ip(10), terminal: true}.ev()))
	whole, _ := r.Session(context.Background(), wire.SessionQuery{Session: "s"})
	to := t0.Add(time.Hour)
	ranged, _ := r.Session(context.Background(), wire.SessionQuery{Session: "s", To: &to})
	if whole.Totals.Sum.Responses != 2 || ranged.Totals.Sum.Responses != 1 || ranged.Coverage.Responses.Undated != 1 {
		t.Errorf("whole %d ranged %d undated %d", whole.Totals.Sum.Responses, ranged.Totals.Sum.Responses, ranged.Coverage.Responses.Undated)
	}
	if len(whole.Segments) != 1 || whole.Segments[0].Responses != 1 {
		t.Errorf("segments %+v", whole.Segments)
	}
}

func TestCoordinatorsTruncatesAtOneThousand(t *testing.T) {
	s, r := ledgerPair(t)
	for i := range 1001 {
		sess := fmt.Sprintf("s%04d", i)
		c := fileCursor(t, s, event.Claude, "/p/"+sess+".jsonl", "ws", sess, "", false)
		at := t0.Add(time.Duration(i) * time.Second)
		apply(t, s, c, rl(rsp{run: claudeKey(sess, ""), id: sess + "m", model: fable, at: at, out: ip(1), terminal: true}.ev(),
			rsp{run: claudeKey(sess, "w"), id: sess + "w", model: fable, at: at, out: ip(1), terminal: true}.ev()))
	}
	got, err := r.Coordinators(context.Background(), wire.CoordinatorsQuery{From: t0, To: t0.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || len(got.Sessions) != 1000 || got.Sessions[0].SessionID != "s1000" || got.Sessions[999].SessionID != "s0001" {
		t.Errorf("truncated %v len %d first %s", got.Truncated, len(got.Sessions), got.Sessions[0].SessionID)
	}
}

func TestSeriesDaylightSavingDay(t *testing.T) {
	s, r := ledgerPair(t)
	ny, _ := time.LoadLocation("America/New_York")
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: fable, at: time.Date(2026, 3, 8, 5, 10, 0, 0, time.UTC), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: "", at: time.Date(2026, 3, 8, 7, 30, 0, 0, time.UTC), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m3", model: fable, at: time.Date(2026, 3, 9, 4, 0, 0, 0, time.UTC), out: ip(10), terminal: true}.ev()),
	)
	q := wire.SeriesQuery{From: time.Date(2026, 3, 8, 0, 0, 0, 0, ny), To: time.Date(2026, 3, 9, 0, 0, 0, 0, ny), Bucket: "hour",
		Zone: ny, ZoneName: "America/New_York", GroupBy: "model"}
	got, err := r.Series(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Buckets) != 23 {
		t.Fatalf("buckets %d", len(got.Buckets))
	}
	for i := 1; i < len(got.Buckets); i++ {
		if got.Buckets[i].Start != got.Buckets[i-1].End {
			t.Errorf("bucket %d not contiguous", i)
		}
	}
	if time.Time(got.Buckets[2].Start) != time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC) {
		t.Errorf("bucket 2 starts %v", time.Time(got.Buckets[2].Start))
	}
	if len(got.Groups) != 2 || got.Groups[0].Key != "(unknown)" || got.Groups[1].Key != fable {
		t.Fatalf("groups %+v", got.Groups)
	}
	if got.Groups[1].Values[0].Responses != 1 || got.Groups[0].Values[2].Responses != 1 || len(got.Groups[1].Values) != 23 {
		t.Errorf("values %+v", got.Groups)
	}
	if got.Groups[1].Values[1].Responses != 0 || got.Groups[1].Values[1].KnownCostUSD != "0" {
		t.Errorf("empty bucket %+v", got.Groups[1].Values[1])
	}
	if got.Bucket != "hour" || got.Timezone != "America/New_York" || got.GroupBy != "model" || got.Range.Source != "explicit" {
		t.Errorf("header %+v", got)
	}

	q.Bucket, q.GroupBy = "day", "role"
	q.To = time.Date(2026, 3, 10, 0, 0, 0, 0, ny)
	got, err = r.Series(context.Background(), q)
	if err != nil || len(got.Buckets) != 2 || len(got.Groups) != 1 || got.Groups[0].Key != "main" ||
		got.Groups[0].Values[0].Responses != 2 || got.Groups[0].Values[1].Responses != 1 {
		t.Errorf("day series %+v %v", got.Groups, err)
	}
}

func TestSeriesRefusesTooManyBuckets(t *testing.T) {
	_, r := ledgerPair(t)
	from := t0.Truncate(time.Hour)
	q := wire.SeriesQuery{From: from, To: from.Add(401 * time.Hour), Bucket: "hour", Zone: time.UTC, ZoneName: "UTC", GroupBy: "model"}
	_, err := r.Series(context.Background(), q)
	wantErr(t, err, 400, "too-many-buckets")
	v := map[string][]string{"from": {from.Format(time.RFC3339)}, "to": {q.To.Format(time.RFC3339)}, "timezone": {"UTC"}}
	_, err = wire.ParseSeries(v, t0)
	wantErr(t, err, 400, "too-many-buckets")
	q.To = from.Add(400 * time.Hour)
	if got, err := r.Series(context.Background(), q); err != nil || len(got.Buckets) != 400 || got.Groups == nil {
		t.Errorf("400 buckets: %v", err)
	}
}

func TestCoverageFilesReasonsAndPartialMinutes(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	k := claudeKey("s", "")
	c := fileCursor(t, s, event.Claude, "/p/s.jsonl", "ws", "s", "", false)
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: fable, at: t0.Add(10 * time.Second), out: ip(1)}.ev()),
		rl(rsp{run: k, id: "m2", model: fable, at: t0.Add(50 * time.Second), out: ip(1), firstParty: true}.ev()),
		rl(rsp{run: k, id: "m3", model: "mystery", at: t0.Add(70 * time.Second), out: ip(1)}.ev()),
		rl(rsp{run: k, id: "m4", model: fable, undated: true, out: ip(1)}.ev()))
	mt := t0.Add(-time.Hour)
	behind := Cursor{Dev: 1, Ino: nextIno.Add(1), Path: "/p/b.jsonl", Root: "/p", Workspace: "ws", Harness: event.Claude,
		Kind: Transcript, State: Behind, Size: 100, Consumed: 40, MtimeNS: mt.UnixNano()}
	if _, _, err := s.PutCursor(ctx, behind); err != nil {
		t.Fatal(err)
	}
	e := fileCursor(t, s, event.Claude, "/p/e.jsonl", "ws", "e", "", false)
	g := fileCursor(t, s, event.Claude, "/p/g.jsonl", "ws", "g", "", false)
	o := fileCursor(t, s, event.Claude, "/p/o.jsonl", "other", "o", "", false)
	s.MarkError(ctx, e.ID, "source-unreadable")
	s.MarkGone(ctx, []int64{g.ID})
	_ = o

	from, to := t0.Add(30*time.Second), t0.Add(65*time.Second)
	got, err := r.Coverage(ctx, wire.CoverageQuery{From: &from, To: &to, Workspace: "ws"})
	if err != nil {
		t.Fatal(err)
	}
	want := wire.Coverage{Workspaces: []string{"ws"}, FilesBehind: 1, BytesBehind: 60, FilesError: 1, FilesGone: 1,
		OldestUnreadModifiedAt: inst(mt),
		Responses:              wire.CoverageCounts{NonTerminal: 1, Undated: 1, Subscription: 1},
		UnpricedReasons:        map[string]int64{}, Statement: wire.CoverageStatement}
	if !reflect.DeepEqual(got.Coverage, want) {
		t.Errorf("coverage\n%+v\nwant\n%+v", got.Coverage, want)
	}
	jsonEq(t, "by workspace", got.ByWorkspace, []wire.WorkspaceCoverage{{Workspace: "ws", Coverage: want}})
	if got.Range.Source != "explicit" {
		t.Errorf("source %s", got.Range.Source)
	}

	all, err := r.Coverage(ctx, wire.CoverageQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(all.Coverage.Workspaces, []string{"other", "ws"}) || len(all.ByWorkspace) != 2 ||
		all.Coverage.FilesBehind != 2 || all.Coverage.Responses.NonTerminal != 3 || all.Coverage.Responses.Unpriced != 1 ||
		all.Coverage.Responses.Subscription != 1 ||
		!reflect.DeepEqual(all.Coverage.UnpricedReasons, map[string]int64{"model-not-in-catalog": 1}) || all.Range.Source != "none" {
		t.Errorf("all coverage %+v", all.Coverage)
	}
}

func TestStatusCounts(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	st, err := r.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.LastCommitAt != nil || st.Collector.Present || st.Collector.Reason == nil || *st.Collector.Reason != "not-observable" ||
		st.Collector.Phase != nil || st.Range.Source != "none" || st.Catalog.Revision != embedded(t).Revision() {
		t.Errorf("fresh status %+v", st)
	}
	applyClaudeTree(t, s, "ws", t0)
	c := fileCursor(t, s, event.Claude, "/p/skips.jsonl", "ws", "k", "", false)
	apply(t, s, c, event.Line{Skip: event.SkipAPIError}, event.Line{Skip: event.SkipMalformed})
	s.MarkGone(ctx, []int64{c.ID})
	r.SetCollector(func() wire.Collector { return wire.Collector{Present: true, Phase: sp("idle"), Watch: sp("on")} })
	st, err = r.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.FileStates{Current: 7, Gone: 1}
	if st.Files != want || st.CrossRunDuplicates != 1 || st.Skips != (wire.SkipCounts{APIError: 1, Malformed: 1}) ||
		st.LastCommitAt == nil || st.Generation != gen(t, s) || !st.Collector.Present || *st.Collector.Phase != "idle" ||
		st.Catalog.RepriceRemaining != 0 || st.Catalog.MixedPrices || st.Coverage.FilesGone != 1 {
		t.Errorf("status %+v", st)
	}
	r.SetCollector(nil)
	if st, _ = r.Status(ctx); st.Collector.Present {
		t.Error("collector still present after SetCollector(nil)")
	}
}

func TestVerifyAfterRandomBatches(t *testing.T) {
	ctx := context.Background()
	s, r := ledgerPair(t)
	rng := rand.New(rand.NewSource(7))
	keys := []event.RunKey{claudeKey("s1", ""), claudeKey("s1", "a"), claudeKey("s2", ""), {Harness: event.Pi, Session: "p"}}
	curs := make([]Cursor, len(keys))
	for i, k := range keys {
		curs[i] = fileCursor(t, s, k.Harness, fmt.Sprintf("/p/%d.jsonl", i), []string{"ws", "ws2"}[i%2], k.Session, k.Agent, k.Agent != "")
	}
	maybe := func(v int64) *int64 {
		if rng.Intn(6) == 0 {
			return nil
		}
		return ip(v)
	}
	models := []string{fable, "claude-sonnet-5-5", "mystery", ""}
	for range 60 {
		i := rng.Intn(len(keys))
		var lines []event.Line
		for range 1 + rng.Intn(8) {
			resp := rsp{run: keys[i], id: fmt.Sprintf("r%d", rng.Intn(40)), model: models[rng.Intn(len(models))],
				at: t0.Add(time.Duration(rng.Intn(7200)) * time.Second), undated: rng.Intn(10) == 0,
				terminal: rng.Intn(3) > 0, firstParty: rng.Intn(2) == 0, in: maybe(int64(rng.Intn(1000))),
				out: maybe(int64(rng.Intn(1000))), cr: maybe(int64(rng.Intn(1000))), noDefaultCounters: true}
			switch rng.Intn(3) {
			case 0:
				resp.w5, resp.w1 = maybe(int64(rng.Intn(100))), maybe(int64(rng.Intn(100)))
			case 1:
				resp.un = maybe(int64(rng.Intn(100)))
			}
			lines = append(lines, rl(resp.ev()))
		}
		curs[i].Consumed += int64(len(lines))
		curs[i].Size, curs[i].State = curs[i].Consumed, Current
		if _, err := s.Apply(ctx, Batch{Cursor: curs[i], Lines: lines}); err != nil {
			t.Fatal(err)
		}
	}
	v, err := r.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !v.OK || len(v.Differences) != 0 || v.MinuteRows == 0 || fmt.Sprint(v.RunRows) != q1(t, s, `SELECT count(*) FROM run_totals`) ||
		v.Generation != gen(t, s) {
		t.Fatalf("verify %+v", v)
	}
	checkFold(t, s)

	if _, err := s.db.Exec(`UPDATE minute_usage SET input = input + 1 WHERE minute = (SELECT min(minute) FROM minute_usage)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM run_totals WHERE run_id = (SELECT min(run_id) FROM run_totals)`); err != nil {
		t.Fatal(err)
	}
	v, err = r.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.OK || len(v.Differences) == 0 {
		t.Fatalf("verify after tampering %+v", v)
	}
	var sawMinute, sawMissing bool
	for _, d := range v.Differences {
		if d.Table == "minute_usage" && d.Column == "input" && d.Stored != nil && d.Recomputed != nil && *d.Stored == *d.Recomputed+1 {
			sawMinute = true
		}
		if d.Table == "run_totals" && d.Stored == nil && d.Recomputed != nil {
			sawMissing = true
		}
	}
	if !sawMinute || !sawMissing {
		t.Errorf("differences %+v", v.Differences)
	}
}

func TestReaderAnswersAreReadOnlySnapshots(t *testing.T) {
	ctx := context.Background()
	_, r := scopeLedger(t)
	if _, err := r.db.ExecContext(ctx, `DELETE FROM facts`); err == nil {
		t.Error("reader connection accepted a write")
	}
	got, err := r.Session(ctx, wire.SessionQuery{Session: "s"})
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, run := range got.Runs {
		if run.Scope != "outside" {
			sum += run.InRange.Responses
		}
	}
	if sum != got.Totals.Sum.Responses {
		t.Errorf("runs sum %d totals %d", sum, got.Totals.Sum.Responses)
	}
}

// testWeights are synthetic quota weights, large enough that a ten-token response shows: $0.0005 of Fable is
// 2% of the five-hour bar and 0.5% of the weekly bar. Opus has rates and a weekly weight only.
func testWeights(t testing.TB) *quotaweights.Weights {
	t.Helper()
	w, err := quotaweights.Parse([]byte(`{"generated": "2026-11-16T15:00:00Z", "fitted_from": "2026-11-01T00:00:00Z",
	 "fitted_through": "2026-11-16T14:45:00Z", "seat_price_usd_per_month": 100, "intervals": {"five_hour": 4, "seven_day": 4},
	 "models": {
	  "claude-fable-5-2": {"name": "Fable 5.2",
	    "usd_per_million_tokens": {"input": 8, "output": 40, "cache_read": 0.2, "cache_write": 10, "cache_write_1h": 16},
	    "percent_per_usd": {"five_hour": 4000, "seven_day": 1000}},
	  "claude-opus-5-5": {"name": "Opus 5.5",
	    "usd_per_million_tokens": {"input": 4, "output": 20, "cache_read": 0.2, "cache_write": 5, "cache_write_1h": 8},
	    "percent_per_usd": {"five_hour": null, "seven_day": 500}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestStatusQueryPlansUseIndexes(t *testing.T) {
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	pDups := explainPlan(t, s, `SELECT count(*) FROM facts WHERE claims > 1`)
	if !strings.Contains(pDups, "facts_cross_run_dups") {
		t.Errorf("facts claims > 1 query does not use facts_cross_run_dups index:\n%s", pDups)
	}

	pUnlinked := explainPlan(t, s, `SELECT count(*) FROM facts f JOIN runs r ON r.id = f.run_id WHERE r.agent_id = ?`, UnlinkedWorkerAgent)
	if !strings.Contains(pUnlinked, "runs_agent_id") {
		t.Errorf("unlinked worker query does not use runs_agent_id index:\n%s", pUnlinked)
	}

	pReqs := explainPlan(t, s, `SELECT coalesce(sum(recorded), 0), coalesce(sum(recorded AND twin), 0),
  coalesce(sum(recorded AND NOT twin AND NOT held), 0), coalesce(sum(token_mismatch), 0), coalesce(sum(channel_mismatch), 0),
  coalesce(sum(held), 0), coalesce(sum(held AND ambiguous), 0), coalesce(sum(id_conflict), 0)
FROM requests
WHERE recorded != 0 OR token_mismatch != 0 OR channel_mismatch != 0 OR held != 0 OR id_conflict != 0`)
	if !strings.Contains(pReqs, "requests_status_flags") {
		t.Errorf("requests status flags query does not use requests_status_flags index:\n%s", pReqs)
	}
}

func TestMigrateV11ToV12AndBackupPruning(t *testing.T) {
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

	path := filepath.Join(dir, FileName)
	// Plant older pre-migration backups to verify they are pruned once v11->v12 succeeds.
	for _, old := range []string{".bak-v6", ".bak-v8", ".bak-v9"} {
		if err := os.WriteFile(path+old, []byte("old-backup"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rawDB(t, path,
		`DROP INDEX IF EXISTS facts_cross_run_dups`,
		`DROP INDEX IF EXISTS runs_agent_id`,
		`DROP INDEX IF EXISTS requests_status_flags`,
		`PRAGMA user_version = 11`,
	)

	// Pre-v12 read-only open is refused when SchemaVersion >= 13.
	if _, err := OpenReadOnly(ctx, dir, cat); err == nil {
		t.Fatal("reader opened a schema 11 ledger")
	}

	s = openAt(t, dir, cat)
	defer s.Close()
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if wantGen := g + int64(SchemaVersion-11); gen(t, s) != wantGen {
		t.Errorf("generation = %d, want %d", gen(t, s), wantGen)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v11"); err != nil {
		t.Errorf("latest backup .bak-v11 missing: %v", err)
	}
	for _, old := range []string{".bak-v6", ".bak-v8", ".bak-v9"} {
		if _, err := os.Stat(path + old); !os.IsNotExist(err) {
			t.Errorf("older backup %s was not pruned", old)
		}
	}
	for _, idx := range []string{"facts_cross_run_dups", "runs_agent_id", "requests_status_flags"} {
		if got := q1(t, s, fmt.Sprintf(`SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = '%s'`, idx)); got != "1" {
			t.Errorf("index %s missing after v11->v12 migration", idx)
		}
	}
}
