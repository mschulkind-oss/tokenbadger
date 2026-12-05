package local

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func coreFixture(id, kind string) string {
	return `{"schemaVersion":1,"recordKind":"api_attempt","processRunId":"run-canary","attemptId":"` + id + `","sessionId":"session-canary","logicalRequestId":"logical-canary","attemptOrdinal":1,"attemptKind":"` + kind + `","purpose":"assistant","api":"openai-codex-responses","transport":"websocket","streamProtocol":"websocket_events","websocket":{"connectionId":"socket-canary","reused":true,"sendAccepted":false},"timing":{"startedAtUtc":"2026-10-03T12:00:00Z","completedOffsetMs":null,"headersOffsetMs":0,"firstReasoningOffsetMs":2,"firstVisibleTextOffsetMs":8,"completionBoundary":"send_rejection","observationPoint":"socket_lifecycle"},"effectiveSettings":{"reasoningMode":null,"reasoningEffort":"none","temperature":0,"serviceTier":"priority","outputLimitTokens":100,"streaming":true},"usage":{"output":null,"cacheRead":0,"inputCountConvention":"includes_cache","rawCoverage":"partial","totalSource":"unknown","rawReports":[{"input_tokens":2,"input_tokens_details":{"cached_tokens":0,"secret":"body-canary"},"extra":"credential-canary"}],"rawReportSources":["direct_provider"],"gatewayCounts":{"input":0}},"outcome":"error","failureStage":"send","errorCategory":"transport_error","retryCause":"previous_attempt_failed","coverage":{"correlation":"complete","attempts":"transport_invocations","limitations":["connection_is_not_generation","secret-canary"]}}`
}
func coreDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if e := os.Chmod(d, 0700); e != nil {
		t.Fatal(e)
	}
	return d
}
func coreWrite(t *testing.T, d string, seq string, data string) string {
	t.Helper()
	p := filepath.Join(d, "attempts-1-12345678-1234-1234-1234-123456789abc-"+seq+".jsonl")
	if e := os.WriteFile(p, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func coreWarnings(r Result, code string) int {
	n := 0
	for _, w := range r.Warnings {
		if w.Code == code {
			n += w.Count
		}
	}
	return n
}
func TestCoreColdWarmRevalidatePrivacyAndWindows(t *testing.T) {
	d := coreDir(t)
	cache := filepath.Join(coreDir(t), "cache")
	gap := `{"schemaVersion":1,"recordKind":"coverage_gap","processRunId":"run-canary","sessionId":"session-canary","api":"anthropic-messages","purpose":"assistant","observedAtUtc":"2026-10-03T12:00:00Z","reason":"route_not_instrumented"}`
	p := coreWrite(t, d, "000001", coreFixture("attempt-canary", "generation")+"\n"+coreFixture("connection-canary", "connection")+"\n"+gap+"\n"+`{"partial":"body-canary"}`)
	o := Options{NoDefaults: true, PerformanceDirs: []string{d}, PerformanceRepo: "music", CacheDir: cache, Since: stamp("2026-10-03T11:00:00Z"), AsOf: stamp("2026-10-03T13:00:00Z")}
	cold := Scan(o)
	warm := Scan(o)
	o.Revalidate = true
	full := Scan(o)
	coldJSON, _ := json.Marshal(cold.CoreEvidence)
	warmJSON, _ := json.Marshal(warm.CoreEvidence)
	fullJSON, _ := json.Marshal(full.CoreEvidence)
	if !bytes.Equal(coldJSON, warmJSON) || !bytes.Equal(coldJSON, fullJSON) {
		t.Fatal("core cache parity")
	}
	if warm.Collection.Reused != 1 || cold.Collection.Parsed != 1 {
		t.Fatal("core cache statistics")
	}
	if cold.GenerationAttempts != 1 || cold.ConnectionAttempts != 1 || cold.MatchedGaps != 1 || coreWarnings(cold, "core_partial_tail") != 1 {
		t.Fatalf("grains/tail: %+v", cold.CoreEvidence)
	}
	row := cold.Attempts[1]
	if row["session_key"] != SessionKey("session-canary") {
		t.Fatal("cross-view session identity mismatch")
	}
	for _, r := range cold.Attempts {
		s := r["effective_settings"].(CoreRecord)
		if s["reasoning_mode"].(CoreRecord)["availability"] != "producer_not_recorded" {
			t.Fatal("null laundered into disabled")
		}
		u := r["usage"].(CoreRecord)
		if u["output"] != nil || u["cache_read"] != float64(0) {
			t.Fatal("unknown versus zero lost")
		}
	}
	check := func(b []byte) {
		for _, v := range []string{"session-canary", "run-canary", "attempt-canary", "connection-canary", "logical-canary", "socket-canary", "body-canary", "credential-canary", "secret-canary", d} {
			if strings.Contains(string(b), v) {
				t.Fatalf("unsafe projection: %s", v)
			}
		}
	}
	b, _ := json.Marshal(cold)
	check(b)
	entries, _ := os.ReadDir(cache)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(cache, e.Name()))
		check(b)
		st, _ := os.Stat(filepath.Join(cache, e.Name()))
		if st.Mode().Perm() != 0600 {
			t.Fatal("cache permissions")
		}
	}
	// Source append invalidates, then filtering uses the attempt start, not closure.
	coreWrite(t, d, "000001", coreFixture("new-attempt", "generation")+"\n")
	o.Revalidate = false
	r := Scan(o)
	if r.MatchedAttempts != 1 || r.Collection.Parsed != 1 {
		t.Fatal("cache not invalidated")
	}
	o.Since = stamp("2026-10-03T12:00:01Z")
	if Scan(o).MatchedAttempts != 0 {
		t.Fatal("start window ignored")
	}
	_ = p
}
func TestCoreDedupConflictsAndRetries(t *testing.T) {
	d := coreDir(t)
	a := coreFixture("a", "generation")
	b := strings.Replace(a, `"attemptOrdinal":1`, `"attemptOrdinal":2`, 1)
	coreWrite(t, d, "000001", a+"\n"+a+"\n"+b+"\n"+coreFixture("retry", "generation")+"\n")
	r := Scan(Options{NoDefaults: true, PerformanceDirs: []string{d}})
	if r.MatchedAttempts != 2 || r.ConflictedAttempts != 1 || r.GenerationAttempts != 1 || coreWarnings(r, "core_conflicting_attempt") != 1 {
		t.Fatal("dedup/retry conflict handling")
	}
	for _, x := range r.Attempts {
		if x["disposition"] == "excluded_conflict" {
			if _, ok := x["effective_settings"]; ok {
				t.Fatal("conflict picked settings")
			}
		}
	}
	if len(r.Observations) != 0 {
		t.Fatal("attempts added to accounting")
	}
}
func TestCoreDiscoverySafetyAndScope(t *testing.T) {
	for _, test := range []string{"missing", "relative", "public-dir", "symlink-dir", "symlink-file", "public-file", "oversize", "future", "line-bound"} {
		t.Run(test, func(t *testing.T) {
			d := coreDir(t)
			p := coreWrite(t, d, "000001", coreFixture("a", "generation")+"\n")
			o := Options{NoDefaults: true, PerformanceDirs: []string{d}}
			switch test {
			case "missing":
				o.PerformanceDirs = []string{filepath.Join(d, "absent")}
			case "relative":
				o.PerformanceDirs = []string{"relative"}
			case "public-dir":
				os.Chmod(d, 0755)
			case "symlink-dir":
				link := filepath.Join(coreDir(t), "link")
				os.Symlink(d, link)
				o.PerformanceDirs = []string{link}
			case "symlink-file":
				os.Remove(p)
				target := filepath.Join(coreDir(t), "target")
				os.WriteFile(target, []byte(coreFixture("a", "generation")+"\n"), 0600)
				os.Symlink(target, p)
			case "public-file":
				os.Chmod(p, 0644)
			case "oversize":
				os.Truncate(p, (8<<20)+1)
			case "future":
				os.WriteFile(p, []byte(`{"schemaVersion":2,"recordKind":"api_attempt"}`+"\n"), 0600)
			case "line-bound":
				os.WriteFile(p, []byte(strings.Repeat("x", (256<<10)+1)+"\n"), 0600)
			}
			r := Scan(o)
			if r.MatchedAttempts != 0 || len(r.Warnings) == 0 {
				t.Fatal("unsafe source accepted without diagnostic")
			}
		})
	}
	d := coreDir(t)
	coreWrite(t, d, "000001", coreFixture("a", "generation")+"\n")
	o := Options{NoDefaults: true, PerformanceDirs: []string{d}, Repo: "music"}
	r := Scan(o)
	if r.MatchedAttempts != 0 || coreWarnings(r, "core_excluded_repo_scope") != 1 {
		t.Fatal("unknown scope silently disappeared")
	}
	o.PerformanceRepo = "music"
	r = Scan(o)
	if r.MatchedAttempts != 1 || r.Sources[0].Attribution != "caller_assigned_scope" {
		t.Fatal("explicit caller scope not retained")
	}
}
func TestCoreProducerBoundsAndSettings(t *testing.T) {
	for _, value := range []string{"-1", "1.5", "9007199254740992", "1e400", "\"secret-canary\""} {
		raw := strings.Replace(coreFixture("a", "generation"), `"output":null`, `"output":`+value, 1)
		x, code := decodeCore([]byte(raw))
		if code != "" {
			t.Fatal(code)
		}
		if x["usage"].(CoreRecord)["output"] != nil {
			t.Fatal("invalid tokens accepted")
		}
		if len(x["validation_codes"].([]string)) == 0 {
			t.Fatal("invalid tokens not diagnosed")
		}
	}
	x, _ := decodeCore([]byte(coreFixture("a", "generation")))
	s := x["effective_settings"].(CoreRecord)
	if s["temperature"].(CoreRecord)["value"] != float64(0) {
		t.Fatal("Codex zero temperature lost")
	}
	bad := strings.Replace(coreFixture("a", "generation"), "2026-10-03T12:00:00Z", "2026-10-03T12:00:00+01:00", 1)
	if _, code := decodeCore([]byte(bad)); code != "core_invalid_time" {
		t.Fatal("non-UTC accepted")
	}
	capped := CoreEvidence{Attempts: []CoreRecord{{"time": time.Now()}, {"time": time.Now()}}, Gaps: []CoreRecord{{}, {}}, MatchedAttempts: 2, MatchedGaps: 2}.Capped(1)
	if !capped.Limited || !capped.GapLimited || capped.MatchedAttempts != 2 || capped.MatchedGaps != 2 {
		t.Fatal("caps changed denominators")
	}
}

func TestCoreMixedCacheDedupAndBudgets(t *testing.T) {
	d := coreDir(t)
	cache := filepath.Join(coreDir(t), "cache")
	a := coreFixture("same", "generation")
	p := coreWrite(t, d, "000001", a+"\n")
	coreWrite(t, d, "000002", a+"\n")
	o := Options{NoDefaults: true, PerformanceDirs: []string{d}, CacheDir: cache}
	if Scan(o).MatchedAttempts != 1 {
		t.Fatal("identical snapshots not deduped")
	}
	// One fresh and one cached snapshot must compare their projected values, not
	// implementation-specific nested map concrete types.
	os.WriteFile(p, []byte(a+"\n\n"), 0600)
	r := Scan(o)
	if r.MatchedAttempts != 1 || r.ConflictedAttempts != 0 || r.Collection.Reused != 1 {
		t.Fatal("mixed cache dedup")
	}
	cp := filepath.Join(cache, hashKey(p)+"-core.json")
	b, _ := os.ReadFile(cp)
	b = []byte(strings.Replace(string(b), `"Version":1`, `"Version":0`, 1))
	os.WriteFile(cp, b, 0600)
	if Scan(o).Collection.Parsed != 1 {
		t.Fatal("obsolete core cache reused")
	}
	o.MaxFiles = 1
	if coreWarnings(Scan(o), "core_file_bound") != 1 {
		t.Fatal("file budget not diagnosed")
	}
	empty := coreDir(t)
	if coreWarnings(Scan(Options{NoDefaults: true, PerformanceDirs: []string{empty}}), "core_empty_source") != 1 {
		t.Fatal("empty source not explicit")
	}
	numeric := []byte(` null `)
	if coreNumber(numeric, true) != nil || coreBool(numeric) != nil {
		t.Fatal("whitespace null became zero/false")
	}
}

func TestCoreOpenRejectsSymlinkAncestors(t *testing.T) {
	d := coreDir(t)
	child := filepath.Join(d, "child")
	os.Mkdir(child, 0700)
	link := filepath.Join(coreDir(t), "alias")
	os.Symlink(d, link)
	if f, e := coreOpen(filepath.Join(link, "child")); e == nil {
		f.Close()
		t.Fatal("opened symlink ancestor")
	}
}
