package quota

import "math"

const bindingUsedPercentEpsilon = 1e-9

// SelectBindingWindow selects the quota window that is actually gating the
// user: the window with the highest UsedPercent among windows that carry a
// percent measurement (!NoPercent). Ties on UsedPercent (within 1e-9) are
// broken by longest positive WindowMinutes (0 sorts after positive durations),
// then by latest non-nil ResetsAt, then by lexicographically smallest Label.
//
// Returns (nil, false) when windows is empty or no window reports a percent.
func SelectBindingWindow(windows []QuotaWindow) (*QuotaWindow, bool) {
	var best QuotaWindow
	found := false
	for _, w := range windows {
		if w.NoPercent {
			continue
		}
		if !found || isBetterBindingWindow(w, best) {
			best = w
			found = true
		}
	}
	if !found {
		return nil, false
	}
	cp := best
	return &cp, true
}

func isBetterBindingWindow(cand, best QuotaWindow) bool {
	if math.Abs(cand.UsedPercent-best.UsedPercent) > bindingUsedPercentEpsilon {
		return cand.UsedPercent > best.UsedPercent
	}
	candPos := cand.WindowMinutes > 0
	bestPos := best.WindowMinutes > 0
	if candPos != bestPos {
		return candPos
	}
	if cand.WindowMinutes != best.WindowMinutes {
		return cand.WindowMinutes > best.WindowMinutes
	}
	if (cand.ResetsAt != nil) != (best.ResetsAt != nil) {
		return cand.ResetsAt != nil
	}
	if cand.ResetsAt != nil && !cand.ResetsAt.Equal(*best.ResetsAt) {
		return cand.ResetsAt.After(*best.ResetsAt)
	}
	return cand.Label < best.Label
}

// Binding returns the binding window for this snapshot. When BindingWindow is
// already populated (and reports a percent) it returns a copy of it; otherwise
// it selects the binding window from Windows via SelectBindingWindow. Returns
// nil if the snapshot is nil or has no percent-carrying windows.
func (s *QuotaSnapshot) Binding() *QuotaWindow {
	if s == nil {
		return nil
	}
	if s.BindingWindow != nil && !s.BindingWindow.NoPercent {
		cp := *s.BindingWindow
		return &cp
	}
	w, ok := SelectBindingWindow(s.Windows)
	if !ok {
		return nil
	}
	return w
}
