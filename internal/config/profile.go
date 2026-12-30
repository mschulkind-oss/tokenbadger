// Package config owns the durable local application profile and writer lock.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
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
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "tokenbadger", "profile.json"), nil
}
func ProfilesDir() (string, error) {
	d, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "tokenbadger", "profiles"), nil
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

// ValidateProfileName checks that name is a safe single-segment profile identifier.
func ValidateProfileName(name string) error {
	if name == "" {
		return errors.New("profile name must not be empty")
	}
	if len(name) > 64 {
		return errors.New("profile name too long")
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isExtra := i > 0 && (c == '-' || c == '_' || c == '.')
		if !isAlphaNum && !isExtra {
			return fmt.Errorf("invalid profile name %q: unsafe character %q", name, c)
		}
	}
	return nil
}

func NamedProfilePath(name string) (string, error) {
	if err := ValidateProfileName(name); err != nil {
		return "", err
	}
	dir, err := ProfilesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name+".json"), nil
}

func NamedProfileState(name string) (string, error) {
	if err := ValidateProfileName(name); err != nil {
		return "", err
	}
	base, err := DefaultState()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "profiles", name), nil
}

type ResolvedProfile struct {
	Name       string
	Path       string
	DefaultDir string
	IsNamed    bool
	IsDefault  bool
}

// ResolveProfile interprets spec as the default profile (empty), an explicit
// file path (contains a path separator or ends in .json), or a named profile.
func ResolveProfile(spec string) (ResolvedProfile, error) {
	if spec == "" {
		path, err := DefaultPath()
		if err != nil {
			return ResolvedProfile{}, err
		}
		stateDir, err := DefaultState()
		if err != nil {
			return ResolvedProfile{}, err
		}
		return ResolvedProfile{
			Path:       path,
			DefaultDir: stateDir,
			IsDefault:  true,
		}, nil
	}
	if strings.ContainsRune(spec, '/') || strings.HasSuffix(spec, ".json") {
		stateDir, err := DefaultState()
		if err != nil {
			return ResolvedProfile{}, err
		}
		return ResolvedProfile{
			Path:       spec,
			DefaultDir: stateDir,
		}, nil
	}
	if err := ValidateProfileName(spec); err != nil {
		return ResolvedProfile{}, err
	}
	path, err := NamedProfilePath(spec)
	if err != nil {
		return ResolvedProfile{}, err
	}
	stateDir, err := NamedProfileState(spec)
	if err != nil {
		return ResolvedProfile{}, err
	}
	return ResolvedProfile{
		Name:       spec,
		Path:       path,
		DefaultDir: stateDir,
		IsNamed:    true,
	}, nil
}

type ProfileInfo struct {
	Name            string   `json:"name,omitempty"`
	Default         bool     `json:"default,omitempty"`
	Path            string   `json:"path"`
	Exists          bool     `json:"exists"`
	StateDir        string   `json:"stateDir,omitempty"`
	Timezone        string   `json:"timezone,omitempty"`
	Workspaces      []string `json:"workspaces,omitempty"`
	SourceRoots     []string `json:"sourceRoots,omitempty"`
	CollectionPaths []string `json:"collectionPaths,omitempty"`
	Error           string   `json:"error,omitempty"`
}

func InspectProfile(spec string) (ProfileInfo, error) {
	resolved, err := ResolveProfile(spec)
	if err != nil {
		return ProfileInfo{}, err
	}
	_, statErr := os.Lstat(resolved.Path)
	info := ProfileInfo{
		Name:    resolved.Name,
		Default: resolved.IsDefault,
		Path:    resolved.Path,
		Exists:  statErr == nil,
	}
	p, loadErr := Load(spec)
	if loadErr != nil {
		info.Error = loadErr.Error()
		info.StateDir = resolved.DefaultDir
		return info, loadErr
	}
	info.StateDir = p.StateDir
	info.Timezone = p.Timezone
	info.Workspaces = append([]string(nil), p.Workspaces...)
	info.SourceRoots = append([]string(nil), p.SourceRoots...)
	info.CollectionPaths = append([]string(nil), p.CollectionPaths...)
	return info, nil
}

func ListProfiles() ([]ProfileInfo, error) {
	var out []ProfileInfo
	defaultPath, err := DefaultPath()
	if err == nil {
		if _, statErr := os.Lstat(defaultPath); statErr == nil {
			info, _ := InspectProfile("")
			out = append(out, info)
		}
	}
	profilesDir, err := ProfilesDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(profilesDir)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var named []ProfileInfo
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		fileName := entry.Name()
		if strings.HasPrefix(fileName, ".") || !strings.HasSuffix(fileName, ".json") {
			continue
		}
		name := strings.TrimSuffix(fileName, ".json")
		if err := ValidateProfileName(name); err != nil {
			named = append(named, ProfileInfo{
				Name:   name,
				Path:   filepath.Join(profilesDir, fileName),
				Exists: true,
				Error:  err.Error(),
			})
			continue
		}
		info, _ := InspectProfile(name)
		named = append(named, info)
	}
	sort.Slice(named, func(i, j int) bool {
		return named[i].Name < named[j].Name
	})
	return append(out, named...), nil
}

func Load(path string) (Profile, error) {
	resolved, e := ResolveProfile(path)
	if e != nil {
		return Profile{}, e
	}
	p := Profile{
		Version:     1,
		Workspaces:  []string{},
		SourceRoots: []string{},
		Timezone:    DefaultTimezone,
		StateDir:    resolved.DefaultDir,
	}
	path = resolved.Path
	if e = SafePath(path, false); e != nil {
		return p, e
	}
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		if os.IsNotExist(e) || errors.Is(e, unix.ENOENT) {
			return p, nil
		}
		return p, e
	}
	f := os.NewFile(uintptr(fd), path)
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	f.Close()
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
		p.StateDir = resolved.DefaultDir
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
	path = canonicalDarwinSystemRoot(filepath.Clean(path))
	current := "/"
	for _, part := range strings.Split(path, "/") {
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

// canonicalDarwinSystemRoot rewrites Apple's root-owned /var, /tmp, and /etc
// OS symlinks to their /private/* targets on macOS so paths under t.TempDir()
// (/var/folders/...) or /tmp do not trip SafePath's user-symlink guard.
func canonicalDarwinSystemRoot(clean string) string {
	if runtime.GOOS != "darwin" {
		return clean
	}
	for _, prefix := range []string{"/var", "/tmp", "/etc"} {
		if clean == prefix || strings.HasPrefix(clean, prefix+"/") {
			return "/private" + clean
		}
	}
	return clean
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
	resolved, e := ResolveProfile(path)
	if e != nil {
		return e
	}
	path = resolved.Path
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
