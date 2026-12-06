package procstat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func f(v float64) *float64 { return &v }
func i(v int64) *int64     { return &v }

var t0 = time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)

func TestRateMath(t *testing.T) {
	a := Sample{At: t0, CPUUserSeconds: f(1), CPUSystemSeconds: f(1), ReadBytes: i(100), WriteBytes: i(0)}
	b := Sample{At: t0.Add(10 * time.Second), CPUUserSeconds: f(2), CPUSystemSeconds: f(2), ReadBytes: i(300), WriteBytes: i(50)}
	r := Rate(a, b)
	if *r.CPUPercent != 20 || *r.ReadBytesPerSecond != 20 || *r.WriteBytesPerSecond != 5 || *r.WindowSeconds != 10 {
		t.Fatalf("%+v", r)
	}
	b.ReadBytes = i(50)
	b.CPUUserSeconds, b.CPUSystemSeconds = f(0), f(0)
	r = Rate(a, b)
	if r.ReadBytesPerSecond != nil || r.CPUPercent != nil || r.WriteBytesPerSecond == nil {
		t.Fatalf("backwards counter should be null: %+v", r)
	}
	if r := Rate(a, a); r.CPUPercent != nil || r.WindowSeconds != nil {
		t.Fatal("zero wall time must be null")
	}
}

func TestSnapshotFirstSampleNullRatesAndRingBound(t *testing.T) {
	n := 0
	rd := ReaderFunc(func(now time.Time) Sample {
		n++
		return Sample{CPUUserSeconds: f(float64(n)), CPUSystemSeconds: f(0), RSSBytes: i(1000), ReadBytes: i(int64(n))}
	})
	r := NewRecorder(rd, 42, t0, 30*time.Second)
	if s := r.Snapshot(t0); s.Current != nil || len(s.Samples) != 0 {
		t.Fatal("empty recorder should have no current")
	}
	r.Sample(t0.Add(30 * time.Second))
	s := r.Snapshot(t0.Add(31 * time.Second))
	if s.Rates.Interval != nil || s.Rates.Window != nil || s.Samples[0].CPUPercent != nil {
		t.Fatalf("first sample must have null rates: %+v", s)
	}
	if s.Lifetime.CPUPercent == nil || *s.Lifetime.CPUPercent != 1.0/30*100 {
		t.Fatal("lifetime", s.Lifetime)
	}
	for k := 2; k <= 200; k++ {
		r.Sample(t0.Add(time.Duration(k) * 30 * time.Second))
	}
	s = r.Snapshot(t0.Add(time.Hour * 3))
	if len(s.Samples) != RingSize || !s.Samples[0].At.Before(s.Samples[1].At) {
		t.Fatal("ring not bounded or not oldest first", len(s.Samples))
	}
	if *s.Rates.Interval.CPUPercent < 3.3 || *s.Rates.Window.CPUPercent < 3.3 || s.PID != 42 || s.Version != "process-v1" {
		t.Fatalf("%+v", s.Rates)
	}
}

func TestUnknownIsNullInJSON(t *testing.T) {
	r := NewRecorder(ReaderFunc(func(time.Time) Sample { return Sample{} }), 1, t0, 30*time.Second)
	r.Sample(t0.Add(time.Second))
	r.Sample(t0.Add(2 * time.Second))
	b, _ := json.Marshal(r.Snapshot(t0.Add(3 * time.Second)))
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	cur := m["current"].(map[string]any)
	for _, k := range []string{"cpuUserSeconds", "rssBytes", "readBytes", "writeBytes", "goroutines", "heapBytes", "openFds", "maxRssBytes"} {
		if v, ok := cur[k]; !ok || v != nil {
			t.Fatalf("%s should be null, got %v", k, v)
		}
	}
	if m["rates"].(map[string]any)["interval"].(map[string]any)["cpuPercent"] != nil {
		t.Fatal("cpuPercent should be null")
	}
	if strings.Contains(string(b), `"rssBytes":0`) {
		t.Fatal("unknown rendered as zero")
	}
}

func TestLifetimeCPUIsUnknownBeforeOneSecondOfUptime(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	rd := ReaderFunc(func(time.Time) Sample {
		u, s := 0.01, 0.0
		return Sample{CPUUserSeconds: &u, CPUSystemSeconds: &s}
	})
	r := NewRecorder(rd, 1, t0, 30*time.Second)
	r.Sample(t0.Add(time.Millisecond))
	if got := r.Snapshot(t0.Add(time.Millisecond)).Lifetime.CPUPercent; got != nil {
		t.Fatalf("lifetime cpuPercent = %v, want unknown", *got)
	}
	r.Sample(t0.Add(2 * time.Second))
	if got := r.Snapshot(t0.Add(2 * time.Second)).Lifetime.CPUPercent; got == nil || *got != 0.5 {
		t.Fatalf("lifetime cpuPercent = %v, want 0.5", got)
	}
}
