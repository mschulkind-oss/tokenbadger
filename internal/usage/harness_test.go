package usage

import (
	"testing"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
)

func TestKnownHistoricalHarnessAttributionIsPreserved(t *testing.T) {
	for _, harness := range []string{"pi", "claude", "codex", "opencode"} {
		t.Run(harness, func(t *testing.T) {
			record := event("selected", "safe-model", bridge.Tokens{Input: number(7)})
			record.Agent = harness
			facts, _ := prepare([]bridge.Event{record}, nil, roots())
			if len(facts) != 1 || facts[0].agent.key != harness {
				t.Fatalf("known safe historical harness discarded: %+v", facts)
			}
		})
	}
}

func TestFreeformHistoricalHarnessRemainsUnknown(t *testing.T) {
	record := event("selected", "safe-model", bridge.Tokens{})
	record.Agent = "PRIVATE TASK CONTENT"
	facts, _ := prepare([]bridge.Event{record}, nil, roots())
	if len(facts) != 1 || facts[0].agent.key != unknownKey || facts[0].agent.name != "Unknown harness" {
		t.Fatalf("freeform harness reached projection: %+v", facts)
	}
}
