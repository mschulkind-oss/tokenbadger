package main

// The Brief surface's static honesty gates: the served envelope carries the
// provenance fields, and brief.js formats money and provenance only through
// the shared components (acceptance check 2).

import (
	"os"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func TestBriefProvenanceAndSingleTotalSource(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, writeTagFixture(t), "", subs)
	rec, env := getBrief(t, mux, "/api/v1/brief?range=custom&since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	if env.AsOf.IsZero() || env.Grain == "" || env.N == 0 || env.NUnit == "" ||
		env.RateCardVersion == "" || env.SubscriptionModelVersion == "" {
		t.Fatalf("provenance fields incomplete: %+v", env)
	}
	if env.Data.Totals.BlendedCost.Explain == nil {
		t.Fatalf("the total carries no explain block")
	}

	js := readBriefJS(t)
	if strings.Contains(js, "$") {
		t.Fatalf("brief.js contains a $ literal: money must come from the payload's fields")
	}
	if strings.Contains(js, "toFixed(2)") {
		t.Fatalf("brief.js formats a dollar by hand")
	}
	if !strings.Contains(js, "Provenance.line") || !strings.Contains(js, "Provenance.freshness") {
		t.Fatalf("brief.js does not call the shared provenance/freshness component")
	}
}

// TestNoZeroForUnknownBriefCost is the static half of the null-never-zero
// rule: no zero-dollar fallback anywhere in the Brief surface.
func TestNoZeroForUnknownBriefCost(t *testing.T) {
	if strings.Contains(readBriefJS(t), "0.00") {
		t.Fatalf("brief.js contains a 0.00 literal: unknown must render as unknown")
	}
}

func readBriefJS(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("web/static/brief.js")
	if err != nil {
		t.Fatalf("brief.js: %v", err)
	}
	return string(src)
}
