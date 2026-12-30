package local

import (
	"encoding/json"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SDKObservation is nonadditive request evidence, not an additional cost ledger.
// All offsets are within one producer process clock; completion is not transport decode.
type SDKObservation struct {
	Key                  string    `json:"request_key"`
	InvocationKey        string    `json:"invocation_key,omitempty"`
	SessionKey           string    `json:"session_key,omitempty"`
	RootRunKey           string    `json:"root_run_key,omitempty"`
	FrameRunKey          string    `json:"frame_run_key,omitempty"`
	ExecutionKey         string    `json:"execution_key,omitempty"`
	CallKey              string    `json:"call_key,omitempty"`
	WorkKey              string    `json:"work_key,omitempty"`
	ChildAttemptOrdinal  *int64    `json:"child_attempt_ordinal"`
	RetryRelation        string    `json:"retry_relation"`
	ObservedModel        string    `json:"observed_message_model"`
	LastContentMS        *float64  `json:"last_content_ms"`
	RunKey               string    `json:"run_key"`
	ChildAttemptKey      string    `json:"child_attempt_key,omitempty"`
	RetryKey             string    `json:"retry_of_key,omitempty"`
	ClockKey             string    `json:"clock_key"`
	Repo                 string    `json:"repo"`
	Source               string    `json:"source_format"`
	Role                 string    `json:"accounting_role"`
	Disposition          string    `json:"disposition"`
	Grain                string    `json:"grain"`
	Pairing              string    `json:"pairing"`
	Provider             string    `json:"provider"`
	Model                string    `json:"model"`
	ReturnedModel        string    `json:"returned_model"`
	Outcome              string    `json:"outcome"`
	Time                 time.Time `json:"time"`
	StartedAtMonotonicMS *float64  `json:"started_at_monotonic_ms"`
	Tokens               Tokens    `json:"tokens"`
	StartBoundary        string    `json:"start_boundary"`
	CompletionBoundary   string    `json:"completion_boundary"`
	FirstContentMS       *float64  `json:"first_content_ms"`
	FirstReasoningMS     *float64  `json:"first_reasoning_ms"`
	FirstVisibleMS       *float64  `json:"first_visible_answer_ms"`
	CompletedMS          *float64  `json:"completed_ms"`
	ClosedMS             *float64  `json:"observer_closed_ms"`
	Activation           string    `json:"transport_activation"`
	// Producer does not record reasoning settings or an exact core request link.
	ReasoningSettings string `json:"reasoning_settings,omitempty"`
	InputConvention   string `json:"input_convention"`
}
type EvidenceCoverage struct {
	Status            string         `json:"status"`
	Workflows         int            `json:"workflows"`
	RecordedWorkflows int            `json:"recorded_workflows"`
	Matched           int            `json:"matched"`
	Paired            int            `json:"paired"`
	Open              int            `json:"open"`
	CloseOnly         int            `json:"close_only"`
	Conflicts         int            `json:"conflicts"`
	Duplicates        int            `json:"duplicates"`
	Replays           int            `json:"replays_non_request"`
	OutputKnown       int            `json:"output_known"`
	CompletionKnown   int            `json:"completion_known"`
	Activation        map[string]int `json:"transport_activation"`
	Transport         string         `json:"transport_scope"`
}

var safeModel = regexp.MustCompile(`^[a-zA-Z0-9._:/-]{1,200}$`)

func evidenceLabel(s string) string {
	if !safeModel.MatchString(s) || len(s) > 200 || strings.Contains(s, "://") {
		return "unknown"
	}
	return s
}
func member(s string, values ...string) bool {
	for _, v := range values {
		if s == v {
			return true
		}
	}
	return false
}
func offset(m map[string]json.RawMessage, k string) (*float64, bool) {
	b, ok := m[k]
	if !ok || strings.TrimSpace(string(b)) == "null" {
		return nil, true
	}
	var v float64
	if jsonUnmarshal(b, &v) != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil, false
	}
	return &v, true
}
func sdkToken(m map[string]json.RawMessage, k string) Token {
	c := obj(m[k])
	if str(c, "status") != "sdk_normalized" {
		return observed(nil)
	}
	n := field(c, "value")
	// Required SDK zero is not known provider zero (producer schema 1).
	if n != nil && *n == 0 && k != "reasoning" && k != "cacheWrite1h" {
		n = nil
	}
	t := observed(n)
	if n != nil {
		t.Fidelity = "sdk_normalized"
	}
	return t
}
func decodeSDK(m map[string]json.RawMessage, h Home, run, format string) (SDKObservation, bool) {
	t := obj(m["timing"])
	u := obj(m["usage"])
	x := SDKObservation{Key: hashKey(str(m, "observationId")), RunKey: hashKey(run), Repo: h.Repo, Source: format, Role: "request_evidence", Disposition: "nonadditive_evidence", Grain: str(m, "granularity"), Provider: evidenceLabel(str(m, "requestedProvider")), Model: evidenceLabel(str(m, "requestedModel")), ReturnedModel: evidenceLabel(str(m, "returnedModel")), Outcome: str(m, "outcome"), Time: stamp(str(t, "startedAtUtc")), ClockKey: hashKey(str(t, "processClockId")), StartBoundary: str(t, "startBoundary"), CompletionBoundary: str(t, "completionBoundary"), InputConvention: "sdk_normalized_uncached_input"}
	x.ObservedModel = evidenceLabel(str(m, "observedMessageModel"))
	x.RetryRelation = str(m, "retryRelation")
	if !member(x.RetryRelation, "observed", "unknown") {
		x.RetryRelation = "unknown"
	}
	x.ChildAttemptOrdinal = field(m, "childAttemptOrdinal")
	for _, p := range []struct {
		k   string
		dst *string
	}{{"rootRunId", &x.RootRunKey}, {"frameRunId", &x.FrameRunKey}, {"executionId", &x.ExecutionKey}, {"callId", &x.CallKey}, {"stableWorkId", &x.WorkKey}} {
		if v := str(m, p.k); v != "" {
			*p.dst = hashKey(v)
		}
	}
	if str(m, "sdkInvocationId") != "" {
		x.InvocationKey = hashKey(str(m, "sdkInvocationId"))
	}
	if str(m, "sessionId") != "" {
		x.SessionKey = sessionPublicKey(str(m, "sessionId"))
	}
	if str(m, "childAttemptId") != "" {
		x.ChildAttemptKey = hashKey(str(m, "childAttemptId"))
	}
	if str(m, "retryOfObservationId") != "" {
		x.RetryKey = hashKey(str(m, "retryOfObservationId"))
	}
	x.Tokens = Tokens{Input: sdkToken(u, "input"), Output: sdkToken(u, "output"), CacheRead: sdkToken(u, "cacheRead"), CacheWrite: sdkToken(u, "cacheWrite"), Reasoning: sdkToken(u, "reasoning"), Total: sdkToken(u, "totalTokens")}
	x.Activation = str(obj(m["transportLink"]), "activation")
	if !member(x.Activation, "enabled", "disabled", "unsupported", "not_observed") {
		x.Activation = "not_observed"
	}
	origin, originValid := offset(t, "startedAtMonotonicMs")
	x.StartedAtMonotonicMS = origin
	valid := originValid && origin != nil && !x.Time.IsZero() && str(m, "observationId") != "" && str(m, "recordId") != "" && str(t, "processClockId") != "" && member(x.Grain, "sdk_stream_invocation", "sdk_assistant_message") && member(x.Outcome, "success", "error", "aborted", "unknown") && member(x.StartBoundary, "sdk_stream_invocation", "sdk_message_start") && ((x.Grain == "sdk_stream_invocation" && x.InvocationKey != "" && x.StartBoundary == "sdk_stream_invocation") || (x.Grain == "sdk_assistant_message" && x.InvocationKey == "" && x.StartBoundary == "sdk_message_start")) && member(x.CompletionBoundary, "", "sdk_message_end", "sdk_stream_result", "observer_close")
	for _, p := range []struct {
		k   string
		dst **float64
	}{{"firstContentOffsetMs", &x.FirstContentMS}, {"firstReasoningOffsetMs", &x.FirstReasoningMS}, {"firstVisibleAnswerOffsetMs", &x.FirstVisibleMS}, {"lastContentOffsetMs", &x.LastContentMS}, {"completedOffsetMs", &x.CompletedMS}, {"observationClosedOffsetMs", &x.ClosedMS}} {
		v, ok := offset(t, p.k)
		*p.dst = v
		valid = valid && ok
	}
	if x.CompletionBoundary == "observer_close" || x.CompletionBoundary == "" {
		x.CompletedMS = nil
	}
	for _, raw := range u {
		c := obj(raw)
		if !member(str(c, "status"), "unknown", "sdk_normalized") {
			valid = false
		}
		if str(c, "status") == "unknown" && string(c["value"]) != "null" {
			valid = false
		}
		if str(c, "status") == "sdk_normalized" && field(c, "value") == nil {
			valid = false
		}
	}
	return x, valid
}
func equalSDK(a, b SDKObservation) bool {
	a.Pairing = ""
	b.Pairing = ""
	a.Disposition = ""
	b.Disposition = ""
	a.Repo = ""
	b.Repo = ""
	a.Source = ""
	b.Source = ""
	x, _ := jsonMarshal(a)
	y, _ := jsonMarshal(b)
	return string(x) == string(y)
}
func projectSDKEvidence(raw json.RawMessage, h Home, run, format string) ([]SDKObservation, []string, []string) {
	records := obj(raw)
	out := []SDKObservation{}
	diagnostics := []string{}
	replays := []string{}
	if len(raw) > 0 && records == nil {
		return out, replays, []string{"sdk_malformed_dictionary"}
	}
	type pair struct {
		start, close *SDKObservation
		conflict     bool
	}
	pairs := map[string]*pair{}
	keys := make([]string, 0, len(records))
	for k := range records {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := obj(records[k])
		version := field(m, "schemaVersion")
		if version == nil || *version != 1 || str(m, "source") != "pi-dynamic-workflows" {
			diagnostics = append(diagnostics, "sdk_unsupported_record")
			continue
		}
		if str(m, "recordKind") == "workflow_request_replay" && str(m, "accountingRole") == "non_request_provenance" && str(m, "recordId") != "" {
			replays = append(replays, hashKey(str(m, "recordId")))
			continue
		}
		if str(m, "recordKind") != "workflow_request_observation" || str(m, "accountingRole") != "request_evidence" || !member(str(m, "phase"), "started", "closed") {
			diagnostics = append(diagnostics, "sdk_unsupported_record")
			continue
		}
		x, ok := decodeSDK(m, h, run, format)
		if !ok {
			diagnostics = append(diagnostics, "sdk_malformed_record")
			continue
		}
		p := pairs[x.Key]
		if p == nil {
			p = &pair{}
			pairs[x.Key] = p
		}
		target := &p.start
		if str(m, "phase") == "closed" {
			target = &p.close
		}
		if *target != nil && !equalSDK(**target, x) {
			p.conflict = true
		}
		*target = &x
	}
	for _, p := range pairs {
		x := p.start
		if p.close != nil {
			x = p.close
		}
		x.Pairing = "paired"
		if p.start == nil {
			x.Pairing = "close_only"
		}
		if p.close == nil {
			x.Pairing = "open"
			x.CompletedMS = nil
			x.Tokens = Tokens{Input: observed(nil), Output: observed(nil), CacheRead: observed(nil), CacheWrite: observed(nil), Reasoning: observed(nil), Total: observed(nil)}
		}
		if p.start != nil && p.close != nil && !sameSDKStart(*p.start, *p.close) {
			p.conflict = true
		}
		if p.conflict {
			x.Pairing = "conflict"
			x.Disposition = "excluded_conflict"
			diagnostics = append(diagnostics, "sdk_identity_conflict")
		}
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, replays, diagnostics
}
func reconcileSDK(r *Result, o Options, warn func(string, string)) {
	replays := map[string]bool{}
	for _, k := range r.replayKeys {
		replays[k] = true
	}
	r.Evidence.Replays = len(replays)
	groups := map[string][]SDKObservation{}
	for _, x := range r.SDKObservations {
		k := x.Key
		if x.InvocationKey != "" {
			k = x.InvocationKey
		}
		groups[k] = append(groups[k], x)
	}
	r.SDKObservations = []SDKObservation{}
	for _, xs := range groups {
		x := xs[0]
		for _, y := range xs[1:] {
			// An excluded snapshot must never be rehabilitated by an equal close.
			if x.Pairing == "conflict" || y.Pairing == "conflict" || x.Disposition == "excluded_conflict" || y.Disposition == "excluded_conflict" {
				if equalSDK(x, y) {
					r.Evidence.Duplicates++
				}
				x.Pairing = "conflict"
				x.Disposition = "excluded_conflict"
				warn("sdk_identity_conflict", x.Repo)
				continue
			}
			if x.Pairing != "conflict" && y.Pairing != "conflict" && sameSDKStart(x, y) && x.Pairing != y.Pairing && (x.Pairing == "open" || y.Pairing == "open") {
				if x.Pairing == "open" && y.Pairing != "open" {
					x = y
					x.Pairing = "paired"
				} else if y.Pairing == "open" && x.Pairing == "close_only" {
					x.Pairing = "paired"
				}
				r.Evidence.Duplicates++
				continue
			}
			if equalSDK(x, y) {
				if y.Pairing == "paired" {
					x.Pairing = "paired"
				}
				r.Evidence.Duplicates++
				continue
			}
			x.Disposition = "excluded_conflict"
			x.Pairing = "conflict"
			warn("sdk_identity_conflict", x.Repo)
		}
		if !o.Since.IsZero() && x.Time.Before(o.Since) || !o.AsOf.IsZero() && x.Time.After(o.AsOf) {
			continue
		}
		r.SDKObservations = append(r.SDKObservations, x)
	}
	sort.Slice(r.SDKObservations, func(i, j int) bool {
		a, b := r.SDKObservations[i], r.SDKObservations[j]
		if a.Time.Equal(b.Time) {
			return a.Key < b.Key
		}
		return a.Time.Before(b.Time)
	})
	r.Evidence.Status = "observed_records_only; recording/write gaps unmeasured"
	if r.Evidence.Workflows > r.Evidence.RecordedWorkflows {
		r.Evidence.Status = "partial_recording_scope"
		warn("sdk_recording_unobserved", "workflow_evidence")
	}
	r.Evidence.Matched = len(r.SDKObservations)
	r.Evidence.Transport = "uncollected_opt_in_core_attempts; no exact SDK/transport link"
	r.Evidence.Activation = map[string]int{}
	for _, x := range r.SDKObservations {
		switch x.Pairing {
		case "paired":
			r.Evidence.Paired++
		case "open":
			r.Evidence.Open++
		case "close_only":
			r.Evidence.CloseOnly++
		case "conflict":
			r.Evidence.Conflicts++
		}
		if x.Tokens.Output.Value != nil {
			r.Evidence.OutputKnown++
		}
		if x.CompletedMS != nil {
			r.Evidence.CompletionKnown++
		}
		r.Evidence.Activation[x.Activation]++
	}
}

func sameSDKStart(a, b SDKObservation) bool {
	return a.Key == b.Key && a.InvocationKey == b.InvocationKey && a.ClockKey == b.ClockKey && sameMonotonicOrigin(a.StartedAtMonotonicMS, b.StartedAtMonotonicMS) && a.Time.Equal(b.Time) && a.Grain == b.Grain && a.SessionKey == b.SessionKey && a.Provider == b.Provider && a.Model == b.Model && a.StartBoundary == b.StartBoundary && a.RunKey == b.RunKey && a.RootRunKey == b.RootRunKey && a.FrameRunKey == b.FrameRunKey && a.ExecutionKey == b.ExecutionKey && a.CallKey == b.CallKey && a.WorkKey == b.WorkKey && a.ChildAttemptKey == b.ChildAttemptKey
}

func sameMonotonicOrigin(a, b *float64) bool { return a != nil && b != nil && *a == *b }
