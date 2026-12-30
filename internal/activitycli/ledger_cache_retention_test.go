package activitycli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

func TestLedgerCacheRetentionCLI_MissingAndValidation(t *testing.T) {
	ctx := context.Background()
	profilePath := filepath.Join(t.TempDir(), "profile.json")

	var out, errBuf bytes.Buffer
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("cache-retention --json on missing ledger: %v", err)
	}
	var rep ledger.CacheRetentionReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(rep.Models) != 0 {
		t.Fatalf("expected 0 models on missing ledger, got %d", len(rep.Models))
	}

	out.Reset()
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath}, &out, &errBuf); err != nil {
		t.Fatalf("cache-retention table on missing ledger: %v", err)
	}
	if !strings.Contains(out.String(), "no qualifying continuations") {
		t.Fatalf("unexpected empty table output: %q", out.String())
	}

	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--days", "-1"}, &out, &errBuf); err == nil {
		t.Fatalf("expected error for negative --days")
	}
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--min-ctx", "0"}, &out, &errBuf); err == nil {
		t.Fatalf("expected error for --min-ctx 0")
	}

	customSQLite := filepath.Join(t.TempDir(), "custom.sqlite")
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--db", customSQLite}, &out, &errBuf); err == nil {
		t.Fatalf("expected usage error for non-ledger.sqlite --db path")
	}
	customDB := filepath.Join(t.TempDir(), "custom.db")
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--db", customDB}, &out, &errBuf); err == nil {
		t.Fatalf("expected usage error for .db --db path")
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	validDB := filepath.Join(stateDir, "ledger.sqlite")
	out.Reset()
	if err := ledgerCommand(ctx, []string{"cache-retention", "--profile", profilePath, "--db", validDB, "--json"}, &out, &errBuf); err != nil {
		t.Fatalf("expected valid ledger.sqlite --db path to succeed, got %v", err)
	}
}
