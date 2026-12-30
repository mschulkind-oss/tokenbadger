package routehealth

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func turn(session, ts string, input, cache int64, cost float64, upstream string) Turn {
	return Turn{Session: session, Time: at(ts), Status: 200, Input: input, CacheRead: cache, CostUSD: cost, Upstream: upstream, Model: "deepseek/x:floor", Tag: "floor"}
}

// A 429 is a failed turn that costs nothing; it must be counted as an error
// without being mistaken for a zero-token success.
func TestSummarizeCountsFailuresWithoutCost(t *testing.T) {
	turns := []Turn{
		turn("s1", "2026-11-13T16:15:45Z", 603, 170752, 0.00153, "PrimeIntellect"),
		{Session: "s1", Time: at("2026-11-13T16:15:47Z"), Status: 429, ErrorCode: "429", Model: "deepseek/x:floor", Tag: "floor"},
		turn("s1", "2026-11-13T16:16:03Z", 173358, 0, 0.00530, "Particle AI"),
	}
	rep := Summarize(turns, 20000)
	if rep.Turns != 3 || rep.Errors != 1 {
		t.Fatalf("turns/errors: %+v", rep)
	}
	if rep.StatusCounts["429"] != 1 {
		t.Fatalf("status counts: %+v", rep.StatusCounts)
	}
	// The failed turn has no upstream, so it lands in the unknown bucket.
	var unknown, prime *Row
	for i := range rep.Upstreams {
		switch rep.Upstreams[i].Name {
		case UnknownUpstream:
			unknown = &rep.Upstreams[i]
		case "PrimeIntellect":
			prime = &rep.Upstreams[i]
		}
	}
	if unknown == nil || unknown.Errors != 1 || unknown.CostUSD != 0 {
		t.Fatalf("unknown bucket: %+v", unknown)
	}
	if prime == nil || prime.Errors != 0 {
		t.Fatalf("prime bucket must not absorb the failure: %+v", prime)
	}
}

// A cold turn after a cached one is a reset and carries the money; the first
// turn of a session is cold by nature and must not be counted.
func TestMarkColdResetsIgnoresSessionStart(t *testing.T) {
	turns := []Turn{
		turn("s1", "2026-11-13T16:00:00Z", 100000, 0, 0.015, "A"), // session start: not a reset
		turn("s1", "2026-11-13T16:01:00Z", 500, 100500, 0.001, "A"),
		turn("s1", "2026-11-13T16:02:00Z", 173358, 0, 0.0053, "B"), // reset
		turn("s2", "2026-11-13T16:03:00Z", 90000, 0, 0.013, "B"),   // session start: not a reset
		turn("s2", "2026-11-13T16:04:00Z", 400, 90100, 0.001, "B"),
	}
	rep := Summarize(turns, 20000)
	var a, b *Row
	for i := range rep.Upstreams {
		switch rep.Upstreams[i].Name {
		case "A":
			a = &rep.Upstreams[i]
		case "B":
			b = &rep.Upstreams[i]
		}
	}
	if a == nil || a.Resets != 0 {
		t.Fatalf("A must have no resets: %+v", a)
	}
	if b == nil || b.Resets != 1 {
		t.Fatalf("B must have exactly one reset: %+v", b)
	}
	if b.ResetCostUSD != 0.0053 || b.ResetInputTokens != 173358 {
		t.Fatalf("reset dollars/tokens: %+v", b)
	}
}

// A small cache miss (a short turn) is not a routing reset: only a turn that
// re-reads a real prompt counts.
func TestMarkColdResetsRequiresInputThreshold(t *testing.T) {
	turns := []Turn{
		turn("s1", "2026-11-13T16:00:00Z", 500, 100000, 0.001, "A"),
		turn("s1", "2026-11-13T16:01:00Z", 900, 0, 0.0002, "A"),
	}
	rep := Summarize(turns, 20000)
	for _, r := range rep.Upstreams {
		if r.Resets != 0 {
			t.Fatalf("a 900-token cold turn is not a reset: %+v", r)
		}
	}
}

func TestParseErrorStatus(t *testing.T) {
	cases := []struct {
		msg    string
		status int
		code   string
	}{
		{`429: {"message":"Provider returned error","code":429,"metadata":{"raw":"…"}}`, 429, "429"},
		{`500: {"message":"boom"}`, 500, ""},
		{`{"code":503}`, 503, "503"},
		{`meta API error (429): {"code":"rate_limit_exceeded"}`, 429, ""},
		{`openrouter API error (429): {"message":"Provider returned error"}`, 429, ""},
		{`meta API error (403): {"code":"client_attestation_denied"}`, 403, ""},
		{`This operation was aborted`, 0, ""},
		{``, 0, ""},
	}
	for _, c := range cases {
		s, code := ParseErrorStatus(c.msg)
		if s != c.status || code != c.code {
			t.Errorf("%q -> %d/%q, want %d/%q", c.msg, s, code, c.status, c.code)
		}
	}
}

func TestTag(t *testing.T) {
	cases := map[string]string{
		"deepseek/deepseek-v4.1-flash-1017:floor":         "floor",
		"deepseek/deepseek-v4.1-flash-1017:particle-flex": "particle-flex",
		"deepseek/deepseek-v4.1-flash-1017:nitro":         "nitro",
		"deepseek/deepseek-v4.1-flash-1017":               "",
		"some:model with space":                           "",
	}
	for model, want := range cases {
		if got := Tag(model); got != want {
			t.Errorf("Tag(%q) = %q, want %q", model, got, want)
		}
	}
}

// The transcript is the only place a failed call survives, and the route cache
// is the only place its neighbour's upstream does. Both must be read, and the
// failure must never be given a token count.
func TestParsePiSessionKeepsFailuresAndEnrichesUpstreams(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "sess.jsonl")
	body := `{"type":"session","id":"s"}` + "\n" +
		`{"type":"message","timestamp":"2026-11-13T16:15:45Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","responseId":"r1","stopReason":"toolUse","durationMs":14400,"usage":{"input":603,"output":1558,"cacheRead":170752}}}` + "\n" +
		`{"type":"message","timestamp":"2026-11-13T16:15:47Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","stopReason":"error","durationMs":1912,"errorMessage":"429: {\"message\":\"Provider returned error\",\"code\":429}"}}` + "\n" +
		`{"type":"message","timestamp":"2026-11-13T16:15:47Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","content":[{"type":"text","text":"SECRET PROMPT"}]}}` + "\n"
	if err := os.WriteFile(session, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cachePath := filepath.Join(dir, "or-route-cache.jsonl")
	cacheBody := `{"responseId":"r1","provider":"PrimeIntellect","model":"m:floor","input":603,"cacheRead":170752,"output":1558,"cost":0.00153,"ts":1794586545000}` + "\n"
	if err := os.WriteFile(cachePath, []byte(cacheBody), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, err := ParsePiSession(session, "src", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("want the metered turn and the failure, got %+v", turns)
	}
	cache, err := LoadRouteCache(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	Enrich(turns, cache)
	if turns[0].Upstream != "PrimeIntellect" || turns[0].CostUSD != 0.00153 {
		t.Fatalf("enrich: %+v", turns[0])
	}
	if turns[1].Status != 429 || turns[1].ErrorCode != "429" {
		t.Fatalf("failure: %+v", turns[1])
	}
	if turns[1].Input != 0 || turns[1].CacheRead != 0 || turns[1].Output != 0 || turns[1].CostUSD != 0 {
		t.Fatalf("a failure must not carry usage: %+v", turns[1])
	}
	rep := Summarize(turns, 20000)
	if rep.Turns != 2 || rep.Errors != 1 {
		t.Fatalf("summary: %+v", rep)
	}
}

// A missing route cache is not a failure: the turns are still measurable, they
// simply have no upstream.
func TestMissingRouteCacheIsEmptyNotError(t *testing.T) {
	cache, err := LoadRouteCache(filepath.Join(t.TempDir(), "absent.jsonl"))
	if err != nil {
		t.Fatalf("missing cache must not error: %v", err)
	}
	if len(cache) != 0 {
		t.Fatalf("want empty cache, got %+v", cache)
	}
}

// A cancel is not a provider failure: Pi writes it with stopReason "aborted",
// and blaming the provider for the operator's keystroke would corrupt the
// error rate that decides a tier.
func TestParsePiSessionDropsAborts(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "sess.jsonl")
	body := `{"type":"message","timestamp":"2026-11-13T16:00:00Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","stopReason":"aborted","errorMessage":"Operation aborted","durationMs":100}}` + "\n" +
		`{"type":"message","timestamp":"2026-11-13T16:00:01Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","stopReason":"error","errorMessage":"This operation was aborted","durationMs":100}}` + "\n" +
		`{"type":"message","timestamp":"2026-11-13T16:00:02Z","message":{"role":"assistant","model":"m:floor","provider":"openrouter","stopReason":"error","errorMessage":"meta API error (429): {\"code\":\"rate_limit_exceeded\"}","durationMs":100}}` + "\n"
	if err := os.WriteFile(session, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, err := ParsePiSession(session, "src", time.Time{}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 {
		t.Fatalf("want only the 429, got %+v", turns)
	}
	if turns[0].Status != 429 {
		t.Fatalf("meta 429 status: %+v", turns[0])
	}
}

func TestAuditP2S9_MarkColdResetsAndCollectIdentity(t *testing.T) {
	// 1. MarkColdResets must clear stale Reset=true when re-run with higher minInput.
	t0 := time.Date(2026, 11, 13, 16, 0, 0, 0, time.UTC)
	turns := []Turn{
		{Session: "s1", Time: t0, Status: 200, CacheRead: 1000, Input: 5000},
		{Session: "s1", Time: t0.Add(time.Second), Status: 200, CacheRead: 0, Input: 10000},
	}
	repLow := Summarize(turns, 5000)
	if repLow.Routes[0].Resets != 1 {
		t.Fatalf("expected 1 reset at minInput=5000, got %+v", repLow.Routes)
	}
	repHigh := Summarize(turns, 20000)
	if repHigh.Routes[0].Resets != 0 {
		t.Fatalf("expected 0 resets at minInput=20000 (stale Reset must be cleared), got %+v", repHigh.Routes)
	}

	// 2. CollectWithNotes must disambiguate .yolo-sessions/<id>/agent and subdirs,
	// and report parse errors in notes.
	home := t.TempDir()
	line := `{"type":"message","timestamp":"2026-11-13T16:00:00Z","message":{"role":"assistant","model":"m","provider":"openrouter","usage":{"input":100,"output":10,"cacheRead":0}}}` + "\n"
	p1 := filepath.Join(home, ".yolo-sessions", "jail-a", "agent", "sessions", "sub1", "same.jsonl")
	p2 := filepath.Join(home, ".yolo-sessions", "jail-b", "agent", "sessions", "sub2", "same.jsonl")
	for _, p := range []string{p1, p2} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Create an unreadable file (or directory named bad.jsonl? No, a file with >8MiB line triggers bufio.ErrTooLong).
	badPath := filepath.Join(home, "agent", "sessions", "too-long.jsonl")
	if err := os.MkdirAll(filepath.Dir(badPath), 0o755); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, (8<<20)+100)
	for i := range big {
		big[i] = 'a'
	}
	if err := os.WriteFile(badPath, big, 0o600); err != nil {
		t.Fatal(err)
	}

	got, notes, err := CollectWithNotes(home, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("CollectWithNotes: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d turns, want 2", len(got))
	}
	if got[0].Session == got[1].Session {
		t.Fatalf("expected distinct sessions, both got %q", got[0].Session)
	}
	if got[0].Source == got[1].Source {
		t.Fatalf("expected distinct sources, both got %q", got[0].Source)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "failed to parse") {
		t.Fatalf("expected parse error note, got %+v", notes)
	}

	// 3. Missing top-level agent/sessions directory (normal when sessions live
	// only under .yolo-sessions/<id>/agent/sessions) must not emit a walk-error note.
	homeNoTopSessions := t.TempDir()
	pOnlyYolo := filepath.Join(homeNoTopSessions, ".yolo-sessions", "jail-a", "agent", "sessions", "s1.jsonl")
	if err := os.MkdirAll(filepath.Dir(pOnlyYolo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pOnlyYolo, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	gotNoTop, notesNoTop, err := CollectWithNotes(homeNoTopSessions, time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("CollectWithNotes (no top-level sessions): %v", err)
	}
	if len(gotNoTop) != 1 {
		t.Fatalf("got %d turns, want 1", len(gotNoTop))
	}
	if len(notesNoTop) != 0 {
		t.Fatalf("expected no notes when top-level agent/sessions is absent, got %+v", notesNoTop)
	}
}
