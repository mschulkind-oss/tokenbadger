package local

// S1 file worker pool. Discovery stays serial; workflow journal chains stay
// serial within each file. Session files are parsed concurrently into
// per-file outcomes, then merged in sorted path order through the existing
// serial add() dedup state — so Duplicates/Conflicts never move with worker
// count (see TestDeterministicWorkerMerge).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

type sessionTask struct {
	home   Home
	agent  string
	rel    string
	path   string
	source string
}

type sessionWarn struct {
	code   string
	source string
}

type sessionOutcome struct {
	pending        []Observation
	rejected       int
	warns          []sessionWarn
	bytesRead      int64
	cacheBytesRead int64
	reused         int
	parsed         int
	read           bool
	partial        bool
	// stamp fingerprints the file at open; newFilePartial carries it
	// so a later skip step can tell whether a cached partial is fresh.
	stamp string
}

// scanWorkers resolves the file pool size. Workers <= 0 means automatic
// (GOMAXPROCS capped at 8); 1 forces the legacy serial order.
func scanWorkers(o Options) int {
	if o.Workers > 0 {
		return min(o.Workers, 32)
	}
	if n := runtime.NumCPU(); n >= 1 {
		return min(n, 8)
	}
	return 1
}

func runSessionTasks(o Options, tasks []sessionTask) []sessionOutcome {
	outs := make([]sessionOutcome, len(tasks))
	workers := scanWorkers(o)
	if workers < 1 {
		workers = 1
	}
	if workers > len(tasks) {
		workers = len(tasks)
	}
	if workers <= 1 {
		for i, t := range tasks {
			outs[i] = runSessionFile(o, t)
		}
		return outs
	}
	next := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				outs[i] = runSessionFile(o, tasks[i])
			}
		}()
	}
	for i := range tasks {
		next <- i
	}
	close(next)
	wg.Wait()
	return outs
}

// runSessionFile parses one session file with worker-local state only. It
// records candidate observations and diagnostics in line order; the caller
// replays them in sorted path order through add(). Cache temp+rename stays
// per-path exclusive, so concurrent files never share mutable state.
func runSessionFile(o Options, t sessionTask) sessionOutcome {
	var out sessionOutcome
	src := t.home.Label + "/" + t.agent
	rec := func(code, source string) { out.warns = append(out.warns, sessionWarn{code, source}) }
	rej := func(code string) { out.rejected++; rec(code, src) }
	emit := func(x Observation) { out.pending = append(out.pending, x) }
	f, e := os.Open(t.path)
	if e != nil {
		rec("source_failure", src)
		return out
	}
	st0, _ := f.Stat()
	if st0 == nil || !st0.Mode().IsRegular() || st0.Size() > 256<<20 {
		rec("file_bound", src)
		f.Close()
		return out
	}
	out.read = true
	out.stamp = fingerprint(st0)
	session := ""
	model := "unknown"
	provider := "unknown"
	piModel, piProvider := "", ""
	artifactSession := ""
	if t.agent == "pi" {
		relSlash := filepath.ToSlash(t.rel)
		if base := filepath.Base(t.path); strings.HasSuffix(base, "_transcript.jsonl") &&
			(strings.Contains(relSlash, "subagent-artifacts/") || strings.Contains(relSlash, "subagents/artifacts/")) {
			prefix := strings.TrimSuffix(base, "_transcript.jsonl")
			prefix = strings.TrimSuffix(prefix, "_worker")
			artifactSession = ProtectedIdentity(prefix)
		}
	}
	rollout := ProtectedIdentity(strings.TrimSuffix(filepath.Base(t.path), ".jsonl"))
	if t.agent == "copilot" {
		session = ProtectedIdentity(strings.Split(t.rel, string(filepath.Separator))[0])
	}
	// Copilot stores that never wrote a shutdown with modelMetrics still carry
	// per-message output tokens and compaction usage. They are emitted only
	// when the file has no shutdown metrics, so a shutdown aggregate is never
	// added to its own constituents.
	type copilotMsgAccum struct {
		out    int64
		lastAt time.Time
	}
	copilotMsgByModel := map[string]copilotMsgAccum{}
	var copilotSawShutdown bool
	var copilotCompactions []struct {
		model                    string
		at                       time.Time
		input, output, cacheRead *int64
	}
	// t.source is replayed at merge time: add() uses it for SourceKind,
	// identity-conflict keys, and tie-breaking, all in sorted path order.
	var tree *thinkingTree
	consume := func(proj map[string]json.RawMessage, _ json.RawMessage) {
		if proj == nil {
			rej("parse_failure")
			return
		}
		m := proj
		typ := str(m, "type")
		if t.agent == "pi" && str(m, "recordType") != "" {
			version := field(m, "version")
			if version == nil || *version != 1 {
				rej("unsupported_format")
				return
			}
			if str(m, "recordType") == "truncated" {
				rec("partial_file", t.home.Label+"/pi")
				return
			}
			if str(m, "recordType") == "message" {
				typ = "message"
			} else {
				return
			}
		}
		p := obj(m["payload"])
		var x Observation
		ok := false
		switch t.agent {
		case "claude", "claude-projects":
			if typ != "assistant" {
				return
			}
			msg := obj(m["message"])
			u := obj(msg["usage"])
			if len(u) == 0 {
				rej("unsupported_format")
				return
			}
			x = Observation{Agent: "claude", ID: str(msg, "id"), IsUpstreamGenID: strings.HasPrefix(str(msg, "id"), "gen_") || string(msg["isUpstreamGenId"]) == "true", Time: stamp(str(m, "timestamp")), Model: label(str(msg, "model")), Provider: "unknown"}
			x.Tokens = Tokens{Input: observed(field(u, "input_tokens")), Output: observed(field(u, "output_tokens")), CacheRead: observed(field(u, "cache_read_input_tokens")), CacheWrite: observed(field(u, "cache_creation_input_tokens")), Reasoning: observed(nil)}
			// A zero from a bridged marketplace model is not proof of zero usage.
			if strings.Contains(x.Model, "[1m]") || strings.HasPrefix(x.Model, "glm-") {
				if x.Tokens.Input.Value != nil && *x.Tokens.Input.Value == 0 {
					x.Tokens.Input = observed(nil)
				}
				if x.Tokens.CacheRead.Value != nil && *x.Tokens.CacheRead.Value == 0 {
					x.Tokens.CacheRead = observed(nil)
				}
				if x.Tokens.CacheWrite.Value != nil && *x.Tokens.CacheWrite.Value == 0 {
					x.Tokens.CacheWrite = observed(nil)
				}
			}
			x.Tokens.Total = total(x.Tokens.Input, x.Tokens.Output, x.Tokens.CacheRead, x.Tokens.CacheWrite)
			x.ActualUSD, x.ActualUSDSource = extractActualUSD(u)
			ok = true
		case "pi":
			if typ == "session" {
				session = str(m, "id")
				if len(m["parentSession"]) > 0 || len(m["parentSessionId"]) > 0 || len(m["parentSessionFile"]) > 0 {
					rec("fork_ancestry_unresolved", t.home.Label+"/pi")
				}
				return
			}
			if typ == "model_change" {
				if s := strings.TrimSpace(str(m, "modelId")); s != "" {
					piModel, piProvider = str(m, "modelId"), str(m, "provider")
				}
				return
			}
			rowKind := ""
			var u map[string]json.RawMessage
			var msg map[string]json.RawMessage
			switch typ {
			case "message":
				msg = obj(m["message"])
				if str(msg, "role") != "assistant" {
					return
				}
				u = obj(msg["usage"])
				if len(u) == 0 {
					rej("unsupported_format")
					return
				}
			case "compaction":
				if len(obj(m["usage"])) == 0 {
					return
				}
				u = obj(m["usage"])
				rowKind = "compaction"
			case "usage":
				if str(m, "kind") != "compaction_failed" {
					return
				}
				if len(obj(m["usage"])) == 0 {
					return
				}
				u = obj(m["usage"])
				rowKind = "compaction_failed"
			default:
				return
			}
			id := ""
			rowModel, rowProvider := str(m, "model"), str(m, "provider")
			if typ == "message" {
				id = str(msg, "responseId")
				rowModel, rowProvider = str(msg, "model"), str(msg, "provider")
				if s := strings.TrimSpace(rowModel); s != "" {
					piModel, piProvider = rowModel, rowProvider
				}
			} else {
				if s := strings.TrimSpace(rowModel); s != "" {
					piModel = rowModel
					if strings.TrimSpace(rowProvider) != "" {
						piProvider = rowProvider
					} else {
						piProvider = ""
					}
				} else if piModel != "" {
					rowModel = piModel
					if strings.TrimSpace(rowProvider) == "" {
						rowProvider = piProvider
					}
				}
			}
			rowSession := session
			if rowSession == "" && typ != "message" {
				rowSession = artifactSession
			}
			if id == "" {
				if rowSession == "" || str(m, "id") == "" {
					rej("missing_identity")
					return
				}
				id = rowSession + "/" + str(m, "id")
			}
			if rowSession == "" {
				rowSession = session
			}
			isGen := typ == "message" && (strings.HasPrefix(id, "gen_") || string(msg["isUpstreamGenId"]) == "true")
			x = Observation{Agent: "pi", ID: id, IsUpstreamGenID: isGen, Session: rowSession, Kind: rowKind, Time: stamp(str(m, "timestamp")), Model: label(rowModel), Provider: label(rowProvider)}
			if typ == "message" {
				x.Performance = parsePerformance(msg["tokRate"])
				x.TokStats = parseTokStats(msg["tokStats"], msg, m)
				x.RequestedSettings, x.MessageRequestedThinkingLevel = tree.settings(m)
			}
			x.Tokens = Tokens{Input: observed(field(u, "input")), Output: observed(field(u, "output")), CacheRead: observed(field(u, "cacheRead")), CacheWrite: observed(field(u, "cacheWrite")), Reasoning: observed(field(u, "reasoning"))}
			x.Tokens.Total = total(x.Tokens.Input, x.Tokens.Output, x.Tokens.CacheRead, x.Tokens.CacheWrite)
			x.ActualUSD, x.ActualUSDSource = extractActualUSD(u)
			ok = true
		case "codex":
			if typ == "turn_context" {
				model = label(str(p, "model"))
				return
			}
			if typ == "session_meta" {
				provider = label(str(p, "model_provider"))
				return
			}
			if typ == "event_msg" && str(p, "type") == "token_count" {
				rec("unsupported_format", t.home.Label+"/codex")
			}
			if typ != "token_usage_record" {
				return
			}
			u := obj(p["usage"])
			if len(u) == 0 {
				rej("unsupported_format")
				return
			}
			x = Observation{Agent: "codex", ID: rollout + "/" + ProtectedIdentity(str(p, "response_id")), Time: stamp(str(m, "timestamp")), Model: model, Provider: provider}
			if str(p, "response_id") == "" {
				x.ID = ""
			}
			x.Tokens = Tokens{Input: observed(field(u, "input_tokens")), Output: observed(field(u, "output_tokens")), CacheRead: observed(field(u, "cached_input_tokens")), CacheWrite: observed(field(u, "cache_write_input_tokens")), Reasoning: observed(field(u, "reasoning_output_tokens"))}
			x.Tokens.Total = total(x.Tokens.Input, x.Tokens.Output)
			x.ActualUSD, x.ActualUSDSource = extractActualUSD(u)
			ok = true
		case "copilot":
			if typ == "session.start" {
				d := obj(m["data"])
				if s := str(d, "selectedModel"); s != "" {
					model = s
				}
				if s := str(obj(d["context"]), "model"); s != "" {
					model = s
				}
				return
			}
			if typ == "session.model_change" {
				if s := str(obj(m["data"]), "newModel"); s != "" {
					model = s
				}
				return
			}
			if typ == "assistant.message" {
				if n := field(obj(m["data"]), "outputTokens"); n != nil {
					entry := copilotMsgByModel[model]
					entry.out += *n
					if at := stamp(str(m, "timestamp")); !at.IsZero() && (entry.lastAt.IsZero() || at.After(entry.lastAt)) {
						entry.lastAt = at
					}
					copilotMsgByModel[model] = entry
				}
				return
			}
			if typ == "session.compaction_complete" {
				used := obj(obj(m["data"])["compactionTokensUsed"])
				if len(used) > 0 {
					copilotCompactions = append(copilotCompactions, struct {
						model                    string
						at                       time.Time
						input, output, cacheRead *int64
					}{model, stamp(str(m, "timestamp")), field(used, "input"), field(used, "output"), field(used, "cachedInput")})
				}
				return
			}
			if typ != "session.shutdown" {
				return
			}
			data := obj(m["data"])
			if len(data) == 0 {
				data = m
			}
			tm := stamp(str(m, "timestamp"))
			premium := fieldFloat(data, "totalPremiumRequests")
			if strings.TrimSpace(string(data["modelMetrics"])) == "{}" && premium != nil && *premium == 0 {
				// A shutdown with no model calls and zero premium usage is valid.
				return
			}
			var metrics []struct {
				Key   string `json:"key"`
				Value struct {
					Usage map[string]json.RawMessage `json:"usage"`
				} `json:"value"`
			}
			if err := jsonUnmarshal(data["modelMetrics"], &metrics); err != nil {
				// Current Copilot shutdowns encode modelMetrics as a keyed object;
				// older fixtures and installations may use key/value pairs.
				var keyed map[string]json.RawMessage
				if jsonUnmarshal(data["modelMetrics"], &keyed) != nil {
					rej("unsupported_format")
					return
				}
				for key, raw := range keyed {
					var metric struct {
						Usage map[string]json.RawMessage `json:"usage"`
					}
					if jsonUnmarshal(raw, &metric) != nil || len(metric.Usage) == 0 {
						rej("unsupported_format")
						return
					}
					metrics = append(metrics, struct {
						Key   string `json:"key"`
						Value struct {
							Usage map[string]json.RawMessage `json:"usage"`
						} `json:"value"`
					}{Key: key})
					metrics[len(metrics)-1].Value.Usage = metric.Usage
				}
			}
			if len(metrics) == 0 {
				rej("unsupported_format")
				return
			}
			sort.Slice(metrics, func(i, j int) bool { return metrics[i].Key < metrics[j].Key })
			if len(metrics) > 0 {
				copilotSawShutdown = true
			}
			for i, metric := range metrics {
				segmentPremium := (*float64)(nil)
				if i == 0 {
					segmentPremium = premium
				}
				y := Observation{Agent: "copilot", ID: session + "/" + tm.Format(time.RFC3339Nano) + "/" + metric.Key, Time: tm, Model: label(metric.Key), Provider: "github-copilot", Premium: segmentPremium}
				u := metric.Value.Usage
				y.Tokens = Tokens{Input: observed(field(u, "inputTokens")), Output: observed(field(u, "outputTokens")), CacheRead: observed(field(u, "cacheReadTokens")), CacheWrite: observed(field(u, "cacheWriteTokens")), Reasoning: observed(nil)} // cache read is contained in input for this store.
				y.Tokens.Total = total(y.Tokens.Input, y.Tokens.Output, y.Tokens.CacheWrite)
				if o.Since.IsZero() || !y.Time.Before(o.Since) {
					emit(y)
				}
			}
			return
		case "muse":
			if session == "" {
				session = museSessionFromRel(t.rel)
			}
			emitMuse := func(y Observation) {
				if y.ID == "" || y.Time.IsZero() || y.Tokens.Output.Value == nil {
					rej("missing_identity_or_usage")
					return
				}
				if !o.Since.IsZero() && y.Time.Before(o.Since) {
					return
				}
				emit(y)
			}
			// A retained_frame line wraps the real records as JSON strings in
			// children[].record_json; a plain line is a record itself.
			if kidsRaw, ok := m["children"]; ok && len(kidsRaw) > 0 {
				var kids []json.RawMessage
				if jsonUnmarshal(kidsRaw, &kids) == nil {
					for _, kid := range kids {
						rj := str(obj(kid), "record_json")
						if rj == "" {
							continue
						}
						var inner map[string]json.RawMessage
						if jsonUnmarshal([]byte(rj), &inner) != nil {
							continue
						}
						if y, ok := museObservation(inner, session); ok {
							emitMuse(y)
						}
					}
				}
				return
			}
			if y, ok := museObservation(m, session); ok {
				emitMuse(y)
			}
			return
		}
		if !ok {
			return
		}
		if x.ID == "" || x.Time.IsZero() || x.Tokens.Output.Value == nil {
			rej("missing_identity_or_usage")
			return
		}
		if !o.Since.IsZero() && x.Time.Before(o.Since) {
			return
		}
		emit(x)
	}
	var coll Collection
	collectWarn := func(code string) { rej(code) }
	if t.agent == "pi" {
		var projs []map[string]json.RawMessage
		cachedLines(f, o.CacheDir, o.Revalidate, &coll, func(proj map[string]json.RawMessage, _ json.RawMessage) {
			projs = append(projs, proj)
		}, collectWarn)
		tree = buildThinkingTree(projs)
		for _, pm := range projs {
			consume(pm, nil)
		}
	} else if t.agent == "muse" {
		// Muse records carry the usage inside payload.event and, for
		// retained_frame lines, inside children[].record_json. The shared
		// cache projection drops both, so read the file directly rather
		// than caching a projection that cannot reconstruct the record.
		coll.Parsed++
		if st, e := f.Stat(); e == nil {
			coll.BytesRead += st.Size()
		}
		readLines(f, func(b []byte) {
			m := obj(b)
			if m == nil {
				rej("parse_failure")
				return
			}
			consume(m, b)
		}, collectWarn)
	} else {
		cachedLines(f, o.CacheDir, o.Revalidate, &coll, consume, collectWarn)
	}
	if t.agent == "copilot" && !copilotSawShutdown {
		msgModels := make([]string, 0, len(copilotMsgByModel))
		for m := range copilotMsgByModel {
			msgModels = append(msgModels, m)
		}
		sort.Strings(msgModels)
		for _, m := range msgModels {
			acc := copilotMsgByModel[m]
			if acc.out <= 0 || acc.lastAt.IsZero() {
				continue
			}
			out := acc.out
			id := session + "/message-output"
			if len(msgModels) > 1 {
				id += "/" + label(m)
			}
			y := Observation{Agent: "copilot", ID: id, Time: acc.lastAt, Model: label(m), Provider: "github-copilot"}
			y.Tokens = Tokens{Output: observed(&out), Total: observed(&out)}
			if o.Since.IsZero() || !y.Time.Before(o.Since) {
				emit(y)
			}
		}
		for _, c := range copilotCompactions {
			if c.at.IsZero() || c.output == nil {
				continue
			}
			y := Observation{Agent: "copilot", ID: session + "/compaction/" + c.at.Format(time.RFC3339Nano), Time: c.at, Model: label(c.model), Provider: "github-copilot"}
			// cachedInput is contained in input for this store, so Total is
			// input + output, never input + cached + output.
			y.Tokens = Tokens{Input: observed(c.input), Output: observed(c.output), CacheRead: observed(c.cacheRead), Reasoning: observed(nil)}
			if c.input != nil {
				sum := *c.input + *c.output
				y.Tokens.Total = observed(&sum)
			} else {
				y.Tokens.Total = observed(c.output)
			}
			if o.Since.IsZero() || !y.Time.Before(o.Since) {
				emit(y)
			}
		}
	}
	out.bytesRead = coll.BytesRead
	out.cacheBytesRead = coll.CacheBytesRead
	out.reused = coll.Reused
	out.parsed = coll.Parsed
	st1, _ := os.Stat(t.path)
	if st0 != nil && st1 != nil && fingerprint(st0) != fingerprint(st1) {
		out.partial = true
	}
	f.Close()
	return out
}
