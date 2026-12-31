package derive

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

type Field struct {
	Value       *int64 `json:"value"`
	Units       int    `json:"units"`
	Unavailable int    `json:"unavailable"`
}

// FloatField is a Field whose unit can be fractional. Copilot premium requests
// are reported as floats (e.g. 719.99), so rounding or truncating them would
// misstate the subscription's billing count.
type FloatField struct {
	Value       *float64 `json:"value"`
	Units       int      `json:"units"`
	Unavailable int      `json:"unavailable"`
}

type Summary struct {
	ConflictedViews int        `json:"conflicted_views"`
	Provider        string     `json:"provider"`
	Grain           string     `json:"grain"`
	Agent           string     `json:"agent"`
	Repo            string     `json:"repo"`
	Day             string     `json:"day"`
	Model           string     `json:"model"`
	Kind            string     `json:"kind,omitempty"`
	Units           int        `json:"units"`
	Input           Field      `json:"input"`
	Output          Field      `json:"output"`
	CacheRead       Field      `json:"cache_read"`
	CacheWrite      Field      `json:"cache_write"`
	Reasoning       Field      `json:"reasoning"`
	Total           Field      `json:"total"`
	Premium         FloatField `json:"premium_requests"`
	ActualUSD       *string    `json:"actual_usd"`
}

type Scope struct {
	Homes     []string `json:"homes"`
	Defaults  bool     `json:"defaults"`
	Providers bool     `json:"providers"`
}

type Local struct {
	local.CoreEvidence
	SDKRequestSummaries []SDKRequestSummary    `json:"sdk_request_summaries"`
	SDKObservations     []local.SDKObservation `json:"sdk_observations"`
	Evidence            local.EvidenceCoverage `json:"evidence_coverage"`
	Collection          local.Collection       `json:"collection"`
	WorkflowAgents      []local.WorkflowAgent  `json:"workflow_agents"`
	Summaries           []Summary              `json:"summaries"`
	Coverage            []local.Coverage       `json:"coverage"`
	Duplicates          int                    `json:"duplicates"`
	Conflicts           int                    `json:"conflicts"`
	// Cost is the canonical priced rollup, present only when the caller asks
	// for it (report --show-cost). It is computed by PriceRollup over
	// the same observations the report scanned, so the CLI and
	// /api/v1/costs/price cannot disagree. Nil means "not requested", never
	// $0.
	Cost                     *pricing.Cost `json:"cost,omitempty"`
	RateCardVersion          string        `json:"rate_card_version,omitempty"`
	SubscriptionModelVersion string        `json:"subscription_model_version,omitempty"`
}

type Finding struct {
	Day          string                `json:"day"`
	Status       string                `json:"status"`
	Matched      int                   `json:"matched"`
	Unmatched    int                   `json:"unmatched"`
	BilledUSD    *string               `json:"billed_usd"`
	Provider     string                `json:"provider,omitempty"`
	Model        string                `json:"model,omitempty"`
	ReasonClass  reconcile.ReasonClass `json:"reason_class,omitempty"`
	TokenDrift   *int64                `json:"token_drift,omitempty"`
	CostDriftUSD *float64              `json:"cost_drift_usd,omitempty"`
	DriftRatio   *float64              `json:"drift_ratio,omitempty"`
}

type Report struct {
	// AsOf is the build instant the payload describes. It is what acceptance
	// check 3 compares against the endpoint's envelope: two payloads are only
	// comparable when they name the same snapshot.
	AsOf           string           `json:"as_of"`
	Readiness      Readiness        `json:"comparison_readiness"`
	SchemaVersion  int              `json:"schema_version"`
	GeneratedAt    string           `json:"generated_at"`
	Scope          Scope            `json:"scope"`
	Sources        []ReportSource   `json:"sources"`
	Local          Local            `json:"local"`
	Providers      *provider.Result `json:"providers"`
	Reconciliation []Finding        `json:"reconciliation"`
	Warnings       []local.Warning  `json:"warnings"`
}

type ReportSource struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Files    int    `json:"files"`
	Read     int    `json:"read"`
	Rejected int    `json:"rejected"`
	Units    int    `json:"units"`
}

func accumulate(f *Field, v *int64) {
	if v == nil {
		f.Unavailable++
		return
	}
	if f.Value == nil {
		f.Value = new(int64)
	}
	*f.Value += *v
	f.Units++
}

func accumulateFloat(f *FloatField, v *float64) {
	if v == nil {
		f.Unavailable++
		return
	}
	if f.Value == nil {
		f.Value = new(float64)
	}
	*f.Value += *v
	f.Units++
}

type generationKey struct{ day, id, session, model string }

func billedModelAlias(model string) string {
	// The account's versioned permaslug and pi's unversioned model were
	// confirmed on matching generation and session IDs. No general suffix
	// stripping: unknown versions must remain unmatched.
	if model == "deepseek/deepseek-v4.1-flash-20260910" {
		return "deepseek/deepseek-v4.1-flash"
	}
	return model
}

// generationMatchCounts returns matched and unmatched generations by UTC day.
// A local observation can establish a match only for the same day, response,
// session and model; other agents' similarly shaped IDs are not evidence.
func generationMatchCounts(observations []local.Observation, generations []provider.Generation) map[string][2]int {
	ids := make(map[generationKey]struct{}, len(observations))
	for _, o := range observations {
		if o.Disposition == "ambiguous_identity" || o.Agent != "pi" || o.Provider != "openrouter" || o.ID == "" || o.Session == "" || o.Model == "" {
			continue
		}
		ids[generationKey{o.Time.UTC().Format("2006-01-02"), local.ProtectedIdentity(o.ID), local.ProtectedIdentity(o.Session), o.Model}] = struct{}{}
	}
	counts := make(map[string][2]int)
	for _, g := range generations {
		c := counts[g.Date]
		if _, found := ids[generationKey{g.Date, local.ProtectedIdentity(g.ID), local.ProtectedIdentity(g.Session), billedModelAlias(g.Model)}]; found && g.ID != "" && g.Session != "" && g.Model != "" {
			c[0]++
		} else {
			c[1]++
		}
		counts[g.Date] = c
	}
	return counts
}

func BuildReport(ctx context.Context, homes []local.Home, defaults, providers bool, asOf time.Time, reader provider.Reader) (Report, int) {
	return BuildReportWithOptions(ctx, local.Options{Homes: homes, NoDefaults: !defaults, AsOf: asOf}, providers, asOf, reader)
}

func BuildReportWithOptions(ctx context.Context, opts local.Options, providers bool, asOf time.Time, reader provider.Reader) (Report, int) {
	return BuildPriced(ctx, opts, providers, asOf, reader, CostOptions{})
}

// CostOptions is the priced-rollup request a caller attaches to a report.
// Filter carries the dimension scope (the report's token totals stay
// unfiltered; only the cost block is scoped), and Subscriptions is the
// configured capacity, never a code default.
type CostOptions struct {
	Enabled       bool
	Filter        Filter
	CardVersion   string
	Subscriptions []pricing.Subscription
}

// BuildPriced scans and prices in one pass, so report --show-cost and the
// web endpoint read the same observations.
func BuildPriced(ctx context.Context, opts local.Options, providers bool, asOf time.Time, reader provider.Reader, cost CostOptions) (Report, int) {
	return buildReport(ctx, local.Scan(opts), opts, providers, asOf, reader, cost)
}

// BuildPricedFromResult is the testable seam: it prices an already-scanned
// result, which is what the HTTP parity test feeds both sides.
func BuildPricedFromResult(ctx context.Context, lr local.Result, defaults bool, providers bool, asOf time.Time, reader provider.Reader, cost CostOptions) (Report, int) {
	return buildReport(ctx, lr, local.Options{NoDefaults: !defaults}, providers, asOf, reader, cost)
}

func buildReport(ctx context.Context, lr local.Result, opts local.Options, providers bool, asOf time.Time, reader provider.Reader, cost CostOptions) (Report, int) {
	homes, defaults := opts.Homes, !opts.NoDefaults
	r := Report{AsOf: asOf.UTC().Format(time.RFC3339), Readiness: CaptureReadiness(lr), SchemaVersion: 3, GeneratedAt: asOf.UTC().Format(time.RFC3339), Scope: Scope{Homes: []string{}, Defaults: defaults, Providers: providers}, Sources: []ReportSource{}, Local: Local{CoreEvidence: lr.CoreEvidence, SDKRequestSummaries: SummarizeSDK(lr.SDKObservations), SDKObservations: lr.SDKObservations, Evidence: lr.Evidence, Collection: lr.Collection, WorkflowAgents: lr.WorkflowAgents, Summaries: []Summary{}, Coverage: lr.Coverage, Duplicates: lr.Duplicates, Conflicts: lr.Conflicts}, Reconciliation: []Finding{}, Warnings: lr.Warnings}
	if cost.Enabled {
		card, err := pricing.ResolveOptionalCard(cost.CardVersion)
		if err != nil {
			return r, 1
		}
		roll := PriceRollup(lr, cost.Filter, card, cost.Subscriptions)
		r.Local.Cost = &roll.Totals.Cost
		r.Local.RateCardVersion = roll.CardVersion
		r.Local.SubscriptionModelVersion = roll.SubscriptionModelVersion
	}
	for _, h := range homes {
		r.Scope.Homes = append(r.Scope.Homes, h.Label)
	}
	sort.Strings(r.Scope.Homes)
	r.Local.Summaries = Summarize(lr.Observations)
	sources := map[string]*ReportSource{}
	for _, c := range lr.Coverage {
		s := sources[c.Agent]
		if s == nil {
			s = &ReportSource{Name: c.Agent, Status: "available"}
			sources[c.Agent] = s
		}
		s.Files += c.Files
		s.Read += c.Read
		s.Rejected += c.Rejected
		s.Units += c.Units
	}
	partial := false
	for _, w := range r.Warnings {
		if w.Code != "missing_default_root" {
			partial = true
		}
	}
	for _, w := range r.Warnings {
		if w.Code != "missing_default_root" {
			for _, s := range sources {
				if strings.HasSuffix(w.Source, "/"+s.Name) {
					s.Status = "partial"
				}
			}
		}
	}
	if providers {
		p := reader.Fetch(ctx, asOf)
		r.Providers = &p
		for _, w := range p.Warnings {
			r.Warnings = append(r.Warnings, local.Warning(w))
		}
		if len(p.Warnings) > 0 || p.Kilo.Status != "available" || p.OpenRouter.Status != "available" || p.DeepSeek.Status != "available" {
			partial = true
		}
		matches := generationMatchCounts(lr.Observations, p.Generations)
		completeDays := make(map[string]bool, len(p.OpenRouter.Days))
		for _, d := range p.OpenRouter.Days {
			counts := matches[d.Date]
			f := Finding{Day: d.Date, Status: d.Status, BilledUSD: &d.BilledUSD, Matched: counts[0], Unmatched: counts[1]}
			if d.Status != "complete" {
				f.BilledUSD = nil
				partial = true
			} else {
				completeDays[d.Date] = true
			}
			r.Reconciliation = append(r.Reconciliation, f)
		}
		recRes := reconcileProviders(lr.Observations, p, completeDays, cost)
		for _, rf := range recRes.Findings {
			if rf.ReasonClass == reconcile.ReasonProviderUnreachable {
				partial = true
			}
			r.Reconciliation = append(r.Reconciliation, Finding{
				Day:          rf.Day,
				Status:       string(rf.ReasonClass),
				Provider:     rf.Provider,
				Model:        rf.Model,
				ReasonClass:  rf.ReasonClass,
				TokenDrift:   rf.TokenDrift,
				CostDriftUSD: rf.CostDriftUSD,
				DriftRatio:   rf.DriftRatio,
			})
		}
	}
	names := make([]string, 0, len(sources))
	for k := range sources {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		r.Sources = append(r.Sources, *sources[k])
	}
	sort.Slice(r.Warnings, func(i, j int) bool {
		a, b := r.Warnings[i], r.Warnings[j]
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		return a.Source < b.Source
	})
	if len(homes) > 0 || defaults || providers {
		readable := lr.MatchedAttempts+lr.MatchedGaps > 0
		for _, s := range r.Sources {
			if s.Read > 0 {
				readable = true
			}
		}
		if !readable && (!providers || pUnavailable(r.Providers)) {
			partial = true
			r.Warnings = append(r.Warnings, local.Warning{Code: "empty_scope", Source: "local", Count: 1})
			sort.Slice(r.Warnings, func(i, j int) bool {
				a, b := r.Warnings[i], r.Warnings[j]
				if a.Code != b.Code {
					return a.Code < b.Code
				}
				return a.Source < b.Source
			})
		}
	}
	if partial {
		return r, 2
	}
	return r, 0
}

func pUnavailable(p *provider.Result) bool {
	return p == nil || p.Kilo.Status != "available" && p.OpenRouter.Status != "available" && p.DeepSeek.Status != "available"
}

func RenderReport(w io.Writer, r Report, format string) error {
	if format == "json" {
		e := json.NewEncoder(w)
		e.SetIndent("", "  ")
		return e.Encode(r)
	}
	if format != "text" {
		return fmt.Errorf("invalid format")
	}
	if _, err := io.WriteString(w, RenderReadiness(r.Readiness)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Usage report %s\n", r.GeneratedAt); err != nil {
		return err
	}
	for _, s := range r.Sources {
		if _, err := fmt.Fprintf(w, "%s: %s, %d/%d files, %d units, %d rejected\n", s.Name, s.Status, s.Read, s.Files, s.Units, s.Rejected); err != nil {
			return err
		}
	}
	for _, s := range r.Local.Summaries {
		val := "unavailable"
		if s.Total.Value != nil {
			val = fmt.Sprint(*s.Total.Value)
		}
		actual := "actual USD unavailable"
		if s.ActualUSD != nil {
			actual = "actual USD $" + *s.ActualUSD
		}
		if _, err := fmt.Fprintf(w, "%s %s %s %s: %d accounting units, %d excluded conflict views, tokens %s (%d unavailable), %s\n", s.Day, s.Repo, s.Agent, s.Model, s.Units, s.ConflictedViews, val, s.Total.Unavailable, actual); err != nil {
			return err
		}
	}
	if r.Local.Cost != nil {
		actualStr := "unavailable"
		if r.Local.Cost.Actual != nil {
			actualStr = fmt.Sprintf("$%.4f", *r.Local.Cost.Actual)
		} else if r.Local.Cost.ActualNull != "" {
			actualStr = "unavailable (" + r.Local.Cost.ActualNull + ")"
		}
		blendedStr := "unavailable"
		if r.Local.Cost.Blended != nil {
			blendedStr = fmt.Sprintf("$%.4f", *r.Local.Cost.Blended)
		}
		if _, err := fmt.Fprintf(w, "Local cost: actual=%s blended=%s\n", actualStr, blendedStr); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "Core transport: %d terminal attempts, %d coverage gaps (nonadditive; completeness unattested; exact SDK join unavailable).\n", r.Local.MatchedAttempts, r.Local.MatchedGaps); err != nil {
		return err
	}
	if len(r.Local.WorkflowAgents) > 0 {
		included, uncertain := 0, 0
		var output int64
		unavailable := 0
		for _, a := range r.Local.WorkflowAgents {
			if a.Disposition != "included" {
				uncertain++
				continue
			}
			included++
			if a.Tokens.Output.Value == nil {
				unavailable++
			} else {
				output += *a.Tokens.Output.Value
			}
		}
		if _, err := fmt.Fprintf(w, "Workflow cumulative agents: %d included, %d nonadditive/unavailable; observed included output %d (%d unavailable); request timing unavailable\n", included, uncertain, output, unavailable); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "SDK evidence: %d invocations/messages (%d paired, %d open, %d close-only, %d conflicts); %d/%d workflow containers recorded; replays %d (not requests).\nTransport: %s\n", r.Local.Evidence.Matched, r.Local.Evidence.Paired, r.Local.Evidence.Open, r.Local.Evidence.CloseOnly, r.Local.Evidence.Conflicts, r.Local.Evidence.RecordedWorkflows, r.Local.Evidence.Workflows, r.Local.Evidence.Replays, r.Local.Evidence.Transport); err != nil {
		return err
	}
	if r.Providers != nil {
		for _, a := range []struct {
			name    string
			account provider.Account
		}{{"kilo", r.Providers.Kilo}, {"openrouter", r.Providers.OpenRouter}, {"deepseek", r.Providers.DeepSeek}} {
			if _, err := fmt.Fprintf(w, "%s: %s\n", a.name, a.account.Status); err != nil {
				return err
			}
			for _, d := range a.account.Days {
				if _, err := fmt.Fprintf(w, "  %s: billed USD %s (%s)\n", d.Date, d.BilledUSD, d.Status); err != nil {
					return err
				}
			}
		}
	}
	for _, warn := range r.Warnings {
		if _, err := fmt.Fprintf(w, "warning %s %s: %d\n", warn.Source, warn.Code, warn.Count); err != nil {
			return err
		}
	}
	return nil
}

// Summarize groups request and model-segment accounting without combining workflow totals.
func Summarize(observations []local.Observation) []Summary {
	summaries := []Summary{}
	type actualAgg struct {
		sum     float64
		count   int
		missing int
	}
	grouped := map[string]*Summary{}
	actuals := map[string]*actualAgg{}
	for _, o := range observations {
		day := o.Time.UTC().Format("2006-01-02")
		grain := "request"
		if o.Grain != "" {
			grain = o.Grain
		}
		if o.Agent == "copilot" {
			grain = "model_segment"
		}
		key := o.Provider + "\x00" + grain + "\x00" + o.Agent + "\x00" + o.Repo + "\x00" + day + "\x00" + o.Model + "\x00" + o.Kind
		s := grouped[key]
		if s == nil {
			s = &Summary{Provider: o.Provider, Grain: grain, Agent: o.Agent, Repo: o.Repo, Day: day, Model: o.Model, Kind: o.Kind}
			grouped[key] = s
			actuals[key] = &actualAgg{}
		}
		if o.Disposition == "ambiguous_identity" {
			s.ConflictedViews++
			for _, f := range []*Field{&s.Input, &s.Output, &s.CacheRead, &s.CacheWrite, &s.Reasoning, &s.Total} {
				accumulate(f, nil)
			}
			accumulateFloat(&s.Premium, nil)
			continue
		}
		s.Units++
		accumulate(&s.Input, o.Tokens.Input.Value)
		accumulate(&s.Output, o.Tokens.Output.Value)
		accumulate(&s.CacheRead, o.Tokens.CacheRead.Value)
		accumulate(&s.CacheWrite, o.Tokens.CacheWrite.Value)
		accumulate(&s.Reasoning, o.Tokens.Reasoning.Value)
		accumulate(&s.Total, o.Tokens.Total.Value)
		accumulateFloat(&s.Premium, o.Premium)
		if usd := reportedUSD(o.ActualUSD); usd != nil {
			actuals[key].sum += *usd
			actuals[key].count++
		} else {
			actuals[key].missing++
		}
	}
	keys := make([]string, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		s := *grouped[k]
		if a := actuals[k]; a.count > 0 && a.missing == 0 {
			formatted := strconv.FormatFloat(a.sum, 'f', -1, 64)
			s.ActualUSD = &formatted
		}
		summaries = append(summaries, s)
	}

	return summaries
}

// SDKRequestSummary is independent nonadditive evidence, not a ledger addition.
type SDKRequestSummary struct {
	Summary
	Role        string `json:"accounting_role"`
	Disposition string `json:"disposition"`
}

func SummarizeSDK(rows []local.SDKObservation) []SDKRequestSummary {
	observations := []local.Observation{}
	for _, x := range rows {
		d := "included"
		if x.Disposition == "excluded_conflict" {
			d = "ambiguous_identity"
		}
		observations = append(observations, local.Observation{Agent: "pi", Grain: x.Grain, Repo: x.Repo, Provider: x.Provider, Model: x.Model, Time: x.Time, Tokens: x.Tokens, Disposition: d})
	}
	out := []SDKRequestSummary{}
	for _, s := range Summarize(observations) {
		out = append(out, SDKRequestSummary{s, "request_evidence", "nonadditive_cross_check"})
	}
	return out
}

func reconcileProviders(observations []local.Observation, p provider.Result, completeDays map[string]bool, cost CostOptions) reconcile.Result {
	card, cardErr := pricing.ResolveOptionalCard(cost.CardVersion)

	// Pick a single grain when observations span multiple grains so
	// reconcileProviders never pools mixed-grain counts or dollars.
	grainCounts := map[string]int{}
	for _, o := range observations {
		if o.Disposition == "ambiguous_identity" || strings.TrimSpace(o.Provider) == "" {
			continue
		}
		if o.Grain != "" {
			grainCounts[o.Grain]++
		}
	}
	pickedGrain := ""
	if len(grainCounts) > 1 {
		pops := make([]GrainPopulation, 0, len(grainCounts))
		for g, n := range grainCounts {
			pops = append(pops, GrainPopulation{Grain: g, N: n})
		}
		pickedGrain, _ = PickGrain(pops)
	}

	observed := make([]reconcile.ObservedBucket, 0, len(observations))
	observedProviders := make(map[string]bool)
	for _, o := range observations {
		if o.Disposition == "ambiguous_identity" {
			continue
		}
		if pickedGrain != "" && o.Grain != pickedGrain {
			continue
		}
		prov := strings.ToLower(strings.TrimSpace(o.Provider))
		if prov == "" {
			continue
		}
		observedProviders[prov] = true
		var shadowCost *float64
		if cardErr == nil {
			c := pricing.Price(MixOf(o), card, cost.Subscriptions)
			if c.Actual != nil {
				v := *c.Actual
				shadowCost = &v
			} else if c.Shadow != nil {
				v := *c.Shadow
				shadowCost = &v
			}
		}
		observed = append(observed, reconcile.ObservedBucket{
			Provider:      prov,
			Day:           o.Time.UTC().Format("2006-01-02"),
			Model:         o.Model,
			Tokens:        o.Tokens.Total.Value,
			ShadowCostUSD: shadowCost,
		})
	}

	billed := make([]reconcile.BilledBucket, 0, len(p.Generations))
	for _, g := range p.Generations {
		if !completeDays[g.Date] {
			continue
		}
		tok := g.Prompt + g.Completion
		var costPtr *float64
		if v, err := strconv.ParseFloat(g.BilledUSD, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			costPtr = &v
		}
		billed = append(billed, reconcile.BilledBucket{
			Provider: "openrouter",
			Day:      g.Date,
			Model:    billedModelAlias(g.Model),
			Tokens:   &tok,
			CostUSD:  costPtr,
		})
	}

	var statuses []reconcile.ProviderStatus
	if p.OpenRouter.Status != "available" {
		detail := warningDetail(p.Warnings, "openrouter/")
		if detail == "" {
			detail = p.OpenRouter.Status
		}
		statuses = append(statuses, reconcile.ProviderStatus{
			Provider: "openrouter",
			Status:   reconcile.ProviderUnreachable,
			Detail:   detail,
		})
	}
	if hasTransportWarning(p.Warnings, "kilo/") {
		statuses = append(statuses, reconcile.ProviderStatus{
			Provider: "kilo",
			Status:   reconcile.ProviderUnreachable,
			Detail:   warningDetail(p.Warnings, "kilo/"),
		})
	} else if observedProviders["kilo"] {
		statuses = append(statuses, reconcile.ProviderStatus{
			Provider: "kilo",
			Status:   reconcile.ProviderNoAPI,
			Detail:   "provider exposes no usage API",
		})
	}
	for _, noAPIProv := range []string{"zai", "cerebras"} {
		if observedProviders[noAPIProv] {
			statuses = append(statuses, reconcile.ProviderStatus{
				Provider: noAPIProv,
				Status:   reconcile.ProviderNoAPI,
				Detail:   "provider exposes no usage API",
			})
		}
	}
	if p.DeepSeek.Status != "available" && (observedProviders["deepseek"] || hasTransportWarning(p.Warnings, "deepseek/")) {
		detail := warningDetail(p.Warnings, "deepseek/")
		if detail == "" {
			detail = p.DeepSeek.Status
		}
		statuses = append(statuses, reconcile.ProviderStatus{
			Provider: "deepseek",
			Status:   reconcile.ProviderUnreachable,
			Detail:   detail,
		})
	}

	return reconcile.Reconcile(observed, billed, statuses, reconcile.Options{})
}

func hasTransportWarning(warnings []provider.Warning, prefix string) bool {
	for _, w := range warnings {
		if !strings.HasPrefix(w.Source, prefix) {
			continue
		}
		switch w.Code {
		case "request_failed", "http_error", "invalid_json", "invalid_response", "invalid_endpoint":
			return true
		}
	}
	return false
}

func warningDetail(warnings []provider.Warning, prefix string) string {
	var parts []string
	for _, w := range warnings {
		if strings.HasPrefix(w.Source, prefix) {
			parts = append(parts, w.Source+": "+w.Code)
		}
	}
	return strings.Join(parts, "; ")
}
