package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic fixture only; no real payload data.
func TestAGYIngestCommandEmitsStatuslineGrain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "statusline.jsonl")
	line := `{"received_at":"2026-10-16T10:00:00Z","payload":{"model":{"id":"invented-model-x"},"quota":{"bucket-a":{"remaining_fraction":0.8,"reset_in_seconds":3600}},"conversation_id":"conv-1","context_window":{"total_input_tokens":10,"total_output_tokens":2}}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := runAGY([]string{"ingest", "--input", path}, &out, &diag); code != 0 {
		t.Fatalf("code=%d diag=%s", code, diag.String())
	}
	var res struct {
		Grain      string `json:"grain"`
		QuotaEdges []struct {
			ModelID string `json:"model_id"`
			Window  string `json:"window"`
		} `json:"quota_edges"`
		TokenDeltas []struct {
			Baseline bool `json:"baseline"`
		} `json:"token_deltas"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("output not evidence JSON: %v\n%s", err, out.String())
	}
	if res.Grain != "agy-statusline" || len(res.QuotaEdges) != 1 || res.QuotaEdges[0].ModelID != "invented-model-x" || res.QuotaEdges[0].Window != "5h" {
		t.Fatalf("unexpected result: %s", out.String())
	}
	if len(res.TokenDeltas) != 1 || !res.TokenDeltas[0].Baseline {
		t.Fatalf("first sighting must be a baseline delta record: %s", out.String())
	}
	diag.Reset()
	if code := runAGY([]string{"ingest", "--format", "bogus"}, &out, &diag); code == 0 {
		t.Fatal("invalid --format must fail")
	}
	if !strings.Contains(diag.String(), "agy ingest") && diag.Len() == 0 {
		t.Fatal("expected usage diagnostic")
	}
	diag.Reset()
	if code := runAGY([]string{"ingest", "--input", filepath.Join(t.TempDir(), "missing.jsonl")}, &out, &diag); code == 0 {
		t.Fatal("missing explicit --input must fail")
	}
}

func TestAGYIngestCommandRepeatableInputsAndDirectories(t *testing.T) {
	tmp := t.TempDir()
	sink := filepath.Join(tmp, "agy-capture")
	if err := os.MkdirAll(sink, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(sink, "jail-a.jsonl")
	f2 := filepath.Join(tmp, "jail-b.jsonl")
	l1 := `{"received_at":"2026-10-16T10:00:00Z","payload":{"model":{"id":"invented-model-x"},"quota":{"bucket-a":{"remaining_fraction":0.8,"reset_in_seconds":3600}},"conversation_id":"conv-1","context_window":{"total_input_tokens":10,"total_output_tokens":2}}}` + "\n"
	l2 := `{"received_at":"2026-10-16T10:01:00Z","payload":{"model":{"id":"invented-model-x"},"quota":{"bucket-a":{"remaining_fraction":0.6,"reset_in_seconds":3540}},"conversation_id":"conv-1","context_window":{"total_input_tokens":25,"total_output_tokens":7}}}` + "\n"
	if err := os.WriteFile(f1, []byte(l1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(l2), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	// Pass sink dir, duplicate f1 explicitly, and f2.
	if code := runAGY([]string{"ingest", "--input", sink, "--input", f1, "--input", f2}, &out, &diag); code != 0 {
		t.Fatalf("code=%d diag=%s", code, diag.String())
	}
	var res struct {
		QuotaEdges []struct {
			RemainingFraction *float64 `json:"remaining_fraction"`
		} `json:"quota_edges"`
		TokenDeltas []struct {
			Baseline   bool   `json:"baseline"`
			InputDelta *int64 `json:"input_delta"`
		} `json:"token_deltas"`
		Stats struct {
			Lines             int `json:"lines"`
			Parsed            int `json:"parsed"`
			DuplicatesSkipped int `json:"duplicates_skipped"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if res.Stats.Lines != 2 || res.Stats.Parsed != 2 || res.Stats.DuplicatesSkipped != 0 {
		t.Fatalf("expected deduplicated files without duplicate line counts: %+v", res.Stats)
	}
	if len(res.QuotaEdges) != 2 || len(res.TokenDeltas) != 2 || res.TokenDeltas[1].InputDelta == nil || *res.TokenDeltas[1].InputDelta != 15 {
		t.Fatalf("unexpected merged ingest output: %s", out.String())
	}
}

func TestAGYIngestCommandDefaultDiscoveryWithoutInput(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	ws := filepath.Join(tmp, "ws")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "xdg"))
	t.Setenv("TOKENBADGER_SESSION_ROOTS", home+string(os.PathListSeparator)+ws)

	// Empty discovery should succeed with zero lines.
	var emptyOut, emptyDiag bytes.Buffer
	if code := runAGY([]string{"ingest"}, &emptyOut, &emptyDiag); code != 0 {
		t.Fatalf("empty discovery failed: code=%d diag=%s", code, emptyDiag.String())
	}

	// Populate a shared sink log, a per-jail log, and a symlinked duplicate.
	shared := filepath.Join(home, "agy-capture", "shared.jsonl")
	perJail := filepath.Join(home, ".local", "share", "yolo-jail", "agents", "claude", "home", "jail-1", "agy-capture", "statusline.jsonl")
	dupLink := filepath.Join(ws, ".yolo", "unified-home", "agy-capture", "shared.jsonl")
	for _, p := range []string{shared, perJail, dupLink} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	l1 := `{"received_at":"2026-10-16T10:00:00Z","payload":{"model":{"id":"invented-model-x"},"quota":{"bucket-a":{"remaining_fraction":0.8,"reset_in_seconds":3600}},"conversation_id":"conv-1","context_window":{"total_input_tokens":10,"total_output_tokens":2}}}` + "\n"
	l2 := `{"received_at":"2026-10-16T10:02:00Z","payload":{"model":{"id":"invented-model-x"},"quota":{"bucket-a":{"remaining_fraction":0.5,"reset_in_seconds":3480}},"conversation_id":"conv-2","context_window":{"total_input_tokens":40,"total_output_tokens":5}}}` + "\n"
	if err := os.WriteFile(shared, []byte(l1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(perJail, []byte(l2), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, dupLink); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	if code := runAGY([]string{"ingest"}, &out, &diag); code != 0 {
		t.Fatalf("code=%d diag=%s", code, diag.String())
	}
	var res struct {
		QuotaEdges  []any `json:"quota_edges"`
		TokenDeltas []any `json:"token_deltas"`
		Stats       struct {
			Lines             int `json:"lines"`
			Parsed            int `json:"parsed"`
			DuplicatesSkipped int `json:"duplicates_skipped"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if res.Stats.Lines != 2 || res.Stats.Parsed != 2 || res.Stats.DuplicatesSkipped != 0 {
		t.Fatalf("unexpected stats (symlinked duplicate must be deduped): %+v", res.Stats)
	}
	if len(res.QuotaEdges) != 2 || len(res.TokenDeltas) != 2 {
		t.Fatalf("unexpected edges/deltas: %s", out.String())
	}
}

func TestAGYSeriesCommandEmitsSidescopeChartV1(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "code", "demo")
	tf := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(tf), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"created_at":"2026-12-07T15:00:00Z","input_tokens":2000000,"cache_read_tokens":5000000,"output_tokens":500000}` + "\n"
	if err := os.WriteFile(tf, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	profPath := filepath.Join(tmp, "profile.json")
	if err := os.WriteFile(profPath, []byte(`{"version":1,"workspaces":["`+ws+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))

	var out, diag bytes.Buffer
	code := runAGY([]string{
		"series",
		"--from", "2026-12-07T05:00:00Z",
		"--to", "2026-12-08T05:00:00Z",
		"--timezone", "America/New_York",
		"--profile", profPath,
	}, &out, &diag)
	if code != 0 {
		t.Fatalf("code=%d diag=%s", code, diag.String())
	}
	var payload struct {
		Version   string `json:"version"`
		Intervals []any  `json:"intervals"`
		Series    []struct {
			Dimensions map[string]string `json:"dimensions"`
			Metrics    map[string]struct {
				Values []string `json:"values"`
			} `json:"metrics"`
		} `json:"series"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if payload.Version != "sidescope-chart-v1" || len(payload.Intervals) != 1 || len(payload.Series) != 1 {
		t.Fatalf("unexpected payload: %s", out.String())
	}
	if payload.Series[0].Dimensions["project"] != "demo" || payload.Series[0].Metrics["uncached_mtok"].Values[0] != "2.500" {
		t.Fatalf("unexpected series: %+v", payload.Series[0])
	}

	diag.Reset()
	if bad := runAGY([]string{"series"}, &out, &diag); bad == 0 {
		t.Fatal("missing --from/--to must fail")
	}
}
