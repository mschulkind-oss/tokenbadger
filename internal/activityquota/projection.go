package activityquota

import "encoding/json"

// boundedProjection limits wire projections only; retained journals are untouched.
func boundedProjection(s Snapshot, h History) (Snapshot, History) {
	var clipped bool
	s.Diagnostics, clipped = boundedDiagnostics(s.Diagnostics)
	s.Retention.Truncated = s.Retention.Truncated || clipped
	h.Diagnostics, clipped = boundedDiagnostics(h.Diagnostics)
	h.Truncated = h.Truncated || clipped
	if len(s.Accounts) > 256 {
		s.Accounts = append([]Account(nil), s.Accounts[len(s.Accounts)-256:]...)
		s.Retention.Truncated = true
		s.Diagnostics = incrementDiagnostic(s.Diagnostics, "snapshot-limit")
	}
	b, err := json.Marshal(h)
	if err != nil || len(b) > maxHistoryBytes {
		h.Truncated = true
		h.Diagnostics = incrementDiagnostic(h.Diagnostics, "history-response-limit")
		s.Retention.Truncated = true
		for len(h.Observations) > 0 {
			h.Observations = append([]Observation(nil), h.Observations[max(1, len(h.Observations)/2):]...)
			b, err = json.Marshal(h)
			if err == nil && len(b) <= maxHistoryBytes {
				break
			}
		}
	}
	b, err = json.Marshal(s)
	if err != nil || len(b) > maxSnapshotBytes {
		s.Retention.Truncated = true
		s.Diagnostics = incrementDiagnostic(s.Diagnostics, "snapshot-limit")
		// Retain a bounded subset of accounts and useful evidence rather than
		// replacing the entire response with an empty unavailable projection.
		for len(s.Accounts) > 0 {
			s.Accounts = append([]Account(nil), s.Accounts[max(1, len(s.Accounts)/2):]...)
			b, err = json.Marshal(s)
			if err == nil && len(b) <= maxSnapshotBytes {
				break
			}
		}
	}
	return s, h
}
