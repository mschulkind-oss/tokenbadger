package config

import (
	"errors"
	"io"
	"io/fs"
	"sync"
)

const (
	nonLinuxDirPageSize  = 150
	nonLinuxDirCacheSize = 32
)

type nonLinuxDirCacheKey struct {
	dev   uint64
	ino   uint64
	mtime int64
}

type nonLinuxDirCacheEntry struct {
	key   nonLinuxDirCacheKey
	names []string
}

type nonLinuxDirPageCache struct {
	mu      sync.Mutex
	entries []nonLinuxDirCacheEntry
}

func (c *nonLinuxDirPageCache) get(key nonLinuxDirCacheKey) ([]string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.entries) - 1; i >= 0; i-- {
		if c.entries[i].key == key {
			return c.entries[i].names, true
		}
	}
	return nil, false
}

func (c *nonLinuxDirPageCache) put(key nonLinuxDirCacheKey, names []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.entries {
		if c.entries[i].key == key {
			c.entries[i].names = names
			return
		}
	}
	if len(c.entries) >= nonLinuxDirCacheSize {
		copy(c.entries, c.entries[1:])
		c.entries[len(c.entries)-1] = nonLinuxDirCacheEntry{key: key, names: names}
		return
	}
	c.entries = append(c.entries, nonLinuxDirCacheEntry{key: key, names: names})
}

func collectBoundedDirNames(readBatch func(n int) ([]fs.DirEntry, error), isDirFallback func(name string) bool) ([]string, error) {
	var names []string
	for {
		batch, err := readBatch(nonLinuxDirPageSize)
		for _, entry := range batch {
			name := entry.Name()
			if name == "." || name == ".." {
				continue
			}
			mode := entry.Type()
			if mode&fs.ModeSymlink != 0 {
				continue
			}
			if mode.IsDir() {
				names = append(names, name)
				continue
			}
			if mode == 0 && isDirFallback != nil && isDirFallback(name) {
				names = append(names, name)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
	}
	return names, nil
}

func pageFromNames(names []string, offset int64) ([]string, int64, bool) {
	if offset < 0 {
		offset = 0
	}
	return sliceDirPage(names, offset), nextDirOffset(names, offset), offset+nonLinuxDirPageSize >= int64(len(names))
}

func sliceDirPage(names []string, offset int64) []string {
	if offset >= int64(len(names)) {
		return nil
	}
	end := offset + nonLinuxDirPageSize
	if end > int64(len(names)) {
		end = int64(len(names))
	}
	out := make([]string, end-offset)
	copy(out, names[offset:end])
	return out
}

func nextDirOffset(names []string, offset int64) int64 {
	if offset >= int64(len(names)) {
		return offset
	}
	end := offset + nonLinuxDirPageSize
	if end > int64(len(names)) {
		return int64(len(names))
	}
	return end
}
