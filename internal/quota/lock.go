package quota

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
)

// RecorderLockFilename is the exclusive advisory lockfile placed in the
// durable root by the quota recorder at startup.
const RecorderLockFilename = "quota_recorder.lock"

// LockHolder describes the recorder process holding RecorderLockFilename.
type LockHolder struct {
	PID          int       `json:"pid"`
	Hostname     string    `json:"hostname,omitempty"`
	StartedAt    time.Time `json:"started_at"`
	BuildVersion string    `json:"build_version,omitempty"`
}

func (h LockHolder) describe() string {
	var parts []string
	if h.PID > 0 {
		parts = append(parts, fmt.Sprintf("pid=%d", h.PID))
	}
	if h.Hostname != "" {
		parts = append(parts, fmt.Sprintf("host=%s", h.Hostname))
	}
	if !h.StartedAt.IsZero() {
		parts = append(parts, fmt.Sprintf("started=%s", h.StartedAt.UTC().Format(time.RFC3339)))
	}
	if len(parts) == 0 {
		return "unknown holder"
	}
	return strings.Join(parts, " ")
}

// RecorderLock represents an exclusive advisory lock on durableDir.
type RecorderLock struct {
	file   *os.File
	path   string
	holder LockHolder
}

// AcquireRecorderLock opens (or creates) quota_recorder.lock in durableDir and
// acquires a non-blocking exclusive advisory flock. It refuses to start if
// durableDir is read-only/unwritable or if another recorder holds the lock
// (naming the holder in the returned error).
func AcquireRecorderLock(durableDir string) (*RecorderLock, error) {
	if durableDir == "" {
		return nil, fmt.Errorf("quota recorder lock requires a non-empty durable root")
	}

	if err := os.MkdirAll(durableDir, 0755); err != nil {
		return nil, fmt.Errorf("quota recorder cannot prepare durable root %q (may be read-only): %w", durableDir, err)
	}

	lockPath := filepath.Join(durableDir, RecorderLockFilename)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("quota recorder cannot open lockfile %s (durable root may be read-only): %w", lockPath, err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		holderDesc := readHolderDescription(f)
		_ = f.Close()
		return nil, fmt.Errorf("another quota recorder holds lock %s (%s): %w", lockPath, holderDesc, err)
	}

	hostname, _ := os.Hostname()
	holder := LockHolder{
		PID:          os.Getpid(),
		Hostname:     hostname,
		StartedAt:    time.Now().UTC(),
		BuildVersion: buildinfo.Version(),
	}
	data, err := json.Marshal(holder)
	if err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("failed to encode recorder lock holder: %w", err)
	}
	data = append(data, '\n')

	if err := f.Truncate(0); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("failed to truncate lockfile %s: %w", lockPath, err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("failed to seek lockfile %s: %w", lockPath, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		return nil, fmt.Errorf("failed to write lockfile %s: %w", lockPath, err)
	}
	_ = f.Sync()

	return &RecorderLock{
		file:   f,
		path:   lockPath,
		holder: holder,
	}, nil
}

// Release unlocks and closes the recorder lockfile.
func (l *RecorderLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}

// Path returns the path to the lockfile.
func (l *RecorderLock) Path() string {
	if l == nil {
		return ""
	}
	return l.path
}

// Holder returns the metadata written by this lock holder.
func (l *RecorderLock) Holder() LockHolder {
	if l == nil {
		return LockHolder{}
	}
	return l.holder
}

func readHolderDescription(f *os.File) string {
	if _, err := f.Seek(0, 0); err != nil {
		return "unknown holder"
	}
	buf := make([]byte, 4096)
	n, err := f.Read(buf)
	if err != nil || n == 0 {
		return "unknown holder"
	}
	raw := strings.TrimSpace(string(buf[:n]))
	if raw == "" {
		return "unknown holder"
	}
	var h LockHolder
	if err := json.Unmarshal([]byte(raw), &h); err == nil {
		return h.describe()
	}
	return raw
}
