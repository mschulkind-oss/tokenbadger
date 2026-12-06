package usage

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestDurablePublicationNeverHoldsIngestionWriterLock(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	database := filepath.Join(t.TempDir(), "state", "usage.sqlite")
	var locked, reads atomic.Int32
	read := func(ctx context.Context, roots []collector.Root, o Options) (Snapshot, bridge.UpdateState, error) {
		reads.Add(1)
		unlock, err := config.Lock(filepath.Dir(database))
		if errors.Is(err, config.ErrWriterBusy) {
			locked.Add(1)
		} else if err != nil {
			return Snapshot{}, bridge.UpdateState{}, err
		} else {
			unlock()
		}
		return Initial("live", "ready"), bridge.UpdateState{}, nil
	}
	completed := make(chan struct{})
	var once sync.Once
	service := startDurableWithReader(context.Background(), roots, Options{
		Database: database, Interval: time.Hour,
		OnProgress: func(state bridge.UpdateState) {
			if state.Complete {
				once.Do(func() { close(completed) })
			}
		},
	}, read)
	select {
	case <-completed:
	case <-time.After(30 * time.Second):
		service.Close()
		t.Fatal("ingestion did not complete")
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if reads.Load() < 2 {
		t.Fatal("publication was not exercised")
	}
	if got := locked.Load(); got != 0 {
		t.Fatalf("%d report publications ran while ingestion owned the writer lock", got)
	}
}
