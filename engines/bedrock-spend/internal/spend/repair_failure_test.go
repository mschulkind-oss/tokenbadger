package spend

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

// A real unprivileged filesystem read failure, including when CI runs as root.
func TestRepairFailedSourceFairnessAndFreshness(t *testing.T) {
	root := os.Getenv("SPEND_FAILURE_FIXTURE")
	if root == "" {
		root = t.TempDir()
		if os.Geteuid() == 0 && runtime.GOOS == "linux" {
			if err := os.Chmod(filepath.Dir(root), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chown(root, 65534, 65534); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			src, err := os.Open(exe)
			if err != nil {
				t.Fatal(err)
			}
			copyPath := filepath.Join(root, "failure-test")
			dst, err := os.OpenFile(copyPath, os.O_CREATE|os.O_WRONLY, 0755)
			if err != nil {
				src.Close()
				t.Fatal(err)
			}
			_, copyErr := io.Copy(dst, src)
			dst.Close()
			src.Close()
			if copyErr != nil {
				t.Fatal(copyErr)
			}
			cmd := exec.Command(copyPath, "-test.run=^TestRepairFailedSourceFairnessAndFreshness$", "-test.v")
			cmd.Env = append(os.Environ(), "SPEND_FAILURE_FIXTURE="+root)
			cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("unprivileged failure repro: %v\n%s", err, out)
			}
			return
		}
	}
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	b := filepath.Join(filepath.Dir(path), "b.jsonl")
	writeRows(t, path, testHeader("a", repo, ""), testPi("a", 1))
	writeRows(t, b, testHeader("b", repo, ""), testPi("b", 1))
	if os.Getenv("SPEND_FAILURE_TEST_MODE") != "completed" {
		if err := os.Chmod(path, 0000); err != nil {
			t.Fatal(err)
		}
	}
	e, err := Open(testContext, filepath.Join(root, "cache.sqlite"), Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	cfg := SourceConfig{WorkspaceRoots: []string{repo}}
	var state UpdateState
	for i := 0; i < 6; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := e.Events(testContext)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range rows {
		if str(ev.SessionID) == "b" {
			found = true
		}
	}
	if os.Getenv("SPEND_FAILURE_TEST_MODE") != "completed" {
		if !found {
			t.Fatal("failed first source starved healthy later source")
		}
		if state.Phase != "failed" || state.LastSuccessAt != nil || state.Complete {
			t.Fatal("failed read treated as fresh", state)
		}
		codes := map[string]bool{}
		for _, d := range state.Diagnostics {
			if d.Path != "" || d.Offset != 0 {
				t.Fatal("private diagnostic", d)
			}
			codes[d.Code] = true
		}
		if !codes["unreadable-source"] {
			t.Fatal("failed read warning missing", state)
		}
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000 && !state.Complete; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !state.Complete || state.LastSuccessAt == nil {
		t.Fatal("failed source did not recover", state)
	}
	success := *state.LastSuccessAt
	if err = os.Chmod(path, 0000); err != nil {
		t.Fatal(err)
	}
	state, err = e.Advance(testContext, cfg, AdvanceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if state.Phase != "failed" || state.LastSuccessAt == nil || !state.LastSuccessAt.Equal(success) || state.Complete {
		t.Fatal("previously complete unreadable source became fresh", state)
	}
}
