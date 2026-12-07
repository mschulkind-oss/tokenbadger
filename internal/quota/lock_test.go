package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAcquireRecorderLock_ExclusiveAndNamesHolder(t *testing.T) {
	dir := t.TempDir()

	lock1, err := AcquireRecorderLock(dir)
	if err != nil {
		t.Fatalf("first AcquireRecorderLock failed: %v", err)
	}
	defer func() { _ = lock1.Release() }()

	lock2, err := AcquireRecorderLock(dir)
	if err == nil {
		_ = lock2.Release()
		t.Fatal("expected second AcquireRecorderLock to fail while lock1 is held")
	}
	pidStr := fmt.Sprintf("pid=%d", os.Getpid())
	if !strings.Contains(err.Error(), pidStr) {
		t.Fatalf("expected error %q to name holder (%s)", err.Error(), pidStr)
	}
	if !strings.Contains(err.Error(), RecorderLockFilename) {
		t.Fatalf("expected error %q to name lockfile %s", err.Error(), RecorderLockFilename)
	}

	if err := lock1.Release(); err != nil {
		t.Fatalf("Release failed: %v", err)
	}

	lock3, err := AcquireRecorderLock(dir)
	if err != nil {
		t.Fatalf("AcquireRecorderLock after Release failed: %v", err)
	}
	_ = lock3.Release()
}

func TestAcquireRecorderLock_RefusesUnwritableRoot(t *testing.T) {
	// A regular file as durableDir is never writable as a directory, even as root.
	notADir := filepath.Join(t.TempDir(), "file-not-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if lock, err := AcquireRecorderLock(notADir); err == nil {
		_ = lock.Release()
		t.Fatal("expected AcquireRecorderLock to fail when durable root is not writable/directory")
	}

	if os.Geteuid() != 0 {
		roDir := t.TempDir()
		if err := os.Chmod(roDir, 0555); err != nil {
			t.Fatalf("Chmod: %v", err)
		}
		defer func() { _ = os.Chmod(roDir, 0755) }()
		lock, err := AcquireRecorderLock(roDir)
		if err == nil {
			_ = lock.Release()
			t.Fatal("expected AcquireRecorderLock to fail on read-only durable root")
		}
		if !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("expected read-only hint in error, got: %v", err)
		}
	}
}
