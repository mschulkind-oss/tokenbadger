// Architecture and invariants: docs/reference/performance-analytics.md
//
// Speed analytics core (P1): pure functions over local.Result plus a
// SpeedFilter. No network, no disk. The CLI projects from here so parity
// holds by construction (design D3/P6). Grains (sdk / tokstats /
// legacy_tokrate / core / or-upstream) are never pooled: every builder
// computes per-grain views, and grain=all concatenates separate views.
//
// Small math helpers below (speedModelFamily, speedQuantile) duplicate
// internal/report/compare.go (~30 lines, noted at each site) because those
// helpers are unexported and exporting them would widen the schema
// package's API for analytics use. Import direction (aggregate -> report)
// is acyclic, but reuse is impossible without an export, so local copies
// with a source comment are the cleaner seam.
package aggregate

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

// Performance schema versions the tokenbadger performance JSON contract.
const PerformanceSchemaVersion = 1

// Speed grain selectors. or-upstream needs the P2 provider fetch; in P1 it
// resolves to a not-available view, never to local rows.
const (
	SpeedGrainSDK        = "sdk"
	SpeedGrainSDKStream  = "sdk_stream_invocation"
	SpeedGrainSDKMessage = "sdk_assistant_message"
	SpeedGrainTokstats   = "tokstats"
	SpeedGrainLegacy     = "legacy_tokrate"
	SpeedGrainCore       = "core"
	SpeedGrainUpstream   = "or-upstream"
	SpeedGrainAll        = "all"
)

// SpeedContextBins are the printed context-bin constants
// (docs/reference/performance-analytics.md#why-its-this-way, OQ-P2).
// No other bin scheme is used in speed analysis.
var SpeedContextBins = []string{"<10k", "10-50k", "50-100k", "100-200k", "200k+"}

const (
	// SpeedMedianMinN gates binned medians and per-cell profile rows. It is
	// derive.MinMedianN: one definition, no second spelling of the gate.
	SpeedMedianMinN = derive.MinMedianN
	// SpeedRegressionMinN gates robust-SE reporting for OLS fits.
	SpeedRegressionMinN = 30
)

// SpeedFilter selects speed evidence. Empty Model/Provider/Repo means all;
// Model matches the explicit model family (no substring matching);
// Provider and Repo match exact stored labels.
type SpeedFilter struct {
	Since    time.Time
	AsOf     time.Time
	Model    string
	Provider string
	Repo     string
	Grain    string
}

func (f SpeedFilter) validate() error {
	switch f.Grain {
	case SpeedGrainSDK, SpeedGrainSDKStream, SpeedGrainSDKMessage, SpeedGrainTokstats, SpeedGrainLegacy, SpeedGrainCore, SpeedGrainUpstream, SpeedGrainAll, "":
	default:
		return fmt.Errorf("invalid grain %q: want sdk|sdk_stream_invocation|sdk_assistant_message|tokstats|legacy_tokrate|core|or-upstream|all", f.Grain)
	}
	if !f.AsOf.IsZero() && f.Since.After(f.AsOf) {
		return fmt.Errorf("inverted window: since is after as-of")
	}
	return nil
}

func (f SpeedFilter) grain() string {
	if f.Grain == "" {
		return SpeedGrainAll
	}
	return f.Grain
}

// speedModelFamily is pricing.ModelFamily: one explicit alias table, never
// substring matching, so this section and report.modelFamily cannot drift.
func speedModelFamily(s string) string { return pricing.ModelFamily(s) }

// speedQuantile mirrors report.quantile (internal/report/compare.go):
// nearest rank sorted[ceil(q*n)-1]. The input is copied so caller order
// is preserved.
func speedQuantile(v []float64, q float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	n := int(math.Ceil(q*float64(len(c)))) - 1
	if n < 0 {
		n = 0
	}
	if n >= len(c) {
		n = len(c) - 1
	}
	x := c[n]
	return &x
}

func speedNum(n *int64) *float64 {
	if n == nil {
		return nil
	}
	v := float64(*n)
	return &v
}

// speedPrompt mirrors report.promptCounts (internal/report/compare.go) for
// transcript/SDK token shapes: uncached input plus cache parts recovers
// total prompt context; the SDK openai-completions convention (cache
// excluded from input) is handled by the same sum.
func speedPrompt(t local.Tokens) (*float64, *float64) {
	var p float64
	if t.Input.Value != nil && t.CacheRead.Value != nil && t.CacheWrite.Value != nil {
		p = float64(*t.Input.Value) + float64(*t.CacheRead.Value) + float64(*t.CacheWrite.Value)
	} else if t.Total.Value != nil && t.Output.Value != nil && *t.Total.Value >= *t.Output.Value {
		p = float64(*t.Total.Value - *t.Output.Value)
	} else {
		return nil, nil
	}
	if t.CacheRead.Value == nil {
		return &p, nil
	}
	if p <= 0 {
		return &p, nil
	}
	c := float64(*t.CacheRead.Value) / p
	return &p, &c
}

// EraWindowForLocal maps a non-all era to a local time window so --era
// scopes the local sections (speed/context/ttft): era2 sets since=cutoff,
// era1 sets as-of=cutoff, intersected with any explicit --since/--as-of.
// The era value "all" (or empty) leaves the window unchanged. An invalid
// era errors; an inverted window surfaces from SpeedFilter validation.
func EraWindowForLocal(era string, since, asOf time.Time) (time.Time, time.Time, error) {
	switch era {
	case "", string(provider.EraAll):
		return since, asOf, nil
	case string(provider.Era1):
		if asOf.IsZero() || asOf.After(provider.EraCutoff) {
			asOf = provider.EraCutoff
		}
		return since, asOf, nil
	case string(provider.Era2):
		if since.IsZero() || since.Before(provider.EraCutoff) {
			since = provider.EraCutoff
		}
		return since, asOf, nil
	default:
		return since, asOf, fmt.Errorf("invalid era %q: want era1|era2|all", era)
	}
}

// speedSample is one timed row in a single grain's boundary. Completion and
// first-content share the grain boundary; prompt/output/cache/reasoning
// are token counters for workload description and regression.
type speedSample struct {
	model, provider, repo            string
	time                             time.Time
	prompt, output, cache, reasoning *float64
	completion, firstContent         *float64
	invalid                          bool
}

func (f SpeedFilter) matches(s speedSample) bool {
	if !f.Since.IsZero() && s.time.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && s.time.After(f.AsOf) {
		return false
	}
	if f.Model != "" && speedModelFamily(s.model) != speedModelFamily(f.Model) {
		return false
	}
	if f.Provider != "" && s.provider != f.Provider {
		return false
	}
	if f.Repo != "" && s.repo != f.Repo {
		return false
	}
	return true
}

// SpeedGrainCoverage carries the per-section, per-grain denominators:
// n timed rows over n total rows, with epoch-invalid rows counted, never used.
type SpeedGrainCoverage struct {
	Grain             string `json:"grain"`
	Boundary          string `json:"boundary"`
	NTimed            int    `json:"n_timed"`
	NTotal            int    `json:"n_total"`
	NDiscardedInvalid int    `json:"n_discarded_invalid"`
}

func speedBoundary(grain string) string {
	switch grain {
	case SpeedGrainSDK, SpeedGrainSDKStream, SpeedGrainSDKMessage:
		return "sdk client completion (client-derived; timing boundaries not independently verified)"
	case SpeedGrainTokstats:
		return "client-derived/unverified (wait is not TTFT; e2e stands in for completion)"
	case SpeedGrainLegacy:
		return "legacy turn_start->endedAt, ratesFrom=usage (client-derived; not server decode)"
	case SpeedGrainCore:
		return "transport adapter_terminal completion (client-observed)"
	default:
		return "or-upstream timing lives in the matrix section (upstream timing log), never in local rows"
	}
}

func speedCaveats(grain string) []string {
	base := []string{
		"observational only: no causal speed winner; cache warmth and time-of-day uncontrolled",
		"grain=" + grain + ", boundary=" + speedBoundary(grain),
	}
	if grain == SpeedGrainSDK || grain == SpeedGrainSDKStream || grain == SpeedGrainSDKMessage {
		base = append(base, "thinking level unknown on the SDK grain")
	}
	if grain == SpeedGrainTokstats {
		base = append(base, "tokstats carries thinkingLevel/reasoning tokens where the producer records them")
	}
	return base
}

// collectGrain extracts one grain's rows. SDK rows require a positive
// client completion on a successful, non-conflicted observation;
// tokstats rows require usable e2e/duration timing; legacy rows follow the
// compare eligibility rules (usage rates, turn_start anchor); core rows
// require adapter_terminal success. Invalid rows are flagged, never timed.
func collectGrain(res local.Result, grain string) []speedSample {
	switch grain {
	case SpeedGrainSDKStream:
		return sdkSpeedRows(res, SpeedGrainSDKStream)
	case SpeedGrainSDKMessage:
		return sdkSpeedRows(res, SpeedGrainSDKMessage)
	case SpeedGrainTokstats:
		return tokstatsSpeedRows(res)
	case SpeedGrainLegacy:
		return legacySpeedRows(res)
	case SpeedGrainCore:
		return coreSpeedRows(res)
	default:
		return nil
	}
}

func sdkSpeedRows(res local.Result, producerGrain string) []speedSample {
	out := []speedSample{}
	for _, x := range res.SDKObservations {
		if x.Grain != producerGrain {
			continue
		}
		p, c := speedPrompt(x.Tokens)
		s := speedSample{model: x.Model, provider: x.Provider, repo: x.Repo, time: x.Time,
			prompt: p, output: speedNum(x.Tokens.Output.Value), cache: c, reasoning: speedNum(x.Tokens.Reasoning.Value)}
		if x.Disposition == "excluded_conflict" || x.Pairing == "conflict" {
			s.invalid = true
			out = append(out, s)
			continue
		}
		if x.Outcome == "success" && x.CompletedMS != nil && *x.CompletedMS > 0 {
			v := *x.CompletedMS
			s.completion = &v
			if x.FirstContentMS != nil && *x.FirstContentMS >= 0 {
				v := *x.FirstContentMS
				s.firstContent = &v
			}
		}
		out = append(out, s)
	}
	return out
}

func tokstatsSpeedRows(res local.Result) []speedSample {
	out := []speedSample{}
	for _, x := range res.Observations {
		if x.TokStats == nil {
			continue
		}
		p, c := speedPrompt(x.Tokens)
		s := speedSample{model: x.Model, provider: x.Provider, repo: x.Repo, time: x.Time,
			prompt: p, output: speedNum(x.Tokens.Output.Value), cache: c, reasoning: speedNum(x.Tokens.Reasoning.Value)}
		t := x.TokStats
		if t.FirstDeltaInvalid {
			s.invalid = true
			out = append(out, s)
			continue
		}
		if t.E2EMS != nil && *t.E2EMS > 0 {
			v := float64(*t.E2EMS)
			s.completion = &v
		} else if t.DurationMS != nil && *t.DurationMS > 0 {
			v := float64(*t.DurationMS)
			s.completion = &v
		}
		if t.FirstDeltaMS != nil && *t.FirstDeltaMS >= 0 {
			v := *t.FirstDeltaMS
			s.firstContent = &v
		}
		out = append(out, s)
	}
	return out
}

func legacySpeedRows(res local.Result) []speedSample {
	out := []speedSample{}
	for _, x := range res.Observations {
		if x.Performance == nil {
			continue
		}
		p, c := speedPrompt(x.Tokens)
		s := speedSample{model: x.Model, provider: x.Provider, repo: x.Repo, time: x.Time,
			prompt: p, output: speedNum(x.Tokens.Output.Value), cache: c, reasoning: speedNum(x.Tokens.Reasoning.Value)}
		t := x.Performance
		if t.RatesFrom != "usage" || t.AnchoredBy != "turn_start" || t.TurnStartedAt == nil || t.EndedAt == nil || *t.EndedAt <= *t.TurnStartedAt {
			out = append(out, s)
			continue
		}
		v := float64(*t.EndedAt - *t.TurnStartedAt)
		s.completion = &v
		if t.TTFTMS != nil && *t.TTFTMS >= 0 {
			v := *t.TTFTMS
			s.firstContent = &v
		}
		out = append(out, s)
	}
	return out
}

func coreSpeedRows(res local.Result) []speedSample {
	out := []speedSample{}
	for _, x := range res.CoreEvidence.Attempts {
		if x["grain"] != "transport_generation_attempt" {
			continue
		}
		tm, u := speedRecord(x["timing"]), speedRecord(x["usage"])
		var t time.Time
		if b, ok := x["time"].(time.Time); ok {
			t = b
		}
		s := speedSample{model: speedLabel(x, "selected_model"), provider: speedLabel(x, "requested_provider"), repo: speedLabel(x, "repo"), time: t, output: speedNumeric(u, "output")}
		if speedLabel(x, "disposition") == "excluded_conflict" || speedLabel(x, "outcome") != "success" {
			s.invalid = true
			out = append(out, s)
			continue
		}
		if v := speedNumeric(tm, "completed_offset_ms"); v != nil && *v > 0 {
			s.completion = v
		}
		if v := speedNumeric(tm, "first_content_offset_ms"); v != nil && *v >= 0 {
			s.firstContent = v
		}
		in, read, write := speedNumeric(u, "input"), speedNumeric(u, "cache_read"), speedNumeric(u, "cache_write")
		if in != nil && read != nil && write != nil {
			p := *in
			if speedLabel(u, "input_count_convention") == "excludes_cache" {
				p += *read + *write
			}
			s.prompt = &p
			if p > 0 {
				c := *read / p
				s.cache = &c
			}
		}
		out = append(out, s)
	}
	return out
}

func speedRecord(v any) map[string]any {
	m, _ := v.(map[string]any)
	if m != nil {
		return m
	}
	return map[string]any{}
}

func speedLabel(m map[string]any, k string) string {
	s, _ := m[k].(string)
	if s == "" {
		return "unknown"
	}
	return s
}

func speedNumeric(m map[string]any, k string) *float64 {
	n, ok := m[k].(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return &n
}

// selectedGrains resolves the grain selector to per-grain views.
// or-upstream has no local rows in P1; sdk expands to the two producer SDK
// grains; all concatenates the five local grains as separate views, never pooled.
func selectedGrains(grain string) []string {
	switch grain {
	case "", SpeedGrainAll:
		return []string{SpeedGrainSDKStream, SpeedGrainSDKMessage, SpeedGrainTokstats, SpeedGrainLegacy, SpeedGrainCore}
	case SpeedGrainSDK:
		return []string{SpeedGrainSDKStream, SpeedGrainSDKMessage}
	default:
		return []string{grain}
	}
}

// QuantilePair holds p50/p90 summaries; nil means unknown, never zero.
type QuantilePair struct {
	P50 *float64 `json:"p50"`
	P90 *float64 `json:"p90"`
}

func speedPair(v []float64) QuantilePair {
	return QuantilePair{P50: speedQuantile(v, 0.5), P90: speedQuantile(v, 0.9)}
}

// outputRate returns output tokens per second at a client completion
// boundary; nil when either side is unknown or non-positive.
func outputRate(output, completionMS *float64) *float64 {
	if output == nil || completionMS == nil || *completionMS <= 0 || *output < 0 {
		return nil
	}
	v := *output * 1000 / *completionMS
	return &v
}
