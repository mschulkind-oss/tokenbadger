package usage

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestCachedReportNeverInitializes(t *testing.T) {
	db := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	_, _, err := ReadReport(context.Background(), nil, Options{Database: db})
	if err == nil {
		t.Fatal("missing cache accepted")
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Fatal("cached read created database")
	}
}
func TestRefreshRestartAndCachedReuse(t *testing.T) {
	workspace := t.TempDir()
	roots, err := collector.Register([]string{workspace}, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	options := Options{Database: db, Now: func() time.Time { return time.Now() }}
	state, err := Refresh(context.Background(), roots, options)
	if err != nil || !state.Complete {
		t.Fatalf("refresh %v %v", state, err)
	}
	before, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		_, state, err := ReadReport(context.Background(), roots, options)
		if err != nil || !state.Complete {
			t.Fatalf("read %v %v", state, err)
		}
	}
	after, _ := os.Stat(db)
	if !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("read changed cache")
	}
}
func TestRefreshRejectsSourceOverlap(t *testing.T) {
	workspace := t.TempDir()
	roots, _ := collector.Register([]string{workspace}, nil, "", "")
	_, err := Refresh(context.Background(), roots, Options{Database: filepath.Join(workspace, "usage.sqlite")})
	if err == nil {
		t.Fatal("source-overlapping state accepted")
	}
}

func TestLastUsefulProjectionRetainedOnFailure(t *testing.T) {
	s := &Service{}
	snapshot := Demo(time.Now())
	s.store(snapshot)
	s.markFailure()
	got := snapshotJSONForTest(t, s)
	if got.GeneratedAt == nil || got.Windows == nil || got.Status != "unavailable" {
		t.Fatal(got)
	}
}
func snapshotJSONForTest(t *testing.T, s *Service) Snapshot {
	t.Helper()
	var out Snapshot
	if e := json.Unmarshal(s.JSON(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}

func TestCachedConcurrentCancellationForeignAndRetention(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	db := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	o := Options{Database: db, Now: func() time.Time { return time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC) }}
	if _, e := Refresh(context.Background(), roots, o); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, _, e := ReadReport(context.Background(), roots, o)
			if e != nil || s.Windows.Today.Observed.Events != 1 {
				t.Error("concurrent cached report", s, e)
			}
		}()
	}
	wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := Refresh(ctx, roots, o); e == nil {
		t.Fatal("canceled refresh succeeded")
	}
	s, _, e := ReadReport(context.Background(), roots, o)
	if e != nil || s.Windows.Today.Observed.Events != 1 {
		t.Fatal("last data lost", s, e)
	}
	foreign := filepath.Join(t.TempDir(), "foreign.sqlite")
	body := []byte("foreign private content")
	if e = os.WriteFile(foreign, body, 0600); e != nil {
		t.Fatal(e)
	}
	o.Database = foreign
	if _, _, e = ReadReport(context.Background(), roots, o); e == nil {
		t.Fatal("foreign database accepted")
	}
	after, _ := os.ReadFile(foreign)
	if !bytes.Equal(body, after) {
		t.Fatal("foreign cache modified")
	}
}
