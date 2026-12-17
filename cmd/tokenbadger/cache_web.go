// GET /api/v1/cache: the one Cache payload (catalog entries 6, 7 and 8).
// The handler parses the query and serializes; every number comes from
// derive.Cache over the shared evidence snapshot, the same call
// `tokenbadger cache` makes, so a UI-only number cannot exist.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// registerCacheRoutes wires the Cache endpoint. It mirrors registerModelRoutes:
// the handler rides the shared snapshot cache and starts no second evidence
// scan.
func registerCacheRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/cache", func(w http.ResponseWriter, r *http.Request) {
		serveCache(w, r, cache, tagsPath, generationsPath, subs)
	})
}

func serveCache(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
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
	res, at := cache.getWithTime()
	since, asOf, err := derive.ScopeWindow(scope, q, at)
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	card, err := pricing.ResolveOptionalCard(q.Get("card_version"))
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	payload, resolved, code := buildCache(res, scope, since, asOf, card, subs(), tagsPath, generationsPath)
	if code != "" {
		writeCostError(w, code)
		return
	}
	env := cacheEnvelope(payload, res, scope, resolved, card)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

// cacheResolved is the window both consumers actually filter on (the
// requested bounds intersected with the tag union) plus the evidence facts
// the envelope needs.
type cacheResolved struct {
	Since, AsOf        time.Time
	TagSince, TagUntil time.Time
	NewestGeneration   *time.Time
	Warnings           []serve.Warning
	Partial            bool
}

// buildCache resolves the tag window, the generations log and the per-tag
// flapping inputs, then calls the one assembler. Both the endpoint and the
// CLI call it, so they cannot resolve a different population.
func buildCache(res local.Result, scope uistate.Scope, since, asOf time.Time,
	card *pricing.Card, subs []pricing.Subscription, tagsPath, generationsPath string) (derive.CachePayload, cacheResolved, string) {
	var inputs derive.CacheInputs
	resolved := cacheResolved{Since: since, AsOf: asOf, Warnings: []serve.Warning{}}

	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		// An unreadable store cannot resolve a requested tag: fail closed
		// there. Without a tag scope it is an omission with a reason, never a
		// silent empty tag set.
		if len(scope.Tags) > 0 {
			return derive.CachePayload{}, resolved, "tag_store_unreadable"
		}
		resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
		resolved.Partial = true
	} else {
		current := tags.Current(records)
		if len(scope.Tags) > 0 {
			from, to, unknown := tags.Window(current, scope.Tags, since, asOf)
			if len(unknown) > 0 {
				return derive.CachePayload{}, resolved, "unknown_tag"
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
	inputs.TagSlugs = scope.Tags

	var gens []*provider.UpstreamGeneration
	if generationsPath != "" {
		// ReadGenerationsLog takes the durable directory, not the log file
		// the registration path names.
		gens = provider.ReadGenerationsLog(filepath.Dir(generationsPath))
	}
	if len(gens) > 0 {
		inputs.Upstream = true
		resolved.NewestGeneration = newestGeneration(gens)
		// The flapping payload names the log's newest day, so a stale log
		// reads as stale in the list as well as in the freshness strip.
		inputs.GenerationsNewest = resolved.NewestGeneration
		inputs.Generations = modelsGenerationDays(gens)
	}

	f := derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}

	// Flapping reads the generations log windowed to the same bounds and
	// maps provider's own switching statistics (PA-1); derive never imports
	// provider.
	windowed := cacheWindowGenerations(gens, resolved.Since, resolved.AsOf, resolved.TagSince, resolved.TagUntil)
	inputs.Flapping = cacheFlappingStats(provider.AnalyzeSwitching(windowed, provider.EraAll))
	if len(scope.Tags) > 1 {
		inputs.FlappingByTag = map[string]derive.FlappingStats{}
		for _, slug := range scope.Tags {
			tagSince, tagUntil := resolved.Since, resolved.AsOf
			for _, tag := range inputs.Tags {
				if tag.Slug != slug {
					continue
				}
				if tag.Since.After(tagSince) {
					tagSince = tag.Since
				}
				if tag.Until != nil && (tagUntil.IsZero() || tag.Until.Before(tagUntil)) {
					tagUntil = *tag.Until
				}
				break
			}
			inputs.FlappingByTag[slug] = cacheFlappingStats(
				provider.AnalyzeSwitching(cacheWindowGenerations(gens, tagSince, tagUntil, time.Time{}, time.Time{}), provider.EraAll))
		}
	}

	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	inputs.Sources = cacheSources(reportScope, resolved, pricing.CardVersion(card))

	return derive.Cache(res, f, card, subs, inputs), resolved, ""
}

// cacheWindowGenerations filters the log to the window (and the tag union)
// before provider's analysis, so the lead metric counts the same population
// every other panel does.
func cacheWindowGenerations(gens []*provider.UpstreamGeneration, since, asOf, tagSince, tagUntil time.Time) []*provider.UpstreamGeneration {
	out := make([]*provider.UpstreamGeneration, 0, len(gens))
	for _, g := range gens {
		if g == nil || g.CreatedAt.IsZero() {
			continue
		}
		if !since.IsZero() && g.CreatedAt.Before(since) {
			continue
		}
		if !asOf.IsZero() && g.CreatedAt.After(asOf) {
			continue
		}
		if !tagSince.IsZero() && g.CreatedAt.Before(tagSince) {
			continue
		}
		if !tagUntil.IsZero() && g.CreatedAt.After(tagUntil) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// cacheFlappingStats maps provider's switching statistics into the five
// fields derive.Cache reads. Adherence and provider share belong to Models.
func cacheFlappingStats(s provider.SwitchingStats) derive.FlappingStats {
	return derive.FlappingStats{
		Sessions: s.Sessions, SessionsMulti: s.SessionsWithMultipleProviders,
		Switches: s.TotalSwitches, SwitchesPerSession: s.SwitchesPerSession,
		EmptySessionCount: s.EmptySessionCount, DayPrecisionRecords: s.DayPrecisionRecords,
		Caveat: s.SwitchesCaveat,
	}
}

// cacheEnvelope is the one envelope both consumers emit, so no field can
// drift between them.
func cacheEnvelope(p derive.CachePayload, res local.Result, scope uistate.Scope, resolved cacheResolved, card *pricing.Card) serve.Envelope {
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	warnings := make([]serve.Warning, 0, len(res.Warnings)+len(resolved.Warnings))
	warnings = append(warnings, res.Warnings...)
	warnings = append(warnings, resolved.Warnings...)
	grain := "transcript"
	if g := derive.PriceRollup(res, derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}, card, nil).Grain; g != "" {
		grain = g
	}
	return serve.Build(p, serve.Params{
		Coverage: res.Coverage, Warnings: warnings,
		Stale: derive.Freshness(resolved.AsOf, []derive.Source{{
			Name: "openrouter_generations", Newest: resolved.NewestGeneration, Bound: derive.BoundGenerations,
		}}),
		Matched: p.MatchedRows(), Limited: res.Limited || res.GapLimited,
		SDKLimited: false,
		Partial:    resolved.Partial,
		AsOf:       resolved.AsOf, Scope: reportScope, Grain: grain,
		N: p.MatchedRows(), NUnit: "rows",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      cacheCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
			Endpoint: cacheEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
		},
	})
}

// cacheSources is the per-panel CLI/endpoint pair. One payload serves every
// panel, so every panel names the same reproducing pair; the envelope's
// agent_link is built from the same strings.
func cacheSources(scope uistate.Scope, resolved cacheResolved, cardVersion string) map[string]derive.PanelSource {
	pair := derive.PanelSource{
		CLI:      cacheCLI(scope, resolved.Since, resolved.AsOf, cardVersion),
		Endpoint: cacheEndpoint(scope, resolved.Since, resolved.AsOf, cardVersion),
	}
	out := map[string]derive.PanelSource{}
	for _, panel := range []string{"trend", "split", "savings", "flapping"} {
		out[panel] = pair
	}
	return out
}

// cacheQuery is the scope in this endpoint's spelling: the canonical API
// grammar with the project list named `project`. The handler accepts both.
func cacheQuery(scope uistate.Scope) url.Values {
	v := uistate.EncodeQuery(scope)
	if repos, ok := v["repo"]; ok {
		delete(v, "repo")
		v["project"] = repos
	}
	return v
}

// cacheEndpoint reproduces the payload as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func cacheEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	v := cacheQuery(scope)
	if !since.IsZero() {
		v.Set("since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	}
	if cardVersion != "" {
		v.Set("card_version", cardVersion)
	}
	return "/api/v1/cache?" + v.Encode()
}

// cacheCLI is the command that reproduces the view. Every flag it names is
// defined by `cache` in the same commit that emits it.
func cacheCLI(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	parts := []string{"tokenbadger", "cache", "--format", "json"}
	if !since.IsZero() {
		parts = append(parts, "--since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		parts = append(parts, "--as-of", asOf.UTC().Format(time.RFC3339))
	}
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
	if cardVersion != "" {
		parts = append(parts, "--card-version", cardVersion)
	}
	return strings.Join(parts, " ")
}
