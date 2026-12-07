package derive

import (
	"testing"
	"time"
)

// TestConstantsMatchDesign pins the PD global constants to the design's
// constants table (r0-foundations.md). The values are PA-provisional and may
// be tuned in the design system; a second definition site may not exist.
func TestConstantsMatchDesign(t *testing.T) {
	if MinOutputTokens != 1000 {
		t.Fatalf("MinOutputTokens = %d, want 1000", MinOutputTokens)
	}
	if ShareTopN != 8 {
		t.Fatalf("ShareTopN = %d, want 8", ShareTopN)
	}
	if BriefFloor != 8*time.Hour {
		t.Fatalf("BriefFloor = %v, want 8h", BriefFloor)
	}
	// The brief's thresholds live at this one site (plan PA-16).
	if TrailingWindows != 7 || MinPriors != 3 {
		t.Fatalf("TrailingWindows/MinPriors = %d/%d, want 7/3", TrailingWindows, MinPriors)
	}
	if AnomalyMultiple != 2.0 || CacheDropPoints != 2.0 {
		t.Fatalf("AnomalyMultiple/CacheDropPoints = %v/%v, want 2/2", AnomalyMultiple, CacheDropPoints)
	}
	if SparklineBins != 48 {
		t.Fatalf("SparklineBins = %d, want 48", SparklineBins)
	}
	if GrainDefaultRule != "most_populated" {
		t.Fatalf("GrainDefaultRule = %q, want most_populated", GrainDefaultRule)
	}
}

// TestPickGrainMostPopulated is the grain-default rule: name the most
// populated grain, never pool.
func TestPickGrainMostPopulated(t *testing.T) {
	got, n := PickGrain([]GrainPopulation{
		{Grain: "tokstats", N: 12},
		{Grain: "sdk", N: 40},
		{Grain: "core", N: 3},
	})
	if got != "sdk" || n != 40 {
		t.Fatalf("PickGrain = %q/%d, want sdk/40", got, n)
	}
}

// TestPickGrainTieBreak fixes the PA-provisional order
// sdk > tokstats > legacy_tokrate > core > or-upstream so equal populations
// resolve deterministically instead of by map order.
func TestPickGrainTieBreak(t *testing.T) {
	order := []string{"sdk", "tokstats", "legacy_tokrate", "core", "or-upstream"}
	// Every pair in the fixed order: the earlier grain wins a tie.
	for i := 0; i < len(order); i++ {
		for j := i + 1; j < len(order); j++ {
			got, n := PickGrain([]GrainPopulation{
				{Grain: order[j], N: 7},
				{Grain: order[i], N: 7},
			})
			if got != order[i] || n != 7 {
				t.Fatalf("tie %s/%s picked %q/%d, want %q", order[i], order[j], got, n, order[i])
			}
		}
	}
}

// TestPickGrainEmpty answers with no grain rather than a default one.
func TestPickGrainEmpty(t *testing.T) {
	if got, n := PickGrain(nil); got != "" || n != 0 {
		t.Fatalf("PickGrain(nil) = %q/%d, want empty", got, n)
	}
	if got, n := PickGrain([]GrainPopulation{{Grain: "sdk", N: 0}}); got != "" || n != 0 {
		t.Fatalf("PickGrain(zero populations) = %q/%d, want empty", got, n)
	}
}

// TestModelsConstants pins the two constants R3 adds and proves the median
// gate has one spelling (aggregate.SpeedMedianMinN aliases MinMedianN; that
// assertion lives in internal/aggregate, which may import this package).
func TestModelsConstants(t *testing.T) {
	if MinMedianN != 5 {
		t.Fatalf("MinMedianN = %d, want the design's 5", MinMedianN)
	}
	if WasteTopN != 10 {
		t.Fatalf("WasteTopN = %d, want 10", WasteTopN)
	}
	if MinOutputTokens != 1_000 {
		t.Fatalf("MinOutputTokens = %d, want the PD floor 1000", MinOutputTokens)
	}
	if CompactionColdPrefillFloor != 100_000 {
		t.Fatalf("CompactionColdPrefillFloor = %d, want the PD floor 100000", CompactionColdPrefillFloor)
	}
}

func TestS11Constants(t *testing.T) {
	if QueueStallTTFT != 60*time.Second {
		t.Fatalf("QueueStallTTFT = %v, want 60s", QueueStallTTFT)
	}
	if QueueStallTTFTMS != 60_000 {
		t.Fatalf("QueueStallTTFTMS = %v, want 60000", QueueStallTTFTMS)
	}
	if DecodeCollapseRatio != 0.5 {
		t.Fatalf("DecodeCollapseRatio = %v, want 0.5", DecodeCollapseRatio)
	}
}
