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

func TestLedgerColdCacheMissingAndFlags(t *testing.T) {
	ctx := context.Background()
	profilePath, _ := setupWireTestProfile(t)

	// Missing ledger returns empty JSON without error.
	var out, errBuf bytes.Buffer
	err := ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--json"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("cold-cache on missing ledger failed: %v", err)
	}
	var rep ledger.ColdCacheReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	if rep.Events != 0 || rep.RebuildCostUSD != 0 {
		t.Fatalf("unexpected empty report: %+v", rep)
	}
	if rep.ByCause == nil || rep.TopSessions == nil || rep.TopWorkspaces == nil {
		t.Fatalf("expected non-nil slices in JSON empty report: %+v", rep)
	}

	// Table output on missing ledger renders empty-state note.
	out.Reset()
	err = ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath}, &out, &errBuf)
	if err != nil {
		t.Fatalf("cold-cache table on missing ledger failed: %v", err)
	}
	if !strings.Contains(out.String(), "no cold-cache events detected") {
		t.Fatalf("unexpected table output: %s", out.String())
	}

	// Invalid flags.
	if err := ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--days", "-1"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for negative --days")
	}
	if err := ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--ttl", "0s"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for zero --ttl")
	}
	if err := ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--top", "0"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for zero --top")
	}
}

func TestLedgerColdCacheWithData(t *testing.T) {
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
	t1 := now.Add(-1 * time.Hour)
	t2 := t1.Add(20 * time.Minute)
	c1, committed, err := store.PutCursor(ctx, ledger.Cursor{
		Dev: 1, Ino: 1, Path: "/p/s1.jsonl", Root: "/p", Workspace: "/ws/alpha",
		Harness: event.Claude, Kind: ledger.Transcript, State: ledger.Behind, Session: "s1",
	})
	if err != nil || !committed {
		t.Fatalf("PutCursor: %v committed=%v", err, committed)
	}
	i100, o20, cr10k, cw0, cw5k := int64(100), int64(20), int64(10000), int64(0), int64(5000)
	if _, err := store.Apply(ctx, ledger.Batch{
		Cursor: c1,
		Lines: []event.Line{
			{Responses: []event.Response{{
				Run: event.RunKey{Harness: event.Claude, Session: "s1"},
				ID:  "r1", Model: "claude-sonnet-4-5-20250929", At: t1, HasTime: true, Bedrock: true,
				Tokens: price.Tokens{Input: &i100, Output: &o20, CacheRead: &cr10k, CacheWrite5m: &cw0, CacheWrite1h: &cw0}, Terminal: true,
			}}},
			{Responses: []event.Response{{
				Run: event.RunKey{Harness: event.Claude, Session: "s1"},
				ID:  "r2", Model: "claude-sonnet-4-5-20250929", At: t2, HasTime: true, Bedrock: true,
				Tokens: price.Tokens{Input: &i100, Output: &o20, CacheRead: &cw0, CacheWrite5m: &cw5k, CacheWrite1h: &cw0}, Terminal: true,
			}}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	var out, errBuf bytes.Buffer
	err = ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--days", "7", "--ttl", "4m30s", "--top", "5", "--json"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("cold-cache --json failed: %v", err)
	}
	var rep ledger.ColdCacheReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode json: %v (%s)", err, out.String())
	}
	if rep.Events != 1 || rep.RebuildCostPico <= 0 {
		t.Fatalf("unexpected cold-cache report: %+v", rep)
	}
	if len(rep.TopSessions) != 1 || rep.TopSessions[0].TopCause != ledger.CauseHumanIdle {
		t.Fatalf("unexpected top sessions: %+v", rep.TopSessions)
	}

	out.Reset()
	err = ledgerCommand(ctx, []string{"cold-cache", "--profile", profilePath, "--days", "7"}, &out, &errBuf)
	if err != nil {
		t.Fatalf("cold-cache table failed: %v", err)
	}
	text := out.String()
	for _, want := range []string{"Cold-cache root-cause attribution", "By cause:", "human_idle", "Top sessions:", "/ws/alpha"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in table output:\n%s", want, text)
		}
	}
}
