package local

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// WorkflowAgent is cumulative call accounting, never a request or timing sample.
type WorkflowAgent struct {
	CallKey     string    `json:"call_key"`
	Index       int       `json:"agent_index"`
	Timing      string    `json:"request_timing"`
	RecordedUSD *float64  `json:"recorded_usd"`
	Estimated   *bool     `json:"estimated,omitempty"`
	Grain       string    `json:"grain"`
	Repo        string    `json:"repo"`
	Model       string    `json:"model"`
	Provider    string    `json:"provider"`
	Format      string    `json:"source_format"`
	RunKey      string    `json:"run_key"`
	AgentKey    string    `json:"agent_key"`
	SessionKey  string    `json:"session_key,omitempty"`
	Status      string    `json:"status"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at"`
	ObservedAt  time.Time `json:"observed_at"`
	Tokens      Tokens    `json:"tokens"`
	Disposition string    `json:"disposition"`
	Session     string    `json:"-"`
	Call        string    `json:"-"`
}

func hashKey(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:])[:24] }
func readBounded(path string, limit int64) ([]byte, error) {
	b, _, err := readBoundedWithStat(path, limit)
	return b, err
}

func readBoundedWithStat(path string, limit int64) ([]byte, os.FileInfo, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return nil, nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, nil, fmt.Errorf("invalid accounting file")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, nil, fmt.Errorf("accounting file bound")
	}
	return b, st, e
}

type workflowResult struct {
	Agents          []WorkflowAgent
	SDK             []SDKObservation
	ReplayKeys      []string
	EvidencePresent bool
	BytesRead       int64
	Diagnostics     []string
}

func workflow(path string, h Home) ([]WorkflowAgent, error) {
	r, e := readWorkflow(path, h)
	if e != nil {
		return nil, e
	}
	return r.Agents, nil
}
func readWorkflow(path string, h Home) (*workflowResult, error) {
	initialStamp := workflowStamp(path)
	raw, e := readBounded(path, 128<<20)
	if e != nil {
		return nil, e
	}
	var state map[string]json.RawMessage
	if e = jsonUnmarshal(raw, &state); e != nil {
		return nil, e
	}
	sourceBytes := int64(len(raw))
	format := "pi-workflow-legacy"
	var latest time.Time
	if str(state, "format") != "" {
		if str(state, "format") != "pi-workflow-run-v2" {
			return nil, fmt.Errorf("unsupported workflow")
		}
		format = "pi-workflow-run-v2"
		head := state
		n := field(head, "bytes")
		seq := field(head, "sequence")
		if n == nil || seq == nil || *n <= 0 || *n > 128<<20 {
			return nil, fmt.Errorf("invalid head")
		}
		journal := path + ".events.jsonl"
		st, e := os.Lstat(journal)
		if e != nil {
			return nil, e
		}
		if !st.Mode().IsRegular() || st.Size() < *n {
			return nil, fmt.Errorf("truncated or nonregular journal")
		}
		f, e := os.Open(journal)
		if e != nil {
			return nil, e
		}
		log := make([]byte, int(*n))
		sourceBytes += *n
		_, e = io.ReadFull(f, log)
		f.Close()
		if e != nil {
			return nil, e
		}

		if len(log) == 0 || log[len(log)-1] != '\n' {
			return nil, fmt.Errorf("partial committed entry")
		}
		state = map[string]json.RawMessage{}
		dictionaries := map[string]map[string]json.RawMessage{}
		previous := ""
		sequence := int64(0)
		scanner := bufio.NewScanner(bytes.NewReader(log))
		scanner.Buffer(make([]byte, 64<<10), maxLine+1)
		for scanner.Scan() {
			line := scanner.Bytes()
			if sequence >= 1000000 {
				return nil, fmt.Errorf("journal entry bound")
			}
			var entry map[string]json.RawMessage
			if jsonUnmarshal(line, &entry) != nil {
				return nil, fmt.Errorf("malformed journal")
			}
			sequence++
			s := field(entry, "sequence")
			if s == nil || *s != sequence || str(entry, "generation") != str(head, "generation") || str(entry, "previous") != previous {
				return nil, fmt.Errorf("journal chain")
			}
			sum := sha256.Sum256(line)
			previous = hex.EncodeToString(sum[:])
			d := obj(entry["delta"])
			if at := str(d, "settleAgentsAt"); at != "" {
				var agents []map[string]json.RawMessage
				jsonUnmarshal(state["agents"], &agents)
				for _, a := range agents {
					if str(a, "status") == "running" || str(a, "status") == "queued" {
						a["status"] = json.RawMessage(`"skipped"`)
						a["endedAt"], _ = jsonMarshal(at)
					}
				}
				state["agents"], _ = jsonMarshal(agents)
			}
			for k, v := range obj(d["set"]) {
				state[k] = v
				delete(dictionaries, k)
			}
			var remove []string
			jsonUnmarshal(d["remove"], &remove)
			for _, k := range remove {
				delete(state, k)
				delete(dictionaries, k)
			}
			for k, p := range obj(d["objects"]) {
				v := dictionaries[k]
				if v == nil {
					v = obj(state[k])
				}
				if v == nil {
					v = map[string]json.RawMessage{}
				}
				patch := obj(p)
				remove = nil
				jsonUnmarshal(patch["remove"], &remove)
				for _, key := range remove {
					delete(v, key)
				}
				for key, value := range obj(patch["set"]) {
					v[key] = value
				}
				dictionaries[k] = v
			}
			for k, p := range obj(d["arrays"]) {
				patch := obj(p)
				length := field(patch, "length")
				if length == nil || *length < 0 || *length > 100000 {
					return nil, fmt.Errorf("invalid array")
				}
				var old []json.RawMessage
				jsonUnmarshal(state[k], &old)
				v := make([]json.RawMessage, int(*length))
				copy(v, old)
				var sets [][]json.RawMessage
				if jsonUnmarshal(patch["set"], &sets) != nil {
					return nil, fmt.Errorf("invalid replacements")
				}
				for _, pair := range sets {
					if len(pair) != 2 {
						return nil, fmt.Errorf("invalid replacement")
					}
					var i int
					if jsonUnmarshal(pair[0], &i) != nil || i < 0 || i >= len(v) {
						return nil, fmt.Errorf("invalid index")
					}
					v[i] = pair[1]
				}
				state[k], _ = jsonMarshal(v)
				delete(dictionaries, k)
			}

		}
		if scanner.Err() != nil {
			return nil, fmt.Errorf("journal line bound")
		}
		for k, v := range dictionaries {
			state[k], _ = jsonMarshal(v)
		}
		if sequence != *seq || previous != str(head, "hash") || str(state, "runId") != str(obj(head["index"]), "runId") {
			return nil, fmt.Errorf("commit mismatch")
		}
	}
	run := str(state, "runId")
	if run == "" {
		return nil, fmt.Errorf("missing run identity")
	}
	latest = stamp(str(state, "updatedAt"))
	var agents []map[string]json.RawMessage
	if len(state["agents"]) > 0 && jsonUnmarshal(state["agents"], &agents) != nil {
		return nil, fmt.Errorf("missing agents")
	}
	out := []WorkflowAgent{}
	for i, a := range agents {
		u := obj(a["tokenUsage"])
		if a == nil {
			continue
		}
		call := str(a, "callId")
		if call == "" {
			call = run + "/" + strconv.Itoa(i)
		}
		session := ProtectedIdentity(str(a, "sessionId"))
		x := WorkflowAgent{CallKey: hashKey(run + "/" + call), Index: i, Timing: "unavailable", Grain: "workflow_agent", Repo: h.Repo, Model: label(str(a, "model")), Provider: "unknown", Format: format, RunKey: hashKey(run), AgentKey: hashKey(run + "/index/" + strconv.Itoa(i)), Status: str(a, "status"), StartedAt: stamp(str(a, "startedAt")), EndedAt: stamp(str(a, "endedAt")), ObservedAt: latest, Disposition: "included", Session: session, Call: ProtectedIdentity(call)}
		if session != "" {
			x.SessionKey = sessionPublicKey(session)
		}
		x.Tokens = Tokens{Input: observedToken(u, "input"), Output: observedToken(u, "output"), CacheRead: observedToken(u, "cacheRead"), CacheWrite: observedToken(u, "cacheWrite"), Reasoning: observed(nil), Total: observedToken(u, "total")}
		var cost float64
		if string(u["cost"]) != "null" && jsonUnmarshal(u["cost"], &cost) == nil && cost >= 0 {
			x.RecordedUSD = &cost
		}
		var estimated bool
		if string(u["estimated"]) != "null" && jsonUnmarshal(u["estimated"], &estimated) == nil {
			x.Estimated = &estimated
		}
		if x.Tokens.Output.Value == nil {
			x.Disposition = "usage_unavailable"
		}
		out = append(out, x)
	}
	if workflowStamp(path) != initialStamp {
		return nil, fmt.Errorf("changed during collection")
	}
	sdk, replays, diagnostics := projectSDKEvidence(state["requestObservations"], h, run, format)
	return &workflowResult{Agents: out, SDK: sdk, ReplayKeys: replays, EvidencePresent: len(state["requestObservations"]) > 0, Diagnostics: diagnostics, BytesRead: sourceBytes}, nil
}
func observedToken(u map[string]json.RawMessage, k string) Token { return observed(field(u, k)) }
func workflowPath(rel string) bool {
	p := strings.Split(strings.ReplaceAll(rel, "\\", "/"), "/")
	return strings.HasSuffix(rel, ".json") && (len(p) == 5 && p[0] == "workflows" && p[1] == "projects" && p[3] == "runs" || len(p) == 3 && p[0] == "workflows" && p[1] == "runs")
}
func reconcileWorkflows(r *Result, warn func(string, string), o Options) {
	seen := map[string]WorkflowAgent{}
	raw := map[string]Tokens{}
	conflictedSessions := map[string]bool{}
	counts := map[string]int{}
	for _, a := range r.WorkflowAgents {
		if a.Session != "" {
			counts[a.Session]++
		}
	}
	for _, x := range r.Observations {
		if x.Agent == "pi" && x.Disposition == "ambiguous_identity" && x.Session != "" {
			conflictedSessions[x.Session] = true
			continue
		}
		if x.Agent == "pi" && x.Session != "" && x.Tokens.Output.Value != nil {
			t, ok := raw[x.Session]
			if !ok {
				raw[x.Session] = x.Tokens
			} else {
				raw[x.Session] = sumTokens(t, x.Tokens)
			}
		}
	}
	calls := map[string][]int{}
	for i, a := range r.WorkflowAgents {
		if a.CallKey != "" {
			calls[a.CallKey] = append(calls[a.CallKey], i)
		}
	}
	for _, indices := range calls {
		if len(indices) < 2 {
			continue
		}
		first := r.WorkflowAgents[indices[0]]
		conflict := false
		for _, i := range indices[1:] {
			if !sameUsage(first.Tokens, r.WorkflowAgents[i].Tokens) {
				conflict = true
			}
		}
		if conflict {
			warn("workflow_call_overlap", first.Repo)
			for _, i := range indices {
				r.WorkflowAgents[i].Disposition = "ambiguous_call_overlap"
			}
		} else {
			for _, i := range indices[1:] {
				r.WorkflowAgents[i].Disposition = "duplicate_snapshot"
			}
		}
	}
	for _, a := range r.WorkflowAgents {
		if old, ok := seen[a.AgentKey]; ok {
			if tokenConflict(a.Tokens, old.Tokens) {
				warn("workflow_identity_conflict", a.Repo)
				old.Disposition = "ambiguous_overlap"
				seen[a.AgentKey] = old
			}
			r.Duplicates++
			continue
		}
		if (a.Disposition == "" || a.Disposition == "included") && !o.AsOf.IsZero() && !a.ObservedAt.IsZero() && a.ObservedAt.After(o.AsOf) {
			a.Disposition = "historical_unavailable"
			warn("workflow_historical_unavailable", a.Repo)
		}
		if a.Disposition == "" || a.Disposition == "included" {
			if conflictedSessions[a.Session] {
				a.Disposition = "ambiguous_overlap"
				warn("workflow_overlap", a.Repo)
			} else if n, ok := raw[a.Session]; ok {
				a.Disposition = "ambiguous_overlap"
				if sameUsage(a.Tokens, n) && counts[a.Session] == 1 && (a.Status == "done" || a.Status == "error" || a.Status == "skipped") {
					a.Disposition = "raw_cross_check"
				} else {
					warn("workflow_overlap", a.Repo)
				}
			}
		}
		seen[a.AgentKey] = a
	}
	r.WorkflowAgents = []WorkflowAgent{}
	for _, a := range seen {
		r.WorkflowAgents = append(r.WorkflowAgents, a)
	}
}

func sumTokens(a, b Tokens) Tokens {
	return Tokens{Input: total(a.Input, b.Input), Output: total(a.Output, b.Output), CacheRead: total(a.CacheRead, b.CacheRead), CacheWrite: total(a.CacheWrite, b.CacheWrite), Total: total(a.Total, b.Total), Reasoning: observed(nil)}
}
func sameUsage(a, b Tokens) bool {
	for i, x := range []Token{a.Input, a.Output, a.CacheRead, a.CacheWrite} {
		y := []Token{b.Input, b.Output, b.CacheRead, b.CacheWrite}[i]
		if x.Value == nil || y.Value == nil || *x.Value != *y.Value {
			return false
		}
	}
	return true
}

func sessionPublicKey(s string) string {
	s = ProtectedIdentity(s)
	b := sha256.Sum256([]byte(s + "\x00"))
	return hex.EncodeToString(b[:])[:24]
}
