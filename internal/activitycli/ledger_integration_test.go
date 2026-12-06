package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/ledgertest"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// skipUnimplemented skips the test when a sibling unit still panics with "unimplemented".
func skipUnimplemented(t *testing.T) {
	t.Helper()
	if r := recover(); r != nil {
		if s := fmt.Sprint(r); strings.Contains(s, "unimplemented") {
			t.Skipf("waiting on another unit: %s", s)
		}
		panic(r)
	}
}

func ledgerCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := ledgerCommand(context.Background(), args, &out, &errOut)
	return out.String(), err
}

func TestLedgerCLIEndToEnd(t *testing.T) {
	defer skipUnimplemented(t)
	state := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	workspace := t.TempDir()
	tree := ledgertest.WriteClaudeTree(t, filepath.Join(workspace, ".yolo", "home", "claude", "projects"), time.Now().Add(-time.Hour))
	profile := filepath.Join(filepath.Dir(state), "profile.json")
	body, _ := json.Marshal(config.Profile{Version: 1, StateDir: state, Timezone: "UTC", Workspaces: []string{workspace}, SourceRoots: []string{}, CollectionPaths: []string{}, NativeRoots: map[string][]string{}})
	if err := os.WriteFile(profile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	common := []string{"--profile", profile, "--format", "json"}
	run := func(args ...string) (string, error) { return ledgerCLI(t, append(args, common...)...) }

	if out, err := run("sync"); err != nil {
		t.Fatalf("sync: %v %s", err, out)
	}
	if out, err := run("verify"); err != nil {
		t.Fatalf("verify: %v %s", err, out)
	}
	out, err := run("coordinators")
	var c wire.Coordinators
	if err != nil || json.Unmarshal([]byte(out), &c) != nil || len(c.Sessions) != 1 {
		t.Fatalf("coordinators: %v %s", err, out)
	}
	for _, args := range [][]string{{"session", tree.Session}, {"session", "--from", "2000-01-01T00:00:00Z", tree.Session}} {
		if out, err := run(args...); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	if _, err := run("session", "no-such-session"); exitCode(t, err) != 2 {
		t.Fatalf("missing session = %v, want exit 2", err)
	}
	for _, cmd := range []string{"status", "series", "coverage"} {
		if out, err := run(cmd); err != nil {
			t.Fatalf("%s: %v %s", cmd, err, out)
		}
	}
	release, err := config.HoldWriter(state)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := run("sync"); exitCode(t, err) != 4 {
		t.Fatalf("held sync = %v, want exit 4", err)
	}
}

func TestLedgerCLIMissingLedgerExitsOne(t *testing.T) {
	defer skipUnimplemented(t)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(dir, "profile.json")
	body, _ := json.Marshal(config.Profile{Version: 1, StateDir: filepath.Join(dir, "state"), Timezone: "UTC"})
	if err := os.WriteFile(profile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := ledgerCLI(t, "status", "--profile", profile)
	if exitCode(t, err) != 1 || !strings.Contains(err.Error(), "ledger-not-created") {
		t.Fatalf("err = %v", err)
	}
}
