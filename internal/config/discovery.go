package config

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
	"golang.org/x/sys/unix"
)

const discoveryBudget = 256

// queueCap leaves one slot of maxResume for the counters entry.
var queueCap = maxResume - 1

const maxResume = 16384

// maxShallowChildren bounds the per-pass sweep of one collection's direct children.
const maxShallowChildren = 32768

const maxDiscoveryBytes = 32 << 20

type continuation struct {
	Collection string
	Relative   string
	Offset     int64
	// Stats marks the single bookkeeping entry that carries per-walk counters across passes.
	Stats map[string]int `json:",omitempty"`
}

// walkCounters are informational: they never make a walk incomplete.
var walkCounters = []string{"discovery-depth-limit", "discovery-ignored", "discovery-queue-limit", "discovery-unreadable"}

func validDiscoveryPath(p string) bool {
	if !filepath.IsAbs(p) || len(p) > 4096 || !utf8.ValidString(p) {
		return false
	}
	for _, r := range p {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}
func cleanPaths(paths []string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range paths {
		if !validDiscoveryPath(p) {
			return nil, errors.New("invalid discovery path")
		}
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}
func (p Profile) discoveryPaths() ([]string, map[string][]string, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return nil, nil, e
	}
	collections, e := cleanPaths(p.CollectionPaths)
	if e != nil {
		return nil, nil, e
	}
	native := p.NativeRoots
	if native == nil {
		base := os.Getenv("CLAUDE_CONFIG_DIR")
		if base == "" {
			base = filepath.Join(home, ".claude")
		}
		if !validDiscoveryPath(base) {
			return nil, nil, errors.New("invalid Claude projects root configuration")
		}
		native = map[string][]string{"claude": {filepath.Join(base, "projects")}, "pi": {filepath.Join(home, ".pi", "agent", "sessions")}}
	}
	result := map[string][]string{}
	for kind, paths := range native {
		if kind != "claude" && kind != "pi" {
			return nil, nil, errors.New("unsupported native history type")
		}
		result[kind], e = cleanPaths(paths)
		if e != nil {
			return nil, nil, e
		}
	}
	return collections, result, nil
}

// openDiscoveryDirectory follows no links, including in configured ancestors.
// Metadata traversal uses directory descriptors; it never opens marker payloads.
func openDiscoveryDirectory(path string) (*os.File, error) {
	fd, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	for _, part := range strings.Split(canonicalDarwinSystemRoot(filepath.Clean(path)), "/") {
		if part == "" {
			continue
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil {
		unix.Close(fd)
		return nil, e
	}
	if st.Uid != uint32(os.Getuid()) || st.Mode&0444 == 0 || st.Mode&0111 == 0 {
		unix.Close(fd)
		return nil, errors.New("inaccessible discovery directory")
	}
	return os.NewFile(uintptr(fd), path), nil
}
func marker(f *os.File, name string) bool {
	var st unix.Stat_t
	if unix.Fstatat(int(f.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return false
	}
	if name == ".yolo" {
		return true
	}
	return st.Mode&unix.S_IFMT == unix.S_IFDIR || (st.Mode&unix.S_IFMT == unix.S_IFREG && st.Nlink == 1)
}
func generatedDirectory(name string) bool {
	switch name {
	case ".wharf", ".direnv", "site-packages", "dist-packages":
		return true
	}
	return false
}

func generatedPath(relative string) bool {
	for _, part := range strings.Split(filepath.Clean(relative), string(filepath.Separator)) {
		if generatedDirectory(part) {
			return true
		}
	}
	return false
}

func pruned(name string) bool {
	if generatedDirectory(name) {
		return true
	}
	switch name {
	case ".git", ".yolo", ".claude", ".pi", "node_modules", "vendor", ".cache", ".npm", ".venv", "venv", "__pycache__", ".local",
		".pants.d", ".tox", ".mypy_cache", ".pytest_cache", ".gradle", ".terraform", ".next", ".turbo":
		return true
	}
	return false
}

// cacheDirectory recognizes build output by structure: a Go module cache is
// pkg/mod, and a Rust build directory holds CACHEDIR.TAG or sits beside Cargo.toml.
func cacheDirectory(parent *os.File, parentName, name string) bool {
	switch name {
	case "mod":
		return parentName == "pkg"
	case "target":
		var st unix.Stat_t
		fd := int(parent.Fd())
		return unix.Fstatat(fd, "target/CACHEDIR.TAG", &st, unix.AT_SYMLINK_NOFOLLOW) == nil || unix.Fstatat(fd, "Cargo.toml", &st, unix.AT_SYMLINK_NOFOLLOW) == nil
	}
	return false
}

// modCachePath reports a pkg/mod pair in a relative path; retained inventory has no directory handle.
func modCachePath(relative string) bool {
	parts := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	for i := 1; i < len(parts); i++ {
		if parts[i] == "mod" && parts[i-1] == "pkg" {
			return true
		}
	}
	return false
}

func continuationDepth(c continuation) int {
	if c.Relative == "." {
		return 0
	}
	return strings.Count(c.Relative, string(filepath.Separator)) + 1
}

// sweepShallow registers the collection and each of its direct children that carry a workspace marker.
func sweepShallow(collection, stateDir string, ignore ignoreSet, roots map[string]collector.Root) {
	register := func(path string) (*os.File, bool) {
		f, err := openDiscoveryDirectory(path)
		if err != nil {
			return nil, false
		}
		if marker(f, ".git") || marker(f, ".yolo") {
			if registered, err := collector.Register([]string{path}, nil, "", ""); err == nil {
				roots[registered[0].Path] = registered[0]
			}
		}
		return f, true
	}
	f, ok := register(collection)
	if !ok {
		return
	}
	defer f.Close()
	var offset int64
	for seen := 0; seen < maxShallowChildren; {
		names, next, done, err := directoryPage(f, offset)
		if err != nil {
			return
		}
		for _, name := range names {
			seen++
			child := filepath.Join(collection, name)
			if pruned(name) || ignore.ignoredName(name) || ignore.ignoredPath(child) || cacheDirectory(f, filepath.Base(collection), name) || pathContains(stateDir, child) {
				continue
			}
			if cf, ok := register(child); ok {
				cf.Close()
			}
		}
		if done {
			return
		}
		offset = next
	}
}

// Discover performs a bounded metadata-only pass. Incomplete passes retain known
// authorized membership, and continue fairly from an atomic persisted queue.
func (p Profile) Discover(ctx context.Context, prior collector.DiscoverySnapshot) (collector.DiscoverySnapshot, error) {
	s, _, e := p.DiscoverCounted(ctx, prior)
	return s, e
}

// DiscoverCounted is Discover that also reports how many queued directories it expanded.
func (p Profile) DiscoverCounted(ctx context.Context, prior collector.DiscoverySnapshot) (collector.DiscoverySnapshot, int, error) {
	collections, native, e := p.discoveryPaths()
	if e != nil {
		return collector.DiscoverySnapshot{}, 0, e
	}
	if e = p.ValidateIgnore(); e != nil {
		return collector.DiscoverySnapshot{}, 0, e
	}
	if e = p.ValidateDiscoveryState(); e != nil {
		return collector.DiscoverySnapshot{}, 0, e
	}
	direct, e := p.Roots(nil, nil, "")
	if e != nil {
		return collector.DiscoverySnapshot{}, 0, e
	}
	s := collector.DiscoverySnapshot{Version: 1, Collections: collections, NativeRoots: native, Roots: []collector.Root{}, Diagnostics: []collector.DiscoveryDiagnostic{}, Complete: true}
	counts := map[string]int{}
	diagnose := func(code string) { counts[code]++; s.Complete = false }
	// Preserve failures across a multi-pass cycle; never label only its last page ready.
	if len(prior.Resume) > 0 && slices.Equal(collections, prior.Collections) {
		for _, d := range prior.Diagnostics {
			if d.Code == "collection-unavailable" || d.Code == "workspace-invalid" || d.Code == "discovery-continuation-invalid" {
				if d.Count > 0 {
					counts[d.Code] = d.Count
					s.Complete = false
				}
			}
		}
	}
	allowed := map[string]bool{}
	ignores := map[string]ignoreSet{}
	for _, c := range collections {
		allowed[c] = true
		ignores[c] = p.ignoreFor(c)
	}
	maxDepth := p.maxDepth()
	info := map[string]int{}
	roots := map[string]collector.Root{}
	for _, r := range direct {
		roots[r.Path] = r
	}
	for _, r := range prior.Roots {
		if r.Kind != collector.WorkspaceRegistration || !validDiscoveryPath(r.Workspace) || r.Path != filepath.Join(r.Workspace, collector.RelativeRoot) {
			continue
		}
		for _, c := range collections {
			relative, err := filepath.Rel(c, r.Workspace)
			if pathContains(c, r.Workspace) && err == nil && !generatedPath(relative) && !modCachePath(relative) && !ignores[c].ignored(c, r.Workspace) {
				if _, exists := roots[r.Path]; !exists {
					counts["retained-workspace"]++
				}
				roots[r.Path] = r
				break
			}
		}
	}
	queue := []continuation{}
	if len(prior.Resume) > maxResume {
		diagnose("discovery-continuation-invalid")
	} else {
		for _, raw := range prior.Resume {
			var q continuation
			if json.Unmarshal([]byte(raw), &q) == nil && q.Collection == "" && q.Stats != nil {
				for _, code := range walkCounters {
					info[code] = max(0, q.Stats[code])
				}
				continue
			}
			if json.Unmarshal([]byte(raw), &q) == nil && !allowed[q.Collection] {
				continue
			}
			if json.Unmarshal([]byte(raw), &q) != nil || q.Offset < 0 || filepath.IsAbs(q.Relative) || !validDiscoveryPath(filepath.Join(q.Collection, q.Relative)) || !pathContains(q.Collection, filepath.Join(q.Collection, q.Relative)) {
				diagnose("discovery-continuation-invalid")
				continue
			}
			// A policy change can leave old dependency traversal queued. Drop it
			// without declaring corrupt state or opening those directories again.
			if generatedPath(q.Relative) && !slices.Contains(strings.Split(q.Relative, string(filepath.Separator)), "..") {
				continue
			}
			safe := true
			for _, part := range strings.Split(q.Relative, string(filepath.Separator)) {
				if part == ".." || pruned(part) {
					safe = false
				}
			}
			if !safe || pathContains(p.StateDir, filepath.Join(q.Collection, q.Relative)) {
				diagnose("discovery-continuation-invalid")
				continue
			}
			if ignores[q.Collection].ignored(q.Collection, filepath.Join(q.Collection, q.Relative)) || modCachePath(q.Relative) {
				continue
			}
			queue = append(queue, q)
		}
	}
	if len(queue) == 0 {
		for _, c := range collections {
			queue = append(queue, continuation{Collection: c, Relative: "."})
		}
	} else {
		for _, c := range collections {
			wasConfigured := false
			for _, old := range prior.Collections {
				if old == c {
					wasConfigured = true
				}
			}
			if !wasConfigured {
				queue = append(queue, continuation{Collection: c, Relative: "."})
			}
		}
	}
	// Native locations authorize source reads but discovery does not open histories.
	s.NativeRoots = map[string][]string{}
	for kind, paths := range native {
		for _, n := range paths {
			f, err := openDiscoveryDirectory(n)
			if err == nil {
				f.Close()
				s.NativeRoots[kind] = append(s.NativeRoots[kind], n)
				continue
			}
			known := false
			for _, old := range prior.NativeRoots[kind] {
				if old == n {
					known = true
				}
			}
			if !(os.IsNotExist(err) && p.NativeRoots == nil && !known) {
				s.NativeRoots[kind] = append(s.NativeRoots[kind], n)
				diagnose("native-unavailable")
			}
		}
	}
	// Direct children of each collection are checked every pass, so a new shallow
	// workspace never waits behind a long traversal of deeper directories.
	for _, c := range collections {
		sweepShallow(c, p.StateDir, ignores[c], roots)
	}
	used, expanded := 0, 0
	for len(queue) > 0 && used < discoveryBudget {
		if ctx.Err() != nil {
			diagnose("discovery-interrupted")
			break
		}
		q := queue[0]
		queue = queue[1:]
		used++
		expanded++
		path := filepath.Join(q.Collection, q.Relative)
		if pathContains(p.StateDir, path) {
			continue
		}
		f, err := openDiscoveryDirectory(path)
		if err != nil && q.Relative != "." {
			info["discovery-unreadable"]++
			continue
		}
		if err != nil {
			known := false
			for _, r := range roots {
				if pathContains(path, r.Workspace) {
					known = true
					break
				}
			}
			if !(os.IsNotExist(err) && p.CollectionPaths == nil && !known) {
				diagnose("collection-unavailable")
			}
			continue
		}
		if marker(f, ".git") || marker(f, ".yolo") {
			registered, err := collector.Register([]string{path}, nil, "", "")
			if err != nil {
				diagnose("workspace-invalid")
			} else {
				roots[registered[0].Path] = registered[0]
			}
		}
		children, offset, done, err := directoryPage(f, q.Offset)
		if err != nil {
			f.Close()
			if q.Relative == "." {
				diagnose("collection-unavailable")
			} else {
				info["discovery-unreadable"]++
			}
			continue
		}
		pending := []continuation{}
		ignore := ignores[q.Collection]
		childDepth := continuationDepth(q) + 1
		for _, name := range children {
			if pruned(name) || cacheDirectory(f, filepath.Base(path), name) {
				continue
			}
			child := filepath.Join(path, name)
			if pathContains(p.StateDir, child) {
				continue
			}
			if ignore.ignoredName(name) || ignore.ignoredPath(child) {
				info["discovery-ignored"]++
				continue
			}
			if childDepth > maxDepth {
				info["discovery-depth-limit"]++
				continue
			}
			pending = append(pending, continuation{Collection: q.Collection, Relative: filepath.Join(q.Relative, name)})
		}
		f.Close()
		if !done {
			pending = append(pending, continuation{Collection: q.Collection, Relative: q.Relative, Offset: offset})
		}
		// Depth-first: children run before their siblings, so the pending set is
		// bounded by depth times page fan-out rather than by tree width.
		queue = append(pending, queue...)
	}
	// Safety net only; a depth-limited depth-first walk does not reach it.
	if len(queue) > queueCap {
		info["discovery-queue-limit"] += len(queue) - queueCap
		queue = queue[:queueCap]
	}
	if len(queue) > 0 {
		diagnose("discovery-partial")
		b, _ := json.Marshal(continuation{Stats: info})
		s.Resume = append(s.Resume, string(b))
	}
	for code, n := range info {
		if n > 0 {
			counts[code] = n
		}
	}
	for _, q := range queue {
		b, _ := json.Marshal(q)
		s.Resume = append(s.Resume, string(b))
	}
	for _, r := range roots {
		s.Roots = append(s.Roots, r)
	}
	sort.Slice(s.Roots, func(i, j int) bool { return s.Roots[i].Path < s.Roots[j].Path })
	codes := []string{}
	for code := range counts {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	for _, code := range codes {
		s.Diagnostics = append(s.Diagnostics, collector.DiscoveryDiagnostic{Code: code, Count: counts[code]})
	}
	return s.Clone(), expanded, nil
}

// directoryPage uses platform directory cookies, not indices or producer reads.
// One fixed-size getdents page bounds allocations and enumeration per visit.
func directoryPage(f *os.File, offset int64) ([]string, int64, bool, error) {
	if _, e := unix.Seek(int(f.Fd()), offset, io.SeekStart); e != nil {
		return nil, offset, false, e
	}
	buf := make([]byte, 4096)
	n, e := unix.ReadDirent(int(f.Fd()), buf)
	if e != nil {
		return nil, offset, false, e
	}
	if n == 0 {
		return nil, offset, true, nil
	}
	names := []string{}
	for pos := 0; pos < n; {
		if n-pos < int(unsafe.Offsetof(unix.Dirent{}.Name)) {
			return nil, offset, false, errors.New("invalid directory metadata")
		}
		d := (*unix.Dirent)(unsafe.Pointer(&buf[pos]))
		size := int(d.Reclen)
		start := int(unsafe.Offsetof(d.Name))
		if size <= start || size > n-pos {
			return nil, offset, false, errors.New("invalid directory metadata")
		}
		raw := buf[pos+start : pos+size]
		end := 0
		for end < len(raw) && raw[end] != 0 {
			end++
		}
		name := string(raw[:end])
		cookie := reflect.ValueOf(d).Elem().FieldByName("Off")
		if cookie.IsValid() {
			offset = cookie.Int()
		} else {
			cookie = reflect.ValueOf(d).Elem().FieldByName("Seekoff")
			if !cookie.IsValid() {
				return nil, offset, false, errors.New("directory cookies unavailable")
			}
			offset = int64(cookie.Uint())
		}
		if name != "." && name != ".." && d.Ino != 0 {
			var st unix.Stat_t
			if unix.Fstatat(int(f.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR {
				names = append(names, name)
			}
		}
		pos += size
	}
	return names, offset, false, nil
}

func ReadDiscovery(stateDir string) (collector.DiscoverySnapshot, error) {
	b, e := ReadDiscoveryBytes(stateDir)
	if e != nil {
		return emptyDiscovery(), e
	}
	return DecodeDiscovery(b)
}

func emptyDiscovery() collector.DiscoverySnapshot {
	return collector.DiscoverySnapshot{Version: 1, Collections: []string{}, Roots: []collector.Root{}, NativeRoots: map[string][]string{}, Diagnostics: []collector.DiscoveryDiagnostic{}}
}

// DecodeDiscovery parses bytes returned by ReadDiscoveryBytes.
func DecodeDiscovery(b []byte) (collector.DiscoverySnapshot, error) {
	if b == nil {
		return emptyDiscovery(), nil
	}
	var s collector.DiscoverySnapshot
	if e := json.Unmarshal(b, &s); e != nil {
		return emptyDiscovery(), errors.New("invalid discovery state")
	}
	if s.Version != 1 {
		return emptyDiscovery(), errors.New("unsupported discovery state version")
	}
	return s.Clone(), nil
}

// ReadDiscoveryBytes returns the persisted file after the ownership checks, or nil when it is absent.
func ReadDiscoveryBytes(stateDir string) ([]byte, error) {
	path := filepath.Join(stateDir, "discovery.json")
	if e := SafePath(path, false); e != nil {
		return nil, e
	}
	d, e := openOwnedDiscoveryState(stateDir)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	defer d.Close()
	fd, e := unix.Openat(int(d.Fd()), "discovery.json", unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var stat unix.Stat_t
	if e = unix.Fstat(fd, &stat); e != nil {
		return nil, e
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG || stat.Nlink != 1 || stat.Uid != uint32(os.Getuid()) || stat.Mode&0077 != 0 {
		return nil, errors.New("unsafe discovery state")
	}
	b, e := io.ReadAll(io.LimitReader(f, maxDiscoveryBytes+1))
	if e != nil {
		return nil, e
	}
	if len(b) > maxDiscoveryBytes {
		return nil, errors.New("discovery state too large")
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// EncodeDiscovery returns the exact bytes SaveDiscovery would persist.
func EncodeDiscovery(s collector.DiscoverySnapshot) ([]byte, error) {
	if s.Version != 1 {
		return nil, errors.New("unsupported discovery state version")
	}
	b, e := json.Marshal(s.Clone())
	if e != nil {
		return nil, e
	}
	if len(b) > maxDiscoveryBytes {
		return nil, errors.New("discovery state too large")
	}
	return b, nil
}

// SaveDiscovery assumes the caller holds the existing application writer lock.
func SaveDiscovery(stateDir string, s collector.DiscoverySnapshot) error {
	if e := EnsureState(stateDir); e != nil {
		return e
	}
	path := filepath.Join(stateDir, "discovery.json")
	if e := SafePath(path, false); e != nil {
		return e
	}
	b, e := EncodeDiscovery(s)
	if e != nil {
		return e
	}
	d, e := openOwnedDiscoveryState(stateDir)
	if e != nil {
		return e
	}
	defer d.Close()
	var random [12]byte
	if _, e = rand.Read(random[:]); e != nil {
		return e
	}
	name := ".discovery-" + hex.EncodeToString(random[:])
	fd, e := unix.Openat(int(d.Fd()), name, unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	f := os.NewFile(uintptr(fd), name)
	defer unix.Unlinkat(int(d.Fd()), name, 0)
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = unix.Renameat(int(d.Fd()), name, int(d.Fd()), "discovery.json"); e != nil {
		return e
	}
	return d.Sync()
}

func openOwnedDiscoveryState(stateDir string) (*os.File, error) {
	d, e := openDiscoveryDirectory(stateDir)
	if e != nil {
		return nil, e
	}
	var st unix.Stat_t
	if e = unix.Fstat(int(d.Fd()), &st); e != nil || st.Mode&0077 != 0 {
		d.Close()
		if e == nil {
			e = errors.New("unsafe discovery state directory")
		}
		return nil, e
	}
	return d, nil
}
