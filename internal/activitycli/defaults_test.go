package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"os"
	"path/filepath"
	"testing"
)

func TestReportCommandDurableRestartAndCached(t *testing.T) {
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{t.TempDir()}, StateDir: filepath.Join(dir, "state"), Timezone: "UTC"}
	if e := config.Save(path, p); e != nil {
		t.Fatal(e)
	}
	// Creating the ledger belongs to serve or `ledger sync`, not report.
	if out, e := ledgerCLI(t, "sync", "--profile", path); e != nil {
		t.Fatal(e, out)
	}
	for _, cached := range []bool{false, true, true} {
		var out bytes.Buffer
		args := []string{"report", "--profile", path, "--format", "json"}
		if cached {
			args = append(args, "--cached")
		}
		if e := applicationCommand(context.Background(), args, &out); e != nil {
			t.Fatal(e)
		}
		var envelope map[string]any
		if e := json.Unmarshal(out.Bytes(), &envelope); e != nil {
			t.Fatal(e)
		}
		if envelope["version"] != float64(1) || envelope["quota"].(map[string]any)["status"] != "unavailable" {
			t.Fatal(envelope)
		}
	}
}
func TestCacheMaintenanceAndBadReportAreNonDestructive(t *testing.T) {
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{t.TempDir()}, StateDir: filepath.Join(dir, "state")}
	if e := config.Save(path, p); e != nil {
		t.Fatal(e)
	}
	for _, args := range [][]string{{"cache", "rebuild"}, {"report", "--cached"}, {"report", "--from", "2026-10-01T00:00:00Z"}, {"report", "--timezone", "invalid-zone"}, {"report", "--format", "invalid"}} {
		args = append(args, "--profile", path)
		if e := applicationCommand(context.Background(), args, &bytes.Buffer{}); e == nil {
			t.Fatal(args)
		}
	}
	if _, e := os.Stat(filepath.Join(p.StateDir, "usage.sqlite")); !os.IsNotExist(e) {
		t.Fatal("bad command created cache", e)
	}
}
func TestDeprecatedHistoryDBRejected(t *testing.T) {
	if e := run(context.Background(), []string{"--history-db", ":memory:"}); e == nil {
		t.Fatal("alternate cache accepted")
	}
}
