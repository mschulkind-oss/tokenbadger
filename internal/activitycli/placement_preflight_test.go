package activitycli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
)

func TestPlacementPreflightProspectiveInventoryRoot(t *testing.T) {
	for _, flag := range []string{"--workspace", "--source-root"} {
		t.Run(flag, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			source := filepath.Join(home, "producer")
			state := filepath.Join(source, "cache")
			if flag == "--workspace" {
				state = filepath.Join(source, ".yolo", "home", "cache")
			}
			p := config.Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{}, StateDir: state}
			path := filepath.Join(home, "profile.json")
			if err := config.Save(path, p); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			err := applicationCommand(context.Background(), []string{"inventory", "add", flag, source, "--profile", path}, &out)
			if err == nil {
				t.Fatal("unsafe prospective root accepted")
			}
			if _, err := os.Lstat(state); !os.IsNotExist(err) {
				t.Fatalf("prospective rejection created producer state: %v", err)
			}
		})
	}
}

func TestPlacementPreflightDoesNotCreateProducerState(t *testing.T) {
	for _, kind := range []string{"native", "workspace", "collection"} {
		for _, command := range []string{"serve", "report", "rebuild", "inventory", "cached-report", "status"} {
			t.Run(kind+"/"+command, func(t *testing.T) {
				home := t.TempDir()
				t.Setenv("HOME", home)
				t.Setenv("CLAUDE_CONFIG_DIR", "")
				t.Setenv("TOKENBADGER_ACTIVITY_ROOT", "")
				producer := filepath.Join(home, "producer")
				if err := os.MkdirAll(producer, 0700); err != nil {
					t.Fatal(err)
				}
				p := config.Profile{Version: 1, CollectionPaths: []string{}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(producer, "cache"), Timezone: config.DefaultTimezone}
				switch kind {
				case "native":
					p.NativeRoots["claude"] = []string{producer}
				case "workspace":
					p.Workspaces = []string{producer}
					p.StateDir = filepath.Join(producer, ".yolo", "home", "cache")
				case "collection":
					p.CollectionPaths = []string{producer}
					p.StateDir = filepath.Join(producer, "child", ".pi", "cache")
				}
				profile := filepath.Join(home, "profile.json")
				if err := config.Save(profile, p); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				var err error
				var out bytes.Buffer
				switch command {
				case "serve":
					err = run(ctx, []string{"serve", "--profile", profile, "--listen", "127.0.0.1:0", "--quota-disabled"})
				case "report":
					err = applicationCommand(ctx, []string{"report", "--profile", profile, "--timeout", "100ms"}, &out)
				case "rebuild":
					err = applicationCommand(ctx, []string{"cache", "rebuild", "--force", "--profile", profile, "--timeout", "100ms"}, &out)
				case "inventory":
					err = applicationCommand(ctx, []string{"inventory", "add", "--workspace", home, "--profile", profile}, &out)
				case "cached-report":
					err = applicationCommand(ctx, []string{"report", "--cached", "--profile", profile}, &out)
				case "status":
					err = applicationCommand(ctx, []string{"cache", "status", "--profile", profile}, &out)
				}
				if err == nil {
					t.Fatal("prohibited producer placement accepted")
				}
				if _, e := os.Lstat(p.StateDir); !os.IsNotExist(e) {
					t.Fatalf("rejected placement created or touched state directory: %v (command error %v)", e, err)
				}
				if _, e := os.Lstat(filepath.Join(p.StateDir, "writer.lock")); !os.IsNotExist(e) {
					t.Fatalf("rejected placement created producer lock: %v", e)
				}
			})
		}
	}
}
