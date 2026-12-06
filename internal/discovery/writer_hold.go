package discovery

import (
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

var (
	holdsMu sync.Mutex
	holds   = map[string]*writerHold{}
)

type writerHold struct{ mu sync.Mutex }

// holdFor returns the active hold for dir's canonical form, or nil.
func holdFor(dir string) *writerHold {
	key := canonicalCandidate(dir)
	holdsMu.Lock()
	defer holdsMu.Unlock()
	return holds[key]
}

// flockWriter takes the cross-process writer flock on dir.
func flockWriter(dir string) (func(), error) {
	if e := EnsureState(dir); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, "writer.lock")
	if e := SafePath(path, false); e != nil {
		return nil, e
	}
	fd, e := unix.Open(path, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		unix.Close(fd)
		return nil, ErrWriterBusy
	}
	return func() { unix.Flock(fd, unix.LOCK_UN); unix.Close(fd) }, nil
}

// HoldWriter takes the writer lock on dir for the process lifetime; ErrWriterBusy if held elsewhere.
func HoldWriter(dir string) (release func(), err error) {
	key := canonicalCandidate(dir)
	holdsMu.Lock()
	_, held := holds[key]
	holdsMu.Unlock()
	if held {
		return nil, ErrWriterBusy
	}
	unflock, err := flockWriter(dir)
	if err != nil {
		return nil, err
	}
	h := &writerHold{}
	holdsMu.Lock()
	if _, held = holds[key]; held {
		holdsMu.Unlock()
		unflock()
		return nil, ErrWriterBusy
	}
	holds[key] = h
	holdsMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			holdsMu.Lock()
			delete(holds, key)
			holdsMu.Unlock()
			// Wait for any in-flight Lock holder before giving up the flock.
			h.mu.Lock()
			unflock()
			h.mu.Unlock()
		})
	}, nil
}
