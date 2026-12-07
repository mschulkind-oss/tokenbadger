package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
