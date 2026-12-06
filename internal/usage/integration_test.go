package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func writeRows(t *testing.T, path string, rows ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	encoder := json.NewEncoder(&data)
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}
func claude(response, request string, output int) map[string]any {
	return map[string]any{"type": "assistant", "timestamp": "2026-10-08T12:00:00Z", "sessionId": "claude-session", "requestId": request, "cwd": "/untrusted/SECRET-cwd", "message": map[string]any{"role": "assistant", "id": response, "model": "global.anthropic.claude-opus-5-5", "content": "PRIVATE PROMPT TRANSCRIPT", "usage": map[string]any{"input_tokens": 2, "output_tokens": output, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0, "service_tier": "standard"}}}
}
func workspace(t *testing.T) (string, []collector.Root) {
	t.Helper()
	path := t.TempDir()
	if err := os.Mkdir(filepath.Join(path, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	roots, err := collector.Register([]string{path}, nil, path, "")
	if err != nil {
		t.Fatal(err)
	}
	return path, roots
}
func TestActualEmittedMetadataDedupeAllProviderTokensAndPublicPrivacy(t *testing.T) {
	path, inventory := workspace(t)
	history := filepath.Join(path, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, history, claude("msg_fixture_bedrock", "req-bedrock", 1), claude("msg_fixture_bedrock", "req-bedrock", 3), claude("msg_fixture_other", "req-non-bedrock", 4), claude("msg_fixture_unknown", "req-unknown", 5), claude("msg_fixture_invalidmodel", "req-invalid-model", 6), claude("msg_fixture_custom", "req-custom-endpoint", 7))
	fixture, err := os.ReadFile("../../engines/bedrock-spend/internal/spend/testdata/legacy-metadata-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(filepath.Dir(history), ".bedrock-spend/claude-v1/emitted.jsonl")
	if err := os.MkdirAll(filepath.Dir(journal), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 8, 15, 30, 0, 0, time.UTC)
	service := Start(context.Background(), inventory, Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite"), Interval: 20 * time.Millisecond, Now: func() time.Time { return now }})
	defer service.Close()
	// Actual staged SQL replacement on a busy filesystem can exceed the
	// fake-engine helper's four-second budget. Keep this fixture bounded, but
	// wait for committed publication rather than racing instrumented ingestion.
	out := awaitWithin(t, service, 30*time.Second, func(out Snapshot) bool {
		return out.Status == "ready" || out.Status == "failed" || out.Status == "unavailable"
	})
	if out.Status != "ready" {
		t.Fatal(out)
	}
	today := out.Windows.Today
	if today.Observed.Events != 5 || *today.Observed.Tokens.Input != 10 || *today.Observed.Tokens.Output != 25 {
		t.Fatal("duplicate snapshot counted or excluded provider tokens lost", today.Observed)
	}
	if today.Pricing.ExcludedEvents != 1 || today.Pricing.PricedEvents != 2 || today.Pricing.UnpricedEvents != 2 || today.Pricing.KnownCostUSD == "0" || today.Pricing.CostUSD != nil || !today.Pricing.Partial {
		t.Fatal(today.Pricing)
	}
	if len(today.ByWorkspace) != 1 || today.ByWorkspace[0].Key != path || len(today.ByAgent) != 1 || today.ByAgent[0].Key != "claude" {
		t.Fatal("workspace/harness not trusted", today)
	}
	data := string(service.JSON())
	for _, private := range []string{"PRIVATE PROMPT", "SECRET-cwd", "req-bedrock", "msg_fixture", "emitted.jsonl", "requestId", "sessionId", "raw_usage", "BillingMetadata"} {
		if strings.Contains(data, private) {
			t.Fatal("private engine field entered GET cache", private)
		}
	}
	// Append another persisted snapshot of the SAME response. Incremental selection
	// must replace its prior observation, not add another event or cumulative token sum.
	row := claude("msg_fixture_bedrock", "req-bedrock", 13)
	raw, _ := json.Marshal(row)
	file, err := os.OpenFile(history, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	file.Close()
	out = awaitWithin(t, service, 30*time.Second, func(out Snapshot) bool {
		return out.Status == "ready" && out.Windows.Today.Observed.Tokens.Output != nil && *out.Windows.Today.Observed.Tokens.Output == 35
	})
	if out.Windows.Today.Observed.Events != 5 {
		t.Fatal("incremental append was double counted", out)
	}
	// Rewriting to a smaller corpus must subtract removed requests even if every
	// request disappears. It must not keep stale projected events on a no-op tick.
	writeRows(t, history)
	out = awaitWithin(t, service, 30*time.Second, func(out Snapshot) bool { return out.Status == "ready" && out.Windows.Today.Observed.Events == 0 })
	if out.Windows.Today.Observed.Tokens.Input != nil {
		t.Fatal("empty rewrite became measured token zero")
	}
}
func TestConfiguredWorkspaceNotEmitterRootAndReusableCacheDoesNotAuthorizeOldInventory(t *testing.T) {
	a, inventoryA := workspace(t)
	b, inventoryB := workspace(t)
	database := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	writeRows(t, filepath.Join(a, ".yolo/home/claude/projects/source.jsonl"), claude("msg_a", "req-a", 7))
	accounting, err := bridge.Open(context.Background(), database, bridge.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounting.Update(context.Background(), WorkspaceConfig(inventoryA), false); err != nil {
		t.Fatal(err)
	}
	if err := accounting.Close(); err != nil {
		t.Fatal(err)
	}
	// The engine retains historical stale sources. Reusing owned cache must still
	// filter their selected provenance against the current host registrations.
	service := Start(context.Background(), inventoryB, Options{Database: database, Now: func() time.Time { return testNow }})
	defer service.Close()
	out := await(t, service, func(out Snapshot) bool { return out.Status != "loading" })
	if out.Windows != nil && (out.Windows.AllTime.Observed.Events != 0 || len(out.Windows.AllTime.ByWorkspace) != 0) {
		t.Fatal("prior inventory leaked into new workspace", out)
	}
	if strings.Contains(string(service.JSON()), a) || strings.Contains(string(service.JSON()), "SECRET-cwd") {
		t.Fatal("old/untrusted workspace path exposed")
	}
	if b == a {
		t.Fatal("fixture did not create distinct roots")
	}
}
