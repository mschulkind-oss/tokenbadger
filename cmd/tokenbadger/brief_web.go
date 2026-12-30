// GET /api/v1/brief: the one windowed brief (catalog entry 11). The handler
// parses the query and serializes; every number comes from derive.Brief over
// the shared evidence snapshot, the same call `tokenbadger brief` makes, so a
// UI-only number cannot exist.
package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// registerBriefRoutes wires the brief endpoint. It mirrors
// registerProjectRoutes: the handler rides the shared snapshot cache and
// starts no second evidence scan.
func registerBriefRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/brief", func(w http.ResponseWriter, r *http.Request) {
		serveBrief(w, r, cache, tagsPath, generationsPath, subs)
	})
}

func serveBrief(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath, generationsPath string, subs func() []pricing.Subscription) {
	q := r.URL.Query()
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
	brief, resolved, warnings, partial, code := buildBrief(res, scope, since, asOf, card, subs(),
		tagsPath, generationsPath)
	if code != "" {
		writeCostError(w, code)
		return
	}
	// The envelope reports the window the handler priced, not the token the
	// query parsed to, so the scope, the reproducing URL and the explain's
	// inputs agree between the two consumers for one window (acceptance
	// check 4).
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	attachBriefExplain(&brief, card, reportScope, resolved)

	grain := brief.EvidenceGrain()
	if grain == "" {
		grain = "transcript"
	}
	all := make([]serve.Warning, 0, len(res.Warnings)+len(warnings))
	all = append(all, res.Warnings...)
	all = append(all, warnings...)
	env := serve.Build(brief, serve.Params{
		Coverage: res.Coverage, Warnings: all,
		Matched: brief.MatchedRows(), Limited: res.Limited || res.GapLimited,
		SDKLimited: false,
		Partial:    partial,
		AsOf:       resolved.AsOf, Scope: reportScope, Grain: grain,
		N: len(brief.Events), NUnit: "events",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      briefCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
			Endpoint: briefEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)),
		},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

// briefResolved is the window both consumers actually filter on: the
// requested bounds intersected with the tag union, plus the union's own
// bounds, which every bucketed pass carries so a tagged prior cannot leak
// into an untagged median.
type briefResolved struct {
	Since, AsOf        time.Time
	TagSince, TagUntil time.Time
}

// buildBrief resolves the tag window and the two typed inputs both
// consumers pass to derive.Brief, so the endpoint and the CLI cannot resolve
// a different population.
func buildBrief(res local.Result, scope uistate.Scope, since, asOf time.Time, card *pricing.Card,
	subs []pricing.Subscription, tagsPath, generationsPath string) (derive.BriefPayload, briefResolved, []serve.Warning, bool, string) {
	var inputs derive.BriefInputs
	warnings := []serve.Warning{}
	partial := false
	resolved := briefResolved{Since: since, AsOf: asOf}

	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		if len(scope.Tags) > 0 {
			return derive.BriefPayload{}, resolved, warnings, false, "tag_store_unreadable"
		}
		// An unreadable store is an omission with a reason, never a silent
		// empty tag set.
		inputs.TagStoreError = derive.OmitTagStoreUnreadable
	} else {
		current := tags.Current(records)
		if len(scope.Tags) > 0 {
			from, to, unknown := tags.Window(current, scope.Tags, since, asOf)
			if len(unknown) > 0 {
				return derive.BriefPayload{}, resolved, warnings, false, "unknown_tag"
			}
			resolved.Since, resolved.AsOf = from, to
			resolved.TagSince, resolved.TagUntil, _ = tags.Window(current, scope.Tags, time.Time{}, time.Time{})
			inputs.TagSlugs = scope.Tags
		}
		for _, rec := range current {
			inputs.Tags = append(inputs.Tags, derive.TagRef{
				Slug: rec.Slug, Label: rec.Label, Since: rec.Since,
				CreatedAt: rec.CreatedAt, Until: rec.Until,
			})
		}
		for _, tw := range tagWarnings {
			warnings = append(warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
		}
		partial = len(tagWarnings) > 0
	}

	if generationsPath != "" {
		inputs.GenerationsPath = generationsPath
		inputs.Generations = generationDays(provider.ReadGenerationsLog(filepath.Dir(generationsPath)))
		if sentinels, err := quota.ReadContinuitySentinels(filepath.Dir(generationsPath)); err != nil {
			warnings = append(warnings, serve.Warning{Code: "quota_sentinels_unreadable", Source: "quota", Count: 1})
			partial = true
		} else {
			for _, s := range sentinels {
				if s == nil {
					continue
				}
				inputs.QuotaSentinels = append(inputs.QuotaSentinels, derive.QuotaSentinelRef{
					Plan:             s.Plan,
					Window:           s.Window,
					Kind:             s.Kind,
					PrePercent:       s.PrePercent,
					TransientPercent: s.TransientPercent,
					RecoveredPercent: s.RecoveredPercent,
					DetectedAt:       s.DetectedAt,
					HysteresisSecs:   s.HysteresisSecs,
				})
			}
		}
	}

	brief := derive.Brief(res, derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}, card, subs, inputs)
	return brief, resolved, warnings, partial, ""
}

// generationDays maps the generations log into the derive package's typed
// input, keeping the log's day precision.
func generationDays(gens []*provider.UpstreamGeneration) []derive.GenerationDay {
	out := make([]derive.GenerationDay, 0, len(gens))
	for _, g := range gens {
		if g == nil || g.Provider == "" {
			continue
		}
		out = append(out, derive.GenerationDay{Provider: g.Provider, Model: g.Model, Day: dayOf(g.CreatedAt)})
	}
	return out
}

func dayOf(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// attachBriefExplain fills the window total's explain block from the total's
// own priced components and a URL that reproduces it. Both the handler and
// runBrief call it, so hover/click cannot differ between the consumers.
func attachBriefExplain(brief *derive.BriefPayload, card *pricing.Card, scope uistate.Scope, resolved briefResolved) {
	cost := brief.Priced()
	e := pricing.ExplainCost(cost, card, nil, briefEndpoint(scope, resolved.Since, resolved.AsOf, pricing.CardVersion(card)))
	if brief.Totals.BlendedCost.Blended == nil {
		for _, reason := range cost.Unknown {
			e.NullReasons["blended"] = reason
			break
		}
	}
	brief.AttachExplain(e)
}

// briefEndpoint reproduces the brief as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func briefEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	v := uistate.EncodeQuery(scope)
	if repos, ok := v["repo"]; ok {
		delete(v, "repo")
		v["project"] = repos
	}
	if !since.IsZero() {
		v.Set("since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	}
	if cardVersion != "" {
		v.Set("card_version", cardVersion)
	}
	return "/api/v1/brief?" + v.Encode()
}

// briefCLI is the command that reproduces the view.
func briefCLI(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	parts := []string{"tokenbadger", "brief", "--format", "json"}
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
