package spend

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// This preserves the published v1 example independently of backplane checkout
// paths. The enclosing repository checks the live brief and its dispatch mirror.
func TestCloudUsageHandoffExample(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("testdata", "cloud-usage-v1-example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatal(err)
	}
	keys := []string{"schema_version", "record_type", "producer", "writer_id", "sequence", "captured_at", "session_id", "request_id", "telemetry_model", "provider", "provider_evidence", "provider_reason", "requested_model", "route", "tier", "flags", "endpoint_overrides", "diagnostics"}
	if len(row) != len(keys) {
		t.Fatalf("expected %d fields, got %d", len(keys), len(row))
	}
	for _, key := range keys {
		if _, ok := row[key]; !ok {
			t.Fatalf("missing field %s", key)
		}
	}
	for key, want := range map[string]string{"schema_version": "1", "record_type": `"request"`, "producer": `"claude-code"`, "provider": `"amazon-bedrock"`, "provider_evidence": `"native-bedrock-env"`, "provider_reason": "null", "requested_model": "null", "route": "null", "tier": "null", "diagnostics": "[]"} {
		if string(row[key]) != want {
			t.Fatalf("%s: got %s, want %s", key, row[key], want)
		}
	}
	for key, want := range map[string]int{"flags": 8, "endpoint_overrides": 9} {
		var states map[string]string
		if err := json.Unmarshal(row[key], &states); err != nil || len(states) != want {
			t.Fatalf("%s: invalid or incomplete map: %v", key, err)
		}
	}
	var flags map[string]string
	if err := json.Unmarshal(row["flags"], &flags); err != nil {
		t.Fatal(err)
	}
	if flags["CLAUDE_CODE_USE_BEDROCK"] != "on" || flags["CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST"] != "unset" {
		t.Fatal("example must carry the stated Bedrock configuration evidence")
	}
	var endpoints map[string]string
	if err := json.Unmarshal(row["endpoint_overrides"], &endpoints); err != nil {
		t.Fatal(err)
	}
	for _, state := range endpoints {
		if state != "unset" {
			t.Fatal("example must not claim native evidence with an endpoint override")
		}
	}
}
