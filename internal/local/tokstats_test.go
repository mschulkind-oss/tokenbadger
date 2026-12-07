package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// tokStatsLine builds a Pi assistant message line with tokStats timing and
// record-level responseMetrics, mirroring the live producer shape.
func tokStatsLine(id, ts string, wait, e2e, duration int64, reqStart, firstDelta int64, extra string) string {
	return `{"type":"message","id":"` + id + `","timestamp":"` + ts + `","responseMetrics":{"version":1,"startedAt":` + itoa(reqStart) + `,"firstDeltaAt":` + itoa(firstDelta) + `,"endedAt":` + itoa(reqStart+e2e) + `,"basis":"sdk-reported","phase":"finished"},"message":{"role":"assistant","responseId":"` + id + `","model":"deepseek-flash","provider":"deepseek","content":"SECRET","usage":{"input":100,"output":200,"cacheRead":10,"cacheWrite":0},"durationMs":` + itoa(duration) + `,"requestStartedAt":` + itoa(reqStart) + `,"tokStats":{"wait":` + itoa(wait) + `,"e2e":` + itoa(e2e) + `}` + extra + `}}` + "\n"
}

func itoa(n int64) string { return jsonNumber(n) }

func jsonNumber(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestTokStatsParseAndPresence(t *testing.T) {
	d := t.TempDir()
	// requestStartedAt/firstDeltaAt are epoch-ms; delta 3000 < e2e 5000.
	put(t, d, "pi/agent/sessions/a.jsonl",
		"{\"type\":\"session\",\"id\":\"s\"}\n"+
			tokStatsLine("r1", "2026-10-14T04:11:09.470Z", 6972, 5000, 5001, 1791951049204, 1791951049204+3000, "")+
			// Absent tokStats and responseMetrics: nil, not zero.
			`{"type":"message","id":"r2","timestamp":"2026-10-14T04:12:00Z","message":{"role":"assistant","responseId":"r2","model":"m","provider":"p","usage":{"input":1,"output":2,"cacheRead":0,"cacheWrite":0}}}`+"\n")
	r := Scan(Options{Homes: []Home{{Path: d, Repo: "x", Label: "x", Explicit: true}}, NoDefaults: true, Agent: "pi"})
	if len(r.Observations) != 2 {
		t.Fatalf("observations: %+v", r)
	}
	ts := r.Observations[0].TokStats
	if ts == nil || ts.WaitMS == nil || *ts.WaitMS != 6972 || ts.E2EMS == nil || *ts.E2EMS != 5000 {
		t.Fatalf("tokstats: %+v", ts)
	}
	if ts.FirstDeltaMS == nil || *ts.FirstDeltaMS != 3000 || ts.FirstDeltaInvalid {
		t.Fatalf("ttft proxy: %+v", ts)
	}
	if ts.Boundary == "" || strings.Contains(strings.ToLower(ts.Boundary), "ttft:") {
		t.Fatalf("boundary must not label wait as TTFT: %q", ts.Boundary)
	}
	if ts.Provenance != "" {
		t.Fatalf("provenance must be absent when not producer-supplied, got %q", ts.Provenance)
	}
	if r.Observations[1].TokStats != nil {
		t.Fatalf("absent tokStats must be nil, got %+v", r.Observations[1].TokStats)
	}
	// wait is never labeled TTFT anywhere in the serialized observation.
	b, _ := json.Marshal(r.Observations[0])
	if strings.Contains(string(b), "ttft") {
		t.Fatalf("tokstats observation labels TTFT: %s", b)
	}
}

func TestTokStatsEpochValidation(t *testing.T) {
	mk := func(firstDelta, start int64, e2e int64) *TokStats {
		msg := map[string]json.RawMessage{"tokStats": json.RawMessage(`{"wait":10,"e2e":` + jsonNumber(e2e) + `}`), "durationMs": json.RawMessage(jsonNumber(e2e))}
		rec := map[string]json.RawMessage{"responseMetrics": json.RawMessage(`{"startedAt":` + jsonNumber(start) + `,"firstDeltaAt":` + jsonNumber(firstDelta) + `}`)}
		return parseTokStats(msg["tokStats"], msg, rec)
	}
	// Mixed clock/unit epochs: epoch-ms firstDeltaAt against a small
	// monotonic start yields an epoch-magnitude delta -> discarded.
	bad := mk(1791951068959, 12345, 5000)
	if bad == nil || bad.FirstDeltaMS != nil || !bad.FirstDeltaInvalid {
		t.Fatalf("mixed-epoch delta used: %+v", bad)
	}
	// Negative delta -> discarded.
	neg := mk(1791951049204, 1791951049204+100, 5000)
	if neg == nil || neg.FirstDeltaMS != nil || !neg.FirstDeltaInvalid {
		t.Fatalf("negative delta used: %+v", neg)
	}
	// Delta larger than e2e/turn duration -> discarded.
	over := mk(1791951049204+9000, 1791951049204, 5000)
	if over == nil || over.FirstDeltaMS != nil || !over.FirstDeltaInvalid {
		t.Fatalf("over-e2e delta used: %+v", over)
	}
	// Valid delta within e2e -> kept.
	ok := mk(1791951049204+3000, 1791951049204, 5000)
	if ok == nil || ok.FirstDeltaMS == nil || *ok.FirstDeltaMS != 3000 || ok.FirstDeltaInvalid {
		t.Fatalf("valid delta dropped: %+v", ok)
	}
	// Absent tokStats block -> nil, not zero-filled.
	if got := parseTokStats(nil, map[string]json.RawMessage{}, map[string]json.RawMessage{}); got != nil {
		t.Fatalf("absent tokstats not nil: %+v", got)
	}
	// Present-but-zero wait/e2e stays a measured zero, not absent.
	zero := parseTokStats(json.RawMessage(`{"wait":0,"e2e":0}`), map[string]json.RawMessage{}, map[string]json.RawMessage{})
	if zero == nil || zero.WaitMS == nil || *zero.WaitMS != 0 || zero.E2EMS == nil || *zero.E2EMS != 0 {
		t.Fatalf("zero tokstats lost: %+v", zero)
	}
}

func TestTokStatsColdWarmRevalidateParity(t *testing.T) {
	d := t.TempDir()
	put(t, d, "pi/agent/sessions/a.jsonl",
		"{\"type\":\"session\",\"id\":\"s\"}\n"+
			tokStatsLine("r1", "2026-10-14T04:11:09.470Z", 6972, 5000, 5001, 1791951049204, 1791951049204+3000, `,"credential":"SECRET KEY"`)+
			tokStatsLine("r2", "2026-10-14T04:12:00Z", 100, 9000, 9000, 1791951049204+9000, 1791951049204+9000+9500, ""))
	cache := filepath.Join(d, "cache")
	opt := func(revalidate bool) Options {
		return Options{Homes: []Home{{Path: d, Repo: "x", Label: "x", Explicit: true}}, NoDefaults: true, Agent: "pi", CacheDir: cache, Revalidate: revalidate}
	}
	cold := Scan(opt(false))
	if len(cold.Observations) != 2 || cold.Collection.Reused != 0 {
		t.Fatalf("cold: %+v", cold.Collection)
	}
	warm := Scan(opt(false))
	if warm.Collection.PartialsReused != 1 || warm.Collection.Reused != 0 {
		t.Fatalf("warm did not reuse: %+v", warm.Collection)
	}
	full := Scan(opt(true))
	coldJSON, _ := json.Marshal(cold.Observations)
	warmJSON, _ := json.Marshal(warm.Observations)
	fullJSON, _ := json.Marshal(full.Observations)
	if string(coldJSON) != string(warmJSON) || string(coldJSON) != string(fullJSON) {
		t.Fatal("cold/warm/revalidate tokstats diverge")
	}
	if !reflect.DeepEqual(cold.Observations[0].TokStats, warm.Observations[0].TokStats) {
		t.Fatal("tokstats lost across cache")
	}
	for _, r := range []Result{cold, warm, full} {
		b, _ := json.Marshal(r)
		for _, secret := range []string{"SECRET", "credential", "sdk-reported", "finished"} {
			if strings.Contains(string(b), secret) {
				t.Fatalf("non-numeric neighbor %q in output", secret)
			}
		}
	}
	entries, _ := os.ReadDir(cache)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
		for _, secret := range []string{"SECRET", "credential", "sdk-reported"} {
			if strings.Contains(string(b), secret) {
				t.Fatalf("non-numeric neighbor %q in cache", secret)
			}
		}
	}
	_ = time.Now
}
