package main

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// A window-switch edge must be classified as a switch (not multi_step burn)
// and carry the headline window identity to the wire.
func TestFormatEdgeItem_WindowSwitchClassification(t *testing.T) {
	e := &quota.EdgeRecord{
		Plan: "antigravity", FromPercent: 2, ToPercent: 31, DeltaPercent: 29,
		StartTime:    time.Date(2026, 10, 17, 4, 24, 20, 0, time.UTC),
		EndTime:      time.Date(2026, 10, 17, 4, 24, 50, 0, time.UTC),
		WindowSwitch: true, HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: "configured",
	}
	item := formatEdgeItem(e, 1)
	if item.StepClassification != "window_switch" {
		t.Fatalf("classification = %q, want window_switch", item.StepClassification)
	}
	if !item.WindowSwitch || item.HeadlineWindowLabel != "Claude & GPT OSS" || item.HeadlineWindowRule != "configured" {
		t.Fatalf("switch identity not carried to the wire: %+v", item)
	}
}
