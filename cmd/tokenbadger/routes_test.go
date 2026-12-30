package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/routehealth"
)

func writePiRouteSession(t *testing.T, piHome string, lines ...string) {
	t.Helper()
	sessDir := filepath.Join(piHome, "agent", "sessions", "proj-a")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sessDir, "2026-12-01T10-00-00Z_s1.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunRoutesValidation(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantDiag string
	}{
		{
			name:     "missing subcommand",
			args:     nil,
			wantDiag: "usage: tokenbadger routes health",
		},
		{
			name:     "unknown subcommand",
			args:     []string{"bogus"},
			wantDiag: "usage: tokenbadger routes health",
		},
		{
			name:     "unexpected positional args",
			args:     []string{"health", "--pi-home", t.TempDir(), "extra"},
			wantDiag: "unexpected positional arguments",
		},
		{
			name:     "bad since",
			args:     []string{"health", "--pi-home", t.TempDir(), "--since", "not-a-time"},
			wantDiag: "bad --since",
		},
		{
			name:     "bad as-of",
			args:     []string{"health", "--pi-home", t.TempDir(), "--as-of", "not-a-time"},
			wantDiag: "bad --as-of",
		},
		{
			name:     "inverted window",
			args:     []string{"health", "--pi-home", t.TempDir(), "--since", "2026-12-02T00:00:00Z", "--as-of", "2026-12-01T00:00:00Z"},
			wantDiag: "must not be after",
		},
		{
			name:     "unknown format",
			args:     []string{"health", "--pi-home", t.TempDir(), "--format", "csv"},
			wantDiag: "unknown --format",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := runRoutes(tc.args, &out, &diag)
			if code != 2 {
				t.Fatalf("runRoutes(%v) = %d, want 2; diag=%s", tc.args, code, diag.String())
			}
			if !strings.Contains(diag.String(), tc.wantDiag) {
				t.Fatalf("diag = %q, want %q", diag.String(), tc.wantDiag)
			}
		})
	}
}

func TestRunRoutesEmptyAndPopulatedFormats(t *testing.T) {
	emptyHome := t.TempDir()
	var out, diag bytes.Buffer
	code := runRoutes([]string{"health", "--pi-home", emptyHome, "--format", "json"}, &out, &diag)
	if code != 0 {
		t.Fatalf("empty json failed (%d): %s", code, diag.String())
	}
	var emptyRep routehealth.Report
	if err := json.Unmarshal(out.Bytes(), &emptyRep); err != nil {
		t.Fatalf("unmarshal empty report: %v\n%s", err, out.String())
	}
	if emptyRep.Turns != 0 {
		t.Fatalf("Turns = %d, want 0", emptyRep.Turns)
	}

	piHome := t.TempDir()
	t1 := `{"type":"message","id":"m1","timestamp":"2026-12-01T10:00:00Z","message":{"role":"assistant","provider":"openrouter","model":"claude-sonnet-4-6","stopReason":"stop","usage":{"input":500,"cacheRead":25000,"output":100,"cost":{"total":0.02}}}}`
	t2 := `{"type":"message","id":"m2","timestamp":"2026-12-01T10:01:00Z","message":{"role":"assistant","provider":"openrouter","model":"claude-sonnet-4-6","stopReason":"error","errorMessage":"upstream timeout","usage":{"input":22000,"cacheRead":0,"output":0,"cost":{"total":0.05}}}}`
	writePiRouteSession(t, piHome, t1, t2)

	out.Reset()
	diag.Reset()
	code = runRoutes([]string{
		"health",
		"--pi-home", piHome,
		"--since", "2026-12-01T09:00:00Z",
		"--as-of", "2026-12-01T11:00:00Z",
		"--format", "json",
	}, &out, &diag)
	if code != 0 {
		t.Fatalf("populated json failed (%d): %s", code, diag.String())
	}
	var rep routehealth.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal populated report: %v\n%s", err, out.String())
	}
	if rep.Turns != 2 {
		t.Fatalf("Turns = %d, want 2", rep.Turns)
	}
	if !rep.Since.Equal(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("Since = %v, want 2026-12-01T09:00:00Z", rep.Since)
	}

	out.Reset()
	diag.Reset()
	code = runRoutes([]string{
		"health",
		"--pi-home", piHome,
		"--since", "2026-12-01T09:00:00Z",
		"--as-of", "2026-12-01T11:00:00Z",
		"--format", "text",
	}, &out, &diag)
	if code != 0 {
		t.Fatalf("populated text failed (%d): %s", code, diag.String())
	}
	for _, want := range []string{"route health", "sessions 1  turns 2  errors 1", "UPSTREAM", "ROUTE"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("text output missing %q:\n%s", want, out.String())
		}
	}
}
