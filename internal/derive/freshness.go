package derive

import "time"

// Staleness bounds (PA-7): the design names the state and one example
// (generations Oct 13 on a live mount) but no numbers. Display-only: a
// bound never changes a number.
const (
	BoundQuota           = 24 * time.Hour
	BoundGenerations     = 72 * time.Hour
	BoundSessionEvidence = 24 * time.Hour
)

// Source is one evidence source's newest record and its bound.
type Source struct {
	Name   string
	Newest *time.Time // nil = no records at all
	Bound  time.Duration
}

// Stale names a source the freshness strip must show as stale. The source
// is named, never rendered as a zero reading.
type Stale struct {
	Source     string     `json:"source"`
	Newest     *time.Time `json:"newest,omitempty"`
	BoundHours int        `json:"bound_hours"`
}

// Freshness returns the sources whose newest record is older than their
// bound, in input order. A source with no records is stale: there is
// nothing to show, which is not the same as zero usage.
func Freshness(asOf time.Time, sources []Source) []Stale {
	out := []Stale{}
	for _, s := range sources {
		bound := s.Bound
		if bound <= 0 {
			bound = BoundSessionEvidence
		}
		if s.Newest != nil && asOf.Sub(*s.Newest) <= bound {
			continue // fresh, including exactly at the bound
		}
		out = append(out, Stale{
			Source: s.Name, Newest: s.Newest,
			BoundHours: int(bound / time.Hour),
		})
	}
	return out
}

// PartialFromExit maps a collect exit status to the envelope's partial
// flag: exit 2 is partial or insufficient evidence, and a strip that shows
// a partial number as complete is the failure this exists to prevent.
func PartialFromExit(exit int) bool {
	return exit == 2
}
