package collector

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
)

// These are actual adapter/writer outputs from synthetic inputs, not hand-written
// lookalike publications. The pack's tests independently regenerate them.
func TestEmittedPackFixturesInteroperateWithRegisteredCollector(t *testing.T) {
	for _, harness := range []string{"pi", "claude"} {
		t.Run(harness, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "pack", "fixtures", "synthetic-"+harness+".json"))
			if err != nil {
				t.Fatal(err)
			}
			publication, err := activity.Parse(data)
			if err != nil {
				t.Fatalf("emitted fixture rejected: %v", err)
			}
			root := privateRoot(t)
			if err := os.WriteFile(filepath.Join(root.Path, publication.Producer.ID+".json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			c := newCollector(root)
			snapshot := c.Scan(publication.ObservedAt)
			if len(snapshot.Workspaces) != 1 || len(snapshot.Workspaces[0].Sources) != 1 {
				t.Fatalf("fixture not collected: %+v", snapshot)
			}
			workspace := snapshot.Workspaces[0]
			source := workspace.Sources[0]
			if workspace.ID != root.Workspace || workspace.Name != root.Name || source.Harness != harness || source.Freshness != "fresh" {
				t.Fatalf("registration or freshness drift: %+v", workspace)
			}
			if len(source.Items) != len(publication.Items) || source.Omitted != publication.Omitted || source.Capabilities != publication.Capabilities {
				t.Fatalf("emitted topology/coverage changed: %+v", source)
			}
			mainIdle, activeChild := false, false
			for _, item := range source.Items {
				mainIdle = mainIdle || item.ID == "main" && item.State == "idle"
				activeChild = activeChild || item.ParentID != nil && item.State == "running"
			}
			if !mainIdle || !activeChild {
				t.Fatal("idle parent with running child not preserved")
			}
			stale := c.Scan(publication.ObservedAt.Add(time.Minute)).Workspaces[0].Sources[0]
			if stale.Freshness != "stale" {
				t.Fatalf("old fixture not explicitly stale: %+v", stale)
			}
			for _, item := range stale.Items {
				if item.State == "running" {
					return // Staleness did not manufacture completion.
				}
			}
			t.Fatal("staleness erased all observed active states")
		})
	}
}

func TestEmittedFixtureUnknownContentsNeverReachProjection(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "pack", "fixtures", "synthetic-pi.json"))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	const canary = "PRIVATE_CONTENT_MUST_NOT_REACH_BROWSER"
	wire["prompt"] = canary
	wire["toolResult"] = map[string]any{"command": canary, "output": canary}
	producer := wire["producer"].(map[string]any)
	producer["workspace"] = "/" + canary
	producer["name"] = canary
	wire["items"].([]any)[0].(map[string]any)["taskDescription"] = canary
	data, err = json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	publication, err := activity.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	root := privateRoot(t)
	if err := os.WriteFile(filepath.Join(root.Path, publication.Producer.ID+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(newCollector(root).Scan(publication.ObservedAt))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), canary) {
		t.Fatal("producer freeform content or workspace authority reached public projection")
	}
}
