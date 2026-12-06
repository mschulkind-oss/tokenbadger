package usage

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestCommittedProgressKeepsWindowsWithoutPrematureReady(t *testing.T) {
	path, roots := workspace(t)
	writeRows(t, filepath.Join(path, ".yolo/home/claude/projects/a.jsonl"), claude("msg", "req", 4))
	publishing := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	var once sync.Once
	read := func(ctx context.Context, _ []collector.Root, _ Options) (Snapshot, bridge.UpdateState, error) {
		out := Initial("live", "ready")
		out.Windows = &Windows{Today: Window{Observed: Observed{Events: 42}}}
		if calls.Add(1) > 1 {
			once.Do(func() { close(publishing) })
			select {
			case <-release:
			case <-ctx.Done():
				return Snapshot{}, bridge.UpdateState{}, ctx.Err()
			}
			out.Windows.Today.Observed.Events = 1
		}
		return out, bridge.UpdateState{}, nil
	}
	service := startDurableWithReader(context.Background(), roots, Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite"), Interval: time.Hour}, read)
	defer service.Close()
	select {
	case <-publishing:
	case <-time.After(30 * time.Second):
		t.Fatal("publication was not reached")
	}
	got := snapshotJSONForTest(t, service)
	if got.Windows == nil || got.Windows.Today.Observed.Events != 42 {
		t.Fatalf("retained usage disappeared before publication: %+v", got)
	}
	if got.Status == "ready" {
		t.Fatal("old usage windows advertised as ready before publication")
	}
	if got.Cache == nil || !got.Cache.Complete {
		t.Fatal("committed accounting progress was not disclosed")
	}
	close(release)
	awaitWithin(t, service, 30*time.Second, func(out Snapshot) bool {
		return out.Status == "ready" && out.Windows != nil && out.Windows.Today.Observed.Events == 1
	})
}
