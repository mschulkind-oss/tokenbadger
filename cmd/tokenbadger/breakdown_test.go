package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func breakdownFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "pi/agent/sessions/w/s.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","id":"private-session"}` + "\n" +
		`{"type":"message","id":"private-a","timestamp":"2026-09-24T01:00:00Z","message":{"role":"assistant","responseId":"gen-a","model":"deepseek/deepseek-v4.1-flash","provider":"openrouter","usage":{"input":2,"output":3,"cacheRead":10,"cacheWrite":1}}}` + "\n" +
		`{"type":"message","id":"private-b","timestamp":"2026-09-24T02:00:00Z","message":{"role":"assistant","responseId":"gen-b","model":"m","provider":"p","usage":{"input":4,"output":5,"cacheRead":0,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestBreakdownParityWithCore(t *testing.T) {
	root := breakdownFixture(t)
	since := "2026-09-24T00:00:00Z"
	asOf := "2026-09-25T12:00:00Z"
	args := []string{"breakdown", "--no-default-homes", "--home", root, "--since", since, "--as-of", asOf, "--granularity", "day", "--group-by", "repo", "--format", "json"}
	var out, diag bytes.Buffer
	if code := runBreakdown(args[1:], &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	var cliOut aggregate.Breakdown
	if err := json.Unmarshal(out.Bytes(), &cliOut); err != nil {
		t.Fatalf("CLI JSON invalid: %v\n%s", err, out.String())
	}
	// Core side scans with IDENTICAL local.Options (same Since + homes)
	// as the CLI side above: CLI passes Since=start and
	// Homes=sourceHomes(roots, noDefaults, "") with roots={root},
	// noDefaults=true.
	sinceT := mustParseTime(t, since)
	res := local.Scan(local.Options{Homes: sourceHomes(homes{root}, true, ""), NoDefaults: true, Since: sinceT})
	asOfT := mustParseTime(t, asOf)
	coreOut, err := aggregate.BuildBreakdown(res, aggregate.Filter{Since: sinceT, AsOf: asOfT, Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(coreOut)
	lj, _ := json.Marshal(cliOut)
	if string(cj) != string(lj) {
		t.Fatalf("parity mismatch:\ncore: %s\ncli:  %s", cj, lj)
	}
	if cliOut.SchemaVersion != aggregate.SchemaVersion || len(cliOut.Buckets) == 0 {
		t.Fatalf("unexpected CLI output: %s", lj)
	}
}

func TestInsightsParityWithCore(t *testing.T) {
	root := breakdownFixture(t)
	since := "2026-09-24T00:00:00Z"
	asOf := "2026-09-25T12:00:00Z"
	args := []string{"insights", "--no-default-homes", "--home", root, "--since", since, "--as-of", asOf, "--granularity", "day", "--group-by", "repo", "--format", "json"}
	var out, diag bytes.Buffer
	if code := runInsights(args[1:], &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	var cliOut aggregate.Insights
	if err := json.Unmarshal(out.Bytes(), &cliOut); err != nil {
		t.Fatalf("CLI JSON invalid: %v\n%s", err, out.String())
	}
	// Same fixture/options as the breakdown parity test: core side scans
	// with IDENTICAL local.Options (same Since + homes) as the CLI side.
	sinceT := mustParseTime(t, since)
	res := local.Scan(local.Options{Homes: sourceHomes(homes{root}, true, ""), NoDefaults: true, Since: sinceT})
	asOfT := mustParseTime(t, asOf)
	coreOut, err := aggregate.BuildInsights(res, aggregate.Filter{Since: sinceT, AsOf: asOfT, Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(coreOut)
	lj, _ := json.Marshal(cliOut)
	if string(cj) != string(lj) {
		t.Fatalf("parity mismatch:\ncore: %s\ncli:  %s", cj, lj)
	}
	if cliOut.SchemaVersion != aggregate.SchemaVersion || len(cliOut.TopRepos) == 0 {
		t.Fatalf("unexpected CLI output: %s", lj)
	}
}

func TestBreakdownHelpAndFlagErrors(t *testing.T) {
	var out, diag bytes.Buffer
	if code := runBreakdown([]string{"--help"}, &out, &diag); code != 0 {
		t.Fatalf("help exit %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "usage: tokenbadger breakdown") || !strings.Contains(out.String(), "--group-by") {
		t.Fatalf("help text: %s", out.String())
	}
	for _, args := range [][]string{
		{"--bogus-flag"},
		{"--no-default-homes", "--granularity", "fortnight"},
		{"--no-default-homes", "--group-by", "planet"},
		{"--no-default-homes", "--format", "yaml"},
		{"--no-default-homes", "extra-positional"},
	} {
		out.Reset()
		diag.Reset()
		if code := runBreakdown(args, &out, &diag); code != 1 {
			t.Fatalf("%v: want exit 1, got %d", args, code)
		}
		if !strings.Contains(diag.String(), "usage: tokenbadger breakdown") {
			t.Fatalf("%v: want usage on flag error, got %q", args, diag.String())
		}
	}
}

func TestBreakdownTextAndEmpty(t *testing.T) {
	root := breakdownFixture(t)
	var out, diag bytes.Buffer
	args := []string{"--no-default-homes", "--home", root, "--as-of", "2026-09-25T12:00:00Z", "--format", "text"}
	if code := runBreakdown(args, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Breakdown by repo per day") || !strings.Contains(out.String(), "caveat:") {
		t.Fatalf("text output: %s", out.String())
	}
	out.Reset()
	diag.Reset()
	args = []string{"--no-default-homes", "--home", root, "--as-of", "2026-09-25T12:00:00Z", "--repo", "no-such-repo", "--format", "text"}
	if code := runBreakdown(args, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "No matching evidence") {
		t.Fatalf("empty state: %s", out.String())
	}
}

func TestInsightsHelpFormatAndErrors(t *testing.T) {
	root := breakdownFixture(t)
	var out, diag bytes.Buffer
	if code := runInsights([]string{"--help"}, &out, &diag); code != 0 {
		t.Fatalf("help exit %d", code)
	}
	if !strings.Contains(out.String(), "usage: tokenbadger insights") {
		t.Fatalf("help text: %s", out.String())
	}
	out.Reset()
	diag.Reset()
	args := []string{"--no-default-homes", "--home", root, "--as-of", "2026-09-25T12:00:00Z", "--format", "json"}
	if code := runInsights(args, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	var in aggregate.Insights
	if err := json.Unmarshal(out.Bytes(), &in); err != nil {
		t.Fatalf("insights JSON invalid: %v", err)
	}
	if in.SchemaVersion != aggregate.SchemaVersion || len(in.TopRepos) == 0 || len(in.Caveats) < 3 {
		t.Fatalf("insights output: %s", out.String())
	}
	out.Reset()
	diag.Reset()
	args = []string{"--no-default-homes", "--home", root, "--format", "text"}
	if code := runInsights(args, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "Insights") || !strings.Contains(out.String(), "caveat:") {
		t.Fatalf("insights text: %s", out.String())
	}
	for _, args := range [][]string{
		{"--bogus-flag"},
		{"--no-default-homes", "--group-by", "planet"},
		{"--no-default-homes", "--format", "yaml"},
	} {
		out.Reset()
		diag.Reset()
		if code := runInsights(args, &out, &diag); code != 1 {
			t.Fatalf("%v: want exit 1", args)
		}
		if !strings.Contains(diag.String(), "usage: tokenbadger insights") {
			t.Fatalf("%v: want usage, got %q", args, diag.String())
		}
	}
}

func TestSessionCacheQueryJSON(t *testing.T) {
	var out, diag bytes.Buffer
	if code := runSessionCache([]string{"query", "--json"}, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	var payload struct {
		SchemaVersion int `json:"schema_version"`
		Rows          []struct {
			Repo string `json:"repo"`
		} `json:"rows"`
		TotalTurns int `json:"total_turns"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("query JSON invalid: %v\n%s", err, out.String())
	}
	if payload.SchemaVersion != 1 {
		t.Fatalf("schema: %s", out.String())
	}
	out.Reset()
	diag.Reset()
	if code := runSessionCache([]string{"query", "--bogus"}, &out, &diag); code != 1 {
		t.Fatalf("want exit 1 for bad query flag")
	}
	_ = out
	_ = diag
	var hlp, derr bytes.Buffer
	if code := runSessionCache([]string{"help"}, &hlp, &derr); code != 0 || !strings.Contains(hlp.String(), "usage: tokenbadger session-cache") {
		t.Fatalf("session-cache help: %d %q %q", code, hlp.String(), derr.String())
	}
	if strings.Contains(hlp.String(), "stats") {
		t.Fatalf("stats must not be advertised: %s", hlp.String())
	}
}

func TestTopLevelDispatchListsNewCommands(t *testing.T) {
	var out, diag bytes.Buffer
	if code := run([]string{}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("want exit 1, got %d", code)
	}
	if !strings.Contains(diag.String(), "breakdown") || !strings.Contains(diag.String(), "insights") {
		t.Fatalf("dispatch usage: %s", diag.String())
	}
	out.Reset()
	diag.Reset()
	if code := run([]string{"breakdown", "--help"}, &out, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("dispatch breakdown: %d %s", code, diag.String())
	}
	if !strings.Contains(out.String(), "usage: tokenbadger breakdown") {
		t.Fatalf("dispatch output: %s", out.String())
	}
}

func mustParseTime(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}
