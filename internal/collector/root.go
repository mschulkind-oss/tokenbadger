package collector

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"golang.org/x/sys/unix"
)

const RelativeRoot = ".yolo/tokenbadger/v1"
const MaxRoots = 32

// Root is host registration metadata, never producer-supplied path metadata.
// Path is the exact activity-v1 directory; Workspace and Name are host attribution.
type RegistrationKind string

const (
	WorkspaceRegistration RegistrationKind = "workspace"
	ActivityRegistration  RegistrationKind = "activity-only"
)

// Only WorkspaceRegistration authorizes the historical workspace transformation.
// An exact activity root is not an implicit recursive history root.
type Root struct {
	Path, Workspace, Name string
	Kind                  RegistrationKind
}

func displayName(path string) string {
	name := filepath.Base(path)
	if len(name) > 160 {
		name = name[:160]
		for !utf8.ValidString(name) {
			name = name[:len(name)-1]
		}
	}
	return strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '?'
		}
		return r
	}, name)
}
func safeConfiguredPath(path string) bool {
	if len(path) > 4096 || !utf8.ValidString(path) {
		return false
	}
	for _, character := range path {
		if character < 32 || character == 127 {
			return false
		}
	}
	return true
}

// Register never uses publisher workspace metadata to select a filesystem path.
// Workspace flags map a host workspace to its standard activity root. Exact
// source-root flags use that root itself as attribution, not an inferred workspace.
// An absolute environment root overrides only the default cwd activity root.
func Register(workspaces, sourceRoots []string, cwd, environmentRoot string) ([]Root, error) {
	if len(workspaces)+len(sourceRoots) == 0 {
		if environmentRoot != "" {
			if !filepath.IsAbs(environmentRoot) {
				return nil, errors.New("TOKENBADGER_ACTIVITY_ROOT must be absolute")
			}
			root, err := filepath.Abs(environmentRoot)
			if err != nil {
				return nil, err
			}
			workspace, err := filepath.Abs(cwd)
			if err != nil {
				return nil, err
			}
			if !safeConfiguredPath(root) || !safeConfiguredPath(workspace) {
				return nil, errors.New("configured path outside supported bounds")
			}
			return []Root{{Path: root, Workspace: workspace, Name: displayName(workspace), Kind: WorkspaceRegistration}}, nil
		}
		workspaces = []string{cwd}
	}
	if len(workspaces)+len(sourceRoots) > MaxRoots {
		return nil, errors.New("too many registered roots (maximum 32)")
	}
	roots := []Root{}
	seen := map[string]bool{}
	add := func(path, workspace string, kind RegistrationKind) {
		if !seen[path] {
			seen[path] = true
			roots = append(roots, Root{Path: path, Workspace: workspace, Name: displayName(workspace), Kind: kind})
		}
	}
	for _, workspace := range workspaces {
		path, err := filepath.Abs(workspace)
		if err != nil {
			return nil, err
		}
		if !safeConfiguredPath(path) || !safeConfiguredPath(filepath.Join(path, RelativeRoot)) {
			return nil, errors.New("workspace path outside supported bounds")
		}
		add(filepath.Join(path, RelativeRoot), path, WorkspaceRegistration)
	}
	for _, root := range sourceRoots {
		path, err := filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		if !safeConfiguredPath(path) {
			return nil, errors.New("source root path outside supported bounds")
		}
		add(path, path, ActivityRegistration)
	}
	return roots, nil
}

// Walk every component using directory descriptors, so even ancestor symlinks and
// replacement races cannot redirect reads outside the explicitly registered tree.
func openRoot(path string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("absolute root required")
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(canonicalDarwinSystemRoot(filepath.Clean(path)), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if e != nil {
			return nil, e
		}
		fd = next
	}
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		unix.Close(fd)
		return nil, err
	}
	if stat.Uid != uint32(os.Getuid()) || stat.Mode&0077 != 0 {
		unix.Close(fd)
		return nil, errors.New("unsafe root permissions or ownership")
	}
	return os.NewFile(uintptr(fd), path), nil
}

// canonicalDarwinSystemRoot rewrites Apple's root-owned /var, /tmp, and /etc
// OS symlinks to their /private/* targets on macOS so paths under t.TempDir()
// (/var/folders/...) do not fail O_DIRECTORY|O_NOFOLLOW with ENOTDIR.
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

func readSource(root *os.File, name string) ([]byte, error) {
	if !strings.HasSuffix(name, ".json") || !activity.SafeProducerID(strings.TrimSuffix(name, ".json")) {
		return nil, activity.ErrInvalid
	}
	fd, err := unix.Openat(int(root.Fd()), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil {
		return nil, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) || stat.Mode&0077 != 0 || stat.Size > activity.MaxFileBytes {
		return nil, activity.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(file, activity.MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > activity.MaxFileBytes {
		return nil, activity.ErrInvalid
	}
	return data, nil
}
