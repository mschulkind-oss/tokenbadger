//go:build !linux

package config

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

var nonLinuxDirCache nonLinuxDirPageCache

// validContinuationOffset requires non-negative offsets for index-based
// directory paging on non-Linux platforms.
func validContinuationOffset(offset int64) bool {
	return offset >= 0
}

func readAllDirNamesBounded(f *os.File) ([]string, error) {
	dupFD, err := unix.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	if _, err := unix.Seek(dupFD, 0, io.SeekStart); err != nil {
		_ = unix.Close(dupFD)
		return nil, err
	}
	df := os.NewFile(uintptr(dupFD), f.Name())
	defer df.Close()

	return collectBoundedDirNames(df.ReadDir, func(name string) bool {
		var st unix.Stat_t
		return unix.Fstatat(int(f.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR
	})
}

// directoryPage on non-Linux platforms (notably macOS APFS) avoids raw
// lseek+ReadDirent/getdirentries cookies, which do not advance reliably across
// reopened fds on Darwin. Instead, it reads entries in bounded ReadDir batches
// (never ReadDir(-1)) and caches the directory names per pass in a small
// bounded cache keyed by (dev, ino, mtime) so multi-page walks are O(1) per page.
func directoryPage(f *os.File, offset int64) ([]string, int64, bool, error) {
	if offset < 0 {
		offset = 0
	}

	var st unix.Stat_t
	var cacheKey nonLinuxDirCacheKey
	haveKey := unix.Fstat(int(f.Fd()), &st) == nil
	if haveKey {
		cacheKey = nonLinuxDirCacheKey{
			dev:   uint64(st.Dev),
			ino:   uint64(st.Ino),
			mtime: st.Mtim.Nano(),
		}
		if cached, ok := nonLinuxDirCache.get(cacheKey); ok {
			page, next, eof := pageFromNames(cached, offset)
			return page, next, eof, nil
		}
	}

	names, err := readAllDirNamesBounded(f)
	if err != nil {
		return nil, offset, false, err
	}
	if haveKey {
		nonLinuxDirCache.put(cacheKey, names)
	}
	page, next, eof := pageFromNames(names, offset)
	return page, next, eof, nil
}
