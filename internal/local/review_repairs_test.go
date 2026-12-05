package local

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreConflictAcrossWindowColdWarm(t *testing.T) {
	d := coreDir(t)
	coreWrite(t, d, "000001", strings.ReplaceAll(coreFixture("same", "generation"), "12:00:00Z", "10:00:00Z")+"\n")
	coreWrite(t, d, "000002", coreFixture("same", "generation")+"\n")
	o := Options{NoDefaults: true, PerformanceDirs: []string{d}, CacheDir: filepath.Join(coreDir(t), "cache"), Since: stamp("2026-10-03T11:00:00Z"), AsOf: stamp("2026-10-03T13:00:00Z")}
	for i := 0; i < 3; i++ {
		if i == 2 {
			o.Revalidate = true
		}
		r := Scan(o)
		if r.ConflictedAttempts != 1 || len(r.Attempts) != 1 || r.Attempts[0]["disposition"] != "excluded_conflict" || coreWarnings(r, "core_conflicting_attempt") != 1 {
			t.Fatalf("pass %d: window hid identity conflict %+v", i, r.CoreEvidence)
		}
		if r.Attempts[0]["effective_settings"] != nil {
			t.Fatal("conflicting settings retained")
		}
	}
}

func TestPiDuplicateSettingsAndAssertions(t *testing.T) {
	for _, tc := range []struct{ name, a, b string }{{"levels", "low", "high"}, {"assertions", "low", "low"}} {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			for i, level := range []string{tc.a, tc.b} {
				annotation := level
				if tc.name == "assertions" && i == 1 {
					annotation = "high"
				}
				put(t, d, fmt.Sprintf("pi/agent/sessions/work/%d.jsonl", i), fmt.Sprintf(`{"type":"session","id":"same-session","version":3}
{"type":"thinking_level_change","id":"setting","parentId":null,"thinkingLevel":%q}
{"type":"message","id":"same-answer","parentId":"setting","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","thinkingLevel":%q,"model":"m","provider":"p","usage":{"input":1,"output":2}}}
`, level, annotation))
			}
			r := run(d)
			for _, x := range r.Observations {
				if x.RequestedSettings == nil || x.RequestedSettings.Status != "conflict" {
					t.Fatalf("duplicate selected known settings: %+v", x.RequestedSettings)
				}
			}
			if r.Conflicts == 0 {
				t.Fatal("missing conflict count")
			}
		})
	}
}

func TestPiDuplicateSettingsUnknownIntermediatePermutations(t *testing.T) {
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, assertions := range []bool{false, true} {
		for _, order := range orders {
			t.Run(fmt.Sprintf("assertions=%t/order=%v", assertions, order), func(t *testing.T) {
				d := t.TempDir()
				for file, variant := range order {
					level := []string{"low", "", "high"}[variant]
					setting, annotation, parent := "", "", "null"
					if level != "" {
						if assertions {
							annotation = fmt.Sprintf(`,"thinkingLevel":%q`, level)
						} else {
							setting = fmt.Sprintf("{\"type\":\"thinking_level_change\",\"id\":\"setting\",\"parentId\":null,\"thinkingLevel\":%q}\n", level)
							parent = `"setting"`
						}
					}
					usage := []string{`{"input":1,"output":2}`, `{"input":1,"output":2,"cacheRead":0}`, `{"input":1,"output":2,"cacheRead":0,"cacheWrite":0}`}[variant]
					put(t, d, fmt.Sprintf("pi/agent/sessions/work/%d.jsonl", file), fmt.Sprintf("{\"type\":\"session\",\"id\":\"same-session\",\"version\":3}\n%s{\"type\":\"message\",\"id\":\"same-answer\",\"parentId\":%s,\"timestamp\":\"2026-09-20T00:00:00Z\",\"message\":{\"role\":\"assistant\"%s,\"model\":\"m\",\"provider\":\"p\",\"usage\":%s}}\n", setting, parent, annotation, usage))
				}
				r := run(d)
				if len(r.Observations) != 1 || r.Observations[0].RequestedSettings == nil || r.Observations[0].RequestedSettings.Status != "conflict" {
					t.Fatalf("earlier settings evidence lost: %+v", r.Observations)
				}
			})
		}
	}
}

func TestPiSkeletonNestedMetadataPersistedCache(t *testing.T) {
	d := t.TempDir()
	cache := filepath.Join(t.TempDir(), "cache")
	put(t, d, "pi/agent/sessions/work/session.jsonl", `{"type":"session","id":"s","version":3}
{"type":"custom-private-type-canary","id":"n","parentId":null,"version":{"prompt":"PRIVATE_CANARY"},"timestamp":{"body":"PRIVATE_CANARY"},"recordType":{"secret":"PRIVATE_CANARY"}}
{"type":"message","id":"a","parentId":"n","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","model":"m","provider":"p","usage":{"input":1,"output":2}}}
`)
	Scan(Options{Homes: []Home{{Path: d}}, NoDefaults: true, CacheDir: cache})
	entries, _ := os.ReadDir(cache)
	if len(entries) == 0 {
		t.Fatal("no persisted cache")
	}
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
		if strings.Contains(string(b), "PRIVATE_CANARY") || strings.Contains(string(b), "custom-private-type-canary") {
			t.Fatal("nested skeleton content leaked into persisted cache")
		}
	}
	// Previously accepted v5 projections must be rebuilt, not reused.
	for _, e := range entries {
		path := filepath.Join(cache, e.Name())
		b, _ := os.ReadFile(path)
		var c fileCache
		json.Unmarshal(b, &c)
		c.Version = 5
		c.Lines = []json.RawMessage{json.RawMessage(`{"type":"custom","id":"n","version":{"prompt":"PRIVATE_CANARY"}}`)}
		writeCache(path, c)
	}
	migrated := Scan(Options{Homes: []Home{{Path: d}}, NoDefaults: true, CacheDir: cache})
	if migrated.Collection.Reused != 0 || migrated.Collection.Parsed != 1 {
		t.Fatal("unsafe v5 cache reused")
	}
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
		if strings.Contains(string(b), "PRIVATE_CANARY") {
			t.Fatal("v5 content survived migration")
		}
	}
	b := project([]byte(`{"type":"custom","id":"n","parentId":null,"version":{"prompt":"PRIVATE_CANARY"}}`))
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["parentId"] != nil {
		t.Fatal("ancestry lost")
	}
}

// Appends only after the scanner has opened/stat'ed a tiny file, without scheduling races.
type appendOnRead struct {
	f    *os.File
	path string
	grew bool
}

func (r *appendOnRead) Read(p []byte) (int, error) {
	if !r.grew {
		r.grew = true
		f, e := os.OpenFile(r.path, os.O_APPEND|os.O_WRONLY, 0600)
		if e != nil {
			return 0, e
		}
		_, e = io.WriteString(f, strings.Repeat(strings.Repeat(" ", 1023)+"\n", 9*1024))
		f.Close()
		if e != nil {
			return 0, e
		}
	}
	return r.f.Read(p)
}
func TestCoreGrowingSourceReadBudget(t *testing.T) {
	// The smaller budget represents remaining collection bytes after earlier sources.
	for _, budget := range []int64{8 << 20, 2048} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			d := coreDir(t)
			p := coreWrite(t, d, "000001", "\n")
			f, e := os.Open(p)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			st, _ := f.Stat()
			if st.Size() != 1 {
				t.Fatal(st.Size())
			}
			stats := Collection{}
			_, code := readCoreStream(&appendOnRead{f: f, path: p}, coreCache{}, &stats, budget)
			if code != "core_file_bound" || stats.BytesRead > budget || stats.BytesRead == 0 {
				t.Fatalf("growing source not byte bounded: code=%s read=%d budget=%d", code, stats.BytesRead, budget)
			}
		})
	}
}
