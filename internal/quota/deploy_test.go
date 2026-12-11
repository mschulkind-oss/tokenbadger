package quota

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
	path := filepath.Join(dir, "bin", "tokenbadger")
	write := func(w io.Writer) error { _, err := io.WriteString(w, "old executable"); return err }
	if err := installDeployFile(path, 0755, write); err != nil {
		t.Fatal(err)
	}
	err := installDeployFile(path, 0755, func(w io.Writer) error { _, _ = io.WriteString(w, "partial"); return errors.New("copy interrupted") })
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
	if err := installDeployFile(path, 0755, write); err == nil {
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
	if err := installDeployFile(path, 0755, write); err == nil {
		t.Fatal("hardlinked target accepted")
	}
}

func TestOwnedGroupWritableInstallationDirectories(t *testing.T) {
	for _, name := range []string{"bin/tokenbadger", "systemd/user/tokenbadger-activity.service"} {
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
			if err := installDeployFile(path, 0600, func(w io.Writer) error { _, err := io.WriteString(w, "installed"); return err }); err != nil {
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
	err := safeTarget(filepath.Join(dir, "tokenbadger"))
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
	got := systemdQuote(`/home/test space/profile%"\$file`)
	for _, want := range []string{`%%`, `\"`, `\\`, `$$`} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in %s", want, got)
		}
	}
}

func TestGenerateUnitWithYolo(t *testing.T) {
	binary := "/home/test/.local/bin/tokenbadger"

	t.Run("credentials-only fast path", func(t *testing.T) {
		yoloPath := writeFakeYolo(t, t.TempDir(), `echo "  --credentials-only  fast path"`)
		unit, err := generateActivityUnit(binary, ActivityDeployOptions{
			Profile:       "/tmp/my profile",
			QuotaDisabled: true,
		}, yoloPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(unit, "# yolo host launch path: credentials-only fast path\n") {
			t.Fatalf("missing fast path comment in unit:\n%s", unit)
		}
		wantExec := `ExecStart="` + yoloPath + `" "host" "--credentials-only" "--with-credentials" "all" "--" "/home/test/.local/bin/tokenbadger" "activity" "serve" "--profile" "/tmp/my profile" "--quota-disabled"`
		if !strings.Contains(unit, wantExec) {
			t.Fatalf("unexpected unit:\n%s\nwant ExecStart:\n%s", unit, wantExec)
		}
	})

	t.Run("full host preparation", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
		}{
			{"flag absent", `echo "  --with-credentials all"`},
			{"non-zero exit", `echo "--credentials-only"; exit 1`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				yoloPath := writeFakeYolo(t, t.TempDir(), tc.script)
				unit, err := generateActivityUnit(binary, ActivityDeployOptions{}, yoloPath)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(unit, "# yolo host launch path: full host preparation\n") {
					t.Fatalf("missing full host preparation comment in unit:\n%s", unit)
				}
				wantExec := `ExecStart="` + yoloPath + `" "host" "--with-credentials" "all" "--" "/home/test/.local/bin/tokenbadger" "activity" "serve"`
				if !strings.Contains(unit, wantExec) {
					t.Fatalf("unexpected unit:\n%s\nwant ExecStart:\n%s", unit, wantExec)
				}
				if strings.Contains(unit, "--credentials-only") {
					t.Fatalf("unexpected --credentials-only in fallback unit:\n%s", unit)
				}
			})
		}
	})

	t.Run("fallback without yolo", func(t *testing.T) {
		unit, err := generateActivityUnit(binary, ActivityDeployOptions{}, "")
		if err != nil {
			t.Fatal(err)
		}
		wantExec := `ExecStart="/home/test/.local/bin/tokenbadger" "activity" "serve"`
		if !strings.Contains(unit, wantExec) {
			t.Fatalf("unexpected unit:\n%s\nwant ExecStart:\n%s", unit, wantExec)
		}
		if strings.Contains(unit, "yolo") {
			t.Fatalf("unexpected yolo in fallback unit:\n%s", unit)
		}
	})
}

func TestResolveYolo(t *testing.T) {
	t.Run("from PATH", func(t *testing.T) {
		binDir := t.TempDir()
		yoloPath := filepath.Join(binDir, "yolo")
		if err := os.WriteFile(yoloPath, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", binDir)
		if got := resolveYolo(t.TempDir()); got != yoloPath {
			t.Fatalf("resolveYolo() = %q, want %q", got, yoloPath)
		}
	})

	t.Run("from home local bin fallback", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		home := t.TempDir()
		localBin := filepath.Join(home, ".local", "bin")
		if err := os.MkdirAll(localBin, 0755); err != nil {
			t.Fatal(err)
		}
		yoloPath := filepath.Join(localBin, "yolo")
		if err := os.WriteFile(yoloPath, []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if got := resolveYolo(home); got != yoloPath {
			t.Fatalf("resolveYolo() = %q, want %q", got, yoloPath)
		}
	})

	t.Run("absent", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if got := resolveYolo(t.TempDir()); got != "" {
			t.Fatalf("resolveYolo() = %q, want empty", got)
		}
	})
}
