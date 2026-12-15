package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectSeatbenchFallback(t *testing.T) {
	t.Setenv("PI_API_PERFORMANCE_DIR", "")
	home := t.TempDir()
	write := func(name, data string) string {
		t.Helper()
		path := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := write(".seatbench/runs/private-sweep/private-task/private-candidate/attempts/private-run/receipt.json", `{"version":1,"sweep_id":"private-sweep","task_id":"private-task","candidate_id":"private-candidate","run_id":"private-run","attempt":1,"harness":"agy","model":"demo","started_at":"2026-12-01T01:02:03Z","finished_at":"2026-12-01T01:02:04Z","outcome":"landed","accounting_provider":"basic","accounting_status":"ok","input_convention":"unknown","output_includes_reasoning":null,"input_tokens":100,"output_tokens":0,"cache_read_tokens":null,"prompt":"SECRET","run_key":"private-forged","fallback_only":false}`)
	collect := func(want int, args ...string) map[string]json.RawMessage {
		t.Helper()
		var out, diag bytes.Buffer
		code := runCollect(append([]string{"--no-default-homes"}, args...), &out, &diag)
		if code != want {
			t.Fatalf("exit %d, want %d: %s %s", code, want, &out, &diag)
		}
		for _, s := range []string{home, "private-", "SECRET"} {
			if strings.Contains(out.String()+diag.String(), s) {
				t.Fatalf("leaked %s", s)
			}
		}
		var p map[string]json.RawMessage
		if want != 1 {
			if err := json.Unmarshal(out.Bytes(), &p); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	only := collect(0, "--seatbench-receipt", path)
	if string(only["matched_local_units"]) != "0" || string(only["seatbench_matched"]) != "1" || string(only["seatbench_limited"]) != "false" {
		t.Fatal(only)
	}
	var rows []map[string]any
	if err := json.Unmarshal(only["seatbench_invocations"], &rows); err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	row := rows[0]
	for k, v := range map[string]any{
		"fallback_only":             true,
		"input_convention":          "unknown",
		"input_tokens":              100.0,
		"output_tokens":             0.0,
		"cache_read_tokens":         nil,
		"cache_write_tokens":        nil,
		"reasoning_tokens":          nil,
		"output_includes_reasoning": nil,
		"attempt":                   1.0,
		"model":                     "demo",
		"harness":                   "agy",
		"accounting_status":         "ok",
		"accounting_provider":       "basic",
		"outcome":                   "landed",
	} {
		if got, ok := row[k]; !ok || got != v {
			t.Errorf("%s: %v, want %v", k, got, v)
		}
	}
	partial := collect(2, "--seatbench-receipt", path, "--seatbench-receipt", path+".private-invalid")
	if !bytes.Equal(partial["seatbench_invocations"], only["seatbench_invocations"]) || !strings.Contains(string(partial["warnings"]), "seatbench_invalid_receipt") {
		t.Fatal("partial import lost valid evidence or warning")
	}
	collect(2, "--seatbench-receipt", path, "--since", "2026-12-01T01:02:04Z")
	collect(1, "--seatbench-receipt", path, "--agent", "pi")
	collect(1, "--seatbench-receipt", path, "--repo", "LOCAL")
	var many []string
	for i := 0; i < 257; i++ {
		many = append(many, "--seatbench-receipt", path)
	}
	collect(1, many...)
	write("pi/agent/sessions/work/s.jsonl", `{"type":"session","id":"private-session"}
{"type":"message","id":"a","timestamp":"2026-12-01T01:02:03Z","message":{"role":"assistant","provider":"deepseek","model":"demo","usage":{"input":100,"output":3,"cacheRead":2,"cacheWrite":0}}}`+"\n")
	base := collect(0, "--home", home)
	if base["seatbench_invocations"] != nil || string(base["matched_local_units"]) != "1" {
		t.Fatal("unexpected baseline")
	}
	both := collect(0, "--home", home, "--seatbench-receipt", path)
	for _, k := range []string{"requests", "matched_local_units", "request_summaries", "sdk_observations", "evidence_coverage", "comparison_readiness", "duplicates", "conflicts"} {
		if !bytes.Equal(base[k], both[k]) {
			t.Errorf("receipt changed %s", k)
		}
	}
}
