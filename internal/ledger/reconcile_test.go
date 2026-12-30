package ledger

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

func TestMigrateV6ToV7(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: true}.ev()),
		rl(rsp{run: k, id: "m2", model: "claude-nope-1", at: t0.Add(time.Minute), out: ip(5), terminal: true}.ev()),
	)
	before := snap(t, s)
	g := gen(t, s)
	s.Close()

	// Downgrade to schema 6 by dropping v7 tables and setting user_version = 6.
	path := filepath.Join(dir, FileName)
	rawDB(t, path,
		`DROP TABLE fact_price_history`,
		`DROP TABLE reconciliation_findings`,
		`PRAGMA user_version = 6`,
	)
	if _, err := OpenReadOnly(ctx, dir, cat); err == nil {
		t.Fatal("reader opened a schema 6 ledger")
	}

	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if gen(t, s) <= g {
		t.Errorf("generation = %d, want > %d", gen(t, s), g)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v6"); err != nil {
		t.Errorf("backup .bak-v6 missing: %v", err)
	}

	// Store.Verify must pass after migration.
	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly after migration: %v", err)
	}
	defer r.Close()
	v, err := r.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !v.OK {
		t.Errorf("Verify failed: %+v", v.Differences)
	}

	// Existing facts were backfilled into fact_price_history.
	var factID int64
	if err := s.db.QueryRow(`SELECT id FROM facts WHERE response_id = 'm1'`).Scan(&factID); err != nil {
		t.Fatal(err)
	}
	hist, err := s.FactPriceHistory(ctx, factID)
	if err != nil {
		t.Fatalf("FactPriceHistory: %v", err)
	}
	if len(hist) != 1 || hist[0].CatalogRevision != "r1" || !hist[0].Priced || hist[0].CostPico == 0 {
		t.Errorf("backfilled price history = %+v", hist)
	}
}

func TestFactPriceHistoryAcrossIngestAndReprice(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, testCatalog(t, "r1", "1"))
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")

	// Initial ingest: 1000 input @ 1 + 10 output @ 2 + 100 cache_read (default in rsp.ev) @ 1 = 1120 * 1e6 pico
	apply(t, s, c, rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: false}.ev()))
	var factID int64
	if err := s.db.QueryRow(`SELECT id FROM facts WHERE response_id = 'm1'`).Scan(&factID); err != nil {
		t.Fatal(err)
	}
	h1, err := s.FactPriceHistory(ctx, factID)
	if err != nil {
		t.Fatal(err)
	}
	if len(h1) != 1 || h1[0].CatalogRevision != "r1" || h1[0].CostPico != 1120000000 {
		t.Fatalf("after initial ingest: %+v", h1)
	}

	// Follow-up ingest under same catalog revision updates tokens and r1's derivation row.
	apply(t, s, c, rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(20), terminal: true}.ev()))
	h1b, err := s.FactPriceHistory(ctx, factID)
	if err != nil {
		t.Fatal(err)
	}
	if len(h1b) != 1 || h1b[0].CatalogRevision != "r1" || h1b[0].CostPico != 1140000000 {
		t.Fatalf("after follow-up ingest: %+v", h1b)
	}
	s.Close()

	// Reprice under r2 (input=3): 1000*3 + 20*2 + 100*1 = 3140 * 1e6
	s = openAt(t, dir, testCatalog(t, "r2", "3"))
	if left, err := s.Reprice(ctx, 0); err != nil || left != 0 {
		t.Fatalf("reprice r2: left=%d err=%v", left, err)
	}
	s.Close()

	// Reprice under r3 (input=5): 1000*5 + 20*2 + 100*1 = 5140 * 1e6
	s = openAt(t, dir, testCatalog(t, "r3", "5"))
	if left, err := s.Reprice(ctx, 0); err != nil || left != 0 {
		t.Fatalf("reprice r3: left=%d err=%v", left, err)
	}

	// Observed token counts on facts must remain untouched.
	var inTok, outTok int64
	if err := s.db.QueryRow(`SELECT input, output FROM facts WHERE id = ?`, factID).Scan(&inTok, &outTok); err != nil {
		t.Fatal(err)
	}
	if inTok != 1000 || outTok != 20 {
		t.Errorf("observed tokens mutated: input=%d output=%d, want 1000/20", inTok, outTok)
	}

	// FactPriceHistory returns all 3 revisions in chronological order.
	hist, err := s.FactPriceHistory(ctx, factID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 3 {
		t.Fatalf("len(hist) = %d, want 3: %+v", len(hist), hist)
	}
	wantRevs := []string{"r1", "r2", "r3"}
	wantCosts := []int64{1140000000, 3140000000, 5140000000}
	for i := range hist {
		if hist[i].CatalogRevision != wantRevs[i] || hist[i].CostPico != wantCosts[i] {
			t.Errorf("hist[%d] = (%s, %d), want (%s, %d)",
				i, hist[i].CatalogRevision, hist[i].CostPico, wantRevs[i], wantCosts[i])
		}
	}

	// Read-only Reader also exposes FactPriceHistory and Verify passes.
	r, err := OpenReadOnly(ctx, dir, testCatalog(t, "r3", "5"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rHist, err := r.FactPriceHistory(ctx, factID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rHist, hist) {
		t.Errorf("reader history mismatch:\ngot:  %+v\nwant: %+v", rHist, hist)
	}
	v, err := r.Verify(ctx)
	if err != nil || !v.OK {
		t.Errorf("Verify failed: ok=%v err=%v diffs=%+v", v.OK, err, v.Differences)
	}
}

func TestReconciliationFindingsPersistenceAndDeduplication(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)

	// Empty slice is a no-op.
	g0 := gen(t, s)
	if err := s.RecordReconciliationFindings(ctx, nil); err != nil {
		t.Fatalf("empty RecordReconciliationFindings: %v", err)
	}
	if gen(t, s) != g0 {
		t.Errorf("empty findings bumped generation: %d -> %d", g0, gen(t, s))
	}

	obsTok := int64(1000)
	billTok := int64(1000)
	tokDrift := int64(0)
	obsCost := 1.00
	billCost := 1.50
	costDrift := -0.50
	driftRatio := -0.50 / 1.50

	batch1 := []reconcile.Finding{
		{
			Provider:    "kilo",
			ReasonClass: reconcile.ReasonNoProviderAPI,
			Detail:      "first run",
		},
		{
			Provider:    "zai",
			ReasonClass: reconcile.ReasonNoProviderAPI,
			Detail:      "no api",
		},
		{
			Provider:          "openrouter",
			Day:               "2026-12-07",
			Model:             "claude-test-1",
			ReasonClass:       reconcile.ReasonPriceMismatch,
			ObservedTokens:    &obsTok,
			BilledTokens:      &billTok,
			TokenDrift:        &tokDrift,
			ObservedShadowUSD: &obsCost,
			BilledCostUSD:     &billCost,
			CostDriftUSD:      &costDrift,
			DriftRatio:        &driftRatio,
			Detail:            "rate mismatch",
		},
		{
			Provider:    "anthropic",
			ReasonClass: reconcile.ReasonProviderUnreachable,
			Detail:      "timeout",
		},
	}
	if err := s.RecordReconciliationFindings(ctx, batch1); err != nil {
		t.Fatalf("batch1: %v", err)
	}

	// Second run: repeat no_provider_api for kilo (twice in same batch too).
	batch2 := []reconcile.Finding{
		{
			Provider:    "kilo",
			ReasonClass: reconcile.ReasonNoProviderAPI,
			Detail:      "second run",
		},
		{
			Provider:    "kilo",
			ReasonClass: reconcile.ReasonNoProviderAPI,
			Detail:      "third notice",
		},
	}
	if err := s.RecordReconciliationFindings(ctx, batch2); err != nil {
		t.Fatalf("batch2: %v", err)
	}

	got, err := s.ReconciliationFindings(ctx)
	if err != nil {
		t.Fatalf("ReconciliationFindings: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("len(findings) = %d, want 4: %+v", len(got), got)
	}

	// Sorted deterministically by (provider, day, model, reason_class).
	if got[0].Provider != "anthropic" || got[0].ReasonClass != reconcile.ReasonProviderUnreachable {
		t.Errorf("got[0] = %+v", got[0])
	}
	// Null numeric fields must remain nil, never coalesced to 0.
	if got[0].ObservedTokens != nil || got[0].BilledCostUSD != nil || got[0].DriftRatio != nil {
		t.Errorf("expected nil numeric pointers for provider_unreachable, got %+v", got[0])
	}
	if got[1].Provider != "kilo" || got[1].ReasonClass != reconcile.ReasonNoProviderAPI || got[1].Detail != "third notice" {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].Provider != "openrouter" || got[2].ReasonClass != reconcile.ReasonPriceMismatch {
		t.Errorf("got[2] = %+v", got[2])
	}
	if got[2].DriftRatio == nil || *got[2].DriftRatio != driftRatio {
		t.Errorf("got[2].DriftRatio = %v, want %v", got[2].DriftRatio, driftRatio)
	}
	if got[3].Provider != "zai" || got[3].ReasonClass != reconcile.ReasonNoProviderAPI {
		t.Errorf("got[3] = %+v", got[3])
	}

	// Read-only Reader returns the same findings.
	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	rGot, err := r.ReconciliationFindings(ctx)
	if err != nil {
		t.Fatalf("Reader.ReconciliationFindings: %v", err)
	}
	if !reflect.DeepEqual(rGot, got) {
		t.Errorf("reader findings mismatch:\ngot:  %+v\nwant: %+v", rGot, got)
	}
}

func TestObservedBucketsDB_UnsplitNotDoubleCounted(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES ('claude', 's-obs', '', 'main', '/repo')`)
	if err != nil {
		t.Fatalf("insert run: %v", err)
	}
	runID, _ := res.LastInsertId()

	const atMS int64 = 1_797_100_000_000
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO facts (
			harness, response_id, run_id, workspace, role, at_ms, model,
			terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
			priced, cost_pico, catalog_revision, bedrock, other_provider, channel, response_kind
		) VALUES ('claude', 'm-obs', ?, '/repo', 'main', ?, 'claude-test-1', 1, 100, 50, 200, 300, 100, 400, 1, 1000, 'r1', 1, '', 'metered', '')`,
		runID, atMS); err != nil {
		t.Fatalf("insert fact: %v", err)
	}

	buckets, err := s.ObservedBuckets(ctx)
	if err != nil {
		t.Fatalf("ObservedBuckets: %v", err)
	}
	if len(buckets) != 1 || buckets[0].Tokens == nil || *buckets[0].Tokens != 750 {
		t.Fatalf("ObservedBuckets = %+v, want single bucket with Tokens=750 (not 1150)", buckets)
	}
}
