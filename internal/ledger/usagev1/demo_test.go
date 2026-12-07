package usagev1

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDemoContractAndFixtureParity(t *testing.T) {
	now := time.Date(2026, 10, 9, 5, 14, 9, 255992668, time.UTC)
	snap := Demo(now)

	if snap.Version != 1 {
		t.Fatalf("Version = %d, want 1", snap.Version)
	}
	if snap.Mode != "demo" {
		t.Fatalf("Mode = %q, want %q", snap.Mode, "demo")
	}
	if snap.Status != "ready" {
		t.Fatalf("Status = %q, want %q", snap.Status, "ready")
	}
	if snap.Timezone != "UTC" {
		t.Fatalf("Timezone = %q, want %q", snap.Timezone, "UTC")
	}
	if snap.CoverageComplete {
		t.Fatal("CoverageComplete = true, want false")
	}
	if snap.GeneratedAt == nil || !snap.GeneratedAt.Equal(now) {
		t.Fatalf("GeneratedAt = %v, want %v", snap.GeneratedAt, now)
	}
	if len(snap.Diagnostics) != 1 || snap.Diagnostics[0].Code != "history-demo-synthetic" || snap.Diagnostics[0].Count != 1 {
		t.Fatalf("Diagnostics = %+v, want [{Code:history-demo-synthetic Count:1}]", snap.Diagnostics)
	}
	if snap.Windows == nil {
		t.Fatal("Windows = nil, want non-nil")
	}
	if len(snap.Daily) != 7 {
		t.Fatalf("len(Daily) = %d, want 7", len(snap.Daily))
	}

	gotRaw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal(Demo): %v", err)
	}

	// Verify v1 JSON shape has expected top-level keys and non-null arrays/maps.
	var decoded map[string]any
	if err := json.Unmarshal(gotRaw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	for _, key := range []string{"version", "mode", "status", "generatedAt", "timezone", "coverageComplete", "coverageNote", "pricingScope", "undatedEvents", "diagnostics", "windows", "daily"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing top-level JSON key %q", key)
		}
	}

	// Compare against the frontend demo fixture generated at the exact same timestamp.
	fixturePath := filepath.Join("..", "..", "..", "frontend", "src", "test", "fixtures", "usage-demo.json")
	fixtureBytes, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	var wantCompact bytes.Buffer
	if err := json.Compact(&wantCompact, fixtureBytes); err != nil {
		t.Fatalf("json.Compact fixture: %v", err)
	}
	if !bytes.Equal(gotRaw, wantCompact.Bytes()) {
		t.Fatalf("Demo(now) JSON differs from %s\ngot:  %s\nwant: %s", fixturePath, gotRaw, wantCompact.Bytes())
	}
}

func TestDemoMidnightEdgeCase(t *testing.T) {
	now := time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)
	snap := Demo(now)

	if snap.Mode != "demo" || snap.Status != "ready" {
		t.Fatalf("unexpected mode/status: %q/%q", snap.Mode, snap.Status)
	}
	if snap.Windows == nil {
		t.Fatal("Windows = nil")
	}
	if len(snap.Daily) != 7 {
		t.Fatalf("len(Daily) = %d, want 7", len(snap.Daily))
	}
	if snap.Windows.Today.Observed.Events != 0 {
		t.Fatalf("Today.Observed.Events = %d, want 0 at midnight", snap.Windows.Today.Observed.Events)
	}
	if snap.Windows.Today.ByModel == nil || snap.Windows.Today.ByAgent == nil || snap.Windows.Today.ByWorkspace == nil {
		t.Fatal("expected non-nil group slices for empty window")
	}
	if snap.Windows.Today.Observed.Writes == nil || snap.Windows.Today.Pricing.Reasons == nil {
		t.Fatal("expected non-nil maps for empty window")
	}
}

func TestDemoMakesNoDiskWrites(t *testing.T) {
	sandbox := t.TempDir()
	for _, env := range []string{"HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_HOME", "TMPDIR"} {
		t.Setenv(env, sandbox)
	}

	_ = Demo(time.Now())

	entries, err := os.ReadDir(sandbox)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", sandbox, err)
	}
	if len(entries) != 0 {
		t.Fatalf("Demo wrote %d entries to sandbox %s: %+v", len(entries), sandbox, entries)
	}
}
