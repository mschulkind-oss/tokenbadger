package spend

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func encode(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func decode(b string, v any) error {
	d := json.NewDecoder(strings.NewReader(b))
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return err
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("extra JSON value")
		}
		return err
	}
	return nil
}
func digest(v any) string { h := sha256.Sum256([]byte(encode(v))); return hex.EncodeToString(h[:]) }
func unique(ss []string) []string {
	m := map[string]bool{}
	for _, s := range ss {
		m[s] = true
	}
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m == nil {
		return map[string]any{}
	}
	return m
}
func meta(v any) *string {
	s, ok := v.(string)
	if !ok || utf8.RuneCountInString(s) > 4096 {
		return nil
	}
	return &s
}
func first(vs ...any) any {
	for _, v := range vs {
		if v != nil && v != "" {
			return v
		}
	}
	return nil
}
func count(v any) *int64 {
	var s string
	switch n := v.(type) {
	case json.Number:
		s = string(n)
	case int64:
		if n < 0 {
			return nil
		}
		return integer(n)
	case int:
		if n < 0 {
			return nil
		}
		return integer(int64(n))
	default:
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return nil
	}
	return integer(n)
}

var tokenKeys = map[string][4]string{
	"claude-messages": {"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"},
	"pi-normalized":   {"input", "output", "cacheRead", "cacheWrite"},
	"converse":        {"inputTokens", "outputTokens", "cacheReadInputTokens", "cacheWriteInputTokens"},
	"responses":       {"input_tokens", "output_tokens", "", ""},
}
var rawDetails = map[string][]string{"cache_creation": {"ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"}, "input_tokens_details": {"cached_tokens", "cache_write_tokens"}, "output_tokens_details": {"thinking_tokens", "reasoning_tokens"}, "provider": {"cachedTokens", "cacheWriteTokens"}}

func safeUsage(raw map[string]any) map[string]any {
	allowed := map[string]bool{"totalTokens": true, "cacheWrite1h": true}
	for _, ks := range tokenKeys {
		for _, k := range ks {
			allowed[k] = true
		}
	}
	out := map[string]any{}
	for k, v := range raw {
		if _, ok := v.(json.Number); ok && allowed[k] {
			out[k] = v
		}
	}
	for k, ks := range rawDetails {
		if m, ok := raw[k].(map[string]any); ok {
			dst := map[string]any{}
			for _, f := range ks {
				if v, ok := m[f].(json.Number); ok {
					dst[f] = v
				}
			}
			out[k] = dst
		}
	}
	if ds, ok := raw["cacheDetails"].([]any); ok {
		dst := []any{}
		for _, v := range ds {
			if m, ok := v.(map[string]any); ok {
				d := map[string]any{}
				for k, v := range m {
					if k == "inputTokens" {
						if _, ok := v.(json.Number); ok {
							d[k] = v
						}
					} else if (k == "ttl" || k == "cacheTTL") && (v == "5m" || v == "1h" || v == "30m") {
						d[k] = v
					}
				}
				dst = append(dst, d)
			}
		}
		out["cacheDetails"] = dst
	}
	return out
}
func normalize(raw map[string]any, schema string) (Tokens, []string) {
	t := Tokens{Writes: map[string]*int64{}}
	reasons := []string{}
	ks, ok := tokenKeys[schema]
	if !ok {
		return t, []string{"token-schema-unknown"}
	}
	vs := []*int64{}
	for _, k := range ks {
		n := count(raw[k])
		if outOfRange(raw[k]) {
			reasons = append(reasons, "token-count-out-of-range")
		}
		if k != "" && n == nil {
			if _, ok := raw[k]; ok {
				reasons = append(reasons, "invalid-token-count")
			} else {
				reasons = append(reasons, "missing-token-count")
			}
		}
		vs = append(vs, n)
	}
	t.Input, t.Output, t.CacheRead, t.CacheWrite = vs[0], vs[1], vs[2], vs[3]
	if schema == "responses" {
		d := object(raw["input_tokens_details"])
		for _, k := range []string{"cached_tokens", "cache_write_tokens"} {
			if outOfRange(d[k]) {
				reasons = append(reasons, "token-count-out-of-range")
			}
		}
		t.CacheRead = count(d["cached_tokens"])
		v, ok := d["cache_write_tokens"]
		if !ok {
			v = json.Number("0")
		}
		t.CacheWrite = count(v)
		if t.CacheRead == nil {
			if _, ok := d["cached_tokens"]; ok {
				reasons = append(reasons, "invalid-token-count")
			} else {
				reasons = append(reasons, "missing-token-count")
			}
		}
		if t.CacheWrite == nil {
			reasons = append(reasons, "invalid-token-count")
		} else if *t.CacheWrite > 0 {
			reasons = append(reasons, "responses-write-semantics-unverified")
		}
		if t.Input != nil && t.CacheRead != nil && t.CacheWrite != nil {
			n, err := checkedAdd(*t.Input, -*t.CacheRead)
			if err == nil {
				n, err = checkedAdd(n, -*t.CacheWrite)
			}
			if err != nil {
				reasons = append(reasons, "token-count-out-of-range")
			}
			if err != nil || n < 0 {
				t.Input = nil
				reasons = append(reasons, "invalid-token-count")
			} else {
				t.Input = integer(n)
			}
		}
	}
	_, c := raw["cache_creation"]
	_, p := raw["cacheWrite1h"]
	_, v := raw["cacheDetails"]
	if val(t.CacheWrite) != 0 || (schema == "claude-messages" && c) || (schema == "pi-normalized" && p) || (schema == "converse" && v) {
		switch {
		case schema == "claude-messages" && c:
			d := object(raw["cache_creation"])
			for _, k := range []string{"ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens"} {
				if outOfRange(d[k]) {
					reasons = append(reasons, "token-count-out-of-range")
				}
			}
			t.Writes["5m"] = count(d["ephemeral_5m_input_tokens"])
			t.Writes["1h"] = count(d["ephemeral_1h_input_tokens"])
		case schema == "pi-normalized" && p:
			one := count(raw["cacheWrite1h"])
			if outOfRange(raw["cacheWrite1h"]) {
				reasons = append(reasons, "token-count-out-of-range")
			}
			t.Writes["1h"] = one
			var other *int64
			if one != nil && t.CacheWrite != nil {
				other = integer(*t.CacheWrite - *one)
			}
			t.Writes["non_1h"] = other
		case schema == "converse" && v:
			ds, _ := raw["cacheDetails"].([]any)
			for _, v := range ds {
				d := object(v)
				ttl := str(meta(first(d["ttl"], d["cacheTTL"])))
				if ttl == "" {
					ttl = "unknown"
				}
				n := count(d["inputTokens"])
				if outOfRange(d["inputTokens"]) {
					reasons = append(reasons, "token-count-out-of-range")
				}
				if n == nil {
					reasons = append(reasons, "cache-write-split-invalid")
				} else {
					next, err := checkedAdd(val(t.Writes[ttl]), *n)
					if err != nil {
						reasons = append(reasons, "cache-write-split-invalid", "token-count-out-of-range")
						t.Writes[ttl] = nil
					} else {
						t.Writes[ttl] = integer(next)
					}
				}
			}
		default:
			t.Writes["unknown"] = t.CacheWrite
		}
		total := int64(0)
		bad := false
		for _, n := range t.Writes {
			if n == nil || *n < 0 {
				bad = true
			}
			next, err := checkedAdd(total, val(n))
			if err != nil {
				bad = true
				reasons = append(reasons, "token-count-out-of-range")
			} else {
				total = next
			}
		}
		if bad || t.CacheWrite == nil || total != *t.CacheWrite {
			reasons = append(reasons, "cache-write-split-invalid")
		}
	}
	if t.Input != nil && t.CacheRead != nil && t.CacheWrite != nil {
		a, err := checkedAdd(*t.Input, *t.CacheRead)
		if err == nil {
			a, err = checkedAdd(a, *t.CacheWrite)
		}
		if err != nil {
			reasons = append(reasons, "token-count-out-of-range")
		} else {
			t.ContextInput = integer(a)
		}
	}
	return t, unique(reasons)
}
func parseTime(s string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t, err = time.Parse("2006-01-02T15:04:05.999999999-0700", s)
	}
	return t, err
}
func iso(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	t, err := parseTime(s)
	if err != nil || t.UTC().Year() < 1 || t.UTC().Year() > 9999 {
		return nil
	}
	out := isoFormat(t)
	return &out
}
func isoFormat(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05+00:00")
	}
	return t.Format("2006-01-02T15:04:05.000000+00:00")
}
func extract(row map[string]any, agent string, h map[string]any) *Event {
	kind := str(meta(row["type"]))
	msg := object(row["message"])
	schema := "pi-normalized"
	var response, provider, session, entry *string
	timestamp := iso(row["timestamp"])
	if agent == "claude" {
		if kind != "assistant" || msg["role"] != "assistant" {
			return nil
		}
		schema = "claude-messages"
		response = meta(msg["id"])
		provider = meta(first(msg["provider"], row["provider"]))
		if provider == nil && strings.HasPrefix(str(response), "msg_bdrk_") {
			provider = ptr("amazon-bedrock")
		}
		session = meta(row["sessionId"])
		entry = meta(row["uuid"])
	} else {
		if kind == "message" {
			if msg["role"] != "assistant" {
				return nil
			}
		} else if kind == "usage" || kind == "compaction" || kind == "branch_summary" {
			msg = row
		} else {
			return nil
		}
		provider = meta(msg["provider"])
		session = meta(h["id"])
		entry = meta(row["id"])
		if kind == "message" {
			if n := signedCount(msg["timestamp"]); n != nil {
				timestamp = iso(isoFormat(time.UnixMilli(*n)))
			}
		}
	}
	raw, ok := msg["usage"].(map[string]any)
	if !ok {
		return nil
	}
	usage := safeUsage(raw)
	tokens, reasons := normalize(usage, schema)
	e := &Event{Agent: agent, Kind: kind, SessionID: session, EntryID: entry, ResponseID: response, RequestID: meta(row["requestId"]), Provider: provider, Model: meta(msg["model"]), API: meta(msg["api"]), Route: meta(first(msg["route"], row["route"])), Tier: meta(first(raw["resolved_service_tier"], msg["resolvedServiceTier"], raw["service_tier"], msg["requestedServiceTier"], msg["serviceTier"])), TierResolved: meta(first(raw["resolved_service_tier"], msg["resolvedServiceTier"])), TierRequested: meta(first(msg["requestedServiceTier"], msg["serviceTier"])), TierObserved: meta(raw["service_tier"]), Cwd: meta(first(row["cwd"], h["cwd"])), Timestamp: timestamp, PersistedTimestamp: iso(row["timestamp"]), StopReason: meta(first(msg["stopReason"], msg["stop_reason"])), Schema: schema, RawUsage: usage, Tokens: tokens, Warnings: reasons, ParentSession: meta(h["parentSession"])}
	if agent == "pi" {
		if cost, exists := object(raw["cost"])["total"]; exists {
			e.ClientCostUSD = clientCost(cost)
			if e.ClientCostUSD == nil {
				e.Warnings = append(e.Warnings, "invalid-client-cost")
			}
		}
	}
	if timestamp == nil {
		e.Warnings = append(e.Warnings, "timestamp-unknown")
	}
	if agent == "pi" && session == nil {
		e.Warnings = append(e.Warnings, "missing-session-header")
	}
	if (agent == "claude" && response == nil) || (agent == "pi" && (entry == nil || session == nil)) {
		e.Warnings = append(e.Warnings, "dedupe-unverified")
	}
	if str(e.StopReason) == "error" || str(e.StopReason) == "aborted" {
		e.Warnings = append(e.Warnings, "failed-or-aborted-response")
	}
	return e
}

// Python's JSON reader accepts non-finite numeric extensions. Remove them only
// outside strings before decoding; safeUsage subsequently drops null values.
func finiteJSON(line []byte) []byte {
	out := make([]byte, 0, len(line))
	quoted, escaped := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quoted {
			out = append(out, c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			out = append(out, c)
			continue
		}
		matched := false
		for _, word := range []string{"-Infinity", "Infinity", "NaN"} {
			if bytes.HasPrefix(line[i:], []byte(word)) {
				out = append(out, []byte("null")...)
				i += len(word) - 1
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, c)
		}
	}
	return out
}
func signedCount(v any) *int64 {
	n, ok := v.(json.Number)
	if !ok {
		return nil
	}
	i, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		return nil
	}
	return integer(i)
}
func parseRow(line []byte) (map[string]any, error) {
	if !bytes.Equal([]byte(strings.ToValidUTF8(string(line), "\x00")), line) {
		return nil, fmt.Errorf("invalid JSON or UTF-8")
	}
	var row map[string]any
	err := decode(string(finiteJSON(line)), &row)
	if row == nil && err == nil {
		err = fmt.Errorf("not an object")
	}
	return row, err
}
