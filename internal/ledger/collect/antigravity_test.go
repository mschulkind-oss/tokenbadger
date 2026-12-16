package collect

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

func TestCollectAntigravityBrainTranscript(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(tempDir(t), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	s, err := ledger.Open(ctx, dir, catalog(t))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	brainRoot := tempDir(t)
	convID := "a5e2bd54-2351-49d5-842c-3910d42c8610"
	logDir := filepath.Join(brainRoot, convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	txPath := filepath.Join(logDir, "transcript.jsonl")
	lines := `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-16T18:05:45Z","content":"Model Selection from None to Gemini 4 Argon (Medium). No need to comment."}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:46Z","input_tokens":100,"cache_read_tokens":500,"output_tokens":40}` + "\n"
	if err := os.WriteFile(txPath, []byte(lines), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	c := New(opts(s, func() []Root {
		return HistoryRoots(nil, map[string][]string{"antigravity": {brainRoot}})
	}))
	mustSync(t, c)

	got := ledgerRows(t, dir, `SELECT f.harness, f.response_id, r.session_id, f.model, f.model_inferred, f.other_provider, f.channel, f.input, f.cache_read, f.output FROM facts f JOIN runs r ON r.id = f.run_id`)
	want := []string{"antigravity|" + convID + ":step:1|" + convID + "|Gemini 4 Argon|1|antigravity|subscription|100|500|40"}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("facts = %v, want %v", got, want)
	}
}
