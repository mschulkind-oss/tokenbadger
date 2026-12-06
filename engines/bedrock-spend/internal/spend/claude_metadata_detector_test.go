package spend

import (
	"testing"
)

func TestClaudeMetadataDetectorRevalidation(t *testing.T) {
	check := func(t *testing.T, row map[string]any, wantProvider, wantEvidence, wantReason string) {
		t.Helper()
		flags := row["flags"].(map[string]string)
		endpoints := row["endpoint_overrides"].(map[string]string)
		p, e, r := metadataProvider(flags, endpoints)
		if str(p) != wantProvider || e != wantEvidence || str(r) != wantReason {
			t.Fatalf("detector %v %s %v", p, e, r)
		}
		row["provider"] = p
		row["provider_evidence"] = e
		row["provider_reason"] = r
		if _, code := parseClaudeMetadata([]byte(encode(row))); code != "" {
			t.Fatal(code)
		}
		row["provider"] = "amazon-bedrock"
		row["provider_evidence"] = "native-bedrock-env"
		row["provider_reason"] = nil
		if wantProvider != "amazon-bedrock" {
			if _, code := parseClaudeMetadata([]byte(encode(row))); code == "" {
				t.Fatal("dishonest proof accepted")
			}
		}
	}
	for _, backend := range metadataFlags[:7] {
		t.Run(backend, func(t *testing.T) {
			row := metadataFixture("s", "r", backend, 1)
			p, e, r := "", "unknown", "unsupported-backend"
			switch backend {
			case metadataFlags[0]:
				p, e, r = "amazon-bedrock", "native-bedrock-env", ""
			case metadataFlags[1]:
				p, e, r = "non-bedrock", "native-vertex-env", ""
			case metadataFlags[2]:
				p, e, r = "non-bedrock", "native-foundry-env", ""
			}
			check(t, row, p, e, r)
		})
	}
	for _, endpoint := range metadataEndpoints {
		t.Run(endpoint, func(t *testing.T) {
			row := metadataFixture("s", "r", metadataFlags[0], 1)
			row["endpoint_overrides"].(map[string]string)[endpoint] = "set"
			check(t, row, "", "unknown", "custom-endpoint")
		})
	}
	for _, state := range []string{"unset", "off", "invalid", "unreadable"} {
		t.Run(state, func(t *testing.T) {
			row := metadataFixture("s", "r", metadataFlags[0], 1)
			row["flags"].(map[string]string)[metadataFlags[0]] = state
			reason := "backend-unproven"
			if state == "invalid" {
				reason = "unrecognized-env"
			}
			if state == "unreadable" {
				reason = "env-read-failed"
			}
			check(t, row, "", "unknown", reason)
		})
	}
	for _, state := range []string{"on", "off", "invalid"} {
		row := metadataFixture("s", "r", metadataFlags[0], 1)
		row["flags"].(map[string]string)[metadataFlags[7]] = state
		check(t, row, "", "unknown", "host-managed")
	}
	row := metadataFixture("s", "r", metadataFlags[0], 1)
	row["flags"].(map[string]string)[metadataFlags[1]] = "on"
	check(t, row, "", "unknown", "conflicting-backends")
}
func TestClaudeMetadataStrictNullsAndIDDiagnostics(t *testing.T) {
	for _, key := range []string{"provider", "provider_reason"} {
		row := metadataFixture("s", "r", "", 1)
		row[key] = ""
		if _, code := parseClaudeMetadata([]byte(encode(row))); code == "" {
			t.Fatal("empty equals null", key)
		}
	}
	row := metadataFixture("s", "r", metadataFlags[0], 1)
	row["session_id"] = nil
	row["telemetry_model"] = nil
	row["diagnostics"] = []string{"model-invalid", "session-id-missing"}
	if _, code := parseClaudeMetadata([]byte(encode(row))); code != "" {
		t.Fatal(code)
	}
	row["diagnostics"] = []string{"session-id-missing", "model-invalid"}
	if _, code := parseClaudeMetadata([]byte(encode(row))); code == "" {
		t.Fatal("unsorted")
	}
}
