package usage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRepairRebuildRejectsForeignLinkedAndUnsafeState(t *testing.T) {
	_, roots := workspace(t)
	dir := filepath.Join(t.TempDir(), "owned")
	os.Mkdir(dir, 0700)
	base := filepath.Join(dir, "usage.sqlite")
	body := []byte("foreign data")
	os.WriteFile(base, body, 0600)
	o := Options{Database: base}
	if _, e := Rebuild(context.Background(), roots, o); e == nil {
		t.Fatal("foreign state accepted")
	}
	after, _ := os.ReadFile(base)
	if string(after) != string(body) {
		t.Fatal("foreign state changed")
	}
	os.Remove(base)
	target := filepath.Join(t.TempDir(), "target")
	os.WriteFile(target, body, 0600)
	os.Symlink(target, base)
	if _, e := Rebuild(context.Background(), roots, o); e == nil {
		t.Fatal("linked state accepted")
	}
	os.Remove(base)
	os.Chmod(dir, 0755)
	if _, e := Rebuild(context.Background(), roots, o); e == nil {
		t.Fatal("unsafe state permissions accepted")
	}
}
func TestRepairPublicationCrashStageCleanup(t *testing.T) {
	_, roots := workspace(t)
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite")}
	if _, e := Rebuild(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	g, e := readGeneration(filepath.Join(dir, "usage-current.json"))
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(WorkspaceConfig(roots))
	sum := sha256.Sum256(b)
	g.Inventory = hex.EncodeToString(sum[:])
	if e = writeGeneration(filepath.Join(dir, "usage-stage.json"), g); e != nil {
		t.Fatal(e)
	}
	if _, e = Rebuild(context.Background(), roots, o); e != nil {
		t.Fatal("publication crash stage prevents next rebuild", e)
	}
}
func TestRepairRebuildCheckpointResumeAndSafety(t *testing.T) {
	path, roots := workspace(t)
	history := filepath.Join(path, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, history, claude("one", "one", 1), claude("two", "two", 2), claude("three", "three", 3))
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite"), Batch: bridge.AdvanceOptions{MaxLines: 1}}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.OnProgress = func(s bridge.UpdateState) {
		snapshot, _, err := ReadReport(context.Background(), roots, o)
		if err != nil || snapshot.Windows.AllTime.Observed.Events != 3 {
			t.Error("active cached reader lost old projection during rebuild", snapshot, err)
		}
		cancel()
	}
	if _, e := Rebuild(ctx, roots, o); e == nil {
		t.Fatal("canceled rebuild published")
	}
	g, e := readGeneration(filepath.Join(dir, "usage-stage.json"))
	if e != nil {
		t.Fatal("stage not retained", e)
	}
	active, _ := ownedDatabase(roots, o)
	if active != o.Database {
		t.Fatal("old generation replaced")
	}
	o.OnProgress = nil
	if _, e = Rebuild(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	active, _ = ownedDatabase(roots, o)
	if filepath.Base(active) != g.Database {
		t.Fatal("did not resume same stage")
	}
	bad := filepath.Join(dir, "usage-current.json")
	if e = os.WriteFile(bad, []byte(`{"version":1,"database":"../source.sqlite"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = ownedDatabase(roots, o); e == nil {
		t.Fatal("manifest traversal accepted")
	}
	if _, e = Rebuild(context.Background(), roots, o); e == nil {
		t.Fatal("unsafe rebuild accepted")
	}
}
func TestRepairServicePublishesCachedBeforeWriterAndBatchProgress(t *testing.T) {
	path, roots := workspace(t)
	rows := []map[string]any{}
	for i := 0; i < 20; i++ {
		row := claude("msg", "req", i+1)
		rows = append(rows, row)
	}
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), rows...)
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite"), Batch: bridge.AdvanceOptions{MaxLines: 1}, Interval: time.Hour, Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	ctx, cancel := context.WithCancel(context.Background())
	o.OnProgress = func(state bridge.UpdateState) { cancel() }
	Refresh(ctx, roots, o)
	o.OnProgress = nil
	unlock, e := config.Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	s := Start(context.Background(), roots, o)
	snapshot := snapshotJSONForTest(t, s)
	if snapshot.GeneratedAt == nil || snapshot.Cache == nil || snapshot.Cache.Complete {
		t.Fatal("cached startup hidden", snapshot)
	}
	s.Close()
	unlock()
	before := snapshot.Cache.BytesCommitted
	progress := make(chan bridge.UpdateState, 1)
	release := make(chan struct{})
	o.OnProgress = func(state bridge.UpdateState) {
		select {
		case progress <- state:
		default:
		}
		<-release
	}
	s = Start(context.Background(), roots, o)
	defer s.Close()
	defer close(release)
	select {
	case state := <-progress:
		snapshot = snapshotJSONForTest(t, s)
		if snapshot.Cache == nil || snapshot.Cache.Complete || snapshot.Cache.BytesCommitted <= before || snapshot.Cache.BytesCommitted != state.BytesCommitted {
			t.Fatal("batch progress hidden", snapshot, state)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("batch progress callback absent")
	}
}
func TestRepairActualEmittedIndependentEvidence(t *testing.T) {
	path, roots := workspace(t)
	data, e := os.ReadFile("../../engines/bedrock-spend/internal/spend/testdata/cloud-v2-emitted.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	journal := filepath.Join(path, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl")
	os.MkdirAll(filepath.Dir(journal), 0700)
	if e = os.WriteFile(journal, data, 0600); e != nil {
		t.Fatal(e)
	}
	o := Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite"), Now: func() time.Time { return time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC) }}
	if _, e = Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	s, _, e := ReadReport(context.Background(), roots, o)
	if e != nil {
		t.Fatal(e)
	}
	w := s.Windows.AllTime
	if w.Observed.Events != 0 || w.IndependentEvidence.Operations != 18 || w.IndependentEvidence.SummaryRecords != 10 || w.IndependentEvidence.DiagnosticRecords != 6 {
		b, _ := json.Marshal(w)
		t.Fatal(string(b))
	}
	if w.Pricing.KnownCostUSD != "0" {
		t.Fatal("independent cost added")
	}
}
