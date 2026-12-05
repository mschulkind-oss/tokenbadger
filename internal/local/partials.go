package local

// Per-file partials: the seam that will let later work skip unchanged files.
//
// A FilePartial is the complete, self-contained output of parsing one
// session file: candidate observations with pre-merge identity keys (ID as
// emitted by the consume path, IdentityKey unset — both are assigned by
// add() at merge time), plus per-file counters (candidate units, min/max
// candidate time, bytes) and diagnostics. The merge step
// (mergeFilePartials) replays partials in sorted path order through the
// existing serial add() dedup state, reproducing exactly what today's
// serial add() replay over sorted paths produces: first-wins-in-sorted-path
// order, gen conflict windows, better() tiebreaks, markRequestConflict
// retro-flips (applied by the caller's post-scan flip over
// conflictedIdentities, unchanged), and the coverage First/Last/Units fold.
//
// Per-file Units/Min/Max here describe CANDIDATES, not merged output:
// merged Units/First/Last are recomputed by the add() replay and must never
// be derived from these pre-merge summaries.

import (
	"sort"
	"time"
)

// FilePartial is one file's parse output, ready for deterministic merge.
type FilePartial struct {
	Path   string
	Stamp  string
	Source string
	Home   Home
	Agent  string
	// Pending holds candidate observations with pre-merge keys: ID as
	// emitted, IdentityKey unset, add()-assigned fields (Grain,
	// SourceKind, Repo, Home, Source, Disposition) not yet applied.
	Pending []Observation
	// Units counts candidate observations (len(Pending)); merged units
	// come from the add() replay, never from this field.
	Units                     int
	MinTime, MaxTime          *time.Time
	Rejected                  int
	Warns                     []sessionWarn
	BytesRead, CacheBytesRead int64
	Reused, Parsed            int
	Read, Partial             bool
}

// newFilePartial captures a sessionTask outcome as a merge-ready partial.
// The pending slice is shared with the outcome, never mutated here: add()
// mutates only its own copies at merge time.
func newFilePartial(t sessionTask, out sessionOutcome) FilePartial {
	p := FilePartial{
		Path:           t.path,
		Stamp:          out.stamp,
		Source:         t.source,
		Home:           t.home,
		Agent:          t.agent,
		Pending:        out.pending,
		Units:          len(out.pending),
		Rejected:       out.rejected,
		Warns:          out.warns,
		BytesRead:      out.bytesRead,
		CacheBytesRead: out.cacheBytesRead,
		Reused:         out.reused,
		Parsed:         out.parsed,
		Read:           out.read,
		Partial:        out.partial,
	}
	for i, x := range p.Pending {
		tm := x.Time
		if tm.IsZero() {
			continue
		}
		if p.MinTime == nil || tm.Before(*p.MinTime) {
			t := p.Pending[i].Time
			p.MinTime = &t
		}
		if p.MaxTime == nil || tm.After(*p.MaxTime) {
			t := p.Pending[i].Time
			p.MaxTime = &t
		}
	}
	return p
}

// mergeFilePartials replays partials through the existing serial add()
// dedup state in sorted path order. Callers may pass partials in any order;
// the sort makes the replay identical to the legacy discovery-order loop.
// Coverage Units/First/Last, Duplicates/Conflicts, identity-conflict warns,
// and the partial_file flag fold exactly as the inline loop did.
func mergeFilePartials(partials []FilePartial, c *Coverage, r *Result, seen map[string]Observation, gen map[string][]string, warn func(string, string), asOf time.Time) {
	sorted := make([]FilePartial, len(partials))
	copy(sorted, partials)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	for _, p := range sorted {
		r.Collection.BytesRead += p.BytesRead
		r.Collection.CacheBytesRead += p.CacheBytesRead
		r.Collection.Reused += p.Reused
		r.Collection.Parsed += p.Parsed
		if p.Read {
			c.Read++
		}
		c.Rejected += p.Rejected
		for _, w := range p.Warns {
			warn(w.code, w.source)
		}
		for _, x := range p.Pending {
			add(x, p.Home, p.Source, c, r, seen, gen, warn, asOf)
		}
		if p.Partial {
			warn("partial_file", p.Home.Label+"/"+p.Agent)
		}
	}
}
