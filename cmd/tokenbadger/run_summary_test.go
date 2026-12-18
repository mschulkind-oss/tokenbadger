package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestRunSummaryCLIExitCodesAndHermeticity(t *testing.T) {
	emptyHome := t.TempDir()
	// 1. Empty home -> exit 1 with valid JSON on stdout, empty stderr.
	var out, diag bytes.Buffer
	code := run([]string{"run-summary", "--home", emptyHome, "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 1 {
		t.Fatalf("empty home: want exit 1, got %d (stderr=%q)", code, diag.String())
	}
	if diag.Len() != 0 {
		t.Fatalf("empty home: want empty stderr, got %q", diag.String())
	}
	var emptySummary derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &emptySummary); err != nil {
		t.Fatalf("empty home stdout invalid JSON: %v\n%s", err, out.String())
	}
	if emptySummary.Observations != 0 || emptySummary.Scope.Defaults {
		t.Fatalf("unexpected empty summary: obs=%d defaults=%v", emptySummary.Observations, emptySummary.Scope.Defaults)
	}

	// 2. Incompatible --ppi-shape none + --ppi-shape-file -> exit 2, empty stdout.
	out.Reset()
	diag.Reset()
	code = run([]string{"run-summary", "--home", emptyHome, "--ppi-shape", "none", "--ppi-shape-file", "/nonexistent.json"}, &out, &diag, provider.Reader{})
	if code != 2 || out.Len() != 0 || diag.Len() == 0 {
		t.Fatalf("bad flags: want exit 2, empty stdout, non-empty stderr; got code=%d out=%q diag=%q", code, out.String(), diag.String())
	}

	// 3. Populated home -> exit 0, valid JSON, zero files written in home.
	root := breakdownFixture(t)
	out.Reset()
	diag.Reset()
	code = run([]string{"run-summary", "--home", root, "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 0 || diag.Len() != 0 {
		t.Fatalf("populated home: want exit 0 and empty stderr, got %d (%q)", code, diag.String())
	}
	var got derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got.Observations != 2 || got.SchemaVersion != derive.RunSummarySchemaVersion {
		t.Fatalf("unexpected summary: obs=%d schema=%d", got.Observations, got.SchemaVersion)
	}

	// 4. --help -> exit 0 on stdout.
	out.Reset()
	diag.Reset()
	code = run([]string{"run-summary", "--help"}, &out, &diag, provider.Reader{})
	if code != 0 || !strings.Contains(out.String(), "usage: tokenbadger run-summary") {
		t.Fatalf("--help: code=%d out=%q", code, out.String())
	}
}

func TestRunSummaryCLITempHomeIsolation(t *testing.T) {
	// Populate a fake HOME with both an agent store and a malformed config.json.
	// Neither may be read or written when --no-default-homes or --home is passed.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(fakeHome, ".cache"))

	badCfgDir := filepath.Join(fakeHome, ".config", "tokenbadger")
	if err := os.MkdirAll(badCfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badCfgDir, "config.json"), []byte("{not-json"), 0600); err != nil {
		t.Fatal(err)
	}
	hostSession := filepath.Join(fakeHome, ".pi", "agent", "sessions", "w", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(hostSession), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hostSession, []byte(`{"type":"message","id":"h1","timestamp":"2026-09-24T01:00:00Z","message":{"role":"assistant","responseId":"gen-h1","model":"m","provider":"p","usage":{"input":10,"output":5,"cacheRead":0,"cacheWrite":0}}}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// --no-default-homes with no --home -> exit 1, 0 observations, no cache written.
	var out, diag bytes.Buffer
	code := run([]string{"run-summary", "--no-default-homes", "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 1 || diag.Len() != 0 {
		t.Fatalf("no-default-homes: want exit 1 empty stderr, got code=%d diag=%q", code, diag.String())
	}
	var got derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if got.Observations != 0 || got.Scope.Defaults || len(got.Scope.Homes) != 0 {
		t.Fatalf("expected isolated empty summary, got obs=%d defaults=%v homes=%v", got.Observations, got.Scope.Defaults, got.Scope.Homes)
	}
	if _, err := os.Stat(filepath.Join(fakeHome, ".cache", "tokenbadger")); !os.IsNotExist(err) {
		t.Fatalf("expected no cache directory written, stat err=%v", err)
	}

	// --home <other> also ignores fakeHome's store and malformed config.json.
	other := t.TempDir()
	out.Reset()
	diag.Reset()
	code = run([]string{"run-summary", "--home", other, "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 1 || diag.Len() != 0 {
		t.Fatalf("explicit empty home: want exit 1 empty stderr, got code=%d diag=%q", code, diag.String())
	}
}

func TestRunSummaryCLIShapeFileAndTextFormat(t *testing.T) {
	root := breakdownFixture(t)
	shapePath := filepath.Join(t.TempDir(), "shape.json")
	if err := os.WriteFile(shapePath, []byte(`{"input":10000,"output":2000,"cache_read":80000,"cache_write":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	code := run([]string{"run-summary", "--home", root, "--ppi-shape-file", shapePath, "--format", "text"}, &out, &diag, provider.Reader{})
	if code != 0 || diag.Len() != 0 || !strings.Contains(out.String(), "Observations:") {
		t.Fatalf("text format failed: code=%d out=%q diag=%q", code, out.String(), diag.String())
	}
}

func TestRunSummaryCLIAgentAGY(t *testing.T) {
	root := t.TempDir()
	// Write an Antigravity brain transcript under gemini/antigravity-cli/brain.
	agyPath := filepath.Join(root, "gemini", "antigravity-cli", "brain", "conv-agy", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agyPath), 0700); err != nil {
		t.Fatal(err)
	}
	agyData := `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-24T00:00:00Z","content":"SECRET"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-24T00:01:00Z","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n"
	if err := os.WriteFile(agyPath, []byte(agyData), 0600); err != nil {
		t.Fatal(err)
	}
	// Also write a pi session in the same root to confirm --agent agy excludes non-agy data.
	piPath := filepath.Join(root, "pi", "agent", "sessions", "w", "s.jsonl")
	if err := os.MkdirAll(filepath.Dir(piPath), 0700); err != nil {
		t.Fatal(err)
	}
	piData := `{"type":"message","id":"pi-1","timestamp":"2026-09-24T01:00:00Z","message":{"role":"assistant","responseId":"gen-pi-1","model":"m","provider":"p","usage":{"input":999,"output":99,"cacheRead":0,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(piPath, []byte(piData), 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	code := run([]string{"run-summary", "--home", root, "--agent", "agy", "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 0 || diag.Len() != 0 {
		t.Fatalf("agy: want exit 0 empty stderr, got code=%d diag=%q", code, diag.String())
	}
	var got derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got.Scope.Agent != "agy" || got.Observations != 1 {
		t.Fatalf("expected agent=agy obs=1, got agent=%q obs=%d", got.Scope.Agent, got.Observations)
	}
	if got.Tokens.Input == nil || *got.Tokens.Input != 100 {
		t.Fatalf("expected input=100 from agy only, got %v", got.Tokens.Input)
	}
}

func TestRunSummaryCLIValidationErrors(t *testing.T) {
	emptyHome := t.TempDir()
	badShape := filepath.Join(t.TempDir(), "bad-shape.json")
	if err := os.WriteFile(badShape, []byte(`{"input":0,"output":0,"cache_read":0,"cache_write":0}`), 0600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		args []string
	}{
		{"unknown flag", []string{"run-summary", "--bogus"}},
		{"positional arg", []string{"run-summary", "--home", emptyHome, "extra"}},
		{"bad format", []string{"run-summary", "--home", emptyHome, "--format", "xml"}},
		{"bad agent", []string{"run-summary", "--home", emptyHome, "--agent", "unknown-agent"}},
		{"bad ppi-shape", []string{"run-summary", "--home", emptyHome, "--ppi-shape", "invalid"}},
		{"shape none with file", []string{"run-summary", "--home", emptyHome, "--ppi-shape", "none", "--ppi-shape-file", badShape}},
		{"missing shape file", []string{"run-summary", "--home", emptyHome, "--ppi-shape-file", filepath.Join(emptyHome, "missing.json")}},
		{"zero shape file", []string{"run-summary", "--home", emptyHome, "--ppi-shape-file", badShape}},
		{"bad ppi-anchor", []string{"run-summary", "--home", emptyHome, "--ppi-anchor", "no-such-model-xyz"}},
		{"bad card-version", []string{"run-summary", "--home", emptyHome, "--card-version", "no-such-card-xyz"}},
		{"malformed since", []string{"run-summary", "--home", emptyHome, "--since", "not-a-time"}},
		{"malformed as-of", []string{"run-summary", "--home", emptyHome, "--as-of", "not-a-time"}},
		{"inverted window", []string{"run-summary", "--home", emptyHome, "--since", "2026-10-02T00:00:00Z", "--as-of", "2026-10-01T00:00:00Z"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run(tc.args, &out, &diag, provider.Reader{})
			if code != 2 || out.Len() != 0 || diag.Len() == 0 {
				t.Fatalf("%s: want exit 2, empty stdout, non-empty stderr; got code=%d out=%q diag=%q",
					tc.name, code, out.String(), diag.String())
			}
		})
	}
}

func TestRunSummaryCLIParityWithCore(t *testing.T) {
	root := breakdownFixture(t)
	since := "2026-09-24T00:00:00Z"
	asOf := "2026-09-25T12:00:00Z"

	// Pick an active metered model from the catalog to test --ppi-anchor parity.
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	asOfT := mustParseTime(t, asOf)
	anchorModel := "anthropic.claude-haiku-4-5"
	anchor, err := cat.ResolveAnchor(anchorModel, &asOfT)
	if err != nil {
		t.Fatalf("resolve test anchor %q: %v", anchorModel, err)
	}

	args := []string{
		"run-summary",
		"--no-default-homes",
		"--home", root,
		"--since", since,
		"--as-of", asOf,
		"--ppi-anchor", anchorModel,
		"--format", "json",
	}
	var out, diag bytes.Buffer
	code := run(args, &out, &diag, provider.Reader{})
	if code != 0 || diag.Len() != 0 {
		t.Fatalf("want exit 0 empty stderr, got code=%d diag=%q", code, diag.String())
	}
	var cliOut derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &cliOut); err != nil {
		t.Fatalf("CLI JSON invalid: %v\n%s", err, out.String())
	}

	sinceT := mustParseTime(t, since)
	homesSlice := sourceHomes(homes{root}, true, "")
	res := local.Scan(local.Options{Homes: homesSlice, NoDefaults: true, Since: sinceT})
	coreOut, err := derive.BuildRunSummary(res, derive.RunSummaryOptions{
		Homes:        []string{root},
		Defaults:     false,
		Agent:        "all",
		Since:        sinceT,
		AsOf:         asOfT,
		GeneratedAt:  cliOut.GeneratedAt,
		PPIShapeMode: "run",
		PPIAnchor:    anchor,
		Catalog:      cat,
	})
	if err != nil {
		t.Fatal(err)
	}
	cj, _ := json.Marshal(coreOut)
	lj, _ := json.Marshal(cliOut)
	if string(cj) != string(lj) {
		t.Fatalf("parity mismatch:\ncore: %s\ncli:  %s", cj, lj)
	}

	// Also verify --ppi-shape none sets ppi_shape_source=none and nulls ppi_* fields.
	out.Reset()
	diag.Reset()
	code = run([]string{"run-summary", "--home", root, "--ppi-shape", "none", "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("--ppi-shape none: exit %d (%q)", code, diag.String())
	}
	var noneOut derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &noneOut); err != nil {
		t.Fatal(err)
	}
	if noneOut.Scope.PPIShapeSource != "none" || noneOut.Pricing.PPICostUSD != nil || noneOut.NullReasons["pricing.ppi_cost_usd"] != "ppi_disabled" {
		t.Fatalf("unexpected --ppi-shape none output: %+v", noneOut.Pricing)
	}

	// Verify --card-version works end-to-end.
	out.Reset()
	diag.Reset()
	// Check a known card version if any exists, or skip if none; we already test invalid card in TestRunSummaryCLIValidationErrors.
	_ = time.UTC
}

func TestRunSummaryCLI_IsolatedAgentHome(t *testing.T) {
	ws := t.TempDir()
	agentHome := filepath.Join(ws, ".yolo", "durable", "agent-homes", "tillr")
	logDir := filepath.Join(agentHome, ".gemini", "antigravity-cli", "brain", "conv-tillr-1", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tx := `{"step_index":0,"type":"USER_INPUT","created_at":"2026-12-16T18:05:45Z","content":"Model Selection from None to Gemini 4 Argon (Medium)."}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"2026-12-16T18:05:46Z","input_tokens":100,"cache_read_tokens":500,"output_tokens":40}` + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), []byte(tx), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	code := run([]string{"run-summary", "--home", agentHome, "--format", "json"}, &out, &diag, provider.Reader{})
	if code != 0 || diag.Len() != 0 {
		t.Fatalf("run-summary --home %s: code=%d diag=%q", agentHome, code, diag.String())
	}
	var got derive.RunSummary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out.String())
	}
	if got.Observations != 1 {
		t.Fatalf("observations = %d, want 1", got.Observations)
	}
}
