package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestVerdictCLI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Empty list before any ledger exists returns empty JSON list cleanly.
	var out, diag bytes.Buffer
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("empty list failed: %d %s", code, diag.String())
	}
	var listPayload struct {
		Verdicts []ledger.Verdict `json:"verdicts"`
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal empty list: %v (%s)", err, out.String())
	}
	if len(listPayload.Verdicts) != 0 {
		t.Fatalf("expected 0 verdicts, got %d", len(listPayload.Verdicts))
	}

	// Record a keep verdict with --json.
	out.Reset()
	diag.Reset()
	if code := run([]string{
		"verdict", "record",
		"--state-dir", dir,
		"--session", "sess-1",
		"--value", "keep",
		"--note", "shipped cleanly",
		"--recorded-at", "2026-12-07T08:00:00Z",
		"--json",
	}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("record keep failed: %d %s", code, diag.String())
	}
	var rec ledger.Verdict
	if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
		t.Fatalf("unmarshal recorded verdict: %v (%s)", err, out.String())
	}
	if rec.SessionID != "sess-1" || rec.Value != ledger.VerdictKeep || rec.Source != ledger.VerdictSourceHuman || rec.Note != "shipped cleanly" {
		t.Fatalf("unexpected recorded verdict: %+v", rec)
	}

	// Record a redo verdict for a run ID in text mode.
	out.Reset()
	diag.Reset()
	if code := run([]string{
		"verdict", "record",
		"--state-dir", dir,
		"--run", "run-42",
		"--value", "redo",
		"--recorded-at", "2026-12-07T08:05:00Z",
	}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("record redo failed: %d %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "(redo)") || !strings.Contains(out.String(), "run-42") {
		t.Fatalf("unexpected text output: %s", out.String())
	}

	// List all verdicts in JSON.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list json failed: %d %s", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listPayload.Verdicts) != 2 {
		t.Fatalf("expected 2 verdicts, got %d", len(listPayload.Verdicts))
	}
	if listPayload.Verdicts[0].RunID != "run-42" || listPayload.Verdicts[1].SessionID != "sess-1" {
		t.Fatalf("unexpected list order: %+v", listPayload.Verdicts)
	}

	// Filter by value.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--value", "keep", "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list --value keep failed: %d %s", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal filtered list: %v", err)
	}
	if len(listPayload.Verdicts) != 1 || listPayload.Verdicts[0].SessionID != "sess-1" {
		t.Fatalf("unexpected filtered list: %+v", listPayload.Verdicts)
	}

	// Invalid value and missing target fail with code 1.
	for _, badArgs := range [][]string{
		{"verdict"},
		{"verdict", "unknown"},
		{"verdict", "record", "--state-dir", dir, "--session", "s", "--value", "bad"},
		{"verdict", "record", "--state-dir", dir, "--value", "keep"},
	} {
		out.Reset()
		diag.Reset()
		if code := run(badArgs, &out, &diag, provider.Reader{}); code != 1 {
			t.Errorf("args %v: got code %d, want 1", badArgs, code)
		}
	}
}

func TestVerdictCLIStructuredTags(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	if code := run([]string{
		"verdict", "record",
		"--state-dir", dir,
		"--session", "s1",
		"--value", "keep",
		"--recorded-at", "2026-12-07T08:00:00Z",
		"--tag", "seat=build",
		"--tag", "effort=high",
		"--tag", "benchmark_id=bench-1",
		"--tag", "escalation_cell=cell-0",
		"--json",
	}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("record s1 failed: %d %s", code, diag.String())
	}
	var rec1 ledger.Verdict
	if err := json.Unmarshal(out.Bytes(), &rec1); err != nil {
		t.Fatalf("unmarshal s1: %v", err)
	}
	want1 := map[string]string{
		"seat":            "build",
		"effort":          "high",
		"benchmark_id":    "bench-1",
		"escalation_cell": "cell-0",
	}
	if !reflect.DeepEqual(rec1.Tags, want1) {
		t.Fatalf("rec1.Tags = %+v, want %+v", rec1.Tags, want1)
	}

	out.Reset()
	diag.Reset()
	if code := run([]string{
		"verdict", "record",
		"--state-dir", dir,
		"--session", "s2",
		"--value", "redo",
		"--recorded-at", "2026-12-07T08:05:00Z",
		"--tag", "seat=review",
		"--tag", "effort=high",
		"--json",
	}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("record s2 failed: %d %s", code, diag.String())
	}

	var listPayload struct {
		Verdicts []ledger.Verdict `json:"verdicts"`
	}

	// Filter by single tag matches both s2 and s1.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--tag", "effort=high", "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list --tag effort=high failed: %d %s", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listPayload.Verdicts) != 2 {
		t.Fatalf("expected 2 verdicts for effort=high, got %d", len(listPayload.Verdicts))
	}

	// Filter by multiple tags matches only s1 with full tags intact.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--tag", "seat=build", "--tag", "effort=high", "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list --tag seat=build --tag effort=high failed: %d %s", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal multi-tag list: %v", err)
	}
	if len(listPayload.Verdicts) != 1 || listPayload.Verdicts[0].SessionID != "s1" || !reflect.DeepEqual(listPayload.Verdicts[0].Tags, want1) {
		t.Fatalf("unexpected multi-tag list: %+v", listPayload.Verdicts)
	}

	// Text output includes formatted tags.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--tag", "seat=build"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list text failed: %d %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "benchmark_id=bench-1,effort=high,escalation_cell=cell-0,seat=build") {
		t.Fatalf("expected formatted tags in text output, got:\n%s", out.String())
	}

	// Malformed --tag flags fail with exit code 1.
	for _, badArgs := range [][]string{
		{"verdict", "record", "--state-dir", dir, "--session", "s3", "--value", "keep", "--tag", "notakv"},
		{"verdict", "record", "--state-dir", dir, "--session", "s3", "--value", "keep", "--tag", "=val"},
		{"verdict", "record", "--state-dir", dir, "--session", "s3", "--value", "keep", "--tag", "key="},
		{"verdict", "list", "--state-dir", dir, "--tag", "bad"},
	} {
		out.Reset()
		diag.Reset()
		if code := run(badArgs, &out, &diag, provider.Reader{}); code != 1 {
			t.Errorf("args %v: got code %d, want 1", badArgs, code)
		}
	}
}

func TestVerdictCLIBatchJSONL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	jsonlInput := strings.Join([]string{
		`{"session_id":"s1","value":"keep","recorded_at":"2026-12-07T08:00:00Z","note":"clean","tags":{"seat":"build","effort":"high","benchmark_id":"b1"}}`,
		``,
		`{"run_id":"r2","value":"redo","recorded_at":"2026-12-07T08:01:00Z","tags":{"seat":"review","effort":"low"}}`,
	}, "\n")

	var out, diag bytes.Buffer
	if code := runWithInput(
		[]string{"verdict", "record", "--stdin", "--state-dir", dir, "--json"},
		strings.NewReader(jsonlInput),
		&out, &diag, provider.Reader{},
	); code != 0 {
		t.Fatalf("batch record json failed: %d %s", code, diag.String())
	}
	var batchPayload struct {
		Verdicts []ledger.Verdict `json:"verdicts"`
	}
	if err := json.Unmarshal(out.Bytes(), &batchPayload); err != nil {
		t.Fatalf("unmarshal batch record: %v (%s)", err, out.String())
	}
	if len(batchPayload.Verdicts) != 2 {
		t.Fatalf("expected 2 recorded verdicts, got %d", len(batchPayload.Verdicts))
	}
	wantTags1 := map[string]string{"seat": "build", "effort": "high", "benchmark_id": "b1"}
	if batchPayload.Verdicts[0].SessionID != "s1" || !reflect.DeepEqual(batchPayload.Verdicts[0].Tags, wantTags1) {
		t.Fatalf("unexpected first verdict: %+v", batchPayload.Verdicts[0])
	}

	// Text mode batch ingestion.
	out.Reset()
	diag.Reset()
	if code := runWithInput(
		[]string{"verdict", "record", "--stdin", "--state-dir", dir},
		strings.NewReader(`{"session_id":"s3","value":"discard","recorded_at":"2026-12-07T08:02:00Z"}`+"\n"),
		&out, &diag, provider.Reader{},
	); code != 0 {
		t.Fatalf("batch record text failed: %d %s", code, diag.String())
	}
	if strings.TrimSpace(out.String()) != "recorded 1 verdict" {
		t.Fatalf("unexpected text output: %q", out.String())
	}

	// Empty stdin is a clean no-op.
	out.Reset()
	diag.Reset()
	if code := runWithInput(
		[]string{"verdict", "record", "--stdin", "--state-dir", dir},
		strings.NewReader("  \n"),
		&out, &diag, provider.Reader{},
	); code != 0 {
		t.Fatalf("batch record empty failed: %d %s", code, diag.String())
	}
	if strings.TrimSpace(out.String()) != "recorded 0 verdicts" {
		t.Fatalf("unexpected empty text output: %q", out.String())
	}

	// Round-trip tags via verdict list.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--tag", "seat=build", "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list --tag seat=build failed: %d %s", code, diag.String())
	}
	var listPayload struct {
		Verdicts []ledger.Verdict `json:"verdicts"`
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listPayload.Verdicts) != 1 || listPayload.Verdicts[0].SessionID != "s1" || !reflect.DeepEqual(listPayload.Verdicts[0].Tags, wantTags1) {
		t.Fatalf("unexpected list result: %+v", listPayload.Verdicts)
	}

	// Error cases: malformed JSONL, invalid record in batch, and conflicting flags.
	for _, tc := range []struct {
		args  []string
		stdin string
	}{
		{
			args:  []string{"verdict", "record", "--stdin", "--state-dir", dir},
			stdin: `{"session_id":"s4","value":"keep"}` + "\n" + `{bad` + "\n",
		},
		{
			args:  []string{"verdict", "record", "--stdin", "--state-dir", dir},
			stdin: `{"session_id":"s4","value":"keep"}` + "\n" + `{"session_id":"s5","value":"invalid"}` + "\n",
		},
		{
			args:  []string{"verdict", "record", "--stdin", "--state-dir", dir, "--session", "s4"},
			stdin: `{"session_id":"s4","value":"keep"}` + "\n",
		},
		{
			args:  []string{"verdict", "record", "--stdin", "--state-dir", dir, "--tag", "seat=build"},
			stdin: `{"session_id":"s4","value":"keep"}` + "\n",
		},
	} {
		out.Reset()
		diag.Reset()
		if code := runWithInput(tc.args, strings.NewReader(tc.stdin), &out, &diag, provider.Reader{}); code != 1 {
			t.Errorf("args %v stdin %q: got code %d, want 1", tc.args, tc.stdin, code)
		}
	}

	// Confirm failed batches did not persist s4.
	out.Reset()
	diag.Reset()
	if code := run([]string{"verdict", "list", "--state-dir", dir, "--json"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("list all failed: %d %s", code, diag.String())
	}
	if err := json.Unmarshal(out.Bytes(), &listPayload); err != nil {
		t.Fatalf("unmarshal list all: %v", err)
	}
	if len(listPayload.Verdicts) != 3 {
		t.Fatalf("expected 3 verdicts total after failed batches, got %d", len(listPayload.Verdicts))
	}
}
