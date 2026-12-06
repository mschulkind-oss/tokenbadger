package deploy

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtomicInstallationAndRejectLinkedTargets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bin", "agent-activity")
	write := func(w io.Writer) error { _, err := io.WriteString(w, "old executable"); return err }
	if err := install(path, 0755, write); err != nil {
		t.Fatal(err)
	}
	err := install(path, 0755, func(w io.Writer) error { _, _ = io.WriteString(w, "partial"); return errors.New("copy interrupted") })
	if err == nil {
		t.Fatal("copy error ignored")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "old executable" {
		t.Fatal("old deployment lost", string(data))
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "external")
	if err := os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	if err := install(path, 0755, write); err == nil {
		t.Fatal("linked target accepted")
	}
	data, _ = os.ReadFile(outside)
	if string(data) != "untouched" {
		t.Fatal("external target overwritten")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, path); err != nil {
		t.Fatal(err)
	}
	if err := install(path, 0755, write); err == nil {
		t.Fatal("hardlinked target accepted")
	}
}

func TestOwnedGroupWritableInstallationDirectories(t *testing.T) {
	for _, name := range []string{"bin/agent-activity", "systemd/user/agent-activity.service"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0775); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0775); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Dir(path), 0775); err != nil {
				t.Fatal(err)
			}
			if err := install(path, 0600, func(w io.Writer) error { _, err := io.WriteString(w, "installed"); return err }); err != nil {
				t.Fatalf("user-owned group-writable directory rejected: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0600 {
				t.Fatal("installation changed private file permissions", info, err)
			}
		})
	}
}

func TestWorldWritableInstallationAncestorNamesPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	err := safeTarget(filepath.Join(dir, "agent-activity"))
	if err == nil || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "0777") {
		t.Fatalf("unsafe ancestor was accepted or not identified: %v", err)
	}
}

func TestAncestorPermissionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  os.FileMode
		owner uint32
		want  bool
	}{
		{"system ancestor", 0755, 0, false},
		{"owned group write", 0775, 1000, false},
		{"foreign group write", 0775, 1001, true},
		{"owned world write", 0777, 1000, true},
		{"foreign world write", 0777, 1001, true},
		{"sticky temporary root", os.ModeSticky | 0777, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := unsafeAncestorPermissions(tc.mode, tc.owner, 1000); got != tc.want {
				t.Fatalf("unsafe permissions = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSystemdArgumentQuoting(t *testing.T) {
	got := quote(`/home/test space/profile%"\$file`)
	for _, want := range []string{`%%`, `\"`, `\\`, `$$`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
}
