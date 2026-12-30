package config

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"testing"
)

type stubDirEntry struct {
	name string
	mode fs.FileMode
}

func (e stubDirEntry) Name() string               { return e.name }
func (e stubDirEntry) IsDir() bool                { return e.mode.IsDir() }
func (e stubDirEntry) Type() fs.FileMode          { return e.mode.Type() }
func (e stubDirEntry) Info() (fs.FileInfo, error) { return nil, nil }

func TestAuditP2S9_BoundedDirPagingAndErrorPropagation(t *testing.T) {
	// 1. Bounded paging must always request nonLinuxDirPageSize (never -1),
	// filter non-dir/symlink/dot entries, and paginate in 150-entry slices.
	var total []fs.DirEntry
	total = append(total,
		stubDirEntry{name: ".", mode: fs.ModeDir},
		stubDirEntry{name: "..", mode: fs.ModeDir},
		stubDirEntry{name: "link", mode: fs.ModeSymlink},
		stubDirEntry{name: "file.txt", mode: 0},
		stubDirEntry{name: "unknown-dir", mode: 0},
	)
	for i := range 310 {
		total = append(total, stubDirEntry{name: fmt.Sprintf("dir-%03d", i), mode: fs.ModeDir})
	}

	pos := 0
	var requested []int
	names, err := collectBoundedDirNames(func(n int) ([]fs.DirEntry, error) {
		requested = append(requested, n)
		if n <= 0 {
			t.Fatalf("readBatch called with unbounded n=%d", n)
		}
		if pos >= len(total) {
			return nil, io.EOF
		}
		end := pos + n
		if end > len(total) {
			end = len(total)
		}
		batch := total[pos:end]
		pos = end
		if pos == len(total) {
			return batch, io.EOF
		}
		return batch, nil
	}, func(name string) bool {
		return name == "unknown-dir"
	})
	if err != nil {
		t.Fatalf("collectBoundedDirNames: %v", err)
	}
	if len(requested) < 2 {
		t.Fatalf("expected multiple bounded ReadDir calls, got %v", requested)
	}
	for _, n := range requested {
		if n != nonLinuxDirPageSize {
			t.Fatalf("expected batch size %d, got %d", nonLinuxDirPageSize, n)
		}
	}
	if len(names) != 311 {
		t.Fatalf("got %d dir names, want 311", len(names))
	}

	p1, off1, eof1 := pageFromNames(names, 0)
	if len(p1) != 150 || off1 != 150 || eof1 {
		t.Fatalf("page 1: len=%d off=%d eof=%v", len(p1), off1, eof1)
	}
	p2, off2, eof2 := pageFromNames(names, off1)
	if len(p2) != 150 || off2 != 300 || eof2 {
		t.Fatalf("page 2: len=%d off=%d eof=%v", len(p2), off2, eof2)
	}
	p3, off3, eof3 := pageFromNames(names, off2)
	if len(p3) != 11 || off3 != 311 || !eof3 {
		t.Fatalf("page 3: len=%d off=%d eof=%v", len(p3), off3, eof3)
	}

	// 2. Non-EOF ReadDir errors with empty/nil batch must be propagated, not swallowed.
	eio := errors.New("EIO")
	_, err = collectBoundedDirNames(func(int) ([]fs.DirEntry, error) {
		return nil, eio
	}, nil)
	if !errors.Is(err, eio) {
		t.Fatalf("expected EIO error to propagate, got %v", err)
	}

	// 3. Cache stores by (dev, ino, mtime) and stays bounded to nonLinuxDirCacheSize.
	var cache nonLinuxDirPageCache
	for i := range nonLinuxDirCacheSize + 5 {
		cache.put(nonLinuxDirCacheKey{dev: 1, ino: uint64(i), mtime: 100}, []string{fmt.Sprintf("d%d", i)})
	}
	if len(cache.entries) != nonLinuxDirCacheSize {
		t.Fatalf("cache len=%d, want %d", len(cache.entries), nonLinuxDirCacheSize)
	}
	if _, ok := cache.get(nonLinuxDirCacheKey{dev: 1, ino: 0, mtime: 100}); ok {
		t.Fatalf("expected oldest cache entry to be evicted")
	}
	if got, ok := cache.get(nonLinuxDirCacheKey{dev: 1, ino: uint64(nonLinuxDirCacheSize + 4), mtime: 100}); !ok || len(got) != 1 {
		t.Fatalf("expected newest cache entry to be present, got %v %v", got, ok)
	}
}
