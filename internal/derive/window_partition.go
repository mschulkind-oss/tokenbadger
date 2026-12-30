package derive

import (
	"fmt"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

// resetsAtWindowTolerance absorbs minor second-scale jitter in reported
// resets_at timestamps for the same quota window (matching quota.resetsAtDriftTolerance).
const resetsAtWindowTolerance = 2 * time.Minute

const (
	maxWindowDeltaPercent = 100.0
	windowDeltaEpsilon    = 1e-9
)

func validateWindowDeltaPercent(plan string, resetsAt *time.Time, totalDelta float64) error {
	if totalDelta <= maxWindowDeltaPercent+windowDeltaEpsilon {
		return nil
	}
	winLabel := "unknown resets_at"
	if resetsAt != nil {
		winLabel = resetsAt.UTC().Format(time.RFC3339)
	}
	deltaStr := fmt.Sprintf("%.1f%%", totalDelta)
	if totalDelta < 100.05 {
		deltaStr = fmt.Sprintf("%.4f%%", totalDelta)
	}
	if plan != "" {
		return fmt.Errorf("quota window for plan %q (resets_at=%s) has pooled delta %s exceeding 100%%", plan, winLabel, deltaStr)
	}
	return fmt.Errorf("quota window (resets_at=%s) has pooled delta %s exceeding 100%%", winLabel, deltaStr)
}

// EdgeWindow is a group of recorded edges belonging to a single quota reset window.
type EdgeWindow struct {
	Plan                string
	WindowSeries        bool
	WindowGroup         string
	HeadlineWindowLabel string
	WindowMinutes       int
	ResetsAt            *time.Time
	Edges               []*quota.EdgeRecord
}

// PartitionEdgesByWindow partitions recorded edges by plan and quota window
// (resets_at) so edges are never pooled across resets.
//
// Edges with non-nil ResetsAt are grouped by (normalized plan, resets_at)
// within resetsAtWindowTolerance. Legacy edges with nil ResetsAt are grouped
// per plan and split into a new window epoch whenever an IsReset, WindowRoll,
// or WindowSwitch edge follows at least one prior edge in the current epoch.
func PartitionEdgesByWindow(edges []*quota.EdgeRecord, planFilter string) []EdgeWindow {
	normFilter := quota.NormalizePlanID(planFilter)
	var filtered []*quota.EdgeRecord
	for _, e := range edges {
		if e == nil {
			continue
		}
		if normFilter != "" && quota.NormalizePlanID(e.Plan) != normFilter {
			continue
		}
		filtered = append(filtered, e)
	}
	if len(filtered) == 0 {
		return nil
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		if !filtered[i].EndTime.Equal(filtered[j].EndTime) {
			return filtered[i].EndTime.Before(filtered[j].EndTime)
		}
		if !filtered[i].StartTime.Equal(filtered[j].StartTime) {
			return filtered[i].StartTime.Before(filtered[j].StartTime)
		}
		return filtered[i].EdgeID < filtered[j].EdgeID
	})

	type nilWindowKey struct {
		plan                string
		windowSeries        bool
		windowGroup         string
		headlineWindowLabel string
		windowMinutes       int
	}
	var windows []*EdgeWindow
	nilIdxByPool := map[nilWindowKey]int{}

	for _, e := range filtered {
		planID := quota.NormalizePlanID(e.Plan)
		if e.ResetsAt != nil {
			matchedIdx := -1
			for i, w := range windows {
				if w.Plan == planID &&
					w.WindowSeries == e.WindowSeries &&
					w.WindowGroup == e.WindowGroup &&
					w.HeadlineWindowLabel == e.HeadlineWindowLabel &&
					w.WindowMinutes == e.WindowMinutes &&
					w.ResetsAt != nil &&
					sameResetsAtWindow(w.ResetsAt, e.ResetsAt) {
					matchedIdx = i
					break
				}
			}
			if matchedIdx < 0 {
				t := e.ResetsAt.UTC()
				windows = append(windows, &EdgeWindow{
					Plan:                planID,
					WindowSeries:        e.WindowSeries,
					WindowGroup:         e.WindowGroup,
					HeadlineWindowLabel: e.HeadlineWindowLabel,
					WindowMinutes:       e.WindowMinutes,
					ResetsAt:            &t,
				})
				matchedIdx = len(windows) - 1
			}
			windows[matchedIdx].Edges = append(windows[matchedIdx].Edges, e)
			continue
		}

		nk := nilWindowKey{
			plan:                planID,
			windowSeries:        e.WindowSeries,
			windowGroup:         e.WindowGroup,
			headlineWindowLabel: e.HeadlineWindowLabel,
			windowMinutes:       e.WindowMinutes,
		}
		idx, ok := nilIdxByPool[nk]
		if !ok {
			windows = append(windows, &EdgeWindow{
				Plan:                planID,
				WindowSeries:        e.WindowSeries,
				WindowGroup:         e.WindowGroup,
				HeadlineWindowLabel: e.HeadlineWindowLabel,
				WindowMinutes:       e.WindowMinutes,
			})
			idx = len(windows) - 1
			nilIdxByPool[nk] = idx
		}
		w := windows[idx]
		hadBurn := false
		for _, prev := range w.Edges {
			if quota.EdgeCountsAsConsumption(prev) || (!prev.IsReset && !prev.WindowRoll && !prev.WindowSwitch && prev.DeltaPercent > 0) {
				hadBurn = true
				break
			}
		}
		w.Edges = append(w.Edges, e)
		if hadBurn && (e.IsReset || e.WindowRoll || e.WindowSwitch) {
			delete(nilIdxByPool, nk)
		}
	}

	sort.SliceStable(windows, func(i, j int) bool {
		ti := windowSortTime(windows[i])
		tj := windowSortTime(windows[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return windows[i].Plan < windows[j].Plan
	})

	out := make([]EdgeWindow, len(windows))
	for i, w := range windows {
		out[i] = *w
	}
	return out
}

func sameResetsAtWindow(a, b *time.Time) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Equal(*b) {
		return true
	}
	diff := a.Sub(*b)
	if diff < 0 {
		diff = -diff
	}
	return diff <= resetsAtWindowTolerance
}

func windowSortTime(w *EdgeWindow) time.Time {
	if w.ResetsAt != nil {
		return *w.ResetsAt
	}
	if len(w.Edges) > 0 {
		return w.Edges[0].EndTime
	}
	return time.Time{}
}
