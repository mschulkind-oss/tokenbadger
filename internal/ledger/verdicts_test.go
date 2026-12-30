package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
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

func TestMigrateV12ToV13(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	c := fileCursor(t, s, event.Claude, "/p/a.jsonl", "ws", "s1", "", false)
	k := claudeKey("s1", "")
	apply(t, s, c,
		rl(rsp{run: k, id: "m1", model: "claude-test-1", at: t0, in: ip(1000), out: ip(10), terminal: true}.ev()),
	)
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, RecordedAt: t0}); err != nil {
		t.Fatalf("RecordVerdict: %v", err)
	}
	before := snap(t, s)
	g := gen(t, s)
	s.Close()

	path := filepath.Join(dir, FileName)
	// Reader at SchemaVersion-1 should still read verdicts without error.
	rawDB(t, path, fmt.Sprintf(`PRAGMA user_version = %d`, SchemaVersion-1))
	r12, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly(v%d): %v", SchemaVersion-1, err)
	}
	vs12, err := r12.ListVerdicts(ctx, VerdictFilter{})
	if err != nil || len(vs12) != 1 || vs12[0].Tags != nil {
		r12.Close()
		t.Fatalf("ListVerdicts(v%d) = %+v, err = %v", SchemaVersion-1, vs12, err)
	}
	filtered12, err := r12.ListVerdicts(ctx, VerdictFilter{Tags: map[string]string{"seat": "build"}})
	if err != nil || len(filtered12) != 0 {
		r12.Close()
		t.Fatalf("ListVerdicts(v%d, tag) = %+v, err = %v", SchemaVersion-1, filtered12, err)
	}
	r12.Close()

	// Downgrade to schema 12 by dropping verdict_tags and setting user_version = 12.
	rawDB(t, path,
		`DROP TABLE verdict_tags`,
		`PRAGMA user_version = 12`,
	)

	// Reopening read-write migrates v12 -> SchemaVersion.
	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if wantGen := g + int64(SchemaVersion-12); gen(t, s) != wantGen {
		t.Errorf("generation = %d, want %d", gen(t, s), wantGen)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v12"); err != nil {
		t.Errorf("backup .bak-v12 missing: %v", err)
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

func TestVerdictStructuredTagsRoundTripAndFilter(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))

	// Invalid tags rejected across RecordVerdict, ListVerdicts, CostPerKeptOutcome.
	for _, bad := range []map[string]string{
		{"": "build"},
		{"  ": "build"},
		{"seat": ""},
		{"seat": "  "},
		{"seat": "build", " seat ": "review"},
	} {
		if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s1", Value: VerdictKeep, Tags: bad}); !errors.Is(err, ErrInvalidVerdictTag) {
			t.Fatalf("RecordVerdict(%v) err = %v, want %v", bad, err, ErrInvalidVerdictTag)
		}
		if _, err := s.ListVerdicts(ctx, VerdictFilter{Tags: bad}); !errors.Is(err, ErrInvalidVerdictTag) {
			t.Fatalf("ListVerdicts(%v) err = %v, want %v", bad, err, ErrInvalidVerdictTag)
		}
		if _, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Tags: bad}); !errors.Is(err, ErrInvalidVerdictTag) {
			t.Fatalf("CostPerKeptOutcome(%v) err = %v, want %v", bad, err, ErrInvalidVerdictTag)
		}
	}

	v1, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s1",
		Value:      VerdictKeep,
		RecordedAt: t0,
		Tags: map[string]string{
			" seat ":          " build ",
			"effort":          "high",
			"benchmark_id":    "bench-1",
			"escalation_cell": "cell-0",
		},
	})
	if err != nil {
		t.Fatalf("RecordVerdict v1: %v", err)
	}
	wantTags1 := map[string]string{
		"seat":            "build",
		"effort":          "high",
		"benchmark_id":    "bench-1",
		"escalation_cell": "cell-0",
	}
	if !reflect.DeepEqual(v1.Tags, wantTags1) {
		t.Fatalf("v1.Tags = %+v, want %+v", v1.Tags, wantTags1)
	}

	v2, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s2",
		RunID:      "r2",
		Value:      VerdictRedo,
		RecordedAt: t0.Add(time.Minute),
		Tags: map[string]string{
			"seat":   "review",
			"effort": "high",
		},
	})
	if err != nil {
		t.Fatalf("RecordVerdict v2: %v", err)
	}

	v3, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s3",
		Value:      VerdictDiscard,
		RecordedAt: t0.Add(2 * time.Minute),
	})
	if err != nil {
		t.Fatalf("RecordVerdict v3: %v", err)
	}
	if v3.Tags != nil {
		t.Fatalf("v3.Tags = %+v, want nil", v3.Tags)
	}
	rawV3, err := json.Marshal(v3)
	if err != nil {
		t.Fatal(err)
	}
	if contains := string(rawV3); len(contains) == 0 || reflect.ValueOf(contains).String() == "" {
		t.Fatal("unexpected empty json")
	}
	var decodedV3 map[string]any
	if err := json.Unmarshal(rawV3, &decodedV3); err != nil {
		t.Fatal(err)
	}
	if _, hasTags := decodedV3["tags"]; hasTags {
		t.Fatalf("expected untagged verdict JSON to omit tags, got %s", string(rawV3))
	}

	// Verify round-trip via Reader.
	r, err := OpenReadOnly(ctx, dir, embedded(t))
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()

	all, err := r.ListVerdicts(ctx, VerdictFilter{})
	if err != nil || len(all) != 3 {
		t.Fatalf("ListVerdicts(all) = %+v, err = %v", all, err)
	}
	if all[0].VerdictID != v3.VerdictID || all[0].Tags != nil {
		t.Fatalf("all[0] = %+v, want v3 with nil tags", all[0])
	}
	if all[1].VerdictID != v2.VerdictID || !reflect.DeepEqual(all[1].Tags, v2.Tags) {
		t.Fatalf("all[1] = %+v, want v2 tags %+v", all[1], v2.Tags)
	}
	if all[2].VerdictID != v1.VerdictID || !reflect.DeepEqual(all[2].Tags, wantTags1) {
		t.Fatalf("all[2] = %+v, want v1 tags %+v", all[2], wantTags1)
	}

	// Single-tag filter matches both v1 and v2.
	byEffort, err := r.ListVerdicts(ctx, VerdictFilter{Tags: map[string]string{"effort": "high"}})
	if err != nil || len(byEffort) != 2 {
		t.Fatalf("byEffort = %+v, err = %v", byEffort, err)
	}
	// Multi-tag AND filter matches only v1.
	bySeatAndEffort, err := r.ListVerdicts(ctx, VerdictFilter{Tags: map[string]string{"seat": "build", "effort": "high"}})
	if err != nil || len(bySeatAndEffort) != 1 || bySeatAndEffort[0].VerdictID != v1.VerdictID {
		t.Fatalf("bySeatAndEffort = %+v, err = %v", bySeatAndEffort, err)
	}
	// Non-matching tag filter returns empty slice.
	none, err := r.ListVerdicts(ctx, VerdictFilter{Tags: map[string]string{"seat": "nonexistent"}})
	if err != nil || len(none) != 0 {
		t.Fatalf("none = %+v, err = %v", none, err)
	}
}

func TestVerdictCostPerKeptOutcomeTagJoins(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)

	// s1: $1.00
	c1 := fileCursor(t, s, event.Claude, "/p/s1.jsonl", "ws", "s1", "", false)
	apply(t, s, c1, rl(rsp{run: claudeKey("s1", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(1_000_000), out: ip(0), terminal: true}.ev()))
	// s2: $2.00
	c2 := fileCursor(t, s, event.Claude, "/p/s2.jsonl", "ws", "s2", "", false)
	apply(t, s, c2, rl(rsp{run: claudeKey("s2", ""), id: "m2", model: "claude-test-1", at: t0.Add(time.Minute), in: ip(2_000_000), out: ip(0), terminal: true}.ev()))
	// s3: $4.00
	c3 := fileCursor(t, s, event.Claude, "/p/s3.jsonl", "ws", "s3", "", false)
	apply(t, s, c3, rl(rsp{run: claudeKey("s3", ""), id: "m3", model: "claude-test-1", at: t0.Add(2 * time.Minute), in: ip(4_000_000), out: ip(0), terminal: true}.ev()))
	// s4: $8.00 (unrated)
	c4 := fileCursor(t, s, event.Claude, "/p/s4.jsonl", "ws", "s4", "", false)
	apply(t, s, c4, rl(rsp{run: claudeKey("s4", ""), id: "m4", model: "claude-test-1", at: t0.Add(3 * time.Minute), in: ip(8_000_000), out: ip(0), terminal: true}.ev()))

	if _, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s1",
		Value:      VerdictKeep,
		RecordedAt: t0,
		Tags:       map[string]string{"seat": "build", "effort": "high", "benchmark_id": "b1", "escalation_cell": "c0"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s2",
		Value:      VerdictDiscard,
		RecordedAt: t0.Add(time.Minute),
		Tags:       map[string]string{"seat": "build", "effort": "high", "benchmark_id": "b2", "escalation_cell": "c0"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{
		SessionID:  "s3",
		Value:      VerdictKeep,
		RecordedAt: t0.Add(2 * time.Minute),
		Tags:       map[string]string{"seat": "review", "effort": "low", "benchmark_id": "b1", "escalation_cell": "c1"},
	}); err != nil {
		t.Fatal(err)
	}

	c1Cost, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws", SessionID: "s1"})
	if err != nil || c1Cost.SumKnownPico == 0 {
		t.Fatalf("c1Cost = %+v, err = %v", c1Cost, err)
	}
	c2Cost, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws", SessionID: "s2"})
	if err != nil || c2Cost.SumKnownPico == 0 {
		t.Fatalf("c2Cost = %+v, err = %v", c2Cost, err)
	}
	c3Cost, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws", SessionID: "s3"})
	if err != nil || c3Cost.SumKnownPico == 0 {
		t.Fatalf("c3Cost = %+v, err = %v", c3Cost, err)
	}

	// Join on seat=build & effort=high: s1 (keep) + s2 (discard) => (s1+s2) / 1 kept.
	resBuild, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{
		Workspace: "ws",
		Tags:      map[string]string{"seat": "build", "effort": "high"},
	})
	if err != nil {
		t.Fatalf("CostPerKeptOutcome(build): %v", err)
	}
	wantBuildPico := c1Cost.SumKnownPico + c2Cost.SumKnownPico
	if resBuild.KeptCount != 1 || resBuild.SumKnownPico != wantBuildPico {
		t.Fatalf("resBuild = %+v, want KeptCount=1 SumKnownPico=%d", resBuild, wantBuildPico)
	}
	if resBuild.CostPerKeptUSD == nil || math.Abs(*resBuild.CostPerKeptUSD-resBuild.SumKnownUSD) > 1e-9 {
		t.Fatalf("resBuild.CostPerKeptUSD = %v, want %v", resBuild.CostPerKeptUSD, resBuild.SumKnownUSD)
	}
	if resBuild.VerdictCoverage.TotalUnits != 2 || resBuild.VerdictCoverage.RatedUnits != 2 ||
		resBuild.VerdictCoverage.KeepCount != 1 || resBuild.VerdictCoverage.DiscardCount != 1 || resBuild.VerdictCoverage.UnratedUnits != 0 {
		t.Fatalf("resBuild.VerdictCoverage = %+v", resBuild.VerdictCoverage)
	}

	// Join on benchmark_id=b1 via Reader: s1 (keep) + s3 (keep) => (s1+s3) / 2 kept.
	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()

	resBench, err := r.CostPerKeptOutcome(ctx, KeptOutcomeFilter{
		Workspace: "ws",
		Tags:      map[string]string{"benchmark_id": "b1"},
	})
	if err != nil {
		t.Fatalf("Reader.CostPerKeptOutcome(b1): %v", err)
	}
	wantBenchPico := c1Cost.SumKnownPico + c3Cost.SumKnownPico
	if resBench.KeptCount != 2 || resBench.SumKnownPico != wantBenchPico {
		t.Fatalf("resBench = %+v, want KeptCount=2 SumKnownPico=%d", resBench, wantBenchPico)
	}
	if resBench.CostPerKeptUSD == nil || math.Abs(*resBench.CostPerKeptUSD-(resBench.SumKnownUSD/2.0)) > 1e-9 {
		t.Fatalf("resBench.CostPerKeptUSD = %v, want %v", resBench.CostPerKeptUSD, resBench.SumKnownUSD/2.0)
	}

	// Zero-match tag filter returns nil CostPerKeptUSD and 0 units.
	resEmpty, err := r.CostPerKeptOutcome(ctx, KeptOutcomeFilter{
		Workspace: "ws",
		Tags:      map[string]string{"seat": "nonexistent"},
	})
	if err != nil {
		t.Fatalf("CostPerKeptOutcome(empty): %v", err)
	}
	if resEmpty.CostPerKeptUSD != nil || resEmpty.KeptCount != 0 || resEmpty.SumKnownUSD != 0 || resEmpty.VerdictCoverage.TotalUnits != 0 {
		t.Fatalf("resEmpty = %+v", resEmpty)
	}

	// Run-only verdict (empty SessionID) joins to its session's run when both SessionID and Tags are filtered.
	var s4RunID int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM runs WHERE session_id = 's4'`).Scan(&s4RunID); err != nil {
		t.Fatalf("lookup s4 run id: %v", err)
	}
	c4Cost, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{Workspace: "ws", SessionID: "s4"})
	if err != nil || c4Cost.SumKnownPico == 0 {
		t.Fatalf("c4Cost = %+v, err = %v", c4Cost, err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{
		RunID:      strconv.FormatInt(s4RunID, 10),
		Value:      VerdictKeep,
		RecordedAt: t0.Add(4 * time.Minute),
		Tags:       map[string]string{"seat": "verify", "effort": "medium"},
	}); err != nil {
		t.Fatalf("RecordVerdict(run-only): %v", err)
	}
	resRunOnly, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{
		Workspace: "ws",
		SessionID: "s4",
		Tags:      map[string]string{"seat": "verify"},
	})
	if err != nil {
		t.Fatalf("CostPerKeptOutcome(s4+verify): %v", err)
	}
	if resRunOnly.KeptCount != 1 || resRunOnly.SumKnownPico != c4Cost.SumKnownPico {
		t.Fatalf("resRunOnly = %+v, want KeptCount=1 SumKnownPico=%d", resRunOnly, c4Cost.SumKnownPico)
	}
}

func TestVerdictBatchJSONL(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	s := openAt(t, dir, embedded(t))

	// Empty / whitespace-only JSONL parses cleanly and RecordVerdicts is a no-op.
	empty, err := ParseVerdictsJSONL(strings.NewReader("\n   \n\t\n"))
	if err != nil {
		t.Fatalf("ParseVerdictsJSONL(empty): %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("expected 0 verdicts, got %d", len(empty))
	}
	genBefore := gen(t, s)
	noop, err := s.RecordVerdicts(ctx, empty)
	if err != nil {
		t.Fatalf("RecordVerdicts(empty): %v", err)
	}
	if len(noop) != 0 || gen(t, s) != genBefore {
		t.Fatalf("expected no-op for empty batch, got len=%d gen=%d (want %d)", len(noop), gen(t, s), genBefore)
	}

	// Malformed JSONL reports line number.
	if _, err := ParseVerdictsJSONL(strings.NewReader(`{"session_id":"s1","value":"keep"}` + "\n" + `{bad json` + "\n")); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("expected line 2 parse error, got %v", err)
	}

	// Batch JSONL with blank lines and optional structured tags.
	jsonlInput := strings.Join([]string{
		`{"session_id":"s1","value":"keep","recorded_at":"2026-12-07T08:00:00Z","note":"clean","tags":{"seat":"build","effort":"high","benchmark_id":"b1"}}`,
		``,
		`{"run_id":"r2","value":"redo","recorded_at":"2026-12-07T08:01:00Z","tags":{"seat":"review","effort":"low"}}`,
		`{"session_id":"s3","value":"discard","recorded_at":"2026-12-07T08:02:00Z"}`,
		``,
	}, "\n")
	parsed, err := ParseVerdictsJSONL(strings.NewReader(jsonlInput))
	if err != nil {
		t.Fatalf("ParseVerdictsJSONL: %v", err)
	}
	if len(parsed) != 3 {
		t.Fatalf("len(parsed) = %d, want 3", len(parsed))
	}

	recorded, err := s.RecordVerdicts(ctx, parsed)
	if err != nil {
		t.Fatalf("RecordVerdicts: %v", err)
	}
	if len(recorded) != 3 {
		t.Fatalf("len(recorded) = %d, want 3", len(recorded))
	}
	if gen(t, s) != genBefore+1 {
		t.Fatalf("generation = %d, want %d (single transaction)", gen(t, s), genBefore+1)
	}

	// Verify structured tags round-trip via ListVerdicts.
	gotTagged, err := s.ListVerdicts(ctx, VerdictFilter{Tags: map[string]string{"seat": "build", "effort": "high"}})
	if err != nil {
		t.Fatalf("ListVerdicts: %v", err)
	}
	wantTags := map[string]string{"seat": "build", "effort": "high", "benchmark_id": "b1"}
	if len(gotTagged) != 1 || gotTagged[0].SessionID != "s1" || !reflect.DeepEqual(gotTagged[0].Tags, wantTags) {
		t.Fatalf("gotTagged = %+v, want s1 with tags %+v", gotTagged, wantTags)
	}

	// Atomicity: if any verdict in a batch fails validation, none are persisted.
	badBatch := []Verdict{
		{SessionID: "s4", Value: VerdictKeep, Tags: map[string]string{"seat": "build"}},
		{SessionID: "s5", Value: VerdictKeep, Tags: map[string]string{"bad": ""}},
	}
	if _, err := s.RecordVerdicts(ctx, badBatch); !errors.Is(err, ErrInvalidVerdictTag) {
		t.Fatalf("RecordVerdicts(badBatch) err = %v, want %v", err, ErrInvalidVerdictTag)
	}
	all, err := s.ListVerdicts(ctx, VerdictFilter{})
	if err != nil {
		t.Fatalf("ListVerdicts(all): %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 verdicts after failed batch, got %d", len(all))
	}
}

func TestVerdicts_SameSecondWholeAndSubsecondOrdering(t *testing.T) {
	ctx := context.Background()
	s := openAt(t, stateDir(t), testCatalog(t, "r1", "1"))
	defer s.Close()

	c := fileCursor(t, s, event.Claude, "/p/v.jsonl", "/ws/v", "s-ord", "", false)
	apply(t, s, c, rl(rsp{run: claudeKey("s-ord", ""), id: "m1", model: "claude-test-1", at: t0, in: ip(100), out: ip(10), terminal: true}.ev()))

	wholeSec := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	subSec := time.Date(2026, 12, 7, 8, 0, 0, 500_000_000, time.UTC)

	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s-ord", Value: VerdictDiscard, RecordedAt: wholeSec}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecordVerdict(ctx, Verdict{SessionID: "s-ord", Value: VerdictKeep, RecordedAt: subSec}); err != nil {
		t.Fatal(err)
	}

	listed, err := s.ListVerdicts(ctx, VerdictFilter{SessionID: "s-ord"})
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].Value != VerdictKeep {
		t.Fatalf("ListVerdicts order = %+v, want newest VerdictKeep first", listed)
	}

	kept, err := s.CostPerKeptOutcome(ctx, KeptOutcomeFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if kept.KeptCount != 1 || kept.VerdictCoverage.DiscardCount != 0 {
		t.Fatalf("CostPerKeptOutcome = %+v, want KeptCount=1 DiscardCount=0", kept)
	}
}
