// GET /api/v1/models: the one Models payload (catalog entries 3, 4, 5 and 9).
// The handler parses the query and serializes; every number comes from
// derive.Models over the shared evidence snapshot, the same call
// `tokenbadger models` makes, so a UI-only number cannot exist.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/report"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// registerModelRoutes wires the Models endpoint. It mirrors
// registerBriefRoutes: the handler rides the shared snapshot cache and starts
// no second evidence scan.
func registerModelRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/models", func(w http.ResponseWriter, r *http.Request) {
		serveModels(w, r, cache, tagsPath, generationsPath, subs)
	})
}

func serveModels(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
	q := r.URL.Query()
	// The API grammar names the project scope `repo`; this endpoint also
	// accepts the design's `project=` spelling and maps it onto the same
	// Scope field, so neither form is a second parser.
	if len(q["repo"]) == 0 && len(q["project"]) > 0 {
		q["repo"] = q["project"]
	}
	scope, err := uistate.ParseQuery(q)
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	grain, sense, code := modelsPageParams(q)
	if code != "" {
		writeCostError(w, code)
		return
	}
	res, at := cache.getWithTime()
	since, asOf, err := scopeWindow(scope, q, at)
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	card, err := pricing.ResolveCard(q.Get("card_version"))
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	models, resolved, code := buildModels(res, scope, since, asOf, grain, sense, &card, subs(),
		tagsPath, generationsPath)
	if code != "" {
		writeCostError(w, code)
		return
	}
	env := modelsEnvelope(models, res, scope, resolved, &card, grain, sense)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

// modelsPageParams validates the two page-local params. They are not
// uistate.Scope fields (PA-4): the canonical grammar never learns them.
func modelsPageParams(q url.Values) (grain, sense, code string) {
	grain = q.Get("grain")
	switch grain {
	case "", aggregate.SpeedGrainSDK, aggregate.SpeedGrainTokstats, aggregate.SpeedGrainLegacy,
		aggregate.SpeedGrainCore, aggregate.SpeedGrainUpstream, aggregate.SpeedGrainAll:
	default:
		return "", "", "invalid_grain"
	}
	sense = q.Get("sense")
	switch sense {
	case "", derive.WasteSenseShadow, derive.WasteSenseActual:
	default:
		return "", "", "invalid_sense"
	}
	return grain, sense, ""
}

// modelsResolved is the window both consumers actually filter on (the
// requested bounds intersected with the tag union) plus the evidence facts
// the envelope needs.
type modelsResolved struct {
	Since, AsOf        time.Time
	TagSince, TagUntil time.Time
	NewestGeneration   *time.Time
	SpeedGrain         string
	Warnings           []serve.Warning
	Partial            bool
}

// buildModels resolves the tag window, the generations log and the shipped
// readiness, then calls the one assembler. Both the endpoint and the CLI call
// it, so they cannot resolve a different population.
func buildModels(res local.Result, scope uistate.Scope, since, asOf time.Time, grain, sense string,
	card *pricing.Card, subs []pricing.Subscription, tagsPath, generationsPath string) (derive.ModelsPayload, modelsResolved, string) {
	var inputs derive.ModelsInputs
	resolved := modelsResolved{Since: since, AsOf: asOf, Warnings: []serve.Warning{}}

	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		// An unreadable store cannot resolve a requested tag: fail closed
		// there. Without a tag scope it is an omission with a reason, never a
		// silent empty tag set.
		if len(scope.Tags) > 0 {
			return derive.ModelsPayload{}, resolved, "tag_store_unreadable"
		}
		resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
		resolved.Partial = true
	} else {
		current := tags.Current(records)
		if len(scope.Tags) > 0 {
			from, to, unknown := tags.Window(current, scope.Tags, since, asOf)
			if len(unknown) > 0 {
				return derive.ModelsPayload{}, resolved, "unknown_tag"
			}
			resolved.Since, resolved.AsOf = from, to
			// The union's own bounds, so no bucketed pass mixes populations.
			resolved.TagSince, resolved.TagUntil, _ = tags.Window(current, scope.Tags, time.Time{}, time.Time{})
		}
		for _, rec := range current {
			inputs.Tags = append(inputs.Tags, derive.TagRef{
				Slug: rec.Slug, Label: rec.Label, Since: rec.Since,
				CreatedAt: rec.CreatedAt, Until: rec.Until,
			})
		}
		for _, tw := range tagWarnings {
			resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
		}
		resolved.Partial = len(tagWarnings) > 0
	}

	var gens []*provider.UpstreamGeneration
	if generationsPath != "" {
		// ReadGenerationsLog takes the durable directory, not the log file
		// the registration path names.
		gens = provider.ReadGenerationsLog(filepath.Dir(generationsPath))
	}
	if len(gens) > 0 {
		inputs.Upstream = true
		resolved.NewestGeneration = newestGeneration(gens)
		inputs.Generations = modelsGenerationDays(gens)
		inputs.Adherence = modelsAdherence(gens)
	}

	// The reproducing pair and the explain name the window this build priced
	// (custom once the tag union narrowed it), so the CLI and the endpoint
	// cannot spell a different URL for the same payload.
	reportScope := reportScopeOf(scope, resolved.Since, resolved.AsOf)
	inputs.Speed = aggregate.ModelSpeed(res, modelsSpeedFilter(scope, resolved, grain), grain)
	inputs.EndpointHealth = aggregate.EndpointHealth(res, modelsSpeedFilter(scope, resolved, grain), grain)
	// The assembler's payload does not repeat the speed envelope; the caller
	// keeps the grain the ledger cells were computed in for the envelope and
	// the text renderer.
	resolved.SpeedGrain = inputs.Speed.Grain
	inputs.Sense = sense
	inputs.Sources = modelsSources(reportScope, resolved, grain, sense, card.Version)
	// The readiness population is the window this build actually priced: a
	// tag union narrows it below the requested bounds, and reading the
	// requested ones would count observations no other number in the payload
	// includes (P2-5).
	inputs.Readiness = modelsShippedReadiness(modelsWindowedResult(res, resolved.Since, resolved.AsOf))

	f := derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}
	models := derive.Models(res, f, card, subs, inputs)
	attachModelsExplain(&models, card, reportScope, resolved, grain, sense)
	return models, resolved, ""
}

// modelsSpeedFilter maps the canonical scope onto aggregate.SpeedFilter.
// That filter names one model, provider and project; a dimension the scope
// narrows to several values is left unfiltered for the speed cells (the
// ledger's own rows still follow the full scope).
func modelsSpeedFilter(scope uistate.Scope, resolved modelsResolved, grain string) aggregate.SpeedFilter {
	return aggregate.SpeedFilter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Model: singleScopeValue(scope.Models), Provider: singleScopeValue(scope.Providers),
		Repo: singleScopeValue(scope.Projects), Grain: grain,
	}
}

func singleScopeValue(values []string) string {
	if len(values) == 1 {
		return values[0]
	}
	return ""
}

// modelsGenerationDays maps the generations log into derive's typed input,
// keeping the log's day precision and its token total (nil when the record
// carried none).
func modelsGenerationDays(gens []*provider.UpstreamGeneration) []derive.GenerationDay {
	out := make([]derive.GenerationDay, 0, len(gens))
	for _, g := range gens {
		if g == nil || g.Provider == "" {
			continue
		}
		day := derive.GenerationDay{Provider: g.Provider, Model: g.Model, Day: dayOf(g.CreatedAt)}
		if g.TotalTokens > 0 {
			tokens := g.TotalTokens
			day.Tokens = &tokens
		}
		out = append(out, day)
	}
	return out
}

// newestGeneration is the log's newest record, for the freshness strip.
func newestGeneration(gens []*provider.UpstreamGeneration) *time.Time {
	var newest time.Time
	for _, g := range gens {
		if g == nil || g.CreatedAt.IsZero() {
			continue
		}
		if g.CreatedAt.After(newest) {
			newest = g.CreatedAt
		}
	}
	if newest.IsZero() {
		return nil
	}
	return &newest
}

// modelsAdherence maps the shipped switching analysis' floor adherence into
// the provider panel's typed input. The shipped statistic is the log's own
// aggregate, rendered as StreamLake adherence by `openrouter timing` too.
func modelsAdherence(gens []*provider.UpstreamGeneration) []derive.ProviderAdherence {
	a := provider.AnalyzeSwitching(gens, provider.EraAll).Adherence
	return []derive.ProviderAdherence{{
		Provider:      "StreamLake",
		FloorRequests: int64(a.TotalFloorRequests),
		Adherent:      int64(a.StreamLakeCount),
		Rate:          a.AdherenceRate,
	}}
}

// modelsWindowedResult narrows a shared snapshot to the window the CLI's scan
// reads. The snapshot is scanned unscoped so every panel can window it at
// render time; readiness is the one input built from the raw result, so the
// endpoint must apply the scan's own bounds here or the slot describes a
// different population than the rest of the payload. local.Scan drops request
// observations and SDK/core evidence outside [Since, AsOf] while reading, so
// this mirrors the same bounds.
func modelsWindowedResult(res local.Result, since, asOf time.Time) local.Result {
	out := res
	out.Observations = make([]local.Observation, 0, len(res.Observations))
	for _, x := range res.Observations {
		if !since.IsZero() && x.Time.Before(since) || !asOf.IsZero() && x.Time.After(asOf) {
			continue
		}
		out.Observations = append(out.Observations, x)
	}
	out.SDKObservations = make([]local.SDKObservation, 0, len(res.SDKObservations))
	for _, x := range res.SDKObservations {
		if !since.IsZero() && x.Time.Before(since) || !asOf.IsZero() && x.Time.After(asOf) {
			continue
		}
		out.SDKObservations = append(out.SDKObservations, x)
	}
	out.CoreEvidence = modelsWindowedCore(res.CoreEvidence, since, asOf)
	return out
}

// modelsWindowedCore applies the same [Since, AsOf] bound scanCore applies to
// the transport evidence it reads.
func modelsWindowedCore(in local.CoreEvidence, since, asOf time.Time) local.CoreEvidence {
	out := in
	out.Attempts = modelsWindowedCoreRecords(in.Attempts, since, asOf)
	out.Gaps = modelsWindowedCoreRecords(in.Gaps, since, asOf)
	return out
}

func modelsWindowedCoreRecords(records []local.CoreRecord, since, asOf time.Time) []local.CoreRecord {
	out := make([]local.CoreRecord, 0, len(records))
	for _, x := range records {
		t, _ := x["time"].(time.Time)
		if !since.IsZero() && t.Before(since) || !asOf.IsZero() && t.After(asOf) {
			continue
		}
		out = append(out, x)
	}
	return out
}

// modelsShippedReadiness maps report.CaptureReadiness into the slot's typed
// input. It copies counts and gaps and derives none. report.Readiness carries
// no per-family RequestedMatch, so Cohorts stays empty: the slot then names
// unmatched_cohorts rather than assuming settings matched.
func modelsShippedReadiness(res local.Result) derive.ShippedReadiness {
	r := report.CaptureReadiness(res)
	out := derive.ShippedReadiness{Gaps: []derive.ReadinessGap{}, Upstream: "provider_analytics_not_supplied"}
	for _, route := range r.Routes {
		c := route.Fields["requested_thinking"]
		out.Thinking.Known += c.Known
		out.Thinking.Unknown += c.Unknown
		out.Thinking.Conflict += c.Conflict
		if route.Denominator > out.Denominator {
			out.Denominator = route.Denominator
		}
		if route.Fields["upstream_attribution"].Known > 0 {
			out.Upstream = "known"
		}
		for _, g := range route.Gaps {
			out.Gaps = append(out.Gaps, derive.ReadinessGap{
				Field: g.Field, Affected: g.Affected, Denominator: g.Denominator, Action: g.Action,
			})
		}
	}
	return out
}

// modelsSources is the per-panel CLI/endpoint pair. One payload serves every
// panel, so every panel names the same reproducing pair; the envelope's
// agent_link is built from the same strings.
func modelsSources(scope uistate.Scope, resolved modelsResolved, grain, sense, cardVersion string) map[string]derive.PanelSource {
	pair := derive.PanelSource{
		CLI:      modelsCLI(scope, resolved.Since, resolved.AsOf, grain, sense, cardVersion),
		Endpoint: modelsEndpoint(scope, resolved.Since, resolved.AsOf, grain, sense, cardVersion),
	}
	out := map[string]derive.PanelSource{}
	for _, panel := range []string{"mix", "ledger", "waste", "providers"} {
		out[panel] = pair
	}
	return out
}

// modelsEnvelope is the one envelope both consumers emit, so no field can
// drift between them.
func modelsEnvelope(m derive.ModelsPayload, res local.Result, scope uistate.Scope, resolved modelsResolved,
	card *pricing.Card, grain, sense string) serve.Envelope {
	reportScope := reportScopeOf(scope, resolved.Since, resolved.AsOf)
	warnings := make([]serve.Warning, 0, len(res.Warnings)+len(resolved.Warnings))
	warnings = append(warnings, res.Warnings...)
	warnings = append(warnings, resolved.Warnings...)
	return serve.Build(m, serve.Params{
		Coverage: res.Coverage, Warnings: warnings,
		Stale: derive.Freshness(resolved.AsOf, []derive.Source{{
			Name: "openrouter_generations", Newest: resolved.NewestGeneration, Bound: derive.BoundGenerations,
		}}),
		Matched: m.MatchedRows(), Limited: res.Limited || res.GapLimited,
		// local.Result records the local-unit caps but not the SDK-evidence
		// cap, so the envelope reports the cap it can prove and leaves the
		// SDK flag false rather than claiming a cap that did not bite.
		SDKLimited: false,
		Partial:    resolved.Partial,
		// The envelope names the one timing grain the ledger's speed cells
		// were computed in (the plan's `Grain = payload.Speed.Grain`), never
		// the transcript rollup's grain and never a pooled "all".
		AsOf: resolved.AsOf, Scope: reportScope, Grain: resolved.SpeedGrain,
		N: len(m.Ledger), NUnit: "models",
		RateCardVersion: card.Version, SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      modelsCLI(reportScope, resolved.Since, resolved.AsOf, grain, sense, card.Version),
			Endpoint: modelsEndpoint(reportScope, resolved.Since, resolved.AsOf, grain, sense, card.Version),
		},
	})
}

// attachModelsExplain fills the window total's explain block from the total's
// own priced components and a URL that reproduces it. Both the handler and
// runModels call it, so hover/click cannot differ between the consumers.
func attachModelsExplain(m *derive.ModelsPayload, card *pricing.Card, scope uistate.Scope, resolved modelsResolved, grain, sense string) {
	cost := m.Priced()
	e := pricing.ExplainCost(cost, card, nil, modelsEndpoint(scope, resolved.Since, resolved.AsOf, grain, sense, card.Version))
	if m.WindowCost.Blended == nil {
		for _, reason := range cost.Unknown {
			e.NullReasons["blended"] = reason
			break
		}
	}
	m.AttachExplain(e)
}

// modelsQuery is the scope in this endpoint's spelling: the canonical API
// grammar with the project list named `project`. The handler accepts both.
func modelsQuery(scope uistate.Scope) url.Values {
	v := uistate.EncodeQuery(scope)
	if repos, ok := v["repo"]; ok {
		delete(v, "repo")
		v["project"] = repos
	}
	return v
}

// modelsEndpoint reproduces the payload as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func modelsEndpoint(scope uistate.Scope, since, asOf time.Time, grain, sense, cardVersion string) string {
	v := modelsQuery(scope)
	if !since.IsZero() {
		v.Set("since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	}
	if grain != "" {
		v.Set("grain", grain)
	}
	if sense != "" {
		v.Set("sense", sense)
	}
	if cardVersion != "" {
		v.Set("card_version", cardVersion)
	}
	return "/api/v1/models?" + v.Encode()
}

// modelsCLI is the command that reproduces the view. Every flag it names is
// defined by `models` in the same commit that emits it.
func modelsCLI(scope uistate.Scope, since, asOf time.Time, grain, sense, cardVersion string) string {
	parts := []string{"tokenbadger", "models", "--format", "json",
		"--since", since.UTC().Format(time.RFC3339), "--as-of", asOf.UTC().Format(time.RFC3339)}
	if len(scope.Projects) > 0 {
		parts = append(parts, "--project", strings.Join(scope.Projects, ","))
	}
	if len(scope.Tags) > 0 {
		parts = append(parts, "--tag", strings.Join(scope.Tags, ","))
	}
	if len(scope.Models) > 0 {
		parts = append(parts, "--model", strings.Join(scope.Models, ","))
	}
	if len(scope.Providers) > 0 {
		parts = append(parts, "--provider", strings.Join(scope.Providers, ","))
	}
	if grain != "" {
		parts = append(parts, "--grain", grain)
	}
	if sense != "" {
		parts = append(parts, "--sense", sense)
	}
	if cardVersion != "" {
		parts = append(parts, "--card-version", cardVersion)
	}
	return strings.Join(parts, " ")
}
