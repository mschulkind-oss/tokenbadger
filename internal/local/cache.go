package local

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Cache uses normalized accounting only, never transcript text. Changed files are rebuilt.
type Collection struct {
	BytesRead      int64     `json:"source_bytes_read"`
	CacheBytesRead int64     `json:"cache_bytes_read"`
	ElapsedMS      *int64    `json:"elapsed_ms,omitempty"`
	Mode           string    `json:"mode"`
	VerifiedAt     time.Time `json:"verified_at"`
	Reused         int       `json:"files_reused"`
	Parsed         int       `json:"files_parsed"`
	// PartialsReused counts files skipped via stored per-file partials
	// (skip.go). It is kept separate from Reused/Parsed so line-cache
	// accounting stays honest: a partial hit reads neither the source
	// file nor its line-cache entry.
	PartialsReused int `json:"partials_reused"`
}
type fileCache struct {
	Version  int
	Stamp    string
	Lines    []json.RawMessage
	Warnings []string
}

// Session file-cache framing versions. v8 is NDJSON: one header JSON
// object line followed by raw projected lines, decoded line by line so
// cache hits never re-parse a whole-file JSON envelope. v7 (a single
// JSON document) is still readable; misses rewrite as v8.
const (
	sessionCacheVersion   = 12
	sessionCacheVersionV7 = 7
)

// cacheHeader is the first line of a v8 session cache file.
type cacheHeader struct {
	Version  int
	Stamp    string
	Warnings []string
	Count    int
}

func fingerprint(st os.FileInfo) string {
	if st == nil {
		return ""
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	ctimeSec, ctimeNsec := statCtime(s)
	return fmt.Sprintf("%d:%d:%d:%d:%d:%d", s.Dev, s.Ino, st.Size(), st.ModTime().UnixNano(), ctimeSec, ctimeNsec)
}
func privateCache(dir string) bool {
	if dir == "" {
		return false
	}
	if os.MkdirAll(dir, 0700) != nil {
		return false
	}
	st, e := os.Lstat(dir)
	return e == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 && st.Mode().Perm() == 0700
}
func writeCache(path string, v any) {
	b, e := jsonMarshal(v)
	if e != nil {
		return
	}
	atomicWriteFile(path, b)
}
func atomicWriteFile(path string, b []byte) {
	f, e := os.CreateTemp(filepath.Dir(path), accountingTempPrefix)
	if e != nil {
		return
	}
	defer os.Remove(f.Name())
	f.Chmod(0600)
	_, e = f.Write(b)
	f.Close()
	if e == nil {
		os.Rename(f.Name(), path)
	}
}

// writeLinesCache stores projected lines as NDJSON: a small header JSON
// object on the first line, then one raw projected line per line.
func writeLinesCache(path string, h cacheHeader, lines []json.RawMessage) {
	h.Count = len(lines)
	hb, e := jsonMarshal(h)
	if e != nil {
		return
	}
	var buf bytes.Buffer
	buf.Write(hb)
	buf.WriteByte('\n')
	for _, l := range lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	atomicWriteFile(path, buf.Bytes())
}

// splitHeader decodes the first line of a cache file as a v8 header.
// v7 single-document envelopes have no newline, so they fall through.
func splitHeader(b []byte) (cacheHeader, []byte, bool) {
	var h cacheHeader
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return h, nil, false
	}
	if jsonUnmarshal(b[:i], &h) != nil {
		return h, nil, false
	}
	return h, b[i+1:], true
}

// consumeNDJSON decodes v8 body lines one by one. It reports false when
// the body does not match the header count so the caller falls back to
// a full source re-parse (which rewrites the cache).
func consumeNDJSON(body []byte, h cacheHeader, stats *Collection, cacheBytes int64, consume func(map[string]json.RawMessage, json.RawMessage), warn func(string)) bool {
	type pendingLine struct {
		m   map[string]json.RawMessage
		raw json.RawMessage
	}
	var pending []pendingLine
	n := 0
	for len(body) > 0 {
		var line []byte
		if i := bytes.IndexByte(body, '\n'); i >= 0 {
			line, body = body[:i], body[i+1:]
		} else {
			line, body = body, nil
		}
		if len(line) == 0 {
			continue
		}
		n++
		if n > h.Count {
			return false
		}
		// Buffer the hit: a count mismatch below must fall back to a
		// full re-parse with no partial consume.
		pending = append(pending, pendingLine{obj(line), line})
	}
	if n != h.Count {
		return false
	}
	stats.Reused++
	stats.CacheBytesRead += cacheBytes
	for _, p := range pending {
		consume(p.m, p.raw)
	}
	for _, w := range h.Warnings {
		warn(w)
	}
	return true
}

// safeRowKind keeps a bounded lowercase identifier (e.g. compaction_failed) and rejects free text.
func safeRowKind(k string) bool {
	if k == "" || len(k) > 64 || k[0] < 'a' || k[0] > 'z' {
		return false
	}
	for i := 1; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func selectFields(m map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	v := map[string]json.RawMessage{}
	for _, k := range keys {
		if b, ok := m[k]; ok {
			v[k] = b
		}
	}
	return v
}

// validatedCacheInt keeps a projected numeric only when it parses as an int
// in [lo,hi]; anything else (text, floats, out-of-range epochs) is dropped
// so caches never carry non-numeric neighbors.
func validatedCacheInt(raw json.RawMessage, lo, hi int64) *int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var n int64
	if jsonUnmarshal(raw, &n) != nil || n < lo || n > hi {
		return nil
	}
	return &n
}

func validatedCacheFloat(raw json.RawMessage, lo, hi float64) *float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var f float64
	if jsonUnmarshal(raw, &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < lo || f > hi {
		return nil
	}
	return &f
}
func project(b []byte) json.RawMessage {
	m := obj(b)
	if m == nil {
		return json.RawMessage(`!`)
	}
	out, _ := projectMap(m)
	return out
}

// projectMap fuses the privacy allowlist projection with the consume path:
// callers that already parsed the line pass m in and get back both the
// cache bytes and the parsed projected fields, so each line is unmarshaled
// exactly once. The returned bytes are identical to project() output.
func projectMap(m map[string]json.RawMessage) (json.RawMessage, map[string]json.RawMessage) {
	typ := str(m, "type")
	if str(m, "recordType") != "" {
		typ = "message"
		if str(m, "recordType") == "truncated" {
			typ = "session"
		}
	}
	switch typ {
	case "session", "session_meta", "turn_context", "token_usage_record", "assistant", "session.shutdown", "event_msg", "session.start", "session.model_change", "assistant.message", "session.compaction_complete", "compaction", "branch_summary", "usage", "model_change":
	case "message", "thinking_level_change":
	default:
		if str(m, "id") == "" {
			return nil, nil
		}
	}
	v := map[string]json.RawMessage{}
	safeType := typ
	switch safeType {
	case "session", "session_meta", "turn_context", "token_usage_record", "assistant", "session.shutdown", "event_msg", "message", "thinking_level_change", "custom", "tool", "user", "session.start", "session.model_change", "assistant.message", "session.compaction_complete", "compaction", "branch_summary", "usage", "model_change":
	default:
		safeType = "ancestry_entry"
	}
	v["type"], _ = jsonMarshal(safeType)
	if id := str(m, "id"); id != "" {
		v["id"], _ = jsonMarshal(id)
	}
	if ts := str(m, "timestamp"); ts != "" {
		if _, err := time.Parse(time.RFC3339Nano, ts); err == nil {
			v["timestamp"], _ = jsonMarshal(ts)
		}
	}
	if raw, exists := m["version"]; exists {
		var version int
		if jsonUnmarshal(raw, &version) == nil && version >= 0 && version <= 100 {
			v["version"], _ = jsonMarshal(version)
		} else {
			v["version"] = json.RawMessage(`0`)
		}
	}
	switch rt := str(m, "recordType"); rt {
	case "message", "truncated":
		v["recordType"], _ = jsonMarshal(rt)
	}
	protectFields(v, "id")
	if str(m, "id") == "" {
		delete(v, "id")
	}
	if raw, ok := m["parentId"]; ok {
		v["parentId"] = json.RawMessage(`false`)
		if string(raw) == "null" {
			v["parentId"] = json.RawMessage(`null`)
		} else if id := str(m, "parentId"); id != "" {
			v["parentId"], _ = jsonMarshal(ProtectedIdentity(id))
		}
	}
	if typ == "thinking_level_change" {
		v["thinkingLevel"] = projectedThinking(m["thinkingLevel"])
	}
	if len(m["parentSession"]) > 0 || len(m["parentSessionId"]) > 0 || len(m["parentSessionFile"]) > 0 {
		v["parentSession"] = json.RawMessage(`true`)
	}
	// Copilot's message-level usage and model context: a store that never wrote
	// a shutdown with modelMetrics still carries output tokens per message and
	// compaction usage. Only those numerics enter the projection.
	switch str(m, "type") {
	case "session.start":
		d := obj(m["data"])
		q := map[string]any{}
		if s := str(d, "selectedModel"); s != "" {
			q["selectedModel"] = s
		}
		if s := str(obj(d["context"]), "model"); s != "" {
			q["context"] = map[string]string{"model": s}
		}
		if len(q) > 0 {
			v["data"], _ = jsonMarshal(q)
		}
	case "session.model_change":
		if s := str(obj(m["data"]), "newModel"); s != "" {
			v["data"], _ = jsonMarshal(map[string]string{"newModel": s})
		}
	case "assistant.message":
		if n := validatedCacheInt(obj(m["data"])["outputTokens"], 0, 1<<40); n != nil {
			v["data"], _ = jsonMarshal(map[string]int64{"outputTokens": *n})
		}
	case "session.compaction_complete":
		used := obj(obj(m["data"])["compactionTokensUsed"])
		q := map[string]int64{}
		for _, k := range []string{"input", "output", "cachedInput"} {
			if n := validatedCacheInt(used[k], 0, 1<<40); n != nil {
				q[k] = *n
			}
		}
		if len(q) > 0 {
			v["data"], _ = jsonMarshal(map[string]any{"compactionTokensUsed": q})
		}
	}
	// Pi accounting rows carry usage and model context only; project the bounded fields, never text bodies.
	if typ == "compaction" || typ == "branch_summary" || typ == "usage" || typ == "model_change" {
		for _, k := range []string{"model", "provider", "modelId"} {
			if s := str(m, k); s != "" {
				v[k], _ = jsonMarshal(s)
			}
		}
		if k := str(m, "kind"); k != "" && safeRowKind(k) {
			v["kind"], _ = jsonMarshal(k)
		}
		if len(m["usage"]) > 0 {
			rawUsage := obj(m["usage"])
			u := selectFields(rawUsage, "input", "output", "cacheRead", "cacheWrite", "cacheWrite1h", "reasoning")
			projectUsageCost(u, rawUsage)
			if len(u) > 0 {
				v["usage"], _ = jsonMarshal(u)
			}
		}
		out, _ := jsonMarshal(v)
		return out, v
	}
	// Non-assistant Pi entries supply ancestry only, never their payloads.
	if typ == "thinking_level_change" || (typ == "message" && str(obj(m["message"]), "role") != "assistant") || (typ != "session" && typ != "session_meta" && typ != "turn_context" && typ != "token_usage_record" && typ != "assistant" && typ != "session.shutdown" && typ != "event_msg" && typ != "message") {
		out, _ := jsonMarshal(v)
		return out, v
	}
	for _, k := range []string{"message", "payload"} {
		p := obj(m[k])
		q := selectFields(p, "id", "responseId", "response_id", "role", "model", "model_provider", "provider", "type")
		genProbe := str(p, "responseId")
		if genProbe == "" {
			genProbe = str(p, "id")
		}
		if genProbe == "" {
			genProbe = str(p, "response_id")
		}
		if strings.HasPrefix(genProbe, "gen_") {
			q["isUpstreamGenId"] = json.RawMessage(`true`)
		}
		protectFields(q, "id", "responseId", "response_id")
		if k == "message" && str(p, "role") == "assistant" {
			if raw, ok := p["thinkingLevel"]; ok {
				q["thinkingLevel"] = projectedThinking(raw)
			}
			// tokStats anchors are numeric only; text/secret neighbors
			// never enter the projection.
			if n := validatedCacheInt(p["durationMs"], 0, 86400000); n != nil {
				q["durationMs"], _ = jsonMarshal(n)
			}
			if n := validatedCacheInt(p["requestStartedAt"], 1e12, 3e12); n != nil {
				q["requestStartedAt"], _ = jsonMarshal(n)
			}
			if ts := obj(p["tokStats"]); len(ts) > 0 {
				w, e := validatedCacheInt(ts["wait"], 0, 86400000), validatedCacheInt(ts["e2e"], 0, 86400000)
				if w != nil || e != nil {
					out := map[string]int64{}
					if w != nil {
						out["wait"] = *w
					}
					if e != nil {
						out["e2e"] = *e
					}
					q["tokStats"], _ = jsonMarshal(out)
				}
			}
		}
		rawUsage := obj(p["usage"])
		u := selectFields(rawUsage, "input", "output", "cacheRead", "cacheWrite", "reasoning", "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "cached_input_tokens", "cache_write_input_tokens", "reasoning_output_tokens")
		projectUsageCost(u, rawUsage)
		projectUsageProvider(u, rawUsage)
		q["usage"], _ = jsonMarshal(u)
		if perf := parsePerformance(p["tokRate"]); perf != nil {
			q["tokRate"], _ = jsonMarshal(perf)
		}
		v[k], _ = jsonMarshal(q)
	}
	// Record-level responseMetrics timing is numeric only (version/basis/
	// phase text never enters the projection); parseTokStats validates it.
	if rm := obj(m["responseMetrics"]); len(rm) > 0 {
		out := map[string]json.RawMessage{}
		for _, k := range []string{"startedAt", "firstDeltaAt", "endedAt"} {
			if n := validatedCacheInt(rm[k], 1e12, 3e12); n != nil {
				out[k], _ = jsonMarshal(n)
			}
		}
		for _, k := range []string{"elapsedMs", "generationMs"} {
			if f := validatedCacheFloat(rm[k], 0, 86400000); f != nil {
				out[k], _ = jsonMarshal(f)
			}
		}
		for _, k := range []string{"reasoningTokens", "outputTokens"} {
			if n := validatedCacheInt(rm[k], 0, 1<<40); n != nil {
				out[k], _ = jsonMarshal(n)
			}
		}
		if len(out) > 0 {
			v["responseMetrics"], _ = jsonMarshal(out)
		}
	}
	// Copilot shutdown usage is model-level, not request-level.
	if str(m, "type") == "session.shutdown" {
		p := obj(m["data"])
		if len(p) == 0 {
			p = m
		}
		q := selectFields(p, "totalPremiumRequests")
		var metrics map[string]json.RawMessage
		if jsonUnmarshal(p["modelMetrics"], &metrics) == nil {
			out := map[string]any{}
			for model, raw := range metrics {
				out[model] = map[string]any{"usage": selectFields(obj(obj(raw)["usage"]), "inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens")}
			}
			q["modelMetrics"], _ = jsonMarshal(out)
		} else {
			var arr []struct {
				Key   string `json:"key"`
				Value struct {
					Usage map[string]json.RawMessage `json:"usage"`
				} `json:"value"`
			}
			jsonUnmarshal(p["modelMetrics"], &arr)
			for i := range arr {
				arr[i].Value.Usage = selectFields(arr[i].Value.Usage, "inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens")
			}
			q["modelMetrics"], _ = jsonMarshal(arr)
		}
		v["data"], _ = jsonMarshal(q)
	}
	out, _ := jsonMarshal(v)
	return out, v
}
func cachedLines(f *os.File, dir string, revalidate bool, stats *Collection, consume func(map[string]json.RawMessage, json.RawMessage), warn func(string)) {
	if dir == "" {
		stats.Parsed++
		if st, e := f.Stat(); e == nil {
			stats.BytesRead += st.Size()
		}
		readLines(f, func(b []byte) {
			m := obj(b)
			if m == nil {
				consume(nil, b)
				return
			}
			p, proj := projectMap(m)
			if p == nil {
				return
			}
			consume(proj, p)
		}, warn)
		return
	}
	st, _ := f.Stat()
	stamp := fingerprint(st)
	path := filepath.Join(dir, hashKey(f.Name())+".json")
	b, cacheSt, e := readBoundedWithStat(path, 128<<20)
	if !revalidate && e == nil {
		if h, body, ok := splitHeader(b); ok && h.Version == sessionCacheVersion && h.Stamp == stamp && stamp != "" {
			// v8 hit: lines decode one by one, no whole-file re-parse.
			if consumeNDJSON(body, h, stats, int64(len(b)), consume, warn) {
				touchCacheIfStale(path, cacheSt, time.Now())
				return
			}
		}
		// v7 hit: parse the old single-document envelope. A v7 hit is
		// served as-is; the rewrite to v8 happens lazily on the next
		// miss, when the source is re-parsed anyway.
		var c fileCache
		if jsonUnmarshal(b, &c) == nil && c.Version == sessionCacheVersionV7 && c.Stamp == stamp && stamp != "" {
			stats.Reused++
			stats.CacheBytesRead += int64(len(b))
			for _, b := range c.Lines {
				m := obj(b)
				if m == nil {
					consume(nil, b)
					continue
				}
				consume(m, b)
			}
			for _, w := range c.Warnings {
				warn(w)
			}
			touchCacheIfStale(path, cacheSt, time.Now())
			return
		}
	}
	stats.Parsed++
	if st != nil {
		stats.BytesRead += st.Size()
	}
	var lines []json.RawMessage
	var warnings []string
	readLines(f, func(b []byte) {
		m := obj(b)
		if m == nil {
			warnings = append(warnings, "parse_failure")
			warn("parse_failure")
			return
		}
		p, proj := projectMap(m)
		if p == nil {
			return
		}
		// p is Marshal output, always valid JSON; the unparsable-line
		// case above preserves the old parse_failure behavior.
		lines = append(lines, p)
		consume(proj, p)
	}, func(w string) { warnings = append(warnings, w); warn(w) })
	end, _ := os.Stat(f.Name())
	if fingerprint(end) == stamp && stamp != "" {
		writeLinesCache(path, cacheHeader{Version: sessionCacheVersion, Stamp: stamp, Warnings: warnings}, lines)
	}
}

type cachedAgent struct {
	WorkflowAgent
	SessionID string
	CallID    string
}
type workflowCache struct {
	Version int
	Stamp   string
	Result  workflowResult
	Agents  []cachedAgent
}

func workflowStamp(path string) string {
	a, e := os.Lstat(path)
	if e != nil {
		return ""
	}
	b, e := os.Lstat(path + ".events.jsonl")
	if e != nil && !os.IsNotExist(e) {
		return ""
	}
	return fingerprint(a) + "/" + fingerprint(b)
}
func cachedWorkflow(path string, h Home, o Options, stats *Collection) (*workflowResult, error) {
	stamp := workflowStamp(path)
	cachePath := filepath.Join(o.CacheDir, hashKey(path)+"-workflow.json")
	var c workflowCache
	// A cache cannot turn unreadable/nonregular sources into available evidence.
	for _, p := range []string{path, path + ".events.jsonl"} {
		st, e := os.Lstat(p)
		if os.IsNotExist(e) && p != path {
			continue
		}
		if e != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("unreadable workflow source")
		}
		f, e := os.Open(p)
		if e != nil {
			return nil, e
		}
		f.Close()
	}
	if o.CacheDir != "" && !o.Revalidate {
		b, cacheSt, e := readBoundedWithStat(cachePath, 32<<20)
		if e == nil && jsonUnmarshal(b, &c) == nil && c.Version == 7 && c.Stamp == stamp && stamp != "" {
			stats.Reused++
			stats.CacheBytesRead += int64(len(b))
			out := []WorkflowAgent{}
			for _, a := range c.Agents {
				a.WorkflowAgent.Session = a.SessionID
				a.WorkflowAgent.Call = a.CallID
				if a.SessionID != "" {
					a.WorkflowAgent.SessionKey = sessionPublicKey(a.SessionID)
				}
				a.WorkflowAgent.Repo = h.Repo
				out = append(out, a.WorkflowAgent)
			}
			c.Result.Agents = out
			for i := range c.Result.SDK {
				c.Result.SDK[i].Repo = h.Repo
			}
			if workflowStamp(path) != stamp {
				return nil, fmt.Errorf("changed during collection")
			}
			touchCacheIfStale(cachePath, cacheSt, time.Now())
			return &c.Result, nil
		}
	}
	stats.Parsed++
	a, e := readWorkflow(path, h)
	if a != nil {
		stats.BytesRead += a.BytesRead
	}
	if e != nil {
		return nil, e
	}
	if workflowStamp(path) != stamp {
		return nil, fmt.Errorf("changed during collection")
	}
	if o.CacheDir != "" && stamp != "" {
		c = workflowCache{Version: 7, Stamp: stamp, Result: *a}
		for _, x := range a.Agents {
			c.Agents = append(c.Agents, cachedAgent{x, x.Session, x.Call})
		}
		writeCache(cachePath, c)
	}
	return a, nil
}

// ProtectedIdentity is an idempotent, one-way identity projection shared by
// live parsing and caches. Raw session/request IDs never enter cache JSON.
func ProtectedIdentity(s string) string {
	if s == "" {
		return ""
	}
	if len(s) == 67 && s[:3] == "h1:" {
		if _, e := hex.DecodeString(s[3:]); e == nil {
			return s
		}
	}
	b := sha256.Sum256([]byte(s))
	return "h1:" + hex.EncodeToString(b[:])
}
func protectFields(m map[string]json.RawMessage, keys ...string) {
	for _, k := range keys {
		if s := str(m, k); s != "" {
			m[k], _ = jsonMarshal(ProtectedIdentity(s))
		}
	}
}

func validatedNonNegCost(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var f float64
	if jsonUnmarshal(raw, &f) == nil && f >= 0 && !math.IsNaN(f) && !math.IsInf(f, 0) {
		b, err := jsonMarshal(f)
		return b, err == nil
	}
	var s string
	if jsonUnmarshal(raw, &s) == nil {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" {
			if parsed, err := strconv.ParseFloat(trimmed, 64); err == nil && parsed >= 0 && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				b, merr := jsonMarshal(trimmed)
				return b, merr == nil
			}
		}
	}
	return nil, false
}

func projectUsageCost(dst, src map[string]json.RawMessage) {
	cRaw, ok := src["cost"]
	if !ok || len(cRaw) == 0 || string(cRaw) == "null" {
		return
	}
	if v, ok := validatedNonNegCost(cRaw); ok {
		dst["cost"] = v
		return
	}
	c := obj(cRaw)
	if tot, ok := validatedNonNegCost(c["total"]); ok {
		dst["cost"], _ = jsonMarshal(map[string]json.RawMessage{"total": tot})
	}
}

func projectUsageProvider(dst, src map[string]json.RawMessage) {
	pRaw, ok := src["provider"]
	if !ok || len(pRaw) == 0 || string(pRaw) == "null" {
		return
	}
	p := obj(pRaw)
	r := obj(p["raw"])
	if cost, ok := validatedNonNegCost(r["cost"]); ok {
		dst["provider"], _ = jsonMarshal(map[string]any{
			"raw": map[string]json.RawMessage{"cost": cost},
		})
	}
}
func SessionKey(s string) string { return sessionPublicKey(s) }

const (
	// DefaultAccountingCacheMaxBytes bounds total on-disk size of accounting-cache.
	DefaultAccountingCacheMaxBytes int64 = 512 << 20
	// DefaultAccountingCacheMaxAge bounds how long unused accounting-cache entries survive.
	DefaultAccountingCacheMaxAge = 30 * 24 * time.Hour
	// DefaultAccountingCacheKeepN bounds total cache entry files retained in accounting-cache.
	DefaultAccountingCacheKeepN = 50000

	accountingTempPrefix   = ".accounting-"
	accountingTempSweepAge = time.Hour
	cacheTouchInterval     = 24 * time.Hour
)

// CacheLimits bounds disk growth in an accounting-cache directory. Zero or
// negative fields fall back to the package defaults.
type CacheLimits struct {
	MaxBytes int64
	MaxAge   time.Duration
	KeepN    int
}

func resolveAccountingCacheLimits(l CacheLimits) CacheLimits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultAccountingCacheMaxBytes
	}
	if l.MaxAge <= 0 {
		l.MaxAge = DefaultAccountingCacheMaxAge
	}
	if l.KeepN <= 0 {
		l.KeepN = DefaultAccountingCacheKeepN
	}
	return l
}

// touchCacheIfStale refreshes a cache entry's mtime when it is at least
// cacheTouchInterval old so active entries are not evicted by age or LRU order.
func touchCacheIfStale(path string, st os.FileInfo, now time.Time) {
	if st == nil || now.Sub(st.ModTime()) < cacheTouchInterval {
		return
	}
	_ = os.Chtimes(path, now, now)
}

// EnforceCacheLimits sweeps stale orphan temp files and enforces age,
// keep-N, and total-byte caps on an accounting-cache directory.
func EnforceCacheLimits(dir string, limits CacheLimits) int {
	return pruneAccountingCache(dir, limits, time.Now())
}

// pruneAccountingCache sweeps stale orphan temp files and enforces age,
// keep-N, and total-byte caps on accounting-cache entries (oldest-mtime first).
func pruneAccountingCache(dir string, limits CacheLimits, now time.Time) int {
	if dir == "" {
		return 0
	}
	limits = resolveAccountingCacheLimits(limits)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type cacheEntry struct {
		name    string
		size    int64
		modTime time.Time
	}
	var kept []cacheEntry
	removed := 0
	for _, ent := range ents {
		if ent.IsDir() || ent.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := ent.Name()
		info, err := ent.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(name, accountingTempPrefix) {
			if now.Sub(info.ModTime()) >= accountingTempSweepAge {
				_ = os.Remove(filepath.Join(dir, name))
			}
			continue
		}
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if limits.MaxAge > 0 && now.Sub(info.ModTime()) > limits.MaxAge {
			if os.Remove(filepath.Join(dir, name)) == nil {
				removed++
			}
			continue
		}
		kept = append(kept, cacheEntry{
			name:    name,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	sort.Slice(kept, func(i, j int) bool {
		if !kept[i].modTime.Equal(kept[j].modTime) {
			return kept[i].modTime.After(kept[j].modTime)
		}
		return kept[i].name < kept[j].name
	})
	if limits.KeepN > 0 && len(kept) > limits.KeepN {
		for _, e := range kept[limits.KeepN:] {
			if os.Remove(filepath.Join(dir, e.name)) == nil {
				removed++
			}
		}
		kept = kept[:limits.KeepN]
	}
	var totalBytes int64
	for _, e := range kept {
		totalBytes += e.size
	}
	for limits.MaxBytes > 0 && totalBytes > limits.MaxBytes && len(kept) > 0 {
		last := kept[len(kept)-1]
		kept = kept[:len(kept)-1]
		totalBytes -= last.size
		if os.Remove(filepath.Join(dir, last.name)) == nil {
			removed++
		}
	}
	return removed
}
