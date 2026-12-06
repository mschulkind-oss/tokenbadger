package collect

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
)

const (
	piNestedID  = "33333333-3333-4333-8333-333333333333"
	piSiblingID = "44444444-4444-4444-8444-444444444444"
	piForkID    = "55555555-5555-4555-8555-555555555555"
	auxModel    = "claude-sonnet-5-5"
	auxBdrk     = "amazon-bedrock"
)

func appendFile(t *testing.T, path string, lines ...[]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ledgertest.Append(t, path, lines...)
}

func ledgerRows(t *testing.T, dir, q string, args ...any) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, ledger.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rs.Close()
	cols, _ := rs.Columns()
	var out []string
	for rs.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = v.String
		}
		out = append(out, strings.Join(parts, "|"))
	}
	return out
}

func syncDir(t *testing.T, workspaces ...string) string {
	t.Helper()
	dir := realState(t)
	s := openReal(t, dir)
	if _, err := syncReal(t, context.Background(), s, rootsOf(workspaces...)); err != nil {
		t.Fatalf("sync: %v", err)
	}
	s.Close()
	verifyOK(t, openReader(t, dir))
	return dir
}

func TestClaudeWorkflowAgentLinkedByPath(t *testing.T) {
	w := tempDir(t)
	tree := ledgertest.WriteClaudeTree(t, claudeRoot(w), t0)
	wf := filepath.Join(tree.Project, tree.Session, "subagents", "workflows", "wf_abc")
	appendFile(t, filepath.Join(wf, "agent-wf1.jsonl"), ledgertest.ClaudeLines(tree.Session, "wf1", "/w", ledgertest.Resp{
		ID: "msg_bdrk_wf1", Model: auxModel, Wire: "global.anthropic." + auxModel, At: t0, Input: 5, Output: 6, Terminal: true})...)
	appendFile(t, filepath.Join(wf, "agent-wf1.meta.json"), []byte(`{"agentType":"workflow-step","spawnDepth":1,"workflowPhase":"one"}`))
	appendFile(t, filepath.Join(wf, "journal.jsonl"), []byte(`{"type":"started","agentId":"wf1"}`))
	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT r.role, p.agent_id, r.link_evidence, r.agent_type, t.responses FROM runs r
	  JOIN runs p ON p.id = r.parent_run_id JOIN run_totals t ON t.run_id = r.id WHERE r.agent_id = 'wf1'`)
	if want := []string{"subagent||path|workflow-step|1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("workflow run %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT count(*) FROM files WHERE path LIKE '%journal.jsonl'`); got[0] != "0" {
		t.Errorf("journal tracked")
	}
}

func TestCloudUsageFoldsIntoTranscriptsThroughCollector(t *testing.T) {
	w := tempDir(t)
	root := claudeRoot(w)
	project := filepath.Join(root, "-placeholder-project")
	const session = "aaaaaaaa-0000-4000-8000-000000000001"
	appendFile(t, filepath.Join(project, session+".jsonl"), ledgertest.ClaudeLines(session, "", "/w", ledgertest.Resp{
		ID: "msg_01a", Model: auxModel, At: t0, Blocks: 2, Input: 10, Output: 40, CacheRead: 100, Terminal: false, RequestID: "req_a"})...)
	cu := filepath.Join(root, ".cloud-usage")
	rec := func(id, qs string, out int64) []byte {
		return ledgertest.CloudUsageLine(ledgertest.CloudRecord{RequestID: id, Session: session, Model: auxModel,
			QuerySource: qs, At: t0, Input: 10, Output: out, CacheRead: 100})
	}
	appendFile(t, filepath.Join(cu, "claude-v2", "0123456789abcdef0123456789abcdef.jsonl"),
		ledgertest.CloudUsageOther("turn.step", t0), rec("req_a", "repl_main_thread", 45), rec("req_b", "generate_session_title", 7),
		ledgertest.CloudUsageLine(ledgertest.CloudRecord{Session: session, At: t0}))
	appendFile(t, filepath.Join(cu, "claude-v1", "old.jsonl"), rec("req_c", "sdk", 9))
	appendFile(t, filepath.Join(cu, "stray.jsonl"), rec("req_d", "sdk", 9))
	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT f.response_id, f.output, f.terminal, q.query_source, q.token_mismatch FROM facts f
	  JOIN requests q ON q.fact_id = f.id ORDER BY 1`)
	want := []string{"msg_01a|45|1|repl_main_thread|1", "request:req_b|7|1|generate_session_title|0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("facts %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT count(*), sum(skip_other), sum(skip_incomplete) FROM files WHERE path LIKE '%.cloud-usage%'`); got[0] != "1|1|1" {
		t.Errorf("cloud-usage files %v", got)
	}
	r := openReader(t, dir)
	st, err := r.Status(context.Background())
	if err != nil || st.Requests.Recorded != 2 || st.Requests.Twinned != 1 || st.Requests.Background != 1 ||
		st.Skips.Other != 1 || st.Skips.Incomplete != 1 {
		t.Errorf("status %+v %+v %v", st.Requests, st.Skips, err)
	}
}

func TestPiNestedRunAndForkLinkedFromHeaders(t *testing.T) {
	w := tempDir(t)
	parent, child := ledgertest.WritePiTree(t, piRoot(w), t0)
	sec := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }
	sibling := filepath.Join(filepath.Dir(filepath.Dir(child)), "run-1", "session.jsonl")
	appendFile(t, sibling, ledgertest.PiHeader(piSiblingID, "/w", parent, sec(5)),
		ledgertest.PiResponse("message", "s1", sec(6), auxModel, auxBdrk, 1, 1, 0, 0, "stop"))
	nested := filepath.Join(filepath.Dir(child), "session", piNestedID, "run-0", "session.jsonl")
	appendFile(t, nested, ledgertest.PiHeader(piNestedID, "/w", child, sec(8)),
		ledgertest.PiResponse("message", "n1", sec(9), auxModel, auxBdrk, 3, 2, 0, 0, "stop"))
	fork := filepath.Join(strings.TrimSuffix(parent, ".jsonl"), "forks", piForkID, sec(20).Format("2006-01-02T15-04-05.000Z")+"_"+piForkID+".jsonl")
	appendFile(t, fork, ledgertest.PiHeader(piForkID, "/w", parent, sec(20)),
		ledgertest.PiResponse("message", "p1", sec(1), auxModel, auxBdrk, 100, 50, 200, 30, "stop"),
		ledgertest.PiResponse("message", "f1", sec(21), auxModel, auxBdrk, 7, 7, 0, 0, "stop"))
	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT r.session_id, p.session_id, r.link_evidence FROM runs r JOIN runs p ON p.id = r.parent_run_id
	  WHERE r.session_id IN (?, ?) ORDER BY 1`, piNestedID, piForkID)
	want := []string{piNestedID + "|" + piChildID + "|session-header", piForkID + "|" + piParentID + "|session-header"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("links %v", got)
	}
	got = ledgerRows(t, dir, `SELECT f.response_id, r.session_id, f.claims FROM facts f JOIN runs r ON r.id = f.run_id
	  WHERE f.response_id IN (?, ?) ORDER BY 1`, piParentID+":p1", piParentID+":f1")
	want = []string{piParentID + ":f1|" + piForkID + "|1", piParentID + ":p1|" + piParentID + "|2"}
	if got := ledgerRows(t, dir, `SELECT count(*) FROM facts WHERE response_id LIKE ?`, piForkID+"%"); got[0] != "0" {
		t.Errorf("fork rows keyed by the fork's own session: %v", got)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("fork facts %v", got)
	}
}

func TestPiAuxiliaryUsageLogs(t *testing.T) {
	w := tempDir(t)
	parent, _ := ledgertest.WritePiTree(t, piRoot(w), t0)
	stamp := t0.UTC().Format("2006-01-02T15:04:05.000Z")
	appendFile(t, strings.TrimSuffix(parent, ".jsonl")+"-pi-automode.jsonl",
		[]byte(`{"type":"decision","sessionId":"`+piParentID+`","reason":"placeholder"}`),
		[]byte(`{"type":"message","timestamp":"`+stamp+`","message":{"role":"assistant","model":"global.openai.gpt-6.1-sol","usage":{"input":10,"output":5,"cacheRead":0,"cacheWrite":0}}}`))
	ledgertest.Append(t, parent+".recap-usage.jsonl",
		[]byte(`{"phase":"settled","attemptId":"a1","sessionId":"`+piParentID+`","timestamp":"`+stamp+`","model":"`+auxModel+`","provider":"amazon-bedrock","usage":{"input":3,"output":2,"cacheRead":0,"cacheWrite":0}}`))
	wc := filepath.Join(w, ".yolo", "home", "pi", "agent", "work-control", "--placeholder-project--")
	appendFile(t, filepath.Join(wc, "session-name.jsonl"),
		[]byte(`{"purpose":"session-name","sessionId":"`+piParentID+`","requestStartedAt":`+itoa(t0.UnixMilli())+`,"request":{"text":"placeholder"},`+
			`"attempts":[{"model":"amazon-bedrock/global.openai.gpt-6.1-sol","provider":"amazon-bedrock","ok":true,"usage":{"input":4,"output":1,"cacheRead":0,"cacheWrite":0}}]}`))
	appendFile(t, filepath.Join(wc, "events.jsonl"), []byte(`{"usage":{"input":999}}`))
	dir := syncDir(t, w)
	got := ledgerRows(t, dir, `SELECT substr(f.response_id, 38, instr(substr(f.response_id, 38), ':') - 1), r.session_id, f.input
	  FROM facts f JOIN runs r ON r.id = f.run_id WHERE f.response_id NOT GLOB '*:[pc][0-9]' ORDER BY 1`)
	want := []string{"automode|" + piParentID + "|10", "recap|" + piParentID + "|3", "wc|" + piParentID + "|4"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("auxiliary facts %v", got)
	}
	if got := ledgerRows(t, dir, `SELECT count(*) FROM files WHERE path LIKE '%events.jsonl'`); got[0] != "0" {
		t.Errorf("events log tracked")
	}
}

func TestDirectoryCapKeepsNewestNamesAndIsVisible(t *testing.T) {
	old := maxDirEntries
	maxDirEntries = 2
	t.Cleanup(func() { maxDirEntries = old })
	w := tempDir(t)
	project := filepath.Join(claudeRoot(w), "p")
	for _, s := range []string{"s2", "s1", "s3"} {
		appendFile(t, filepath.Join(project, s+".jsonl"), ledgertest.ClaudeLines(s, "", "/w", ledgertest.Resp{
			ID: "msg_" + s, Model: auxModel, At: t0, Input: 1, Output: 1, Terminal: true})...)
	}
	dir := realState(t)
	s := openReal(t, dir)
	defer s.Close()
	res, err := syncReal(t, context.Background(), s, rootsOf(w))
	if err != nil || res.DirsCapped != 1 {
		t.Fatalf("sync %+v %v", res, err)
	}
	got := ledgerRows(t, dir, `SELECT path FROM files ORDER BY path`)
	if want := []string{filepath.Join(project, "s2.jsonl"), filepath.Join(project, "s3.jsonl")}; !reflect.DeepEqual(got, want) {
		t.Errorf("files %v", got)
	}
	st, err := openReader(t, dir).Status(context.Background())
	if err != nil || st.DirsCapped != 1 {
		t.Errorf("status dirsCapped %d %v", st.DirsCapped, err)
	}
}

func TestNativeCloudUsageLabelsFromSessions(t *testing.T) {
	native := tempDir(t)
	const known, unknown = "aaaaaaaa-0000-4000-8000-000000000001", "aaaaaaaa-0000-4000-8000-000000000002"
	appendFile(t, filepath.Join(native, "-placeholder-project", known+".jsonl"), ledgertest.ClaudeLines(known, "", "/w", ledgertest.Resp{
		ID: "msg_01a", Model: auxModel, At: t0, Input: 1, Output: 1, Terminal: true, RequestID: "req_a"})...)
	rec := func(id, session string) []byte {
		return ledgertest.CloudUsageLine(ledgertest.CloudRecord{RequestID: id, Session: session, Model: auxModel,
			QuerySource: "compact", At: t0, Input: 5, Output: 5})
	}
	appendFile(t, filepath.Join(native, ".cloud-usage", "claude-v2", "0123456789abcdef0123456789abcdef.jsonl"),
		rec("req_u", unknown), rec("req_k", known))
	dir := realState(t)
	s := openReal(t, dir)
	if _, err := syncReal(t, context.Background(), s, func() []Root {
		return HistoryRoots(nil, map[string][]string{"claude": {native}})
	}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	verifyOK(t, openReader(t, dir))
	got := ledgerRows(t, dir, `SELECT response_id, workspace FROM facts ORDER BY 1`)
	want := []string{"msg_01a|-placeholder-project", "request:req_k|-placeholder-project", "request:req_u|"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("labels %v", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
