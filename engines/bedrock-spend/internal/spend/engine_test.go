package spend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

var testContext = context.Background()
var testNow = time.Date(2026, 10, 8, 12, 30, 0, 0, time.UTC)

func testHeader(id, cwd, parent string) map[string]any {
	return map[string]any{"type": "session", "version": 3, "id": id, "cwd": cwd, "parentSession": parent}
}
func testPi(id string, output int) map[string]any {
	return map[string]any{"type": "message", "id": id, "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{"role": "assistant", "provider": "amazon-bedrock", "model": "global.openai.gpt-6.1-sol", "usage": map[string]any{"input": 2, "output": output, "cacheRead": 0, "cacheWrite": 0}}}
}
func testClaude(id string, output int) map[string]any {
	return map[string]any{"type": "assistant", "timestamp": "2026-10-08T12:00:00Z", "sessionId": "claude-session", "cwd": "/workspace", "message": map[string]any{"role": "assistant", "id": id, "model": "global.anthropic.claude-opus-5-5", "usage": map[string]any{"input_tokens": 2, "output_tokens": output, "cache_read_input_tokens": 0, "cache_creation_input_tokens": 0, "service_tier": "standard"}}}
}
func writeRows(t testing.TB, p string, rows ...map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(encode(r))
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
}
func appendRow(t testing.TB, p string, row map[string]any) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err = f.WriteString(encode(row) + "\n"); err != nil {
		t.Fatal(err)
	}
}
func testEngine(t testing.TB, workers int) (*Engine, SourceConfig, string, string) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "state", "usage-go.sqlite")
	e, err := Open(testContext, db, Options{workers})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e, SourceConfig{WorkspaceRoots: []string{repo}}, repo, db
}
func mustUpdate(t testing.TB, e *Engine, cfg SourceConfig) ScanStats {
	t.Helper()
	s, err := e.Update(testContext, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func mustReport(t testing.TB, e *Engine, q ReportQuery) Report {
	t.Helper()
	if q.Now.IsZero() {
		q.Now = testNow
	}
	r, err := e.Report(testContext, q)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func mustEvents(t testing.TB, e *Engine) []Event {
	t.Helper()
	es, err := e.Events(testContext)
	if err != nil {
		t.Fatal(err)
	}
	return es
}
func assertNoop(t testing.TB, s ScanStats) {
	t.Helper()
	if s.FilesOpened != 0 || s.FilesHashed != 0 || s.BytesRead != 0 || s.ObservationsDecoded != 0 || s.RequestsRepriced != 0 || s.RequestsReselected != 0 {
		t.Fatalf("not a no-op: %+v", s)
	}
}
func TestIncrementalReopenAndSnapshotSubtraction(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 4)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, testClaude("msg_bdrk_a", 1), testClaude("msg_bdrk_other", 4))
	mustUpdate(t, e, cfg)
	first := mustReport(t, e, ReportQuery{})
	assertNoop(t, mustUpdate(t, e, cfg))
	e.Close()
	var err error
	e, err = Open(testContext, db, Options{4})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	assertNoop(t, mustUpdate(t, e, cfg))
	if got := mustReport(t, e, ReportQuery{}); !reflect.DeepEqual(first, got) {
		t.Fatal("restart report changed")
	}
	appendRow(t, p, testClaude("msg_bdrk_a", 10))
	s := mustUpdate(t, e, cfg)
	if s.RequestsReselected != 1 || s.RequestsRepriced != 1 || s.ObservationsDecoded != 2 {
		t.Fatalf("unbounded append: %+v", s)
	}
	r := mustReport(t, e, ReportQuery{})
	if r.Today.Events != 2 || r.Today.Tokens["output"] != 14 {
		t.Fatalf("old snapshot not subtracted: %+v", r.Today)
	}
	writeRows(t, p, testClaude("msg_bdrk_other", 4))
	mustUpdate(t, e, cfg)
	r = mustReport(t, e, ReportQuery{})
	if r.Today.Events != 1 || r.Today.Tokens["output"] != 4 {
		t.Fatal("rewrite contribution not removed")
	}
	if len(r.Today.UnpricedReasons) != 0 {
		t.Fatal("last warning ref not removed")
	}
}
func TestWorkerEqualityAndAliasScanOnce(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	for n := 0; n < 24; n++ {
		p := filepath.Join(repo, ".yolo/home/pi/agent/sessions", fmt.Sprintf("%d.jsonl", n))
		writeRows(t, p, testHeader(fmt.Sprintf("s%d", n), "/workspace", ""), testPi("short", n))
	}
	native := filepath.Join(filepath.Dir(repo), "z-native")
	if err := os.MkdirAll(native, 0700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/0.jsonl")
	if err := os.Link(p, filepath.Join(native, "alias.jsonl")); err != nil {
		t.Fatal(err)
	}
	cfg.NativeRoots = map[string][]string{"pi": {native}}
	s := mustUpdate(t, e, cfg)
	if s.FilesOpened != 24 {
		t.Fatalf("physical source opened twice: %+v", s)
	}
	r := mustReport(t, e, ReportQuery{})
	events := mustEvents(t, e)
	other, err := Open(testContext, filepath.Join(filepath.Dir(repo), "parallel.sqlite"), Options{8})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	mustUpdate(t, other, cfg)
	if got := mustEvents(t, other); !reflect.DeepEqual(events, got) {
		t.Fatal("worker scheduling changed ownership")
	}
	if got := mustReport(t, other, ReportQuery{}); !reflect.DeepEqual(r, got) {
		t.Fatal("worker scheduling changed money")
	}
	assertNoop(t, mustUpdate(t, other, cfg))
}
func TestTailUTF8RotationMoveAndMissing(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 3)
	p := filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl")
	writeRows(t, p, testClaude("msg_bdrk_a", 3))
	mustUpdate(t, e, cfg)
	mustReport(t, e, ReportQuery{})
	row := testClaude("msg_bdrk_b", 7)
	row["message"].(map[string]any)["content"] = "é SECRET"
	raw := []byte(encode(row) + "\n")
	cut := strings.Index(string(raw), "é") + 1
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
	f.Write(raw[:cut])
	f.Close()
	s := mustUpdate(t, e, cfg)
	if s.NewLines != 0 {
		t.Fatal("incomplete UTF8 advanced cursor")
	}
	f, _ = os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0600)
	f.Write(raw[cut:])
	f.Close()
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 2 {
		t.Fatal("tail lost")
	}
	moved := filepath.Join(filepath.Dir(p), "moved.jsonl")
	if err := os.Rename(p, moved); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, e, cfg)
	es := mustEvents(t, e)
	if len(es) != 2 || len(es[0].Provenance) != 1 || es[0].Provenance[0].Path != moved {
		t.Fatalf("physical move duplicated retained facts: %+v", es)
	}
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 2 {
		t.Fatal("missing history discarded")
	}
	if !mustReport(t, e, ReportQuery{}).Today.Partial {
		t.Fatal("stale not partial")
	}
	writeRows(t, moved, testClaude("msg_bdrk_c", 8))
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 1 {
		t.Fatal("restored source not replaced")
	}
}
func TestLineageParentChangesAndAmbiguousDisconnected(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	dir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	p := filepath.Join(dir, "a-parent.jsonl")
	child := filepath.Join(dir, "b-child.jsonl")
	writeRows(t, p, testHeader("parent", "/workspace", ""), testPi("same", 10))
	writeRows(t, child, testHeader("child", "", "parent"), testPi("same", 10))
	mustUpdate(t, e, cfg)
	mustReport(t, e, ReportQuery{})
	if len(mustEvents(t, e)) != 1 {
		t.Fatal("declared copies not merged")
	}
	writeRows(t, p, testHeader("new-parent", "/workspace", ""), testPi("same", 10))
	mustUpdate(t, e, cfg)
	evs := mustEvents(t, e)
	if len(evs) != 1 || !strings.Contains(encode(evs[0].Warnings), "dedupe-copy-unverified") {
		t.Fatal("removed session ID didn't invalidate descendant")
	}
	independent := filepath.Join(dir, "c-independent.jsonl")
	writeRows(t, independent, testHeader("independent", "/workspace", ""), testPi("same", 10))
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 3 {
		t.Fatal("ambiguous disconnected match merged")
	}
	if err := os.Remove(independent); err != nil {
		t.Fatal(err)
	} // Missing sources remain retained, so ambiguity remains.
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 3 {
		t.Fatal("stale independent source wrongly discarded")
	}
	writeRows(t, independent, testHeader("independent", "/workspace", ""), testPi("different", 10))
	mustUpdate(t, e, cfg)
	if len(mustEvents(t, e)) != 2 {
		t.Fatal("removed matching candidate didn't restore unique match")
	}
}
func TestAtomicRollbackAndPrivacy(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 2)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	row := testPi("a", 3)
	row["message"].(map[string]any)["usage"].(map[string]any)["secret"] = "API-KEY-NEVER-PERSIST"
	row["message"].(map[string]any)["content"] = "PROMPT-NEVER-PERSIST"
	writeRows(t, p, testHeader("s", "/workspace", ""), row)
	if _, err := e.db.Exec("CREATE TRIGGER fail BEFORE INSERT ON observations BEGIN SELECT RAISE(ABORT,'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Update(testContext, cfg, false); err == nil {
		t.Fatal("trigger did not fail")
	}
	for _, table := range []string{"sources", "observations", "directories", "selected_requests", "settings"} {
		var n int
		if err := e.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || (table != "settings" && n != 0) || (table == "settings" && n != 2) {
			t.Fatalf("rollback leaked %s: %d %v", table, n, err)
		}
	}
	e.db.Exec("DROP TRIGGER fail")
	mustUpdate(t, e, cfg)
	mustReport(t, e, ReportQuery{})
	for _, suffix := range []string{"", "-wal", "-shm"} {
		raw, err := os.ReadFile(db + suffix)
		if err == nil {
			if strings.Contains(string(raw), "NEVER-PERSIST") {
				t.Fatal("transcript or credential persisted")
			}
			st, _ := os.Stat(db + suffix)
			if st.Mode().Perm() != 0600 {
				t.Fatalf("non-private sidecar: %o", st.Mode().Perm())
			}
		}
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, err := e.Update(ctx, cfg, true); err == nil {
		t.Fatal("cancellation ignored")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
}
func TestIndependentConcurrentWriters(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	other, err := Open(testContext, db, Options{2})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, engine := range []*Engine{e, other} {
		wg.Add(1)
		go func(engine *Engine) { defer wg.Done(); _, err := engine.Update(testContext, cfg, false); errs <- err }(engine)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(mustEvents(t, e)) != 1 {
		t.Fatal("concurrent writers duplicated or lost facts")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
}
func TestSymlinkScopeAndNewNestedDirectory(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	dir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	p := filepath.Join(dir, "a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	outside := filepath.Join(filepath.Dir(repo), "outside")
	target := filepath.Join(outside, "secret.jsonl")
	writeRows(t, target, testHeader("secret", "/credential", ""), testPi("secret", 30))
	if err := os.Symlink(target, filepath.Join(dir, "external.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "external-dir")); err != nil {
		t.Fatal(err)
	}
	s := mustUpdate(t, e, cfg)
	if s.FilesOpened != 1 || len(mustEvents(t, e)) != 1 {
		t.Fatal("external symlink opened")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
	nested := filepath.Join(dir, "new/sub/a.jsonl")
	writeRows(t, nested, testHeader("new", "/workspace", ""), testPi("b", 3))
	s = mustUpdate(t, e, cfg)
	if s.FilesOpened != 1 || s.RequestsReselected != 1 {
		t.Fatal("new directory missed or unrelated history rescanned")
	}
	mustReport(t, e, ReportQuery{})
}
func TestCatalogContentInvalidationAndExactMoney(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	r := mustReport(t, e, ReportQuery{})
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Entries {
		rate := &c.Entries[i]
		if rate.Model == "openai.gpt-6.1-sol" && rate.Route == "global" {
			rate.Input = "2.000000000000000000000000000001"
		}
	}
	raw, _ := json.Marshal(c)
	changed := mustReport(t, e, ReportQuery{Catalog: raw})
	if changed.CatalogRevision != r.CatalogRevision || changed.Today.KnownCostUSD == r.Today.KnownCostUSD {
		t.Fatal("catalog content wasn't generation key")
	}
	if got, want := changed.Today.KnownCostUSD, "0.000034000000000000000000000000000002"; got != want {
		t.Fatalf("decimal precision lost %s != %s", got, want)
	}
	assertNoop(t, mustUpdate(t, e, cfg))
	historic := mustReport(t, e, ReportQuery{Mode: "historical"})
	if historic.Today.CostUSD != nil {
		t.Fatal("unverified historical effective start priced")
	}
	if err := validateQuery(ReportQuery{Mode: "best_available", Assumptions: []Assumption{{From: "2026-10-09", Before: "2026-10-08"}}}); err == nil {
		t.Fatal("invalid assumption accepted")
	}
}
func TestDSTClockWindowsFiltersAndRange(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	rows := []map[string]any{testHeader("s", "/workspace", "")}
	for i, stamp := range []string{"2026-11-01T05:45:00Z", "2026-11-01T06:15:00Z", "2026-11-01T06:45:00Z"} {
		r := testPi(fmt.Sprint(i), 1)
		r["timestamp"] = stamp
		rows = append(rows, r)
	}
	writeRows(t, p, rows...)
	mustUpdate(t, e, cfg)
	now := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)
	r := mustReport(t, e, ReportQuery{Now: now, Timezone: "America/New_York", FromDate: "2026-11-01", ToDate: "2026-11-01"})
	if r.Today.Events != 2 || r.LastHour.Events != 2 || r.DateRange.Events != 3 {
		t.Fatalf("DST fold/future admission/range incorrect: %+v", r)
	}
	if r.DateRange.Start != "2026-11-01T04:00:00+00:00" || r.DateRange.End != "2026-11-02T05:00:00+00:00" {
		t.Fatal("date range not local calendar 25h")
	}
	r = mustReport(t, e, ReportQuery{Now: now.Add(time.Hour), Timezone: "America/New_York"})
	if r.Today.Events != 3 || r.LastHour.Events != 1 {
		t.Fatal("clock passage didn't expire/admit without ingestion")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
	r = mustReport(t, e, ReportQuery{Now: now, Agents: []string{"claude"}})
	if r.Today.Events != 0 || len(r.Today.ByModel) != 0 {
		t.Fatal("combined filters not applied before groups")
	}
	r = mustReport(t, e, ReportQuery{Now: now, Timezone: "America/New_York", FromDate: "2026-03-08", ToDate: "2026-03-08"})
	a, _ := parseTime(r.DateRange.Start)
	b, _ := parseTime(r.DateRange.End)
	if b.Sub(a) != 23*time.Hour {
		t.Fatal("spring date is not 23h")
	}
}
func TestSameMinuteEdgesUndatedAndExcluded(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	row := testPi("a", 3)
	row["timestamp"] = "2026-10-08T00:00:05Z"
	undated := testPi("undated", 3)
	delete(undated, "timestamp")
	excluded := testPi("excluded", 3)
	delete(excluded, "timestamp")
	excluded["message"].(map[string]any)["provider"] = "openai"
	zero := testPi("zero", 0)
	delete(zero, "timestamp")
	zero["message"].(map[string]any)["usage"].(map[string]any)["input"] = 0
	writeRows(t, p, testHeader("s", "/workspace", ""), row, undated, excluded, zero)
	mustUpdate(t, e, cfg)
	now := time.Date(2026, 10, 8, 0, 0, 10, 0, time.UTC)
	r := mustReport(t, e, ReportQuery{Now: now})
	if r.Today.Events != 1 || r.UndatedEvents != 1 || !r.Today.Partial || r.Today.UnpricedReasons["undated-usage"] != 1 {
		t.Fatal("same-minute boundary double counted or undated overlay lost")
	}
	r = mustReport(t, e, ReportQuery{Now: now, Projects: []string{"none"}})
	if r.UndatedEvents != 0 || !r.Today.Partial || r.Today.UnpricedReasons["source-coverage-warning"] != 1 {
		t.Fatal("coverage did not affect empty filtered total")
	}
}
func TestRefusePythonDatabaseBeforeWrites(t *testing.T) {
	e, _, _, db := testEngine(t, 1)
	e.Close()
	raw, _ := os.ReadFile(db) // Mutate the SQLite user-version bytes to represent Python schema1.
	raw[60], raw[61], raw[62], raw[63] = 0, 0, 0, 1
	raw[68], raw[69], raw[70], raw[71] = 0, 0, 0, 0
	if err := os.WriteFile(db, raw, 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(db)
	if e, err := Open(testContext, db, Options{}); err == nil {
		e.Close()
		t.Fatal("Python database accepted")
	}
	after, _ := os.ReadFile(db)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("rejected Python database was modified")
	}
}

func TestTokenRangeAndAggregateOverflowRollback(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	row := testPi("large", 0)
	row["message"].(map[string]any)["usage"].(map[string]any)["input"] = json.Number("9223372036854775807")
	writeRows(t, p, testHeader("s", "/workspace", ""), row)
	mustUpdate(t, e, cfg)
	before := mustReport(t, e, ReportQuery{})
	var cursorBefore string
	e.db.QueryRow("SELECT state FROM sources WHERE path=?", p).Scan(&cursorBefore)
	next := testPi("overflow", 0)
	next["message"].(map[string]any)["usage"].(map[string]any)["input"] = 1
	appendRow(t, p, next)
	if _, err := e.Update(testContext, cfg, false); err == nil || !strings.Contains(err.Error(), "64-bit") {
		t.Fatalf("aggregate overflow not rejected: %v", err)
	}
	var cursorAfter string
	e.db.QueryRow("SELECT state FROM sources WHERE path=?", p).Scan(&cursorAfter)
	if cursorAfter != cursorBefore {
		t.Fatal("overflow advanced cursor")
	}
	if len(mustEvents(t, e)) != 1 || !reflect.DeepEqual(before, mustReport(t, e, ReportQuery{})) {
		t.Fatal("overflow published partial facts/cache")
	}
	row["message"].(map[string]any)["usage"].(map[string]any)["cacheRead"] = 1
	writeRows(t, p, testHeader("s", "/workspace", ""), row)
	if _, err := e.Update(testContext, cfg, false); err == nil {
		t.Fatal("context overflow not rejected atomically")
	}
	if len(mustEvents(t, e)) != 1 {
		t.Fatal("context overflow replaced facts")
	}
	row["message"].(map[string]any)["usage"].(map[string]any)["input"] = json.Number("9223372036854775808")
	row["message"].(map[string]any)["usage"].(map[string]any)["cacheRead"] = 0
	writeRows(t, p, testHeader("s", "/workspace", ""), row)
	mustUpdate(t, e, cfg)
	r := mustReport(t, e, ReportQuery{})
	if r.Today.UnpricedEvents != 1 || r.Today.UnpricedReasons["token-count-out-of-range"] != 1 {
		t.Fatal("out-of-range field silently truncated/zero priced")
	}
	es := mustEvents(t, e)
	if es[0].RawUsage["input"] != json.Number("9223372036854775808") {
		t.Fatal("original numeric evidence not retained")
	}
}
func TestTTLAndResponsesArithmeticOverflow(t *testing.T) {
	raw := map[string]any{"inputTokens": json.Number("0"), "outputTokens": json.Number("0"), "cacheReadInputTokens": json.Number("0"), "cacheWriteInputTokens": json.Number("9223372036854775807"), "cacheDetails": []any{map[string]any{"ttl": "5m", "inputTokens": json.Number("9223372036854775807")}, map[string]any{"ttl": "5m", "inputTokens": json.Number("1")}}}
	_, reasons := normalize(raw, "converse")
	if !strings.Contains(encode(reasons), "token-count-out-of-range") || !strings.Contains(encode(reasons), "cache-write-split-invalid") {
		t.Fatal("TTL split overflow not diagnosed")
	}
	raw = map[string]any{"input_tokens": json.Number("0"), "output_tokens": json.Number("0"), "input_tokens_details": map[string]any{"cached_tokens": json.Number("9223372036854775807"), "cache_write_tokens": json.Number("9223372036854775807")}}
	tokens, reasons := normalize(raw, "responses")
	if tokens.Input != nil || !strings.Contains(encode(reasons), "token-count-out-of-range") {
		t.Fatal("inclusive Responses subtraction wrapped")
	}
	s := emptySummary()
	s.Events = 9223372036854775807
	b := emptySummary()
	b.Events = 1
	if err := mergeSummary(&s, b, 1); err == nil {
		t.Fatal("event counter overflow ignored")
	}
	s = emptySummary()
	s.NoteCounts["n"] = 9223372036854775807
	b = emptySummary()
	b.NoteCounts["n"] = 1
	if err := mergeSummary(&s, b, 1); err == nil {
		t.Fatal("note reference counter overflow ignored")
	}
}
func TestWarmReportNeverDecodesImmutableFactsAndResyncNeverOpens(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	want := mustReport(t, e, ReportQuery{})
	if _, err := e.db.Exec("UPDATE observations SET fact='not-json'; UPDATE selected_requests SET event='not-json'; UPDATE settings SET value='0' WHERE key='resync'"); err != nil {
		t.Fatal(err)
	}
	e.Close()
	var err error
	e, err = Open(testContext, db, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	s := mustUpdate(t, e, cfg)
	assertNoop(t, s)
	if s.DiscoveryDirsRead == 0 {
		t.Fatal("forced 60s metadata resync not tested")
	}
	if got := mustReport(t, e, ReportQuery{}); !reflect.DeepEqual(want, got) {
		t.Fatal("warm report changed without decoding facts")
	}
}

func TestSelectionAdapterVersionInvalidationWithoutSourceReads(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	want := mustReport(t, e, ReportQuery{})
	if _, err := e.db.Exec(`UPDATE observations SET fact=json_set(fact,'$.tokens.output',999); UPDATE settings SET value='"previous-adapter"' WHERE key='selection_version';`); err != nil {
		t.Fatal(err)
	}
	if got := mustReport(t, e, ReportQuery{}); !reflect.DeepEqual(want, got) {
		t.Fatal("adapter change did not re-normalize stored usage/selection")
	}
	if val(mustEvents(t, e)[0].Tokens.Output) != 3 {
		t.Fatal("rank still used old adapter tokens")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
}
func TestOverrideProjectionAndAssumptionPrivacy(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	c, _ := loadCatalog(nil)
	var raw map[string]any
	decode(encode(c), &raw)
	raw["credentials"] = "OVERRIDE-SECRET-NEVER-PERSIST"
	mustReport(t, e, ReportQuery{Catalog: []byte(encode(raw))})
	for _, suffix := range []string{"", "-wal"} {
		b, _ := os.ReadFile(db + suffix)
		if strings.Contains(string(b), "OVERRIDE-SECRET") {
			t.Fatal("unrecognized catalog data persisted")
		}
	}
	if _, err := e.Report(testContext, ReportQuery{Assumptions: []Assumption{{Values: map[string]string{"apiKey": "ASSUMPTION-SECRET"}}}}); err == nil {
		t.Fatal("arbitrary assumption values accepted")
	}
	appendRow(t, p, testPi("new", 5))
	s := mustUpdate(t, e, cfg)
	if s.RequestsRepriced != 1 {
		t.Fatal("sanitized catalog lost delta pricing")
	}
	mustReport(t, e, ReportQuery{Catalog: []byte(encode(raw))})
}
func TestFiltersUseObservedNullableDimensionsNotGroupLabels(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	unknown := testPi("unknown", 3)
	delete(unknown["message"].(map[string]any), "model")
	literal := testPi("literal", 3)
	literal["message"].(map[string]any)["model"] = "(unknown)"
	writeRows(t, p, testHeader("s", "/workspace", ""), unknown, literal)
	mustUpdate(t, e, cfg)
	r := mustReport(t, e, ReportQuery{Models: []string{"(unknown)"}})
	if r.Today.Events != 1 {
		t.Fatal("display label admitted unobserved null model into filter")
	}
}

func TestStaleRecoveryRequiresOpenEvenWithUnchangedMetadata(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	mustReport(t, e, ReportQuery{})
	var raw string
	e.db.QueryRow("SELECT state FROM sources WHERE path=?", p).Scan(&raw)
	var src source
	decode(raw, &src)
	src.Stale = true
	if _, err := e.db.Exec("UPDATE sources SET state=? WHERE path=?", encode(src), p); err != nil {
		t.Fatal(err)
	}
	s := mustUpdate(t, e, cfg)
	if s.FilesOpened != 1 {
		t.Fatal("staleness cleared on metadata alone without verifying readability")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
}

func TestColdAccountingOverflowRollsBackAndEagerCacheReopens(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	a := testPi("a", 0)
	a["message"].(map[string]any)["usage"].(map[string]any)["input"] = json.Number("9223372036854775807")
	b := testPi("b", 0)
	b["message"].(map[string]any)["usage"].(map[string]any)["input"] = 1
	writeRows(t, p, testHeader("s", "/workspace", ""), a, b)
	if _, err := e.Update(testContext, cfg, false); err == nil {
		t.Fatal("cold aggregate overflow accepted")
	}
	for _, table := range []string{"sources", "observations", "selected_requests", "priced_requests", "minute_bins", "settings"} {
		var n int
		e.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n)
		if (table != "settings" && n != 0) || (table == "settings" && n != 2) {
			t.Fatalf("cold overflow retained %s", table)
		}
	}
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	s := mustUpdate(t, e, cfg)
	if s.RequestsRepriced != 1 {
		t.Fatal("first scan didn't eagerly populate cache")
	}
	want := mustReport(t, e, ReportQuery{})
	e.Close()
	var err error
	e, err = Open(testContext, db, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	assertNoop(t, mustUpdate(t, e, cfg))
	if got := mustReport(t, e, ReportQuery{}); !reflect.DeepEqual(want, got) {
		t.Fatal("default first generation not durable")
	}
}
func TestCustomFirstReportSwapFailurePreservesDefaultCache(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	writeRows(t, p, testHeader("s", "/workspace", ""), testPi("a", 3))
	mustUpdate(t, e, cfg)
	defaultPrices, err := e.Prices(testContext)
	if err != nil || len(defaultPrices) != 1 {
		t.Fatal("no eager default price")
	}
	var generation string
	e.db.QueryRow("SELECT value FROM settings WHERE key='generation'").Scan(&generation)
	if _, err = e.db.Exec("CREATE TRIGGER fail_reprice BEFORE INSERT ON priced_requests BEGIN SELECT RAISE(ABORT,'synthetic'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.Report(testContext, ReportQuery{Mode: "historical", Now: testNow}); err == nil {
		t.Fatal("custom reprice trigger didn't abort")
	}
	var after string
	e.db.QueryRow("SELECT value FROM settings WHERE key='generation'").Scan(&after)
	prices, _ := e.Prices(testContext)
	if after != generation || !reflect.DeepEqual(prices, defaultPrices) || len(mustEvents(t, e)) != 1 {
		t.Fatal("failed generation swap lost previous complete state")
	}
	e.db.Exec("DROP TRIGGER fail_reprice")
	r := mustReport(t, e, ReportQuery{Mode: "historical"})
	if r.Today.PricedEvents != 0 || r.Today.UnpricedEvents != 1 {
		t.Fatal("custom first report failed to reprice atomically")
	}
	assertNoop(t, mustUpdate(t, e, cfg))
}
