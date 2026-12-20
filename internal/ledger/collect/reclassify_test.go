package collect

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func piSessionV3(sessID, msgID string, inTok, outTok, crTok, cwTok int64) string {
	return `{"type":"session","version":3,"id":"` + sessID + `","timestamp":"2026-12-19T05:03:12.244Z","cwd":"/workspace"}` + "\n" +
		`{"type":"model_change","id":"mc-` + msgID + `","parentId":null,"timestamp":"2026-12-19T05:03:12.300Z","provider":"amazon-bedrock","modelId":"global.openai.gpt-6.2-sol"}` + "\n" +
		`{"type":"message","id":"` + msgID + `","parentId":"mc-` + msgID + `","timestamp":"2026-12-19T05:03:15.000Z","message":{"role":"assistant","api":"bedrock-converse-stream","provider":"amazon-bedrock","model":"global.openai.gpt-6.2-sol","stopReason":"stop","timestamp":1797656595000,"usage":{"input":` +
		itoa(inTok) + `,"output":` + itoa(outTok) + `,"cacheRead":` + itoa(crTok) + `,"cacheWrite":` + itoa(cwTok) + `}}}` + "\n"
}

func writePiFile(t *testing.T, ws, sessFile, body string) (root, path string, id devIno, size, mtime int64, headHash []byte, headLen int64) {
	t.Helper()
	root = filepath.Join(ws, ".yolo", "unified-home", ".pi", "agent", "sessions")
	dir := filepath.Join(root, "--workspace--")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, sessFile)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := statIDs(fi)
	if !ok {
		t.Fatal("statIDs failed")
	}
	raw := []byte(body)
	n := min(len(raw), headMax)
	sum := sha256.Sum256(raw[:n])
	return root, path, id, fi.Size(), fi.ModTime().UnixNano(), sum[:], int64(n)
}

func TestReconcile_ReclassifiesInodeReuseFromClaudeSidecarAndTranscriptToPi(t *testing.T) {
	ctx := context.Background()
	stateDir := filepath.Join(tempDir(t), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := ledger.Open(ctx, stateDir, catalog(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	wsOld := filepath.Join(tempDir(t), "yolo-jail")
	wsNew := filepath.Join(tempDir(t), "vantage")

	piRoot, piFromSidecarPath, sidecarIno, sidecarSize, _, _, _ := writePiFile(
		t, wsNew, "2026-12-19T05-22-22-558Z_11111111-2222-3333-4444-555555555555.jsonl",
		piSessionV3("11111111-2222-3333-4444-555555555555", "m1", 123, 45, 678, 90),
	)
	_, piFromTranscriptPath, transcriptIno, transcriptSize, _, _, _ := writePiFile(
		t, wsNew, "2026-12-19T05-03-12-244Z_22222222-2222-3333-4444-555555555555.jsonl",
		piSessionV3("22222222-2222-3333-4444-555555555555", "m2", 200, 55, 1000, 10),
	)

	oldClaudeRoot := filepath.Join(wsOld, ".yolo", "unified-home", ".claude", "projects")
	oldSidecarCur, _, err := s.PutCursor(ctx, ledger.Cursor{
		Dev: sidecarIno.dev, Ino: sidecarIno.ino,
		Path:      filepath.Join(oldClaudeRoot, "proj", "c52c28a9-58bb-4b13-be63-f7354949c4f6", "subagents", "agent-a05e.meta.json"),
		Root:      oldClaudeRoot,
		Workspace: wsOld,
		Harness:   event.Claude,
		Kind:      ledger.SidecarKind,
		Consumed:  238,
		Size:      238,
		State:     ledger.Current,
		Session:   "c52c28a9-58bb-4b13-be63-f7354949c4f6",
		Agent:     "a05e",
		Subagent:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	depth := int64(1)
	if _, err := s.Apply(ctx, ledger.Batch{
		Cursor: oldSidecarCur,
		Sidecar: &event.Sidecar{
			Harness:   event.Claude,
			Session:   "c52c28a9-58bb-4b13-be63-f7354949c4f6",
			Agent:     "a05e",
			Alias:     "opus",
			AgentType: "workflow-subagent",
			Depth:     &depth,
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.PutCursor(ctx, ledger.Cursor{
		Dev: transcriptIno.dev, Ino: transcriptIno.ino,
		Path:      filepath.Join(oldClaudeRoot, "proj", "c52c28a9-58bb-4b13-be63-f7354949c4f6", "subagents", "agent-a16e.jsonl"),
		Root:      oldClaudeRoot,
		Workspace: wsOld,
		Harness:   event.Claude,
		Kind:      ledger.Transcript,
		Consumed:  1024,
		Size:      1024,
		State:     ledger.Current,
		Session:   "c52c28a9-58bb-4b13-be63-f7354949c4f6",
		Agent:     "a16e",
		Subagent:  true,
	}); err != nil {
		t.Fatal(err)
	}

	col := New(opts(s, func() []Root {
		return []Root{{Path: piRoot, Harness: event.Pi, Workspace: wsNew, Base: wsNew}}
	}))
	mustSync(t, col)

	cursors, err := s.Cursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]ledger.Cursor{}
	for _, cur := range cursors {
		byPath[cur.Path] = cur
	}
	for _, tc := range []struct {
		name string
		path string
		size int64
	}{
		{"reused-from-claude-sidecar", piFromSidecarPath, sidecarSize},
		{"reused-from-claude-transcript", piFromTranscriptPath, transcriptSize},
	} {
		cur, ok := byPath[tc.path]
		if !ok {
			t.Fatalf("%s: cursor not found for %s", tc.name, tc.path)
		}
		if cur.Harness != event.Pi || cur.Kind != ledger.Transcript || cur.Workspace != wsNew {
			t.Fatalf("%s: misclassified cursor: harness=%q kind=%q workspace=%q (want pi/transcript/%q)", tc.name, cur.Harness, cur.Kind, cur.Workspace, wsNew)
		}
		if cur.State != ledger.Current || cur.ErrorCode != "" || cur.Consumed != tc.size {
			t.Fatalf("%s: bad cursor state: state=%q err=%q consumed=%d want=%d", tc.name, cur.State, cur.ErrorCode, cur.Consumed, tc.size)
		}
		if cur.Agent != "" || cur.Subagent {
			t.Fatalf("%s: stale Claude subagent metadata kept: agent=%q subagent=%v", tc.name, cur.Agent, cur.Subagent)
		}
	}

	gotFacts := ledgerRows(t, stateDir, `SELECT harness, workspace, count(*), sum(input), sum(output), sum(cache_read) FROM facts GROUP BY harness, workspace ORDER BY harness`)
	wantFacts := []string{"pi|" + wsNew + "|2|323|100|1678"}
	if len(gotFacts) != 1 || gotFacts[0] != wantFacts[0] {
		t.Fatalf("Pi accounting mismatch: got=%v want=%v", gotFacts, wantFacts)
	}
	// Historical Claude sidecar metadata remains preserved.
	gotSidecars := ledgerRows(t, stateDir, `SELECT harness, session_id, agent_id FROM sidecars`)
	if len(gotSidecars) != 1 || gotSidecars[0] != "claude|c52c28a9-58bb-4b13-be63-f7354949c4f6|a05e" {
		t.Fatalf("historical sidecar row lost: got=%v", gotSidecars)
	}
}

func TestReconcile_RecoversPersistedMisclassifiedErrorAndSilentlyCurrentRows(t *testing.T) {
	ctx := context.Background()
	stateDir := filepath.Join(tempDir(t), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := ledger.Open(ctx, stateDir, catalog(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	wsOld := filepath.Join(tempDir(t), "yolo-jail")
	wsNew := filepath.Join(tempDir(t), "vantage")

	piRoot, errPath, errIno, errSize, errMtime, _, _ := writePiFile(
		t, wsNew, "2026-12-19T05-22-22-558Z_33333333-2222-3333-4444-555555555555.jsonl",
		piSessionV3("33333333-2222-3333-4444-555555555555", "m3", 123, 45, 678, 90),
	)
	_, curPath, curIno, curSize, curMtime, curHash, curHeadLen := writePiFile(
		t, wsNew, "2026-12-19T05-03-12-244Z_44444444-2222-3333-4444-555555555555.jsonl",
		piSessionV3("44444444-2222-3333-4444-555555555555", "m4", 200, 55, 1000, 10),
	)

	// Case A: Already-persisted error row (exact live state of 62647,62649,62651,62653,62657).
	if _, _, err := s.PutCursor(ctx, ledger.Cursor{
		Dev: errIno.dev, Ino: errIno.ino,
		Path:      errPath,
		Root:      piRoot,
		Workspace: wsOld,
		Harness:   event.Claude,
		Kind:      ledger.SidecarKind,
		Consumed:  238,
		Size:      errSize,
		MtimeNS:   errMtime,
		State:     ledger.Errored,
		ErrorCode: "sidecar-malformed",
		Session:   "c52c28a9-58bb-4b13-be63-f7354949c4f6",
		Agent:     "a05e",
		Subagent:  true,
	}); err != nil {
		t.Fatal(err)
	}

	// Case B: Already-persisted silently-current row (exact live state of 62646,62648,62650,62652,62654,62656).
	if _, _, err := s.PutCursor(ctx, ledger.Cursor{
		Dev: curIno.dev, Ino: curIno.ino,
		Path:      curPath,
		Root:      piRoot,
		Workspace: wsOld,
		Harness:   event.Claude,
		Kind:      ledger.Transcript,
		Consumed:  curSize,
		HeadHash:  curHash,
		HeadLen:   curHeadLen,
		Size:      curSize,
		MtimeNS:   curMtime,
		State:     ledger.Current,
		Session:   "c52c28a9-58bb-4b13-be63-f7354949c4f6",
		Agent:     "a16e",
		Subagent:  true,
	}); err != nil {
		t.Fatal(err)
	}

	col := New(opts(s, func() []Root {
		return []Root{{Path: piRoot, Harness: event.Pi, Workspace: wsNew, Base: wsNew}}
	}))
	mustSync(t, col)

	cursors, err := s.Cursors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, cur := range cursors {
		if cur.Harness != event.Pi || cur.Kind != ledger.Transcript || cur.Workspace != wsNew {
			t.Fatalf("persisted row not recovered: %+v", cur)
		}
		if cur.State != ledger.Current || cur.ErrorCode != "" || cur.Consumed != cur.Size {
			t.Fatalf("persisted row state not recovered: %+v", cur)
		}
		if cur.Agent != "" || cur.Subagent {
			t.Fatalf("persisted row kept stale Claude agent metadata: %+v", cur)
		}
	}

	gotFacts := ledgerRows(t, stateDir, `SELECT harness, workspace, count(*), sum(input), sum(output), sum(cache_read) FROM facts GROUP BY harness, workspace ORDER BY harness`)
	wantFacts := []string{"pi|" + wsNew + "|2|323|100|1678"}
	if len(gotFacts) != 1 || gotFacts[0] != wantFacts[0] {
		t.Fatalf("recovered Pi accounting mismatch: got=%v want=%v", gotFacts, wantFacts)
	}

	// Second sync must be a clean no-op (idempotent after recovery).
	res2 := mustSync(t, col)
	if res2.FilesRead != 0 || res2.FactsChanged != 0 {
		t.Fatalf("second sync after recovery was not idempotent: %+v", res2)
	}
}
