package local

// S1 (indexer perf) characterization: determinism across worker counts,
// privacy-allowlist preservation, and the collector benchmark. The fixture is
// synthetic and fixed (testdata/scanbench); no real transcripts involved.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

func copyDir(t testing.TB, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		s, d := filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())
		if e.IsDir() {
			copyDir(t, s, d)
			continue
		}
		b, err := os.ReadFile(s)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func resultDigest(r Result) string {
	obs, _ := json.Marshal(r.Observations)
	cov, _ := json.Marshal(r.Coverage)
	warn, _ := json.Marshal(r.Warnings)
	sdk, _ := json.Marshal(r.SDKObservations)
	wa, _ := json.Marshal(r.WorkflowAgents)
	return string(obs) + "\n" + string(cov) + "\n" + string(warn) + "\n" + string(sdk) + "\n" + string(wa)
}

// Serial and parallel scans must produce byte-identical aggregates, including
// Duplicates/Conflicts counts, and byte-identical cache files (which is what
// lets the cache version stay put).
func TestDeterministicWorkerMerge(t *testing.T) {
	// One shared home dir: cache stamps embed file identity, so byte
	// comparison needs identical source paths for both worker counts.
	home := t.TempDir()
	copyDir(t, "testdata/scanbench", home)
	asOf := time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)
	digests := map[int]string{}
	dups := map[int]int{}
	confs := map[int]int{}
	caches := map[int][]string{}
	for _, workers := range []int{1, 8} {
		o := Options{NoDefaults: true, Homes: []Home{{Path: home, Repo: "bench", Label: "bench", Explicit: true}}, AsOf: asOf, CacheDir: filepath.Join(t.TempDir(), "cache")}
		o.Workers = workers
		r := Scan(o)
		if len(r.Observations) == 0 {
			t.Fatal("empty fixture scan")
		}
		digests[workers] = resultDigest(r)
		dups[workers] = r.Duplicates
		confs[workers] = r.Conflicts
		entries, err := os.ReadDir(o.CacheDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			b, _ := os.ReadFile(filepath.Join(o.CacheDir, e.Name()))
			caches[workers] = append(caches[workers], string(b))
		}
		sort.Strings(caches[workers])
	}
	if digests[1] != digests[8] {
		t.Fatal("parallel scan diverged from serial")
	}
	if dups[1] != dups[8] || confs[1] != confs[8] {
		t.Fatalf("dedup counts diverged: dups %d/%d confs %d/%d", dups[1], dups[8], confs[1], confs[8])
	}
	if len(caches[1]) == 0 {
		t.Fatal("no cache files written")
	}
	if strings.Join(caches[1], "\n") != strings.Join(caches[8], "\n") {
		t.Fatal("cache bytes diverged across worker counts")
	}
}

// Cross-file duplicates and conflicts must survive the ordered merge: the same
// response ID in two files dedups, and conflicting token views conflict,
// regardless of worker count.
func TestDeterministicWorkerMergeConflicts(t *testing.T) {
	build := func(t *testing.T) string {
		d := t.TempDir()
		line := func(ts, rid string, out int) string {
			return `{"type":"message","id":"` + rid + `","timestamp":"` + ts + `","message":{"role":"assistant","responseId":"` + rid + `","model":"m","provider":"p","usage":{"input":1,"output":` + strconv.Itoa(out) + `,"cacheRead":0,"cacheWrite":0}}}` + "\n"
		}
		head := "{\"type\":\"session\",\"id\":\"s\"}\n"
		put(t, d, "pi/agent/sessions/a.jsonl", head+line("2026-09-20T00:00:00Z", "dup", 3)+line("2026-09-20T00:01:00Z", "solo-a", 4))
		put(t, d, "pi/agent/sessions/b.jsonl", head+line("2026-09-20T00:00:00Z", "dup", 3)+line("2026-09-20T00:02:00Z", "war", 5))
		put(t, d, "pi/agent/sessions/c.jsonl", head+line("2026-09-20T00:03:00Z", "war", 9))
		return d
	}
	var prev string
	var prevD, prevC int
	for _, workers := range []int{1, 8} {
		d := build(t)
		o := Options{NoDefaults: true, Homes: []Home{{Path: d, Repo: "x", Label: "x", Explicit: true}}, AsOf: time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC)}
		o.Workers = workers
		r := Scan(o)
		// dup collapses to one observation; war conflicts and splits
		// into two views (key and key/source), exactly as serial Scan.
		if len(r.Observations) != 4 || r.Duplicates != 1 || r.Conflicts != 1 {
			t.Fatalf("workers=%d: obs=%d dups=%d confs=%d", workers, len(r.Observations), r.Duplicates, r.Conflicts)
		}
		cur, _ := json.Marshal(r.Observations)
		if prev != "" && string(cur) != prev {
			t.Fatal("observations diverged across worker counts")
		}
		prev, prevD, prevC = string(cur), r.Duplicates, r.Conflicts
	}
	if prevD != 1 || prevC != 1 {
		t.Fatal("unreachable")
	}
}

// Cache bytes must contain only projected fields: transcript text outside the
// allowlist (content blocks, prompts, payload secrets) never enters the cache
// or the aggregates, on cold and warm scans alike.
func TestPrivacyAllowlistCache(t *testing.T) {
	d := t.TempDir()
	put(t, d, "pi/agent/sessions/a.jsonl",
		"{\"type\":\"session\",\"id\":\"s\"}\n"+
			"{\"type\":\"message\",\"id\":\"m1\",\"timestamp\":\"2026-09-20T00:00:00Z\",\"prompt\":\"SENTINEL_PROMPT\",\"message\":{\"role\":\"assistant\",\"responseId\":\"g1\",\"model\":\"m\",\"provider\":\"p\",\"content\":[{\"text\":\"SENTINEL_CONTENT\"}],\"usage\":{\"input\":1,\"output\":2,\"cacheRead\":0,\"cacheWrite\":0},\"secret\":\"SENTINEL_SECRET\"}}\n")
	cache := filepath.Join(d, "cache")
	o := Options{NoDefaults: true, Homes: []Home{{Path: d, Label: "fix", Explicit: true}}, CacheDir: cache}
	for round := 0; round < 2; round++ {
		r := Scan(o)
		if len(r.Observations) != 1 {
			t.Fatal(r)
		}
		obs, _ := json.Marshal(r.Observations)
		for _, s := range []string{"SENTINEL_PROMPT", "SENTINEL_CONTENT", "SENTINEL_SECRET"} {
			if strings.Contains(string(obs), s) {
				t.Fatalf("round %d: sentinel %s in observations", round, s)
			}
		}
		entries, _ := os.ReadDir(cache)
		if len(entries) == 0 {
			t.Fatal("no cache written")
		}
		for _, e := range entries {
			b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
			for _, s := range []string{"SENTINEL_PROMPT", "SENTINEL_CONTENT", "SENTINEL_SECRET"} {
				if strings.Contains(string(b), s) {
					t.Fatalf("round %d: sentinel %s in cache", round, s)
				}
			}
		}
	}
}

func BenchmarkCollectorScan(b *testing.B) {
	d := b.TempDir()
	copyDir(b, "testdata/scanbench", d)
	o := Options{
		NoDefaults: true,
		Homes:      []Home{{Path: d, Repo: "bench", Label: "bench", Explicit: true}},
		AsOf:       time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := Scan(o)
		if len(r.Observations) == 0 {
			b.Fatal("empty fixture scan")
		}
	}
}
