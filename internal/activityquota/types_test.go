package activityquota

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSnapshotAndObservationMarshalExactNullKeys(t *testing.T) {
	s := Initial("live", "loading")
	if len(s.Accounts) != 0 || s.Accounts == nil || s.Diagnostics == nil {
		t.Fatalf("initial collections must be empty arrays: %+v", s)
	}
	s.Accounts = append(s.Accounts, Account{Provider: "claude", AccountKey: "claude-source", AccountLabel: "Claude credential source 1", Identity: "unverified", Coverage: "missing_credentials", Freshness: "unknown"})
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err = json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schemaVersion", "mode", "status", "generatedAt", "accounts", "diagnostics", "retention"} {
		if _, ok := object[key]; !ok {
			t.Errorf("snapshot key %s absent", key)
		}
	}
	var accounts []map[string]json.RawMessage
	if err = json.Unmarshal(object["accounts"], &accounts); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"provider", "accountKey", "accountLabel", "identity", "coverage", "freshness", "latest", "current", "previous", "nextAttemptAt"} {
		if _, ok := accounts[0][key]; !ok {
			t.Errorf("account key %s absent", key)
		}
	}
	for _, key := range []string{"latest", "current", "previous", "nextAttemptAt"} {
		if string(accounts[0][key]) != "null" {
			t.Errorf("unknown %s should be null: %s", key, accounts[0][key])
		}
	}
	now := time.Date(2026, 10, 9, 12, 0, 0, 123456789, time.UTC)
	o := Observation{SchemaVersion: 1, ID: "run-1", RunID: "run", Provider: "claude", AccountKey: "claude-source", AccountLabel: "Claude credential source 1", Identity: "unverified", StartedAt: now, ObservedAt: now, NextAttemptAt: now, Status: "ok", Windows: []Window{{ID: "five_hour", Label: "5-hour"}}, Edges: []Edge{}}
	data, err = json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schemaVersion", "id", "runId", "provider", "accountKey", "accountLabel", "identity", "startedAt", "observedAt", "previousSuccessAt", "status", "httpStatus", "retryAfterSeconds", "nextAttemptAt", "durationSeconds", "windows", "extraUsage", "edges"} {
		if _, ok := object[key]; !ok {
			t.Errorf("observation key %s absent", key)
		}
	}
	for _, key := range []string{"previousSuccessAt", "httpStatus", "retryAfterSeconds", "extraUsage"} {
		if string(object[key]) != "null" {
			t.Errorf("unknown %s should be null: %s", key, object[key])
		}
	}
	var windows []map[string]json.RawMessage
	if err = json.Unmarshal(object["windows"], &windows); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "label", "utilizationPercent", "resetsAt", "available", "limit", "remaining", "unit", "reported"} {
		if _, ok := windows[0][key]; !ok {
			t.Errorf("window key %s absent", key)
		}
	}
	for _, key := range []string{"utilizationPercent", "resetsAt", "available", "limit", "remaining", "unit", "reported"} {
		if string(windows[0][key]) != "null" {
			t.Errorf("unknown window %s should be null: %s", key, windows[0][key])
		}
	}
	for _, key := range []string{"allowancePercentOfWeekly", "usedPercentOfWeekly"} {
		if _, ok := windows[0][key]; ok {
			t.Errorf("optional window key %s must be omitted when unset", key)
		}
	}
	var old Window
	if err = json.Unmarshal([]byte(`{"id":"five_hour","label":"5-hour","utilizationPercent":1}`), &old); err != nil || old.AllowancePercentOfWeekly != nil {
		t.Errorf("old window line: %v %+v", err, old)
	}
}
