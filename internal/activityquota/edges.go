package activityquota

import (
	"math"
	"slices"
	"sort"
	"time"
)

func compareWindows(previous, current []Window, deltaAllowed bool) []Edge {
	old := make(map[string]Window, len(previous))
	now := make(map[string]Window, len(current))
	for _, w := range previous {
		old[w.ID] = w
	}
	for _, w := range current {
		now[w.ID] = w
	}
	ids := make([]string, 0, len(old)+len(now))
	seen := map[string]bool{}
	for id := range old {
		ids = append(ids, id)
		seen[id] = true
	}
	for id := range now {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	var edges []Edge
	for _, id := range ids {
		a, had := old[id]
		b, has := now[id]
		if !had {
			edges = append(edges, edge(id, "window_added", nil))
			continue
		}
		if !has {
			edges = append(edges, edge(id, "window_removed", nil))
			continue
		}
		if !sameFloat(a.UtilizationPercent, b.UtilizationPercent) || !sameFloat(a.AllowancePercentOfWeekly, b.AllowancePercentOfWeekly) || !sameFloat(a.UsedPercentOfWeekly, b.UsedPercentOfWeekly) {
			var delta *float64
			if deltaAllowed && !sameFloat(a.UtilizationPercent, b.UtilizationPercent) && a.UtilizationPercent != nil && b.UtilizationPercent != nil && a.ResetsAt != nil && b.ResetsAt != nil && math.Abs(a.ResetsAt.Sub(*b.ResetsAt).Seconds()) <= 1 {
				d := *b.UtilizationPercent - *a.UtilizationPercent
				delta = &d
			}
			edges = append(edges, edge(id, "usage_changed", delta))
		}
		if a.ResetsAt != nil && b.ResetsAt != nil && math.Abs(a.ResetsAt.Sub(*b.ResetsAt).Seconds()) > 1 {
			edges = append(edges, edge(id, "reset_changed", nil))
		}
		if !sameFloat(a.Limit, b.Limit) || !sameFloat(a.Remaining, b.Remaining) || !sameString(a.Unit, b.Unit) || !sameReported(a.Reported, b.Reported) {
			edges = append(edges, edge(id, "limit_changed", nil))
		}
		if !sameBool(a.Available, b.Available) {
			edges = append(edges, edge(id, "availability_changed", nil))
		}
	}
	sortEdges(edges)
	return edges
}
func sortEdges(edges []Edge) {
	sort.Slice(edges, func(i, j int) bool {
		a, b := "", ""
		if edges[i].WindowID != nil {
			a = *edges[i].WindowID
		}
		if edges[j].WindowID != nil {
			b = *edges[j].WindowID
		}
		if a != b {
			return a < b
		}
		return edges[i].Kind < edges[j].Kind
	})
}

func edge(id, kind string, delta *float64) Edge {
	return Edge{WindowID: &id, Kind: kind, UtilizationDelta: delta}
}
func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func sameBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
func sameReported(a, b *ReportedAmounts) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameFloat(a.LimitDollars, b.LimitDollars) && sameFloat(a.UsedDollars, b.UsedDollars) && sameFloat(a.RemainingDollars, b.RemainingDollars)
}
func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func normalizedWindows(input []Window) []Window {
	out := append([]Window(nil), input...)
	sort.Slice(out, func(i, j int) bool { return windowBefore(out[i].ID, out[j].ID) })
	for i := range out {
		if out[i].ResetsAt != nil {
			t := out[i].ResetsAt.UTC()
			out[i].ResetsAt = &t
		}
	}
	return out
}

func timePtr(t time.Time) *time.Time { t = t.UTC(); return &t }
