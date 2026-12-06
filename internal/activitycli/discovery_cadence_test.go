package activitycli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

type tracedEvent struct {
	name   string
	extra  map[string]int64
	failed bool
}

func cadenceFixture(t *testing.T) (d *discoveryCoordinator, collection, statePath string, events *[]tracedEvent, writes *int) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	collection = filepath.Join(home, "code")
	if err := os.MkdirAll(collection, 0700); err != nil {
		t.Fatal(err)
	}
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}}
	profile := filepath.Join(home, "profile.json")
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	events, writes = &[]tracedEvent{}, new(int)
	d = &discoveryCoordinator{path: profile}
	d.onTrace = func(e bridge.TraceEvent, extra map[string]int64) {
		*events = append(*events, tracedEvent{e.Event, extra, e.Err != nil})
	}
	d.save = func(dir string, s collector.DiscoverySnapshot) error {
		*writes++
		return config.SaveDiscovery(dir, s)
	}
	return d, collection, filepath.Join(p.StateDir, "discovery.json"), events, writes
}

func TestUnchangedDiscoveryPassDoesNotRewriteState(t *testing.T) {
	d, collection, state, _, writes := cadenceFixture(t)
	ctx := context.Background()
	if err := d.refresh(ctx); err != nil || *writes != 1 {
		t.Fatal(err, *writes)
	}
	first, _ := os.Stat(state)
	if err := d.refresh(ctx); err != nil || *writes != 1 {
		t.Fatal("unchanged pass wrote", err, *writes)
	}
	again, _ := os.Stat(state)
	if !os.SameFile(first, again) || !first.ModTime().Equal(again.ModTime()) {
		t.Fatal("state file replaced")
	}
	if err := os.MkdirAll(filepath.Join(collection, "new", ".yolo"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.refresh(ctx); err != nil || *writes != 2 || len(d.Inventory().Roots) != 1 {
		t.Fatal("changed pass did not write", err, *writes)
	}
}

func TestFailedDiscoveryWriteIsRetried(t *testing.T) {
	d, _, _, _, writes := cadenceFixture(t)
	fail := true
	d.save = func(dir string, s collector.DiscoverySnapshot) error {
		*writes++
		if fail {
			return errors.New("disk full")
		}
		return config.SaveDiscovery(dir, s)
	}
	if err := d.refresh(context.Background()); err == nil {
		t.Fatal("write failure hidden")
	}
	fail = false
	if err := d.refresh(context.Background()); err != nil || *writes != 2 {
		t.Fatal(err, *writes)
	}
	if err := d.refresh(context.Background()); err != nil || *writes != 2 {
		t.Fatal(err, *writes)
	}
}

func TestUnchangedPassesEmitNothingAndAreCounted(t *testing.T) {
	d, collection, _, events, _ := cadenceFixture(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		if err := d.refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(*events) != 2 || (*events)[0].name != "discovery.started" || (*events)[1].name != "discovery.finished" || (*events)[1].extra != nil {
		t.Fatalf("events=%v", *events)
	}
	if d.unchangedPasses() != 3 {
		t.Fatal(d.unchangedPasses())
	}
	os.MkdirAll(filepath.Join(collection, "new", ".yolo"), 0700)
	if err := d.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if len(*events) != 4 || (*events)[2].extra["unchangedPasses"] != 3 || (*events)[3].extra["unchangedPasses"] != 3 {
		t.Fatalf("events=%v", *events)
	}
	// A new workspace's first retained-membership diagnostic settles on the following pass.
	if err := d.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	settled, total := len(*events), d.unchangedPasses()
	if err := d.refresh(ctx); err != nil || len(*events) != settled || d.unchangedPasses() != total+1 {
		t.Fatal(err, len(*events), d.unchangedPasses())
	}
}

func TestFailedDiscoveryPassIsAlwaysReported(t *testing.T) {
	d, _, _, events, _ := cadenceFixture(t)
	d.save = func(string, collector.DiscoverySnapshot) error { return errors.New("disk full") }
	for i := 0; i < 2; i++ {
		_ = d.refresh(context.Background())
	}
	if len(*events) != 4 || !(*events)[1].failed || !(*events)[3].failed {
		t.Fatalf("events=%v", *events)
	}
}

func TestDiscoveryLoopUsesDiscoveryInterval(t *testing.T) {
	d, _, _, _, _ := cadenceFixture(t)
	if err := d.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := collector.New(d.Inventory().Roots, collector.Options{})
	var delays []time.Duration
	ctx, cancel := context.WithCancel(context.Background())
	d.wait = func(_ context.Context, delay time.Duration) bool {
		delays = append(delays, delay)
		if len(delays) == 3 {
			cancel()
			return false
		}
		return true
	}
	d.run(ctx, c, time.Minute, 2*time.Second)
	if len(delays) != 3 || delays[0] != time.Minute || delays[1] != time.Minute {
		t.Fatal(delays)
	}
}

func TestPartialDiscoveryContinuesAtResumeInterval(t *testing.T) {
	d, _, _, _, _ := cadenceFixture(t)
	d.snapshot = collector.DiscoverySnapshot{Version: 1, Resume: []string{"{}"}}
	d.progressed = true
	c := collector.New(nil, collector.Options{})
	var delays []time.Duration
	d.wait = func(_ context.Context, delay time.Duration) bool {
		delays = append(delays, delay)
		return len(delays) < 2
	}
	d.run(context.Background(), c, time.Minute, 2*time.Second)
	if len(delays) != 2 || delays[0] != 2*time.Second {
		t.Fatal(delays)
	}
}

// cappedQueueFixture mirrors the host state: a full resume queue whose entries all fan out.
func cappedQueueFixture(t *testing.T, leaves int) (*discoveryCoordinator, string, *[]tracedEvent, *int) {
	t.Helper()
	d, collection, state, events, writes := cadenceFixture(t)
	for _, dir := range []string{"wide/a", "wide/b", "leaf"} {
		if err := os.MkdirAll(filepath.Join(collection, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	var seed collector.DiscoverySnapshot
	seed, err := config.ReadDiscovery(filepath.Dir(state))
	if err != nil {
		t.Fatal(err)
	}
	seed.Complete = false
	seed.Diagnostics = []collector.DiscoveryDiagnostic{{Code: "discovery-partial", Count: 1}, {Code: "discovery-queue-limit", Count: 1}}
	seed.Resume = nil
	for i := 0; i < 16384-leaves; i++ {
		seed.Resume = append(seed.Resume, fmt.Sprintf(`{"Collection":%q,"Relative":"%swide"}`, collection, strings.Repeat("./", i%97)))
	}
	for i := 0; i < leaves; i++ {
		seed.Resume = append(seed.Resume, fmt.Sprintf(`{"Collection":%q,"Relative":"leaf"}`, collection))
	}
	if err = config.SaveDiscovery(filepath.Dir(state), seed); err != nil {
		t.Fatal(err)
	}
	d2 := &discoveryCoordinator{path: d.path, onTrace: d.onTrace, save: d.save}
	*events, *writes = nil, 0
	return d2, state, events, writes
}

func TestNoProgressPassKeepsDiscoveryInterval(t *testing.T) {
	d, _, _, _, _ := cadenceFixture(t)
	d.snapshot = collector.DiscoverySnapshot{Version: 1, Resume: []string{"{}"}}
	d.progressed = false
	var delays []time.Duration
	d.wait = func(_ context.Context, delay time.Duration) bool { delays = append(delays, delay); return false }
	d.run(context.Background(), collector.New(nil, collector.Options{}), time.Minute, 2*time.Second)
	if len(delays) != 1 || delays[0] != time.Minute {
		t.Fatal(delays)
	}
}

func TestFullQueueDrainsFindsNewShallowWorkspaceAndWritesQueueSparingly(t *testing.T) {
	d, state, events, writes := cappedQueueFixture(t, 0)
	collection := d.mustCollection(t)
	now := time.Now()
	d.now = func() time.Time { return now }
	ctx := context.Background()
	if err := d.refresh(ctx); err != nil || !d.progressed {
		t.Fatal(err, d.progressed)
	}
	if *writes != 0 || len(*events) != 2 {
		t.Fatal("queue-only pass wrote or logged", *writes, *events)
	}
	if err := os.MkdirAll(filepath.Join(collection, "zzz-new", ".yolo"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.refresh(ctx); err != nil || *writes != 1 || len(d.Inventory().Roots) != 1 {
		t.Fatal("new shallow workspace not found and persisted", err, *writes)
	}
	now = now.Add(6 * time.Minute)
	before := *writes
	if err := d.refresh(ctx); err != nil || *writes != before+1 {
		t.Fatal("queue not persisted after the interval", err, *writes)
	}
	on, _ := config.ReadDiscovery(filepath.Dir(state))
	if len(on.Resume) == 0 || len(on.Resume) > 16384 {
		t.Fatal(len(on.Resume))
	}
}

func (d *discoveryCoordinator) mustCollection(t *testing.T) string {
	t.Helper()
	p, err := config.Load(d.path)
	if err != nil {
		t.Fatal(err)
	}
	return p.CollectionPaths[0]
}
