// Package config owns the durable local application profile and writer lock.
package discovery

import (
	"encoding/json"
	"errors"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const DefaultTimezone = "America/New_York"

var ErrWriterBusy = errors.New("application writer busy; use cached report")

type Profile struct {
	Version         int                 `json:"version"`
	CollectionPaths []string            `json:"collectionPaths"`
	NativeRoots     map[string][]string `json:"nativeRoots"`
	Workspaces      []string            `json:"workspaces"`
	SourceRoots     []string            `json:"sourceRoots"`
	Timezone        string              `json:"timezone"`
	StateDir        string              `json:"stateDir"`

	IgnorePaths       []string `json:"ignorePaths,omitempty"`
	IgnoreNames       []string `json:"ignoreNames,omitempty"`
	DiscoveryMaxDepth int      `json:"discoveryMaxDepth,omitempty"`

	QuotaLabels map[string]string `json:"quotaLabels,omitempty"`
	Verbose     bool              `json:"verbose,omitempty"`
}

func DefaultPath() (string, error) {
	d, e := os.UserConfigDir()
	return filepath.Join(d, "tokenbadger", "profile.json"), e
}
func DefaultState() (string, error) {
	d := os.Getenv("XDG_STATE_HOME")
	if d == "" {
		h, e := os.UserHomeDir()
		if e != nil {
			return "", e
		}
		d = filepath.Join(h, ".local", "state")
	}
	if !filepath.IsAbs(d) {
		return "", errors.New("state home must be absolute")
	}
	return filepath.Join(d, "tokenbadger"), nil
}
func Load(path string) (Profile, error) {
	p := Profile{Version: 1, Workspaces: []string{}, SourceRoots: []string{}, Timezone: DefaultTimezone}
	d, e := DefaultState()
	if e != nil {
		return p, e
	}
	p.StateDir = d
	if path == "" {
		path, e = DefaultPath()
		if e != nil {
			return p, e
		}
	}
	if e = SafePath(path, false); e != nil {
		return p, e
	}
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return p, nil
	}
	if e != nil {
		return p, e
	}
	if len(b) > 65536 {
		return p, errors.New("profile too large")
	}
	if e = json.Unmarshal(b, &p); e != nil {
		return p, e
	}
	if p.Version != 1 {
		return p, errors.New("unsupported profile version")
	}
	if p.StateDir == "" {
		p.StateDir = d
	}
	if !filepath.IsAbs(p.StateDir) {
		return p, errors.New("stateDir must be absolute")
	}
	if e = p.ValidateIgnore(); e != nil {
		return p, e
	}
	if e = p.ValidateQuotaLabels(); e != nil {
		return p, e
	}
	if p.Timezone == "" {
		p.Timezone = DefaultTimezone
	}
	_, e = Zone(p.Timezone)
	return p, e
}
func Zone(name string) (*time.Location, error) {
	if name == "" {
		name = DefaultTimezone
	}
	if name == "Local" {
		return time.Local, nil
	}
	return time.LoadLocation(name)
}
func (p Profile) Roots(workspaces, sources []string, env string) ([]collector.Root, error) {
	w := append(append([]string{}, p.Workspaces...), workspaces...)
	s := append(append([]string{}, p.SourceRoots...), sources...)
	if env != "" {
		if !filepath.IsAbs(env) {
			return nil, errors.New("TOKENBADGER_ACTIVITY_ROOT must be absolute")
		}
		s = append(s, env)
	}
	if len(w)+len(s) == 0 {
		return []collector.Root{}, nil
	}
	roots, e := collector.Register(w, s, "", "")
	if e != nil {
		return nil, e
	}
	if StateOverlapsSources(roots, p.StateDir) {
		return nil, errors.New("stateDir overlaps registered sources")
	}
	return roots, nil
}

// SafePath rejects links, foreign owners and writable private-state ancestors.
func SafePath(path string, directory bool) error {
	if !filepath.IsAbs(path) {
		return errors.New("owned state path must be absolute")
	}
	current := "/"
	for _, part := range strings.Split(filepath.Clean(path), "/") {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		st, e := os.Lstat(current)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return errors.New("linked owned state path")
		}
		stat := st.Sys().(*syscall.Stat_t)
		if current == path {
			if stat.Uid != uint32(os.Getuid()) || st.Mode().Perm()&0077 != 0 {
				return errors.New("unsafe owned state permissions")
			}
			if directory && !st.IsDir() {
				return errors.New("state must be a directory")
			}
			if !directory && (!st.Mode().IsRegular() || stat.Nlink != 1) {
				return errors.New("state must be a private regular file")
			}
		} else if !st.IsDir() || (st.Mode().Perm()&0022 != 0 && st.Mode()&os.ModeSticky == 0) {
			return errors.New("unsafe owned state ancestor")
		}
	}
	return nil
}
func EnsureState(dir string) error {
	if e := SafePath(dir, true); e != nil {
		return e
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	return SafePath(dir, true)
}
func Lock(dir string) (func(), error) {
	if h := holdFor(dir); h != nil {
		if !h.mu.TryLock() {
			return nil, ErrWriterBusy
		}
		return h.mu.Unlock, nil
	}
	return flockWriter(dir)
}
func Save(path string, p Profile) error {
	if e := SafePath(path, false); e != nil {
		return e
	}
	dir := filepath.Dir(path)
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	b, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".profile-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), path)
}
