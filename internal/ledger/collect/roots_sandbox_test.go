package collect

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func TestHistoryRoots_DiscoversYoloSandboxSessions(t *testing.T) {
	// 1. Host-wide $XDG_DATA_HOME/yolo-jail/sandbox-sessions/<run-id>/
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)

	hostRun := filepath.Join(xdgData, "yolo-jail", "sandbox-sessions", "20261220-063900Z-1234-a1b2c3d4")
	hostPi := filepath.Join(hostRun, ".pi", "agent", "sessions")
	hostClaude := filepath.Join(hostRun, ".claude", "projects")
	if err := os.MkdirAll(hostPi, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hostClaude, 0o700); err != nil {
		t.Fatal(err)
	}
	metaJSON := `{"schema_version":1,"run_id":"20261220-063900Z-1234-a1b2c3d4","workdir":"/tmp/ephemeral-sandbox","outer_cwd":"/workspaces/demo-repo","home_mode":"empty"}`
	if err := os.WriteFile(filepath.Join(hostRun, "sandbox-meta.json"), []byte(metaJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Workspace-scoped <workspace>/.yolo/durable/sandbox-sessions/<run-id>/
	ws := t.TempDir()
	wsRun := filepath.Join(ws, ".yolo", "durable", "sandbox-sessions", "20261220-064000Z-5678-deadbeef")
	wsPi := filepath.Join(wsRun, ".pi", "agent", "sessions")
	if err := os.MkdirAll(wsPi, 0o700); err != nil {
		t.Fatal(err)
	}

	roots := HistoryRoots([]string{ws}, map[string][]string{
		"pi": {filepath.Join(t.TempDir(), ".pi", "agent", "sessions")},
	})

	found := map[string]Root{}
	for _, r := range roots {
		found[r.Path] = r
	}

	if r, ok := found[hostPi]; !ok || r.Harness != event.Pi || r.Workspace != "/workspaces/demo-repo" {
		t.Fatalf("host sandbox Pi root missing or wrong attribution: ok=%v root=%+v", ok, r)
	}
	if r, ok := found[hostClaude]; !ok || r.Harness != event.Claude || r.Workspace != "/workspaces/demo-repo" {
		t.Fatalf("host sandbox Claude root missing or wrong attribution: ok=%v root=%+v", ok, r)
	}
	if r, ok := found[wsPi]; !ok || r.Harness != event.Pi || r.Workspace != ws {
		t.Fatalf("workspace durable sandbox Pi root missing or wrong attribution: ok=%v root=%+v", ok, r)
	}
}

func TestSandboxSessionRootsBasePreventsSymlinkEscape(t *testing.T) {
	xdgData := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdgData)
	outside := t.TempDir()

	hostSandboxDir := filepath.Join(xdgData, "yolo-jail", "sandbox-sessions")
	hostAgentDir := filepath.Join(hostSandboxDir, "run-host", ".pi", "agent")
	if err := os.MkdirAll(hostAgentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostEscaped := filepath.Join(hostAgentDir, "sessions")
	if err := os.Symlink(outside, hostEscaped); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	ws := t.TempDir()
	wsAgentDir := filepath.Join(ws, ".yolo", "durable", "sandbox-sessions", "run-ws", ".pi", "agent")
	if err := os.MkdirAll(wsAgentDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wsEscaped := filepath.Join(wsAgentDir, "sessions")
	if err := os.Symlink(outside, wsEscaped); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	roots := HistoryRoots([]string{ws}, map[string][]string{
		"pi": {filepath.Join(t.TempDir(), ".pi", "agent", "sessions")},
	})

	byPath := map[string]Root{}
	for _, r := range roots {
		byPath[r.Path] = r
	}
	if r, ok := byPath[wsEscaped]; !ok || r.Base != ws {
		t.Fatalf("workspace sandbox root Base = %q, want %q (ok=%v)", r.Base, ws, ok)
	}
	if r, ok := byPath[hostEscaped]; !ok || r.Base != hostSandboxDir {
		t.Fatalf("host sandbox root Base = %q, want %q (ok=%v)", r.Base, hostSandboxDir, ok)
	}

	active, unresolved := resolveRoots(roots)
	for _, a := range active {
		if a.Path == wsEscaped || a.Path == hostEscaped {
			t.Fatalf("symlink-escaped sandbox root %q was accepted as active", a.Path)
		}
	}
	if !unresolved[wsEscaped] || !unresolved[hostEscaped] {
		t.Fatalf("expected both escaped roots in unresolved, got %v", unresolved)
	}
}
