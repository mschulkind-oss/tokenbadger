package quota

import "sort"

// ConsumptionWithinWindow is the one definition of quota consumed by a set of
// edges: a chronological ceiling walk, not a sum. A non-consumption edge adds
// no burn, and it cannot be read as burn either - a percent that was
// re-measured or re-based re-reports a level the window already reached, so it
// raises a ceiling that later burn must beat before it counts. Summing the
// EdgeCountsAsConsumption deltas is therefore not a consumption figure: it
// counts a 0%->100% window opening as +100, which is why the plain sum over the
// live log reads ~30x the figure the edges table paints.
//
// The ceiling is per plan, because a percent is a fraction of that plan's own
// quota: one plan's ceiling says nothing about another's. A single shared
// ceiling both swallows a second plan's window opening behind the first plan's
// reset and clears a ceiling the first plan never reached when a second plan
// restarts.
//
// The ceiling is cleared only where that plan's window really restarted,
// because then the percent scale began again and burn from the new level is
// real. That is the same question MarkWindowRolls and CheckEdgesContinuity ask,
// answered by the same windowRestartBetween predicate: re-derive from the pair's
// resets_at whenever both carry it, and let the recorded window_roll marker
// decide only where nothing can re-derive it. A window_switch is a redefinition
// by construction (the headline window identity changed), so it restarts too.
//
// A plain within-window drop is not a restart - it is the source reporting a
// lower level inside one window - so it only raises the ceiling and the
// recovery is never counted twice. Accepted residual: without a re-base a
// one-poll artifact drop and a plan that genuinely sat at zero look alike, so
// re-accumulation after an unproven reset nets zero for the restored points.
// Under-counting is the direction this walk chooses; over-counting is the
// falsehood it removes.
func ConsumptionWithinWindow(edges []*EdgeRecord) float64 {
	chronological := make([]*EdgeRecord, 0, len(edges))
	for _, e := range edges {
		// A window-series edge measures a different window of the same plan;
		// mixing it into the headline walk would count its percent twice.
		if e != nil && !e.WindowSeries {
			chronological = append(chronological, e)
		}
	}
	sort.SliceStable(chronological, func(i, j int) bool {
		return chronological[i].EndTime.Before(chronological[j].EndTime)
	})

	consumed := 0.0
	ceilings := map[string]*windowCeiling{}
	prevByPlan := map[string]*EdgeRecord{}
	for _, e := range chronological {
		planID := NormalizePlanID(e.Plan)
		ceiling := ceilings[planID]
		if ceiling == nil {
			ceiling = &windowCeiling{}
			ceilings[planID] = ceiling
		}
		prev := prevByPlan[planID]
		prevByPlan[planID] = e

		if !EdgeCountsAsConsumption(e) {
			if windowRestarted(e, prev) {
				ceiling.set = false
				continue
			}
			if !ceiling.set || e.FromPercent > ceiling.level {
				ceiling.level = e.FromPercent
			}
			if e.ToPercent > ceiling.level {
				ceiling.level = e.ToPercent
			}
			ceiling.set = true
			continue
		}
		if ceiling.set {
			if e.ToPercent > ceiling.level {
				consumed += e.ToPercent - ceiling.level
				ceiling.set = false
			}
			continue
		}
		consumed += e.DeltaPercent
	}
	return consumed
}

// windowCeiling is one plan's highest reported level: burn below it restores a
// level the window already reported.
type windowCeiling struct {
	level float64
	set   bool
}

// windowRestarted reports whether e's percent scale began again relative to its
// same-plan predecessor prev. It adds the window_switch redefinition to the one
// shared windowRestartBetween predicate, which already expresses the
// re-derive-outranks-the-marker precedence.
func windowRestarted(e, prev *EdgeRecord) bool {
	return e.WindowSwitch || windowRestartBetween(prev, e)
}
