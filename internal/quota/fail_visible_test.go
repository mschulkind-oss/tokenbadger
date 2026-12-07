package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewTracker_CorruptStateFailsVisibly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": "`+dir+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "quota_state.json"), []byte("{not-json"), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewTracker(reg, nil, nil); err == nil || !strings.Contains(err.Error(), "quota_state.json") {
		t.Fatalf("expected error naming quota_state.json, got: %v", err)
	}
}

func TestLoadRegistryStrict_MissingAndCorruptFailVisibly(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_config.json")

	if _, err := LoadRegistryStrict(cfgPath); err == nil || !strings.Contains(err.Error(), "quota_config.json") {
		t.Fatalf("expected missing-config error naming quota_config.json, got: %v", err)
	}

	if err := os.WriteFile(cfgPath, []byte("{corrupt"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistryStrict(cfgPath); err == nil || !strings.Contains(err.Error(), "quota_config.json") {
		t.Fatalf("expected corrupt-config error naming quota_config.json, got: %v", err)
	}
}

func TestTracker_FailedGapWriteSurfacesInTickSummary(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": "`+dir+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Make quota_gaps.jsonl a directory so appendGap fails.
	if err := os.MkdirAll(filepath.Join(dir, "quota_gaps.jsonl"), 0755); err != nil {
		t.Fatal(err)
	}

	prober := &MockProber{Snapshots: map[string]*QuotaSnapshot{}}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatalf("Tick returned unexpected error: %v", err)
	}
	sum := tr.LastTickSummary()
	if len(sum.GapWriteErrors) == 0 {
		t.Fatalf("expected GapWriteErrors in LastTickSummary, got %+v", sum)
	}

	// Verify tick_summary in quota_probe_debug.jsonl also surfaces gap_write_errors.
	f, err := os.Open(tr.ProbeDebugLogPath())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var found bool
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var rec ProbeDebugRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err == nil && rec.Kind == ProbeDebugKindTickSummary {
			if len(rec.GapWriteErrors) > 0 && !rec.Success {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected tick_summary in quota_probe_debug.jsonl with gap_write_errors and success=false")
	}
}

type bulkOnlyMockProber struct {
	snaps []*QuotaSnapshot
}

func (b *bulkOnlyMockProber) Probe(_ context.Context, _ *Plan) (*QuotaSnapshot, error) {
	return nil, ErrUnsupportedPlan
}

func (b *bulkOnlyMockProber) ProbeAll(_ context.Context) ([]*QuotaSnapshot, error) {
	return b.snaps, nil
}

func TestTracker_UnknownProbeVendorRecordsTelemetryWithoutSynthesizingPlan(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": "`+dir+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	prober := &bulkOnlyMockProber{
		snaps: []*QuotaSnapshot{
			{
				Plan:          "mystery-vendor",
				Timestamp:     time.Now().UTC(),
				UsedPercent:   25,
				WindowMinutes: 300,
				Source:        "ai-usagebar",
			},
		},
	}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}

	if _, ok := reg.Get("mystery-vendor"); ok {
		t.Fatal("unknown probe vendor must not synthesize a plan in registry")
	}
	if _, ok := tr.CurrentSnapshots()["mystery-vendor"]; ok {
		t.Fatal("unknown probe vendor must not be stored in LastSnapshots")
	}

	data, err := os.ReadFile(tr.TelemetryLogPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mystery-vendor") {
		t.Fatalf("expected telemetry log to name unknown source mystery-vendor, got: %s", string(data))
	}
}

func TestTracker_NoQuotaEdgesLogTxtCreated(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "quota_config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"durable_dir": "`+dir+`"}`), 0644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewTracker(reg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = tr.appendEdge(&EdgeRecord{
		Plan:         "openai-codex",
		FromPercent:  10,
		ToPercent:    12,
		DeltaPercent: 2,
		StartTime:    time.Now().UTC().Add(-30 * time.Second),
		EndTime:      time.Now().UTC(),
		DurationSecs: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "quota_edges.log")); !os.IsNotExist(err) {
		t.Fatalf("expected quota_edges.log not to be created, stat err=%v", err)
	}
}
