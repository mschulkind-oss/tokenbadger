package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

// TestHomesFromRootsExpandsLayout pins the collector-root expansion: one root
// yields agent-config homes, a workspace home, a dotfiles repo, and the
// code/projects repo homes the collector reads.
func TestHomesFromRootsExpandsLayout(t *testing.T) {
	root := t.TempDir()
	dirs := []string{
		".claude",
		".pi",
		".yolo/home",
		".dotfiles/.yolo/home",
		".dotfiles/.pi",
		"code/repo1/.yolo/home",
		"code/repo1/.pi",
		"projects/repo2/.pi",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	got := map[string]string{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h.Repo
	}
	want := map[string]string{
		filepath.Join(root, ".claude"):               "HOST",
		filepath.Join(root, ".pi"):                   "HOST",
		filepath.Join(root, ".yolo/home"):            "LOCAL",
		filepath.Join(root, ".dotfiles/.yolo/home"):  "DOTFILES",
		filepath.Join(root, ".dotfiles/.pi"):         "DOTFILES",
		filepath.Join(root, "code/repo1/.yolo/home"): "code/repo1",
		filepath.Join(root, "code/repo1/.pi"):        "code/repo1",
		filepath.Join(root, "projects/repo2/.pi"):    "projects/repo2",
	}
	for path, repo := range want {
		if got[path] != repo {
			t.Errorf("root expansion missing %s (repo %s): got %v", path, repo, got)
		}
	}
}

// TestHomesFromRootsExpandsRepoSetupHomes pins that a repo running yolo keeps
// its agent homes under its own .yolo/setups, and that the workspaces group is
// expanded like code/projects. Skipping either hid every AGY brain transcript
// in a repo whose only agent home is a setup home.
func TestHomesFromRootsExpandsRepoSetupHomes(t *testing.T) {
	root := t.TempDir()
	dirs := []string{
		".yolo/setups/podman-self/home/gemini",
		"code/repo1/.yolo/setups/podman-self/home/gemini",
		"projects/repo2/.dotfiles/.yolo/setups/podman-self/home/pi",
		"workspaces/ws1/.yolo/home/gemini",
		"workspaces/ws1/.yolo/setups/podman-self/home/pi",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	got := map[string]string{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h.Repo
	}
	want := map[string]string{
		filepath.Join(root, ".yolo/setups/podman-self/home"):                          "LOCAL",
		filepath.Join(root, "code/repo1/.yolo/setups/podman-self/home"):               "code/repo1",
		filepath.Join(root, "projects/repo2/.dotfiles/.yolo/setups/podman-self/home"): "DOTFILES",
		filepath.Join(root, "workspaces/ws1/.yolo/home"):                              "workspaces/ws1",
		filepath.Join(root, "workspaces/ws1/.yolo/setups/podman-self/home"):           "workspaces/ws1",
	}
	for path, repo := range want {
		if got[path] != repo {
			t.Errorf("setup/workspace expansion missing %s (repo %s): got %v", path, repo, got)
		}
	}
}

// TestHomesFromRootsFollowsSymlinkedRepo pins that a repo relocated to another
// filesystem and linked back under a group directory is still discovered. The
// repo itself may be a symlink; a store inside it may not be, which the next
// test pins from the other side.
func TestHomesFromRootsFollowsSymlinkedRepo(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(t.TempDir(), "relocated")
	if err := os.MkdirAll(filepath.Join(repo, ".yolo", "home"), 0o755); err != nil {
		t.Fatalf("mkdir store: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".pi"), 0o755); err != nil {
		t.Fatalf("mkdir repo .pi: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "code"), 0o755); err != nil {
		t.Fatalf("mkdir group: %v", err)
	}
	if err := os.Symlink(repo, filepath.Join(root, "code", "linked")); err != nil {
		t.Fatalf("symlink repo: %v", err)
	}

	got := map[string]string{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h.Repo
	}
	link := filepath.Join(root, "code", "linked")
	want := map[string]string{
		filepath.Join(link, ".yolo", "home"): "code/linked",
		filepath.Join(link, ".pi"):           "code/linked",
	}
	for path, repoLabel := range want {
		if got[path] != repoLabel {
			t.Errorf("symlinked repo expansion missing %s (repo %s): got %v", path, repoLabel, got)
		}
	}
}

// TestHomesFromRootsRejectsSymlinkedStore pins the other half of the rule: a
// store inside a repo is still never reached through a link, so a relocation
// cannot silently redirect the collector at another home's data.
func TestHomesFromRootsRejectsSymlinkedStore(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "code", "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".yolo"), 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	elsewhere := filepath.Join(t.TempDir(), "other-home")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatalf("mkdir other home: %v", err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(repo, ".yolo", "home")); err != nil {
		t.Fatalf("symlink store: %v", err)
	}

	for _, h := range HomesFromRoots([]string{root}) {
		if h.Path == filepath.Join(repo, ".yolo", "home") {
			t.Fatalf("symlinked store must not be discovered: %+v", h)
		}
	}
}

// TestScanCountsSymlinkedRepoHome is the end-to-end acceptance: a transcript
// in a relocated repo's jail home is read and attributed to the repo's link
// label, not to LOCAL.
func TestScanCountsSymlinkedRepoHome(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(t.TempDir(), "relocated")
	put(t, repo, ".yolo/home/claude/projects/p/s.jsonl", `{"type":"assistant","timestamp":"2026-09-20T01:00:00Z","message":{"id":"m1","model":"opus","usage":{"input_tokens":1,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`+"\n")
	if err := os.MkdirAll(filepath.Join(root, "code"), 0o755); err != nil {
		t.Fatalf("mkdir group: %v", err)
	}
	if err := os.Symlink(repo, filepath.Join(root, "code", "linked")); err != nil {
		t.Fatalf("symlink repo: %v", err)
	}

	r := Scan(Options{Homes: HomesFromRoots([]string{root}), NoDefaults: true})
	if len(r.Observations) != 1 {
		t.Fatalf("want 1 observation from the symlinked repo, got %+v", r.Observations)
	}
	if got := r.Observations[0].Repo; got != "code/linked" {
		t.Fatalf("observation repo = %q, want code/linked", got)
	}
}

// TestDefaultHomesReportsMissingConfiguredRoot guards that a configured root
// absent on disk is reported as a missing root, never dropped silently.
func TestDefaultHomesReportsMissingConfiguredRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TOKENBADGER_CONFIG", filepath.Join(t.TempDir(), "config.json"))

	existing := filepath.Join(home, "ctx")
	if err := os.MkdirAll(filepath.Join(existing, ".pi"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	missing := filepath.Join(home, "gone")
	t.Setenv(config.CollectorRootsEnv, existing+string(os.PathListSeparator)+missing)

	homes := DefaultHomes()
	foundPi, foundMissing := false, false
	for _, h := range homes {
		if h.Path == filepath.Join(existing, ".pi") {
			foundPi = true
		}
		if h.Issue == "source_failure" && h.Explicit && h.Label == "collector/"+missing {
			foundMissing = true
		}
	}
	if !foundPi {
		t.Fatalf("existing configured root should be expanded: %+v", homes)
	}
	if !foundMissing {
		t.Fatalf("missing configured root should be reported: %+v", homes)
	}

	r := Scan(Options{Homes: homes, NoDefaults: true})
	surfaced := false
	for _, w := range r.Warnings {
		if w.Code == "source_failure" && w.Source == "collector/"+missing {
			surfaced = true
		}
	}
	if !surfaced {
		t.Fatalf("missing configured root should surface as a warning: %+v", r.Warnings)
	}
	covSurfaced := false
	for _, c := range r.Coverage {
		if c.Root == "collector/"+missing && c.Status == "missing" {
			covSurfaced = true
		}
	}
	if !covSurfaced {
		t.Fatalf("missing configured root should surface in coverage: %+v", r.Coverage)
	}
}

// TestDefaultHomesUsesConfigFileRoots proves DefaultHomes follows
// collector.session_roots from the config file, not a hardcoded jail list.
func TestDefaultHomesUsesConfigFileRoots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(config.CollectorRootsEnv, "")

	root := filepath.Join(home, "configured")
	if err := os.MkdirAll(filepath.Join(root, ".pi"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	body, err := json.Marshal(map[string]any{
		"collector": map[string]any{"session_roots": []string{root}},
	})
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(cfgPath, body, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)

	homes := DefaultHomes()
	found := false
	for _, h := range homes {
		if h.Path == filepath.Join(root, ".pi") {
			found = true
		}
	}
	if !found {
		t.Fatalf("DefaultHomes should expand the configured root: %+v", homes)
	}
}

// TestHomesFromRootsExpandsUnifiedHomes pins that .yolo/unified-home stores
// under the root, .dotfiles, repo groups, and worktrees are all discovered.
func TestHomesFromRootsExpandsUnifiedHomes(t *testing.T) {
	root := t.TempDir()
	dirs := []string{
		".yolo/unified-home/.gemini",
		".dotfiles/.yolo/unified-home/.gemini",
		"code/repo1/.yolo/unified-home/.gemini",
		"projects/repo2/.yolo/unified-home/.gemini",
		"workspaces/ws1/.yolo/unified-home/.gemini",
		"code/repo1/.yolo/durable/worktrees/wt1/.yolo/unified-home/.gemini",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	got := map[string]string{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h.Repo
	}
	want := map[string]string{
		filepath.Join(root, ".yolo/unified-home"):                                        "LOCAL",
		filepath.Join(root, ".dotfiles/.yolo/unified-home"):                              "DOTFILES",
		filepath.Join(root, "code/repo1/.yolo/unified-home"):                             "code/repo1",
		filepath.Join(root, "projects/repo2/.yolo/unified-home"):                         "projects/repo2",
		filepath.Join(root, "workspaces/ws1/.yolo/unified-home"):                         "workspaces/ws1",
		filepath.Join(root, "code/repo1/.yolo/durable/worktrees/wt1/.yolo/unified-home"): "code/repo1",
	}
	for path, repo := range want {
		if got[path] != repo {
			t.Errorf("unified-home expansion missing %s (repo %s): got %v", path, repo, got)
		}
	}
}

// TestHomesFromRootsExpandsYoloJailAgentHomes pins that host yolo-jail agent
// homes under <root>/.local/share/yolo-jail/agents/*/home/* are discovered.
func TestHomesFromRootsExpandsYoloJailAgentHomes(t *testing.T) {
	root := t.TempDir()
	dirs := []string{
		".local/share/yolo-jail/agents/agy/home/default/.gemini",
		".local/share/yolo-jail/agents/claude/home/work/.claude",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	got := map[string]Home{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h
	}
	want := []string{
		filepath.Join(root, ".local/share/yolo-jail/agents/agy/home/default"),
		filepath.Join(root, ".local/share/yolo-jail/agents/claude/home/work"),
	}
	for _, path := range want {
		h, ok := got[path]
		if !ok {
			t.Errorf("yolo-jail agent home missing %s: got %+v", path, got)
			continue
		}
		if h.Repo != "LOCAL" {
			t.Errorf("yolo-jail agent home %s repo = %q, want LOCAL", path, h.Repo)
		}
	}
}

// TestHomesFromRootsRejectsSymlinkedYoloJailHomes pins that symlinked
// directories anywhere along <root>/.local/share/yolo-jail/agents/*/home/*
// are rejected consistent with store symlink rules.
func TestHomesFromRootsRejectsSymlinkedYoloJailHomes(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(filepath.Join(elsewhere, ".gemini"), 0o755); err != nil {
		t.Fatalf("mkdir elsewhere: %v", err)
	}

	t.Run("symlinked_instance", func(t *testing.T) {
		root := t.TempDir()
		homeDir := filepath.Join(root, ".local/share/yolo-jail/agents/agy/home")
		if err := os.MkdirAll(homeDir, 0o755); err != nil {
			t.Fatalf("mkdir homeDir: %v", err)
		}
		link := filepath.Join(homeDir, "linked-inst")
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		for _, h := range HomesFromRoots([]string{root}) {
			if h.Path == link {
				t.Fatalf("symlinked instance home must not be discovered: %+v", h)
			}
		}
	})

	t.Run("symlinked_home_dir", func(t *testing.T) {
		root := t.TempDir()
		agentDir := filepath.Join(root, ".local/share/yolo-jail/agents/agy")
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			t.Fatalf("mkdir agentDir: %v", err)
		}
		target := filepath.Join(t.TempDir(), "homes")
		if err := os.MkdirAll(filepath.Join(target, "inst"), 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(agentDir, "home")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if got := HomesFromRoots([]string{root}); len(got) != 0 {
			t.Fatalf("symlinked home dir must not be discovered: %+v", got)
		}
	})

	t.Run("symlinked_agent_dir", func(t *testing.T) {
		root := t.TempDir()
		agentsDir := filepath.Join(root, ".local/share/yolo-jail/agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatalf("mkdir agentsDir: %v", err)
		}
		target := filepath.Join(t.TempDir(), "agent")
		if err := os.MkdirAll(filepath.Join(target, "home/inst"), 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(agentsDir, "agy")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if got := HomesFromRoots([]string{root}); len(got) != 0 {
			t.Fatalf("symlinked agent dir must not be discovered: %+v", got)
		}
	})

	t.Run("symlinked_yolo_jail_dir", func(t *testing.T) {
		root := t.TempDir()
		shareDir := filepath.Join(root, ".local/share")
		if err := os.MkdirAll(shareDir, 0o755); err != nil {
			t.Fatalf("mkdir shareDir: %v", err)
		}
		target := filepath.Join(t.TempDir(), "yolo-jail")
		if err := os.MkdirAll(filepath.Join(target, "agents/agy/home/inst"), 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(shareDir, "yolo-jail")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if got := HomesFromRoots([]string{root}); len(got) != 0 {
			t.Fatalf("symlinked yolo-jail dir must not be discovered: %+v", got)
		}
	})
}

// TestScanAttributesYoloJailAgentAGYSessions verifies end-to-end that
// local.Scan reads and attributes AGY sessions stored under
// <root>/.local/share/yolo-jail/agents/<agent>/home/<instance>/.gemini/.
func TestScanAttributesYoloJailAgentAGYSessions(t *testing.T) {
	root := t.TempDir()
	instRel := ".local/share/yolo-jail/agents/agy/home/inst-1"
	put(t, root, filepath.Join(instRel, ".gemini/antigravity-cli/history.jsonl"),
		`{"conversationId":"conv-jail-1","workspace":"file:///home/user/code/tokenbadger"}`+"\n")
	put(t, root, filepath.Join(instRel, ".gemini/antigravity-cli/brain/conv-jail-1/.system_generated/logs/transcript.jsonl"), brainMetered)
	put(t, root, filepath.Join(instRel, ".gemini/antigravity/brain/conv-jail-2/.system_generated/logs/transcript.jsonl"), brainMetered)

	r := Scan(Options{Homes: HomesFromRoots([]string{root}), NoDefaults: true})
	if len(r.Observations) != 2 {
		t.Fatalf("want 2 observations from yolo-jail AGY home, got %+v", r.Observations)
	}
	byID := map[string]Observation{}
	for _, obs := range r.Observations {
		byID[obs.ID] = obs
	}
	wantHome := filepath.Base(root) + "/yolo-jail/agy/inst-1"
	if obs, ok := byID["conv-jail-1"]; !ok || obs.Agent != "gemini" || obs.Repo != "code/tokenbadger" || obs.Home != wantHome {
		t.Fatalf("conv-jail-1 observation = %+v, want agent=gemini repo=code/tokenbadger home=%q", obs, wantHome)
	}
	if obs, ok := byID["conv-jail-2"]; !ok || obs.Agent != "gemini" || obs.Repo != "LOCAL" || obs.Home != wantHome {
		t.Fatalf("conv-jail-2 observation = %+v, want agent=gemini repo=LOCAL home=%q", obs, wantHome)
	}
}

// TestHomesFromRootsExpandsAgentHomes pins that .yolo/durable/agent-homes/<bucket>
// stores under the root, .dotfiles, repo groups, and worktrees are all discovered.
func TestHomesFromRootsExpandsAgentHomes(t *testing.T) {
	root := t.TempDir()
	dirs := []string{
		".yolo/durable/agent-homes/tillr/.gemini",
		".dotfiles/.yolo/durable/agent-homes/tillr/.gemini",
		"code/repo1/.yolo/durable/agent-homes/tillr/.gemini",
		"projects/repo2/.yolo/durable/agent-homes/worker/.gemini",
		"workspaces/ws1/.yolo/durable/agent-homes/tillr/.gemini",
		"code/repo1/.yolo/durable/worktrees/wt1/.yolo/durable/agent-homes/lane/.gemini",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	got := map[string]string{}
	for _, h := range HomesFromRoots([]string{root}) {
		got[h.Path] = h.Repo
	}
	want := map[string]string{
		filepath.Join(root, ".yolo/durable/agent-homes/tillr"):                                       "LOCAL",
		filepath.Join(root, ".dotfiles/.yolo/durable/agent-homes/tillr"):                             "DOTFILES",
		filepath.Join(root, "code/repo1/.yolo/durable/agent-homes/tillr"):                            "code/repo1",
		filepath.Join(root, "projects/repo2/.yolo/durable/agent-homes/worker"):                       "projects/repo2",
		filepath.Join(root, "workspaces/ws1/.yolo/durable/agent-homes/tillr"):                        "workspaces/ws1",
		filepath.Join(root, "code/repo1/.yolo/durable/worktrees/wt1/.yolo/durable/agent-homes/lane"): "code/repo1",
	}
	for path, repo := range want {
		if got[path] != repo {
			t.Errorf("agent-homes expansion missing %s (repo %s): got %v", path, repo, got)
		}
	}
}

// TestHomesFromRootsRejectsSymlinkedAgentHomes pins that symlinked directories
// along <ws>/.yolo/durable/agent-homes/<bucket> are rejected to prevent cycles.
func TestHomesFromRootsRejectsSymlinkedAgentHomes(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(filepath.Join(elsewhere, ".gemini"), 0o755); err != nil {
		t.Fatalf("mkdir elsewhere: %v", err)
	}

	t.Run("symlinked_bucket", func(t *testing.T) {
		root := t.TempDir()
		ahDir := filepath.Join(root, ".yolo/durable/agent-homes")
		if err := os.MkdirAll(ahDir, 0o755); err != nil {
			t.Fatalf("mkdir ahDir: %v", err)
		}
		link := filepath.Join(ahDir, "tillr")
		if err := os.Symlink(elsewhere, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		for _, h := range HomesFromRoots([]string{root}) {
			if h.Path == link {
				t.Fatalf("symlinked bucket must not be discovered: %+v", h)
			}
		}
	})

	t.Run("symlinked_agent_homes_dir", func(t *testing.T) {
		root := t.TempDir()
		durable := filepath.Join(root, ".yolo/durable")
		if err := os.MkdirAll(durable, 0o755); err != nil {
			t.Fatalf("mkdir durable: %v", err)
		}
		target := filepath.Join(t.TempDir(), "buckets")
		if err := os.MkdirAll(filepath.Join(target, "tillr/.gemini"), 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(durable, "agent-homes")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if got := HomesFromRoots([]string{root}); len(got) != 0 {
			t.Fatalf("symlinked agent-homes dir must not be discovered: %+v", got)
		}
	})

	t.Run("symlinked_durable_dir", func(t *testing.T) {
		root := t.TempDir()
		yoloDir := filepath.Join(root, ".yolo")
		if err := os.MkdirAll(yoloDir, 0o755); err != nil {
			t.Fatalf("mkdir yoloDir: %v", err)
		}
		target := filepath.Join(t.TempDir(), "durable")
		if err := os.MkdirAll(filepath.Join(target, "agent-homes/tillr/.gemini"), 0o755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.Symlink(target, filepath.Join(yoloDir, "durable")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		if got := HomesFromRoots([]string{root}); len(got) != 0 {
			t.Fatalf("symlinked durable dir must not be discovered: %+v", got)
		}
	})
}

// TestScanDeduplicatesUnifiedAndAgentHomeAGY verifies that when the same
// conversation_id appears in both .yolo/unified-home and
// .yolo/durable/agent-homes/tillr during migration, local.Scan deduplicates it
// without double-counting, and symlinked auth/settings back to unified-home
// do not cause cycles.
func TestScanDeduplicatesUnifiedAndAgentHomeAGY(t *testing.T) {
	root := t.TempDir()
	ws := filepath.Join(root, "code", "tokenbadger")
	unifiedCLI := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli")
	agentCLI := filepath.Join(ws, ".yolo", "durable", "agent-homes", "tillr", ".gemini", "antigravity-cli")

	put(t, unifiedCLI, "brain/conv-dup/.system_generated/logs/transcript.jsonl", brainMetered)
	put(t, unifiedCLI, "settings.json", `{"model":"Gemini 4 Hydrogen"}`)
	put(t, agentCLI, "brain/conv-dup/.system_generated/logs/transcript.jsonl", brainMetered)
	put(t, agentCLI, "brain/conv-only-tillr/.system_generated/logs/transcript.jsonl", brainMetered)
	if err := os.Symlink(filepath.Join(unifiedCLI, "settings.json"), filepath.Join(agentCLI, "settings.json")); err != nil {
		t.Fatalf("symlink settings: %v", err)
	}

	r := Scan(Options{Homes: HomesFromRoots([]string{root}), NoDefaults: true})
	if len(r.Observations) != 2 {
		t.Fatalf("want 2 deduplicated observations, got %d: %+v", len(r.Observations), r.Observations)
	}
	seen := map[string]int{}
	for _, obs := range r.Observations {
		seen[obs.ID]++
	}
	if seen["conv-dup"] != 1 || seen["conv-only-tillr"] != 1 {
		t.Fatalf("unexpected observation counts: %+v", seen)
	}
}
