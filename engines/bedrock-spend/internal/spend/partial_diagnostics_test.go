package spend

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPartialInventoryDiagnosticsDoNotAccumulateAcrossBoundedAdvances(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	writeRows(t, outside, testPi("outside", 1))
	if err := os.MkdirAll(filepath.Join(repo, ".yolo/home/pi/agent/sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "unsafe-outside.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".yolo/home/pi/agent/sessions/unsafe-session.jsonl")); err != nil {
		t.Fatal(err)
	}
	rows := []map[string]any{testHeader("partial-diagnostics", repo, "")}
	for i := 0; i < 24; i++ {
		rows = append(rows, testPi(fmt.Sprintf("partial-response-%02d", i), i+1))
	}
	writeRows(t, filepath.Join(repo, ".yolo/home/pi/agent/sessions/retained.jsonl"), rows...)
	cfg.DiscoveryIncomplete = true

	var previous []Diagnostic
	updates := 0
	for i := 0; i < 100; i++ {
		state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2, MaxBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		counts := map[string]int64{}
		for _, diagnostic := range state.Diagnostics {
			counts[diagnostic.Code] += diagnostic.Count
		}
		if counts["discovery-incomplete"] != 1 {
			t.Fatalf("partial inventory warning count changed at advance %d: %+v", i+1, state.Diagnostics)
		}
		if counts["symlink-outside-root"] < 1 {
			t.Fatalf("unsafe symlink warning missing at advance %d: %+v", i+1, state.Diagnostics)
		}
		if previous != nil && !reflect.DeepEqual(previous, state.Diagnostics) {
			t.Fatalf("unchanged partial/unsafe inventory diagnostics accumulated at advance %d: previous=%+v current=%+v", i+1, previous, state.Diagnostics)
		}
		previous = append([]Diagnostic(nil), state.Diagnostics...)
		updates++
		if state.Complete {
			break
		}
	}
	if updates < 2 {
		t.Fatalf("fixture did not exercise repeated committed bounded advances: %d", updates)
	}
}

func TestReplacementDiagnosticsRemainStableAcrossIncompleteInventory(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	writeRows(t, outside, testPi("outside", 1))
	if err := os.MkdirAll(filepath.Join(repo, ".yolo/home/pi/agent/sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, "unsafe-outside.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(repo, ".yolo/home/pi/agent/sessions/unsafe-session.jsonl")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(repo, ".yolo/home/pi/agent/sessions/target.jsonl")
	oldRows := []map[string]any{testHeader("target-session", repo, "")}
	for i := 0; i < 32; i++ {
		oldRows = append(oldRows, testPi(fmt.Sprintf("old-%02d", i), 1))
	}
	writeRows(t, target, oldRows...)
	badMetadata := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v1/bad.jsonl")
	writeRows(t, badMetadata, map[string]any{"invalid": true})
	focusedFinish(t, e, cfg, AdvanceOptions{})
	baseline := mustCacheState(t, e)
	baseline.Diagnostics = append(baseline.Diagnostics, Diagnostic{Code: "update-failed", Count: 2})
	if err := setting(testContext, e.db, "update_state", baseline); err != nil {
		t.Fatal(err)
	}
	baselineCounts := diagnosticCounts(baseline.Diagnostics)
	if baselineCounts["symlink-outside-root"] == 0 || baselineCounts["claude-metadata-invalid-record"] == 0 {
		t.Fatalf("fixture did not establish retained discovery and metadata warnings: %+v", baseline.Diagnostics)
	}
	retained, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer retained.Close()
	if got := focusedCount(t, retained, UsageQuery{}, "selected-response"); got != 32 {
		t.Fatalf("baseline retained selections=%d want 32", got)
	}

	newRows := []map[string]any{testHeader("target-session", repo, "")}
	for i := 0; i < 48; i++ {
		newRows = append(newRows, testPi(fmt.Sprintf("new-%02d", i), 2))
	}
	writeRows(t, target, newRows...)
	cfg.DiscoveryIncomplete = true
	opts := AdvanceOptions{MaxLines: 2, MaxBytes: 1 << 20}
	var expected map[string]int64
	parseSteps, advances := 0, 0
	reopened := false
	previousCursor := int64(0)
	for i := 0; i < 300; i++ {
		state, err := e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatalf("replacement advance %d: %v", i+1, err)
		}
		advances++
		counts := diagnosticCounts(state.Diagnostics)
		if expected == nil {
			expected = cloneDiagnosticCounts(baselineCounts)
			expected["discovery-incomplete"] = 1
		}
		if !reflect.DeepEqual(counts, expected) {
			t.Fatalf("replacement diagnostics drifted at committed advance %d: baseline=%v expected=%v got=%v", i+1, baselineCounts, expected, counts)
		}
		job, active, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if !active {
			if state.Phase != "updating" || focusedCount(t, retained, UsageQuery{}, "selected-response") != 48 {
				t.Fatalf("replacement retired before publishing the exact new generation: state=%+v", state)
			}
			break
		}
		if job.Phase == "parse" && job.Source.Cursor > previousCursor {
			parseSteps++
			previousCursor = job.Source.Cursor
		}
		if !reopened && parseSteps > 0 {
			persisted := job
			if err := e.Close(); err != nil {
				t.Fatal(err)
			}
			e, err = Open(testContext, db, Options{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			got, stillActive, err := loadReplacement(testContext, e.db)
			if err != nil || !stillActive || got.Phase != persisted.Phase || got.Source.Path != persisted.Source.Path || got.Source.Cursor != persisted.Source.Cursor {
				t.Fatalf("reopen lost committed replacement job: before=%+v after=%+v active=%t err=%v", persisted, got, stillActive, err)
			}
			reopened = true
		}
	}
	if advances < 2 || parseSteps < 2 || !reopened {
		t.Fatalf("replacement fixture did not cover multiple committed parse steps and reopen: advances=%d parse-steps=%d reopened=%t", advances, parseSteps, reopened)
	}
	state := mustCacheState(t, e)
	if state.Diagnostics == nil || !reflect.DeepEqual(diagnosticCounts(state.Diagnostics), expected) {
		t.Fatalf("final replacement diagnostics drifted: expected=%v got=%+v", expected, state.Diagnostics)
	}
}

func TestReplacementProgressDeduplicatesSamePathUnreadableOrigins(t *testing.T) {
	e, _, repo, _ := testEngine(t, 1)
	defer e.Close()
	unreadable := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a-unreadable.jsonl")
	replacement := filepath.Join(repo, ".yolo/home/pi/agent/sessions/z-replacement.jsonl")
	previous := UpdateState{Phase: "updating", Diagnostics: []Diagnostic{{Code: "unreadable-source", Count: 1}}}
	if err := setting(testContext, e.db, "update_state", previous); err != nil {
		t.Fatal(err)
	}
	state := source{Path: unreadable, Stale: true, IngestionReadError: true}
	job := replacementJob{Source: source{Path: replacement}}
	d := discovery{
		SourceRoots: []string{repo},
		Warnings:    []Diagnostic{{Code: "unreadable-source", Path: unreadable}},
	}
	err := e.transaction(testContext, func(tx sqlRunner) error {
		return replacementProgress(testContext, tx, job, d, &ScanStats{}, false, map[string]source{unreadable: state})
	})
	if err != nil {
		t.Fatal(err)
	}
	if counts := diagnosticCounts(mustCacheState(t, e).Diagnostics); counts["unreadable-source"] != 1 {
		t.Fatalf("same source stat and ingestion read errors counted more than once: %v", counts)
	}
}

func TestReplacementProgressDoesNotReuseLegacyUnreadableAllowance(t *testing.T) {
	e, _, repo, _ := testEngine(t, 1)
	defer e.Close()
	pathA := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a-legacy-stale.jsonl")
	pathB := filepath.Join(repo, ".yolo/home/pi/agent/sessions/b-legacy-stale.jsonl")
	previous := UpdateState{Phase: "updating", Diagnostics: []Diagnostic{{Code: "unreadable-source", Count: 1}}}
	if err := setting(testContext, e.db, "update_state", previous); err != nil {
		t.Fatal(err)
	}
	job := replacementJob{Source: source{Path: filepath.Join(repo, "z-replacement.jsonl")}}
	d := discovery{SourceRoots: []string{repo}, Warnings: []Diagnostic{{Code: "unreadable-source", Path: pathA}}}
	legacySources := map[string]source{
		pathA: {Path: pathA, Stale: true},
		pathB: {Path: pathB, Stale: true},
	}
	var counts []int64
	for i := 0; i < 3; i++ {
		err := e.transaction(testContext, func(tx sqlRunner) error {
			return replacementProgress(testContext, tx, job, d, &ScanStats{}, false, legacySources)
		})
		if err != nil {
			t.Fatal(err)
		}
		counts = append(counts, diagnosticCounts(mustCacheState(t, e).Diagnostics)["unreadable-source"])
	}
	if !reflect.DeepEqual(counts, []int64{1, 1, 1}) {
		t.Fatalf("pathless legacy aggregate was recycled as a new error allowance: counts=%v", counts)
	}
}

func TestReplacementProgressRefreshesDiscoveryDiagnostics(t *testing.T) {
	e, _, repo, _ := testEngine(t, 1)
	defer e.Close()
	retained := []Diagnostic{
		{Code: "claude-metadata-invalid-record", Count: 3},
		{Code: "update-failed", Count: 2},
	}
	if err := setting(testContext, e.db, "update_state", UpdateState{Phase: "updating", Diagnostics: retained}); err != nil {
		t.Fatal(err)
	}
	job := replacementJob{Source: source{Path: filepath.Join(repo, "replacement.jsonl")}}
	call := func(d discovery, published bool) error {
		return e.transaction(testContext, func(tx sqlRunner) error {
			return replacementProgress(testContext, tx, job, d, &ScanStats{}, published, map[string]source{})
		})
	}
	assertDiagnostics := func(label string, want map[string]int64) {
		t.Helper()
		state := mustCacheState(t, e)
		if got := diagnosticCounts(state.Diagnostics); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s diagnostics mismatch: got=%v want=%v state=%+v", label, got, want, state)
		}
	}
	retainedCounts := map[string]int64{"claude-metadata-invalid-record": 3, "update-failed": 2}
	wantFirst := map[string]int64{"discovery-incomplete": 1, "symlink-outside-root": 6, "claude-metadata-invalid-record": 3, "update-failed": 2}
	unchanged := discovery{Warnings: []Diagnostic{
		{Code: "discovery-incomplete", Count: 1},
		{Code: "symlink-outside-root", Count: 6},
	}}
	if err := call(unchanged, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("first committed discovery snapshot", wantFirst)
	if err := call(unchanged, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("second identical committed discovery snapshot", wantFirst)

	changed := discovery{Warnings: []Diagnostic{
		{Code: "discovery-incomplete", Count: 1},
		{Code: "symlink-outside-root", Count: 4},
		{Code: "unreadable-directory", Count: 2},
	}}
	wantChanged := map[string]int64{"discovery-incomplete": 1, "symlink-outside-root": 4, "unreadable-directory": 2, "claude-metadata-invalid-record": 3, "update-failed": 2}
	if err := call(changed, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("changed committed discovery snapshot", wantChanged)

	statOnly := discovery{SourceRoots: []string{repo}, Warnings: []Diagnostic{{Code: "unreadable-source", Path: filepath.Join(repo, "stat-failed.jsonl")}}}
	wantStatOnly := cloneDiagnosticCounts(retainedCounts)
	wantStatOnly["unreadable-source"] = 1
	if err := call(statOnly, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("stat-only unreadable-source snapshot", wantStatOnly)
	if err := call(statOnly, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("repeated stat-only unreadable-source snapshot", wantStatOnly)
	if err := call(changed, false); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("cleared stat-only unreadable-source snapshot", wantChanged)

	rollbackSnapshot := discovery{Warnings: []Diagnostic{{Code: "discovery-incomplete", Count: 1}, {Code: "symlink-outside-root", Count: 9}}}
	rollback := errors.New("intentional replacement rollback")
	err := e.transaction(testContext, func(tx sqlRunner) error {
		if err := replacementProgress(testContext, tx, job, rollbackSnapshot, &ScanStats{}, false, map[string]source{}); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("replacement progress transaction did not roll back: %v", err)
	}
	assertDiagnostics("rolled-back discovery snapshot", wantChanged)

	if err := call(discovery{}, true); err != nil {
		t.Fatal(err)
	}
	assertDiagnostics("published cleared discovery snapshot", retainedCounts)
	state := mustCacheState(t, e)
	if !state.Complete || state.Phase != "ready" {
		t.Fatalf("published cleared discovery snapshot did not hand off replacement completion: %+v", state)
	}
}

func TestReplacementRetainsStatVisibleUnreadableIngestionSource(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()
	target := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a-target.jsonl")
	writeRows(t, target, testHeader("target", repo, ""))
	for i := 0; i < 40; i++ {
		appendRow(t, target, testPi(fmt.Sprintf("target-old-%02d", i), 1))
	}
	focusedFinish(t, e, cfg, AdvanceOptions{})

	unreadable := filepath.Join(repo, ".yolo/home/pi/agent/sessions/z-unreadable.jsonl")
	parked := unreadable + ".parked"
	writeRows(t, unreadable, testHeader("unreadable", repo, ""), testPi("unreadable-row", 1))
	moved, restored := false, false
	var fixtureErr error
	state, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 4, OnTrace: func(event TraceEvent) {
		if event.Event == "source.started" && event.Phase == "parse" && event.Path == unreadable {
			fixtureErr = os.Rename(unreadable, parked)
			moved = fixtureErr == nil
		}
		if event.Event == "source.finished" && event.Phase == "parse" && event.Path == unreadable && event.Err != nil && moved {
			fixtureErr = os.Rename(parked, unreadable)
			restored = fixtureErr == nil
		}
	}})
	if err != nil || fixtureErr != nil || !moved || !restored {
		t.Fatalf("controlled read failure did not complete and restore source: state=%+v fixture-err=%v moved=%t restored=%t advance-err=%v", state, fixtureErr, moved, restored, err)
	}
	if counts := diagnosticCounts(state.Diagnostics); counts["unreadable-source"] != 1 {
		t.Fatalf("real parser/open failure was not published: counts=%v state=%+v", counts, state)
	}
	var raw string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM sources WHERE path=?", unreadable).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var failed source
	if err := decode(raw, &failed); err != nil || !failed.Stale {
		t.Fatalf("failed ingestion did not remain in owned stale state: source=%+v err=%v", failed, err)
	}
	st, err := os.Stat(unreadable)
	if err != nil || !st.Mode().IsRegular() {
		t.Fatalf("unreadable test source must be stat-visible and regular before replacement: stat=%v err=%v", st, err)
	}

	newRows := []map[string]any{testHeader("target", repo, "")}
	for i := 0; i < 12; i++ {
		newRows = append(newRows, testPi(fmt.Sprintf("target-new-%02d", i), 2))
	}
	writeRows(t, target, newRows...)
	previousCursor := int64(0)
	parseAdvances := 0
	for i := 0; i < 100; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2})
		if err != nil {
			t.Fatalf("replacement advance %d: %v", i+1, err)
		}
		if counts := diagnosticCounts(state.Diagnostics); counts["unreadable-source"] != 1 {
			t.Fatalf("replacement hid or inflated unresolved stat-visible ingestion error at advance %d: counts=%v state=%+v", i+1, counts, state)
		}
		job, active, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if !active || job.Source.Path != target {
			t.Fatalf("different source replacement is not active while the read error is unresolved: active=%t job=%+v", active, job)
		}
		if job.Phase == "parse" && job.Source.Cursor > previousCursor {
			parseAdvances++
			previousCursor = job.Source.Cursor
		}
		if parseAdvances >= 2 {
			break
		}
	}
	if parseAdvances < 2 {
		t.Fatalf("target replacement did not make two parse advances while retaining unreadable source error: parse-advances=%d", parseAdvances)
	}
	for i := 0; i < 300; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2})
		if err != nil {
			t.Fatalf("finish target replacement advance %d: %v", i+1, err)
		}
		if counts := diagnosticCounts(state.Diagnostics); counts["unreadable-source"] != 1 {
			t.Fatalf("replacement retired an unresolved ingestion read error at advance %d: counts=%v state=%+v", i+1, counts, state)
		}
		_, active, err := loadReplacement(testContext, e.db)
		if err != nil {
			t.Fatal(err)
		}
		if !active {
			break
		}
		if i == 299 {
			t.Fatal("target replacement did not finish within the bounded fixture")
		}
	}
	recovered := false
	for i := 0; i < 1000; i++ {
		state, err = e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2})
		if err != nil {
			t.Fatalf("retry stat-visible source ingestion %d: %v", i+1, err)
		}
		if err := e.db.QueryRowContext(testContext, "SELECT state FROM sources WHERE path=?", unreadable).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var current source
		if err := decode(raw, &current); err != nil {
			t.Fatal(err)
		}
		if !current.Stale && !current.IngestionReadError {
			if counts := diagnosticCounts(state.Diagnostics); counts["unreadable-source"] != 0 {
				t.Fatalf("successful ingestion did not clear recovered read error: counts=%v state=%+v source=%+v", counts, state, current)
			}
			recovered = true
			break
		}
		if counts := diagnosticCounts(state.Diagnostics); counts["unreadable-source"] != 1 {
			t.Fatalf("read error disappeared before actual ingestion recovery at advance %d: counts=%v state=%+v source=%+v", i+1, counts, state, current)
		}
	}
	if !recovered {
		t.Fatal("stat-visible source did not recover through actual ingestion")
	}
}

func mustCacheState(t *testing.T, e *Engine) UpdateState {
	t.Helper()
	state, err := e.CacheState(testContext)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func diagnosticCounts(diagnostics []Diagnostic) map[string]int64 {
	counts := map[string]int64{}
	for _, diagnostic := range diagnostics {
		counts[diagnostic.Code] += diagnostic.Count
	}
	return counts
}

func cloneDiagnosticCounts(source map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(source)+1)
	for code, count := range source {
		out[code] = count
	}
	return out
}
