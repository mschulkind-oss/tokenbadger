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

func writePerfHome(t *testing.T, root, rel, data string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func runPerf(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	out, diag := new(bytes.Buffer), new(bytes.Buffer)
	code := run(append([]string{"performance"}, args...), out, diag, provider.Reader{})
	return code, out.String(), diag.String()
}

func TestPerformanceUsageOnError(t *testing.T) {
	for _, args := range [][]string{
		{"--section", "bogus"},
		{"--grain", "bogus"},
		{"--era", "bogus"},
		{"--format", "yaml"},
		{"extra-positional"},
	} {
		code, _, diag := runPerf(t, args...)
		if code != 1 || !strings.Contains(diag, "usage: tokenbadger performance") {
			t.Fatalf("args %v: code=%d diag=%q", args, code, diag)
		}
	}
}

// TestPerformanceEraFlagRemoved pins that the retired --era flag is a usage error.
func TestPerformanceEraFlagRemoved(t *testing.T) {
	for _, val := range []string{"era1", "era2", "all", "bogus"} {
		code, _, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
			"--durable-dir", t.TempDir(), "--section", "speed", "--era", val, "--format", "json")
		if code != 1 || !strings.Contains(diag, "usage: tokenbadger performance") {
			t.Fatalf("--era=%s must fail as a usage error: code=%d diag=%q", val, code, diag)
		}
	}
}

func TestPerformanceProvidersMatrixNotFetched(t *testing.T) {
	wantCmd := map[string]string{"providers": "tokenbadger openrouter sync", "matrix": "tokenbadger openrouter timing"}
	for _, section := range []string{"providers", "matrix"} {
		first, second := "", ""
		for i := 0; i < 2; i++ {
			// Isolated durable dir: no upstream logs present.
			code, out, _ := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
				"--durable-dir", t.TempDir(), "--section", section, "--format", "json")
			if code != 0 {
				t.Fatalf("%s: code=%d", section, code)
			}
			var v map[string]any
			if json.Unmarshal([]byte(out), &v) != nil {
				t.Fatalf("%s: not JSON", section)
			}
			// Fixed-scope determinism: identical bytes across runs.
			if i == 0 {
				first = out
			} else {
				second = out
			}
			m, _ := v[section].(map[string]any)
			if m["status"] != "not_fetched" || m["reason"] == "" {
				t.Fatalf("%s: not a structured not_fetched section: %s", section, out)
			}
			if cmd, _ := m["command"].(string); !strings.Contains(cmd, wantCmd[section]) {
				t.Fatalf("%s: missing fetch command, got %q", section, cmd)
			}
			if v["schema_version"] != float64(1) {
				t.Fatalf("%s: unversioned", section)
			}
		}
		if first != second {
			t.Fatalf("%s: nondeterministic", section)
		}
	}
}

func TestPerformanceSpeedSectionParity(t *testing.T) {
	home := t.TempDir()
	line := `{"type":"message","id":"r1","timestamp":"2026-10-14T04:11:09.470Z","responseMetrics":{"startedAt":1791951049204,"firstDeltaAt":1791951052204},"message":{"role":"assistant","responseId":"r1","model":"m","provider":"p","usage":{"input":100,"output":200,"cacheRead":10,"cacheWrite":0},"durationMs":5000,"requestStartedAt":1791951049204,"tokStats":{"wait":1000,"e2e":5000}}}` + "\n"
	writePerfHome(t, home, "pi/agent/sessions/a.jsonl", "{\"type\":\"session\",\"id\":\"s\"}\n"+line)
	var prev string
	for i := 0; i < 2; i++ {
		code, out, _ := runPerf(t, "--no-default-homes", "--home", home, "--section", "speed", "--grain", "tokstats", "--format", "json")
		if code != 0 {
			t.Fatalf("speed: code=%d", code)
		}
		var v struct {
			Speed struct {
				Coverage []struct {
					Grain  string `json:"grain"`
					NTimed int    `json:"n_timed"`
					NTotal int    `json:"n_total"`
				} `json:"coverage"`
			} `json:"speed"`
		}
		if json.Unmarshal([]byte(out), &v) != nil {
			t.Fatal("not JSON")
		}
		if len(v.Speed.Coverage) != 1 || v.Speed.Coverage[0].Grain != "tokstats" || v.Speed.Coverage[0].NTimed != 1 {
			t.Fatalf("tokstats row missing: %s", out)
		}
		if prev != "" && out != prev {
			t.Fatal("nondeterministic")
		}
		prev = out
	}
	code, out, _ := runPerf(t, "--no-default-homes", "--home", home, "--section", "all", "--format", "text")
	if code != 0 || !strings.Contains(out, "grain=tokstats") || !strings.Contains(out, "wait is not TTFT") {
		t.Fatalf("text provenance: %d %s", code, out)
	}
}

func writeUpstreamFixture(t *testing.T, dir string) {
	t.Helper()
	genLines := []string{
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cost":0.002,"created_at":"2026-10-08T10:01:00Z"}`,
		`{"generation_id":"g3","model":"deepseek/deepseek-v4.1-flash","provider":"Together","session_id":"s0","tokens_prompt":100,"tokens_completion":50,"cost":0.001,"created_at":"2026-10-06T10:00:00Z"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "openrouter_generations.jsonl"),
		[]byte(strings.Join(genLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	timingLines := []string{
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":50,"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98},"cache_hit_rate":0.98}`,
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-09","requests":60,"values":{"avg_throughput":100,"time_to_first_token":0.5,"generation_time":1.1,"cache_hit_rate":0.97},"cache_hit_rate":0.97}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "or-analytics-timing.jsonl"),
		[]byte(strings.Join(timingLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPerformanceProvidersParityWithAnalyzeSwitching(t *testing.T) {
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "providers", "--format", "json")
	if code != 0 {
		t.Fatalf("providers: code=%d diag=%s", code, diag)
	}
	var v struct {
		Providers struct {
			Status    string                  `json:"status"`
			Switching provider.SwitchingStats `json:"switching"`
		} `json:"providers"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if v.Providers.Status != "ok" {
		t.Fatalf("expected ok providers section: %s", out)
	}
	gens := provider.ReadGenerationsLog(durable)
	want := provider.AnalyzeSwitching(gens, provider.Era2)
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(v.Providers.Switching)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("performance providers JSON != AnalyzeSwitching output:\ncli:  %s\ndirect: %s", gotJSON, wantJSON)
	}
	if v.Providers.Switching.SessionsWithMultipleProviders != 0 || v.Providers.Switching.Sessions != 1 {
		t.Fatalf("era2 view should see 1 single-provider session: %+v", v.Providers.Switching)
	}
}

func TestPerformanceMatrixParityWithBuildUpstreamMatrix(t *testing.T) {
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "matrix", "--format", "json")
	if code != 0 {
		t.Fatalf("matrix: code=%d diag=%s", code, diag)
	}
	var v struct {
		Matrix struct {
			Status                string                        `json:"status"`
			Cells                 []provider.UpstreamMatrixCell `json:"cells"`
			ExcludedCutoffDayRows int                           `json:"excluded_cutoff_day_rows"`
		} `json:"matrix"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if v.Matrix.Status != "ok" {
		t.Fatalf("expected ok matrix section: %s", out)
	}
	gens := provider.ReadGenerationsLog(durable)
	timing := provider.ReadTimingLog(durable)
	sel, err := provider.InferTimingSelection(timing)
	if err != nil {
		t.Fatal(err)
	}
	want := provider.BuildUpstreamMatrix(timing, gens, sel, provider.Era2, 0)
	wantJSON, _ := json.Marshal(want.Cells)
	gotJSON, _ := json.Marshal(v.Matrix.Cells)
	if string(wantJSON) != string(gotJSON) {
		t.Fatalf("performance matrix cells != BuildUpstreamMatrix output:\ncli:  %s\ndirect: %s", gotJSON, wantJSON)
	}
	if v.Matrix.ExcludedCutoffDayRows != want.ExcludedCutoffDayRows {
		t.Fatalf("excluded count mismatch: %d vs %d", v.Matrix.ExcludedCutoffDayRows, want.ExcludedCutoffDayRows)
	}
}

func TestPerformanceProvidersMatrixText(t *testing.T) {
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	code, out, _ := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "all", "--format", "text")
	if code != 0 {
		t.Fatalf("all text: code=%d", code)
	}
	for _, want := range []string{
		"sessions with multiple providers (order-free)",
		"median-of-daily-aggregates (unweighted)",
		"excluded cutoff-day",
		"resolved window",
		"cache [openrouter-upstream timing log",
		// Request-weighted mean: (0.98x50 + 0.97x60) / 110 = 97.5%.
		"97.5% over 2/2 days",
		"day 2026-10-08: 98.0% (50 requests)",
		"day 2026-10-09: 97.0% (60 requests)",
		"request-weighted mean of daily upstream ratios",
		// Generation records that never reported counts are named as such.
		"generation record(s), none with trustworthy tokens_prompt and cached_tokens",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in text output:\n%s", want, out)
		}
	}
}

func TestPerformanceMatrixTextCacheLegacyValues(t *testing.T) {
	// A timing log written before the typed cache field still holds the ratio
	// in values: it must print the real percentage, not unknown.
	durable := t.TempDir()
	legacy := `{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":50,` +
		`"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98}}`
	if err := os.WriteFile(filepath.Join(durable, "or-analytics-timing.jsonl"), []byte(legacy+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "matrix", "--format", "text")
	if code != 0 {
		t.Fatalf("matrix text: code=%d diag=%s", code, diag)
	}
	if !strings.Contains(out, "cache [openrouter-upstream timing log") || !strings.Contains(out, "98.0% over 1/1 days") {
		t.Fatalf("legacy rows must print their stored ratio:\n%s", out)
	}
	if strings.Contains(out, "unknown over") {
		t.Fatalf("a stored ratio must never print unknown:\n%s", out)
	}
}

func TestPerformanceMatrixTextCacheTokensNoGenerations(t *testing.T) {
	// A timing-only cell has no generation records at all: the text must say
	// that instead of describing records that do not exist.
	durable := t.TempDir()
	timing := `{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":50,` +
		`"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98}}`
	if err := os.WriteFile(filepath.Join(durable, "or-analytics-timing.jsonl"), []byte(timing+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "matrix", "--format", "text")
	if code != 0 {
		t.Fatalf("matrix text: code=%d diag=%s", code, diag)
	}
	if !strings.Contains(out, "unknown (no generations in this cell)") {
		t.Fatalf("a cell without generations must say so:\n%s", out)
	}
	if strings.Contains(out, "none with trustworthy") {
		t.Fatalf("a cell without generations must not describe records:\n%s", out)
	}
}

// writeCacheTokensFixture writes a generations log with recorded cache counts
// and a timing log so the matrix section renders both cache views.
func writeCacheTokensFixture(t *testing.T, dir string) {
	t.Helper()
	genLines := []string{
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":1000,"tokens_completion":50,"cached_tokens":900,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":500,"tokens_completion":50,"cached_tokens":400,"cost":0.001,"created_at":"2026-10-09T10:00:00Z"}`,
		// no cached_tokens: unknown, never a zero cached volume
		`{"generation_id":"g3","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":300,"tokens_completion":50,"cost":0.001,"created_at":"2026-10-09T11:00:00Z"}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "openrouter_generations.jsonl"),
		[]byte(strings.Join(genLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	timingLines := []string{
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":50,"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98},"cache_hit_rate":0.98}`,
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-09","requests":60,"values":{"avg_throughput":100,"time_to_first_token":0.5,"generation_time":1.1,"cache_hit_rate":0.97},"cache_hit_rate":0.97}`,
	}
	if err := os.WriteFile(filepath.Join(dir, "or-analytics-timing.jsonl"),
		[]byte(strings.Join(timingLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPerformanceMatrixTextCacheTokensSplit(t *testing.T) {
	durable := t.TempDir()
	writeCacheTokensFixture(t, durable)
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "matrix", "--format", "text")
	if code != 0 {
		t.Fatalf("matrix text: code=%d diag=%s", code, diag)
	}
	for _, want := range []string{
		"cache tokens [synced generations log (a generations sync, not a live analytics fetch)]",
		"cached=1300 prompt=1500 uncached=200 cached_share=86.7% records=2 unknown=1 days=2",
		"day 2026-10-08: cached=900 prompt=1000 uncached=100",
		"day 2026-10-09: cached=400 prompt=500 uncached=100",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in text output:\n%s", want, out)
		}
	}
	// The cached volume is never presented as the prompt total.
	for _, bad := range []string{"cached=1500", "prompt=1300"} {
		if strings.Contains(out, bad) {
			t.Fatalf("cached and total prompt tokens must not be conflated (%q):\n%s", bad, out)
		}
	}
}

func TestPerformanceMatrixTextCacheTokensUnknown(t *testing.T) {
	// The shared fixture's generations carry no cached_tokens: the split must
	// print unknown, never 0 and never an imputed total.
	durable := t.TempDir()
	writeUpstreamFixture(t, durable)
	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durable, "--section", "matrix", "--format", "text")
	if code != 0 {
		t.Fatalf("matrix text: code=%d diag=%s", code, diag)
	}
	if !strings.Contains(out, "cache tokens [synced generations log (a generations sync, not a live analytics fetch)]: unknown") {
		t.Fatalf("records without counts must print an unknown split:\n%s", out)
	}
	if strings.Contains(out, "cached=0 ") || strings.Contains(out, "cached=0\n") {
		t.Fatalf("unknown must never print a zero cached volume:\n%s", out)
	}
}

// The filter echo and the matrix header must name the same era: era2 when
// --era is absent (the documented provider default), all when it is explicit.
func TestPerformanceEraEchoMatchesRenderedEra(t *testing.T) {
	durable := t.TempDir()
	// One cutoff-day row and one era2 row, so the two views differ in what
	// they exclude and not merely in their labels.
	genLines := []string{
		`{"generation_id":"g1","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cost":0.001,"created_at":"2026-10-07T12:00:00Z"}`,
		`{"generation_id":"g2","model":"deepseek/deepseek-v4.1-flash:floor","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cost":0.001,"created_at":"2026-10-08T10:00:00Z"}`,
	}
	if err := os.WriteFile(filepath.Join(durable, "openrouter_generations.jsonl"),
		[]byte(strings.Join(genLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	timingLines := []string{
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-07","requests":50,"values":{"avg_throughput":80,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.9},"cache_hit_rate":0.9}`,
		`{"provider":"StreamLake","model":"deepseek/deepseek-v4.1-flash:floor","day":"2026-10-08","requests":60,"values":{"avg_throughput":90,"time_to_first_token":0.4,"generation_time":1.2,"cache_hit_rate":0.98},"cache_hit_rate":0.98}`,
	}
	if err := os.WriteFile(filepath.Join(durable, "or-analytics-timing.jsonl"),
		[]byte(strings.Join(timingLines, "\n")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name         string
		extra        []string
		wantEra      string
		wantExcluded int
	}{
		{name: "default", wantEra: "era2", wantExcluded: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--no-default-homes", "--home", t.TempDir(), "--durable-dir", durable,
				"--section", "matrix", "--format", "text"}
			code, out, diag := runPerf(t, append(args, tc.extra...)...)
			if code != 0 {
				t.Fatalf("matrix text: code=%d diag=%s", code, diag)
			}
			if !strings.Contains(out, "filter era="+tc.wantEra+"\n") {
				t.Fatalf("filter echo must report era=%s:\n%s", tc.wantEra, out)
			}
			if !strings.Contains(out, "## Matrix: ok (era "+tc.wantEra+";") {
				t.Fatalf("matrix header must report era %s:\n%s", tc.wantEra, out)
			}
			wantExcluded := fmt.Sprintf("excluded cutoff-day (%s) timing rows: %d, generations: %d",
				provider.CutoffDay, tc.wantExcluded, tc.wantExcluded)
			if !strings.Contains(out, wantExcluded) {
				t.Fatalf("expected %q in text output:\n%s", wantExcluded, out)
			}
		})
	}
}

func TestPerformanceSectionBreakdown(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

	code, out, diag := runPerf(t, "--no-default-homes", "--section", "breakdown", "--format", "json")
	if code != 0 {
		t.Fatalf("breakdown json: code=%d diag=%s", code, diag)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if parsed["section"] != "breakdown" {
		t.Fatalf("section = %v, want breakdown", parsed["section"])
	}
	bd, ok := parsed["breakdown"].(map[string]any)
	if !ok {
		t.Fatalf("missing breakdown object in json: %s", out)
	}
	if bd["timing_source"] != "facts_only" || bd["sessions"] != float64(0) {
		t.Fatalf("unexpected breakdown payload: %+v", bd)
	}

	code, out, diag = runPerf(t, "--no-default-homes", "--section", "breakdown", "--format", "text")
	if code != 0 {
		t.Fatalf("breakdown text: code=%d diag=%s", code, diag)
	}
	if !strings.Contains(out, "## Session wall-clock breakdown") || strings.Contains(out, "NaN") {
		t.Fatalf("unexpected breakdown text:\n%s", out)
	}
}

func TestPerformanceSectionColdCache(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

	code, out, diag := runPerf(t, "--no-default-homes", "--section", "cold-cache", "--format", "json")
	if code != 0 {
		t.Fatalf("cold-cache json: code=%d diag=%s", code, diag)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
	if parsed["section"] != "cold-cache" {
		t.Fatalf("section = %v, want cold-cache", parsed["section"])
	}
	cc, ok := parsed["cold_cache"].(map[string]any)
	if !ok {
		t.Fatalf("missing cold_cache object in json: %s", out)
	}
	if cc["events"] != float64(0) || cc["rebuild_cost_usd"] != float64(0) {
		t.Fatalf("unexpected cold_cache payload: %+v", cc)
	}

	code, out, diag = runPerf(t, "--no-default-homes", "--section", "cold-cache", "--format", "text")
	if code != 0 {
		t.Fatalf("cold-cache text: code=%d diag=%s", code, diag)
	}
	if !strings.Contains(out, "## Cold-cache root-cause attribution") || strings.Contains(out, "NaN") {
		t.Fatalf("unexpected cold-cache text:\n%s", out)
	}
}

func TestRunPerformancePassesPerformanceDirAndDurableDirForTags(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(tmp, "state"))

	durableDir := filepath.Join(tmp, "durable")
	if err := os.MkdirAll(durableDir, 0700); err != nil {
		t.Fatal(err)
	}
	if tagCode, _, tagDiag := runTagsCLI(t, "add",
		"--path", filepath.Join(durableDir, "tag_annotations.jsonl"),
		"--slug", "sprint1", "--label", "Sprint 1",
		"--since", "2026-10-01T00:00:00Z", "--until", "2026-10-31T00:00:00Z"); tagCode != 0 {
		t.Fatalf("tags add failed (%d): %s", tagCode, tagDiag)
	}

	perfDir := filepath.Join(tmp, "perf")
	if err := os.MkdirAll(perfDir, 0700); err != nil {
		t.Fatal(err)
	}

	code, out, diag := runPerf(t, "--no-default-homes", "--home", t.TempDir(),
		"--durable-dir", durableDir, "--performance-dir", perfDir,
		"--tag", "sprint1", "--section", "speed", "--grain", "core", "--format", "json")
	if code != 0 {
		t.Fatalf("runPerf with --durable-dir and --performance-dir failed (%d): %s", code, diag)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out)
	}
}
