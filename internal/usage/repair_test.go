package usage

import (
	"context"
	"github.com/mschulkind-oss/bedrock-spend/bridge"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRepairGenerationDoesNotOverrideWrongCacheIdentity(t *testing.T) {
	_, roots := workspace(t)
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite")}
	if _, e := Rebuild(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	o.Database = filepath.Join(dir, "other.sqlite")
	if _, _, e := ReadReport(context.Background(), roots, o); e == nil {
		t.Fatal("wrong cache silently resolved active generation")
	}
}
func TestRepairBusyWriterIsNotIngestionFailure(t *testing.T) {
	_, roots := workspace(t)
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite"), Interval: time.Hour}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	unlock, e := config.Lock(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	s := Start(context.Background(), roots, o)
	defer s.Close()
	time.Sleep(50 * time.Millisecond)
	snapshot := snapshotJSONForTest(t, s)
	if snapshot.Status != "ready" || snapshot.Cache.Phase != "ready" {
		t.Fatal("writer contention became ingestion failure", snapshot.Status, snapshot.Cache)
	}
}
func TestRepairRepeatedFailureRetainsBoundedUsefulProjection(t *testing.T) {
	s := &Service{}
	s.store(Demo(time.Now()))
	for i := 0; i < 200; i++ {
		s.markFailure()
	}
	snapshot := snapshotJSONForTest(t, s)
	if snapshot.Windows == nil || len(snapshot.Diagnostics) > 2 {
		t.Fatal("failure diagnostics grow or discard useful data", len(snapshot.Diagnostics))
	}
}
func TestRepairCacheFreshnessSanitizedCounts(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	c := CacheProjection(bridge.UpdateState{Phase: "failed", Complete: true, LastSuccessAt: &old, Diagnostics: []bridge.Diagnostic{{Code: "unreadable-source", Count: 7, Path: "PRIVATE", Offset: 14}, {Code: "unreadable-source", Count: 2}, {Code: "/PRIVATE", Count: 1}}}, now, time.Minute)
	if !c.Stale || c.Diagnostics[1].Code != "unreadable-source" || c.Diagnostics[1].Count != 9 {
		t.Fatal(c)
	}
}
func TestRepairRangeAndCache(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	now := time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC)
	o := Options{Database: filepath.Join(t.TempDir(), "owned", "usage.sqlite"), Now: func() time.Time { return now }}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	from := now.Add(-time.Hour)
	o.From = &from
	o.To = &now
	s, _, e := ReadReport(context.Background(), roots, o)
	if e != nil {
		t.Fatal(e)
	}
	if !s.RangeOnly || s.Windows != nil || len(s.Daily) != 0 || s.Cache == nil {
		t.Fatal("bounded query advertises unrelated windows", s)
	}
}
func TestRepairRebuildRetainsReadersAndJournal(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	dir := filepath.Join(t.TempDir(), "owned")
	o := Options{Database: filepath.Join(dir, "usage.sqlite")}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	reader, e := bridge.OpenReadOnly(context.Background(), o.Database)
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	journal := filepath.Join(dir, "quota-journal")
	os.WriteFile(journal, []byte("preserve"), 0600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = Rebuild(ctx, roots, o); e == nil {
		t.Fatal("canceled rebuild published")
	}
	if _, e = os.Stat(o.Database); e != nil {
		t.Fatal(e)
	}
	state, e := Rebuild(context.Background(), roots, o)
	if e != nil || !state.Complete {
		t.Fatal(state, e)
	}
	active, e := ownedDatabase(roots, o)
	if e != nil || active == o.Database {
		t.Fatal("generation not published", active, e)
	}
	if _, e = reader.CacheState(context.Background()); e != nil {
		t.Fatal("old reader invalidated", e)
	}
	b, _ := os.ReadFile(journal)
	if string(b) != "preserve" {
		t.Fatal("journal altered")
	}
	if _, e = Rebuild(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
}
func TestRepairEvidenceDisjoint(t *testing.T) {
	w := newWindow(time.Unix(0, 0), time.Now())
	stamp := time.Now().Add(-time.Second)
	f := fact{stamp: &stamp}
	d := diagnosticCounts{}
	amount := "0.125"
	if e := w.addEvidence(bridge.UsageRow{EvidenceRole: "independent-operation", ClientCostUSD: &amount}, f, d); e != nil {
		t.Fatal(e)
	}
	r := w.result()
	if r.Observed.Events != 0 || r.IndependentEvidence.Operations != 1 || r.ClientCost.KnownUSD != "0.125" {
		t.Fatal(r)
	}
}
