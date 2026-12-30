package config

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func TestResolveHomePaths(t *testing.T) {
	tmp := t.TempDir()
	ws1 := filepath.Join(tmp, "ws1")
	ws2 := filepath.Join(tmp, "ws2")
	realHost := filepath.Join(tmp, "real-host-agy")
	linkHost := filepath.Join(tmp, "link-host-agy")
	for _, d := range []string{ws1, ws2, realHost} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHost, linkHost); err != nil {
		t.Fatal(err)
	}

	argsLog := filepath.Join(tmp, "args.log")
	countLog := filepath.Join(tmp, "count.log")
	script := filepath.Join(tmp, "fake-resolver.sh")
	body := `#!/bin/sh
echo "call" >> "` + countLog + `"
printf '%s\n' "$@" > "` + argsLog + `"
cat <<EOF
{"schema_version":1,"paths":[
  {"workspace":"` + ws1 + `","home_rel":".gemini/antigravity-cli","host_path":"` + linkHost + `"},
  {"workspace":"` + ws2 + `","home_rel":".local/state/tillr/agy-home/.gemini/antigravity-cli","host_path":"` + realHost + `"}
]}
EOF
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	failScript := filepath.Join(tmp, "fail-resolver.sh")
	if err := os.WriteFile(failScript, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	badSchemaScript := filepath.Join(tmp, "bad-schema.sh")
	if err := os.WriteFile(badSchemaScript, []byte("#!/bin/sh\necho '{\"schema_version\":2,\"paths\":[{\"workspace\":\"x\",\"home_rel\":\".gemini\",\"host_path\":\"/tmp/x\"}]}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	resolvers := []string{
		filepath.Join(tmp, "does-not-exist-binary"),
		failScript,
		badSchemaScript,
		script + " resolve-home-path",
	}
	got := ResolveHomePaths(
		context.Background(),
		resolvers,
		[]string{ws1, ws2, ws1},
		[]string{".gemini/antigravity-cli", ".local/state/tillr/agy-home/.gemini/antigravity-cli"},
	)

	// Verify script was called once (batched).
	countRaw, err := os.ReadFile(countLog)
	if err != nil {
		t.Fatalf("read countLog: %v", err)
	}
	if calls := len(strings.Split(strings.TrimSpace(string(countRaw)), "\n")); calls != 1 {
		t.Fatalf("expected 1 batched call, got %d", calls)
	}

	// Verify exact CLI arguments.
	argsRaw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read argsLog: %v", err)
	}
	gotArgs := strings.Split(strings.TrimSpace(string(argsRaw)), "\n")
	wantArgs := []string{
		"resolve-home-path",
		"--workspace", ws1,
		"--workspace", ws2,
		"--json",
		".gemini/antigravity-cli",
		".local/state/tillr/agy-home/.gemini/antigravity-cli",
	}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("resolver args = %#v, want %#v", gotArgs, wantArgs)
	}

	// Verify realpath deduplication: linkHost and realHost collapse to 1 entry.
	canonReal, _ := filepath.EvalSymlinks(realHost)
	if len(got) != 1 {
		t.Fatalf("expected 1 realpath-deduplicated entry, got %d: %+v", len(got), got)
	}
	if got[0].HostPath != canonReal {
		t.Fatalf("HostPath = %q, want %q", got[0].HostPath, canonReal)
	}
}

func TestAuditP2S9_StateOverlapSetupBasesAndWorktreeLabels(t *testing.T) {
	ws := t.TempDir()
	roots := []collector.Root{
		{Kind: collector.WorkspaceRegistration, Workspace: ws},
	}
	for _, sub := range []string{".yolo/unified-home/state", ".yolo/setups/s1/home"} {
		if !StateOverlapsSourcesCached(roots, filepath.Join(ws, sub)) {
			t.Fatalf("expected StateOverlapsSourcesCached=true for %s", sub)
		}
	}

	// setupHomes and yoloJailHomes must register into bases for ExtraSubHomes expansion,
	// and pi-subagents worktrees must include entry.Name() in their label.
	root := t.TempDir()
	for _, d := range []string{
		filepath.Join(root, ".yolo", "setups", "alpha", "home", ".subagent"),
		filepath.Join(root, ".local", "share", "yolo-jail", "agents", "pi", "home", "inst1", ".subagent"),
		filepath.Join(root, ".pi", "worktrees", "pi-subagents", "worker-a", ".pi"),
		filepath.Join(root, ".pi", "worktrees", "pi-subagents", "worker-b", ".pi"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := CollectorConfig{ExtraSubHomes: []string{".subagent"}}
	homes := HomesFromRootsWithConfig([]string{root}, cfg)

	labels := map[string]bool{}
	paths := map[string]bool{}
	for _, h := range homes {
		labels[h.Label] = true
		paths[h.Path] = true
	}
	if !paths[filepath.Join(root, ".yolo", "setups", "alpha", "home", ".subagent")] {
		t.Fatalf("expected ExtraSubHomes under setupHomes, got paths=%+v", paths)
	}
	if !paths[filepath.Join(root, ".local", "share", "yolo-jail", "agents", "pi", "home", "inst1", ".subagent")] {
		t.Fatalf("expected ExtraSubHomes under yoloJailHomes, got paths=%+v", paths)
	}
	if !labels["LOCAL/worktree/pi-subagents/worker-a/.pi"] || !labels["LOCAL/worktree/pi-subagents/worker-b/.pi"] {
		t.Fatalf("expected distinct pi-subagents worktree labels, got %+v", labels)
	}
}
