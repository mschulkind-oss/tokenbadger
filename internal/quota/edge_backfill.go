package quota

import (
	"sort"
	"time"
)

// EdgeTokenBackfill is the derived token attribution for one already-recorded
// edge. Tokens is nil when no session turn matched the edge window — the same
// honest-unknown semantic live edges use — so a consumer can tell "no evidence"
// from a measured zero. Backfill never modifies the original EdgeRecord in the
// append-only edge log.
type EdgeTokenBackfill struct {
	EdgeID      string
	Plan        string
	WindowStart time.Time
	WindowEnd   time.Time
	Tokens      *TokenBreakdown
	Models      map[string]EdgeModelStats
}

// EdgeBackfillKey returns the stable identifier BackfillEdges uses for an
// edge's derived attribution: the recorded edge_id, or a plan@end key for
// historical records that predate edge_id, so distinct edges never collapse
// under an empty key and callers can join a result back to its source edge.
func EdgeBackfillKey(e *EdgeRecord) string {
	if e.EdgeID != "" {
		return e.EdgeID
	}
	return e.Plan + "@" + e.EndTime.UTC().Format(time.RFC3339Nano)
}

// BackfillEdges re-derives per-edge token attribution for already-recorded
// edges using the same edge-to-edge window rule as live recording
// (resolveEdgeWindowStart) and the same attribution implementation
// (attributeEdgeWindow). It is non-destructive: it returns a derived view and
// never writes the edge log.
//
// Edges may arrive in any order; they are regrouped per plan and walked
// oldest-first so each edge's window begins at the previous recorded edge's end
// for that plan, exactly as Tracker.createEdge uses state.LastEdgeTimes. A
// resets_at discontinuity (windowRoll) re-based the window, so it starts at the
// derived current-window start instead; reset and window-switch edges carry no
// attribution (edgeIsNonBurn, the same guard live recording uses) and also
// never pull earlier usage forward. windowRoll is recomputed from adjacent
// resets_at values so edges recorded before the marker still reconstruct.
func BackfillEdges(edges []*EdgeRecord, sc *SessionCache, reg *Registry) []EdgeTokenBackfill {
	byPlan := map[string][]*EdgeRecord{}
	for _, e := range edges {
		if e == nil {
			continue
		}
		byPlan[e.Plan] = append(byPlan[e.Plan], e)
	}

	planIDs := make([]string, 0, len(byPlan))
	for id := range byPlan {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)

	var out []EdgeTokenBackfill
	for _, planID := range planIDs {
		group := byPlan[planID]
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].EndTime.Equal(group[j].EndTime) {
				return group[i].EndTime.Before(group[j].EndTime)
			}
			return group[i].StartTime.Before(group[j].StartTime)
		})

		plan := resolveBackfillPlan(reg, planID)
		var prev *EdgeRecord
		for _, e := range group {
			windowRoll := e.WindowRoll
			if prev != nil && prev.ResetsAt != nil && e.ResetsAt != nil {
				windowRoll = resetsAtRebase(prev.ResetsAt, e.ResetsAt, e.StartTime.Sub(prev.EndTime))
			}

			var prevEnd time.Time
			if prev != nil {
				prevEnd = prev.EndTime
			}
			start := resolveEdgeWindowStart(prevEnd, prev != nil, windowRoll, e.ResetsAt, e.WindowMinutes, e.StartTime)
			// edgeIsNonBurn keeps the backfill agreement the reviewer flagged:
			// live recording leaves a window-switch edge tokenless, so the
			// backfill must not re-attribute tokens to it.
			tokens, models := attributeEdgeWindow(sc, plan, planID, edgeIsNonBurn(e), start, e.EndTime)
			out = append(out, EdgeTokenBackfill{
				EdgeID:      EdgeBackfillKey(e),
				Plan:        e.Plan,
				WindowStart: start,
				WindowEnd:   e.EndTime,
				Tokens:      tokens,
				Models:      models,
			})
			prev = e
		}
	}
	return out
}

// resolveBackfillPlan returns the registry plan for planID, or a minimal plan
// carrying only the ID so attribution still matches turns (and applies the zero
// rate card) for a dynamic plan the registry does not know.
func resolveBackfillPlan(reg *Registry, planID string) *Plan {
	if reg != nil {
		if p, ok := reg.Get(planID); ok && p != nil {
			return p
		}
	}
	return &Plan{ID: planID}
}
