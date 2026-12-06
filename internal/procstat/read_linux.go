//go:build linux

package procstat

import (
	"fmt"
	"os"
	"runtime/metrics"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SystemReader reads the running process from the kernel and the Go runtime.
type SystemReader struct{}

func ParseStatm(text string, pageSize int64) (int64, error) {
	f := strings.Fields(text)
	if len(f) < 2 {
		return 0, fmt.Errorf("statm: want at least 2 fields")
	}
	pages, err := strconv.ParseInt(f[1], 10, 64)
	if err != nil || pages < 0 {
		return 0, fmt.Errorf("statm: bad resident pages")
	}
	return pages * pageSize, nil
}

func ParseIO(text string) (read, write int64, err error) {
	var gotR, gotW bool
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, perr := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if perr != nil {
			continue
		}
		switch k {
		case "read_bytes":
			read, gotR = n, true
		case "write_bytes":
			write, gotW = n, true
		}
	}
	if !gotR || !gotW {
		return 0, 0, fmt.Errorf("io: missing read_bytes or write_bytes")
	}
	return read, write, nil
}

func (SystemReader) Read(now time.Time) Sample {
	s := Sample{At: now}
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &ru) == nil {
		u := float64(ru.Utime.Sec) + float64(ru.Utime.Usec)/1e6
		sy := float64(ru.Stime.Sec) + float64(ru.Stime.Usec)/1e6
		m := ru.Maxrss * 1024
		s.CPUUserSeconds, s.CPUSystemSeconds, s.MaxRSSBytes = &u, &sy, &m
	}
	if b, err := os.ReadFile("/proc/self/statm"); err == nil {
		if v, err := ParseStatm(string(b), int64(os.Getpagesize())); err == nil {
			s.RSSBytes = &v
		}
	}
	if b, err := os.ReadFile("/proc/self/io"); err == nil {
		if r, w, err := ParseIO(string(b)); err == nil {
			s.ReadBytes, s.WriteBytes = &r, &w
		}
	}
	m := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/sched/goroutines:goroutines"}}
	metrics.Read(m)
	if m[0].Value.Kind() == metrics.KindUint64 {
		v := int64(m[0].Value.Uint64())
		s.HeapBytes = &v
	}
	if m[1].Value.Kind() == metrics.KindUint64 {
		v := int(m[1].Value.Uint64())
		s.Goroutines = &v
	}
	if d, err := os.ReadDir("/proc/self/fd"); err == nil {
		v := len(d)
		s.OpenFDs = &v
	}
	return s
}
