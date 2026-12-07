package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/report"
)

func TestCompareModelsBriefCounterfactualAndScheduleParity(t *testing.T) {
	since := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 10, 5, 2, 0, 0, 0, time.UTC)  // Mon 02:00Z -> DeepSeek peak
	t2 := time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC) // Mon 14:00Z -> off-peak

	i64 := func(v int64) *int64 { return &v }
	obs := []local.Observation{
		{
			Time: t1, Repo: "alpha", Session: "s1", Provider: "deepseek",
			Model: "deepseek/deepseek-v4.1-flash:floor",
			Tokens: local.Tokens{
				Input:     local.Token{Value: i64(2_000_000)},
				Output:    local.Token{Value: i64(500_000)},
				CacheRead: local.Token{Value: i64(98_000_000)},
			},
		},
		{
			Time: t2, Repo: "alpha", Session: "s2", Provider: "deepinfra",
			Model: "deepseek/deepseek-v4.1-flash:floor",
			Tokens: local.Tokens{
				Input:     local.Token{Value: i64(2_000_000)},
				Output:    local.Token{Value: i64(500_000)},
				CacheRead: local.Token{Value: i64(98_000_000)},
			},
		},
	}

	// 1. Build schema-3 collect input for `compare` CLI.
	in := report.ComparisonInput{
		Schema:      3,
		CollectedAt: asOf,
		Since:       since,
		AsOf:        asOf,
		Requests: []report.ComparisonRequest{
			{Observation: obs[0], SessionKey: "k1"},
			{Observation: obs[1], SessionKey: "k2"},
		},
	}
	rawIn, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	inPath := filepath.Join(t.TempDir(), "collect.json")
	if err := os.WriteFile(inPath, rawIn, 0600); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	code := runCompare([]string{
		"--input", inPath,
		"--left-provider", "deepseek",
		"--right-provider", "deepinfra",
		"--since", since.Format(time.RFC3339),
		"--as-of", asOf.Format(time.RFC3339),
		"--parity-cache-hit", "0.9814",
		"--format", "json",
	}, &out, &diag)
	if code == 1 {
		t.Fatalf("runCompare failed with code 1: %s", diag.String())
	}

	var cmp report.Comparison
	if err := json.Unmarshal(out.Bytes(), &cmp); err != nil {
		t.Fatalf("decode compare JSON: %v\n%s", err, out.String())
	}

	// 2. Run derive.Models and derive.Brief on the exact same observations & window.
	card, err := pricing.ResolveCard("")
	if err != nil {
		t.Fatal(err)
	}
	parity := 0.9814
	f := derive.Filter{Since: since, AsOf: asOf}
	res := local.Result{Observations: obs}
	models := derive.Models(res, f, &card, nil, derive.ModelsInputs{
		ParityCacheHitRate: &parity,
	})
	brief := derive.Brief(res, f, &card, nil, derive.BriefInputs{})

	// 3. Verify identical Counterfactuals between compare CLI and ModelsPayload.
	if cmp.Counterfactuals == nil {
		t.Fatal("compare output missing Counterfactuals")
	}
	if cmp.Counterfactuals.BaselineCard != models.Counterfactuals.BaselineCard {
		t.Fatalf("BaselineCard mismatch: compare=%q models=%q", cmp.Counterfactuals.BaselineCard, models.Counterfactuals.BaselineCard)
	}
	if len(cmp.Counterfactuals.Candidates) != len(models.Counterfactuals.Candidates) {
		t.Fatalf("candidate count mismatch: compare=%d models=%d", len(cmp.Counterfactuals.Candidates), len(models.Counterfactuals.Candidates))
	}
	for i := range cmp.Counterfactuals.Candidates {
		a, b := cmp.Counterfactuals.Candidates[i], models.Counterfactuals.Candidates[i]
		if a.CardVersion != b.CardVersion || a.NullReason != b.NullReason {
			t.Fatalf("candidate %d mismatch: %+v vs %+v", i, a, b)
		}
		if a.BlendedPerMUSD == nil || b.BlendedPerMUSD == nil || math.Abs(*a.BlendedPerMUSD-*b.BlendedPerMUSD) > 1e-12 {
			t.Fatalf("candidate %d BlendedPerMUSD mismatch: %v vs %v", i, a.BlendedPerMUSD, b.BlendedPerMUSD)
		}
		if a.ActiveBlendedPerMUSD == nil || b.ActiveBlendedPerMUSD == nil || math.Abs(*a.ActiveBlendedPerMUSD-*b.ActiveBlendedPerMUSD) > 1e-12 {
			t.Fatalf("candidate %d ActiveBlendedPerMUSD mismatch: %v vs %v", i, a.ActiveBlendedPerMUSD, b.ActiveBlendedPerMUSD)
		}
	}

	// 4. Verify identical PeakScheduleExposures across compare CLI, ModelsPayload, and BriefEvents.
	if len(cmp.PeakScheduleExposures) != len(models.PeakScheduleExposures) {
		t.Fatalf("PeakScheduleExposures len mismatch: compare=%d models=%d", len(cmp.PeakScheduleExposures), len(models.PeakScheduleExposures))
	}
	var briefPeak *derive.BriefEvent
	for i := range brief.Events {
		if brief.Events[i].Type == derive.EventPeakScheduleExposure {
			briefPeak = &brief.Events[i]
			break
		}
	}
	if briefPeak == nil {
		t.Fatalf("BriefEvents missing peak_schedule_exposure warning: %+v", brief.Events)
	}
	for i := range cmp.PeakScheduleExposures {
		a, b := cmp.PeakScheduleExposures[i], models.PeakScheduleExposures[i]
		if a.Provider != b.Provider || a.PeakCount != b.PeakCount || a.Exposed != b.Exposed {
			t.Fatalf("exposure %d mismatch: %+v vs %+v", i, a, b)
		}
		if a.Provider == "deepseek" {
			if briefPeak.Provider != "deepseek" || briefPeak.PeakSharePct == nil || a.PeakSharePct == nil ||
				math.Abs(*briefPeak.PeakSharePct-*a.PeakSharePct) > 1e-12 {
				t.Fatalf("BriefEvent peak share %v != compare/models %v", briefPeak.PeakSharePct, a.PeakSharePct)
			}
		}
	}

	// 5. Also verify text output of compare includes counterfactual & schedule sections.
	var textOut, textDiag bytes.Buffer
	_ = runCompare([]string{
		"--input", inPath,
		"--left-provider", "deepseek",
		"--right-provider", "deepinfra",
		"--since", since.Format(time.RFC3339),
		"--as-of", asOf.Format(time.RFC3339),
		"--format", "text",
	}, &textOut, &textDiag)
	if !strings.Contains(textOut.String(), "## Counterfactual reprice") || !strings.Contains(textOut.String(), "## Peak schedule exposure") {
		t.Fatalf("text output missing S12 sections:\n%s", textOut.String())
	}
}
