// Architecture and invariants: docs/reference/performance-analytics.md
package local

import (
	"encoding/json"
	"math"
)

// Performance preserves the fork's tokRate schema 1 measurements. Rates are
// client-derived and are not independently validated provider decode speeds.
// Pointer fields distinguish absent measurements from measured zeros.
type Performance struct {
	Schema                int      `json:"schema"`
	Boundary              string   `json:"boundary,omitempty"`
	Provenance            string   `json:"provenance,omitempty"`
	AnchoredBy            string   `json:"anchoredBy,omitempty"`
	RatesFrom             string   `json:"ratesFrom,omitempty"`
	TurnStartedAt         *int64   `json:"turnStartedAt,omitempty"`
	AssistantStartedAt    *int64   `json:"assistantStartedAt,omitempty"`
	FirstDeltaAt          *int64   `json:"firstDeltaAt,omitempty"`
	LastDeltaAt           *int64   `json:"lastDeltaAt,omitempty"`
	EndedAt               *int64   `json:"endedAt,omitempty"`
	OutputTokens          *int64   `json:"outputTokens,omitempty"`
	TurnChars             *int64   `json:"turnChars,omitempty"`
	ThinkingChars         *int64   `json:"thinkingChars,omitempty"`
	DecodeSpanMS          *float64 `json:"decodeSpanMs,omitempty"`
	DecodeRate            *float64 `json:"decodeRate,omitempty"`
	TTFTMS                *float64 `json:"ttftMs,omitempty"`
	RequestToFirstDeltaMS *float64 `json:"requestToFirstDeltaMs,omitempty"`
	TurnMS                *float64 `json:"turnMs,omitempty"`
	AmortizedRate         *float64 `json:"amortizedRate,omitempty"`
}

func parsePerformance(raw json.RawMessage) *Performance {
	m := obj(raw)
	schema := field(m, "schema")
	if schema == nil || *schema != 1 {
		return nil
	}
	p := &Performance{Schema: 1, Boundary: "client-derived; timing boundaries not independently verified",
		TurnStartedAt: performanceInt(m, "turnStartedAt"), AssistantStartedAt: performanceInt(m, "assistantStartedAt"), FirstDeltaAt: performanceInt(m, "firstDeltaAt"), LastDeltaAt: performanceInt(m, "lastDeltaAt"), EndedAt: performanceInt(m, "endedAt"), OutputTokens: performanceInt(m, "outputTokens"), TurnChars: performanceInt(m, "turnChars"), ThinkingChars: performanceInt(m, "thinkingChars")}
	if prov := str(m, "provenance"); safeModel.MatchString(prov) {
		p.Provenance = prov
	}
	for _, v := range []string{"turn_start", "assistant_start"} {
		if str(m, "anchoredBy") == v {
			p.AnchoredBy = v
		}
	}
	for _, v := range []string{"usage", "estimated", "chars"} {
		if str(m, "ratesFrom") == v {
			p.RatesFrom = v
		}
	}
	fields := map[string]**float64{"decodeSpanMs": &p.DecodeSpanMS, "decodeRate": &p.DecodeRate, "ttftMs": &p.TTFTMS, "requestToFirstDeltaMs": &p.RequestToFirstDeltaMS, "turnMs": &p.TurnMS, "amortizedRate": &p.AmortizedRate}
	for key, dst := range fields {
		var n float64
		if string(m[key]) == "null" || jsonUnmarshal(m[key], &n) != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			continue
		}
		*dst = &n
	}
	return p
}

func performanceInt(m map[string]json.RawMessage, key string) *int64 {
	if string(m[key]) == "null" {
		return nil
	}
	return field(m, key)
}

// maxSaneTurnMS bounds a single assistant turn (24h). Anything larger is a
// clock/unit mixup, never a real turn duration.
const maxSaneTurnMS = int64(86400000)

// TokStats preserves the Pi message.tokStats client timing ({wait,e2e} int
// ms) plus the numeric anchors needed for the TTFT proxy. wait is NEVER
// TTFT: the TTFT proxy is FirstDeltaMS (responseMetrics.firstDeltaAt minus
// the response/request start, both epoch-ms), validated by the epoch rule —
// a delta that is negative or larger than the turn duration (e2e, else
// durationMs) is discarded as unavailable, never silently used. Pointer
// fields distinguish absent measurements from measured zeros.
type TokStats struct {
	Schema            int      `json:"schema"`
	Boundary          string   `json:"boundary,omitempty"`
	Provenance        string   `json:"provenance,omitempty"`
	WaitMS            *int64   `json:"wait_ms,omitempty"`
	E2EMS             *int64   `json:"e2e_ms,omitempty"`
	DurationMS        *int64   `json:"duration_ms,omitempty"`
	RequestStartedAt  *int64   `json:"request_started_at,omitempty"`
	ResponseStartedAt *int64   `json:"response_started_at,omitempty"`
	FirstDeltaAt      *int64   `json:"first_delta_at,omitempty"`
	FirstDeltaMS      *float64 `json:"first_delta_ms,omitempty"`
	FirstDeltaInvalid bool     `json:"first_delta_invalid,omitempty"`
}

func tokStatsInt(raw json.RawMessage, lo, hi int64) *int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var n int64
	if jsonUnmarshal(raw, &n) != nil || n < lo || n > hi {
		return nil
	}
	return &n
}

// parseTokStats projects message.tokStats {wait,e2e} with the message-level
// anchors (durationMs, requestStartedAt) and the record-level
// responseMetrics {startedAt, firstDeltaAt} TTFT proxy. All inputs arrive
// pre-projected (numeric vocabulary only); validation still runs here so
// cached and fresh parses agree. Returns nil when neither tokStats nor
// responseMetrics timing survives projection (absent, never zero-filled).
func parseTokStats(tokRaw json.RawMessage, msg, rec map[string]json.RawMessage) *TokStats {
	ts := obj(tokRaw)
	rm := obj(rec["responseMetrics"])
	if len(ts) == 0 && len(rm) == 0 {
		return nil
	}
	t := &TokStats{Schema: 1, Boundary: "client-derived; timing boundaries not independently verified (wait is not TTFT)"}
	if len(ts) > 0 {
		if prov := str(ts, "provenance"); safeModel.MatchString(prov) {
			t.Provenance = prov
		}
		t.WaitMS = tokStatsInt(ts["wait"], 0, maxSaneTurnMS)
		t.E2EMS = tokStatsInt(ts["e2e"], 0, maxSaneTurnMS)
	}
	t.DurationMS = tokStatsInt(msg["durationMs"], 0, maxSaneTurnMS)
	t.RequestStartedAt = tokStatsInt(msg["requestStartedAt"], 1e12, 3e12)
	t.ResponseStartedAt = tokStatsInt(rm["startedAt"], 1e12, 3e12)
	t.FirstDeltaAt = tokStatsInt(rm["firstDeltaAt"], 1e12, 3e12)
	if len(ts) == 0 && len(rm) == 0 {
		return nil
	}
	start := t.ResponseStartedAt
	if start == nil {
		start = t.RequestStartedAt
	}
	if t.FirstDeltaAt != nil && start != nil {
		d := *t.FirstDeltaAt - *start
		bound := maxSaneTurnMS
		if t.E2EMS != nil || t.DurationMS != nil {
			bound = 0
			if t.E2EMS != nil && *t.E2EMS > bound {
				bound = *t.E2EMS
			}
			if t.DurationMS != nil && *t.DurationMS > bound {
				bound = *t.DurationMS
			}
		}
		if d < 0 || d > bound {
			// Mixed clock/unit epochs surface as epoch-ms-magnitude
			// deltas; both cases are discarded, never used.
			t.FirstDeltaInvalid = true
		} else {
			v := float64(d)
			t.FirstDeltaMS = &v
		}
	} else if t.FirstDeltaAt != nil {
		// A first-delta timestamp with no usable start anchor cannot
		// form a delta; it is discarded, not treated as missing.
		t.FirstDeltaInvalid = true
	}
	if t.WaitMS == nil && t.E2EMS == nil && t.DurationMS == nil && t.RequestStartedAt == nil && t.ResponseStartedAt == nil && t.FirstDeltaAt == nil {
		return nil
	}
	return t
}
