package local

// Incremental-skip fixtures: stored per-file partials reuse for unchanged
// files. All fixtures are self-contained synthetics under t.TempDir(); they
// never touch the live corpus. They pin the skip contract in skip.go:
// stamp-gated reuse without reading the file, full sorted-path re-merge on
// change (retro-flips preserved), stale-stamp fallback to full parse, and
// --revalidate ignoring stored partials.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// skipCanonical reduces a Result to the stable accounting surface a skip
// rescan must reproduce bit-identically: observations (with merged keys and
// dispositions), units, duplicates, conflicts and token totals. Volatile
// counters (Reused/Parsed/PartialsReused), byte counts and timings are
// asserted separately by each fixture.
func skipCanonical(r Result) string {
	obs, _ := json.Marshal(r.Observations)
	tot := int64(0)
	for _, o := range r.Observations {
		if o.Tokens.Total.Value != nil {
			tot += *o.Tokens.Total.Value
		}
	}
	b, _ := json.Marshal(struct {
		Obs        json.RawMessage `json:"obs"`
		Units      int             `json:"units"`
		Dups       int             `json:"dups"`
		Confs      int             `json:"confs"`
		Total      int64           `json:"total"`
		Workflows  int             `json:"workflows"`
		SDKUnits   int             `json:"sdk"`
		Duplicates int             `json:"dups2"`
	}{Obs: obs, Units: len(r.Observations), Dups: r.Duplicates, Confs: r.Conflicts, Total: tot, Workflows: len(r.WorkflowAgents), SDKUnits: len(r.SDKObservations)})
	return string(b)
}

func skipFiles(t *testing.T, d string) (string, string) {
	t.Helper()
	a := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	b := filepath.Join(d, "pi/agent/sessions/b.jsonl")
	qaSession(t, a, "skip-a", 5, 7)
	qaSession(t, b, "skip-b", 11)
	return a, b
}

// A warm rescan reuses both partials without parsing: identical stable
// surface, Parsed/Reused at zero, PartialsReused counting the hits.
func TestSkipHitReusesWithoutParsing(t *testing.T) {
	d := t.TempDir()
	skipFiles(t, d)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, cache, false)
	if cold.Collection.Parsed != 2 || cold.Collection.PartialsReused != 0 {
		t.Fatalf("cold must parse both: %+v", cold.Collection)
	}
	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	if len(matches) != 2 {
		t.Fatalf("cold must store two sidecars, got %v", matches)
	}

	warm := qaScan(d, cache, false)
	if skipCanonical(warm) != skipCanonical(cold) {
		t.Fatalf("warm diverged from cold:\n got %s\nwant %s", skipCanonical(warm), skipCanonical(cold))
	}
	if warm.Collection.Parsed != 0 || warm.Collection.Reused != 0 {
		t.Fatalf("warm must parse/read nothing: %+v", warm.Collection)
	}
	if warm.Collection.PartialsReused != 2 {
		t.Fatalf("warm must reuse 2 partials: %+v", warm.Collection)
	}
	// Merged identity keys must be identical, not just the sorted rows:
	// key assignment happens at replay from thawed pre-merge candidates.
	got, _ := json.Marshal(warm.Observations)
	want, _ := json.Marshal(cold.Observations)
	if string(got) != string(want) {
		t.Fatalf("warm observations differ:\n got %s\nwant %s", got, want)
	}
}

// Changing one file re-merges only through fresh candidates for that file:
// the changed file parses, the other reuses, and the result matches a
// from-scratch cold scan exactly.
func TestSkipChangedFileRemerges(t *testing.T) {
	d := t.TempDir()
	a, _ := skipFiles(t, d)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, cache, false)
	if len(cold.Observations) != 3 {
		t.Fatalf("setup: want 3 observations, got %d", len(cold.Observations))
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("setup: want warm skip, got %+v", r.Collection)
	}

	qaSession(t, a, "skip-a", 5, 7, 13)
	mixed := qaScan(d, cache, false)
	if mixed.Collection.Parsed != 1 || mixed.Collection.PartialsReused != 1 {
		t.Fatalf("changed file must parse, other must reuse: %+v", mixed.Collection)
	}
	if len(mixed.Observations) != 4 {
		t.Fatalf("want 4 observations after append, got %d", len(mixed.Observations))
	}
	fresh := qaScan(d, filepath.Join(d, "cache2"), false)
	if skipCanonical(mixed) != skipCanonical(fresh) {
		t.Fatalf("mixed diverged from fresh cold scan:\n got %s\nwant %s", skipCanonical(mixed), skipCanonical(fresh))
	}
	got, _ := json.Marshal(mixed.Observations)
	want, _ := json.Marshal(fresh.Observations)
	if string(got) != string(want) {
		t.Fatalf("mixed observations differ from fresh:\n got %s\nwant %s", got, want)
	}
}

// Conflicting views of one identity across files must keep their
// ambiguous_identity retro-flip through a skip rescan.
func TestSkipRetroFlipPreserved(t *testing.T) {
	d := t.TempDir()
	a := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	b := filepath.Join(d, "pi/agent/sessions/b.jsonl")
	qaSession(t, a, "flip", 5)
	qaSession(t, b, "flip", 9)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, cache, false)
	if cold.Conflicts != 1 || len(cold.Observations) != 2 {
		t.Fatalf("setup: want split conflict, got confs=%d obs=%d", cold.Conflicts, len(cold.Observations))
	}
	for _, o := range cold.Observations {
		if o.Disposition != "ambiguous_identity" {
			t.Fatalf("setup: cold retro-flip missing: %+v", o)
		}
	}
	warm := qaScan(d, cache, false)
	if warm.Collection.PartialsReused != 2 {
		t.Fatalf("setup: want skip hits, got %+v", warm.Collection)
	}
	if skipCanonical(warm) != skipCanonical(cold) {
		t.Fatalf("warm lost the retro-flip:\n got %s\nwant %s", skipCanonical(warm), skipCanonical(cold))
	}
	for _, o := range warm.Observations {
		if o.Disposition != "ambiguous_identity" {
			t.Fatalf("warm retro-flip missing: %+v", o)
		}
	}
}

// A sidecar whose stamp no longer matches falls back to a full parse with
// correct numbers and rewrites the sidecar; a corrupt sidecar does the same.
func TestSkipStaleStampFallsBack(t *testing.T) {
	d := t.TempDir()
	a, _ := skipFiles(t, d)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, cache, false)
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("setup: want warm skip, got %+v", r.Collection)
	}

	// Same-size rewrite with restored mtime: ctime distinguishes the stamp,
	// so the sidecar goes stale and the file reparses with new numbers.
	st, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	oldMtime := st.ModTime()
	before, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	qaSession(t, a, "skip-c", 6, 8)
	after, err := os.ReadFile(a)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != len(after) {
		t.Fatalf("fixture must be same-size: %d vs %d", len(before), len(after))
	}
	if err := os.Chtimes(a, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}
	stale := qaScan(d, cache, false)
	if stale.Collection.Parsed != 1 || stale.Collection.PartialsReused != 1 {
		t.Fatalf("stale stamp must reparse one file: %+v", stale.Collection)
	}
	if reflect.DeepEqual(qaCanonical(stale), qaCanonical(cold)) {
		t.Fatal("stale stamp served old numbers")
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("rewritten sidecar must hit again, got %+v", r.Collection)
	}

	// Corrupt sidecars (bad JSON, wrong version) fall back the same way.
	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	for _, m := range matches {
		if err := os.WriteFile(m, []byte("not json{"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	corrupt := qaScan(d, cache, false)
	// A partial miss falls through to the v8 line cache: no partial
	// reuse, but line hits and correct numbers. The miss reparses then
	// rewrite the sidecars, so the follow-up hits again (self-healing).
	if corrupt.Collection.PartialsReused != 0 || corrupt.Collection.Reused != 2 {
		t.Fatalf("corrupt sidecars must miss partials: %+v", corrupt.Collection)
	}
	if skipCanonical(corrupt) != skipCanonical(qaScan(d, cache, false)) {
		t.Fatal("corrupt fallback produced wrong numbers")
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("fallback must rewrite sidecars, got %+v", r.Collection)
	}
}

// --revalidate ignores stored partials, parses everything, and reports the
// same stable surface.
func TestSkipRevalidateIgnoresPartials(t *testing.T) {
	d := t.TempDir()
	skipFiles(t, d)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, cache, false)
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("setup: want warm skip, got %+v", r.Collection)
	}
	reval := qaScan(d, cache, true)
	if reval.Collection.Parsed != 2 || reval.Collection.PartialsReused != 0 || reval.Collection.Reused != 0 {
		t.Fatalf("revalidate must parse all, reuse nothing: %+v", reval.Collection)
	}
	if skipCanonical(reval) != skipCanonical(cold) {
		t.Fatalf("revalidate diverged:\n got %s\nwant %s", skipCanonical(reval), skipCanonical(cold))
	}
}

// Stored partials are Since-scoped: a scan under a different Since bound
// must not reuse candidates filtered by another bound.
func TestSkipSinceMismatchFallsBack(t *testing.T) {
	d := t.TempDir()
	skipFiles(t, d)
	cache := filepath.Join(d, "cache")

	sinceScan := func(since time.Time) Result {
		return Scan(Options{
			Homes:      []Home{{Path: d, Label: "fixture"}},
			NoDefaults: true,
			CacheDir:   cache,
			Since:      since,
		})
	}
	bound := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	first := sinceScan(bound)
	if first.Collection.Parsed != 2 {
		t.Fatalf("setup: want cold parse, got %+v", first.Collection)
	}
	if r := sinceScan(bound); r.Collection.PartialsReused != 2 {
		t.Fatalf("same Since must hit, got %+v", r.Collection)
	}
	other := sinceScan(time.Time{})
	// A partial miss falls through to the normal parse path, which still
	// uses the v8 line cache: no partial reuse, but line hits, and the
	// same observations a fresh parse would produce.
	if other.Collection.PartialsReused != 0 || other.Collection.Reused != 2 {
		t.Fatalf("different Since must miss partials: %+v", other.Collection)
	}
	if len(other.Observations) != len(first.Observations) {
		t.Fatalf("Since fallback changed units: %d vs %d", len(other.Observations), len(first.Observations))
	}
}

// Freeze/thaw must be lossless, including the json:"-" matching keys (ID,
// Session) that a naive marshal would drop.
func TestSkipObservationRoundTrip(t *testing.T) {
	ts := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	perf := &Performance{Schema: 1, Provenance: "p", DecodeRate: ptrFloat(19.8)}
	tok := &TokStats{Schema: 1, Provenance: "t", WaitMS: ptr(12)}
	lvl := "high"
	x := pObs("pi", "gen_7", "m", "openrouter", ts, 42, "sess-1")
	x.Performance = perf
	x.TokStats = tok
	premium := 3.0
	x.Premium = &premium
	x.Steps = ptr(4)
	x.MeteredResponses = ptr(2)
	s := "1.5"
	x.ActualUSD = &s
	x.ActualUSDSource = ActualUSDSourceProviderRawCost
	x.RequestedSettings = &RequestedSettings{ThinkingLevel: &lvl, Provenance: "p", Status: "s", Reason: nil, SettingsEntryKey: nil, Ancestry: "a"}
	x.MessageRequestedThinkingLevel = &MessageThinking{Value: &lvl, Provenance: "p"}
	if got := thawObservation(freezeObservation(x)); !reflect.DeepEqual(got, x) {
		t.Fatalf("round trip lost fields:\n got %+v\nwant %+v", got, x)
	}
	empty := Observation{}
	if got := thawObservation(freezeObservation(empty)); !reflect.DeepEqual(got, empty) {
		t.Fatalf("empty round trip diverged: %+v", got)
	}
}

// TestSkipStoredObservationMirrorsObservation is the mechanical drift guard:
// every Observation field must be stored in storedObservation or explicitly
// allowlisted below. Adding a field to Observation fails this test until the
// author stores it or justifies not storing it here.
func TestSkipStoredObservationMirrorsObservation(t *testing.T) {
	// Allowlist: intentionally unstored fields, each justified.
	// IdentityKey, Disposition, SourceKind, Grain, Repo, Home, Source are
	// merge-assigned by add() at replay from the current task's Home/Source
	// (see storedObservation comment); storing them would freeze stale
	// merge output. Steps/MeteredResponses are stored (cheap *int64), even
	// though today only the gemini brain path sets them and that path does
	// not flow through session tasks, so a future session-task producer
	// cannot silently lose them.
	allowlist := map[string]bool{
		"IdentityKey": true, "Disposition": true, "SourceKind": true,
		"Grain": true, "Repo": true, "Home": true, "Source": true,
	}
	stored := map[string]bool{}
	st := reflect.TypeOf(storedObservation{})
	for i := 0; i < st.NumField(); i++ {
		stored[st.Field(i).Name] = true
	}
	ot := reflect.TypeOf(Observation{})
	for i := 0; i < ot.NumField(); i++ {
		name := ot.Field(i).Name
		if !stored[name] && !allowlist[name] {
			t.Errorf("Observation.%s is neither stored in storedObservation nor allowlisted with justification", name)
		}
	}
	for name := range stored {
		if _, ok := ot.FieldByName(name); !ok {
			t.Errorf("storedObservation.%s has no Observation counterpart", name)
		}
	}
	for name := range allowlist {
		if stored[name] {
			t.Errorf("Observation.%s is both stored and allowlisted", name)
		}
		if _, ok := ot.FieldByName(name); !ok {
			t.Errorf("allowlisted Observation.%s does not exist", name)
		}
	}
}

// Actual USD value and its provenance survive both warm cache paths: a
// partial-sidecar hit (freeze/thaw) and a line-cache hit (re-extraction from
// the preserved usage projection).
func TestSkipActualUSDProvenanceRoundTrip(t *testing.T) {
	d := t.TempDir()
	cache := filepath.Join(d, "cache")
	line := `{"type":"session","id":"s"}` + "\n" +
		`{"type":"message","id":"raw","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","responseId":"gen_raw","model":"m","provider":"openrouter","usage":{"input":10,"output":20,"provider":{"raw":{"cost":0.00063653352}},"cost":{"total":0.000649524}}}}` + "\n" +
		`{"type":"message","id":"fallback","timestamp":"2026-10-02T00:00:01Z","message":{"role":"assistant","responseId":"gen_fallback","model":"m","provider":"deepseek","usage":{"input":10,"output":20,"cost":{"total":0.001981422}}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)

	want := map[string]string{
		"openrouter": ActualUSDSourceProviderRawCost,
		"deepseek":   ActualUSDSourceUsageCostTotal,
	}
	check := func(label string, r Result) {
		t.Helper()
		if len(r.Observations) != 2 {
			t.Fatalf("%s: want 2 observations, got %+v", label, r.Observations)
		}
		for _, o := range r.Observations {
			if o.ActualUSD == nil || o.ActualUSDSource != want[o.Provider] {
				t.Fatalf("%s: %s lost actual USD provenance: %+v", label, o.Provider, o)
			}
		}
	}

	cold := qaScan(d, cache, false)
	check("cold", cold)
	warm := qaScan(d, cache, false)
	if warm.Collection.PartialsReused != 1 {
		t.Fatalf("warm: want partial hit, got %+v", warm.Collection)
	}
	check("partial hit", warm)

	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	if len(matches) != 1 {
		t.Fatalf("want one sidecar, got %v", matches)
	}
	if err := os.Remove(matches[0]); err != nil {
		t.Fatal(err)
	}
	lineWarm := qaScan(d, cache, false)
	if lineWarm.Collection.PartialsReused != 0 || lineWarm.Collection.Reused != 1 {
		t.Fatalf("line-cache hit: want line reuse without partial, got %+v", lineWarm.Collection)
	}
	check("line cache hit", lineWarm)
}

// A pre-provenance sidecar (older sessionCacheVersion, no actual_usd_source)
// must not thaw into a sourced observation: the scan reparses and rewrites it
// with the current provenance.
func TestSkipStaleSidecarWithoutActualUSDSourceReparses(t *testing.T) {
	d := t.TempDir()
	cache := filepath.Join(d, "cache")
	line := `{"type":"session","id":"s"}` + "\n" + `{"type":"message","id":"msg1","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","responseId":"gen_1","model":"m","provider":"openrouter","usage":{"input":10,"output":20,"provider":{"raw":{"cost":0.00063653352}},"cost":{"total":0.000649524}}}}` + "\n"
	put(t, d, "pi/agent/sessions/s.jsonl", line)
	qaScan(d, cache, false)

	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	if len(matches) != 1 {
		t.Fatalf("want one sidecar, got %v", matches)
	}
	b, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	var s storedPartial
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	s.SessionCacheVersion = sessionCacheVersion - 1
	for i := range s.Pending {
		s.Pending[i].ActualUSDSource = ""
	}
	b, _ = json.Marshal(s)
	if err := os.WriteFile(matches[0], b, 0600); err != nil {
		t.Fatal(err)
	}

	stale := qaScan(d, cache, false)
	if stale.Collection.PartialsReused != 0 || stale.Collection.Reused != 1 {
		t.Fatalf("stale sidecar must miss and fall through to the line cache: %+v", stale.Collection)
	}
	if len(stale.Observations) != 1 || stale.Observations[0].ActualUSDSource != ActualUSDSourceProviderRawCost {
		t.Fatalf("stale sidecar thawed without provenance: %+v", stale.Observations)
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 1 {
		t.Fatalf("rewritten sidecar must hit, got %+v", r.Collection)
	} else if len(r.Observations) != 1 || r.Observations[0].ActualUSDSource != ActualUSDSourceProviderRawCost {
		t.Fatalf("rewritten sidecar lost provenance: %+v", r.Observations)
	}
}

func TestSkipSessionCacheVersionMismatchFallsBack(t *testing.T) {
	d := t.TempDir()
	skipFiles(t, d)
	cache := filepath.Join(d, "cache")
	qaScan(d, cache, false)
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("setup: want warm skip, got %+v", r.Collection)
	}
	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	if len(matches) != 2 {
		t.Fatalf("setup: want 2 sidecars, got %v", matches)
	}
	for _, m := range matches {
		b, err := os.ReadFile(m)
		if err != nil {
			t.Fatal(err)
		}
		var s storedPartial
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		s.SessionCacheVersion = sessionCacheVersion + 1
		b, _ = json.Marshal(s)
		if err := os.WriteFile(m, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Mismatch falls through to the v8 line cache and rewrites sidecars
	// stamped with the running version, so the follow-up hits again.
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 0 || r.Collection.Reused != 2 {
		t.Fatalf("version mismatch must miss partials: %+v", r.Collection)
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 2 {
		t.Fatalf("rewritten sidecars must hit, got %+v", r.Collection)
	}
}

// BytesRead on a partial hit is the stamp-time source size, even when the
// sidecar was (re)written by a scan seeded from a line-cache hit (whose
// parse-time BytesRead is 0).
func TestSkipBytesReadStableAfterLineCacheSeededStore(t *testing.T) {
	d := t.TempDir()
	skipFiles(t, d)
	cache := filepath.Join(d, "cache")
	cold := qaScan(d, cache, false)
	if cold.Collection.BytesRead == 0 {
		t.Fatalf("setup: cold BytesRead must be nonzero: %+v", cold.Collection)
	}
	matches, _ := filepath.Glob(filepath.Join(cache, "*-partial.json"))
	for _, m := range matches {
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
	if r := qaScan(d, cache, false); r.Collection.Reused != 2 || r.Collection.PartialsReused != 0 {
		t.Fatalf("setup: want line-cache warm scan, got %+v", r.Collection)
	}
	warm := qaScan(d, cache, false)
	if warm.Collection.PartialsReused != 2 {
		t.Fatalf("want partial hits, got %+v", warm.Collection)
	}
	if warm.Collection.BytesRead != cold.Collection.BytesRead {
		t.Fatalf("partial-hit BytesRead = %d, want stamp-time source size %d", warm.Collection.BytesRead, cold.Collection.BytesRead)
	}
}

func TestSkipOversizedPartialNotStored(t *testing.T) {
	d := t.TempDir()
	cache := filepath.Join(d, "cache")
	if err := os.MkdirAll(cache, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(d, "big.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	big := Observation{ID: strings.Repeat("x", int(partialLoadCap)+1)}
	storePartial(cache, time.Time{}, FilePartial{Path: path, Stamp: "stamp", Pending: []Observation{big}})
	if _, err := os.Stat(partialCachePath(cache, path)); !os.IsNotExist(err) {
		t.Fatalf("oversized sidecar must not be stored, stat err=%v", err)
	}
}

func ptrFloat(f float64) *float64 { return &f }
