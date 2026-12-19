package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
)

func writePiTransport(t *testing.T, agent, id string) string {
	t.Helper()
	d := filepath.Join(agent, "work-control", "--private-slug--", "transport-attempts")
	if err := os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	coreWrite(t, d, "000001", coreFixture(id, "generation")+"\n")
	return d
}

func TestPiRecordedAuxiliaryPurposes(t *testing.T) {
	for _, purpose := range []string{"recap", "unspecified", "session_name"} {
		raw := []byte(strings.Replace(coreFixture("aux", "generation"), `"assistant"`, `"`+purpose+`"`, 1))
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		row, code := decodeCore(raw)
		warnings := strings.Join(coreValidation(fields), ",")
		if code != "" || row["purpose"] != purpose || strings.Contains(warnings, "core_unknown_purpose") {
			t.Errorf("purpose %q decoded as %v, code=%s warnings=%s", purpose, row["purpose"], code, warnings)
		}
	}
}

func TestDiscoverCorePiWorkspace(t *testing.T) {
	root := coreDir(t)
	workspace := filepath.Join(root, "workspaces", "music", ".yolo")
	pi := filepath.Join(workspace, "unified-home", ".pi")
	writePiTransport(t, filepath.Join(pi, "agent"), "direct")
	writePiTransport(t, filepath.Join(pi, ".yolo-sessions", "private-session", "agent"), "session")
	writePiTransport(t, filepath.Join(workspace, "setups", "test", "home", "pi", "agent"), "setup")
	writePiTransport(t, filepath.Join(root, "workspaces", "other", ".pi", "agent"), "other")
	writePiTransport(t, filepath.Join(pi, "unrelated", "agent"), "ignored")
	hs := append(HomesFromRoots([]string{root}), Home{Path: pi, Repo: "workspaces/music"})
	o := Options{Homes: hs, NoDefaults: true, Agent: "pi", Repo: "music"}
	r := Scan(o)
	if len(DiscoverCore(o)) != 3 || len(r.Sources) != 3 || r.MatchedAttempts != 3 || len(r.Observations) != 0 || r.Collection.Parsed != 3 {
		t.Fatalf("unexpected scan: %+v, parsed %d", r.CoreEvidence, r.Collection.Parsed)
	}
	for _, x := range r.Attempts {
		if x["repo"] != "workspaces/music" || x["repo_attribution"] != "recognized_home_scope" {
			t.Fatalf("bad attribution: %v", x)
		}
	}
	b, _ := json.Marshal(r)
	for _, secret := range []string{root, "private-session", "private-slug", "run-canary"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("exposed %q", secret)
		}
	}
	o.Agent = "claude"
	if len(Scan(o).Sources) != 0 {
		t.Fatal("discovered Pi for another agent")
	}
}

func TestDiscoverCorePiSessionOnlyAndSymlinks(t *testing.T) {
	pi := filepath.Join(coreDir(t), "pi")
	sessions := filepath.Join(pi, ".yolo-sessions")
	d := writePiTransport(t, filepath.Join(sessions, "real", "agent"), "real")
	outside := filepath.Join(coreDir(t), "agent")
	writePiTransport(t, outside, "outside")
	if err := os.MkdirAll(filepath.Join(pi, "agent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "work-control"), filepath.Join(pi, "agent", "work-control")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(sessions, "link")); err != nil {
		t.Fatal(err)
	}
	o := Options{NoDefaults: true, Homes: []Home{{Path: pi, Repo: "music"}}}
	if r := Scan(o); r.MatchedAttempts != 1 || len(r.Sources) != 1 || r.Sources[0].Key != hashKey(d) {
		t.Fatalf("bad session selection: %+v", r.Sources)
	}
	if err := os.Chmod(d, 0755); err != nil {
		t.Fatal(err)
	}
	if r := Scan(o); r.MatchedAttempts != 0 || coreWarnings(r, "core_source_failure") != 1 {
		t.Fatalf("private source check: %+v", r.Sources)
	}
}

func TestDiscoverCorePiPersistentWorkspaceOnly(t *testing.T) {
	root := coreDir(t)
	workspace := filepath.Join(root, "workspaces", "music")
	unified := filepath.Join(workspace, ".yolo", "unified-home")
	setup := filepath.Join(workspace, ".yolo", "setups", "dev", "home")
	native := filepath.Join(root, ".pi")
	for id, base := range map[string]string{
		"unified": filepath.Join(unified, ".pi"),
		"setup":   filepath.Join(setup, "pi"),
		"host":    native,
		"repo":    filepath.Join(workspace, ".pi"),
		"launch":  filepath.Join(unified, ".pi", ".yolo-sessions", "private-session"),
	} {
		d := filepath.Join(base, "agent", "transport-attempts")
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
		coreWrite(t, d, "000001", coreFixture(id, "generation")+"\n")
	}
	// A legacy log can contain the same terminal attempt as the new location.
	writePiTransport(t, filepath.Join(unified, ".pi", "agent"), "unified")
	hs := append(HomesFromRoots([]string{root}), Home{Path: unified, Repo: "workspaces/music"})
	r := Scan(Options{NoDefaults: true, Homes: hs})
	if len(r.Sources) != 3 || r.MatchedAttempts != 2 || r.ConflictedAttempts != 0 || r.Collection.Parsed != 3 || len(r.Observations) != 0 {
		t.Fatalf("sources %+v, attempts %d, parsed %d", r.Sources, r.MatchedAttempts, r.Collection.Parsed)
	}
	for _, s := range r.Sources {
		if s.Repo != "workspaces/music" {
			t.Fatalf("unexpected source: %+v", s)
		}
	}
	for _, path := range []string{root, native} {
		if r := Scan(Options{NoDefaults: true, Homes: []Home{{Path: path, Explicit: true}}}); r.MatchedAttempts != 1 {
			t.Fatalf("explicit home %s: %+v", path, r.Sources)
		}
	}
}

func TestDiscoverCorePiBound(t *testing.T) {
	pi := filepath.Join(coreDir(t), "pi")
	sessions := filepath.Join(pi, ".yolo-sessions")
	if err := os.MkdirAll(sessions, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4097; i++ {
		if err := os.WriteFile(filepath.Join(sessions, strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	r := Scan(Options{NoDefaults: true, Homes: []Home{{Path: pi}}})
	if coreWarnings(r, "core_discovery_bound") != 1 {
		t.Fatalf("missing bound: %+v", r.Warnings)
	}
}

func TestDiscoverCorePiSubHome(t *testing.T) {
	root := coreDir(t)
	workspace := filepath.Join(root, "workspaces", "music")
	sub := ".local/state/tillr/pi-home"
	d := filepath.Join(workspace, sub, ".pi", "agent", "transport-attempts")
	if err := os.MkdirAll(d, 0700); err != nil {
		t.Fatal(err)
	}
	coreWrite(t, d, "000001", coreFixture("tillr-pi", "generation")+"\n")

	hs := HomesFromRootsWithConfig([]string{root}, config.CollectorConfig{ExtraSubHomes: []string{sub}})
	o := Options{Homes: hs, NoDefaults: true, Agent: "pi", Repo: "music"}
	r := Scan(o)
	if len(DiscoverCore(o)) != 1 || len(r.Sources) != 1 || r.MatchedAttempts != 1 {
		t.Fatalf("unexpected sub-home scan: sources=%+v attempts=%d", r.Sources, r.MatchedAttempts)
	}
	if r.Attempts[0]["repo"] != "workspaces/music" || r.Attempts[0]["repo_attribution"] != "recognized_home_scope" {
		t.Fatalf("bad attribution: %v", r.Attempts[0])
	}
}
