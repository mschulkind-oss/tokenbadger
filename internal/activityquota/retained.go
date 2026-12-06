package activityquota

import (
	"time"
)

// ReadRetained reads bounded historical projections without locks, credentials,
// directory creation or network requests. It never starts a sampler.
func ReadRetained(dir string, now time.Time) (Snapshot, History) {
	s := Initial("live", "unavailable")
	s.GeneratedAt = now.UTC()
	h := History{SchemaVersion: SchemaVersion, Mode: "live", GeneratedAt: now.UTC(), Observations: []Observation{}, Diagnostics: []Diagnostic{}}
	j, ok := safeJournal(dir)
	if !ok {
		return s, h
	}
	obs, err := j.replay(now)
	if err != nil {
		return s, h
	}
	states := map[string]*accountState{}
	order := []*accountState{}
	for i := range obs {
		o := &obs[i]
		st := states[o.AccountKey]
		if st == nil {
			st = &accountState{source: credentialSource{key: o.AccountKey, label: "Retained account"}}
			states[o.AccountKey] = st
			order = append(order, st)
		}
		st.latest = o
		if o.Status == "ok" {
			st.previous = st.current
			st.current = o
		}
	}
	s = makeSnapshot(now, order, j.diagnostics)
	s.Diagnostics = incrementDiagnostic(s.Diagnostics, "sampling-disabled")
	s.Retention.Truncated = j.truncated
	h.Observations = obs
	h.Truncated = j.truncated
	h.Diagnostics = s.Diagnostics
	return boundedProjection(s, h)
}
