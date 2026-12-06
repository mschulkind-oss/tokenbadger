package spend

import (
	"path/filepath"
	"testing"
)

func TestRepairMetadataProgress(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	path := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v1/00000000000000000000000000000001.jsonl")
	writeRows(t, path, map[string]any{}, map[string]any{}, map[string]any{})
	state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
	if err != nil {
		t.Fatal(err)
	}
	if state.Complete || state.FilesPending < 1 {
		t.Fatal("metadata omitted from progress", state)
	}
}
func TestRepairV2Selection(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	path := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/00000000000000000000000000000001.jsonl")
	row := func(seq int, phase string, n int) map[string]any {
		return map[string]any{
			"schema_version": 2, "record_type": "inference_observation", "producer": map[string]any{"name": "claude-code-cloud-usage", "version": "2.0.0"},
			"writer_id": "00000000000000000000000000000001", "sequence": seq, "observation_id": "00000000000000000000000000000001:" + string(rune('0'+seq)), "operation_id": "local:00000000000000000000000000000002", "operation_id_origin": "producer-local", "source": "turn.step", "phase": phase, "captured_at": "2026-10-08T12:00:00.000Z",
			"identity":      map[string]any{"session": map[string]any{"state": "observed", "source": "runtime.session.id", "value": "s"}},
			"usage":         map[string]any{"state": "observed", "source_schema": "claude-mods-ModelUsage", "aggregation": "response-total", "mode": "cumulative", "unit": "token", "input_cache_inclusion": "excludes-read-and-write", "normalization": "runtime-defaults-omitted-counts-to-zero", "billing_completeness": "unknown", "counters": map[string]any{"input_tokens": n, "output_tokens": 2, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0}},
			"configuration": map[string]any{"bedrock": map[string]any{"state": "observed", "value": "on"}}}
	}
	writeRows(t, path, row(1, "stop", 1), row(2, "result", 3))
	for i := 0; i < 5; i++ {
		if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1}); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	err := e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.EvidenceRole == "independent-operation" {
			n++
			if val(r.Event.Tokens.Input) != 3 || r.Event.Provider != nil || r.Price.CostUSD != nil {
				t.Fatal("wrong operation or intent pricing", r)
			}
		}
		return nil
	})
	if err != nil || n != 1 {
		t.Fatal("v2 absent/duplicated", n, err)
	}
}
