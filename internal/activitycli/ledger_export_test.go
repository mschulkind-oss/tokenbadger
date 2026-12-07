package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

func setupProfileWithState(t *testing.T) (config.Profile, string) {
	t.Helper()
	root := t.TempDir()
	stateDir := filepath.Join(root, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(root, "profile.json")
	p := config.Profile{
		Version:  1,
		StateDir: stateDir,
		Timezone: "UTC",
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p, profilePath
}

func seedMachineLedgerAndQuota(t *testing.T, stateDir string, session, respID string, at time.Time, outTok int64, obs []quota.Observation) {
	t.Helper()
	ctx := context.Background()
	cat, err := price.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	c, committed, err := s.PutCursor(ctx, ledger.Cursor{
		Dev: 1, Ino: 1, Path: "/src/" + session + ".jsonl", Root: "/src",
		Workspace: "/ws", Harness: event.Claude, Kind: ledger.Transcript,
		State: ledger.Behind, Session: session,
	})
	if err != nil || !committed {
		t.Fatalf("PutCursor: %v %v", committed, err)
	}
	c.Consumed = 1
	c.Size = 1
	c.State = ledger.Current
	if _, err := s.Apply(ctx, ledger.Batch{
		Cursor: c,
		Lines: []event.Line{{
			Responses: []event.Response{{
				Run:      event.RunKey{Harness: event.Claude, Session: session},
				ID:       respID,
				At:       at,
				HasTime:  true,
				Model:    "claude-sonnet-4-5-20250929",
				Bedrock:  true,
				Terminal: true,
				Tokens:   price.Tokens{Input: &outTok, Output: &outTok},
			}},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	if len(obs) > 0 {
		qDir := filepath.Join(stateDir, "quota")
		if err := appendQuotaObservations(qDir, obs); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLedgerCLIExportMergeAndIdempotency(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	pA, profA := setupProfileWithState(t)
	pB, profB := setupProfileWithState(t)
	pT, profT := setupProfileWithState(t)

	obsShared := quota.Observation{
		SchemaVersion: quota.SchemaVersion,
		ID:            "obs-shared",
		RunID:         "run-a",
		Provider:      "claude",
		AccountKey:    "acct-1",
		AccountLabel:  "Claude 1",
		Identity:      "unverified",
		StartedAt:     t1,
		ObservedAt:    t1,
		NextAttemptAt: t1.Add(time.Minute),
		Status:        "ok",
		Windows:       []quota.Window{},
		Edges:         []quota.Edge{},
	}
	obsB := quota.Observation{
		SchemaVersion: quota.SchemaVersion,
		ID:            "obs-b",
		RunID:         "run-b",
		Provider:      "claude",
		AccountKey:    "acct-1",
		AccountLabel:  "Claude 1",
		Identity:      "unverified",
		StartedAt:     t2,
		ObservedAt:    t2,
		NextAttemptAt: t2.Add(time.Minute),
		Status:        "ok",
		Windows:       []quota.Window{},
		Edges:         []quota.Edge{},
	}

	seedMachineLedgerAndQuota(t, pA.StateDir, "s1", "resp-shared", t1, 100, []quota.Observation{obsShared})
	seedMachineLedgerAndQuota(t, pB.StateDir, "s1", "resp-shared", t1, 150, []quota.Observation{obsShared, obsB})

	bundleA := filepath.Join(t.TempDir(), "a.jsonl")
	bundleB := filepath.Join(t.TempDir(), "b.jsonl")

	// Export A and B via CLI.
	var out, errBuf bytes.Buffer
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"export", "--profile", profA, "--out", bundleA, "--format", "json"}, &out, &errBuf); err != nil {
		t.Fatalf("export A: %v (%s)", err, errBuf.String())
	}
	var expRepA exportReport
	if err := json.Unmarshal(out.Bytes(), &expRepA); err != nil {
		t.Fatal(err)
	}
	if expRepA.Facts != 1 || expRepA.Runs != 1 || expRepA.QuotaObservations != 1 {
		t.Fatalf("unexpected export A report: %+v", expRepA)
	}

	out.Reset()
	errBuf.Reset()
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"export", "--profile", profB, "--out", bundleB, "--since", "2026-12-01", "--format", "json"}, &out, &errBuf); err != nil {
		t.Fatalf("export B: %v (%s)", err, errBuf.String())
	}
	var expRepB exportReport
	if err := json.Unmarshal(out.Bytes(), &expRepB); err != nil {
		t.Fatal(err)
	}
	if expRepB.Facts != 1 || expRepB.Runs != 1 || expRepB.QuotaObservations != 2 {
		t.Fatalf("unexpected export B report: %+v", expRepB)
	}

	// Dry-run merge into T.
	out.Reset()
	errBuf.Reset()
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"merge", "--profile", profT, "--dry-run", "--format", "json", bundleA, bundleB}, &out, &errBuf); err != nil {
		t.Fatalf("merge dry-run: %v (%s)", err, errBuf.String())
	}
	var dryRep mergeReport
	if err := json.Unmarshal(out.Bytes(), &dryRep); err != nil {
		t.Fatal(err)
	}
	if !dryRep.DryRun || dryRep.QuotaInserted != 2 || dryRep.QuotaSkipped != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	// Verify quota dir wasn't created during dry-run.
	if obs, err := readQuotaObservations(filepath.Join(pT.StateDir, "quota")); err != nil || len(obs) != 0 {
		t.Fatalf("dry-run wrote quota observations: %d err=%v", len(obs), err)
	}

	// Real merge of both bundles into T.
	out.Reset()
	errBuf.Reset()
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"merge", "--profile", profT, "--format", "json", bundleA, bundleB}, &out, &errBuf); err != nil {
		t.Fatalf("merge 1: %v (%s)", err, errBuf.String())
	}
	var m1 mergeReport
	if err := json.Unmarshal(out.Bytes(), &m1); err != nil {
		t.Fatal(err)
	}
	if m1.FactsInserted != 1 || m1.FactsUpdated != 1 || m1.QuotaInserted != 2 || m1.QuotaSkipped != 1 {
		t.Fatalf("unexpected merge 1 report: %+v", m1)
	}

	// Second merge of both bundles must be 100% idempotent.
	out.Reset()
	errBuf.Reset()
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"merge", "--profile", profT, "--format", "json", bundleA, bundleB}, &out, &errBuf); err != nil {
		t.Fatalf("merge 2: %v (%s)", err, errBuf.String())
	}
	var m2 mergeReport
	if err := json.Unmarshal(out.Bytes(), &m2); err != nil {
		t.Fatal(err)
	}
	if m2.FactsInserted != 0 || m2.FactsUpdated != 0 || m2.QuotaInserted != 0 || m2.QuotaSkipped != 3 || m2.GenerationAfter != m2.GenerationBefore {
		t.Fatalf("merge 2 was not idempotent: %+v", m2)
	}

	// Verify target quota observations count == 2.
	obsAfter, err := readQuotaObservations(filepath.Join(pT.StateDir, "quota"))
	if err != nil || len(obsAfter) != 2 {
		t.Fatalf("expected 2 quota observations, got %d (err=%v)", len(obsAfter), err)
	}

	// Verify target ledger integrity.
	out.Reset()
	errBuf.Reset()
	if err := runLedger(ctx, defaultLedgerEnv(), []string{"verify", "--profile", profT, "--format", "json"}, &out, &errBuf); err != nil {
		t.Fatalf("verify: %v (%s)", err, errBuf.String())
	}
	var vr ledger.Verify
	if err := json.Unmarshal(out.Bytes(), &vr); err != nil {
		t.Fatal(err)
	}
	if !vr.OK || len(vr.Differences) > 0 {
		t.Fatalf("verify failed: %+v", vr)
	}
}

func TestLedgerCLIExportMergeUsageErrors(t *testing.T) {
	ctx := context.Background()
	var out, errBuf bytes.Buffer

	err := runLedger(ctx, defaultLedgerEnv(), []string{"export"}, &out, &errBuf)
	var ee exitError
	if err == nil || !strings.Contains(err.Error(), "--out") {
		t.Fatalf("expected --out usage error, got %v", err)
	}

	err = runLedger(ctx, defaultLedgerEnv(), []string{"merge"}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "bundle") {
		t.Fatalf("expected merge bundle usage error, got %v", err)
	}
	_ = ee
}
