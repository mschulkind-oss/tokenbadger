package quota

// SelectBindingWindow selects the quota window that is actually gating the
// user: the window with the highest UsedPercent among windows that carry a
// percent measurement (!NoPercent). Ties on UsedPercent are broken by longest
// WindowMinutes (e.g., Weekly 7d at 100% gates the user longer than Session 5h
// at 100%), then by latest ResetsAt (with a non-nil ResetsAt beating nil).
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
	if cand.UsedPercent != best.UsedPercent {
		return cand.UsedPercent > best.UsedPercent
	}
	if cand.WindowMinutes != best.WindowMinutes {
		return cand.WindowMinutes > best.WindowMinutes
	}
	if cand.ResetsAt != nil && best.ResetsAt != nil {
		return cand.ResetsAt.After(*best.ResetsAt)
	}
	return cand.ResetsAt != nil && best.ResetsAt == nil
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
