package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

func makeTree(t *testing.T, base string, branch, depth int) int {
	t.Helper()
	if depth == 0 {
		return 0
	}
	n := 0
	for i := 0; i < branch; i++ {
		child := filepath.Join(base, fmt.Sprintf("d%d", i))
		if err := os.MkdirAll(child, 0700); err != nil {
			t.Fatal(err)
		}
		n += 1 + makeTree(t, child, branch, depth-1)
	}
	return n
}

func walkToEnd(t *testing.T, p Profile, limit int) (collector.DiscoverySnapshot, int) {
	t.Helper()
	s := collector.DiscoverySnapshot{}
	for pass := 1; pass <= limit; pass++ {
		var err error
		s, err = p.Discover(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Resume) == 0 {
			return s, pass
		}
	}
	t.Fatalf("walk still queued after %d passes (%d entries)", limit, len(s.Resume))
	return s, limit
}

func diagnosticCount(s collector.DiscoverySnapshot, code string) int {
	for _, d := range s.Diagnostics {
		if d.Code == code {
			return d.Count
		}
	}
	return 0
}

func TestDeepWideTreeWalkCompletes(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	if n := makeTree(t, collection, 3, 10); n <= maxResume {
		t.Fatal(n)
	}
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, passes := walkToEnd(t, p, 100)
	if !s.Complete || diagnosticCount(s, "discovery-depth-limit") == 0 {
		t.Fatalf("passes=%d complete=%v %v", passes, s.Complete, s.Diagnostics)
	}
}

func TestWideTreeWithinDepthLosesNothing(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	want := 0
	for i := 0; i < 135; i++ {
		for j := 0; j < 135; j++ {
			dir := filepath.Join(collection, fmt.Sprintf("p%03d", i), fmt.Sprintf("c%03d", j))
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if (i*135+j)%100 == 0 || (i == 134 && j == 134) {
				if err := os.Mkdir(filepath.Join(dir, ".yolo"), 0700); err != nil {
					t.Fatal(err)
				}
				want++
			}
		}
	}
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s := collector.DiscoverySnapshot{}
	peak := 0
	for pass := 0; pass < 300; pass++ {
		var err error
		if s, err = p.Discover(context.Background(), s); err != nil {
			t.Fatal(err)
		}
		peak = max(peak, len(s.Resume))
		if len(s.Resume) == 0 {
			break
		}
	}
	if len(s.Roots) != want || len(s.Resume) != 0 || !s.Complete || diagnosticCount(s, "discovery-queue-limit") != 0 || peak > 2000 {
		t.Fatalf("roots=%d want=%d peak=%d complete=%v %v", len(s.Roots), want, peak, s.Complete, s.Diagnostics)
	}
}

func TestQueueSafetyNetReportsDrops(t *testing.T) {
	old := queueCap
	queueCap = 5
	defer func() { queueCap = old }()
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	for i := 0; i < 300; i++ {
		os.MkdirAll(filepath.Join(collection, fmt.Sprintf("d%03d", i)), 0700)
	}
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, _ := walkToEnd(t, p, 20)
	if diagnosticCount(s, "discovery-queue-limit") == 0 || !s.Complete {
		t.Fatal(s.Diagnostics)
	}
}

func TestUnreadableSubdirectoryDoesNotBlockCompletion(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	os.MkdirAll(filepath.Join(collection, "a", "ws", ".yolo"), 0700)
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	gone, _ := json.Marshal(continuation{Collection: collection, Relative: "a/vanished"})
	notDir := filepath.Join(collection, "a", "file")
	os.WriteFile(notDir, []byte("x"), 0600)
	file, _ := json.Marshal(continuation{Collection: collection, Relative: "a/file"})
	dot, _ := json.Marshal(continuation{Collection: collection, Relative: "."})
	s := collector.DiscoverySnapshot{Version: 1, Collections: []string{collection}, Resume: []string{string(gone), string(file), string(dot)}}
	for i := 0; i < 20 && (i == 0 || len(s.Resume) > 0); i++ {
		var err error
		if s, err = p.Discover(context.Background(), s); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Complete || len(s.Roots) != 1 || diagnosticCount(s, "discovery-unreadable") != 2 || diagnosticCount(s, "collection-unavailable") != 0 {
		t.Fatalf("%v %v", s.Roots, s.Diagnostics)
	}
}

func TestDepthLimitConfigurable(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	deep := filepath.Join(collection, "a", "b", "c", "ws", ".yolo")
	if err := os.MkdirAll(deep, 0700); err != nil {
		t.Fatal(err)
	}
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state"), DiscoveryMaxDepth: 3}
	s, _ := walkToEnd(t, p, 20)
	if len(s.Roots) != 0 || diagnosticCount(s, "discovery-depth-limit") == 0 || !s.Complete {
		t.Fatalf("%v %v", s.Roots, s.Diagnostics)
	}
	p.DiscoveryMaxDepth = 4
	s, _ = walkToEnd(t, p, 20)
	if len(s.Roots) != 1 || diagnosticCount(s, "discovery-depth-limit") != 0 {
		t.Fatalf("%v %v", s.Roots, s.Diagnostics)
	}
}

func TestIgnoreNamesAndPaths(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	for _, d := range []string{"keep/ws1/.yolo", "x/.tillr/lanes/l1/.yolo", "x/ok/.yolo", "skipme/inner/.yolo", ".tillr/lanes/top/.yolo"} {
		if err := os.MkdirAll(filepath.Join(collection, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	lane := filepath.Join(collection, "x", ".tillr", "lanes", "l1")
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state"), IgnoreNames: []string{".tillr"}, IgnorePaths: []string{filepath.Join(collection, "skipme")}}
	s, _ := walkToEnd(t, p, 20)
	if len(s.Roots) != 2 || diagnosticCount(s, "discovery-ignored") == 0 || !s.Complete {
		t.Fatalf("%v %v", s.Roots, s.Diagnostics)
	}
	for _, r := range s.Roots {
		if strings.Contains(r.Workspace, ".tillr") || strings.Contains(r.Workspace, "skipme") {
			t.Fatal(r.Workspace)
		}
	}
	p.Workspaces = []string{lane}
	s, _ = walkToEnd(t, p, 20)
	found := false
	for _, r := range s.Roots {
		found = found || r.Workspace == lane
	}
	if !found || len(s.Roots) != 3 {
		t.Fatalf("explicit workspace lost: %v", s.Roots)
	}
}

func TestRetainedWorkspaceUnderNewIgnoreIsDropped(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	os.MkdirAll(filepath.Join(collection, "a", ".tillr", "w", ".yolo"), 0700)
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, _ := walkToEnd(t, p, 20)
	if len(s.Roots) != 1 {
		t.Fatal(s.Roots)
	}
	p.IgnoreNames = []string{".tillr"}
	s, _ = walkToEnd(t, p, 20)
	if len(s.Roots) != 0 {
		t.Fatal(s.Roots)
	}
}

func TestCollectionRootBeatsIgnore(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, ".tillr", "code")
	os.MkdirAll(filepath.Join(collection, "w", ".yolo"), 0700)
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state"), IgnoreNames: []string{".tillr"}, IgnorePaths: []string{filepath.Join(base, ".tillr")}}
	s, _ := walkToEnd(t, p, 20)
	if len(s.Roots) != 1 {
		t.Fatal(s.Roots)
	}
}

func TestStructuralCachePrunes(t *testing.T) {
	base := t.TempDir()
	collection := filepath.Join(base, "code")
	mk := func(d string) { os.MkdirAll(filepath.Join(collection, d), 0700) }
	file := func(f string) { os.WriteFile(filepath.Join(collection, f), []byte("x"), 0600) }
	mk("go/pkg/mod/github.com/x/.git")
	mk("go/other/mod/w/.git")
	mk("rs/target/debug/w/.git")
	file("rs/target/CACHEDIR.TAG")
	mk("crate/target/w/.git")
	file("crate/Cargo.toml")
	mk("plain/target/w/.git")
	mk("tools/.pants.d/w/.git")
	mk("tools/.tox/w/.git")
	p := Profile{CollectionPaths: []string{collection}, NativeRoots: map[string][]string{}, StateDir: filepath.Join(base, "state")}
	s, _ := walkToEnd(t, p, 20)
	got := []string{}
	for _, r := range s.Roots {
		rel, _ := filepath.Rel(collection, r.Workspace)
		got = append(got, rel)
	}
	want := "go/other/mod/w,plain/target/w"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v", got)
	}
}

func TestIgnoreValidation(t *testing.T) {
	long := strings.Repeat("a", 300)
	many := make([]string, 257)
	for i := range many {
		many[i] = fmt.Sprintf("n%d", i)
	}
	bad := []Profile{
		{IgnorePaths: []string{"relative"}},
		{IgnorePaths: []string{"/a/../b"}},
		{IgnorePaths: []string{"/a/./b"}},
		{IgnorePaths: []string{"/a/"}},
		{IgnoreNames: []string{"a/b"}},
		{IgnoreNames: []string{"."}},
		{IgnoreNames: []string{".."}},
		{IgnoreNames: []string{""}},
		{IgnoreNames: []string{long}},
		{IgnoreNames: many},
		{DiscoveryMaxDepth: 33},
		{DiscoveryMaxDepth: -1},
	}
	for i, p := range bad {
		if err := p.ValidateIgnore(); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
	if err := (Profile{IgnorePaths: []string{"/a/b"}, IgnoreNames: []string{".tillr"}, DiscoveryMaxDepth: 32}).ValidateIgnore(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsInvalidIgnore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, "profile.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"ignoreNames":["a/b"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "ignoreNames") {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(`{"version":1,"ignoreNames":[".tillr"],"ignorePaths":["/x/y"],"discoveryMaxDepth":4}`), 0600)
	p, err := Load(path)
	if err != nil || p.DiscoveryMaxDepth != 4 || len(p.IgnoreNames) != 1 {
		t.Fatal(err, p)
	}
}
