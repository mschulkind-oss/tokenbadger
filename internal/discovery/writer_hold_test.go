package discovery

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const holdHelperEnv = "AGENT_ACTIVITY_HOLD_HELPER_DIR"

// TestHoldWriterHelper runs only in a child process and reports through its exit code.
func TestHoldWriterHelper(t *testing.T) {
	dir := os.Getenv(holdHelperEnv)
	if dir == "" {
		t.Skip("helper mode only")
	}
	release, err := HoldWriter(dir)
	switch {
	case errors.Is(err, ErrWriterBusy):
		os.Exit(3)
	case err != nil:
		os.Exit(4)
	}
	release()
	os.Exit(0)
}

// childHold reports the helper exit code: 0 acquired, 3 busy.
func childHold(t *testing.T, dir string) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldWriterHelper$")
	cmd.Env = append(os.Environ(), holdHelperEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	t.Fatalf("helper failed: %v\n%s", err, out)
	return -1
}

func stateDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := EnsureState(dir); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func TestHeldWriterLockHandsOffInProcess(t *testing.T) {
	dir := stateDir(t)
	release, err := HoldWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatalf("Lock under hold: %v", err)
	}
	if _, err = Lock(dir); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("second Lock = %v, want ErrWriterBusy", err)
	}
	unlock()
	unlock2, err := Lock(dir)
	if err != nil {
		t.Fatalf("Lock after unlock: %v", err)
	}
	unlock2()
	if got := childHold(t, dir); got != 3 {
		t.Fatalf("child HoldWriter exit = %d, want 3 (busy) while parent holds", got)
	}
}

func TestHoldWriterCanonicalizesDirectory(t *testing.T) {
	dir := stateDir(t)
	release, err := HoldWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	other := dir + string(filepath.Separator) + "." + string(filepath.Separator)
	unlock, err := Lock(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Lock(dir); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("Lock via other spelling did not share the hold: %v", err)
	}
	unlock()
	if _, err = HoldWriter(other); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("second HoldWriter via other spelling = %v, want busy", err)
	}
}

func TestReleaseRestoresFlock(t *testing.T) {
	dir := stateDir(t)
	release, err := HoldWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	release()
	unlock, err := Lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := childHold(t, dir); got != 3 {
		t.Fatalf("child exit = %d, want 3: Lock after release must use flock", got)
	}
	unlock()
	if got := childHold(t, dir); got != 0 {
		t.Fatalf("child exit = %d, want 0 after unlock", got)
	}
}

func TestSecondHoldWriterInProcessIsBusy(t *testing.T) {
	dir := stateDir(t)
	release, err := HoldWriter(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = HoldWriter(dir); !errors.Is(err, ErrWriterBusy) {
		t.Fatalf("second HoldWriter = %v, want ErrWriterBusy", err)
	}
	release()
	release()
	again, err := HoldWriter(dir)
	if err != nil {
		t.Fatalf("HoldWriter after release: %v", err)
	}
	again()
}

func TestHoldWriterDoesNotAffectOtherDirectories(t *testing.T) {
	held, other := stateDir(t), stateDir(t)
	release, err := HoldWriter(held)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	unlock, err := Lock(other)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if got := childHold(t, other); got != 3 {
		t.Fatalf("other dir child exit = %d, want 3 via flock", got)
	}
}
