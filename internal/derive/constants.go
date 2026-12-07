// Package derive owns the canonical derivations (design §7.2). It is pure:
// local.Result + Scope in, numbers out. No network, no disk, no clock.
package derive

import "time"

// PD, PA-provisional values (design §5 "Provisional decisions in force"):
// the values may be tuned in the design system; single-definition-ness may
// not. This is the only file that states them.
const (
	MinOutputTokens int64 = 1_000         // waste ranking (Models), cold-heavy ranking (Cache)
	ShareTopN             = 8             // every share display; the rest folds into "Other"
	BriefFloor            = 8 * time.Hour // since-last-seen floor (parent Open Q7)

	// Brief (catalog entry 11) thresholds. TrailingWindows and MinPriors
	// are the design's comparison shape: seven immediately-preceding
	// same-length windows, at least three known ones before Δ is stated.
	TrailingWindows = 7
	MinPriors       = 3
	AnomalyMultiple = 2.0

	// CacheDropPoints is PA-provisional: a fixed drop in percentage points
	// against the trailing median. Revisit when data shows the threshold is
	// noisy (plan PA, design Events feed item 2).
	CacheDropPoints = 2.0

	// SparklineBins is PA-provisional: the design fixes one sparkline and
	// not its bucket count; 48 over the default 8h window is 10 minutes.
	SparklineBins = 48

	// MinMedianN is the design's median gate (design r3 §3 "median min-n 5").
	// It is the one definition: aggregate.SpeedMedianMinN aliases it, so no
	// second spelling of the gate exists.
	MinMedianN = 5

	// WasteTopN is PA-provisional: the design fixes "top sessions", not a
	// count; 10 fits the page and the drill budget (PA-13).
	WasteTopN = 10

	// ColdHeavyTopN is PA-4: the design fixes the floor (PD MinOutputTokens)
	// but not a count; 10 mirrors WasteTopN's page and drill budget.
	ColdHeavyTopN = 10

	// QueueStallTTFT is PA-provisional: TTFT above 60s indicates a provider
	// queue stall / failover tail-latency trap rather than normal prefill
	// (design §6.1, §7.2, Decision Ledger 2026-10-24).
	QueueStallTTFT = 60 * time.Second

	// QueueStallTTFTMS is QueueStallTTFT in milliseconds for ms-typed metrics.
	QueueStallTTFTMS = float64(QueueStallTTFT / time.Millisecond)

	// DecodeCollapseRatio is PA-provisional: an output tok/s ratio <= 0.5
	// (50% or greater drop from baseline short-context p50) flags decode
	// bandwidth degradation under context depth (design §7.2 S11).
	DecodeCollapseRatio = 0.5

	// CompactionColdPrefillFloor is the PD cold-prefill floor (design §6.2, S13):
	// uncached input tokens on a sudden cached_tokens == 0 turn following warm
	// context must reach this floor to trigger compaction_prefix_break.
	CompactionColdPrefillFloor int64 = 100_000
)

// GrainDefaultRule names the design's rule, not a grain: the most-populated
// grain where more than one exists, named in the provenance line, never pooled.
const GrainDefaultRule = "most_populated"

// grainOrder is the PA-provisional tie-break: coarsest first, so equal
// populations resolve deterministically and never pool.
var grainOrder = []string{"sdk_stream_invocation", "sdk_assistant_message", "sdk", "tokstats", "legacy_tokrate", "core", "or-upstream"}

// GrainPopulation is one candidate grain and how many rows it holds.
type GrainPopulation struct {
	Grain string
	N     int
}

// PickGrain is the one implementation of the grain-default rule: the
// most-populated grain, ties broken by grainOrder. An all-grains request is
// not a grain, so it never answers "all"; no population answers "".
func PickGrain(candidates []GrainPopulation) (string, int) {
	best, bestN := "", 0
	rank := func(g string) int {
		for i, name := range grainOrder {
			if name == g {
				return i
			}
		}
		return len(grainOrder)
	}
	for _, c := range candidates {
		if c.N <= 0 {
			continue
		}
		switch {
		case c.N > bestN:
			best, bestN = c.Grain, c.N
		case c.N == bestN && rank(c.Grain) < rank(best):
			best = c.Grain
		}
	}
	return best, bestN
}
