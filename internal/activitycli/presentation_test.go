package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/usage"
)

func TestInventoryAndCachePresentationFormats(t *testing.T) {
	dir := t.TempDir()
	workspace := filepath.Join(dir, "workspace")
	profile := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, StateDir: filepath.Join(dir, "state"), CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{workspace}, Timezone: config.DefaultTimezone}
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	roots, err := collector.Register(p.Workspaces, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	inventory := collector.DiscoverySnapshot{Version: 1, Roots: roots, Complete: false, Diagnostics: []collector.DiscoveryDiagnostic{{Code: "discovery-partial", Count: 1}}}
	if err = config.SaveDiscovery(p.StateDir, inventory); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(p.StateDir, "usage.sqlite")
	engine, err := bridge.Open(context.Background(), database, bridge.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err = engine.Close(); err != nil {
		t.Fatal(err)
	}
	cacheBefore, err := os.ReadFile(database)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(p.StateDir, "discovery.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"inventory", "cache"} {
		for _, format := range []string{"default", "human", "json"} {
			t.Run(command+"/"+format, func(t *testing.T) {
				action := "list"
				if command == "cache" {
					action = "status"
				}
				args := []string{command, action, "--profile", profile}
				if format != "default" {
					args = append(args, "--format", format)
				}
				var out bytes.Buffer
				if err := applicationCommand(context.Background(), args, &out); err != nil {
					t.Fatal(err)
				}
				if format == "json" {
					var row map[string]any
					if err := json.Unmarshal(out.Bytes(), &row); err != nil {
						t.Fatal(err)
					}
					if row["discovery"] == nil {
						t.Fatal("JSON lost retained discovery", row)
					}
					return
				}
				if json.Valid(out.Bytes()) {
					t.Fatal("human format emitted JSON", out.String())
				}
				for _, want := range []string{"Timezone: America/New_York", p.StateDir, "Discovery: partial", "discovery-partial: 1"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("missing %q in %s", want, out.String())
					}
				}
				if command == "inventory" && !strings.Contains(out.String(), workspace) {
					t.Fatal("human inventory lost workspace", out.String())
				}
				if command == "cache" && !strings.Contains(out.String(), "Last successful update: never") {
					t.Fatal("absent success presented as success", out.String())
				}
			})
		}
	}
	var override bytes.Buffer
	if err := applicationCommand(context.Background(), []string{"cache", "status", "--profile", profile, "--timezone", "UTC"}, &override); err != nil || !strings.Contains(override.String(), "Timezone: UTC") {
		t.Fatal("timezone override", err, override.String())
	}
	after, err := os.ReadFile(filepath.Join(p.StateDir, "discovery.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("presentation rewrote discovery", err)
	}
	cacheAfter, err := os.ReadFile(database)
	if err != nil || !bytes.Equal(cacheBefore, cacheAfter) {
		t.Fatal("read-only presentation changed cache", err)
	}
}

func TestCacheHumanProgressAndTimezone(t *testing.T) {
	zone, err := config.Zone(config.DefaultTimezone)
	if err != nil {
		t.Fatal(err)
	}
	winter := time.Date(2026, 1, 1, 5, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 1, 4, 0, 0, 0, time.UTC)
	if got := humanCacheTime(&winter, zone); got != "2026-01-01 00:00:00 EST" {
		t.Fatal(got)
	}
	var out bytes.Buffer
	cache := &usage.Cache{Phase: "failed", Stale: true, UpdatedAt: &summer, FilesCompleted: 2, FilesPending: 8728, BytesCommitted: 198085, Diagnostics: []usage.Diagnostic{{Code: "unreadable-directory", Count: 1}}}
	if err := writeCacheHuman(&out, config.Profile{StateDir: "/owned/state"}, zone, cache, collector.DiscoverySnapshot{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Cache: failed (complete=false, stale=true)", "Files: 2 completed, 8728 pending", "Committed bytes: 198085", "Last successful update: never", "Last update: 2026-07-01 00:00:00 EDT", "unreadable-directory: 1", "do not establish cache corruption"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
}

func TestInventoryHumanPreservesAllRoots(t *testing.T) {
	inventory := collector.DiscoverySnapshot{Complete: true, NativeRoots: map[string][]string{"pi": {"/native/pi"}, "claude": {"/native/claude"}}}
	for i := 0; i < 41; i++ {
		inventory.Roots = append(inventory.Roots, collector.Root{Kind: collector.WorkspaceRegistration, Workspace: filepath.Join("/collection", strings.Repeat("x", i+1))})
	}
	inventory.Roots = append(inventory.Roots, collector.Root{Kind: collector.ActivityRegistration, Path: "/activity-only"})
	var out bytes.Buffer
	if err := writeInventoryHuman(&out, config.Profile{}, time.UTC, inventory); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Workspaces (41):", inventory.Roots[40].Workspace, "Activity-only roots (1):", "/activity-only", "/native/pi", "/native/claude"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out.String())
		}
	}
	if strings.Index(out.String(), "claude:") > strings.Index(out.String(), "pi:") {
		t.Fatal("native root order is unstable")
	}
}

func TestCacheRebuildHumanFormat(t *testing.T) {
	dir := t.TempDir()
	profile := filepath.Join(dir, "profile.json")
	p := config.Profile{Version: 1, StateDir: filepath.Join(dir, "state"), CollectionPaths: []string{}, NativeRoots: map[string][]string{}, Workspaces: []string{t.TempDir()}}
	if err := config.Save(profile, p); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := applicationCommand(context.Background(), []string{"cache", "rebuild", "--force", "--profile", profile, "--timeout", "5s"}, &out); err != nil {
		t.Fatal(err)
	}
	if json.Valid(out.Bytes()) || !strings.Contains(out.String(), "Cache: ready") {
		t.Fatal("human rebuild emitted wrong format", out.String())
	}
}

func TestInvalidFormatRejectedBeforeEffects(t *testing.T) {
	for _, args := range [][]string{{"inventory", "list"}, {"inventory", "add", "--workspace", "/unused"}, {"cache", "status"}, {"cache", "rebuild", "--force"}, {"report"}} {
		dir := t.TempDir()
		profile := filepath.Join(dir, "profile.json")
		state := filepath.Join(dir, "state")
		p := config.Profile{Version: 1, StateDir: state, CollectionPaths: []string{}, NativeRoots: map[string][]string{}}
		if err := config.Save(profile, p); err != nil {
			t.Fatal(err)
		}
		before, _ := os.ReadFile(profile)
		args = append(args, "--profile", profile, "--format", "invalid", "--timeout", "50ms")
		var out bytes.Buffer
		err := applicationCommand(context.Background(), args, &out)
		if err == nil || err.Error() != "format must be human or json" {
			t.Errorf("%v: expected format rejection, got %v", args, err)
		}
		after, _ := os.ReadFile(profile)
		if !bytes.Equal(before, after) {
			t.Errorf("invalid format changed profile: %v", args)
		}
		if _, err := os.Stat(state); !os.IsNotExist(err) {
			t.Errorf("invalid format created state: %v (%v)", args, err)
		}
	}
}
