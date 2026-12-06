package activityquota

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStateFilesRejectSymlinksHardlinksAndPublicPermissions(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "owned.jsonl")
	if err := os.WriteFile(base, []byte("safe"), 0600); err != nil {
		t.Fatal(err)
	}
	sym := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(base, sym); err != nil {
		t.Fatal(err)
	}
	if _, err := openSafeFile(sym, os.O_RDONLY, 0); err == nil {
		t.Fatal("symlink state file accepted")
	}
	hard := filepath.Join(dir, "hard.jsonl")
	if err := os.Link(base, hard); err != nil {
		t.Fatal(err)
	}
	if _, err := openSafeFile(hard, os.O_RDONLY, 0); err == nil {
		t.Fatal("hardlinked state file accepted")
	}
	public := filepath.Join(dir, "public.jsonl")
	if err := os.WriteFile(public, []byte("unsafe"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := openSafeFile(public, os.O_RDONLY, 0); err == nil {
		t.Fatal("public writable state file accepted")
	}
	linkedDir := filepath.Join(dir, "linked-state")
	if err := os.Symlink(dir, linkedDir); err != nil {
		t.Fatal(err)
	}
	if err := secureDir(linkedDir); err == nil {
		t.Fatal("symlink state directory accepted")
	}
}

func TestReplaySkipsMalformedTailAndAppendIsPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	now := time.Now().UTC()
	j, obs, err := openJournalAt(dir, filepath.Join(t.TempDir(), "lock"), now)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	if len(obs) != 0 {
		t.Fatalf("unexpected replay %d", len(obs))
	}
	o := Observation{SchemaVersion: SchemaVersion, ID: "run-1", RunID: "run", Provider: "claude", AccountKey: "claude-test", AccountLabel: "Claude credential source 1", Identity: "unverified", StartedAt: now, ObservedAt: now, NextAttemptAt: now, Status: "ok", Windows: []Window{}, Edges: []Edge{}}
	if err := j.append(o); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "observations-"+now.Format("2006-01-02")+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("{broken-tail\n"); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	j.close()
	j, obs, err = openJournalAt(dir, filepath.Join(t.TempDir(), "lock"), now)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	if len(obs) != 1 || obs[0].ID != "run-1" {
		t.Fatalf("replay %#v", obs)
	}
	found := false
	for _, d := range j.diagnostics {
		if d.Code == "history-malformed" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing malformed diagnostic: %+v", j.diagnostics)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("journal mode %o", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted Observation
	if err := json.Unmarshal([]byte(strings.Split(string(data), "\n")[0]), &persisted); err != nil {
		t.Fatal(err)
	}
}
