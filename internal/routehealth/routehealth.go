// Package routehealth measures what a routing tier costs: per-upstream turn
// counts, error and cache-reset rates, and the dollars a cold cache burns.
//
// The unit that decides a tier is not the error rate. A 429 costs nothing and,
// on a stable upstream, leaves the prompt cache intact: the retry that follows
// reuses the same prefix. A *provider switch* is the expensive event, because
// the cache is provider-local, so the next turn re-reads the whole prompt at
// the input rate. These two facts need separate columns, so this package keeps
// errors and cache resets apart instead of folding them into one quality score.
//
// Sources, both local and independent of any upstream API:
//
//   - Pi session transcripts (`agent/sessions/**/*.jsonl`) record every model
//     call, including failed ones (`stopReason: "error"` with an `errorMessage`
//     carrying the HTTP status) and the `usage` block of successful ones.
//   - The or-route cache (`agent/or-route-cache.jsonl`) maps a successful
//     turn's response id to the upstream that served it and its billed cost,
//     which the transcript does not know.
//
// Neither source names the upstream of a *failed* turn: nothing served it. Such
// turns are counted against an unknown upstream rather than attributed by
// adjacency, because a guess there would silently credit or blame the wrong
// provider.
package routehealth

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Turn is one model call. A failed call carries a Status but no tokens and no
// upstream; a successful one carries tokens, its response id, and the upstream
// once Enrich has joined the route cache.
type Turn struct {
	Session    string    `json:"session"`
	Source     string    `json:"source"`
	Time       time.Time `json:"time"`
	ResponseID string    `json:"response_id,omitempty"`
	Model      string    `json:"model"`
	Tag        string    `json:"tag,omitempty"`
	Route      string    `json:"route,omitempty"`
	Upstream   string    `json:"upstream,omitempty"`
	Status     int       `json:"status"`
	ErrorCode  string    `json:"error_code,omitempty"`
	Input      int64     `json:"input"`
	CacheRead  int64     `json:"cache_read"`
	Output     int64     `json:"output"`
	CostUSD    float64   `json:"cost_usd"`
	DurationMS int64     `json:"duration_ms"`
	// Reset marks a successful turn that re-read its prompt after a cached one
	// in the same session: the fingerprint of a provider switch.
	Reset bool `json:"reset,omitempty"`
}

// Failed reports whether the turn is a failed call rather than a metered one.
func (t Turn) Failed() bool { return t.Status != 0 && t.Status != 200 }

// Tag returns the routing tier suffix of a model id: the text after the last
// ':' when it is a bare word (":" is not part of a provider path), else "".
func Tag(model string) string {
	i := strings.LastIndex(model, ":")
	if i < 0 {
		return ""
	}
	tag := model[i+1:]
	if tag == "" || strings.ContainsAny(tag, "/ ") {
		return ""
	}
	return tag
}

// CacheRow is one successful turn as the or-route cache records it.
type CacheRow struct {
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	CostUSD   float64   `json:"cost"`
	Input     int64     `json:"input"`
	CacheRead int64     `json:"cacheRead"`
	Output    int64     `json:"output"`
	Time      time.Time `json:"-"`
}

// LoadRouteCache reads one or-route cache file and indexes it by response id.
// A missing file is not an error: a host that never enabled the extension has
// no cache, and the caller still has transcripts to read.
func LoadRouteCache(path string) (map[string]CacheRow, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]CacheRow{}, nil
		}
		return nil, err
	}
	defer f.Close()
	out := map[string]CacheRow{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var row struct {
			ResponseID string   `json:"responseId"`
			Provider   string   `json:"provider"`
			Model      string   `json:"model"`
			Cost       float64  `json:"cost"`
			Input      int64    `json:"input"`
			CacheRead  int64    `json:"cacheRead"`
			Output     int64    `json:"output"`
			TS         *float64 `json:"ts"`
			Timestamp  string   `json:"timestamp"`
		}
		if json.Unmarshal(line, &row) != nil || row.ResponseID == "" {
			continue
		}
		cr := CacheRow{Provider: row.Provider, Model: row.Model, CostUSD: row.Cost, Input: row.Input, CacheRead: row.CacheRead, Output: row.Output}
		if row.TS != nil {
			cr.Time = msEpoch(*row.TS)
		} else if row.Timestamp != "" {
			cr.Time = parseTime(row.Timestamp)
		}
		out[row.ResponseID] = cr
	}
	return out, sc.Err()
}

// msEpoch converts a cache timestamp, which is written as epoch milliseconds,
// while tolerating a caller that already wrote seconds.
func msEpoch(v float64) time.Time {
	if v <= 0 {
		return time.Time{}
	}
	if v > 1e11 {
		return time.UnixMilli(int64(v)).UTC()
	}
	return time.Unix(int64(v), 0).UTC()
}

func parseTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// piLine is the subset of a Pi session record this package reads. Content and
// thinking are deliberately absent, so a transcript's text never enters the
// measurement.
type piLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Role         string `json:"role"`
		Model        string `json:"model"`
		Provider     string `json:"provider"`
		ResponseID   string `json:"responseId"`
		StopReason   string `json:"stopReason"`
		ErrorMessage string `json:"errorMessage"`
		DurationMS   *int64 `json:"durationMs"`
		Usage        *struct {
			Input     *int64 `json:"input"`
			Output    *int64 `json:"output"`
			CacheRead *int64 `json:"cacheRead"`
		} `json:"usage"`
	} `json:"message"`
}

var (
	statusPrefix = regexp.MustCompile(`^\s*(\d{3})\s*:`)
	statusParen  = regexp.MustCompile(`(?i)\b(?:api\s+)?error\s*\((\d{3})\)`)
	codeField    = regexp.MustCompile(`"code"\s*:\s*"?(\d+)"?`)
	abortMessage = regexp.MustCompile(`(?i)^\s*(this operation was aborted|operation aborted)\s*$`)
)

// ParseErrorStatus extracts the HTTP status and provider error code from a Pi
// error message. Providers do not agree on a shape, so all three forms in the
// corpus are read:
//
//	429: {"message":"Provider returned error","code":429,…}   (OpenRouter)
//	meta API error (429): {"code":"rate_limit_exceeded"}      (Meta)
//	{"code":503}                                              (bare body)
func ParseErrorStatus(msg string) (status int, code string) {
	for _, re := range []*regexp.Regexp{statusPrefix, statusParen} {
		if m := re.FindStringSubmatch(msg); m != nil {
			status, _ = strconv.Atoi(m[1])
			break
		}
	}
	if m := codeField.FindStringSubmatch(msg); m != nil {
		code = m[1]
		if status == 0 && len(code) == 3 {
			status, _ = strconv.Atoi(code)
		}
	}
	return status, code
}

// IsAbort reports whether an error-shaped record is really a cancellation. Pi
// records a user abort as `stopReason: "aborted"` with an "Operation aborted"
// message; counting that as a provider failure would blame the provider for the
// operator's keystroke.
func IsAbort(stopReason, message string) bool {
	if stopReason == "aborted" {
		return true
	}
	return abortMessage.MatchString(message)
}

// ParsePiSession reads one transcript and returns its model calls within
// [since, asOf]. Failed calls are kept: they are the whole point. A line that
// does not parse is skipped without failing the file, matching the collector's
// tolerant reader.
func ParsePiSession(path, source string, since, asOf time.Time) ([]Turn, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	var out []Turn
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var rec piLine
		if json.Unmarshal(line, &rec) != nil || rec.Message.Role != "assistant" {
			continue
		}
		at := parseTime(rec.Timestamp)
		if at.IsZero() {
			continue
		}
		if !since.IsZero() && at.Before(since) {
			continue
		}
		if !asOf.IsZero() && at.After(asOf) {
			continue
		}
		t := Turn{Session: session, Source: source, Time: at, Model: rec.Message.Model, Route: rec.Message.Provider, ResponseID: rec.Message.ResponseID, Status: 200}
		t.Tag = Tag(t.Model)
		if rec.Message.DurationMS != nil {
			t.DurationMS = *rec.Message.DurationMS
		}
		if IsAbort(rec.Message.StopReason, rec.Message.ErrorMessage) {
			continue // a cancelled turn is not a provider failure
		}
		if rec.Message.StopReason == "error" || rec.Message.ErrorMessage != "" {
			t.Status, t.ErrorCode = ParseErrorStatus(rec.Message.ErrorMessage)
			if t.Status == 0 {
				t.Status = -1 // failed with no usable status: still a failure
			}
			out = append(out, t)
			continue
		}
		if rec.Message.Usage == nil {
			continue // not a metered call and not a failure: nothing to count
		}
		if v := rec.Message.Usage.Input; v != nil {
			t.Input = *v
		}
		if v := rec.Message.Usage.CacheRead; v != nil {
			t.CacheRead = *v
		}
		if v := rec.Message.Usage.Output; v != nil {
			t.Output = *v
		}
		out = append(out, t)
	}
	return out, sc.Err()
}

// Enrich joins the route cache onto turns by response id, filling the serving
// upstream and the billed cost the transcript does not carry. A turn whose id
// is absent keeps an empty upstream; the summary reports those separately
// instead of inventing one.
func Enrich(turns []Turn, cache map[string]CacheRow) {
	for i := range turns {
		if turns[i].Failed() || turns[i].ResponseID == "" {
			continue
		}
		row, ok := cache[turns[i].ResponseID]
		if !ok {
			continue
		}
		turns[i].Upstream = row.Provider
		if row.CostUSD > 0 {
			turns[i].CostUSD = row.CostUSD
		}
		// The cache row carries the model id the request actually asked for,
		// which is what names the routing tier. The transcript repeats the
		// session's own model field and does not follow a mid-session switch,
		// so the cache wins whenever it has one.
		if row.Model != "" {
			turns[i].Model = row.Model
			turns[i].Tag = Tag(row.Model)
		}
	}
}

// MarkColdResets flags the turns that lost the prompt cache mid-session. The
// first successful turn of a session is excluded: a fresh session has no prefix
// to reuse, so its cold read is expected and not a routing cost.
func MarkColdResets(turns []Turn, minInput int64) {
	sort.SliceStable(turns, func(i, j int) bool {
		if turns[i].Session != turns[j].Session {
			return turns[i].Session < turns[j].Session
		}
		return turns[i].Time.Before(turns[j].Time)
	})
	seenSession := ""
	hadCache := false
	for i := range turns {
		t := &turns[i]
		t.Reset = false
		if t.Session != seenSession {
			seenSession, hadCache = t.Session, false
		}
		if t.Failed() {
			continue
		}
		if hadCache && t.CacheRead == 0 && t.Input >= minInput {
			t.Reset = true
		}
		if t.CacheRead > 0 {
			hadCache = true
		}
	}
}

// Row is one group's measurements. Errors and resets stay separate: a provider
// can be error-prone and cache-stable, which is cheap, or error-free and
// cache-unstable, which is not.
type Row struct {
	Name             string  `json:"name"`
	Turns            int     `json:"turns"`
	Cached           int     `json:"cached_turns"`
	Errors           int     `json:"errors"`
	Resets           int     `json:"resets"`
	ErrorPer1k       float64 `json:"errors_per_1k_turns"`
	ResetPer1k       float64 `json:"resets_per_1k_turns"`
	CostUSD          float64 `json:"cost_usd"`
	ResetCostUSD     float64 `json:"reset_cost_usd"`
	ResetInputTokens int64   `json:"reset_input_tokens"`
	MedianCachedUSD  float64 `json:"median_cached_turn_usd"`
}

// Report is the route-health summary for one window.
type Report struct {
	Since        time.Time      `json:"since"`
	AsOf         time.Time      `json:"as_of"`
	Sessions     int            `json:"sessions"`
	Turns        int            `json:"turns"`
	Errors       int            `json:"errors"`
	StatusCounts map[string]int `json:"status_counts"`
	Upstreams    []Row          `json:"upstreams"`
	Routes       []Row          `json:"routes"`
	Notes        []string       `json:"notes"`
}

// UnknownUpstream names the bucket for turns the sources cannot attribute. It
// is a real bucket, not an error: failed turns have no upstream by definition,
// and a turn served before the route cache existed has none recorded.
const UnknownUpstream = "unknown"

// Summarize groups turns by serving upstream and by routing tag. minInput is
// the input-token threshold a cold turn must reach to count as a reset.
func Summarize(turns []Turn, minInput int64) Report {
	MarkColdResets(turns, minInput)
	rep := Report{StatusCounts: map[string]int{}}
	sessions := map[string]bool{}
	up := map[string]*bucket{}
	route := map[string]*bucket{}
	for _, t := range turns {
		sessions[t.Session] = true
		rep.Turns++
		if t.Failed() {
			rep.Errors++
			key := "failed"
			if t.Status > 0 {
				key = strconv.Itoa(t.Status)
			}
			rep.StatusCounts[key]++
		}
		name := t.Upstream
		if name == "" {
			name = UnknownUpstream
		}
		if up[name] == nil {
			up[name] = &bucket{}
		}
		up[name].add(t)
		rtName := t.Tag
		if rtName == "" {
			rtName = "untagged"
		}
		if route[rtName] == nil {
			route[rtName] = &bucket{}
		}
		route[rtName].add(t)
	}
	rep.Sessions = len(sessions)
	rep.Upstreams = rows(up)
	rep.Routes = rows(route)
	if n := rep.Errors - countErrorsWithUpstream(turns); n > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d failed turn(s) carry no upstream: nothing served them, so they cannot be attributed without guessing", n))
	}
	if n := successfulWithoutUpstream(turns); n > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d successful turn(s) have no route-cache row: either they predate upstream capture or their home keeps its cache elsewhere, so they sit in the %s bucket", n, UnknownUpstream))
	}
	rep.Notes = append(rep.Notes, fmt.Sprintf("a reset is a %d+ input-token turn that re-read its prompt after a cached turn in the same session; the first turn of a session is not a reset", minInput))
	return rep
}

// successfulWithoutUpstream counts metered turns the route cache could not
// attribute. It is the coverage number behind the unknown bucket: a large one
// means the per-upstream split is a sample, not the whole window.
func successfulWithoutUpstream(turns []Turn) int {
	n := 0
	for _, t := range turns {
		if !t.Failed() && t.Upstream == "" {
			n++
		}
	}
	return n
}

func countErrorsWithUpstream(turns []Turn) int {
	n := 0
	for _, t := range turns {
		if t.Failed() && t.Upstream != "" {
			n++
		}
	}
	return n
}

type bucket struct {
	turns, cached, errors, resets int
	cost, resetCost               float64
	resetInput                    int64
	cachedCosts                   []float64
}

func (b *bucket) add(t Turn) {
	b.turns++
	if t.Failed() {
		b.errors++
		return
	}
	if t.Reset {
		b.resets++
		b.resetCost += t.CostUSD
		b.resetInput += t.Input
	}
	if t.CacheRead > 0 {
		b.cached++
		b.cachedCosts = append(b.cachedCosts, t.CostUSD)
	}
	b.cost += t.CostUSD
}

func rows(m map[string]*bucket) []Row {
	out := make([]Row, 0, len(m))
	for name, b := range m {
		r := Row{Name: name, Turns: b.turns, Cached: b.cached, Errors: b.errors, Resets: b.resets, CostUSD: b.cost, ResetCostUSD: b.resetCost, ResetInputTokens: b.resetInput}
		if b.turns > 0 {
			r.ErrorPer1k = float64(b.errors) * 1000 / float64(b.turns)
			r.ResetPer1k = float64(b.resets) * 1000 / float64(b.turns)
		}
		if len(b.cachedCosts) > 0 {
			sorted := append([]float64(nil), b.cachedCosts...)
			sort.Float64s(sorted)
			r.MedianCachedUSD = sorted[len(sorted)/2]
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Turns != out[j].Turns {
			return out[i].Turns > out[j].Turns
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// WriteText renders the report for a terminal. Errors lead, resets follow, and
// the dollars a reset burned sit next to the median cached turn so the two are
// comparable at a glance.
func WriteText(w io.Writer, rep Report) {
	fmt.Fprintf(w, "route health  since %s  as of %s\n", stamp(rep.Since), stamp(rep.AsOf))
	fmt.Fprintf(w, "sessions %d  turns %d  errors %d", rep.Sessions, rep.Turns, rep.Errors)
	if len(rep.StatusCounts) > 0 {
		keys := make([]string, 0, len(rep.StatusCounts))
		for k := range rep.StatusCounts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s:%d", k, rep.StatusCounts[k]))
		}
		fmt.Fprintf(w, " (%s)", strings.Join(parts, " "))
	}
	fmt.Fprintln(w)
	for _, section := range []struct {
		title string
		rows  []Row
	}{{"UPSTREAM", rep.Upstreams}, {"ROUTE", rep.Routes}} {
		if len(section.rows) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n%s\n", section.title)
		fmt.Fprintf(w, "%-20s %7s %6s %8s %7s %8s %10s %10s %10s\n", "name", "turns", "err", "err/1k", "resets", "rst/1k", "cold$", "total$", "med$cached")
		for _, r := range section.rows {
			fmt.Fprintf(w, "%-20s %7d %6d %8.1f %7d %8.1f %10.5f %10.5f %10.5f\n",
				truncate(r.Name, 20), r.Turns, r.Errors, r.ErrorPer1k, r.Resets, r.ResetPer1k, r.ResetCostUSD, r.CostUSD, r.MedianCachedUSD)
		}
	}
	if len(rep.Notes) > 0 {
		fmt.Fprintln(w)
		for _, n := range rep.Notes {
			fmt.Fprintf(w, "note: %s\n", n)
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "all"
	}
	return t.UTC().Format(time.RFC3339)
}

// Collect reads every transcript under one Pi home's agent directory plus its
// route cache, and returns the turns in the window. Sessions and caches under
// .yolo-sessions/<id>/agent are read too: a yolo jail keeps each launch's agent
// state there rather than in the home's own agent directory.
func Collect(piHome string, since, asOf time.Time) ([]Turn, error) {
	turns, _, err := CollectWithNotes(piHome, since, asOf)
	return turns, err
}

// CollectWithNotes behaves like Collect and also returns diagnostic notes
// describing any skipped or errored transcript paths.
func CollectWithNotes(piHome string, since, asOf time.Time) ([]Turn, []string, error) {
	var turns []Turn
	var notes []string
	var walkErrors, parseErrors int
	caches := []string{}
	agentDirs := []string{filepath.Join(piHome, "agent")}
	sessRoot := filepath.Join(piHome, ".yolo-sessions")
	if entries, err := os.ReadDir(sessRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				agentDirs = append(agentDirs, filepath.Join(sessRoot, e.Name(), "agent"))
			}
		}
	}
	for _, dir := range agentDirs {
		caches = append(caches, filepath.Join(dir, "or-route-cache.jsonl"))
		root := filepath.Join(dir, "sessions")
		dirLabel, err := filepath.Rel(piHome, dir)
		if err != nil || dirLabel == "" || dirLabel == "." {
			dirLabel = filepath.Base(dir)
		}
		dirLabel = filepath.ToSlash(dirLabel)
		err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				if path == root && os.IsNotExist(walkErr) {
					return walkErr
				}
				walkErrors++
				return nil
			}
			if d.IsDir() || !strings.HasSuffix(path, ".jsonl") {
				return nil
			}
			relPath, err := filepath.Rel(root, path)
			if err != nil || relPath == "" {
				relPath = filepath.Base(path)
			}
			relSlash := filepath.ToSlash(relPath)
			source := dirLabel + "/" + relSlash
			got, e := ParsePiSession(path, source, since, asOf)
			if e != nil {
				parseErrors++
				return nil
			}
			sessionID := dirLabel + "/" + strings.TrimSuffix(relSlash, ".jsonl")
			for i := range got {
				got[i].Session = sessionID
			}
			turns = append(turns, got...)
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, nil, err
		}
	}
	if walkErrors > 0 {
		notes = append(notes, fmt.Sprintf("%d transcript path(s) could not be walked and were skipped", walkErrors))
	}
	if parseErrors > 0 {
		notes = append(notes, fmt.Sprintf("%d transcript file(s) failed to parse and were skipped", parseErrors))
	}
	cache := map[string]CacheRow{}
	for _, p := range caches {
		got, err := LoadRouteCache(p)
		if err != nil {
			return nil, nil, err
		}
		for k, v := range got {
			cache[k] = v
		}
	}
	Enrich(turns, cache)
	sort.SliceStable(turns, func(i, j int) bool {
		if turns[i].Session != turns[j].Session {
			return turns[i].Session < turns[j].Session
		}
		return turns[i].Time.Before(turns[j].Time)
	})
	return turns, notes, nil
}
