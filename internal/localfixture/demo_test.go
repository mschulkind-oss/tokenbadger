package localfixture

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDemoResultDeterministicAndClean(t *testing.T) {
	now := time.Date(2026, 12, 7, 16, 0, 0, 0, time.UTC)
	a := DemoResult(now)
	b := DemoResult(now)

	if len(a.Observations) < 100 {
		t.Fatalf("expected >=100 demo observations, got %d", len(a.Observations))
	}
	if len(a.WorkflowAgents) < 10 {
		t.Fatalf("expected >=10 demo workflow agents, got %d", len(a.WorkflowAgents))
	}
	if len(a.SDKObservations) < 10 {
		t.Fatalf("expected >=10 demo sdk observations, got %d", len(a.SDKObservations))
	}
	if len(a.Coverage) < 4 {
		t.Fatalf("expected >=4 demo coverage entries, got %d", len(a.Coverage))
	}

	rawA, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("marshal a: %v", err)
	}
	rawB, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal b: %v", err)
	}
	if string(rawA) != string(rawB) {
		t.Fatal("DemoResult is not deterministic for a fixed timestamp")
	}

	s := strings.ToLower(string(rawA))
	for _, forbidden := range []string{"/home/matt", "/users/matt", "agent-activity", "swarf"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("DemoResult contains forbidden personal string %q", forbidden)
		}
	}

	subs := DemoSubscriptions(now)
	if len(subs) < 3 {
		t.Fatalf("expected >=3 demo subscriptions, got %d", len(subs))
	}
}
