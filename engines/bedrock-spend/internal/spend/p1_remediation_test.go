package spend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSelectionReductionWorkspaceAttributionPrecedence(t *testing.T) {
	wsEv := Event{
		EventID:         "k1",
		Agent:           "pi",
		Project:         ptr("/workspace/repo"),
		MappedCwd:       ptr("/workspace/repo"),
		Cwd:             ptr("/workspace/repo"),
		SourceWorkspace: ptr("/workspace/repo"),
		Tokens:          Tokens{Output: integer(10)},
	}
	nativeEv := Event{
		EventID:         "k1",
		Agent:           "pi",
		Project:         ptr("native:pi"),
		MappedCwd:       ptr("/other"),
		Cwd:             ptr("/other"),
		SourceWorkspace: nil,
		Tokens:          Tokens{Output: integer(100)},
	}
	var r selectionReduction
	r.add(wsEv, false)
	r.add(nativeEv, false)
	final := replacementReducerFinalEvent("k1", r)
	if val(final.Tokens.Output) != 100 {
		t.Fatalf("expected highest-ranked usage output=100, got %d", val(final.Tokens.Output))
	}
	if str(final.SourceWorkspace) != "/workspace/repo" || str(final.Project) != "/workspace/repo" || str(final.MappedCwd) != "/workspace/repo" || str(final.Cwd) != "/workspace/repo" {
		t.Fatalf("lost workspace attribution precedence: project=%q mapped=%q cwd=%q ws=%q", str(final.Project), str(final.MappedCwd), str(final.Cwd), str(final.SourceWorkspace))
	}
}

func TestPreflightReplacementFactsClosesRows(t *testing.T) {
	e, _, _, _ := testEngine(t, 1)
	defer e.Close()
	e.db.SetMaxOpenConns(1)
	tx, err := e.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_groups(key,label,missing,first_path,first_offset,done,copy) VALUES('k1','k1',0,'a.jsonl',0,1,0)"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_facts(path,offset,key,fp,event,stamp) VALUES('a.jsonl',0,'k1','fp1','{}','2026-10-08T12:00:00Z')"); err != nil {
		t.Fatal(err)
	}
	budget := replacementWorkBudget{lineLimit: 100, byteLimit: 1 << 20}
	count, fits, _, err := preflightReplacementFacts(testContext, tx, &budget)
	if err != nil || count != 1 || !fits {
		t.Fatalf("preflightReplacementFacts count=%d fits=%v err=%v", count, fits, err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO settings(key,value) VALUES('preflight_probe','ok')"); err != nil {
		t.Fatalf("tx unusable after preflightReplacementFacts (leaked rows?): %v", err)
	}
}

func TestReduceReplacementPairsDiagnosticsAndConflictCounts(t *testing.T) {
	e, _, _, _ := testEngine(t, 1)
	defer e.Close()
	tx, err := e.db.BeginTx(testContext, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	// Pair 1: matched with identity conflict, had stale unmatched diagnostic.
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_metadata_sources(path,state) VALUES('m1.jsonl','{}'),('m2.jsonl','{}')"); err != nil {
		t.Fatal(err)
	}
	rec1 := encode(ClaudeMetadataRecord{SessionID: ptr("s1"), RequestID: ptr("r1")})
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_metadata_records(path,offset,writer_id,sequence,session_id,request_id,fact) VALUES('m1.jsonl',0,'w1',1,'s1','r1',?)", rec1); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_metadata_diagnostics(path,offset,code) VALUES('m1.jsonl',0,'claude-metadata-unmatched')"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO selected_requests(id,event) VALUES('req-1','{}')"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_request_keys(request,session_id,request_id) VALUES('req-1','s1','r1')"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_request_identity(request,state,session_id,request_id,evidence) VALUES('req-1','conflict','s1','r1','[]')"); err != nil {
		t.Fatal(err)
	}
	pair1State := pairReduction{Scanned: true, PriceRequest: "req-1", Count: 1, Active: true}
	if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES('s1','r1',?,0)", encode(pair1State)); err != nil {
		t.Fatal(err)
	}

	// Pair 2: unmatched, should receive claude-metadata-unmatched diagnostic.
	rec2 := encode(ClaudeMetadataRecord{SessionID: ptr("s2"), RequestID: ptr("r2")})
	if _, err := tx.ExecContext(testContext, "INSERT INTO claude_metadata_records(path,offset,writer_id,sequence,session_id,request_id,fact) VALUES('m2.jsonl',0,'w1',2,'s2','r2',?)", rec2); err != nil {
		t.Fatal(err)
	}
	pair2State := pairReduction{Scanned: true, PriceRequest: "", Count: 1, Active: true}
	if _, err := tx.ExecContext(testContext, "INSERT INTO replacement_pairs(session,request,state,done) VALUES('s2','r2',?,0)", encode(pair2State)); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		if _, _, err := reduceReplacementPairs(testContext, tx, 10); err != nil {
			t.Fatal(err)
		}
	}

	var diag1 int
	if err := tx.QueryRowContext(testContext, "SELECT count(*) FROM claude_metadata_diagnostics WHERE path='m1.jsonl' AND code='claude-metadata-unmatched'").Scan(&diag1); err != nil {
		t.Fatal(err)
	}
	if diag1 != 0 {
		t.Fatalf("matched pair retained stale claude-metadata-unmatched diagnostic")
	}
	var diag2 int
	if err := tx.QueryRowContext(testContext, "SELECT count(*) FROM claude_metadata_diagnostics WHERE path='m2.jsonl' AND code='claude-metadata-unmatched'").Scan(&diag2); err != nil {
		t.Fatal(err)
	}
	if diag2 != 1 {
		t.Fatalf("unmatched pair missing claude-metadata-unmatched diagnostic")
	}
	var rawKeyState string
	if err := tx.QueryRowContext(testContext, "SELECT state FROM claude_metadata_key_state WHERE session_id='s1' AND request_id='r1'").Scan(&rawKeyState); err != nil {
		t.Fatal(err)
	}
	var ks metadataKeyState
	if err := decode(rawKeyState, &ks); err != nil {
		t.Fatal(err)
	}
	if !ks.Conflict {
		t.Fatalf("expected Conflict=true for identity-conflict pair, got %+v", ks)
	}
	summary, err := metadataSummary(testContext, tx)
	if err != nil {
		t.Fatal(err)
	}
	if summary.ConflictKeys != 1 {
		t.Fatalf("expected ConflictKeys=1, got %+v", summary)
	}
}

func TestBoundedAdvanceDefersAllSeededPathsWhenDeferred(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()

	piDir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	pathA := filepath.Join(piDir, "a.jsonl")
	pathB := filepath.Join(piDir, "b.jsonl")

	writeRows(t, pathA,
		map[string]any{"type": "session", "version": 3, "id": "sess-a", "cwd": "/workspace/old-a"},
		map[string]any{"type": "message", "id": "msg-a1", "timestamp": "2026-10-08T12:00:00Z", "message": map[string]any{
			"role": "assistant", "provider": "amazon-bedrock", "api": "bedrock-converse-stream",
			"model": "global.openai.gpt-6.1-sol", "timestamp": int64(1791451200000),
			"usage": map[string]any{"input": 2, "output": 10, "cacheRead": 0, "cacheWrite": 0},
		}},
	)
	writeRows(t, pathB,
		map[string]any{"type": "session", "version": 3, "id": "sess-b", "cwd": "/workspace/old-b"},
		map[string]any{"type": "message", "id": "msg-b1", "timestamp": "2026-10-08T12:01:00Z", "message": map[string]any{
			"role": "assistant", "provider": "amazon-bedrock", "api": "bedrock-converse-stream",
			"model": "global.openai.gpt-6.1-sol", "timestamp": int64(1791451260000),
			"usage": map[string]any{"input": 2, "output": 10, "cacheRead": 0, "cacheWrite": 0},
		}},
		map[string]any{"type": "message", "id": "msg-b2", "timestamp": "2026-10-08T12:02:00Z", "message": map[string]any{
			"role": "assistant", "provider": "amazon-bedrock", "api": "bedrock-converse-stream",
			"model": "global.openai.gpt-6.1-sol", "timestamp": int64(1791451320000),
			"usage": map[string]any{"input": 2, "output": 10, "cacheRead": 0, "cacheWrite": 0},
		}},
		map[string]any{"type": "message", "id": "msg-b3", "timestamp": "2026-10-08T12:03:00Z", "message": map[string]any{
			"role": "assistant", "provider": "amazon-bedrock", "api": "bedrock-converse-stream",
			"model": "global.openai.gpt-6.1-sol", "timestamp": int64(1791451380000),
			"usage": map[string]any{"input": 2, "output": 10, "cacheRead": 0, "cacheWrite": 0},
		}},
	)

	if _, err := e.Advance(testContext, cfg, AdvanceOptions{}); err != nil {
		t.Fatal(err)
	}

	// Change PathMaps (triggers reselectAll) and run bounded Advance with MaxLines=2.
	// pathA (1 observation) seeds into keys/fps before cap; pathB (3 observations) exceeds MaxLines=2 and defers.
	cfg.PathMaps = map[string]string{"/workspace/old-a": "/workspace/mapped-a"}
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{MaxLines: 2}); err != nil {
		t.Fatal(err)
	}

	var pendingCount int
	if err := e.db.QueryRowContext(testContext, "SELECT count(*) FROM replacement_pending_paths WHERE path=?", pathA).Scan(&pendingCount); err != nil {
		t.Fatal(err)
	}
	if pendingCount != 1 {
		t.Fatalf("seeded path %s was dropped from replacement_pending_paths when bounded Advance deferred", pathA)
	}
}

func TestUnreadableUnchangedSourceAndMetadataTransitionsToStaleOnce(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()

	transcript := filepath.Join(repo, ".yolo/home/claude/projects/unreadable.jsonl")
	meta := metadataPath(repo)
	row := joinedClaude("msg-u1", "req-u1", 10)
	writeRows(t, transcript, row)
	writeRows(t, meta, metadataFixture(row["sessionId"].(string), "req-u1", "CLAUDE_CODE_USE_BEDROCK", 1))

	mustUpdate(t, e, cfg)

	var d discovery
	stats := ScanStats{metadataPairs: map[joinKey]bool{}, metadataRequests: map[string]bool{}}
	if err := e.transaction(testContext, func(tx sqlRunner) error {
		var err error
		d, err = e.discover(testContext, tx, cfg, &stats)
		if err != nil {
			return err
		}
		for i := range d.MetadataSources {
			if d.MetadataSources[i].Path == meta {
				d.MetadataSources[i].ReadPath = filepath.Join(repo, "missing-meta.jsonl")
			}
		}
		if err := e.updateClaudeMetadata(testContext, tx, &d, false, &stats, AdvanceOptions{}); err != nil {
			return err
		}
		return reconcileClaudeMetadata(testContext, tx, &stats)
	}); err != nil {
		t.Fatal(err)
	}

	unreadableMeta := 0
	for _, w := range d.MetadataWarnings {
		if w.Path == meta && w.Code == "claude-metadata-unreadable-source" {
			unreadableMeta++
		}
	}
	if unreadableMeta != 1 {
		t.Fatalf("expected 1 claude-metadata-unreadable-source warning for %s, got %d (warnings=%+v)", meta, unreadableMeta, d.MetadataWarnings)
	}

	var rawBM string
	if err := e.db.QueryRowContext(testContext, "SELECT state FROM claude_billing_metadata LIMIT 1").Scan(&rawBM); err != nil {
		t.Fatal(err)
	}
	var bm BillingMetadata
	if err := decode(rawBM, &bm); err != nil {
		t.Fatal(err)
	}
	if bm.Status != "stale" || bm.Enriched {
		t.Fatalf("expected claude_billing_metadata stale & Enriched=false, got %+v", bm)
	}

	if os.Geteuid() != 0 {
		if err := os.Chmod(transcript, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(transcript, 0o644) })
		for range 5 {
			st, err := e.Advance(testContext, cfg, AdvanceOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if st.Phase == "failed" {
				break
			}
		}
		var rawSel string
		if err := e.db.QueryRowContext(testContext, "SELECT event FROM selected_requests WHERE id='claude:msg-u1'").Scan(&rawSel); err != nil {
			t.Fatal(err)
		}
		var sel Event
		if err := decode(rawSel, &sel); err != nil {
			t.Fatal(err)
		}
		hasStale := false
		for _, w := range sel.Warnings {
			if w == "stale-source" {
				hasStale = true
			}
		}
		if !hasStale {
			t.Fatalf("expected stale-source warning on selected request, got warnings=%v", sel.Warnings)
		}
	}
}

func TestReportGenerationChangeDuringActiveReplacementPreservesConsistency(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	defer e.Close()

	piDir := filepath.Join(repo, ".yolo/home/pi/agent/sessions")
	pathA := filepath.Join(piDir, "rep.jsonl")
	writeRows(t, pathA,
		map[string]any{"type": "session", "version": 3, "id": "sess-r", "cwd": repo},
		map[string]any{"type": "message", "id": "msg-r1", "timestamp": "2026-11-05T20:00:00Z", "message": map[string]any{
			"role": "assistant", "provider": "amazon-bedrock", "api": "bedrock-converse-stream",
			"model": "global.openai.gpt-6.1-sol", "timestamp": int64(1793908800000),
			"usage": map[string]any{"input": 0, "output": 100, "cacheRead": 0, "cacheWrite": 272001},
		}},
	)
	if _, err := e.Advance(testContext, cfg, AdvanceOptions{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 5, 21, 0, 0, 0, time.UTC)
	r1, err := e.Report(testContext, ReportQuery{Mode: "best_available", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if str(r1.Today.Summary.CostUSD) != "1.361505" {
		t.Fatalf("unexpected baseline cost: %s", str(r1.Today.Summary.CostUSD))
	}

	var genBefore string
	if err := e.db.QueryRowContext(testContext, "SELECT value FROM settings WHERE key='generation'").Scan(&genBefore); err != nil {
		t.Fatal(err)
	}

	// Freeze the request and activate replacement_publication, then remove from selected_requests
	// to simulate an active/mid-replacement window.
	if _, err := e.db.ExecContext(testContext, `INSERT INTO replacement_frozen_requests(id,event,price,billing,stamp,project,agent,model,contribution)
		SELECT s.id,s.event,p.price,NULL,p.stamp,p.project,p.agent,p.model,p.contribution
		FROM selected_requests s JOIN priced_requests p ON p.id=s.id`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(testContext, `INSERT INTO replacement_frozen_bins SELECT * FROM minute_bins`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(testContext, `UPDATE replacement_publication SET active=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(testContext, `DELETE FROM selected_requests`); err != nil {
		t.Fatal(err)
	}

	// Query with a different mode ("historical") while replacement_publication.active == 1.
	// Note: historical mode on 2026-11-05T20:00:00Z still prices at 1.361505, so let's also test
	// with a custom catalog or verify generation was NOT mutated and frozen rows are repriced!
	c, err := loadCatalog(nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range c.Entries {
		if c.Entries[i].Model == "openai.gpt-6.1-sol" {
			c.Entries[i].Output = "100"
		}
	}
	r2, err := e.Report(testContext, ReportQuery{Mode: "as_of_current_rates", Catalog: []byte(encode(c)), Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if str(r2.Today.Summary.CostUSD) == "1.361505" {
		t.Fatalf("Report served stale G1 frozen price %s instead of repricing for new catalog", str(r2.Today.Summary.CostUSD))
	}
	var genAfter string
	if err := e.db.QueryRowContext(testContext, "SELECT value FROM settings WHERE key='generation'").Scan(&genAfter); err != nil {
		t.Fatal(err)
	}
	if genAfter != genBefore {
		t.Fatalf("Report mutated settings['generation'] during active replacement: %s -> %s", genBefore, genAfter)
	}
}
