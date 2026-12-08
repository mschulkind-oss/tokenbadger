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
)

func TestMigrateV9ToV10(t *testing.T) {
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

	// Downgrade to schema 9 by dropping resource_samples and setting user_version = 9.
	path := filepath.Join(dir, FileName)
	rawDB(t, path,
		`DROP TABLE resource_samples`,
		`PRAGMA user_version = 9`,
	)

	// Pre-v10 read-only open succeeds and QueryResourceSamples returns empty slice without error.
	preReader, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly on v9 ledger: %v", err)
	}
	preSamples, err := preReader.QueryResourceSamples(ctx, ResourceSampleQuery{})
	if err != nil {
		t.Fatalf("QueryResourceSamples on v9 ledger: %v", err)
	}
	if len(preSamples) != 0 {
		t.Fatalf("expected 0 samples on v9 ledger, got %d", len(preSamples))
	}
	_ = preReader.Close()

	// Reopening read-write migrates v9 -> v10.
	s = openAt(t, dir, cat)
	if got := q1(t, s, `PRAGMA user_version`); got != fmt.Sprint(SchemaVersion) {
		t.Fatalf("user_version = %s, want %d", got, SchemaVersion)
	}
	if gen(t, s) != g+1 {
		t.Errorf("generation = %d, want %d", gen(t, s), g+1)
	}
	if after := snap(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("migration altered existing rows:\nbefore: %+v\nafter:  %+v", before, after)
	}
	if _, err := os.Stat(path + ".bak-v9"); err != nil {
		t.Errorf("backup .bak-v9 missing: %v", err)
	}
	if got := q1(t, s, `SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = 'resource_samples_at'`); got != "1" {
		t.Errorf("resource_samples_at index missing: got %s", got)
	}

	// Reopening is idempotent and does not bump generation again.
	g2 := gen(t, s)
	s.Close()
	s = openAt(t, dir, cat)
	if gen(t, s) != g2 {
		t.Errorf("reopen bumped generation: %d -> %d", g2, gen(t, s))
	}

	// Enforce CHECK (scope IN ('host','jail','agent')) in SQLite.
	if _, err := s.db.ExecContext(ctx, `INSERT INTO resource_samples (at_ms, scope, scope_id) VALUES (1000, 'container', 'c1')`); err == nil {
		t.Error("expected CHECK constraint failure for scope = 'container'")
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

func TestResourceSamplesInsertQueryPrune(t *testing.T) {
	ctx := context.Background()
	dir := stateDir(t)
	cat := testCatalog(t, "r1", "1")
	s := openAt(t, dir, cat)
	defer s.Close()

	base := t0.UnixMilli()
	oldMS := base - int64(31*24*time.Hour/time.Millisecond)
	recentMS := base - int64(2*24*time.Hour/time.Millisecond)
	gpuUtil := 42.5
	gpuMem := int64(512 << 20)

	n, err := s.InsertResourceSamples(ctx, []ResourceSample{
		{
			AtMS:        oldMS,
			Scope:       ResourceScopeHost,
			ScopeID:     "host",
			CPUPct:      120.0,
			MemRSSBytes: 4 << 30,
			GPUUtilPct:  &gpuUtil,
			GPUMemBytes: &gpuMem,
			ActiveProcs: 150,
		},
		{
			AtMS:        recentMS,
			Scope:       ResourceScopeJail,
			ScopeID:     "yolo-jail-1",
			CPUPct:      85.5,
			MemRSSBytes: 1 << 30,
			ActiveProcs: 4,
		},
		{
			AtMS:        base,
			Scope:       ResourceScopeAgent,
			ScopeID:     "pi",
			CPUPct:      33.25,
			MemRSSBytes: 256 << 20,
			ActiveProcs: 1,
		},
	})
	if err != nil {
		t.Fatalf("InsertResourceSamples: %v", err)
	}
	if n != 3 {
		t.Fatalf("inserted = %d, want 3", n)
	}

	// Query via Reader with filters.
	r, err := OpenReadOnly(ctx, dir, cat)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer r.Close()

	all, err := r.QueryResourceSamples(ctx, ResourceSampleQuery{})
	if err != nil {
		t.Fatalf("QueryResourceSamples all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}
	if all[0].GPUUtilPct == nil || *all[0].GPUUtilPct != 42.5 || all[0].GPUMemBytes == nil || *all[0].GPUMemBytes != gpuMem {
		t.Fatalf("unexpected GPU fields on host sample: %+v", all[0])
	}
	if all[1].GPUUtilPct != nil || all[1].GPUMemBytes != nil {
		t.Fatalf("expected nil GPU fields on jail sample: %+v", all[1])
	}

	jails, err := r.QueryResourceSamples(ctx, ResourceSampleQuery{
		SinceMS: recentMS,
		UntilMS: base,
		Scope:   ResourceScopeJail,
	})
	if err != nil {
		t.Fatalf("QueryResourceSamples jail: %v", err)
	}
	if len(jails) != 1 || jails[0].ScopeID != "yolo-jail-1" {
		t.Fatalf("unexpected jail query result: %+v", jails)
	}

	// Prune 30 days before base.
	cutoff := base - int64(ResourceRetentionDays*24*time.Hour/time.Millisecond)
	pruned, err := s.PruneResourceSamples(ctx, cutoff)
	if err != nil {
		t.Fatalf("PruneResourceSamples: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("pruned = %d, want 1", pruned)
	}
	after, err := r.QueryResourceSamples(ctx, ResourceSampleQuery{})
	if err != nil {
		t.Fatalf("QueryResourceSamples after prune: %v", err)
	}
	if len(after) != 2 || after[0].Scope != ResourceScopeJail || after[1].Scope != ResourceScopeAgent {
		t.Fatalf("unexpected samples after prune: %+v", after)
	}
}
