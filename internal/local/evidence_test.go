package local

import (
	"encoding/json"
	"fmt"
	"testing"
)

func evidenceRecord(id, phase string) string {
	return fmt.Sprintf(`{"schemaVersion":1,"recordKind":"workflow_request_observation","source":"pi-dynamic-workflows","accountingRole":"request_evidence","recordId":"%s-%s","observationId":"%s","phase":"%s","granularity":"sdk_stream_invocation","sdkInvocationId":"inv-%s","sessionId":"private-session","requestedProvider":"deepseek","requestedModel":"deepseek-v4.1-flash","outcome":"success","usage":{"input":{"value":10,"status":"sdk_normalized"},"output":{"value":20,"status":"sdk_normalized"},"cacheRead":{"value":null,"status":"unknown"},"reasoning":{"value":0,"status":"sdk_normalized"}},"timing":{"processClockId":"private-clock","startedAtUtc":"2026-10-03T00:00:00Z","startedAtMonotonicMs":100,"startBoundary":"sdk_stream_invocation","completedOffsetMs":1000,"completionBoundary":"sdk_stream_result"},"transportLink":{"activation":"disabled"}}`, id, phase, id, phase, id)
}
func TestCommittedSDKEvidenceRegression(t *testing.T) {
	p, h := journalFixture(t, []string{`{"set":{"runId":"r","agents":[]}}`, `{"objects":{"requestObservations":{"set":{"a":` + evidenceRecord("one", "started") + `,"b":` + evidenceRecord("one", "closed") + `}}}}`})
	_ = p
	r := Scan(Options{Homes: []Home{h}, NoDefaults: true})
	b, _ := json.Marshal(r)
	var decoded map[string]json.RawMessage
	json.Unmarshal(b, &decoded)
	var rows []map[string]any
	json.Unmarshal(decoded["sdk_observations"], &rows)
	if len(rows) != 1 || rows[0]["pairing"] != "paired" {
		t.Fatalf("committed SDK evidence omitted or counted twice: %s", b)
	}
	if _, has := rows[0]["reasoning_settings"]; has {
		t.Fatalf("reasoning_settings must be absent when unobserved, got %v", rows[0]["reasoning_settings"])
	}
}
