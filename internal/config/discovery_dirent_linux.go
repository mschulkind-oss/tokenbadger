//go:build linux

package config

import (
	"errors"
	"io"
	"os"
	"reflect"
	"unsafe"

	"golang.org/x/sys/unix"
)

// validContinuationOffset accepts any 64-bit cookie on Linux because
// filesystem directory cookies (d_off) are opaque unsigned 64-bit hashes that
// may have bit 63 set and decode as negative int64 values.
func validContinuationOffset(int64) bool {
	return true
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
