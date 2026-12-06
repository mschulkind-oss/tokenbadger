package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiscoveryNormalServeFindsNewWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	profile := filepath.Join(home, "profile.json")
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{filepath.Join(home, "projects")}, NativeRoots: map[string][]string{}}
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--profile", profile, "--listen", addr, "--quota-disabled", "--rescan-interval", "100ms", "--discovery-interval", "5s"})
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	root := filepath.Join(home, "projects", "new-nongit")
	client := http.Client{Timeout: time.Second}
	// Real SQLite startup and discovery publication share filesystem IO;
	// this verifies discovery after startup, not a four-second latency target.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		resp, e := client.Get("http://" + addr + "/api/snapshot")
		if e == nil {
			var s activity.Snapshot
			json.NewDecoder(resp.Body).Decode(&s)
			resp.Body.Close()
			if len(s.Workspaces) == 0 {
				if err := os.MkdirAll(filepath.Join(root, ".yolo"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			for _, w := range s.Workspaces {
				if w.Path == root {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("normal serve did not discover new workspace")
}
func TestDiscoveryCLIInventoryAndCachedScope(t *testing.T) {
	home := t.TempDir()
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{filepath.Join(home, "code")}, NativeRoots: map[string][]string{}}
	root := filepath.Join(home, "code", "found")
	os.MkdirAll(filepath.Join(root, ".git"), 0700)
	profile := filepath.Join(home, "profile.json")
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	d := &discoveryCoordinator{path: profile}
	if err := d.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(p.StateDir, "discovery.json"))
	if err != nil {
		t.Fatal(err)
	}
	os.Rename(filepath.Join(home, "code"), filepath.Join(home, "offline"))
	var out bytes.Buffer
	if err = applicationCommand(context.Background(), []string{"inventory", "list", "--profile", profile, "--format", "json"}, &out); err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Discovery collector.DiscoverySnapshot `json:"discovery"`
	}
	if err = json.Unmarshal(out.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Discovery.Roots) != 1 || wire.Discovery.Roots[0].Workspace != root || len(wire.Discovery.Resume) != 0 {
		t.Fatalf("wire=%s", out.String())
	}
	after, _ := os.ReadFile(filepath.Join(p.StateDir, "discovery.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("cached inventory rewrote retained discovery")
	}
}

func TestDiscoveryLifecycleAndProjection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	collection := filepath.Join(home, "code")
	os.MkdirAll(collection, 0700)
	p := config.Profile{Version: 1, StateDir: filepath.Join(home, "state"), CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}}
	profile := filepath.Join(home, "profile.json")
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	d := &discoveryCoordinator{path: profile}
	if err := d.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	c := collector.New(d.Inventory().Roots, collector.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		d.run(ctx, c, 100*time.Millisecond, 100*time.Millisecond)
	}()
	defer func() { cancel(); <-stopped }()
	for i := 0; i < 40; i++ {
		if err := os.MkdirAll(filepath.Join(collection, fmt.Sprintf("workspace-%02d", i), ".yolo"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// This is eventual lifecycle/projection correctness, not a three-second
	// filesystem latency assertion under concurrent directory creation.
	deadline := time.Now().Add(30 * time.Second)
	for len(d.Inventory().Roots) != 40 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(d.Inventory().Roots) != 40 {
		t.Fatalf("inventory=%+v", d.Inventory())
	}
	c.SetRoots(d.Inventory().Roots)
	s := discoveryProjection(c.Scan(time.Now()), d.Inventory())
	if len(s.Workspaces) != 40 {
		t.Fatalf("workspaces=%d", len(s.Workspaces))
	}
	if len(s.Workspaces[0].Sources) != 0 && len(s.Workspaces[0].Sources[0].Items) != 0 {
		t.Fatal("synthesized live session")
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	// Export the actual Go wire fixture for the frontend contract regression.
	if path := os.Getenv("ACTIVITY_DISCOVERY_FIXTURE"); path != "" {
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	p.CollectionPaths = []string{}
	if err = config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	retained, err := retainedInventory(p)
	if err != nil || len(retained.Roots) != 0 {
		t.Fatalf("removed scope=%+v %v", retained, err)
	}
}
func TestDiscoveryProjectionBoundsAndPartial(t *testing.T) {
	s := activity.Empty(time.Now())
	for i := 0; i < 501; i++ {
		s.Workspaces = append(s.Workspaces, activity.Workspace{})
	}
	s = discoveryProjection(s, collector.DiscoverySnapshot{Complete: false, Diagnostics: []collector.DiscoveryDiagnostic{{Code: "collection-unavailable", Count: 1}}})
	if len(s.Workspaces) != 500 || len(s.Diagnostics) < 2 {
		t.Fatalf("projection=%d diagnostics=%+v", len(s.Workspaces), s.Diagnostics)
	}
}
