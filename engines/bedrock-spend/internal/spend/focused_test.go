package spend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func focusedFinish(t *testing.T, e *Engine, cfg SourceConfig, opts AdvanceOptions) {
	t.Helper()
	for i := 0; i < 10000; i++ {
		s, err := e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		if s.Complete {
			return
		}
	}
	t.Fatal("durable work did not complete")
}
func focusedCount(t *testing.T, e *Engine, q UsageQuery, role string) int {
	t.Helper()
	n := 0
	if err := e.VisitUsage(testContext, q, func(r UsageRow) error {
		if r.EvidenceRole == role {
			n++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func focusedOutput(t *testing.T, e *Engine) int64 {
	t.Helper()
	var total int64
	if err := e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.EvidenceRole == "selected-response" {
			total += val(r.Event.Tokens.Output)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return total
}

func TestFocusedReplacementPreservesPublishedFacts(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl")
	old := []map[string]any{testHeader("s", repo, "")}
	for i := 0; i < 192; i++ {
		old = append(old, testPi(fmt.Sprintf("old-%d", i), 1))
	}
	writeRows(t, p, old...)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	ro, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	writeRows(t, p, testHeader("s", repo, ""), testPi("new-1", 3), testPi("new-2", 4))
	opts := AdvanceOptions{MaxLines: 3, MaxBytes: 2048}
	state, err := e.Advance(testContext, cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	if state.Complete || focusedCount(t, ro, UsageQuery{}, "selected-response") != 192 {
		t.Fatal("first replacement batch destroyed prior projection", state)
	}
	var observations int
	if err = e.db.QueryRowContext(testContext, "SELECT count(*) FROM observations WHERE path=?", p).Scan(&observations); err != nil {
		t.Fatal(err)
	}
	if observations != 192 {
		t.Fatal("destructive first replacement batch", observations)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, err = e.Advance(ctx, cfg, opts); err != context.Canceled {
		t.Fatal(err)
	}
	if focusedCount(t, ro, UsageQuery{}, "selected-response") != 192 {
		t.Fatal("cancelled replacement lost old facts")
	}
	if err = e.Close(); err != nil {
		t.Fatal(err)
	}
	e, err = Open(testContext, db, Options{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	for i := 0; i < 10000 && !state.Complete; i++ {
		state, err = e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		n := focusedCount(t, ro, UsageQuery{}, "selected-response")
		if !state.Complete && (n != 192 || focusedOutput(t, ro) != 192) {
			t.Fatalf("partial queue published partial replacement: %d, %+v", n, state)
		}
	}
	if !state.Complete || focusedCount(t, ro, UsageQuery{}, "selected-response") != 2 || focusedOutput(t, ro) != 7 {
		t.Fatal("replacement not exact", state)
	}
	focusedFinish(t, e, cfg, opts)
	if focusedCount(t, ro, UsageQuery{}, "selected-response") != 2 {
		t.Fatal("duplicate accounting after warm advance")
	}
}
func focusedV2(t *testing.T, seq int) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/cloud-v2-emitted.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	line := strings.SplitN(string(data), "\n", 2)[0]
	r, err := parseRow([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	writer := r["writer_id"].(string)
	r["sequence"] = seq
	r["observation_id"] = fmt.Sprintf("%s:%d", writer, seq)
	r["operation_id"] = fmt.Sprintf("local:%032x", seq)
	return r
}
func TestFocusedMetadataReplacementPreservesPublishedFacts(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	p := filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl")
	old := []map[string]any{}
	for i := 1; i <= 96; i++ {
		old = append(old, focusedV2(t, i))
	}
	writeRows(t, p, old...)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	ro, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	writeRows(t, p, focusedV2(t, 200), focusedV2(t, 201))
	opts := AdvanceOptions{MaxLines: 2, MaxBytes: 20000}
	state, err := e.Advance(testContext, cfg, opts)
	if err != nil {
		t.Fatal(err)
	}
	if state.Complete || focusedCount(t, ro, UsageQuery{}, "independent-operation") != 96 {
		t.Fatal("first metadata replacement discarded prior evidence", state)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, err = e.Advance(ctx, cfg, opts); err != context.Canceled {
		t.Fatal(err)
	}
	for i := 0; i < 10000 && !state.Complete; i++ {
		state, err = e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		n := focusedCount(t, ro, UsageQuery{}, "independent-operation")
		if !state.Complete && n != 96 {
			t.Fatal("metadata work published incompletely", n, state)
		}
	}
	if !state.Complete || focusedCount(t, ro, UsageQuery{}, "independent-operation") != 2 {
		t.Fatal("metadata replacement incorrect", state)
	}
}
func TestFocusedFinalUnavailableRemainsFinal(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	stop := focusedV2(t, 1)
	stop["source"] = "turn.step"
	stop["phase"] = "stop"
	object(stop["usage"])["aggregation"] = "response-total"
	final := focusedV2(t, 2)
	final["operation_id"] = stop["operation_id"]
	final["source"] = "turn.step"
	final["phase"] = "result"
	final["usage"] = map[string]any{"state": "unavailable", "reason": "not-reported"}
	final["usage_details"] = map[string]any{}
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/.cloud-usage/claude-v2/a.jsonl"), stop, final)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	finals, fallback := 0, 0
	if err := e.VisitUsage(testContext, UsageQuery{}, func(r UsageRow) error {
		if r.EvidenceRole == "independent-operation" {
			finals++
			if r.Event.AccountingEvidence["phase"] != "result" {
				t.Fatal("incomplete final lost to stop", r.Event.AccountingEvidence)
			}
			for _, w := range r.Event.Warnings {
				if w == "stop-only-partial-coverage" {
					t.Fatal("false stop-only claim")
				}
			}
		}
		if r.EvidenceRole == "diagnostic" && r.Event.AccountingEvidence["phase"] == "stop" {
			fallback++
			if val(r.Event.Tokens.Input) != 2 {
				t.Fatal("lost observed stop fallback")
			}
			if !strings.Contains(strings.Join(r.Event.Warnings, ","), "overlapping-stop-fallback") {
				t.Fatal("fallback not explicitly labelled")
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if finals != 1 || fallback != 1 {
		t.Fatal(finals, fallback)
	}
}
func TestFocusedRegisteredContainment(t *testing.T) {
	e, _, repo, _ := testEngine(t, 1)
	parent := filepath.Dir(repo)
	child := filepath.Join(parent, "parent", "repo")
	sibling := filepath.Join(parent, "parent-prefix", "repo")
	for _, p := range []string{child, sibling} {
		if err := os.MkdirAll(filepath.Join(p, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		writeRows(t, filepath.Join(p, ".yolo/home/pi/agent/sessions/a.jsonl"), testHeader(p, p, ""), testPi("a", 1))
	}
	cfg := SourceConfig{WorkspaceRoots: []string{filepath.Join(parent, "parent"), filepath.Join(parent, "parent-prefix")}}
	focusedFinish(t, e, cfg, AdvanceOptions{})
	if n := focusedCount(t, e, UsageQuery{WorkspaceRoots: []string{filepath.Join(parent, "parent")}}, "selected-response"); n != 1 {
		t.Fatal("descendant omitted or sibling prefix authorized", n)
	}
	cfg.WorkspaceRoots = []string{filepath.Join(parent, "parent")}
	focusedFinish(t, e, cfg, AdvanceOptions{})
	if n := focusedCount(t, e, UsageQuery{WorkspaceRoots: cfg.WorkspaceRoots}, "selected-response"); n != 1 {
		t.Fatal("removed inventory leaked", n)
	}
}
func TestFocusedLegacyMetadataReplacementPreservesPrice(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 1)
	writeRows(t, filepath.Join(repo, ".yolo/home/claude/projects/a.jsonl"), joinedClaude("msg_a", "r", 1))
	old := []map[string]any{}
	for i := 1; i <= 96; i++ {
		old = append(old, metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_BEDROCK", i))
	}
	writeRows(t, metadataPath(repo), old...)
	focusedFinish(t, e, cfg, AdvanceOptions{})
	ro, err := OpenReadOnly(testContext, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	before := metadataPrice(t, ro)
	if before.Status != "priced" {
		t.Fatal(before)
	}
	writeRows(t, metadataPath(repo), metadataFixture("claude-session", "r", "CLAUDE_CODE_USE_VERTEX", 200))
	opts := AdvanceOptions{MaxLines: 2, MaxBytes: 20000}
	for i := 0; i < 10000; i++ {
		state, err := e.Advance(testContext, cfg, opts)
		if err != nil {
			t.Fatal(err)
		}
		price := metadataPrice(t, ro)
		if state.Complete {
			if price.Status != "excluded" {
				t.Fatal("replacement retained old provider proof", price)
			}
			focusedFinish(t, e, cfg, opts)
			if metadataPrice(t, ro).Status != "excluded" {
				t.Fatal("warm advance duplicated prior proof")
			}
			return
		}
		if price.Status != before.Status || price.KnownCostUSD != before.KnownCostUSD {
			t.Fatal("partial metadata replacement revoked old price", price)
		}
	}
	t.Fatal("legacy metadata replacement never published")
}

func TestFocusedEngineRejectsNestedProducerState(t *testing.T) {
	for _, suffix := range []string{".claude/state", ".pi/state", ".yolo/home/claude/projects/state", ".yolo/agent-activity/state"} {
		t.Run(suffix, func(t *testing.T) {
			root := t.TempDir()
			repo := filepath.Join(root, "child")
			if err := os.MkdirAll(filepath.Join(repo, ".git"), 0700); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(repo, suffix, "cache.sqlite")
			e, err := Open(testContext, db, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer e.Close()
			if _, err = e.Advance(testContext, SourceConfig{WorkspaceRoots: []string{root}}, AdvanceOptions{}); err == nil {
				t.Fatal("nested producer state accepted")
			}
		})
	}
}
