package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func TestLedgerEfficiencyMissingAndFlags(t *testing.T) {
	ctx := context.Background()
	profilePath, _ := setupWireTestProfile(t)

	// Missing ledger returns empty JSON without error.
	var out, errBuf bytes.Buffer
	err := ledgerCommand(ctx, []string{"efficiency", "--profile", profilePath, "--json"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("efficiency on missing ledger failed: %v", err)
	}
	var rep ledger.SessionTimeBreakdownReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	if rep.Sessions != 0 || rep.TimingSource != "facts_only" || rep.TTFTPct != nil {
		t.Fatalf("unexpected empty report: %+v", rep)
	}

	// Table output on missing ledger renders em-dash, not NaN.
	out.Reset()
	err = ledgerCommand(ctx, []string{"efficiency", "--profile", profilePath}, &out, &errBuf)
	if err != nil {
		t.Fatalf("efficiency table on missing ledger failed: %v", err)
	}
	if !strings.Contains(out.String(), "no sessions observed") || !strings.Contains(out.String(), "wire_coverage=—") || strings.Contains(out.String(), "NaN") {
		t.Fatalf("unexpected table output: %s", out.String())
	}

	// Invalid flags.
	if err := ledgerCommand(ctx, []string{"efficiency", "--profile", profilePath, "--days", "-1"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for negative --days")
	}
	if err := ledgerCommand(ctx, []string{"efficiency", "--profile", profilePath, "--idle-threshold", "0s"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for zero --idle-threshold")
	}
}

func TestLedgerEfficiencyWithDataAndFilters(t *testing.T) {
	ctx := context.Background()
	profilePath, stateDir := setupWireTestProfile(t)

	cat, err := price.Load(nil)
	if err != nil {
		t.Fatalf("price.Load: %v", err)
	}
	store, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		t.Fatalf("ledger.Open: %v", err)
	}
	now := time.Now().UTC()
	t1 := now.Add(-2 * time.Hour)
	t2 := t1.Add(30 * time.Second)
	t3 := t2.Add(5 * time.Minute)
	c1, committed, err := store.PutCursor(ctx, ledger.Cursor{
		Dev: 1, Ino: 1, Path: "/p/s1.jsonl", Root: "/p", Workspace: "/ws/a",
		Harness: event.Claude, Kind: ledger.Transcript, State: ledger.Behind, Session: "s1",
	})
	if err != nil || !committed {
		t.Fatalf("PutCursor: %v committed=%v", err, committed)
	}
	i100, o20 := int64(100), int64(20)
	if _, err := store.Apply(ctx, ledger.Batch{
		Cursor: c1,
		Lines: []event.Line{
			{Responses: []event.Response{{
				Run: event.RunKey{Harness: event.Claude, Session: "s1"},
				ID:  "r1", Model: "claude-sonnet-4-5-20250929", At: t1, HasTime: true,
				Tokens: price.Tokens{Input: &i100, Output: &o20}, Terminal: true,
			}}},
			{Responses: []event.Response{{
				Run: event.RunKey{Harness: event.Claude, Session: "s1"},
				ID:  "r2", Model: "claude-sonnet-4-5-20250929", At: t2, HasTime: true,
				Tokens: price.Tokens{Input: &i100, Output: &o20}, Terminal: true,
			}}},
			{Responses: []event.Response{{
				Run: event.RunKey{Harness: event.Claude, Session: "s1"},
				ID:  "r3", Model: "claude-sonnet-4-5-20250929", At: t3, HasTime: true,
				Tokens: price.Tokens{Input: &i100, Output: &o20}, Terminal: true,
			}}},
		},
	}); err != nil {
		t.Fatalf("store.Apply: %v", err)
	}
	store.Close()

	// --idle-threshold 2m turns the 5m gap into idle_ms, leaving only the 30s gap as active local_exec_ms.
	var out, errBuf bytes.Buffer
	err = ledgerCommand(ctx, []string{
		"efficiency", "--profile", profilePath,
		"--days", "1", "--agent", "claude", "--provider", "anthropic", "--session", "s1",
		"--idle-threshold", "2m", "--json",
	}, &out, &errBuf)
	if err != nil {
		t.Fatalf("efficiency with filters failed: %v", err)
	}
	var rep ledger.SessionTimeBreakdownReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	if rep.TranscriptFacts != 3 || rep.Sessions != 1 || rep.LocalExecMS != 30_000 || rep.IdleMS != 300_000 {
		t.Fatalf("unexpected filtered breakdown: %+v", rep)
	}
	out.Reset()
	if err := renderEfficiencyTable(&out, rep, 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "wire_coverage=0.0%") {
		t.Fatalf("missing measured zero: %s", out.String())
	}
}
