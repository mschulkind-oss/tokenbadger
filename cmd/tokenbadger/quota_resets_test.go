package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestRunQuotaResetsValidationAndEmptyState(t *testing.T) {
	dir := t.TempDir()

	for _, tc := range []struct {
		name     string
		args     []string
		wantCode int
		wantDiag string
	}{
		{
			name:     "unknown flag",
			args:     []string{"--bogus"},
			wantCode: 1,
			wantDiag: "flag provided but not defined",
		},
		{
			name:     "unexpected positional args",
			args:     []string{"extra"},
			wantCode: 1,
			wantDiag: "unexpected arguments",
		},
		{
			name:     "non-positive since duration",
			args:     []string{"--since", "-5m"},
			wantCode: 1,
			wantDiag: "must be positive",
		},
		{
			name:     "invalid since value",
			args:     []string{"--since", "yesterday"},
			wantCode: 1,
			wantDiag: "invalid --since",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := runQuotaResets(tc.args, &out, &diag, dir)
			if code != tc.wantCode {
				t.Fatalf("code = %d, want %d; diag=%s", code, tc.wantCode, diag.String())
			}
			if !strings.Contains(diag.String(), tc.wantDiag) {
				t.Fatalf("diag = %q, want %q", diag.String(), tc.wantDiag)
			}
		})
	}

	var out, diag bytes.Buffer
	if code := runQuotaResets(nil, &out, &diag, dir); code != 0 {
		t.Fatalf("empty text failed (%d): %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "No early resets recorded.") {
		t.Fatalf("empty text = %q", out.String())
	}

	out.Reset()
	diag.Reset()
	if code := runQuotaResets([]string{"--json"}, &out, &diag, dir); code != 0 {
		t.Fatalf("empty json failed (%d): %s", code, diag.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("empty json = %q, want []", out.String())
	}
}

func TestRunQuotaResetsFiltersLimitAndFormats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota_telemetry.jsonl")

	// Build two early-reset sequences: one for claude-max (0% -> 0%, idle) and
	// one later sequence for openai-codex (40% -> 0%).
	t0 := time.Now().UTC().Add(-48 * time.Hour)
	t1 := t0.Add(30 * time.Minute)
	t2 := time.Now().UTC().Add(-2 * time.Hour)
	t3 := t2.Add(30 * time.Minute)

	r0 := t0.Add(100 * time.Hour)
	r1 := t1.Add(168 * time.Hour)
	r2 := t2.Add(4 * time.Hour)
	r3 := t3.Add(5 * time.Hour)

	rows := []quota.QuotaSnapshot{
		{
			Timestamp: t0,
			Plan:      "claude-max",
			Windows: []quota.QuotaWindow{{
				Label:         "Weekly",
				WindowMinutes: 10080,
				UsedPercent:   0,
				ResetsAt:      &r0,
			}},
		},
		{
			Timestamp: t0.Add(15 * time.Minute),
			Plan:      "claude-max",
			Windows: []quota.QuotaWindow{{
				Label:         "Weekly",
				WindowMinutes: 10080,
				UsedPercent:   0,
				ResetsAt:      &r0,
			}},
		},
		{
			Timestamp: t1,
			Plan:      "claude-max",
			Windows: []quota.QuotaWindow{{
				Label:         "Weekly",
				WindowMinutes: 10080,
				UsedPercent:   0,
				ResetsAt:      &r1,
			}},
		},
		{
			Timestamp: t2,
			Plan:      "openai-codex",
			Windows: []quota.QuotaWindow{{
				Label:         "5h",
				WindowMinutes: 300,
				UsedPercent:   40,
				ResetsAt:      &r2,
			}},
		},
		{
			Timestamp: t2.Add(15 * time.Minute),
			Plan:      "openai-codex",
			Windows: []quota.QuotaWindow{{
				Label:         "5h",
				WindowMinutes: 300,
				UsedPercent:   40,
				ResetsAt:      &r2,
			}},
		},
		{
			Timestamp: t3,
			Plan:      "openai-codex",
			Windows: []quota.QuotaWindow{{
				Label:         "5h",
				WindowMinutes: 300,
				UsedPercent:   0,
				ResetsAt:      &r3,
			}},
		},
	}

	var buf bytes.Buffer
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// All findings in text format: should include both plans and idle 0% note.
	var out, diag bytes.Buffer
	if code := runQuotaResets(nil, &out, &diag, dir); code != 0 {
		t.Fatalf("text failed (%d): %s", code, diag.String())
	}
	for _, want := range []string{"EARLY RESETS", "claude-max", "openai-codex", "0% -> 0%", "at 0%"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("text output missing %q:\n%s", want, out.String())
		}
	}

	// --plan + --json
	out.Reset()
	diag.Reset()
	if code := runQuotaResets([]string{"--plan", "openai-codex", "--json"}, &out, &diag, dir); code != 0 {
		t.Fatalf("plan json failed (%d): %s", code, diag.String())
	}
	var got []quota.EarlyReset
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out.String())
	}
	if len(got) != 1 || got[0].Plan != "openai-codex" {
		t.Fatalf("got = %+v, want 1 openai-codex finding", got)
	}

	// --since duration + --limit 1
	out.Reset()
	diag.Reset()
	if code := runQuotaResets([]string{"--since", "24h", "--limit", "1", "--json"}, &out, &diag, dir); code != 0 {
		t.Fatalf("since+limit json failed (%d): %s", code, diag.String())
	}
	got = nil
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal since+limit json: %v\n%s", err, out.String())
	}
	if len(got) != 1 || got[0].Plan != "openai-codex" {
		t.Fatalf("since+limit got = %+v, want 1 openai-codex finding", got)
	}
}
