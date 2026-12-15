package local

import (
	"cmp"
	"slices"
	"sort"
	"time"
)

// PiTransportCoverage compares observed rows, not accounting totals or recorder completeness.
// A nil heuristic means there was no defensible comparison, not zero matches.
type PiTransportCoverage struct {
	Repo                 string                 `json:"repo"`
	Provider             string                 `json:"provider"`
	Model                string                 `json:"model"`
	Sessions             int                    `json:"session_requests"`
	AssistantSuccesses   int                    `json:"successful_assistant_attempts"`
	InsufficientSessions int                    `json:"insufficient_session_requests"`
	InsufficientAttempts int                    `json:"insufficient_assistant_attempts"`
	Connections          int                    `json:"connections"`
	Failed               int                    `json:"failed_or_aborted_generations"`
	Auxiliary            int                    `json:"successful_auxiliary_generations"`
	Unknown              int                    `json:"unclassified_generations"`
	Unavailable          string                 `json:"unavailable_reason,omitempty"`
	Heuristic            *PiTransportComparison `json:"heuristic"`
}

type PiTransportComparison struct {
	Pairs             int `json:"pairs"`
	AmbiguousSessions int `json:"ambiguous_session_requests"`
	AmbiguousAttempts int `json:"ambiguous_attempts"`
	UnmatchedSessions int `json:"unmatched_session_requests"`
	UnmatchedAttempts int `json:"unmatched_attempts"`
}

type piFingerprint struct {
	session string
	output  int64
}
type piTimes struct{ sessions, attempts []time.Time }

// SummarizePiTransport uses the full scan before either CLI row limit. Only
// protected session keys are shared: a pair is never an exact request ID join.
func SummarizePiTransport(r Result, homes []Home) []PiTransportCoverage {
	type route struct{ repo, provider, model string }
	type group struct {
		PiTransportCoverage
		times map[piFingerprint]*piTimes
	}
	groups := map[route]*group{}
	get := func(repo, provider, model string) *group {
		k := route{label(repo), label(provider), label(model)}
		if groups[k] == nil {
			groups[k] = &group{PiTransportCoverage: PiTransportCoverage{Repo: k.repo, Provider: k.provider, Model: k.model}, times: map[piFingerprint]*piTimes{}}
		}
		return groups[k]
	}
	bucket := func(g *group, key piFingerprint) *piTimes {
		if g.times[key] == nil {
			g.times[key] = &piTimes{}
		}
		return g.times[key]
	}
	for _, s := range r.Observations {
		if s.Agent != "pi" || s.Grain != "request" || s.Disposition != "included" {
			continue
		}
		g := get(s.Repo, s.Provider, s.Model)
		g.Sessions++
		end := piSessionEnd(s)
		output := s.Tokens.Output.Value
		if s.Session == "" || output == nil || *output <= 0 || end.IsZero() {
			g.InsufficientSessions++
			continue
		}
		b := bucket(g, piFingerprint{SessionKey(s.Session), *output})
		b.sessions = append(b.sessions, end)
	}
	for _, a := range r.Attempts {
		if a["disposition"] == "excluded_conflict" {
			continue
		}
		repo, _ := a["repo"].(string)
		provider, _ := a["requested_provider"].(string)
		model, _ := a["selected_model"].(string)
		g := get(repo, provider, model)
		switch {
		case a["grain"] == "transport_connection":
			g.Connections++
		case a["outcome"] == "error" || a["outcome"] == "aborted":
			g.Failed++
		case a["outcome"] != "success" || a["purpose"] == nil || a["purpose"] == "unknown" || a["purpose"] == "unspecified":
			g.Unknown++
		case a["purpose"] != "assistant":
			g.Auxiliary++
		default:
			g.AssistantSuccesses++
			session, _ := a["session_key"].(string)
			output, _ := piCoreFields(a["usage"])["output"].(float64)
			end := piAttemptEnd(a)
			if session == "" || output <= 0 || end.IsZero() {
				g.InsufficientAttempts++
				continue
			}
			b := bucket(g, piFingerprint{session, int64(output)})
			b.attempts = append(b.attempts, end)
		}
	}
	localHomes := 0
	for _, h := range homes {
		if h.Repo == "LOCAL" || h.Repo == "" && h.Issue == "" {
			localHomes++
		}
	}
	out := make([]PiTransportCoverage, 0, len(groups))
	for _, g := range groups {
		switch {
		case g.Repo == "unknown" || g.Provider == "unknown" || g.Model == "unknown":
			g.Unavailable = "missing_scope"
		case g.Repo == "LOCAL" && localHomes > 1:
			g.Unavailable = "multiple_local_homes"
		case g.Sessions == 0:
			g.Unavailable = "no_session_requests"
		case g.AssistantSuccesses == 0:
			g.Unavailable = "no_successful_assistant_attempts"
		case g.Sessions == g.InsufficientSessions:
			g.Unavailable = "insufficient_session_evidence"
		case g.AssistantSuccesses == g.InsufficientAttempts:
			g.Unavailable = "insufficient_attempt_evidence"
		default:
			g.Heuristic = comparePiTimes(g.times)
		}
		out = append(out, g.PiTransportCoverage)
	}
	slices.SortFunc(out, func(a, b PiTransportCoverage) int {
		return cmp.Or(cmp.Compare(a.Repo, b.Repo), cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Model, b.Model))
	})
	return out
}

func comparePiTimes(buckets map[piFingerprint]*piTimes) *PiTransportComparison {
	c := &PiTransportComparison{}
	for _, b := range buckets {
		slices.SortFunc(b.sessions, time.Time.Compare)
		slices.SortFunc(b.attempts, time.Time.Compare)
		for _, t := range b.sessions {
			switch piCandidateCount(t, b.sessions, b.attempts) {
			case 0:
				c.UnmatchedSessions++
			case 1:
				c.Pairs++
			default:
				c.AmbiguousSessions++
			}
		}
		for _, t := range b.attempts {
			switch piCandidateCount(t, b.attempts, b.sessions) {
			case 0:
				c.UnmatchedAttempts++
			case 1: // Counted once from the session side.
			default:
				c.AmbiguousAttempts++
			}
		}
	}
	return c
}

// A single forward candidate can still have multiple reverse candidates.
func piCandidateCount(t time.Time, from, to []time.Time) int {
	candidates := piNearby(to, t)
	if len(candidates) == 1 {
		return len(piNearby(from, candidates[0]))
	}
	return len(candidates)
}

// Check the original candidate sets in both directions, never consuming ties.
func piNearby(sorted []time.Time, t time.Time) []time.Time {
	lo := sort.Search(len(sorted), func(i int) bool { return sorted[i].Sub(t) >= -time.Second })
	hi := sort.Search(len(sorted), func(i int) bool { return sorted[i].Sub(t) > time.Second })
	return sorted[lo:hi]
}

// The transcript observation timestamp is not a completion anchor.
func piSessionEnd(s Observation) time.Time {
	if p := s.Performance; p != nil && p.EndedAt != nil && *p.EndedAt >= 1e12 && *p.EndedAt <= 3e12 {
		for _, start := range []*int64{p.TurnStartedAt, p.AssistantStartedAt} {
			if start != nil && (*start >= *p.EndedAt || *p.EndedAt-*start > maxSaneTurnMS) {
				return time.Time{}
			}
		}
		return time.UnixMilli(*p.EndedAt)
	}
	if t := s.TokStats; t != nil && t.RequestStartedAt != nil && t.DurationMS != nil &&
		*t.RequestStartedAt >= 1e12 && *t.RequestStartedAt <= 3e12 && *t.DurationMS > 0 && *t.DurationMS <= maxSaneTurnMS {
		return time.UnixMilli(*t.RequestStartedAt + *t.DurationMS)
	}
	return time.Time{}
}

func piCoreFields(v any) CoreRecord {
	if r, ok := v.(CoreRecord); ok {
		return r
	}
	r, _ := v.(map[string]any) // JSON cache
	return r
}

func piAttemptEnd(a CoreRecord) time.Time {
	start, _ := a["time"].(time.Time)
	timing := piCoreFields(a["timing"])
	offset, _ := timing["completed_offset_ms"].(float64)
	if start.IsZero() || timing["completion_boundary"] != "adapter_terminal" || offset <= 0 || offset > float64(maxSaneTurnMS) {
		return time.Time{}
	}
	return start.Add(time.Duration(offset * float64(time.Millisecond)))
}
