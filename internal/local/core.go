package local

// Core transport evidence is terminal, nonadditive evidence, never request accounting.
import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type CoreRecord map[string]any
type CoreSource struct {
	Key         string `json:"source_key"`
	Kind        string `json:"kind"`
	Status      string `json:"status"`
	Repo        string `json:"repo"`
	Attribution string `json:"repo_attribution"`
}
type CoreEvidence struct {
	Attempts           []CoreRecord `json:"core_attempts"`
	Gaps               []CoreRecord `json:"core_coverage_gaps"`
	Sources            []CoreSource `json:"core_sources"`
	MatchedAttempts    int          `json:"core_matched_attempts"`
	GenerationAttempts int          `json:"core_generation_attempts"`
	ConnectionAttempts int          `json:"core_connection_attempts"`
	ConflictedAttempts int          `json:"core_conflicted_attempts"`
	MatchedGaps        int          `json:"core_matched_gaps"`
	Limited            bool         `json:"core_limited"`
	GapLimited         bool         `json:"core_gaps_limited"`
	Join               string       `json:"sdk_core_join"`
}

var coreFilename = regexp.MustCompile(`^attempts-[0-9]+-[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}-[0-9]{6}\.jsonl$`)
var coreIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_./:-]{1,256}$`)
var coreLabel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,159}$`)

func coreEnum(m map[string]json.RawMessage, k, values string) any {
	s := str(m, k)
	for _, v := range strings.Split(values, "|") {
		if s == v && s != "" {
			return s
		}
	}
	return nil
}
func coreNumber(raw json.RawMessage, integral bool) any {
	var n float64
	if strings.TrimSpace(string(raw)) == "null" || jsonUnmarshal(raw, &n) != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || (integral && (n > 9007199254740991 || math.Trunc(n) != n)) {
		return nil
	}
	return n
}
func coreBool(raw json.RawMessage) any {
	var b bool
	if jsonUnmarshal(raw, &b) != nil || strings.TrimSpace(string(raw)) == "null" {
		return nil
	}
	return b
}
func coreID(m map[string]json.RawMessage, k string) string {
	s := str(m, k)
	if len(s) > 256 || !coreIdentifier.MatchString(s) {
		return ""
	}
	return ProtectedIdentity(s)
}
func coreName(m map[string]json.RawMessage, k string) any {
	s := str(m, k)
	if !coreLabel.MatchString(s) {
		return nil
	}
	return s
}
func coreTime(m map[string]json.RawMessage, k string) (time.Time, bool) {
	s := str(m, k)
	t, e := time.Parse(time.RFC3339Nano, s)
	return t.UTC(), e == nil && strings.HasSuffix(s, "Z")
}
func coreUsage(m map[string]json.RawMessage) CoreRecord {
	out := CoreRecord{}
	for raw, key := range map[string]string{"input": "input", "output": "output", "cacheRead": "cache_read", "cacheWrite": "cache_write", "cacheWrite1h": "cache_write_1h", "reasoning": "reasoning", "total": "total", "providerInput": "provider_input"} {
		out[key] = coreNumber(m[raw], true)
	}
	for raw, key := range map[string]string{"inputCountConvention": "input_count_convention", "providerInputCountConvention": "provider_input_count_convention"} {
		out[key] = coreEnum(m, raw, "includes_cache|excludes_cache|unknown")
	}
	out["raw_coverage"] = coreEnum(m, "rawCoverage", "complete|partial|unavailable")
	out["total_source"] = coreEnum(m, "totalSource", "provider|unknown")
	if g := obj(m["gatewayCounts"]); g != nil {
		out["gateway_counts"] = coreUsage(g)
	} else {
		out["gateway_counts"] = nil
	}
	var reports []json.RawMessage
	jsonUnmarshal(m["rawReports"], &reports)
	safe := []CoreRecord{}
	if len(reports) > 64 {
		reports = reports[:64]
	}
	for _, r := range reports {
		safe = append(safe, coreRawUsage(obj(r), 0))
	}
	out["raw_reports"] = safe
	var sources []string
	jsonUnmarshal(m["rawReportSources"], &sources)
	allow := []string{}
	for i, s := range sources {
		if i >= 64 {
			break
		}
		if s == "direct_provider" || s == "gateway_preserved_provider" || s == "gateway_provider_cache_split" {
			allow = append(allow, s)
		}
	}
	out["raw_report_sources"] = allow
	return out
}
func coreRawUsage(m map[string]json.RawMessage, depth int) CoreRecord {
	out := CoreRecord{}
	if depth > 2 {
		return out
	}
	for _, k := range strings.Fields("prompt_tokens completion_tokens total_tokens input_tokens output_tokens cached_tokens cache_write_tokens prompt_cache_hit_tokens prompt_cache_miss_tokens reasoning_tokens cache_read_input_tokens cache_creation_input_tokens ephemeral_5m_input_tokens ephemeral_1h_input_tokens audio_tokens accepted_prediction_tokens rejected_prediction_tokens text_tokens image_tokens") {
		if n := coreNumber(m[k], true); n != nil {
			out[k] = n
		}
	}
	for _, k := range strings.Fields("prompt_tokens_details completion_tokens_details input_tokens_details output_tokens_details cache_creation") {
		if n := obj(m[k]); n != nil {
			out[k] = coreRawUsage(n, depth+1)
		}
	}
	return out
}

const corePurposes = "assistant|compaction|branch_summary|bug_report_summary|cache_warm|auxiliary|recap|session_name|unspecified|unknown"

func decodeCore(b []byte) (CoreRecord, string) {
	m := obj(b)
	if m == nil {
		return nil, "core_invalid_record"
	}
	if field(m, "schemaVersion") == nil || *field(m, "schemaVersion") != 1 {
		return nil, "core_unsupported_schema"
	}
	kind := str(m, "recordKind")
	if kind != "api_attempt" && kind != "coverage_gap" {
		return nil, "core_invalid_record"
	}
	x := CoreRecord{"source_format": "pi_core_performance_v1", "disposition": "nonadditive_evidence", "process_run_key": coreID(m, "processRunId"), "operation_key": coreID(m, "operationId"), "logical_request_key": coreID(m, "logicalRequestId"), "purpose": coreEnum(m, "purpose", corePurposes), "api": coreEnum(m, "api", "openai-completions|openai-responses|azure-openai-responses|pi-messages|openai-codex-responses|bedrock-converse-stream|google-generative-ai|google-vertex|anthropic-messages|mistral-conversations|openrouter-images|llama-cpp-classify|typesafe-system-one|cloudflare-workers-ai-system-one|deferred_operation|custom_or_auxiliary"), "sdk_core_join": "unavailable"}
	if s := coreID(m, "sessionId"); s != "" {
		x["session_key"] = SessionKey(s)
	} else {
		x["session_key"] = nil
	}
	if x["process_run_key"] == "" {
		return nil, "core_invalid_identity"
	}
	if kind == "coverage_gap" {
		t, ok := coreTime(m, "observedAtUtc")
		if !ok {
			return nil, "core_invalid_time"
		}
		x["time"] = t
		x["grain"] = "transport_coverage_gap"
		x["reason"] = coreEnum(m, "reason", "route_not_instrumented|operation_not_instrumented")
		x["validation_codes"] = coreValidation(m)
		return x, ""
	}
	x["request_key"] = coreID(m, "attemptId")
	if x["request_key"] == "" {
		return nil, "core_invalid_identity"
	}
	x["previous_attempt_key"] = coreID(m, "previousAttemptId")
	x["attempt_ordinal"] = coreNumber(m["attemptOrdinal"], true)
	attempt := coreEnum(m, "attemptKind", "generation|connection")
	if attempt == nil {
		return nil, "core_invalid_kind"
	}
	x["grain"] = "transport_" + attempt.(string)
	if attempt == "generation" {
		x["grain"] = "transport_generation_attempt"
	}
	for raw, key := range map[string]string{"provider": "requested_provider", "selectedModel": "selected_model", "requestedModel": "requested_model", "returnedModel": "returned_model"} {
		x[key] = coreName(m, raw)
	}
	for _, e := range []struct{ raw, key, values string }{{"transport", "transport", "http|websocket"}, {"streamProtocol", "stream_protocol", "sse|ndjson|websocket_events|unknown"}, {"transportTransition", "transport_transition", "pre_start_sse_fallback|session_sse_fallback"}, {"outcome", "outcome", "success|error|aborted|unknown"}, {"failureStage", "failure_stage", "transport|http_status|generation|superseded|connection|send"}, {"errorCategory", "error_category", "transport_error|http_error|generation_error|abort|internal_cancellation"}, {"retryCause", "retry_cause", "previous_attempt_failed"}, {"reasoningContentKind", "reasoning_content_kind", "full|summary|mixed|unknown"}} {
		x[e.key] = coreEnum(m, e.raw, e.values)
	}
	x["http_status"] = nil
	if n := coreNumber(m["httpStatus"], true); n != nil && n.(float64) >= 100 && n.(float64) <= 599 {
		x["http_status"] = n
	}
	host := str(m, "actualApiHostname")
	x["endpoint_category"] = "unknown"
	x["hostname_key"] = nil
	if host != "" {
		x["endpoint_category"] = "custom_or_unknown"
		x["hostname_key"] = ProtectedIdentity(host)
		for _, h := range []string{"api.deepseek.com", "openrouter.ai", "api.openai.com"} {
			if host == h {
				x["endpoint_category"] = "known_public"
				x["hostname"] = h
			}
		}
	}
	if w := obj(m["websocket"]); w != nil {
		x["websocket"] = CoreRecord{"connection_key": coreID(w, "connectionId"), "reused": coreBool(w["reused"]), "send_accepted": coreBool(w["sendAccepted"])}
	}
	tm := obj(m["timing"])
	t, ok := coreTime(tm, "startedAtUtc")
	if !ok {
		return nil, "core_invalid_time"
	}
	x["time"] = t
	timing := CoreRecord{"started_at_utc": t, "started_at_monotonic_ms": coreNumber(tm["startedAtMonotonicMs"], false)}
	for raw, key := range map[string]string{"firstContentOffsetMs": "first_content_offset_ms", "lastContentOffsetMs": "last_content_offset_ms", "firstReasoningOffsetMs": "first_reasoning_offset_ms", "firstVisibleTextOffsetMs": "first_visible_text_offset_ms", "headersOffsetMs": "headers_offset_ms", "providerTerminalOffsetMs": "provider_terminal_offset_ms", "completedOffsetMs": "completed_offset_ms", "observationClosedOffsetMs": "observation_closed_offset_ms"} {
		timing[key] = coreNumber(tm[raw], false)
	}
	timing["completion_boundary"] = coreEnum(tm, "completionBoundary", "adapter_terminal|http_error_headers|transport_rejection|connection_open|connection_rejection|send_rejection|unknown")
	timing["observation_point"] = coreEnum(tm, "observationPoint", "adapter_parsed_event|socket_lifecycle")
	x["timing"] = timing
	settings := CoreRecord{}
	sm := obj(m["effectiveSettings"])
	for _, s := range []struct{ raw, key, values string }{{"reasoningMode", "reasoning_mode", "enabled|disabled|adaptive|auto|on|off"}, {"reasoningEffort", "reasoning_effort", "none|off|minimal|low|medium|high|xhigh|max"}, {"reasoningDisplay", "reasoning_display", "auto|concise|detailed|none|summarized|omitted|off|on"}, {"reasoningBudgetTokens", "reasoning_budget_tokens", "number"}, {"outputLimitTokens", "output_limit_tokens", "number"}, {"streaming", "streaming", "bool"}, {"temperature", "temperature", "temperature"}, {"serviceTier", "service_tier", "auto|default|flex|priority|scale"}, {"textVerbosity", "text_verbosity", "low|medium|high"}, {"toolChoice", "tool_choice", "auto|none|required"}, {"parallelToolCalls", "parallel_tool_calls", "bool"}} {
		var v any
		switch s.values {
		case "number":
			v = coreNumber(sm[s.raw], true)
		case "temperature":
			v = coreNumber(sm[s.raw], false)
			if v != nil && v.(float64) > 2 {
				v = nil
			}
		case "bool":
			v = coreBool(sm[s.raw])
		default:
			v = coreEnum(sm, s.raw, s.values)
		}
		if (s.raw == "temperature" || s.raw == "serviceTier" || s.raw == "textVerbosity" || s.raw == "toolChoice" || s.raw == "parallelToolCalls") && str(m, "api") != "openai-codex-responses" {
			v = nil
		}
		status := "known_serialized"
		if v == nil {
			status = "producer_not_recorded"
			if raw, exists := sm[s.raw]; exists && strings.TrimSpace(string(raw)) != "null" {
				status = "invalid"
			}
		}
		settings[s.key] = CoreRecord{"value": v, "availability": status, "provenance": "serialized_payload"}
	}
	x["effective_settings"] = settings
	x["usage"] = coreUsage(obj(m["usage"]))
	x["provider_metrics"] = CoreRecord{}
	c := obj(m["coverage"])
	limitations := []string{}
	var rawLimitations []string
	jsonUnmarshal(c["limitations"], &rawLimitations)
	vocabulary := "redirects_and_hidden_proxy_replays_not_observed injected_fetch_internal_routing_not_observed effective_settings_common_serialized_fields_only parsed_events_after_sse_buffering parsed_events_after_sdk_buffering agent_retry_correlation_requires_explicit_identity ordinal_history_bounded_to_1024_logical_requests same_length_final_content_replacements_not_detected provider_metrics_not_observed unfinished_attempt_recovery_not_implemented gateway_upstream_attempts_not_observed gateway_content_is_normalized content_snapshot_history_truncated http_error_body_not_observed overlapping_successful_fetches_not_correlated connection_is_not_generation websocket_send_acceptance_is_not_provider_receipt parsed_events_after_socket_queueing"
	for i, code := range rawLimitations {
		if i >= 64 {
			break
		}
		for _, allowed := range strings.Fields(vocabulary) {
			if code == allowed {
				limitations = append(limitations, code)
				break
			}
		}
	}
	x["coverage"] = CoreRecord{"attempts": coreEnum(c, "attempts", "transport_invocations"), "correlation": coreEnum(c, "correlation", "complete|partial|missing_session"), "limitations": limitations}
	x["validation_codes"] = coreValidation(m)
	return x, ""
}

func canonicalDarwinSystemRoot(path string) string {
	if runtime.GOOS != "darwin" {
		return path
	}
	for _, root := range []string{"/var", "/tmp", "/etc"} {
		if path == root {
			return "/private" + root
		}
		if strings.HasPrefix(path, root+"/") {
			return "/private" + path
		}
	}
	return path
}

// No configured directory is enabled or created by collection. Every path component
// must be nonsymlink; the terminal directory and files must be private and owned.
func corePrivate(path string, dir bool) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	path = canonicalDarwinSystemRoot(path)
	for p := path; ; p = filepath.Dir(p) {
		st, e := os.Lstat(p)
		if e != nil || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if p == path {
			if st.IsDir() != dir || (!dir && !st.Mode().IsRegular()) || st.Mode().Perm()&0077 != 0 {
				return false
			}
			if s, ok := st.Sys().(*syscall.Stat_t); !ok || int(s.Uid) != os.Geteuid() {
				return false
			}
		}
		if p == "/" {
			break
		}
	}
	return true
}
func DiscoverCore(o Options) []CoreSource {
	rows, _ := discoverCore(o)
	return rows
}

// Keep paths out of public source metadata, including discovery diagnostics.
func discoverCore(o Options) ([]CoreSource, map[string]string) {
	rows := []CoreSource{}
	paths := map[string]string{}
	var dirs []coreDirectory
	for _, d := range o.PerformanceDirs {
		dirs = append(dirs, coreDirectory{path: d})
	}
	if len(dirs) == 0 {
		var bounded bool
		dirs, bounded = piCoreDirectories(o)
		if bounded {
			rows = append(rows, CoreSource{hashKey("pi_work_control_discovery"), "pi_core_performance_v1", "discovery_bound", "unknown", "unknown"})
		}
	}
	for _, dir := range dirs {
		d := dir.path
		key := hashKey(d)
		if _, ok := paths[key]; ok {
			continue
		}
		paths[key] = d
		s := CoreSource{key, "pi_core_performance_v1", "available", "unknown", "unknown"}
		if dir.repo != "" {
			s.Repo = dir.repo
			s.Attribution = "recognized_home_scope"
		} else if o.PerformanceRepo != "" && coreLabel.MatchString(o.PerformanceRepo) {
			s.Repo = o.PerformanceRepo
			s.Attribution = "caller_assigned_scope"
		} else {
			for _, h := range o.Homes {
				rel, e := filepath.Rel(h.Path, d)
				if e == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
					s.Repo = h.Repo
					s.Attribution = "recognized_home_scope"
					break
				}
			}
		}
		if o.PerformanceRepo != "" && !coreLabel.MatchString(o.PerformanceRepo) {
			s.Status = "invalid_scope"
		} else if !corePrivate(d, true) {
			s.Status = "source_failure"
		} else if f, e := coreOpen(d); e != nil {
			s.Status = "source_failure"
		} else {
			entries, e := f.ReadDir(4097)
			f.Close()
			if e != nil && e != io.EOF {
				s.Status = "source_failure"
			} else if len(entries) > 4096 {
				s.Status = "discovery_bound"
			} else {
				found := false
				for _, entry := range entries {
					if coreFilename.MatchString(entry.Name()) {
						found = true
						break
					}
				}
				if !found {
					s.Status = "empty_source"
				}
			}
		}
		if o.Repo != "" && s.Repo != o.Repo && filepath.Base(s.Repo) != o.Repo {
			s.Status = "excluded_repo_scope"
		}
		rows = append(rows, s)
	}
	return rows, paths
}

type coreCache struct {
	Version int
	Stamp   string
	Records []CoreRecord
	Codes   []string
}

func readCoreFile(path string, o Options, stats *Collection, budget int64) (coreCache, string) {
	c := coreCache{Version: 2, Records: []CoreRecord{}}
	if !corePrivate(path, false) {
		return c, "core_source_failure"
	}
	st, e := os.Lstat(path)
	if e != nil || st.Size() > 8<<20 {
		return c, "core_file_bound"
	}
	if budget > 8<<20 {
		budget = 8 << 20
	}
	if st.Size() > budget {
		return c, "core_byte_bound"
	}
	c.Stamp = fingerprint(st)
	f, e := coreOpen(path)
	if e != nil {
		return c, "core_source_failure"
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(st, opened) {
		return c, "core_source_changed"
	}
	cp := filepath.Join(o.CacheDir, hashKey(path)+"-core.json")
	if o.CacheDir != "" && !o.Revalidate {
		if b, cacheSt, e := readBoundedWithStat(cp, 16<<20); e == nil {
			var old coreCache
			if jsonUnmarshal(b, &old) == nil && old.Version == c.Version && old.Stamp == c.Stamp {
				after, e := os.Lstat(path)
				if e == nil && fingerprint(after) == c.Stamp {
					stats.Reused++
					stats.CacheBytesRead += int64(len(b))
					touchCacheIfStale(cp, cacheSt, time.Now())
					return old, ""
				}
				return c, "core_source_changed"
			}
		}
	}
	stats.Parsed++
	c, code := readCoreStream(f, c, stats, budget)
	if code != "" {
		return c, code
	}
	after, e := os.Lstat(path)
	if e != nil || fingerprint(after) != c.Stamp {
		return coreCache{}, "core_source_changed"
	}
	if o.CacheDir != "" {
		writeCache(cp, c)
	}
	return c, ""
}

type coreCountingReader struct {
	reader io.Reader
	stats  *Collection
}

func (r *coreCountingReader) Read(p []byte) (int, error) {
	n, e := r.reader.Read(p)
	r.stats.BytesRead += int64(n)
	return n, e
}
func readCoreStream(reader io.Reader, c coreCache, stats *Collection, budget int64) (coreCache, string) {
	limited := &io.LimitedReader{R: reader, N: budget}
	counted := &coreCountingReader{reader: limited, stats: stats}
	rd := bufio.NewReaderSize(counted, 256<<10)
	for {
		line, e := rd.ReadSlice('\n')
		if e == io.EOF {
			if limited.N == 0 {
				return c, "core_file_bound"
			}
			if len(line) > 0 {
				c.Codes = append(c.Codes, "core_partial_tail")
			}
			break
		}
		if e != nil {
			return c, "core_line_bound"
		}
		if len(line) > 256<<10 {
			return c, "core_line_bound"
		}
		if len(c.Records)+len(c.Codes) >= 20000 {
			return c, "core_record_bound"
		}
		x, code := decodeCore(line)
		if code != "" {
			c.Codes = append(c.Codes, code)
		} else {
			c.Records = append(c.Records, x)
		}
	}
	return c, ""
}
func scanCore(r *Result, o Options, warn func(string, string)) {
	sources, paths := discoverCore(o)
	r.CoreEvidence = CoreEvidence{Attempts: []CoreRecord{}, Gaps: []CoreRecord{}, Sources: sources, Join: "unavailable"}
	seen := map[string]int{}
	conflict := map[string]bool{}
	intersects := map[string]time.Time{}
	files := 0
	var sourceBytes int64
	records := 0
	limit := 4096
	if o.MaxFiles > 0 && o.MaxFiles < limit {
		limit = o.MaxFiles
	}
sourcesLoop:
	for i, s := range r.CoreEvidence.Sources {
		if s.Status != "available" {
			warn("core_"+s.Status, s.Key)
			continue
		}
		d := paths[s.Key]
		f, e := coreOpen(d)
		if e != nil {
			warn("core_source_failure", s.Key)
			r.CoreEvidence.Sources[i].Status = "source_failure"
			continue
		}
		entries, e := f.ReadDir(4097)
		f.Close()
		if e != nil && e != io.EOF {
			warn("core_source_failure", s.Key)
			continue
		}
		if len(entries) > 4096 {
			warn("core_discovery_bound", s.Key)
			entries = entries[:4096]
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !coreFilename.MatchString(entry.Name()) {
				continue
			}
			files++
			if files > limit {
				warn("core_file_bound", s.Key)
				break
			}
			path := filepath.Join(d, entry.Name())
			if st, e := os.Lstat(path); e == nil {
				if sourceBytes+st.Size() > 64<<20 {
					warn("core_byte_bound", s.Key)
					break sourcesLoop
				}
			}
			before := r.Collection.BytesRead
			remaining := (64 << 20) - sourceBytes
			c, code := readCoreFile(path, o, &r.Collection, remaining)
			consumed := r.Collection.BytesRead - before
			if consumed == 0 {
				if st, e := os.Lstat(path); e == nil {
					consumed = st.Size()
				}
			}
			sourceBytes += consumed
			if code == "core_file_bound" && remaining < 8<<20 {
				code = "core_byte_bound"
			}
			if code != "" {
				warn(code, s.Key)
				continue
			}
			for _, code := range c.Codes {
				warn(code, s.Key)
			}
			for _, x := range c.Records {
				records++
				if records > 20000 {
					warn("core_record_bound", s.Key)
					break sourcesLoop
				}
				var codes []string
				switch v := x["validation_codes"].(type) {
				case []string:
					codes = v
				case []any:
					for _, code := range v {
						if s, ok := code.(string); ok {
							codes = append(codes, s)
						}
					}
				}
				for _, code := range codes {
					warn(code, s.Key)
				}
				x["repo"] = s.Repo
				x["repo_attribution"] = s.Attribution
				x["source_key"] = s.Key
				// Cache decoding yields string times; normalize before window checks.
				var t time.Time
				switch v := x["time"].(type) {
				case time.Time:
					t = v
				case string:
					t = stamp(v)
				}
				x["time"] = t
				inWindow := (o.Since.IsZero() || !t.Before(o.Since)) && (o.AsOf.IsZero() || !t.After(o.AsOf))
				if x["grain"] == "transport_coverage_gap" {
					if !inWindow {
						continue
					}
					r.CoreEvidence.Gaps = append(r.CoreEvidence.Gaps, x)
					continue
				}
				key := x["process_run_key"].(string) + "/" + x["request_key"].(string)
				if inWindow {
					intersects[key] = t
				}
				if n, ok := seen[key]; ok {
					old := r.CoreEvidence.Attempts[n]
					a := cloneCore(old)
					b := cloneCore(x)
					delete(a, "source_key")
					delete(b, "source_key")
					ab, _ := jsonMarshal(a)
					bb, _ := jsonMarshal(b)
					if !bytes.Equal(ab, bb) {
						conflict[key] = true
						warn("core_conflicting_attempt", s.Key)
					}
					continue
				}
				seen[key] = len(r.CoreEvidence.Attempts)
				r.CoreEvidence.Attempts = append(r.CoreEvidence.Attempts, x)
			}
		}
	}
	for k := range conflict {
		x := r.CoreEvidence.Attempts[seen[k]] // Do not choose settings/timing from a conflicting snapshot.
		r.CoreEvidence.Attempts[seen[k]] = CoreRecord{"request_key": x["request_key"], "process_run_key": x["process_run_key"], "grain": x["grain"], "time": intersects[k], "disposition": "excluded_conflict", "source_format": "pi_core_performance_v1"}
	}
	filtered := []CoreRecord{}
	for key, n := range seen {
		if _, ok := intersects[key]; ok {
			filtered = append(filtered, r.CoreEvidence.Attempts[n])
		}
	}
	r.CoreEvidence.Attempts = filtered
	sort.Slice(r.CoreEvidence.Attempts, func(i, j int) bool {
		return coreSortKey(r.CoreEvidence.Attempts[i]) < coreSortKey(r.CoreEvidence.Attempts[j])
	})
	sort.Slice(r.CoreEvidence.Gaps, func(i, j int) bool { return coreSortKey(r.CoreEvidence.Gaps[i]) < coreSortKey(r.CoreEvidence.Gaps[j]) })
	for _, x := range r.CoreEvidence.Attempts {
		if x["disposition"] == "excluded_conflict" {
			r.CoreEvidence.ConflictedAttempts++
			continue
		}
		if x["grain"] == "transport_connection" {
			r.CoreEvidence.ConnectionAttempts++
		} else {
			r.CoreEvidence.GenerationAttempts++
		}
	}
	r.CoreEvidence.MatchedAttempts = len(r.CoreEvidence.Attempts)
	r.CoreEvidence.MatchedGaps = len(r.CoreEvidence.Gaps)
	if len(sources) > 0 {
		r.Evidence.Transport = "standalone_core_terminal_evidence; completeness_unattested; exact_sdk_join_unavailable"
	}
}
func cloneCore(x CoreRecord) CoreRecord {
	out := CoreRecord{}
	for k, v := range x {
		out[k] = v
	}
	return out
}
func coreSortKey(x CoreRecord) string {
	b, _ := jsonMarshal(x)
	return x["time"].(time.Time).Format(time.RFC3339Nano) + string(b)
}
func (c CoreEvidence) Capped(limit int) CoreEvidence {
	if limit > 0 && len(c.Attempts) > limit {
		c.Attempts = c.Attempts[len(c.Attempts)-limit:]
		c.Limited = true
	}
	if limit > 0 && len(c.Gaps) > limit {
		c.Gaps = c.Gaps[len(c.Gaps)-limit:]
		c.GapLimited = true
	}
	return c
}

func coreOpen(path string) (*os.File, error) {
	return coreOpenFlags(path, 0)
}

func coreOpenFlags(path string, terminalFlags int) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, syscall.EINVAL
	}
	path = canonicalDarwinSystemRoot(path)
	fd, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		} else {
			flags |= terminalFlags
		}
		next, err := unix.Openat(fd, part, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), "core_source"), nil
}

// Invalid numeric capture cannot become known zero. Keep the view, project null,
// and surface a bounded diagnostic on both cold and cached paths.
func coreValidation(m map[string]json.RawMessage) []string {
	codes := []string{}
	invalid := false
	check := func(raw json.RawMessage, integral bool) {
		if len(raw) > 0 && strings.TrimSpace(string(raw)) != "null" && coreNumber(raw, integral) == nil {
			invalid = true
		}
	}
	check(m["attemptOrdinal"], true)
	for k, v := range obj(m["timing"]) {
		if strings.HasSuffix(k, "Ms") {
			check(v, false)
		}
	}
	u := obj(m["usage"])
	for _, k := range strings.Fields("input output cacheRead cacheWrite cacheWrite1h reasoning total providerInput") {
		check(u[k], true)
	}
	for _, k := range strings.Fields("input output cacheRead cacheWrite reasoning total") {
		check(obj(u["gatewayCounts"])[k], true)
	}
	if invalid {
		codes = append(codes, "core_invalid_numeric_fields")
	}
	if coreEnum(m, "purpose", corePurposes) == nil {
		codes = append(codes, "core_unknown_purpose")
	}
	if coreEnum(m, "api", "openai-completions|openai-responses|azure-openai-responses|pi-messages|openai-codex-responses|bedrock-converse-stream|google-generative-ai|google-vertex|anthropic-messages|mistral-conversations|openrouter-images|llama-cpp-classify|typesafe-system-one|cloudflare-workers-ai-system-one|deferred_operation|custom_or_auxiliary") == nil {
		codes = append(codes, "core_unknown_api")
	}
	return codes
}
