package ledger

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

func TestMigrateV7ToV8(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: true}.ev()),
	)
	before := snap(t, s)
	g := gen(t, s)
	s.Close()

	// Downgrade to schema 7 by dropping verdicts and setting user_version = 7.
	path := filepath.Join(dir, FileName)
	rawDB(t, path,
		`DROP TABLE verdicts`,
		`PRAGMA user_version = 7`,
	)
	if _, err := OpenReadOnly(ctx, dir, cat); err == nil {
		t.Fatal("reader opened a schema 7 ledger")
	}

	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if wantGen := g + int64(SchemaVersion-7); gen(t, s) != wantGen {
		t.Errorf("generation = %d, want %d", gen(t, s), wantGen)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v7"); err != nil {
		t.Errorf("backup .bak-v7 missing: %v", err)
	}

	// Reopening is idempotent and does not bump generation again.
	g2 := gen(t, s)
	s.Close()
	s = openAt(t, dir, cat)
	if gen(t, s) != g2 {
		t.Errorf("reopen bumped generation: %d -> %d", g2, gen(t, s))
	}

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
}

func TestVerdictRecordAndListValidation(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))

	// Invalid value rejected.
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: "maybe"}); !errors.Is(err, ErrInvalidVerdict) {
		t.Fatalf("invalid value err = %v, want %v", err, ErrInvalidVerdict)
	}
	// Non-human source rejected.
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, Source: "auto"}); !errors.Is(err, ErrInvalidVerdictSource) {
		t.Fatalf("non-human source err = %v, want %v", err, ErrInvalidVerdictSource)
	}
	// Missing both session_id and run_id rejected.
	if _, err := s.RecordVerdict(ctx, Verdict{Value: VerdictKeep}); !errors.Is(err, ErrMissingVerdictTarget) {
		t.Fatalf("missing target err = %v, want %v", err, ErrMissingVerdictTarget)
	}

	t1 := t0
	t2 := t0.Add(time.Minute)
	t3 := t0.Add(2 * time.Minute)

	v1, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, RecordedAt: t1, Note: "clean"})
	if err != nil {
		t.Fatalf("RecordVerdict keep: %v", err)
	}
	if v1.Source != VerdictSourceHuman || v1.ScaleVersion != DefaultVerdictScale || v1.VerdictID == "" {
		t.Fatalf("unexpected defaults: %+v", v1)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s2", RunID: "r2", Value: VerdictRedo, RecordedAt: t2}); err != nil {
		t.Fatalf("RecordVerdict redo: %v", err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{RunID: "r3", Value: VerdictDiscard, RecordedAt: t3}); err != nil {
		t.Fatalf("RecordVerdict discard: %v", err)
	}

	// List all newest first.
	all, err := s.ListVerdicts(ctx, VerdictFilter{})
	if err != nil {
		t.Fatalf("ListVerdicts: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}
	if all[0].Value != VerdictDiscard || all[1].Value != VerdictRedo || all[2].Value != VerdictKeep {
		t.Fatalf("unexpected order: %+v", all)
	}

	// Filter by session and value via Reader.
	r, err := OpenReadOnly(ctx, dir, embedded(t))
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()

	bySess, err := r.ListVerdicts(ctx, VerdictFilter{SessionID: "s2"})
	if err != nil || len(bySess) != 1 || bySess[0].RunID != "r2" {
		t.Fatalf("bySess = %+v, err = %v", bySess, err)
	}
	byVal, err := r.ListVerdicts(ctx, VerdictFilter{Value: VerdictKeep})
	if err != nil || len(byVal) != 1 || byVal[0].VerdictID != v1.VerdictID {
		t.Fatalf("byVal = %+v, err = %v", byVal, err)
	}
}

func TestVerdictCostPerKeptOutcome(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)

	// Session s1: 1 priced response (1M input * $1/M = $1.00)
	c1 := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, c1,
		rl(rsp{run: claudeKey("s1", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(1_000_000), out: ip(0), terminal: true}.ev()),
	)
	// Session s2: 1 priced response (2M input * $1/M = $2.00)
	c2 := fileCursor(t, s, event.Claude, "/p/s2.jsonl", "ws", "s2", "", false)
	apply(t, s, c2,
		rl(rsp{run: claudeKey("s2", ""), id: "m2", model: "claude-test-1", at: t0.Add(time.Minute), in: ip(2_000_000), out: ip(0), terminal: true}.ev()),
	)
	// Session s3: 1 unpriced response (unknown model) and NO verdict
	c3 := fileCursor(t, s, event.Claude, "/p/s3.jsonl", "ws", "s3", "", false)
	apply(t, s, c3,
		rl(rsp{run: claudeKey("s3", ""), id: "m3", model: "claude-nope-1", at: t0.Add(2 * time.Minute), out: ip(5), terminal: true}.ev()),
	)

	// Before any verdicts: CostPerKeptUSD must be nil, and missing verdicts are unrated (never discard).
	res0, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws"})
	if err != nil {
		t.Fatalf("CostPerKeptOutcome(0): %v", err)
	}
	if res0.CostPerKeptUSD != nil {
		t.Fatalf("expected nil CostPerKeptUSD with 0 kept, got %v", *res0.CostPerKeptUSD)
	}
	if res0.VerdictCoverage.TotalUnits != 3 || res0.VerdictCoverage.UnratedUnits != 3 || res0.VerdictCoverage.DiscardCount != 0 {
		t.Fatalf("missing verdicts coalesced or miscounted: %+v", res0.VerdictCoverage)
	}

	// Record s1=keep, s2=redo; leave s3 unrated.
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, RecordedAt: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s2", Value: VerdictRedo, RecordedAt: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	res, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws"})
	if err != nil {
		t.Fatalf("CostPerKeptOutcome: %v", err)
	}
	if res.KeptCount != 1 {
		t.Fatalf("KeptCount = %d, want 1", res.KeptCount)
	}
	if res.CostPerKeptUSD == nil || math.Abs(*res.CostPerKeptUSD-res.SumKnownUSD) > 1e-9 {
		t.Fatalf("CostPerKeptUSD = %v, SumKnownUSD = %v", res.CostPerKeptUSD, res.SumKnownUSD)
	}
	// Pricing coverage: 2 priced out of 3 responses.
	if res.PricingCoverage.TotalResponses != 3 || res.PricingCoverage.PricedResponses != 2 || res.PricingCoverage.UnpricedResponses != 1 {
		t.Fatalf("PricingCoverage = %+v", res.PricingCoverage)
	}
	if math.Abs(res.PricingCoverage.Ratio-(2.0/3.0)) > 1e-9 {
		t.Fatalf("PricingCoverage.Ratio = %v, want 2/3", res.PricingCoverage.Ratio)
	}
	// Verdict coverage: 2 rated (1 keep, 1 redo, 0 discard) out of 3 units, 1 unrated.
	if res.VerdictCoverage.TotalUnits != 3 || res.VerdictCoverage.RatedUnits != 2 || res.VerdictCoverage.UnratedUnits != 1 ||
		res.VerdictCoverage.KeepCount != 1 || res.VerdictCoverage.RedoCount != 1 || res.VerdictCoverage.DiscardCount != 0 {
		t.Fatalf("VerdictCoverage = %+v", res.VerdictCoverage)
	}
	if math.Abs(res.VerdictCoverage.Ratio-(2.0/3.0)) > 1e-9 {
		t.Fatalf("VerdictCoverage.Ratio = %v, want 2/3", res.VerdictCoverage.Ratio)
	}

	// Latest verdict wins if s2 is updated to keep.
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s2", Value: VerdictKeep, RecordedAt: t0.Add(3 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	res2, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.KeptCount != 2 || res2.VerdictCoverage.RedoCount != 0 {
		t.Fatalf("latest verdict did not replace prior: %+v", res2.VerdictCoverage)
	}
	if res2.CostPerKeptUSD == nil || math.Abs(*res2.CostPerKeptUSD-(res2.SumKnownUSD/2.0)) > 1e-9 {
		t.Fatalf("CostPerKeptUSD = %v, want %v", res2.CostPerKeptUSD, res2.SumKnownUSD/2.0)
	}
}
