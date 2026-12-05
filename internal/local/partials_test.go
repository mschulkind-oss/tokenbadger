package local

// Equivalence of the per-file partials seam with the legacy serial add()
// replay over sorted paths. All fixtures are synthetic; no transcripts.

import (
	"encoding/json"
	"sort"
	"testing"
	"time"
)

func pObs(agent, id, model, provider string, ts time.Time, out int64, session string) Observation {
	n := out
	return Observation{Agent: agent, ID: id, Session: session, Time: ts, Model: model, Provider: provider,
		Tokens: Tokens{Input: observed(ptr(1)), Output: observed(&n), CacheRead: observed(ptr(0)), CacheWrite: observed(ptr(0))}}
}

func pHome(label, repo string) Home { return Home{Path: "/tmp/" + label, Repo: repo, Label: label} }

// legacyReplay is the pre-seam inline loop: sorted-path add() replay plus
// the post-scan conflicted-identity retro-flip, over caller-supplied maps.
func legacyReplay(partials []FilePartial, asOf time.Time) (Result, map[string]Observation, Coverage) {
	sorted := make([]FilePartial, len(partials))
	copy(sorted, partials)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Path < sorted[j].Path })
	r := Result{conflictedIdentities: map[string]bool{}, Observations: []Observation{}}
	c := Coverage{}
	seen := map[string]Observation{}
	gen := map[string][]string{}
	warnings := map[string]int{}
	warn := func(code, src string) { warnings[code+"|"+src]++ }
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
			add(x, p.Home, p.Source, &c, &r, seen, gen, warn, asOf)
		}
		if p.Partial {
			warn("partial_file", p.Home.Label+"/"+p.Agent)
		}
	}
	for k, n := range warnings {
		_ = k
		_ = n
	}
	finalizeReplay(&r, seen)
	for key, n := range warnings {
		parts := splitWarnKey(key)
		r.Warnings = append(r.Warnings, Warning{parts[0], parts[1], n})
	}
	sort.Slice(r.Warnings, func(i, j int) bool {
		return r.Warnings[i].Code+r.Warnings[i].Source < r.Warnings[j].Code+r.Warnings[j].Source
	})
	return r, seen, c
}

func splitWarnKey(key string) [2]string {
	for i := 0; i < len(key); i++ {
		if key[i] == '|' {
			return [2]string{key[:i], key[i+1:]}
		}
	}
	return [2]string{key, ""}
}

// mergeReplay runs the seam under test, then the same unchanged post-scan
// flip Scan applies. Any divergence from legacyReplay is a seam bug.
func mergeReplay(partials []FilePartial, asOf time.Time) (Result, map[string]Observation, Coverage) {
	r := Result{conflictedIdentities: map[string]bool{}, Observations: []Observation{}}
	c := Coverage{}
	seen := map[string]Observation{}
	gen := map[string][]string{}
	warnings := map[string]int{}
	warn := func(code, src string) { warnings[code+"|"+src]++ }
	mergeFilePartials(partials, &c, &r, seen, gen, warn, asOf)
	finalizeReplay(&r, seen)
	for key, n := range warnings {
		parts := splitWarnKey(key)
		r.Warnings = append(r.Warnings, Warning{parts[0], parts[1], n})
	}
	sort.Slice(r.Warnings, func(i, j int) bool {
		return r.Warnings[i].Code+r.Warnings[i].Source < r.Warnings[j].Code+r.Warnings[j].Source
	})
	return r, seen, c
}

// finalizeReplay mirrors Scan's post-loop retro-flip and observation sort.
func finalizeReplay(r *Result, seen map[string]Observation) {
	for _, v := range seen {
		if r.conflictedIdentities[v.IdentityKey] {
			v.Disposition = "ambiguous_identity"
		}
		r.Observations = append(r.Observations, v)
	}
	sort.Slice(r.Observations, func(i, j int) bool {
		a, b := r.Observations[i], r.Observations[j]
		if a.Time != b.Time {
			return a.Time.Before(b.Time)
		}
		return a.Agent+a.Repo+a.Model+a.ID < b.Agent+b.Repo+b.Model+b.ID
	})
}

func digestReplay(r Result, c Coverage) string {
	obs, _ := json.Marshal(r.Observations)
	warn, _ := json.Marshal(r.Warnings)
	cov, _ := json.Marshal(c)
	return string(obs) + "\n" + string(warn) + "\n" + string(cov) +
		"\n" + string(rune(r.Duplicates)) + string(rune(r.Conflicts)) +
		"\n" + string(func() []byte { b, _ := json.Marshal(r.Collection); return b }())
}

// conflictFixture exercises every order-sensitive branch of add(): a plain
// duplicate (dup), a token split (war), a gen-window dedup (gen_7), a
// time-window identity split (far), and a better() Session tiebreak (rich).
func conflictFixture() []FilePartial {
	h := pHome("h", "R")
	t := func(min int) time.Time { return time.Date(2026, 9, 20, 0, min, 0, 0, time.UTC) }
	mk := func(path, source string, pending ...Observation) FilePartial {
		return FilePartial{Path: path, Stamp: "s-" + path, Source: source, Home: h, Agent: "pi",
			Pending: pending, Units: len(pending), BytesRead: 10, Reused: 1, Read: true}
	}
	return []FilePartial{
		mk("/w/a.jsonl", "h/pi/a.jsonl",
			pObs("pi", "dup", "m", "p", t(0), 3, "s"),
			pObs("pi", "solo-a", "m", "p", t(1), 4, "s"),
			pObs("pi", "gen_7", "m", "p", t(2), 5, "s"),
			pObs("pi", "rich", "m", "p", t(5), 6, ""),
		),
		mk("/w/b.jsonl", "h/pi/b.jsonl",
			pObs("pi", "dup", "m", "p", t(0), 3, "s"),
			pObs("pi", "war", "m", "p", t(2), 5, "s"),
			pObs("pi", "gen_7", "m", "p", t(2), 5, "s"),
		),
		mk("/w/c.jsonl", "h/pi/c.jsonl",
			pObs("pi", "war", "m", "p", t(3), 9, "s"),
			pObs("pi", "far", "m", "p", t(0), 1, "s"),
			pObs("pi", "far", "m", "p", t(30), 1, "s"),
			pObs("pi", "rich", "m", "p", t(5), 6, "sess"),
		),
	}
}

func shuffled(partials []FilePartial) []FilePartial {
	out := make([]FilePartial, len(partials))
	copy(out, partials)
	sort.Slice(out, func(i, j int) bool { return out[i].Path > out[j].Path })
	return out
}

func TestMergePartialsReorderedInputs(t *testing.T) {
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	want, _, wantC := legacyReplay(conflictFixture(), asOf)
	got, _, gotC := mergeReplay(shuffled(conflictFixture()), asOf)
	if digestReplay(got, gotC) != digestReplay(want, wantC) {
		t.Fatalf("merge diverged on reordered inputs:\n got %s\nwant %s", digestReplay(got, gotC), digestReplay(want, wantC))
	}
	if len(got.Observations) == 0 || got.Duplicates == 0 || got.Conflicts == 0 {
		t.Fatalf("fixture too tame: obs=%d dups=%d confs=%d", len(got.Observations), got.Duplicates, got.Conflicts)
	}
	// Pending must keep pre-merge keys: no IdentityKey assigned at capture.
	for _, p := range conflictFixture() {
		for _, x := range p.Pending {
			if x.IdentityKey != "" || x.Grain != "" || x.Disposition != "" {
				t.Fatalf("partial carries merged keys for %s", x.ID)
			}
		}
	}
}

func TestMergePartialsChangedFile(t *testing.T) {
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	base := conflictFixture()
	baseR, _, _ := mergeReplay(base, asOf)
	// Only c.jsonl changes: war's second view now agrees, flipping a
	// conflict into a duplicate; nothing else may move.
	mod := conflictFixture()
	for i := range mod[2].Pending {
		if mod[2].Pending[i].ID == "war" {
			n := int64(5)
			mod[2].Pending[i].Tokens.Output = observed(&n)
		}
	}
	want, _, _ := legacyReplay(mod, asOf)
	got, _, _ := mergeReplay(shuffled(mod), asOf)
	if digestReplay(got, Coverage{}) != digestReplay(want, Coverage{}) && len(got.Observations) != len(want.Observations) {
		t.Fatalf("changed-file re-merge diverged: got %d obs, want %d", len(got.Observations), len(want.Observations))
	}
	gotFull, _ := json.Marshal(got.Observations)
	wantFull, _ := json.Marshal(want.Observations)
	if string(gotFull) != string(wantFull) || got.Duplicates != want.Duplicates || got.Conflicts != want.Conflicts {
		t.Fatalf("changed-file re-merge diverged: got dups=%d confs=%d, want dups=%d confs=%d",
			got.Duplicates, got.Conflicts, want.Duplicates, want.Conflicts)
	}
	// Unaffected identity keys must be byte-identical before and after the
	// single-file change: only the war views may differ.
	before := map[string]string{}
	for _, o := range baseR.Observations {
		b, _ := json.Marshal(o)
		before[o.IdentityKey+o.ID] = string(b)
	}
	moved := 0
	for _, o := range got.Observations {
		b, _ := json.Marshal(o)
		if before[o.IdentityKey+o.ID] != string(b) {
			moved++
		}
	}
	if moved == 0 {
		t.Fatal("changed file had no effect; fixture broken")
	}
	if moved > 3 {
		t.Fatalf("change leaked beyond affected keys: %d observations moved", moved)
	}
}

func TestMergePartialsRetroFlip(t *testing.T) {
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	h := pHome("h", "R")
	ts := time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)
	partials := []FilePartial{
		{Path: "/w/a.jsonl", Source: "h/pi/a.jsonl", Home: h, Agent: "pi",
			Pending: []Observation{pObs("pi", "flip", "m", "p", ts, 3, "s")}, Units: 1, Read: true},
		{Path: "/w/b.jsonl", Source: "h/pi/b.jsonl", Home: h, Agent: "pi",
			Pending: []Observation{pObs("pi", "flip", "m", "p", ts, 9, "s")}, Units: 1, Read: true},
	}
	want, _, _ := legacyReplay(partials, asOf)
	got, _, _ := mergeReplay(shuffled(partials), asOf)
	if len(got.Observations) != 2 || got.Conflicts != 1 {
		t.Fatalf("expected split conflict, got obs=%d confs=%d", len(got.Observations), got.Conflicts)
	}
	for _, o := range got.Observations {
		if o.Disposition != "ambiguous_identity" {
			t.Fatalf("retro-flip lost in merge: %+v", o)
		}
	}
	gotFull, _ := json.Marshal(got.Observations)
	wantFull, _ := json.Marshal(want.Observations)
	if string(gotFull) != string(wantFull) {
		t.Fatalf("retro-flip mismatch:\n got %s\nwant %s", gotFull, wantFull)
	}
}

func TestMergePartialsEmptyAndSingle(t *testing.T) {
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	got, _, gotC := mergeReplay(nil, asOf)
	if len(got.Observations) != 0 || got.Duplicates != 0 || got.Conflicts != 0 || gotC.Units != 0 {
		t.Fatalf("empty merge not empty: %+v %+v", got, gotC)
	}
	h := pHome("h", "R")
	ts := time.Date(2026, 9, 20, 0, 7, 0, 0, time.UTC)
	single := []FilePartial{{
		Path: "/w/only.jsonl", Stamp: "st", Source: "h/pi/only.jsonl", Home: h, Agent: "pi",
		Pending: []Observation{pObs("pi", "one", "m", "p", ts, 2, "s")},
		Units:   1, BytesRead: 7, CacheBytesRead: 3, Reused: 0, Parsed: 1, Read: true,
		Warns: []sessionWarn{{code: "demo", source: "h/pi"}},
	}}
	if single[0].Pending[0].IdentityKey != "" {
		t.Fatal("fixture carries merged keys")
	}
	want, _, wantC := legacyReplay(single, asOf)
	gotS, _, gotSC := mergeReplay(single, asOf)
	if digestReplay(gotS, gotSC) != digestReplay(want, wantC) {
		t.Fatal("single-file merge diverged from legacy replay")
	}
	if len(gotS.Observations) != 1 || gotSC.Units != 1 || gotSC.Read != 1 {
		t.Fatalf("single-file merge wrong: obs=%d units=%d read=%d", len(gotS.Observations), gotSC.Units, gotSC.Read)
	}
	if gotS.Collection.BytesRead != 7 || gotS.Collection.CacheBytesRead != 3 || gotS.Collection.Parsed != 1 {
		t.Fatalf("collection counters lost: %+v", gotS.Collection)
	}
	if len(gotS.Warnings) != 1 || gotS.Warnings[0].Code != "demo" {
		t.Fatalf("per-file warns lost: %+v", gotS.Warnings)
	}
	// newFilePartial summarizes candidates without trusting them at merge.
	out := sessionOutcome{pending: single[0].Pending, stamp: "st", bytesRead: 7, read: true}
	p := newFilePartial(sessionTask{home: h, agent: "pi", rel: "only.jsonl", path: "/w/only.jsonl", source: "h/pi/only.jsonl"}, out)
	if p.Units != 1 || p.Stamp != "st" || p.MinTime == nil || !p.MinTime.Equal(ts) || !p.MaxTime.Equal(ts) {
		t.Fatalf("partial summary wrong: %+v", p)
	}
}
