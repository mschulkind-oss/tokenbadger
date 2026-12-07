package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"path/filepath"
	"testing"
)

func TestRepairForcedRebuildCLI(t *testing.T) {
	t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "")
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{t.TempDir()}, StateDir: filepath.Join(dir, "state"), Timezone: "UTC"}
	if e := config.Save(profile, p); e != nil {
		t.Fatal(e)
	}
	if out, e := ledgerCLI(t, "sync", "--profile", profile); e != nil {
		t.Fatal(e, out)
	}
	for _, args := range [][]string{{"cache", "rebuild", "--force", "--format", "json"}, {"cache", "status", "--format", "json"}, {"report", "--cached", "--format", "json"}} {
		var out bytes.Buffer
		args = append(args, "--profile", profile)
		if e := applicationCommand(context.Background(), args, &out); e != nil {
			t.Fatal(args, e)
		}
		var row map[string]any
		if e := json.Unmarshal(out.Bytes(), &row); e != nil {
			t.Fatal(e)
		}
		if args[0] == "report" {
			s := row["usage"].(map[string]any)
			if s["rangeOnly"] != true || s["windows"] != nil {
				t.Fatal("range misleading", s)
			}
		}
	}
}
