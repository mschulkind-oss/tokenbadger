package quota

import (
	"math"
	"sort"
	"time"
)

// Fabricated reset audit over the append-only edge log.
//
// A probe or config failure used to be recorded as a plausible
// used_percent=0 reading, so the tracker compared it against the last real
// reading and wrote a reset edge to 0% ("openrouter 83->0 is_reset=true",
// "openai-codex 100->0"). Ingest now refuses such a row as a comparison base
// (IsQuotaReading gates it), but the rows already written read as genuine
// resets to every consumer of the log. What separates them from a real reset is
// the reversal: a genuine window restart runs 0% -> the burn observed since,
// while a sentinel 0% springs back to the pre-reset percent on the next
// recorded observation.
//
// Two live shapes set the thresholds below. The 2026-10-16T01:51:44Z blip wrote
// 100->0 and 0->100 one poll apart (30.3s). The 2026-10-13T17:17:30Z config
// error wrote 83->0 and 0->85 separated by 2283.4s, because the no-reading rows
// in between append telemetry but no edge: the failure epoch is a hole in the
// edge log, not a poll interval. The pair window must therefore cover an epoch,
// and it is expressed as a multiple of the doctor's own failure threshold.
const (
	// FabricatedResetDriftPercent is the "approximately the pre-reset value"
	// tolerance in percentage points. Measured on the live log: the largest
	// spring-back drift is 2pp (openrouter 83->85, the burn that happened
	// during the 38m epoch), and the smallest deviation from a prior reading
	// above this tolerance is 6pp (muse-code 9->3), so 3pp sits inside that
	// gap. A collapse from a reading at or below the tolerance is not judged at
	// all: a genuine 2->0 restart burns to 1, which is numerically the same
	// shape as a spring-back.
	FabricatedResetDriftPercent = 3.0
	// FabricatedResetPairWindow bounds the span between the reset edge and its
	// recovery. The longest observed failure epoch is 2283.4s (2026-10-13,
	// 2.5x PlanHealthFailAfter), so 4x PlanHealthFailAfter covers an epoch with
	// margin while keeping the pair "the next observation", not any later
	// return to the old percent.
	FabricatedResetPairWindow = 4 * PlanHealthFailAfter
)

// FabricatedResetFinding is one reset-to-zero edge that reversed on the next
// recorded observation of the same plan.
type FabricatedResetFinding struct {
	Plan             string
	ResetEdgeID      string
	RecoveryEdgeID   string
	FromPercent      float64
	RecoveredPercent float64
	ResetAt          time.Time
	RecoveredAt      time.Time
	SpanSecs         float64
}

// CheckFabricatedResets reports every reset edge to 0% whose next recorded edge
// for the same plan restores the pre-reset percent. A pair is reported only
// when all of these hold, each one a live-observed shape:
//
//   - the collapsed reading was a real reading well above the drift tolerance
//     (a 2% plan's genuine restart burns to 1%, indistinguishable by value);
//   - the recovery starts at 0% and lands within FabricatedResetDriftPercent of
//     the pre-reset value, within FabricatedResetPairWindow;
//   - neither edge carries window_roll or window_switch (the percent was
//     re-measured against a different window, so its 0% is another window's
//     reading: the four antigravity 13->0->13 rows of 2026-10-15T21:11-21:25Z);
//   - the recovery does not carry gap_recovery (its delta accumulated over a
//     collection hole rather than over the next observation).
//
// The pair is judged on the canonical plan series (NormalizePlanID), so a reset
// recorded under an alias and its recovery under the registered id still pair
// up. Findings arrive oldest-first by reset instant.
func CheckFabricatedResets(edges []*EdgeRecord) []FabricatedResetFinding {
	byPlan := map[string][]*EdgeRecord{}
	for _, e := range edges {
		if e == nil {
			continue
		}
		byPlan[NormalizePlanID(e.Plan)] = append(byPlan[NormalizePlanID(e.Plan)], e)
	}

	planIDs := make([]string, 0, len(byPlan))
	for id := range byPlan {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)

	var out []FabricatedResetFinding
	for _, planID := range planIDs {
		group := byPlan[planID]
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].EndTime.Equal(group[j].EndTime) {
				return group[i].EndTime.Before(group[j].EndTime)
			}
			return group[i].StartTime.Before(group[j].StartTime)
		})

		for i, e := range group {
			if !isFabricatedResetCandidate(e) {
				continue
			}
			if i+1 >= len(group) {
				continue
			}
			recovery := group[i+1]
			if !recoversPreResetValue(e, recovery) {
				continue
			}
			out = append(out, FabricatedResetFinding{
				Plan:             planID,
				ResetEdgeID:      edgeRecordID(e),
				RecoveryEdgeID:   edgeRecordID(recovery),
				FromPercent:      e.FromPercent,
				RecoveredPercent: recovery.ToPercent,
				ResetAt:          e.EndTime,
				RecoveredAt:      recovery.EndTime,
				SpanSecs:         recovery.EndTime.Sub(e.EndTime).Seconds(),
			})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ResetAt.Equal(out[j].ResetAt) {
			return out[i].ResetAt.Before(out[j].ResetAt)
		}
		return out[i].Plan < out[j].Plan
	})
	return out
}

// isFabricatedResetCandidate reports whether e collapsed a real reading to 0%.
// The reading must have been above the drift tolerance, and the edge must not
// be a window redefinition.
func isFabricatedResetCandidate(e *EdgeRecord) bool {
	if e == nil || !e.IsReset || e.ToPercent != 0 || e.FromPercent <= FabricatedResetDriftPercent {
		return false
	}
	return !e.WindowRoll && !e.WindowSwitch
}

// recoversPreResetValue reports whether recovery is the same plan's next
// observation and restores the pre-reset percent.
func recoversPreResetValue(reset, recovery *EdgeRecord) bool {
	if recovery == nil || recovery.FromPercent != 0 {
		return false
	}
	if recovery.WindowRoll || recovery.WindowSwitch || recovery.GapRecovery {
		return false
	}
	span := recovery.EndTime.Sub(reset.EndTime)
	if span <= 0 || span > FabricatedResetPairWindow {
		return false
	}
	return math.Abs(recovery.ToPercent-reset.FromPercent) <= FabricatedResetDriftPercent
}
