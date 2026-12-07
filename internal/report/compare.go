package report

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// ComparisonInput is the complete schema-3 collect projection, never a transcript.
type ComparisonRequest struct {
	local.Observation
	SessionKey string `json:"session_key"`
}
type ComparisonInput struct {
	local.CoreEvidence
	CollectedAt time.Time              `json:"collected_at"`
	Collection  local.Collection       `json:"collection"`
	Schema      int                    `json:"schema"`
	Limited     bool                   `json:"limited"`
	SDKLimited  bool                   `json:"sdk_limited"`
	Since       time.Time              `json:"since"`
	AsOf        time.Time              `json:"as_of"`
	Requests    []ComparisonRequest    `json:"requests"`
	SDK         []local.SDKObservation `json:"sdk_observations"`
	Evidence    local.EvidenceCoverage `json:"evidence_coverage"`
	Coverage    []local.Coverage       `json:"coverage"`
	Warnings    []local.Warning        `json:"warnings"`
}
type CompareOptions struct {
	Left               string    `json:"left_provider"`
	Right              string    `json:"right_provider"`
	Model              string    `json:"model_family"`
	Grain              string    `json:"grain"`
	Since              time.Time `json:"since"`
	AsOf               time.Time `json:"as_of"`
	PromptBin          int64     `json:"prompt_bin_tokens"`
	OutputBin          int64     `json:"output_bin_tokens"`
	CacheBin           float64   `json:"cache_share_bin"`
	Min                int       `json:"minimum_per_route"`
	AllowPartial       bool      `json:"allow_partial"`
	CardVersion        string    `json:"card_version,omitempty"`
	ParityCacheHitRate *float64  `json:"parity_cache_hit_rate,omitempty"`
}
type Metric struct {
	Eligible int      `json:"eligible"`
	Excluded int      `json:"excluded"`
	P50      *float64 `json:"p50"`
	P90      *float64 `json:"p90"`
}
type RouteStats struct {
	Population       int            `json:"population"`
	Exclusions       map[string]int `json:"exclusions"`
	CompletionMS     Metric         `json:"client_completion_ms"`
	OutputRate       Metric         `json:"output_tokens_per_client_completion_second"`
	FirstContentMS   Metric         `json:"first_content_ms"`
	FirstReasoningMS Metric         `json:"first_reasoning_ms"`
	FirstVisibleMS   Metric         `json:"first_visible_answer_ms"`
	Prompt           Metric         `json:"prompt_tokens"`
	Output           Metric         `json:"output_tokens"`
	CacheShare       Metric         `json:"cache_share"`
	WeightedRate     *float64       `json:"weighted_output_tokens_per_completion_second"`
}
type Cohort struct {
	Boundary        string     `json:"boundary"`
	Repo            string     `json:"repo"`
	RequestedModel  string     `json:"requested_model_alias"`
	ReturnedModel   string     `json:"returned_model"`
	PromptBin       string     `json:"prompt_bin"`
	OutputBin       string     `json:"output_bin"`
	CacheBin        string     `json:"cache_share_bin"`
	Settings        string     `json:"reasoning_settings"`
	Source          string     `json:"source_format"`
	Day             string     `json:"utc_day"`
	Outcome         string     `json:"outcome"`
	Comparable      bool       `json:"comparable"`
	RequestedMatch  bool       `json:"requested_settings_match"`
	EffectiveParity bool       `json:"effective_settings_parity"`
	Left            RouteStats `json:"left"`
	Right           RouteStats `json:"right"`
}
type BoundarySummary struct {
	Boundary string     `json:"boundary"`
	Left     RouteStats `json:"left"`
	Right    RouteStats `json:"right"`
}
type Comparison struct {
	Readiness       Readiness              `json:"comparison_readiness"`
	InputSchema     int                    `json:"input_schema"`
	CollectedAt     time.Time              `json:"collected_at"`
	CollectedSince  time.Time              `json:"collected_since"`
	CollectedAsOf   time.Time              `json:"collected_as_of"`
	Collection      local.Collection       `json:"collection"`
	OverallBoundary string                 `json:"overall_boundary"`
	Boundaries      []BoundarySummary      `json:"boundary_summaries"`
	Schema          int                    `json:"schema"`
	Options         CompareOptions         `json:"options"`
	Status          string                 `json:"status"`
	Quantile        string                 `json:"quantile_rule"`
	Scope           []string               `json:"limitations"`
	Coverage        []local.Coverage       `json:"coverage"`
	Evidence        local.EvidenceCoverage `json:"evidence_coverage"`
	Warnings        []local.Warning        `json:"warnings"`
	Left            RouteStats             `json:"left"`
	Right           RouteStats             `json:"right"`
	Cohorts         []Cohort               `json:"cohorts"`
	MatchedLeft     int                    `json:"matched_left"`
	MatchedRight    int                    `json:"matched_right"`
	// Cost is the window's canonical blended dollar from internal/pricing,
	// with the card and subscription-model versions echoed. It is a window
	// total, not a per-cohort price: cohorts keep their existing columns.
	Cost                     *pricing.Cost                  `json:"cost,omitempty"`
	RateCardVersion          string                         `json:"rate_card_version,omitempty"`
	SubscriptionModelVersion string                         `json:"subscription_model_version,omitempty"`
	Counterfactuals          *pricing.CounterfactualSuite   `json:"counterfactuals,omitempty"`
	PeakScheduleExposures    []pricing.PeakScheduleExposure `json:"peak_schedule_exposures,omitempty"`
}

// compareCost prices the compared window with the default pinned card and
// no configured capacity. It is a window total: the same disjoint
// actual(metered)+shadow(subscription) rule every other dollar uses, never
// a per-cohort price.
func compareCost(in ComparisonInput, o CompareOptions) (*pricing.Cost, string, string) {
	card, err := pricing.ResolveCard(o.CardVersion)
	if err != nil {
		return nil, "", ""
	}
	var mixes []pricing.Mix
	for _, req := range in.Requests {
		if !o.Since.IsZero() && req.Time.Before(o.Since) || !o.AsOf.IsZero() && req.Time.After(o.AsOf) {
			continue
		}
		mixes = append(mixes, derive.MixOf(req.Observation))
	}
	totals := pricing.Rollup(mixes, &card, nil)
	return &totals.Cost, card.Version, pricing.SubscriptionModelVersion
}

func compareCounterfactualAndSchedule(in ComparisonInput, o CompareOptions) (*pricing.CounterfactualSuite, []pricing.PeakScheduleExposure) {
	obs := make([]local.Observation, 0, len(in.Requests))
	for _, req := range in.Requests {
		if !o.Since.IsZero() && req.Time.Before(o.Since) || !o.AsOf.IsZero() && req.Time.After(o.AsOf) {
			continue
		}
		obs = append(obs, req.Observation)
	}
	var cardPtr *pricing.Card
	if c, err := pricing.ResolveCard(o.CardVersion); err == nil {
		cardPtr = &c
	}
	cf := derive.CounterfactualsFromObservations(obs, cardPtr, nil, o.ParityCacheHitRate)
	pk := derive.PeakScheduleExposuresFromObservations(obs)
	return &cf, pk
}

// modelFamily is pricing.ModelFamily: one explicit alias table for every
// surface, so `compare`, `performance` and the Models ledger agree (PA-11).
func modelFamily(s string) string { return pricing.ModelFamily(s) }

type sample struct {
	provider, repo, model, returned, source, grain, boundary, settings, outcome string
	time                                                                        time.Time
	prompt, output, cache, completed, content, reasoning, visible               *float64
	fields                                                                      map[string]string
	reason                                                                      string
}

func number(t local.Token) *float64 {
	if t.Value == nil {
		return nil
	}
	v := float64(*t.Value)
	return &v
}
func promptCounts(t local.Tokens) (*float64, *float64) {
	// SDK openai-completions excludes BOTH cache read and write from input.
	var p float64
	if t.Input.Value != nil && t.CacheRead.Value != nil && t.CacheWrite.Value != nil {
		p = float64(*t.Input.Value) + float64(*t.CacheRead.Value) + float64(*t.CacheWrite.Value)
	} else if t.Total.Value != nil && t.Output.Value != nil && *t.Total.Value >= *t.Output.Value {
		// Verified SDK normalized total includes uncached input, output, cache read
		// and write (reasoning is a subset of output). This recovers total context,
		// not the unknown individual zero counters.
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
func samples(in ComparisonInput) []sample {
	out := []sample{}
	sessions := map[string]bool{}
	for _, x := range in.SDK {
		if x.SessionKey != "" {
			sessions[x.SessionKey] = true
		}
		p, c := promptCounts(x.Tokens)
		s := sample{provider: x.Provider, repo: x.Repo, model: x.Model, returned: x.ReturnedModel, source: x.Source, grain: x.Grain, boundary: x.StartBoundary + "->" + x.CompletionBoundary, settings: x.ReasoningSettings, outcome: x.Outcome, time: x.Time, prompt: p, cache: c, output: number(x.Tokens.Output), completed: x.CompletedMS, content: x.FirstContentMS, reasoning: x.FirstReasoningMS, visible: x.FirstVisibleMS}
		if x.Disposition == "excluded_conflict" {
			s.reason = "identity_conflict"
		} else if x.Pairing == "open" {
			s.reason = "missing_close"
		} else if x.Pairing == "close_only" {
			s.reason = "missing_start"
		} else if x.Outcome != "success" {
			s.reason = "outcome_" + x.Outcome
		}
		s.fields = sdkFields(x, s)
		out = append(out, s)
	}
	for _, x := range in.Requests {
		p, c := promptCounts(x.Tokens)
		s := sample{provider: x.Provider, repo: x.Repo, model: x.Model, returned: "unknown", source: x.SourceKind, grain: "legacy_tokrate", settings: x.RequestedSettings.CohortKey(), outcome: "unknown", time: x.Time, prompt: p, cache: c, output: number(x.Tokens.Output)}
		if sessions[x.SessionKey] && x.SessionKey != "" {
			s.reason = "raw_session_sdk_overlap_unresolved"
		} else if x.Disposition == "ambiguous_identity" {
			s.reason = "identity_conflict"
		} else if x.Performance == nil {
			s.reason = "missing_supported_timing"
		} else {
			t := x.Performance
			s.boundary = "legacy_" + t.AnchoredBy + "->endedAt;ratesFrom=" + t.RatesFrom
			s.content = t.TTFTMS
			if t.RatesFrom != "usage" {
				s.reason = "estimated_or_unknown_rate_numerator"
			} else if t.AnchoredBy != "turn_start" || t.TurnStartedAt == nil || t.EndedAt == nil || *t.EndedAt <= *t.TurnStartedAt {
				s.reason = "unsupported_legacy_completion_boundary"
			} else {
				d := float64(*t.EndedAt - *t.TurnStartedAt)
				s.completed = &d
			}
		}
		s.fields = rawFields(x, s)
		out = append(out, s)
	}
	out = append(out, coreSamples(in.CoreEvidence)...)
	return out
}
func quantile(v []float64, q float64) *float64 {
	if len(v) == 0 {
		return nil
	}
	sort.Float64s(v)
	n := int(math.Ceil(q*float64(len(v)))) - 1
	if n < 0 {
		n = 0
	}
	x := v[n]
	return &x
}
func metric(v []float64, n int) Metric {
	return Metric{Eligible: len(v), Excluded: n - len(v), P50: quantile(v, .5), P90: quantile(v, .9)}
}
func stats(ss []sample) RouteStats {
	r := RouteStats{Population: len(ss), Exclusions: map[string]int{}}
	completion, rate, content, reasoning, visible, prompt, output, cache := []float64{}, []float64{}, []float64{}, []float64{}, []float64{}, []float64{}, []float64{}, []float64{}
	totalTokens, totalMS := 0.0, 0.0
	add := func(v *float64, dst *[]float64) {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0 {
			*dst = append(*dst, *v)
		}
	}
	for _, s := range ss {
		if s.reason != "" {
			r.Exclusions[s.reason]++
			continue
		}
		add(s.prompt, &prompt)
		add(s.output, &output)
		add(s.cache, &cache)
		if s.completed != nil && *s.completed > 0 {
			add(s.completed, &completion)
			if s.output != nil {
				v := *s.output * 1000 / *s.completed
				add(&v, &rate)
				totalTokens += *s.output
				totalMS += *s.completed
			} else {
				r.Exclusions["unknown_output"]++
			}
		} else {
			r.Exclusions["missing_positive_completion"]++
		}
		add(s.content, &content)
		add(s.reasoning, &reasoning)
		add(s.visible, &visible)
		if s.prompt == nil {
			r.Exclusions["unknown_prompt_or_cache_convention"]++
		}
	}
	n := len(ss)
	r.CompletionMS = metric(completion, n)
	r.OutputRate = metric(rate, n)
	r.FirstContentMS = metric(content, n)
	r.FirstReasoningMS = metric(reasoning, n)
	r.FirstVisibleMS = metric(visible, n)
	r.Prompt = metric(prompt, n)
	r.Output = metric(output, n)
	r.CacheShare = metric(cache, n)
	if totalMS > 0 {
		v := totalTokens * 1000 / totalMS
		r.WeightedRate = &v
	}
	return r
}
func bin(v *float64, width float64) string {
	if v == nil {
		return "unknown"
	}
	lo := math.Floor(*v/width) * width
	return fmt.Sprintf("[%g,%g)", lo, lo+width)
}
func Compare(in ComparisonInput, o CompareOptions) (Comparison, int, error) {
	if in.Schema != 3 {
		return Comparison{}, 1, fmt.Errorf("input must be schema-3 collect JSON")
	}
	if (in.Limited || in.SDKLimited || in.CoreEvidence.Limited || in.GapLimited) && !o.AllowPartial {
		return Comparison{}, 1, fmt.Errorf("capped evidence; recollect with --limit 0")
	}
	if o.Left == o.Right || o.Min < 1 || o.PromptBin <= 0 || o.OutputBin <= 0 || o.CacheBin <= 0 || o.CacheBin > 1 || !memberGrain(o.Grain) {
		return Comparison{}, 1, fmt.Errorf("invalid comparison options")
	}
	if !in.Since.IsZero() && (o.Since.IsZero() || o.Since.Before(in.Since)) || !in.AsOf.IsZero() && (o.AsOf.IsZero() || o.AsOf.After(in.AsOf)) {
		return Comparison{}, 1, fmt.Errorf("comparison window exceeds collected evidence")
	}
	r := Comparison{InputSchema: in.Schema, CollectedAt: in.CollectedAt, CollectedSince: in.Since, CollectedAsOf: in.AsOf, Collection: in.Collection, Schema: 2, Options: o, Status: "insufficient", Quantile: "nearest rank: sorted[ceil(q*n)-1]", Coverage: in.Coverage, Evidence: in.Evidence, Warnings: in.Warnings, Cohorts: []Cohort{}, Scope: []string{"route labels are requested provider, not upstream attribution", "SDK completion is client SDK result/message end, not server decode", "raw sessions with SDK evidence excluded conservatively; cumulative workflow accounting never added", "unknown prompt/cache/settings are not proven workload matches; reasoning is already a subset of output", "standalone transport attempts are nonadditive; hidden retries, durable recording completeness and upstream attribution remain unproven", "cohorts stratify UTC day, repo, source, grain/boundary, model aliases, returned model and workload bins; association is not causal speed"}}
	r.Cost, r.RateCardVersion, r.SubscriptionModelVersion = compareCost(in, o)
	r.Counterfactuals, r.PeakScheduleExposures = compareCounterfactualAndSchedule(in, o)
	left, right := []sample{}, []sample{}
	groups := map[string][]sample{}
	templates := map[string]Cohort{}
	for _, s := range samples(in) {
		if s.provider != o.Left && s.provider != o.Right || modelFamily(s.model) != o.Model || !o.Since.IsZero() && s.time.Before(o.Since) || !o.AsOf.IsZero() && s.time.After(o.AsOf) {
			continue
		}
		// Retain overlap/exclusion populations even when their grain isn't selected.
		if s.grain != o.Grain && o.Grain != "all" {
			if s.reason == "raw_session_sdk_overlap_unresolved" {
			} else {
				continue
			}
		}
		if s.provider == o.Left {
			left = append(left, s)
		} else {
			right = append(right, s)
		}
		if s.reason != "" {
			continue
		}
		c := Cohort{Boundary: s.grain + ":" + s.boundary, Repo: s.repo, RequestedModel: modelFamily(s.model), ReturnedModel: modelFamily(s.returned), PromptBin: bin(s.prompt, float64(o.PromptBin)), OutputBin: bin(s.output, float64(o.OutputBin)), CacheBin: bin(s.cache, o.CacheBin), Settings: s.settings, Source: s.source, Day: s.time.UTC().Format("2006-01-02"), Outcome: s.outcome}
		b, _ := json.Marshal(c)
		k := string(b)
		groups[k] = append(groups[k], s)
		templates[k] = c
	}
	readinessPartial := in.Limited || in.SDKLimited || in.CoreEvidence.Limited || in.GapLimited
	for _, w := range in.Warnings {
		if w.Code != "missing_default_root" {
			readinessPartial = true
		}
	}
	r.Readiness = readiness(append(append([]sample{}, left...), right...), []string{o.Left, o.Right}, o.Grain, o.Min, readinessPartial, len(in.Sources) > 0)
	r.Left = stats(left)
	r.Right = stats(right)
	boundaryGroups := map[string][]sample{}
	for _, s := range append(append([]sample{}, left...), right...) {
		if s.reason == "" {
			k := s.grain + ":" + s.boundary
			boundaryGroups[k] = append(boundaryGroups[k], s)
		}
	}
	boundaryKeys := []string{}
	for k := range boundaryGroups {
		boundaryKeys = append(boundaryKeys, k)
	}
	sort.Strings(boundaryKeys)
	r.Boundaries = []BoundarySummary{}
	for _, k := range boundaryKeys {
		l, rr := []sample{}, []sample{}
		for _, s := range boundaryGroups[k] {
			if s.provider == o.Left {
				l = append(l, s)
			} else {
				rr = append(rr, s)
			}
		}
		r.Boundaries = append(r.Boundaries, BoundarySummary{k, stats(l), stats(rr)})
	}
	r.OverallBoundary = "no_eligible_boundary"
	if len(boundaryKeys) == 1 {
		r.OverallBoundary = boundaryKeys[0]
	} else if len(boundaryKeys) > 1 {
		r.OverallBoundary = "mixed_boundaries_not_pooled"
		for _, s := range []*RouteStats{&r.Left, &r.Right} {
			s.CompletionMS = metric(nil, s.Population)
			s.OutputRate = metric(nil, s.Population)
			s.FirstContentMS = metric(nil, s.Population)
			s.FirstReasoningMS = metric(nil, s.Population)
			s.FirstVisibleMS = metric(nil, s.Population)
			s.Prompt = metric(nil, s.Population)
			s.Output = metric(nil, s.Population)
			s.CacheShare = metric(nil, s.Population)
			s.WeightedRate = nil
			s.Exclusions["mixed_boundaries_not_pooled"] = s.Population
		}
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		c := templates[k]
		l, rr := []sample{}, []sample{}
		for _, s := range groups[k] {
			if s.provider == o.Left {
				l = append(l, s)
			} else {
				rr = append(rr, s)
			}
		}
		c.Left = stats(l)
		c.Right = stats(rr)
		c.Comparable = c.PromptBin != "unknown" && c.OutputBin != "unknown" && c.CacheBin != "unknown" && c.Left.OutputRate.Eligible >= o.Min && c.Right.OutputRate.Eligible >= o.Min
		c.RequestedMatch = c.Comparable && strings.HasPrefix(c.Settings, "requested_thinking:") && strings.Contains(c.Settings, ":pi_parent_ancestry:known:")
		if c.Comparable {
			r.MatchedLeft += c.Left.OutputRate.Eligible
			r.MatchedRight += c.Right.OutputRate.Eligible
		}
		r.Cohorts = append(r.Cohorts, c)
	}
	if r.MatchedLeft > 0 && r.MatchedRight > 0 {
		r.Status = "observational_matched_cohorts"
	}
	partial := in.Limited || in.SDKLimited || in.CoreEvidence.Limited || in.GapLimited
	for _, w := range in.Warnings {
		if w.Code != "missing_default_root" {
			partial = true
		}
	}
	code := 0
	if partial {
		r.Status = "partial_" + r.Status
		code = 2
	}
	if r.MatchedLeft == 0 || r.MatchedRight == 0 {
		code = 2
	}
	return r, code, nil
}
func memberGrain(s string) bool {
	return s == "sdk_stream_invocation" || s == "sdk_assistant_message" || s == "legacy_tokrate" || s == "transport_generation_attempt" || s == "all"
}
func RenderComparisonText(r Comparison) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Route comparison\n\nStatus: %s. No causal speed winner.\n\nRoutes: %s n=%d, %s n=%d; matched eligible %d / %d.\n\nWindow: %s — %s; grain %s; model %s. Bins prompt=%d output=%d cache=%g; minimum per route=%d.\n\nOverall boundary: %s. Quantiles: %s.\n", r.Status, r.Options.Left, r.Left.Population, r.Options.Right, r.Right.Population, r.MatchedLeft, r.MatchedRight, r.Options.Since.Format(time.RFC3339), r.Options.AsOf.Format(time.RFC3339), r.Options.Grain, r.Options.Model, r.Options.PromptBin, r.Options.OutputBin, r.Options.CacheBin, r.Options.Min, r.OverallBoundary, r.Quantile)
	b.WriteString(RenderReadiness(r.Readiness))
	value := func(v *float64) string {
		if v == nil {
			return "unknown"
		}
		return fmt.Sprintf("%.3f", *v)
	}
	show := func(label string, s RouteStats) {
		fmt.Fprintf(&b, "- %s: n=%d; completion ms n=%d excluded=%d p50=%s p90=%s; output tokens/client completion second n=%d excluded=%d p50=%s p90=%s weighted=%s; first content ms n=%d p50=%s p90=%s; prompt p50=%s output p50=%s cache share p50=%s.\n", label, s.Population, s.CompletionMS.Eligible, s.CompletionMS.Excluded, value(s.CompletionMS.P50), value(s.CompletionMS.P90), s.OutputRate.Eligible, s.OutputRate.Excluded, value(s.OutputRate.P50), value(s.OutputRate.P90), value(s.WeightedRate), s.FirstContentMS.Eligible, value(s.FirstContentMS.P50), value(s.FirstContentMS.P90), value(s.Prompt.P50), value(s.Output.P50), value(s.CacheShare.P50))
		keys := []string{}
		for k := range s.Exclusions {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "  - exclusion %s: %d\n", k, s.Exclusions[k])
		}
	}
	fmt.Fprintf(&b, "\nInput schema %d collected %s (collection bounds %s — %s); parsed/reused files %d/%d, source/cache bytes %d/%d.\n", r.InputSchema, r.CollectedAt.Format(time.RFC3339), r.CollectedSince.Format(time.RFC3339), r.CollectedAsOf.Format(time.RFC3339), r.Collection.Parsed, r.Collection.Reused, r.Collection.BytesRead, r.Collection.CacheBytesRead)
	b.WriteString("\n## Route populations\n\n")
	show(r.Options.Left, r.Left)
	show(r.Options.Right, r.Right)
	for _, c := range r.Boundaries {
		fmt.Fprintf(&b, "\n## Boundary %s\n\n", c.Boundary)
		show(r.Options.Left, c.Left)
		show(r.Options.Right, c.Right)
	}
	for _, c := range r.Cohorts {
		fmt.Fprintf(&b, "\n### Cohort %s / %s / %s\n\nBoundary %s; source %s; model %s returned %s; prompt %s output %s cache %s reasoning settings %s outcome %s; descriptive workload comparable=%t (NOT effective-settings parity; unknown settings remain confounded).\n", c.Repo, c.Day, c.RequestedModel, c.Boundary, c.Source, c.RequestedModel, c.ReturnedModel, c.PromptBin, c.OutputBin, c.CacheBin, c.Settings, c.Outcome, c.Comparable)
		show(r.Options.Left, c.Left)
		show(r.Options.Right, c.Right)
	}
	fmt.Fprintf(&b, "\nCoverage: workflow containers %d/%d recorded; paired %d open %d close-only %d conflicts %d. Transport: %s.\n\nLimitations: %s.\n", r.Evidence.RecordedWorkflows, r.Evidence.Workflows, r.Evidence.Paired, r.Evidence.Open, r.Evidence.CloseOnly, r.Evidence.Conflicts, r.Evidence.Transport, strings.Join(r.Scope, "; "))
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "warning %s %s: %d\n", w.Source, w.Code, w.Count)
	}
	if r.Counterfactuals != nil {
		b.WriteString("\n## Counterfactual reprice\n\n")
		if r.Counterfactuals.ParityCacheHitRate != nil {
			fmt.Fprintf(&b, "Baseline card: %s (parity cache hit %.2f%%, basis %s).\n", r.Counterfactuals.BaselineCard, *r.Counterfactuals.ParityCacheHitRate*100, r.Counterfactuals.ParityBasis)
		} else {
			fmt.Fprintf(&b, "Baseline card: %s (basis %s).\n", r.Counterfactuals.BaselineCard, r.Counterfactuals.ParityBasis)
		}
		for _, c := range r.Counterfactuals.Candidates {
			if c.NullReason != "" {
				fmt.Fprintf(&b, "- %s (%s): %s\n", c.CardVersion, c.Route, c.NullReason)
				continue
			}
			fmt.Fprintf(&b, "- %s (%s): blended $%.6f/Mtok (vs base %s%%), active $%.6f/Mtok (vs base %s%%)\n",
				c.CardVersion, c.Route, *c.BlendedPerMUSD, value(c.VsBaselinePct), *c.ActiveBlendedPerMUSD, value(c.ActiveVsBaselinePct))
		}
	}
	if len(r.PeakScheduleExposures) > 0 {
		b.WriteString("\n## Peak schedule exposure\n\n")
		for _, p := range r.PeakScheduleExposures {
			fmt.Fprintf(&b, "- %s: kind=%s peak=%d/%d (%s%%) exposed=%t\n",
				p.Provider, p.Rule.Kind, p.PeakCount, p.TotalTimestamps, value(p.PeakSharePct), p.Exposed)
		}
	}
	return b.String()
}
