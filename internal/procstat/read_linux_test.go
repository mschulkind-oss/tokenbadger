//go:build linux

package procstat

import (
	"testing"
	"time"
)

func TestParseStatm(t *testing.T) {
	v, err := ParseStatm("1000 250 100 10 0 50 0\n", 4096)
	if err != nil || v != 250*4096 {
		t.Fatal(v, err)
	}
	for _, bad := range []string{"", "1", "1 x", "1 -3"} {
		if _, err := ParseStatm(bad, 4096); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
}

func TestParseIO(t *testing.T) {
	text := "rchar: 9\nwchar: 9\nsyscr: 1\nsyscw: 1\nread_bytes: 4096\nwrite_bytes: 8192\ncancelled_write_bytes: 0\n"
	r, w, err := ParseIO(text)
	if err != nil || r != 4096 || w != 8192 {
		t.Fatal(r, w, err)
	}
	if _, _, err := ParseIO("rchar: 1\n"); err == nil {
		t.Fatal("missing fields should fail")
	}
}

func TestSystemReaderSmoke(t *testing.T) {
	s := SystemReader{}.Read(time.Now())
	if s.RSSBytes == nil || *s.RSSBytes <= 0 {
		t.Fatal("rss", s.RSSBytes)
	}
	if s.CPUUserSeconds == nil || *s.CPUUserSeconds < 0 || s.CPUSystemSeconds == nil || *s.CPUSystemSeconds < 0 {
		t.Fatal("cpu")
	}
	if s.Goroutines == nil || *s.Goroutines < 1 || s.HeapBytes == nil || s.OpenFDs == nil || *s.OpenFDs < 1 {
		t.Fatalf("%+v", s)
	}
}
