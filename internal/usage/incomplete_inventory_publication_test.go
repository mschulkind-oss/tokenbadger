package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestDurableIncompleteInventoryDoesNotPublishReady(t *testing.T) {
	root, roots := workspace(t)
	database := filepath.Join(t.TempDir(), "owned", "usage.sqlite")
	writeRows(t, filepath.Join(root, ".yolo/home/claude/projects/session.jsonl"), claude("priced-response", "req-bedrock", 3))
	metadata, err := os.ReadFile("../../engines/bedrock-spend/internal/spend/testdata/legacy-metadata-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	metadataPath := filepath.Join(root, ".yolo/home/claude/projects/.bedrock-spend/claude-v1/emitted.jsonl")
	if err := os.MkdirAll(filepath.Dir(metadataPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(metadataPath, metadata, 0600); err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC) }
	options := Options{Database: database, Interval: time.Hour, Now: now}
	service := Start(context.Background(), roots, options)
	baseline := awaitWithin(t, service, 30*time.Second, func(snapshot Snapshot) bool {
		return snapshot.Status == "ready" || snapshot.Status == "failed" || snapshot.Status == "unavailable"
	})
	if baseline.Status != "ready" || baseline.Cache == nil || !baseline.Cache.Complete || baseline.Windows == nil || baseline.Windows.AllTime.Observed.Events != 1 || baseline.Windows.AllTime.Pricing.Partial || baseline.Windows.AllTime.Pricing.CostUSD == nil {
		_ = service.Close()
		t.Fatalf("fixture must establish a complete, fully priced retained report: %+v", baseline)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}

	unlock, err := config.Lock(filepath.Dir(database))
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	partial := collector.DiscoverySnapshot{
		Version: 1, Roots: roots, Complete: false,
		Diagnostics: []collector.DiscoveryDiagnostic{{Code: "collection-unavailable", Count: 1}},
	}
	options.Inventory = func() collector.DiscoverySnapshot { return partial.Clone() }
	options.OnTrace = func(event bridge.TraceEvent) {
		if event.Event == "writer-lock.started" {
			close(entered)
			<-release
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	incomplete := Start(ctx, roots, options)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		cancel()
		unlock()
		close(release)
		_ = incomplete.Close()
		t.Fatal("incomplete publication test did not reach the writer boundary")
	}
	got := snapshotJSONForTest(t, incomplete)
	if got.Status == "ready" || got.Cache == nil || got.Cache.Complete || !got.Cache.Stale || got.Windows == nil || got.Windows.AllTime.Observed.Events != 1 || !got.Windows.AllTime.Pricing.Partial || got.Windows.AllTime.Pricing.CostUSD != nil {
		cancel()
		unlock()
		close(release)
		_ = incomplete.Close()
		t.Fatalf("incomplete inventory was published as ready or lost useful partial totals: %+v", got)
	}
	if !hasDiagnostic(got.Diagnostics, "discovery-incomplete") || !hasDiagnostic(got.Diagnostics, "collection-unavailable") {
		cancel()
		unlock()
		close(release)
		_ = incomplete.Close()
		t.Fatalf("partial discovery diagnostics were not published: %+v", got.Diagnostics)
	}
	cancel()
	unlock()
	close(release)
	if err := incomplete.Close(); err != nil {
		t.Fatal(err)
	}
}

func hasDiagnostic(diagnostics []Diagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code && diagnostic.Count > 0 {
			return true
		}
	}
	return false
}
