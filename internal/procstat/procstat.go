// Package procstat samples this process's own CPU, memory and I/O use.
package procstat

import (
	"sync"
	"time"
)

const (
	Version    = "process-v1"
	RingSize   = 120
	DefaultGap = 30 * time.Second
)

// Sample is one reading; a nil field could not be read.
type Sample struct {
	At               time.Time `json:"at"`
	UptimeSeconds    *float64  `json:"uptimeSeconds"`
	CPUUserSeconds   *float64  `json:"cpuUserSeconds"`
	CPUSystemSeconds *float64  `json:"cpuSystemSeconds"`
	RSSBytes         *int64    `json:"rssBytes"`
	MaxRSSBytes      *int64    `json:"maxRssBytes"`
	ReadBytes        *int64    `json:"readBytes"`
	WriteBytes       *int64    `json:"writeBytes"`
	Goroutines       *int      `json:"goroutines"`
	HeapBytes        *int64    `json:"heapBytes"`
	OpenFDs          *int      `json:"openFds"`
}

// Reader takes one reading of the process; unreadable values stay nil.
type Reader interface{ Read(now time.Time) Sample }

type ReaderFunc func(now time.Time) Sample

func (f ReaderFunc) Read(now time.Time) Sample { return f(now) }

// Rates are per-second figures between two samples; nil means not computable.
type Rates struct {
	WindowSeconds       *float64 `json:"windowSeconds"`
	CPUPercent          *float64 `json:"cpuPercent"`
	ReadBytesPerSecond  *float64 `json:"readBytesPerSecond"`
	WriteBytesPerSecond *float64 `json:"writeBytesPerSecond"`
}

type RateSet struct {
	Interval *Rates `json:"interval"`
	Window   *Rates `json:"window"`
}

type Lifetime struct {
	CPUPercent *float64 `json:"cpuPercent"`
}

// Point is one compact ring entry; deltas are against the preceding sample.
type Point struct {
	At         time.Time `json:"at"`
	CPUPercent *float64  `json:"cpuPercent"`
	RSSBytes   *int64    `json:"rssBytes"`
	ReadBytes  *int64    `json:"readBytes"`
	WriteBytes *int64    `json:"writeBytes"`
}

type Snapshot struct {
	Version         string    `json:"version"`
	GeneratedAt     time.Time `json:"generatedAt"`
	PID             int       `json:"pid"`
	StartedAt       time.Time `json:"startedAt"`
	IntervalSeconds float64   `json:"intervalSeconds"`
	Current         *Sample   `json:"current"`
	Rates           RateSet   `json:"rates"`
	Lifetime        Lifetime  `json:"lifetime"`
	Samples         []Point   `json:"samples"`
}

func cpuTotal(s Sample) *float64 {
	if s.CPUUserSeconds == nil || s.CPUSystemSeconds == nil {
		return nil
	}
	v := *s.CPUUserSeconds + *s.CPUSystemSeconds
	return &v
}

func counterDelta(a, b *int64) *int64 {
	if a == nil || b == nil || *b < *a {
		return nil
	}
	v := *b - *a
	return &v
}

func cpuPercent(prev, cur Sample) *float64 {
	a, b := cpuTotal(prev), cpuTotal(cur)
	wall := cur.At.Sub(prev.At).Seconds()
	if a == nil || b == nil || *b < *a || wall <= 0 {
		return nil
	}
	v := (*b - *a) / wall * 100
	return &v
}

// Rate computes the rates between two samples taken in order.
func Rate(prev, cur Sample) Rates {
	wall := cur.At.Sub(prev.At).Seconds()
	if wall <= 0 {
		return Rates{}
	}
	r := Rates{WindowSeconds: &wall, CPUPercent: cpuPercent(prev, cur)}
	per := func(d *int64) *float64 {
		if d == nil {
			return nil
		}
		v := float64(*d) / wall
		return &v
	}
	r.ReadBytesPerSecond = per(counterDelta(prev.ReadBytes, cur.ReadBytes))
	r.WriteBytesPerSecond = per(counterDelta(prev.WriteBytes, cur.WriteBytes))
	return r
}

// Recorder keeps a bounded ring of samples and is safe for concurrent use.
type Recorder struct {
	mu       sync.Mutex
	reader   Reader
	pid      int
	started  time.Time
	interval time.Duration
	ring     []Sample
}

func NewRecorder(reader Reader, pid int, started time.Time, interval time.Duration) *Recorder {
	return &Recorder{reader: reader, pid: pid, started: started, interval: interval}
}

// Sample reads and stores one sample, returning it.
func (r *Recorder) Sample(now time.Time) Sample {
	s := r.reader.Read(now)
	s.At = now
	if now.After(r.started) {
		u := now.Sub(r.started).Seconds()
		s.UptimeSeconds = &u
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.ring) == RingSize {
		copy(r.ring, r.ring[1:])
		r.ring = r.ring[:RingSize-1]
	}
	r.ring = append(r.ring, s)
	return s
}

func (r *Recorder) Snapshot(now time.Time) Snapshot {
	r.mu.Lock()
	ring := append([]Sample(nil), r.ring...)
	r.mu.Unlock()
	out := Snapshot{Version: Version, GeneratedAt: now, PID: r.pid, StartedAt: r.started, IntervalSeconds: r.interval.Seconds(), Samples: []Point{}}
	for i, s := range ring {
		p := Point{At: s.At, RSSBytes: s.RSSBytes}
		if i > 0 {
			p.CPUPercent = cpuPercent(ring[i-1], s)
			p.ReadBytes = counterDelta(ring[i-1].ReadBytes, s.ReadBytes)
			p.WriteBytes = counterDelta(ring[i-1].WriteBytes, s.WriteBytes)
		}
		out.Samples = append(out.Samples, p)
	}
	if n := len(ring); n > 0 {
		cur := ring[n-1]
		out.Current = &cur
		if n > 1 {
			iv, win := Rate(ring[n-2], cur), Rate(ring[0], cur)
			out.Rates = RateSet{Interval: &iv, Window: &win}
		}
		if t := cpuTotal(cur); t != nil && cur.UptimeSeconds != nil && *cur.UptimeSeconds >= 1 {
			v := *t / *cur.UptimeSeconds * 100
			out.Lifetime.CPUPercent = &v
		}
	}
	return out
}
