package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

var cacheFormatLines = []string{
	`{"type":"session","id":"s1","timestamp":"2026-10-01T00:00:00Z"}`,
	`{"type":"message","id":"m1","timestamp":"2026-10-01T00:01:00Z","message":{"role":"assistant","model":"m","usage":{"input":10,"output":5}}}`,
}

func writeSessionFile(t *testing.T, lines []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "session.jsonl")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		f.WriteString(l + "\n")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func projectAll(t *testing.T, lines []string) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, l := range lines {
		p := project([]byte(l))
		if p == nil {
			t.Fatalf("fixture line dropped: %s", l)
		}
		out = append(out, p)
	}
	return out
}

type consumeLog struct {
	proj  []map[string]json.RawMessage
	raw   []string
	warns []string
}

func (l *consumeLog) consume(m map[string]json.RawMessage, raw json.RawMessage) {
	l.proj = append(l.proj, m)
	l.raw = append(l.raw, string(raw))
}
func (l *consumeLog) warn(w string) { l.warns = append(l.warns, w) }

func openSession(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func cacheFile(t *testing.T, dir string) string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(m) != 1 {
		t.Fatalf("expected one cache file, got %v, %v", m, err)
	}
	return m[0]
}

func rawStrings(in []json.RawMessage) []string {
	out := make([]string, len(in))
	for i, r := range in {
		out[i] = string(r)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A v7 single-document envelope with a matching stamp is served as-is.
func TestSessionCacheV7StillReads(t *testing.T) {
	src := writeSessionFile(t, cacheFormatLines)
	want := projectAll(t, cacheFormatLines)
	dir := t.TempDir()
	st, _ := os.Stat(src)
	writeCache(filepath.Join(dir, hashKey(src)+".json"), fileCache{
		Version:  7,
		Stamp:    fingerprint(st),
		Lines:    want,
		Warnings: []string{"partial_file"},
	})
	before, _ := os.ReadFile(filepath.Join(dir, hashKey(src)+".json"))

	var stats Collection
	var log consumeLog
	cachedLines(openSession(t, src), dir, false, &stats, log.consume, log.warn)
	if stats.Reused != 1 || stats.Parsed != 0 {
		t.Fatalf("v7 not reused: %+v", stats)
	}
	if !equalStrings(log.raw, rawStrings(want)) {
		t.Fatalf("v7 content mismatch: %q", log.raw)
	}
	if !equalStrings(log.warns, []string{"partial_file"}) {
		t.Fatalf("v7 warnings not replayed: %q", log.warns)
	}
	// Lazy rewrite: a v7 hit leaves the file untouched.
	after, _ := os.ReadFile(filepath.Join(dir, hashKey(src)+".json"))
	if string(before) != string(after) {
		t.Fatal("v7 hit rewrote the cache file")
	}
}

// A miss writes v8 NDJSON; the next call hits and returns identical bytes.
func TestSessionCacheV8RoundTrip(t *testing.T) {
	src := writeSessionFile(t, cacheFormatLines)
	want := projectAll(t, cacheFormatLines)
	dir := t.TempDir()

	var cold Collection
	var coldLog consumeLog
	cachedLines(openSession(t, src), dir, false, &cold, coldLog.consume, coldLog.warn)
	if cold.Parsed != 1 || cold.Reused != 0 {
		t.Fatalf("miss not parsed: %+v", cold)
	}
	if !equalStrings(coldLog.raw, rawStrings(want)) {
		t.Fatalf("miss content mismatch: %q", coldLog.raw)
	}
	path := cacheFile(t, dir)
	b, _ := os.ReadFile(path)
	h, _, ok := splitHeader(b)
	if !ok || h.Version != 11 || h.Count != len(want) || h.Stamp == "" {
		t.Fatalf("not v8 NDJSON: ok=%v header=%+v", ok, h)
	}

	var warm Collection
	var warmLog consumeLog
	cachedLines(openSession(t, src), dir, false, &warm, warmLog.consume, warmLog.warn)
	if warm.Reused != 1 || warm.Parsed != 0 {
		t.Fatalf("v8 not reused: %+v", warm)
	}
	if !equalStrings(warmLog.raw, coldLog.raw) {
		t.Fatalf("v8 hit differs from miss:\n%q\n%q", warmLog.raw, coldLog.raw)
	}
}

// A changed source (stamp mismatch) falls back to a full parse and rewrite.
func TestSessionCacheStampMismatchFallsBack(t *testing.T) {
	src := writeSessionFile(t, cacheFormatLines)
	dir := t.TempDir()
	var stats Collection
	var log consumeLog
	noop := func(map[string]json.RawMessage, json.RawMessage) {}
	cachedLines(openSession(t, src), dir, false, &stats, noop, func(string) {})
	if stats.Parsed != 1 {
		t.Fatalf("no initial cache: %+v", stats)
	}

	extra := `{"type":"message","id":"m2","timestamp":"2026-10-01T00:02:00Z","message":{"role":"assistant","model":"m","usage":{"input":1,"output":1}}}`
	f, _ := os.OpenFile(src, os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString(extra + "\n")
	f.Close()
	want := projectAll(t, append(append([]string{}, cacheFormatLines...), extra))

	stats = Collection{}
	cachedLines(openSession(t, src), dir, false, &stats, log.consume, log.warn)
	if stats.Parsed != 1 || stats.Reused != 0 {
		t.Fatalf("stamp mismatch not re-parsed: %+v", stats)
	}
	if !equalStrings(log.raw, rawStrings(want)) {
		t.Fatalf("re-parse content mismatch: %q", log.raw)
	}
	b, _ := os.ReadFile(cacheFile(t, dir))
	if h, _, ok := splitHeader(b); !ok || h.Version != 11 || h.Count != len(want) {
		t.Fatalf("cache not rewritten as v8: ok=%v header=%+v", ok, h)
	}
}

// A cache written by an older sessionCacheVersion is stale: it must not be
// reused and the miss rewrites it at the current version.
func TestSessionCacheStaleVersionFallsBack(t *testing.T) {
	src := writeSessionFile(t, cacheFormatLines)
	want := projectAll(t, cacheFormatLines)
	dir := t.TempDir()
	st, _ := os.Stat(src)
	old := cacheHeader{Version: 10, Stamp: fingerprint(st), Warnings: []string{"stale"}, Count: len(want)}
	path := filepath.Join(dir, hashKey(src)+".json")
	writeLinesCache(path, old, want)

	var stats Collection
	var log consumeLog
	cachedLines(openSession(t, src), dir, false, &stats, log.consume, log.warn)
	if stats.Parsed != 1 || stats.Reused != 0 {
		t.Fatalf("stale cache version reused: %+v", stats)
	}
	if len(log.warns) != 0 {
		t.Fatalf("stale cache warnings leaked: %q", log.warns)
	}
	if !equalStrings(log.raw, rawStrings(want)) {
		t.Fatalf("re-parse content mismatch: %q", log.raw)
	}
	b, _ := os.ReadFile(path)
	if h, _, ok := splitHeader(b); !ok || h.Version != 11 || h.Count != len(want) {
		t.Fatalf("stale cache not rewritten at current version: ok=%v header=%+v", ok, h)
	}
}

// A truncated v8 body (header count mismatch) falls back to a full parse.
func TestSessionCacheCorruptV8FallsBack(t *testing.T) {
	src := writeSessionFile(t, cacheFormatLines)
	want := projectAll(t, cacheFormatLines)
	dir := t.TempDir()
	st, _ := os.Stat(src)
	// Hand-craft a truncated body: the header claims 5 lines, one follows.
	hb, _ := json.Marshal(cacheHeader{Version: 11, Stamp: fingerprint(st), Count: 5})
	truncated := append(append(hb, '\n'), append(want[0], '\n')...)
	atomicWriteFile(filepath.Join(dir, hashKey(src)+".json"), truncated)

	var stats Collection
	var log consumeLog
	cachedLines(openSession(t, src), dir, false, &stats, log.consume, log.warn)
	if stats.Parsed != 1 || stats.Reused != 0 {
		t.Fatalf("corrupt v8 not re-parsed: %+v", stats)
	}
	if !equalStrings(log.raw, rawStrings(want)) {
		t.Fatalf("re-parse content mismatch: %q", log.raw)
	}
}
