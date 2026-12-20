package main

import (
	"context"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

func TestCheckLedgerCatalogCoverageWith(t *testing.T) {
	ctx := context.Background()

	pass := checkLedgerCatalogCoverageWith(ctx, "/state", 0, func(context.Context, string, int64) ([]ledger.UnpricedCatalogModel, bool) {
		return nil, true
	})
	if pass.RawCode != StatusPass {
		t.Fatalf("empty unpriced list = %v, want PASS", pass.RawCode)
	}

	warn := checkLedgerCatalogCoverageWith(ctx, "/state", 0, func(context.Context, string, int64) ([]ledger.UnpricedCatalogModel, bool) {
		return []ledger.UnpricedCatalogModel{
			{Provider: "github-copilot", Model: "gpt-6.2-sol", Count: 190},
			{Provider: "github-copilot", Model: "gpt-6.3-astra", Count: 33},
		}, true
	})
	if warn.RawCode != StatusWarn {
		t.Fatalf("unpriced models = %v, want WARN", warn.RawCode)
	}
	if !strings.Contains(warn.Details, "github-copilot/gpt-6.2-sol (190)") || !strings.Contains(warn.Details, "github-copilot/gpt-6.3-astra (33)") {
		t.Fatalf("unexpected warn details: %q", warn.Details)
	}
}
