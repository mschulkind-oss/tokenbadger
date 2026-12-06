package spend

import (
	"context"
	"reflect"
	"testing"
)

func TestSummarizeSelectedMatchesReportAndPreservesSemantics(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 2)
	p := testPi("priced", 3)
	excluded := testPi("other", 7)
	excluded["message"].(map[string]any)["provider"] = "openai"
	unknown := testPi("unknown", 5)
	unknown["message"].(map[string]any)["model"] = "unpriced-model"
	split := testPi("split", 2)
	split["message"].(map[string]any)["usage"] = map[string]any{"input": 2, "output": 2, "cacheRead": 0, "cacheWrite": 4, "cacheWrite1h": 1}
	writeRows(t, repo+"/.yolo/home/pi/agent/sessions/a.jsonl", testHeader("s", "/workspace", ""), p, excluded, unknown, split)
	mustUpdate(t, e, cfg)
	report := mustReport(t, e, ReportQuery{})
	prices, err := e.Prices(testContext)
	if err != nil {
		t.Fatal(err)
	}
	got, err := SummarizeSelected(testContext, mustEvents(t, e), prices, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, report.Today.Summary) {
		t.Fatalf("wrapper changed engine summary: %+v / %+v", got, report.Today.Summary)
	}
	if got.Tokens["cache_write"] != 4 || prices["pi:s:split"].Tokens == nil || val(prices["pi:s:split"].Tokens.Writes["1h"]) != 1 || val(prices["pi:s:split"].Tokens.Writes["non_1h"]) != 3 {
		t.Fatal("split cache-write totals changed", got, prices["pi:s:split"])
	}
	if got.ExcludedEvents != 1 || got.CostUSD != nil || !got.Partial || got.KnownCostUSD == "0" {
		t.Fatal(got)
	}
	events := mustEvents(t, e)
	coverage, err := SummarizeSelected(testContext, events, prices, true, 1)
	if err != nil || coverage.CostUSD != nil || coverage.UnpricedReasons["source-coverage-warning"] != 1 || coverage.UnpricedReasons["undated-usage"] != 1 {
		t.Fatal(coverage, err)
	}
	empty, err := SummarizeSelected(testContext, nil, nil, false, 0)
	if err != nil || empty.CostUSD == nil || *empty.CostUSD != "0" || empty.Partial {
		t.Fatal(empty, err)
	}
	if _, err := SummarizeSelected(testContext, events, map[string]Price{}, false, 0); err == nil {
		t.Fatal("missing price silently became zero")
	}
}

func TestSummarizeSelectedExcludedLegacyScopeAndCancellation(t *testing.T) {
	events := []Event{{EventID: "selected"}}
	summary, err := SummarizeSelected(testContext, events, map[string]Price{"selected": {Status: "excluded", KnownCostUSD: "0"}}, false, 0)
	if err != nil || summary.ExcludedEvents != 1 || summary.Partial || summary.CostUSD == nil || *summary.CostUSD != "0" {
		t.Fatal("public exclusion policy changed legacy arithmetic", summary, err)
	}
	ctx, cancel := context.WithCancel(testContext)
	cancel()
	if _, err := SummarizeSelected(ctx, events, nil, false, 0); err != context.Canceled {
		t.Fatal("aggregation ignored cancellation", err)
	}
}
