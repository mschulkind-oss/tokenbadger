package ledger

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// step is one batch for a file of a scenario: transcript lines or a sidecar.
type step struct {
	file    int
	lines   []event.Line
	sidecar *event.Sidecar
}

type linkFile struct {
	h                    event.Harness
	kind                 FileKind
	path, session, agent string
	subagent             bool
}

func runSteps(t *testing.T, files []linkFile, steps []step, order []int) *Store {
	t.Helper()
	ctx := context.Background()
	s := openTest(t)
	curs := make([]Cursor, len(files))
	for i, f := range files {
		curs[i] = fileCursor(t, s, f.h, f.path, "ws", f.session, f.agent, f.subagent)
		if f.kind == SidecarKind {
			curs[i].Kind = SidecarKind
			var err error
			if curs[i], _, err = s.PutCursor(ctx, curs[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, i := range order {
		st := steps[i]
		c := curs[st.file]
		c.Consumed++
		c.Size, c.State = c.Consumed, Current
		if _, err := s.Apply(ctx, Batch{Cursor: c, Lines: st.lines, Sidecar: st.sidecar}); err != nil {
			t.Fatal(err)
		}
		curs[st.file] = c
	}
	checkFold(t, s)
	return s
}

func linkOf(t *testing.T, s *Store, h event.Harness, session, agent string) string {
	t.Helper()
	return q1(t, s, `SELECT p.session_id, p.agent_id, r.link_evidence, r.launch_tool_use_id, r.requested_alias, r.agent_type,
	  r.requested_effort, r.resolved_model, r.depth, r.has_request FROM runs r LEFT JOIN runs p ON p.id = r.parent_run_id
	  WHERE r.harness = ? AND r.session_id = ? AND r.agent_id = ?`, string(h), session, agent)
}

func allOrders(t *testing.T, files []linkFile, steps []step, check func(t *testing.T, s *Store)) {
	t.Helper()
	var ref []string
	for _, p := range permutations(len(steps)) {
		s := runSteps(t, files, steps, p)
		check(t, s)
		got := rows(t, s.db, runsQ)
		if ref == nil {
			ref = got
		} else if !reflect.DeepEqual(got, ref) {
			t.Fatalf("order %v: runs\n%v\nwant\n%v", p, got, ref)
		}
	}
}

func TestLinkClaudeLaunchRecordAnyOrder(t *testing.T) {
	main, child := claudeKey("s", ""), claudeKey("s", "a")
	files := []linkFile{
		{event.Claude, Transcript, "/p/s.jsonl", "s", "", false},
		{event.Claude, Transcript, "/p/s/subagents/agent-a.jsonl", "s", "a", true},
		{event.Claude, SidecarKind, "/p/s/subagents/agent-a.meta.json", "", "", false},
	}
	steps := []step{
		{file: 0, lines: []event.Line{
			rl(rsp{run: main, id: "m", model: fable, at: t0, out: ip(1), terminal: true}.ev()),
			{Launches: []event.Launch{{Parent: main, ToolUseID: "tu", Alias: "opus", AgentType: "worker", At: t0, HasTime: true}}},
		}},
		{file: 1, lines: []event.Line{rl(rsp{run: child, id: "c", model: "claude-sonnet-5-5", at: t0.Add(time.Second), out: ip(1)}.ev())}},
		{file: 2, sidecar: &event.Sidecar{Harness: event.Claude, Session: "s", Agent: "a", ToolUseID: "tu", Alias: "sonnet", Effort: "low", Depth: ip(1)}},
		{file: 0, lines: []event.Line{{Results: []event.LaunchResult{{Parent: main, ToolUseID: "tu", ChildAgent: "a", ResolvedModel: "claude-sonnet-5-5"}}}}},
	}
	allOrders(t, files, steps, func(t *testing.T, s *Store) {
		// Alias and type from the launch, effort from the sidecar, resolved model from the result.
		if got := linkOf(t, s, event.Claude, "s", "a"); got != "s||launch-record|tu|opus|worker|low|claude-sonnet-5-5|1|1" {
			t.Errorf("child link %s", got)
		}
		if got := linkOf(t, s, event.Claude, "s", ""); got != "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|0" {
			t.Errorf("main link %s", got)
		}
	})
}

func TestLinkClaudeChildAgentFromResult(t *testing.T) {
	main, child := claudeKey("s", ""), claudeKey("s", "b")
	files := []linkFile{
		{event.Claude, Transcript, "/p/s.jsonl", "s", "", false},
		{event.Claude, Transcript, "/p/s/subagents/agent-b.jsonl", "s", "b", true},
	}
	steps := []step{
		{file: 0, lines: []event.Line{{Launches: []event.Launch{{Parent: main, ToolUseID: "tu2", Alias: "haiku", Effort: "medium"}}}}},
		{file: 0, lines: []event.Line{{Results: []event.LaunchResult{{Parent: main, ToolUseID: "tu2", ChildAgent: "b"}}}}},
		{file: 1, lines: []event.Line{rl(rsp{run: child, id: "c", model: fable, at: t0, out: ip(1)}.ev())}},
	}
	allOrders(t, files, steps, func(t *testing.T, s *Store) {
		if got := linkOf(t, s, event.Claude, "s", "b"); got != "s||launch-record|tu2|haiku|NULL|medium|NULL|NULL|1" {
			t.Errorf("child link %s", got)
		}
	})
}

func TestLinkClaudePathFallback(t *testing.T) {
	main, child := claudeKey("s", ""), claudeKey("s", "c")
	files := []linkFile{
		{event.Claude, Transcript, "/p/s.jsonl", "s", "", false},
		{event.Claude, Transcript, "/p/s/subagents/agent-c.jsonl", "s", "c", true},
	}
	steps := []step{
		{file: 0, lines: []event.Line{rl(rsp{run: main, id: "m", model: fable, at: t0, out: ip(1)}.ev())}},
		{file: 1, lines: []event.Line{rl(rsp{run: child, id: "c", model: fable, at: t0, out: ip(1)}.ev())}},
	}
	allOrders(t, files, steps, func(t *testing.T, s *Store) {
		if got := linkOf(t, s, event.Claude, "s", "c"); got != "s||path|NULL|NULL|NULL|NULL|NULL|NULL|0" {
			t.Errorf("child link %s", got)
		}
	})
	// Alone, a child with no main run and no launch is unlinked.
	s := runSteps(t, files, steps, []int{1})
	if got := linkOf(t, s, event.Claude, "s", "c"); got != "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|0" {
		t.Errorf("lone child link %s", got)
	}
}

func piSteps(parentRef string, files []linkFile) []step {
	var steps []step
	for i, f := range files {
		h := &event.Header{Session: f.session}
		if f.subagent {
			h.ParentSession = parentRef
		}
		steps = append(steps, step{file: i, lines: []event.Line{
			{Header: h},
			rl(rsp{run: event.RunKey{Harness: event.Pi, Session: f.session}, id: f.session + ":1", model: fable, at: t0, out: ip(1)}.ev()),
		}})
	}
	return steps
}

func TestLinkPiSessionHeader(t *testing.T) {
	// The child recorded its parent's path inside a jail; the collector sees another mount point.
	ref := "/home/agent/.pi/agent/sessions/--work--/2026-11-16_parent.jsonl"
	files := []linkFile{
		{event.Pi, Transcript, "/mnt/host/sessions/--work--/2026-11-16_parent.jsonl", "pp", "", false},
		{event.Pi, Transcript, "/mnt/host/sessions/--work--/2026-11-16_parent/child.jsonl", "pc", "", true},
	}
	allOrders(t, files, piSteps(ref, files), func(t *testing.T, s *Store) {
		if got := linkOf(t, s, event.Pi, "pc", ""); got != "pp||session-header|NULL|NULL|NULL|NULL|NULL|NULL|0" {
			t.Errorf("child link %s", got)
		}
		if got := q1(t, s, `SELECT role, parent_ref FROM runs WHERE session_id = 'pc'`); got != "subagent|"+ref {
			t.Errorf("child run %s", got)
		}
	})
}

func TestLinkPiBaseNameMatchingTwoFilesStaysUnlinked(t *testing.T) {
	ref := "/jail/sessions/dup.jsonl"
	files := []linkFile{
		{event.Pi, Transcript, "/a/dup.jsonl", "p1", "", false},
		{event.Pi, Transcript, "/b/dup.jsonl", "p2", "", false},
		{event.Pi, Transcript, "/a/dup/child.jsonl", "pc", "", true},
	}
	allOrders(t, files, piSteps(ref, files), func(t *testing.T, s *Store) {
		if got := linkOf(t, s, event.Pi, "pc", ""); got != "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|0" {
			t.Errorf("child link %s", got)
		}
	})
	// With only one of them read, the match is unique and links.
	s := runSteps(t, files, piSteps(ref, files), []int{2, 0})
	if got := linkOf(t, s, event.Pi, "pc", ""); got != "p1||session-header|NULL|NULL|NULL|NULL|NULL|NULL|0" {
		t.Errorf("unique match link %s", got)
	}
}

func TestLinkPiNoMatchStaysUnlinked(t *testing.T) {
	files := []linkFile{
		{event.Pi, Transcript, "/a/parent.jsonl", "pp", "", false},
		{event.Pi, Transcript, "/a/parent/child.jsonl", "pc", "", true},
	}
	s := runSteps(t, files, piSteps("/jail/elsewhere.jsonl", files), []int{0, 1})
	if got := linkOf(t, s, event.Pi, "pc", ""); got != "NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|NULL|0" {
		t.Errorf("child link %s", got)
	}
}
