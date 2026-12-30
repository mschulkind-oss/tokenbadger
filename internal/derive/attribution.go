package derive

import (
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// Edge attribution provenance labels (H3, §6.4).
const (
	EdgeProvenanceObserved      = "observed"
	EdgeProvenanceReconstructed = "reconstructed"
	EdgeProvenanceWithheld      = "withheld"
)

// EdgeTokenAttribution is the derived token attribution for one recorded quota
// edge over collected local.Scan observations. Tokens is nil when no
// observation matched the edge window (or when the edge is non-burn) so
// callers can distinguish "no evidence" from a measured zero.
//
// Gap-recovery edges (e.GapRecovery == true) are never labeled "observed":
// when observations cover the gap, Provenance is "reconstructed" with Basis
// "gap_recovery" and GapSecs set to the edge's gap duration; when no
// observations cover the gap, Provenance is "withheld" with GapSecs preserved.
type EdgeTokenAttribution struct {
	EdgeID      string                          `json:"edge_id"`
	Plan        string                          `json:"plan"`
	WindowStart time.Time                       `json:"window_start"`
	WindowEnd   time.Time                       `json:"window_end"`
	Tokens      *quota.TokenBreakdown           `json:"tokens,omitempty"`
	Models      map[string]quota.EdgeModelStats `json:"models,omitempty"`
	Provenance  string                          `json:"provenance,omitempty"`
	Basis       string                          `json:"basis,omitempty"`
	GapSecs     float64                         `json:"gap_secs,omitempty"`
}

// EdgeBackfillKey returns the stable identifier AttributeEdges uses for an
// edge's derived attribution: the recorded edge_id, or a plan@end key for
// historical records that predate edge_id.
func EdgeBackfillKey(e *quota.EdgeRecord) string {
	if e.EdgeID != "" {
		return e.EdgeID
	}
	return e.Plan + "@" + e.EndTime.UTC().Format(time.RFC3339Nano)
}

// ResolveEdgeWindowStart returns the start of the token-attribution window for
// an edge. The window begins at the plan's previous recorded edge end
// (prevEdgeEnd); a resets_at re-base (windowRoll) re-bases it to resetsAt
// minus windowMinutes when both are known, else fallback. A prevEdgeEnd that
// predates the current window start is clamped to that window start so stale
// usage is never attributed.
func ResolveEdgeWindowStart(prevEdgeEnd time.Time, hasPrevEdge, windowRoll bool, resetsAt *time.Time, windowMinutes int, fallback time.Time) time.Time {
	var derived time.Time
	if resetsAt != nil && windowMinutes > 0 {
		derived = resetsAt.Add(-time.Duration(windowMinutes) * time.Minute)
	}
	if hasPrevEdge && !windowRoll && !prevEdgeEnd.IsZero() {
		if !derived.IsZero() && prevEdgeEnd.Before(derived) {
			return derived
		}
		return prevEdgeEnd
	}
	if !derived.IsZero() {
		return derived
	}
	return fallback
}

func matchMuseObservation(provider, model string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "metamuse", "meta", "meta-muse", "mimo", "muse":
		return true
	}
	if lp := strings.ToLower(provider); strings.Contains(lp, "metamuse") || strings.Contains(lp, "mimo") {
		return true
	}
	lm := strings.ToLower(model)
	return strings.Contains(lm, "mimo") || strings.Contains(lm, "muse")
}

// MatchPlanObservation reports whether a local.Observation belongs to planID's quota.
func MatchPlanObservation(planID string, obs local.Observation) bool {
	switch planID {
	case "openai-codex":
		return obs.Provider == "openai-codex" || strings.Contains(obs.Model, "gpt-6")
	case "metamuse-coder", "metamuse", "muse":
		return matchMuseObservation(obs.Provider, obs.Model)
	case "openrouter":
		return obs.Provider == "openrouter" || strings.Contains(obs.Model, "floor")
	default:
		if planID == "" {
			return false
		}
		return strings.Contains(obs.Provider, planID) || strings.Contains(obs.Model, planID)
	}
}

func obsTokenVal(t local.Token) int64 {
	if t.Value == nil {
		return 0
	}
	return *t.Value
}

func obsIsAttributable(o local.Observation) bool {
	if o.Disposition == "" || o.Disposition == "included" {
		return true
	}
	return false
}

// AttributeEdgeWindow computes the token attribution for one edge window
// [start, end] over collected local.Scan observations. A non-burn edge (reset
// or window switch) or a window with no matching observations yields (nil, nil).
func AttributeEdgeWindow(obs []local.Observation, plan *quota.Plan, planID string, nonBurn bool, start, end time.Time) (*quota.TokenBreakdown, map[string]quota.EdgeModelStats) {
	return attributeEdgeWindow(obs, plan, planID, nonBurn, start, end, false)
}

func attributeEdgeWindow(obs []local.Observation, plan *quota.Plan, planID string, nonBurn bool, start, end time.Time, exclusiveStart bool) (*quota.TokenBreakdown, map[string]quota.EdgeModelStats) {
	if nonBurn || len(obs) == 0 {
		return nil, nil
	}

	tb := &quota.TokenBreakdown{}
	models := make(map[string]quota.EdgeModelStats)

	for _, o := range obs {
		if !obsIsAttributable(o) {
			continue
		}
		if exclusiveStart {
			if !o.Time.After(start) || o.Time.After(end) {
				continue
			}
		} else if o.Time.Before(start) || o.Time.After(end) {
			continue
		}
		if !MatchPlanObservation(planID, o) {
			continue
		}

		in := obsTokenVal(o.Tokens.Input)
		cr := obsTokenVal(o.Tokens.CacheRead)
		out := obsTokenVal(o.Tokens.Output)
		reas := obsTokenVal(o.Tokens.Reasoning)
		tot := in + cr + out

		rate := quota.RateCard{}
		if plan != nil {
			rate = plan.DefaultRates
			if custom, ok := plan.ModelRates[o.Model]; ok {
				rate = custom
			}
		}
		cost := (float64(in) * rate.InputPerMillion / 1e6) +
			(float64(cr) * rate.CachedPerMillion / 1e6) +
			(float64(out) * rate.OutputPerMillion / 1e6)

		tb.Calls++
		tb.UncachedInput += in
		tb.CachedInput += cr
		tb.Output += out
		tb.Reasoning += reas
		tb.Total += tot
		tb.ListCost += cost

		ms := models[o.Model]
		ms.Calls++
		ms.UncachedInput += in
		ms.CachedInput += cr
		ms.Output += out
		ms.Reasoning += reas
		ms.TotalTokens += tot
		ms.ListCost += cost
		models[o.Model] = ms
	}

	if tb.Calls == 0 {
		return nil, nil
	}
	return tb, models
}

// AttributeEdges derives per-edge token attribution over collected
// local.Scan observations for recorded quota edges without mutating the edge
// log. Non-burn edges (resets and window switches) carry nil Tokens and Models.
// Gap-recovery edges carry Provenance "reconstructed" (with Basis
// "gap_recovery" and GapSecs) when observations cover the gap, or "withheld"
// when no observations cover the gap (H3, §6.4).
func AttributeEdges(edges []*quota.EdgeRecord, obs []local.Observation, reg *quota.Registry) []EdgeTokenAttribution {
	byPlan := map[string][]*quota.EdgeRecord{}
	for _, e := range edges {
		if e == nil {
			continue
		}
		normPlan := quota.NormalizePlanID(e.Plan)
		byPlan[normPlan] = append(byPlan[normPlan], e)
	}

	planIDs := make([]string, 0, len(byPlan))
	for id := range byPlan {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)

	var out []EdgeTokenAttribution
	for _, planID := range planIDs {
		group := byPlan[planID]
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].EndTime.Equal(group[j].EndTime) {
				return group[i].EndTime.Before(group[j].EndTime)
			}
			return group[i].StartTime.Before(group[j].StartTime)
		})

		plan := resolveAttributionPlan(reg, planID)
		var prev *quota.EdgeRecord
		for _, e := range group {
			windowRoll := e.WindowRoll
			if prev != nil && prev.ResetsAt != nil && e.ResetsAt != nil {
				windowRoll = windowRoll || quota.ResetsAtRebase(prev.ResetsAt, e.ResetsAt, e.StartTime.Sub(prev.EndTime))
			}

			var prevEnd time.Time
			if prev != nil {
				prevEnd = prev.EndTime
			}
			start := ResolveEdgeWindowStart(prevEnd, prev != nil, windowRoll, e.ResetsAt, e.WindowMinutes, e.StartTime)
			exclusiveStart := prev != nil && !windowRoll && start.Equal(prev.EndTime)
			nonBurn := quota.EdgeIsNonBurn(e)
			tokens, models := attributeEdgeWindow(obs, plan, planID, nonBurn, start, e.EndTime, exclusiveStart)

			attr := EdgeTokenAttribution{
				EdgeID:      EdgeBackfillKey(e),
				Plan:        e.Plan,
				WindowStart: start,
				WindowEnd:   e.EndTime,
				Tokens:      tokens,
				Models:      models,
			}
			if !nonBurn {
				if e.GapRecovery {
					attr.GapSecs = e.GapSecs
					if tokens != nil {
						attr.Provenance = EdgeProvenanceReconstructed
						attr.Basis = "gap_recovery"
					} else {
						attr.Provenance = EdgeProvenanceWithheld
						attr.Basis = "gap_recovery"
					}
				} else if tokens != nil {
					attr.Provenance = EdgeProvenanceObserved
				}
			}
			out = append(out, attr)
			prev = e
		}
	}
	return out
}

func resolveAttributionPlan(reg *quota.Registry, planID string) *quota.Plan {
	if reg != nil {
		if p, ok := reg.Get(planID); ok && p != nil {
			return p
		}
	}
	return &quota.Plan{ID: planID}
}
