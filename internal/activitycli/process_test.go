package activitycli

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/diagnostics"
	"github.com/mschulkind-oss/tokenbadger/internal/procstat"
)

func TestHeartbeatProcessCarriesResourceUse(t *testing.T) {
	t0 := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	n := 0.0
	rd := procstat.ReaderFunc(func(time.Time) procstat.Sample {
		n++
		u, s, rss, rb, wb, g := n*3, 0.0, int64(4096), int64(n*100), int64(n*10), 7
		return procstat.Sample{CPUUserSeconds: &u, CPUSystemSeconds: &s, RSSBytes: &rss, ReadBytes: &rb, WriteBytes: &wb, Goroutines: &g}
	})
	r := procstat.NewRecorder(rd, 1, t0, 30*time.Second)
	first := heartbeatProcess(r, t0.Add(30*time.Second))
	if first.CPUPercent != nil || first.ReadBytes != nil {
		t.Fatal("first sample must carry null interval figures")
	}
	p := heartbeatProcess(r, t0.Add(60*time.Second))
	b, err := json.Marshal(diagnostics.Event{Event: "serve.heartbeat", Process: p})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Process map[string]any `json:"process"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"cpuUserSeconds": 6, "cpuSystemSeconds": 0, "cpuPercent": 10, "rssBytes": 4096, "readBytes": 100, "writeBytes": 10, "goroutines": 7}
	for k, v := range want {
		if got.Process[k] != v {
			t.Fatalf("%s = %v, want %v in %s", k, got.Process[k], v, b)
		}
	}
	if v, ok := got.Process["openFds"]; !ok || v != nil {
		t.Fatal("unknown openFds must be null", string(b))
	}
}
