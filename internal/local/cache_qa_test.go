package local

// Incremental-cache correctness fixtures for the ship gate.
//
// All fixtures are self-contained synthetics under t.TempDir(). They never
// touch the live corpus. They pin the stat-fingerprint contract in
// internal/local/cache.go: dev+ino+size+mtime-ns+ctime must distinguish
// rewrites, and any stamp mismatch must reparse rather than serve stale
// numbers. If a fixture below fails, that is a finding about prod code;
// these tests must not be "fixed" by weakening the assertions.

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

const qaHeader = `{"type":"session","id":"s"}` + "\n"

func qaMsg(id string, output int) string {
	return fmt.Sprintf(`{"type":"message","id":"%s","timestamp":"2026-10-02T00:00:00Z","message":{"role":"assistant","model":"m","provider":"p","responseId":"%s","usage":{"input":1,"output":%d,"cacheRead":0,"cacheWrite":0}}}`+"\n", id, id, output)
}

func qaSession(t *testing.T, path, id string, outputs ...int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	body := qaHeader
	for i, n := range outputs {
		body += qaMsg(fmt.Sprintf("%s-%d", id, i), n)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func qaScan(home, cache string, revalidate bool) Result {
	return Scan(Options{
		Homes:      []Home{{Path: home, Label: "fixture"}},
		NoDefaults: true,
		CacheDir:   cache,
		Revalidate: revalidate,
	})
}

func qaOutputs(r Result) []int64 {
	var out []int64
	for _, o := range r.Observations {
		if o.Tokens.Output.Value == nil {
			continue
		}
		out = append(out, *o.Tokens.Output.Value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// qaCanonical reduces a Result to the additive accounting surface the parity
// harness compares: observation count plus sorted per-observation token
// vectors. Counters (Reused/Parsed), byte counts and timings are compared
// separately by each fixture.
func qaCanonical(r Result) []string {
	var rows []string
	for _, o := range r.Observations {
		val := func(t Token) string {
			if t.Value == nil {
				return "?"
			}
			return fmt.Sprint(*t.Value)
		}
		rows = append(rows, fmt.Sprintf("%s|%s|%s|%s|in=%s|out=%s|cr=%s|cw=%s|rs=%s|disp=%s",
			o.Agent, o.Model, o.Provider, o.Time.UTC().Format("2006-01-02T15:04:05Z"),
			val(o.Tokens.Input), val(o.Tokens.Output), val(o.Tokens.CacheRead),
			val(o.Tokens.CacheWrite), val(o.Tokens.Reasoning), o.Disposition))
	}
	sort.Strings(rows)
	return rows
}

// TestCacheQASameSizeSameMtimeRewriteReparses proves a same-byte-length
// rewrite with different content is never served stale from cache. The mtime
// is restored with Chtimes so size+mtime collide with the cached stamp; only
// ctime (unforgeable without clock control) distinguishes the rewrite. The
// scan must reparse and report the NEW numbers.
func TestCacheQASameSizeSameMtimeRewriteReparses(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	qaSession(t, p, "qa-one", 12)
	cache := filepath.Join(d, "cache")
	if r := qaScan(d, cache, false); len(r.Observations) != 1 {
		t.Fatalf("setup: want 1 observation, got %+v", r)
	}
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 1 || r.Collection.Reused != 0 || r.Collection.Parsed != 0 {
		t.Fatalf("setup: want warm partial reuse, got %+v", r.Collection)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	oldMtime := st.ModTime()
	// Same-length ids ("qa-one" vs "qa-two") and same-width outputs keep the
	// byte length identical so size+mtime both collide after Chtimes.
	body, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	qaSession(t, p, "qa-two", 34)
	rewritten, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != len(rewritten) {
		t.Fatalf("fixture must be same-size: %d vs %d", len(body), len(rewritten))
	}
	if err := os.Chtimes(p, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}
	r := qaScan(d, cache, false)
	if r.Collection.Reused != 0 || r.Collection.Parsed != 1 {
		t.Fatalf("same-size same-mtime rewrite must reparse, got %+v", r.Collection)
	}
	if got := qaOutputs(r); !reflect.DeepEqual(got, []int64{34}) {
		t.Fatalf("stale cache reuse: want [34], got %v", got)
	}
}

// TestCacheQADeleteRecreateCollidingStats does not silently reuse. The file is
// deleted and recreated with identical byte length and a restored mtime, so a
// stat-only cache keyed without ctime/ino could collide. The scan must report
// the recreated content, whether or not the filesystem recycled the inode.
func TestCacheQADeleteRecreateCollidingStats(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	qaSession(t, p, "qa-one", 12)
	cache := filepath.Join(d, "cache")
	if r := qaScan(d, cache, false); len(r.Observations) != 1 {
		t.Fatalf("setup: want 1 observation, got %+v", r)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	oldMtime, oldSize := st.ModTime(), st.Size()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	qaSession(t, p, "qa-two", 34)
	if st, err := os.Stat(p); err != nil || st.Size() != oldSize {
		t.Fatalf("fixture must recreate same size: %v %v", st, err)
	}
	if err := os.Chtimes(p, oldMtime, oldMtime); err != nil {
		t.Fatal(err)
	}
	r := qaScan(d, cache, false)
	if r.Collection.Reused != 0 {
		t.Fatalf("delete/recreate must not reuse, got %+v", r.Collection)
	}
	if got := qaOutputs(r); !reflect.DeepEqual(got, []int64{34}) {
		t.Fatalf("stale cache reuse after delete/recreate: want [34], got %v", got)
	}
}

// TestCacheQARenameReplaceNeverTorn replaces the session file atomically via
// rename and requires the next scan to report exactly the new content: no
// torn mix of old and new units, and no resurrection of the old cached value
// on the following warm scan either.
func TestCacheQARenameReplaceNeverTorn(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	qaSession(t, p, "qa-old", 7)
	cache := filepath.Join(d, "cache")
	if r := qaScan(d, cache, false); len(r.Observations) != 1 {
		t.Fatalf("setup: want 1 observation, got %+v", r)
	}
	tmp := filepath.Join(d, "pi/agent/sessions/.new.jsonl")
	qaSession(t, tmp, "qa-new", 9)
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	r := qaScan(d, cache, false)
	if r.Collection.Parsed != 1 || r.Collection.Reused != 0 {
		t.Fatalf("rename-replace must parse fresh, got %+v", r.Collection)
	}
	if got := qaOutputs(r); !reflect.DeepEqual(got, []int64{9}) {
		t.Fatalf("torn or stale numbers after rename: want [9], got %v", got)
	}
	r = qaScan(d, cache, false)
	if got := qaOutputs(r); !reflect.DeepEqual(got, []int64{9}) {
		t.Fatalf("warm scan resurrected old value: want [9], got %v", got)
	}
	// A true mid-scan rename race is not hookable without prod-code
	// instrumentation, so this fixture covers atomic-replace visibility
	// across scans; the end-of-scan restat (which skips the cache write on
	// change) is the guard for the in-flight case.
}

// TestCacheQAChmodOnlyCtimeReparsesWithoutWrongNumbers proves a metadata-only
// chmod (ctime bump, identical size+mtime+content) causes at most a reparse:
// counters may show Parsed, but the reported numbers must be unchanged.
func TestCacheQAChmodOnlyCtimeReparsesWithoutWrongNumbers(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "pi/agent/sessions/a.jsonl")
	qaSession(t, p, "qa-one", 12)
	cache := filepath.Join(d, "cache")
	before := qaCanonical(qaScan(d, cache, false))
	if r := qaScan(d, cache, false); r.Collection.PartialsReused != 1 || r.Collection.Reused != 0 || r.Collection.Parsed != 0 {
		t.Fatalf("setup: want warm partial reuse, got %+v", r.Collection)
	}
	if err := os.Chmod(p, 0640); err != nil {
		t.Fatal(err)
	}
	r := qaScan(d, cache, false)
	if r.Collection.Reused != 0 {
		t.Fatalf("chmod must invalidate the stamp (at most a reparse), got %+v", r.Collection)
	}
	if after := qaCanonical(r); !reflect.DeepEqual(before, after) {
		t.Fatalf("chmod changed numbers: before %v after %v", before, after)
	}
}

// TestCacheQAParityColdWarmRevalidate is the parity harness: cold (no cache),
// warm (populated cache) and --revalidate-equivalent (Revalidate:true) scans
// of the same fixture must report identical units/totals while the
// Reused/Parsed/PartialsReused counters diverge as expected (warm hits reuse
// stored partials with zero line-cache reads).
func TestCacheQAParityColdWarmRevalidate(t *testing.T) {
	d := t.TempDir()
	qaSession(t, filepath.Join(d, "pi/agent/sessions/a.jsonl"), "cold-a", 11, 22)
	qaSession(t, filepath.Join(d, "pi/agent/sessions/b.jsonl"), "cold-b", 33)
	cache := filepath.Join(d, "cache")

	cold := qaScan(d, "", false)
	if cold.Collection.Reused != 0 || cold.Collection.Parsed != 2 {
		t.Fatalf("cold scan must parse both files with zero reuse, got %+v", cold.Collection)
	}
	want := qaCanonical(cold)
	if len(cold.Observations) != 3 {
		t.Fatalf("setup: want 3 observations, got %d", len(cold.Observations))
	}

	first := qaScan(d, cache, false) // populates
	if got := qaCanonical(first); !reflect.DeepEqual(got, want) {
		t.Fatalf("populating scan differs from cold: %v vs %v", got, want)
	}
	warm := qaScan(d, cache, false)
	if warm.Collection.PartialsReused != 2 || warm.Collection.Parsed != 0 || warm.Collection.Reused != 0 {
		t.Fatalf("warm scan must reuse both partials, got %+v", warm.Collection)
	}
	if got := qaCanonical(warm); !reflect.DeepEqual(got, want) {
		t.Fatalf("warm scan differs from cold: %v vs %v", got, want)
	}
	reval := qaScan(d, cache, true)
	if reval.Collection.Reused != 0 || reval.Collection.Parsed != 2 {
		t.Fatalf("revalidate must parse both files, got %+v", reval.Collection)
	}
	if got := qaCanonical(reval); !reflect.DeepEqual(got, want) {
		t.Fatalf("revalidate scan differs from cold: %v vs %v", got, want)
	}
}
