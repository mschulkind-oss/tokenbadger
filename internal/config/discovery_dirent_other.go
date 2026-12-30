//go:build !linux

package config

import (
	"io"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

const nonLinuxDirPageSize = 150

// validContinuationOffset requires non-negative offsets for index-based
// directory paging on non-Linux platforms.
func validContinuationOffset(offset int64) bool {
	return offset >= 0
}

// directoryPage on non-Linux platforms (notably macOS APFS) avoids raw
// lseek+ReadDirent/getdirentries cookies, which do not advance reliably across
// reopened fds on Darwin. Instead, it duplicates the already-verified O_NOFOLLOW
// directory fd, reads sorted entries via Go's stdlib ReadDir, and pages by
// deterministic entry index.
func directoryPage(f *os.File, offset int64) ([]string, int64, bool, error) {
	if offset < 0 {
		offset = 0
	}
	dupFD, err := unix.Dup(int(f.Fd()))
	if err != nil {
		return nil, offset, false, err
	}
	if _, err := unix.Seek(dupFD, 0, io.SeekStart); err != nil {
		_ = unix.Close(dupFD)
		return nil, offset, false, err
	}
	df := os.NewFile(uintptr(dupFD), f.Name())
	defer df.Close()

	entries, err := df.ReadDir(-1)
	if err != nil {
		return nil, offset, false, err
	}
	if offset >= int64(len(entries)) {
		return nil, offset, true, nil
	}
	end := offset + nonLinuxDirPageSize
	if end > int64(len(entries)) {
		end = int64(len(entries))
	}
	names := make([]string, 0, end-offset)
	for _, entry := range entries[offset:end] {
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
		if mode == 0 {
			var st unix.Stat_t
			if unix.Fstatat(int(f.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR {
				names = append(names, name)
			}
		}
	}
	return names, end, end >= int64(len(entries)), nil
}
