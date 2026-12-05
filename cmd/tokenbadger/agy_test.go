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
	if code := runAGY([]string{"ingest"}, &out, &diag); code == 0 {
		t.Fatal("missing --input must fail")
	}
	if !strings.Contains(diag.String(), "agy ingest") && diag.Len() == 0 {
		t.Fatal("expected usage diagnostic")
	}
}
