package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestQuotaUsageValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing plan", []string{"--by", "workspace"}, "antigravity"},
		{"unsupported plan", []string{"--plan", "anthropic", "--by", "workspace"}, "antigravity"},
		{"missing by", []string{"--plan", "antigravity"}, "workspace"},
		{"invalid by", []string{"--plan", "antigravity", "--by", "foo"}, "workspace"},
		{"invalid window", []string{"--plan", "antigravity", "--by", "workspace", "--window", "monthly"}, "current"},
		{"invalid format", []string{"--plan", "antigravity", "--by", "workspace", "--format", "yaml"}, "json"},
		{"bad since", []string{"--plan", "antigravity", "--by", "workspace", "--since", "not-a-time"}, "RFC3339"},
		{"bad until", []string{"--plan", "antigravity", "--by", "workspace", "--until", "not-a-time"}, "RFC3339"},
		{"until equal since", []string{"--plan", "antigravity", "--by", "workspace", "--since", "2026-12-10T12:00:00Z", "--until", "2026-12-10T12:00:00Z"}, "until"},
		{"until before since", []string{"--plan", "antigravity", "--by", "workspace", "--since", "2026-12-10T12:00:00Z", "--until", "2026-12-10T11:00:00Z"}, "until"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, diag := &bytes.Buffer{}, &bytes.Buffer{}
			code := runQuotaUsageWithData(tc.args, out, diag, nil, func(io.Writer) []local.AntigravitySegment { return nil })
			if code != 1 {
				t.Fatalf("exit code = %d, want 1 (stderr=%q)", code, diag.String())
			}
			if !strings.Contains(diag.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", diag.String(), tc.want)
			}
		})
	}
}

func TestQuotaUsageJSONOutput(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 8},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/tokenbadger", Repo: "code/tokenbadger", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(1000), CacheRead: p64(2000), Output: p64(500)},
	}
	out, diag := &bytes.Buffer{}, &bytes.Buffer{}
	code := runQuotaUsageWithData([]string{"--plan", "antigravity", "--by", "workspace", "--format", "json"}, out, diag, edges, func(io.Writer) []local.AntigravitySegment { return segs })
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", code, diag.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if doc["schema_version"] != float64(1) || doc["plan"] != "antigravity" || doc["by"] != "workspace" {
		t.Fatalf("unexpected json header: %+v", doc)
	}
}

func TestQuotaUsageTextOutput(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 5},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/tokenbadger", Repo: "code/tokenbadger", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(1000), CacheRead: p64(2000), Output: p64(500)},
	}
	out, diag := &bytes.Buffer{}, &bytes.Buffer{}
	code := runQuotaUsageWithData(
		[]string{"--plan", "antigravity", "--window", "weekly", "--by", "model", "--since", "2026-12-10T09:00:00Z", "--until", "2026-12-10T11:00:00Z", "--format", "text"},
		out,
		diag,
		edges,
		func(io.Writer) []local.AntigravitySegment { return segs },
	)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", code, diag.String())
	}
	text := out.String()
	if !strings.Contains(text, "ANTIGRAVITY QUOTA USAGE (MODEL)") || !strings.Contains(text, "Gemini 4 Argon") {
		t.Fatalf("unexpected text output:\n%s", text)
	}
}

func TestQuotaUsageDispatchAndHelp(t *testing.T) {
	out, diag := &bytes.Buffer{}, &bytes.Buffer{}
	code := runQuota([]string{"usage", "--plan", "anthropic", "--by", "workspace"}, out, diag)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(diag.String(), "antigravity") {
		t.Fatalf("expected antigravity error on stderr, got %q", diag.String())
	}

	out.Reset()
	diag.Reset()
	code = runQuota([]string{"usage", "-h"}, out, diag)
	if code != 0 {
		t.Fatalf("expected code 0 for usage -h, got %d (stderr=%q)", code, diag.String())
	}
}
