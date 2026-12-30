package activity

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

const maxReplayBytes = 16 << 20
const maxSnapshotBytes = 1 << 20
const maxHistoryBytes = 4 << 20

type journal struct {
	dir         string
	lock        *os.File
	diagnostics []Diagnostic
	truncated   bool
}

func openJournal(dir, lockDir string) (*journal, []Observation, error) {
	return openJournalAt(dir, lockDir, time.Now())
}
func openJournalAt(dir, lockDir string, now time.Time) (*journal, []Observation, error) {
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, nil, err
		}
		dir = filepath.Join(cache, "tokenbadger", "quota")
	}
	if lockDir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, nil, err
		}
		lockDir = filepath.Join(cache, "tokenbadger", "quota")
	}
	if err := secureDir(lockDir); err != nil {
		return nil, nil, err
	}
	lockPath := filepath.Join(lockDir, "poller.lock")
	lf, err := openSafeFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lf.Close()
		return nil, nil, errors.New("poller lock unavailable")
	}
	if err := secureDir(dir); err != nil {
		syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)
		lf.Close()
		return nil, nil, err
	}
	j := &journal{dir: dir, lock: lf}
	obs, err := j.replay(now)
	if err != nil {
		j.close()
		return nil, nil, err
	}
	return j, obs, nil
}
func (j *journal) close() {
	if j.lock != nil {
		syscall.Flock(int(j.lock.Fd()), syscall.LOCK_UN)
		j.lock.Close()
		j.lock = nil
	}
}
func secureDir(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	abs = canonicalDarwinSystemRoot(abs)
	cur := string(filepath.Separator)
	for _, part := range strings.Split(abs, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, e := os.Lstat(cur)
		if os.IsNotExist(e) {
			if e = os.Mkdir(cur, 0700); e != nil && !os.IsExist(e) {
				return errors.New("state directory unavailable")
			}
			info, e = os.Lstat(cur)
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return errors.New("unsafe state directory")
		}
		if info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return errors.New("unsafe state directory permissions")
		}
		if cur == abs {
			st, ok := info.Sys().(*syscall.Stat_t)
			if !ok || st.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0077 != 0 {
				return errors.New("unsafe state directory permissions")
			}
		}
	}
	return nil
}
func openSafeFile(path string, flags int, mode os.FileMode) (*os.File, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, errors.New("unsafe state file")
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 || info.Mode().Perm()&0077 != 0 {
			return nil, errors.New("unsafe state file permissions")
		}
	} else if !os.IsNotExist(err) {
		return nil, errors.New("state file unavailable")
	}
	fd, err := syscall.Open(path, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, uint32(mode.Perm()))
	if err != nil {
		return nil, errors.New("state file unavailable")
	}
	f := os.NewFile(uintptr(fd), path)
	info, err = f.Stat()
	if err != nil {
		f.Close()
		return nil, errors.New("state file unavailable")
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || st.Uid != uint32(os.Getuid()) || st.Nlink != 1 || info.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("unsafe state file")
	}
	return f, nil
}
func openReadNoFollow(path string) (*os.File, error) {
	fd, err := syscall.Open(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}
func (j *journal) append(o Observation) error {
	name := filepath.Join(j.dir, "observations-"+o.ObservedAt.UTC().Format("2006-01-02")+".jsonl")
	f, err := openSafeFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	data, err := json.Marshal(o)
	if err == nil {
		var n int
		n, err = f.Write(append(data, '\n'))
		if err == nil && n != len(data)+1 {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.New("observation storage failed")
	}
	directory, err := os.Open(j.dir)
	if err != nil {
		return errors.New("observation storage failed")
	}
	err = directory.Sync()
	closeErr = directory.Close()
	if err != nil || closeErr != nil {
		return errors.New("observation storage failed")
	}
	return nil
}
func (j *journal) replay(now time.Time) ([]Observation, error) {
	entries, err := os.ReadDir(j.dir)
	if err != nil {
		return nil, errors.New("history unavailable")
	}
	var files []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "observations-") && strings.HasSuffix(entry.Name(), ".jsonl") {
			files = append(files, filepath.Join(j.dir, entry.Name()))
		}
	}
	sort.Strings(files)
	var content []byte
	for i := len(files) - 1; i >= 0 && len(content) < maxReplayBytes; i-- {
		f, e := openSafeFile(files[i], os.O_RDONLY, 0600)
		if e != nil {
			j.diagnostics = incrementDiagnostic(j.diagnostics, "history-read-failed")
			continue
		}
		info, e := f.Stat()
		if e != nil {
			f.Close()
			j.diagnostics = incrementDiagnostic(j.diagnostics, "history-read-failed")
			continue
		}
		remaining := maxReplayBytes - len(content)
		start := info.Size() - int64(remaining)
		if start < 0 {
			start = 0
		}
		if start > 0 {
			j.truncated = true
		}
		if _, e = f.Seek(start, io.SeekStart); e != nil {
			f.Close()
			j.diagnostics = incrementDiagnostic(j.diagnostics, "history-read-failed")
			continue
		}
		b, e := io.ReadAll(io.LimitReader(f, int64(remaining)))
		f.Close()
		if e != nil {
			j.diagnostics = incrementDiagnostic(j.diagnostics, "history-read-failed")
			continue
		}
		if start > 0 {
			if nl := bytes.IndexByte(b, '\n'); nl >= 0 {
				b = b[nl+1:]
			} else {
				b = nil
			}
		}
		if len(b) > 0 && len(content) > 0 && b[len(b)-1] != '\n' {
			b = append(b, '\n')
		}
		content = append(b, content...)
	}
	if len(content) >= maxReplayBytes {
		j.truncated = true
	}
	var out []Observation
	scanner := bufio.NewScanner(strings.NewReader(string(content)))
	scanner.Buffer(make([]byte, 4096), maxProviderBody*4)
	for scanner.Scan() {
		line := scanner.Bytes()
		var o Observation
		if json.Unmarshal(line, &o) != nil || o.SchemaVersion != SchemaVersion || o.ID == "" {
			j.diagnostics = incrementDiagnostic(j.diagnostics, "history-malformed")
			continue
		}
		out = append(out, o)
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		j.diagnostics = incrementDiagnostic(j.diagnostics, "history-malformed")
	}
	sort.Slice(out, func(i, k int) bool {
		if out[i].ObservedAt.Equal(out[k].ObservedAt) {
			return out[i].ID < out[k].ID
		}
		return out[i].ObservedAt.Before(out[k].ObservedAt)
	})
	if len(out) > MaxObservations {
		out = out[len(out)-MaxObservations:]
		j.truncated = true
	}
	cutoff := now.UTC().AddDate(0, 0, -RetentionDays)
	i := 0
	for i < len(out) && out[i].ObservedAt.Before(cutoff) {
		i++
	}
	if i > 0 {
		out = out[i:]
		j.truncated = true
	}
	return out, nil
}
