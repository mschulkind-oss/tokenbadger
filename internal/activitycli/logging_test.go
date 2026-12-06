package activitycli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestServeWritesPrivateDiagnostics(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, StateDir: filepath.Join(dir, "state"), CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{t.TempDir()}}
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--profile", profile, "--listen", "127.0.0.1:0", "--quota-disabled"})
	}()
	path := filepath.Join(p.StateDir, "diagnostics", "events.jsonl")
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for ready := false; !ready; {
		select {
		case <-ctx.Done():
			cancel()
			<-done
			t.Fatal("daemon did not start listening")
		case <-tick.C:
			data, _ := os.ReadFile(path)
			ready = strings.Contains(string(data), "serve.listening")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("serve did not retain diagnostic logs", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal("invalid diagnostic JSON", err)
		}
		if row["runId"] == nil || row["pid"] == nil || row["at"] == nil {
			t.Fatal("missing process/time correlation", row)
		}
	}
	for _, event := range []string{"serve.started", "discovery.finished", "ledger-open", "serve.listening", "serve.stopped"} {
		if !strings.Contains(string(data), event) {
			t.Errorf("missing %s in %s", event, data)
		}
	}
	if _, err := os.Lstat(filepath.Join(p.StateDir, "usage.sqlite")); !os.IsNotExist(err) {
		t.Fatal("serve created usage.sqlite", err)
	}
	for _, path := range []string{filepath.Dir(path), path} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("diagnostics are not private", path, err)
		}
	}
}
