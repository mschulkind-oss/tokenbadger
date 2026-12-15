package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestLedgerWireIngestReset(t *testing.T) {
	for _, source := range []string{"missing default", "missing explicit", "directory", "symlink", "unreadable", "regular"} {
		t.Run(source, func(t *testing.T) {
			profile, stateDir := setupWireTestProfile(t)
			seed := filepath.Join(stateDir, "history.jsonl")
			line := `{"schema_version":1,"at_ms":1800000000000,"provider":"openai","model":"gpt-4o","request_id":"req_seed","input_tokens":50,"output_tokens":10,"timing_grain":"ebpf_wire","agent":"codex"}`
			if err := os.WriteFile(seed, []byte(line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ingest := func(args ...string) (wireIngestReport, error) {
				t.Helper()
				var out bytes.Buffer
				var rep wireIngestReport
				cmd := append([]string{"wire", "ingest", "--profile", profile, "--json"}, args...)
				if err := ledgerCommand(context.Background(), cmd, &out, io.Discard); err != nil {
					return rep, err
				}
				if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
					t.Fatal(err)
				}
				return rep, nil
			}
			if rep, err := ingest("--file", seed); err != nil || rep.Ingested != 1 {
				t.Fatalf("seed: %+v, %v", rep, err)
			}

			target := filepath.Join(stateDir, wireUsageFileName)
			args := []string{"--reset"}
			switch source {
			case "missing explicit":
				args = append(args, "--file", target)
			case "directory":
				if err := os.Mkdir(target, 0o700); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(seed, target); err != nil {
					t.Fatal(err)
				}
			case "unreadable":
				if err := os.WriteFile(target, nil, 0); err != nil {
					t.Fatal(err)
				}
				if f, err := os.Open(target); err == nil {
					f.Close()
					t.Skip("test process can read mode 000 files")
				}
			case "regular":
				args = append(args, "--file", seed)
			}
			rep, err := ingest(args...)
			switch source {
			case "missing default":
				if err != nil || !rep.Missing || rep.File != target {
					t.Fatalf("expected missing report: %+v, %v", rep, err)
				}
			case "regular":
				if err != nil || rep.Ingested != 1 || rep.Duplicates != 0 {
					t.Fatalf("expected replay from byte zero: %+v, %v", rep, err)
				}
			default:
				var ee exitError
				if !errors.As(err, &ee) || ee.Code != exitFailure {
					t.Fatalf("expected exitFailure, got %v", err)
				}
			}
			if rep, err := ingest("--file", seed); err != nil || rep.Ingested != 0 || rep.Duplicates != 0 || rep.UnloggedTotal != 1 {
				t.Fatalf("expected intact history and cursor: %+v, %v", rep, err)
			}
		})
	}
}
