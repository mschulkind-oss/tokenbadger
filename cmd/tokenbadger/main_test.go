package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

func TestExplicitHomesReplaceDefaults(t *testing.T) {
	if includeDefaultHomes(homes{"/tmp/example"}, false) {
		t.Fatal("explicit homes must replace default discovery")
	}
	if includeDefaultHomes(nil, false) != true || includeDefaultHomes(homes{"/tmp/example"}, true) {
		t.Fatal("default discovery selection")
	}
}

func TestFixtureDeterministicPrivateAndPartial(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "pi/agent/sessions/w/s.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session","id":"private-session"}` + "\n" + `{"type":"message","id":"private-record","timestamp":"2026-09-24T00:00:00Z","message":{"role":"assistant","responseId":"gen-private","model":"m","provider":"openrouter","usage":{"input":2,"output":3,"cacheRead":1,"cacheWrite":0}}}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"report", "--no-default-homes", "--home", root, "--as-of", "2026-09-25T12:00:00Z"}
	var a, b, diag bytes.Buffer
	if code := run(args, &a, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("exit %d: %s", code, &diag)
	}
	if code := run(args, &b, &diag, provider.Reader{}); code != 0 || !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("unstable output")
	}
	for _, secret := range []string{root, "private-session", "private-record", "gen-private"} {
		if strings.Contains(a.String(), secret) || strings.Contains(diag.String(), secret) {
			t.Fatal("privacy leak")
		}
	}
	var obj struct {
		Local struct {
			Summaries []struct {
				Total struct {
					Value *int64 `json:"value"`
				} `json:"total"`
				ActualUSD *string `json:"actual_usd"`
			} `json:"summaries"`
		} `json:"local"`
	}
	if err := json.Unmarshal(a.Bytes(), &obj); err != nil {
		t.Fatal(err)
	}
	if len(obj.Local.Summaries) != 1 || *obj.Local.Summaries[0].Total.Value != 6 || obj.Local.Summaries[0].ActualUSD != nil {
		t.Fatal(a.String())
	}
	args = append(args, "--providers")
	a.Reset()
	if code := run(args, &a, &diag, provider.Reader{Lookup: func(string) string { return "" }}); code != 2 || !strings.Contains(a.String(), "unavailable") {
		t.Fatalf("missing keys: %d %s", code, &a)
	}
	args = []string{"report", "--no-default-homes", "--as-of", "2026-09-25T12:00:00Z"}
	a.Reset()
	if code := run(args, &a, &diag, provider.Reader{}); code != 0 {
		t.Fatalf("empty explicit scope: %d", code)
	}
	args = append(args, "--out", filepath.Join(root, "report.json"))
	a.Reset()
	if code := run(args, &a, &diag, provider.Reader{}); code != 0 {
		t.Fatal(code)
	}
	info, err := os.Stat(filepath.Join(root, "report.json"))
	if err != nil || info.Mode().Perm() != 0600 || a.Len() != 0 {
		t.Fatal("private output failed")
	}
	if code := run([]string{"report", "--format", "bad"}, &a, &diag, provider.Reader{}); code != 1 {
		t.Fatal("invalid flags")
	}
	a.Reset()
	textArgs := []string{"report", "--no-default-homes", "--home", root, "--format", "text", "--as-of", "2026-09-25T12:00:00Z", "--providers"}
	if code := run(textArgs, &a, &diag, provider.Reader{Lookup: func(string) string { return "" }}); code != 2 || !strings.Contains(a.String(), "warning openrouter/activity unavailable") || !strings.Contains(a.String(), "actual USD unavailable") {
		t.Fatalf("text coverage: %d %s", code, &a)
	}
	if strings.Contains(a.String(), root) || strings.Contains(a.String(), "gen-private") {
		t.Fatal("text privacy leak")
	}
}

func TestCollectSeparatesAggregateAndSummary(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/workflows/runs")
	os.MkdirAll(p, 0700)
	os.WriteFile(filepath.Join(p, "r.json"), []byte(`{"runId":"private-run","agents":[{"callId":"private-call","model":"m","status":"done","tokenUsage":{"input":10,"output":20,"cacheRead":0,"cacheWrite":0},"history":[{"text":"PRIVATE CONTENT"}]}]}`), 0600)
	var out, diag bytes.Buffer
	code := run([]string{"collect", "--home", d, "--cache-dir", filepath.Join(d, "cache")}, &out, &diag, provider.Reader{})
	if code != 2 {
		t.Fatal(code, diag.String())
	}
	var payload struct {
		Schema  int `json:"schema"`
		Matched int `json:"matched_local_units"`
		Agents  []struct {
			Grain  string `json:"grain"`
			Timing string `json:"request_timing"`
		} `json:"workflow_agents"`
	}
	if json.Unmarshal(out.Bytes(), &payload) != nil || payload.Schema != 3 || payload.Matched != 0 || len(payload.Agents) != 1 || payload.Agents[0].Timing != "unavailable" {
		t.Fatal(out.String())
	}
	for _, s := range []string{"private-run", "private-call", "PRIVATE CONTENT"} {
		if strings.Contains(out.String(), s) {
			t.Fatal("privacy", s)
		}
	}
}

func TestCollectConflictingRequestViewsNonadditive(t *testing.T) {
	for _, artifact := range []bool{false, true} {
		t.Run(fmt.Sprint(artifact), func(t *testing.T) {
			d := t.TempDir()
			p := filepath.Join(d, "pi/agent/sessions")
			os.MkdirAll(p, 0700)
			message := func(output int) string {
				return fmt.Sprintf(`{"role":"assistant","model":"m","provider":"p","responseId":"private-response","usage":{"input":1,"output":%d,"cacheRead":0,"cacheWrite":0}}`, output)
			}
			header := `{"type":"session","id":"private-session"}` + "\n"
			raw := func(output int) string {
				return header + `{"type":"message","id":"entry","timestamp":"2026-10-02T00:00:00Z","message":` + message(output) + "}\n"
			}
			os.WriteFile(filepath.Join(p, "a.jsonl"), []byte(raw(2)), 0600)
			second := filepath.Join(p, "b.jsonl")
			b := raw(4)
			if artifact {
				os.MkdirAll(filepath.Join(p, "subagent-artifacts"), 0700)
				second = filepath.Join(p, "subagent-artifacts/b_transcript.jsonl")
				b = `{"version":1,"recordType":"message","timestamp":"2026-10-02T00:00:00Z","message":` + message(4) + "}\n"
			}
			os.WriteFile(second, []byte(b), 0600)
			// A third matching copy must not clear the first pair's conflict.
			os.WriteFile(filepath.Join(p, "z.jsonl"), []byte(raw(2)), 0600)
			for _, mode := range []string{"off", "cold", "repeat"} {
				args := []string{"collect", "--home", d, "--limit", "0"}
				if mode != "off" {
					args = append(args, "--cache-dir", filepath.Join(d, "cache"))
				}
				var out, diag bytes.Buffer
				code := run(args, &out, &diag, provider.Reader{})
				if code != 2 {
					t.Fatalf("%s: expected partial, got %d", mode, code)
				}
				var payload struct {
					Requests []struct {
						Disposition string `json:"disposition"`
						IdentityKey string `json:"identity_key"`
						RequestKey  string `json:"request_key"`
					} `json:"requests"`
					Summaries []struct {
						Units           int `json:"units"`
						ConflictedViews int `json:"conflicted_views"`
						Output          struct {
							Value *int64 `json:"value"`
						} `json:"output"`
					} `json:"request_summaries"`
					Collection struct {
						Reused         int `json:"files_reused"`
						PartialsReused int `json:"partials_reused"`
					} `json:"collection"`
				}
				if json.Unmarshal(out.Bytes(), &payload) != nil {
					t.Fatal("invalid JSON")
				}
				if len(payload.Requests) != 2 || len(payload.Summaries) != 1 || payload.Summaries[0].Units != 0 || payload.Summaries[0].ConflictedViews != 2 || payload.Summaries[0].Output.Value != nil {
					t.Fatalf("%s: conflicts became additive: %s", mode, out.String())
				}
				for _, view := range payload.Requests {
					if view.Disposition != "ambiguous_identity" || view.IdentityKey == "" {
						t.Fatalf("%s: unlabeled evidence", mode)
					}
				}
				if payload.Requests[0].IdentityKey != payload.Requests[1].IdentityKey || payload.Requests[0].RequestKey == payload.Requests[1].RequestKey {
					t.Fatal("conflict identity/view keys")
				}
				// A repeat reuses all three files via stored partials
				// (no line-cache reads), so Reused stays zero.
				if mode == "repeat" && (payload.Collection.PartialsReused != 3 || payload.Collection.Reused != 0) {
					t.Fatal("cache not exercised")
				}
				if strings.Contains(out.String(), "private-response") {
					t.Fatal("identity leak")
				}
			}
		})
	}
}

func TestRootHelpAndUnknownCommand(t *testing.T) {
	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag, func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run([]string{flag}, &out, &diag, provider.Reader{})
			if code != 0 {
				t.Fatalf("run(%q) exit = %d, want 0 (diag: %s)", flag, code, diag.String())
			}
			if diag.Len() != 0 {
				t.Fatalf("run(%q) unexpected stderr: %q", flag, diag.String())
			}
			got := out.String()
			if !strings.Contains(got, "Usage:") {
				t.Fatalf("run(%q) stdout missing Usage: section: %q", flag, got)
			}
			if !strings.Contains(got, "Examples:") {
				t.Fatalf("run(%q) stdout missing Examples: section: %q", flag, got)
			}
			exampleCount := 0
			for _, line := range strings.Split(got, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "tokenbadger ") {
					exampleCount++
				}
			}
			if exampleCount < 2 {
				t.Fatalf("run(%q) expected at least 2 runnable examples, got %d in:\n%s", flag, exampleCount, got)
			}
		})
	}

	for _, args := range [][]string{{}, {"unknown-command"}} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			var out, diag bytes.Buffer
			code := run(args, &out, &diag, provider.Reader{})
			if code == 0 {
				t.Fatalf("run(%v) exit = 0, want nonzero", args)
			}
			if out.Len() != 0 {
				t.Fatalf("run(%v) unexpected stdout: %q", args, out.String())
			}
			if !strings.Contains(diag.String(), "usage:") {
				t.Fatalf("run(%v) stderr missing usage: %q", args, diag.String())
			}
		})
	}
}
