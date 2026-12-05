package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestQuotaCLISubcommands(t *testing.T) {
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}

	// Test help
	code := runQuota([]string{"help"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota help, got %d", code)
	}
	if !strings.Contains(out.String(), "usage: tokenbadger quota") {
		t.Fatalf("unexpected help output: %s", out.String())
	}
	if !strings.Contains(out.String(), "backfill") {
		t.Fatalf("quota help must document the backfill subcommand: %s", out.String())
	}

	// Test metamuse help
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"help", "metamuse"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota help metamuse, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Meta Muse Coder / Mimo Quota Tracking Guide") ||
		!strings.Contains(out.String(), "auth.json") ||
		!strings.Contains(out.String(), "metamuse-quota-capture.ts") {
		t.Fatalf("unexpected metamuse help output: %s", out.String())
	}

	out.Reset()
	diag.Reset()
	code = runQuota([]string{"metamuse", "help"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota metamuse help, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Meta Muse Coder / Mimo Quota Tracking Guide") {
		t.Fatalf("unexpected metamuse help output: %s", out.String())
	}

	// Test plans list
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"plans"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota plans, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "openai-codex") || !strings.Contains(out.String(), "metamuse-coder") {
		t.Fatalf("expected plans in output: %s", out.String())
	}

	// Test service cat
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"service", "cat"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for quota service cat, got %d", code)
	}
	if !strings.Contains(out.String(), "tokenbadger") {
		t.Fatalf("expected service unit in output: %s", out.String())
	}

	// Test session-cache help / query empty
	out.Reset()
	diag.Reset()
	code = runSessionCache([]string{"query"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for empty query, got %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "TOTAL:") {
		t.Fatalf("expected TOTAL in query output: %s", out.String())
	}

	// Test watch help flag parsing
	out.Reset()
	diag.Reset()
	code = runQuota([]string{"watch", "-h"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for watch -h, got %d", code)
	}
}
