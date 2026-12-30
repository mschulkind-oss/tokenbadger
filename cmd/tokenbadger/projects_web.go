// GET /api/v1/projects/summary: the one project ranking (design §4). The
// handler parses the query and serializes; every dollar comes from
// derive.Projects over the shared evidence snapshot, the same function
// `tokenbadger projects` calls, so a UI-only number cannot exist.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// registerProjectRoutes wires the project ranking endpoint. It mirrors
// registerCostRoutes: the handler rides the shared snapshot cache and never
// starts a second evidence scan.
func registerProjectRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/projects/summary", func(w http.ResponseWriter, r *http.Request) {
		serveProjects(w, r, cache, tagsPath, subs)
	})
}

func serveProjects(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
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
	// An unpinned request describes the snapshot it read, not the clock.
	since, asOf, err := derive.ScopeWindow(scope, q, at)
	if err != nil {
		writeCostError(w, err.Error())
		return
	}

	var tagStoreUnreadable bool
	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		if len(scope.Tags) > 0 {
			writeCostError(w, "tag_store_unreadable")
			return
		}
		tagStoreUnreadable = true
	} else {
		var unknown []string
		since, asOf, unknown = tags.Window(tags.Current(records), scope.Tags, since, asOf)
		if len(unknown) > 0 {
			writeCostError(w, "unknown_tag")
			return
		}
	}

	card, err := pricing.ResolveOptionalCard(q.Get("card_version"))
	if err != nil {
		writeCostError(w, err.Error())
		return
	}

	ranking := derive.Projects(res, derive.Filter{
		Since: since, AsOf: asOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
	}, card, subs())
	// The envelope reports the window this handler priced, not the token the
	// query parsed to, so a pinned lower bound is never reported as a preset.
	reportScope := derive.ReportScopeOf(scope, since, asOf)
	attachExplain(&ranking, card, reportScope, since, asOf)

	grain := ranking.EvidenceGrain()
	if grain == "" {
		// The ranking reads additive transcript observations; when no row
		// carries a timing grain the envelope names the evidence layer it
		// read rather than reporting "" (an envelope never reports "all").
		grain = "transcript"
	}
	endpoint := projectsEndpoint(scope, since, asOf, pricing.CardVersion(card))
	warnings := make([]serve.Warning, 0, len(res.Warnings)+len(tagWarnings)+1)
	warnings = append(warnings, res.Warnings...)
	if tagStoreUnreadable {
		warnings = append(warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
	}
	for _, tw := range tagWarnings {
		warnings = append(warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
	}
	env := serve.Build(ranking, serve.Params{
		Coverage: res.Coverage, Warnings: warnings,
		Matched: ranking.MatchedRows(), Limited: res.Limited || res.GapLimited,
		// local.Result records the local-unit caps but not the SDK-evidence
		// cap, so the envelope reports the cap it can prove and leaves the
		// SDK flag false rather than claiming a cap that did not bite.
		SDKLimited: false,
		Partial:    len(tagWarnings) > 0 || tagStoreUnreadable,
		AsOf:       asOf, Scope: reportScope, Grain: grain, N: ranking.MatchedRows(), NUnit: "rows",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope:  reportScope.Tags,
		AgentLink: &serve.AgentLink{CLI: projectsCLI(scope, since, asOf, pricing.CardVersion(card)), Endpoint: endpoint},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

// attachExplain fills each row's drill block from the row's own priced
// components and a URL that pins the row's project with the window and card.
// Both the handler and runProjects call it, so a row's drill is identical
// through either consumer.
func attachExplain(ranking *derive.ProjectRanking, card *pricing.Card, scope uistate.Scope, since, asOf time.Time) {
	for i := range ranking.Rows {
		row := &ranking.Rows[i]
		cost := row.Priced()
		e := pricing.ExplainCost(cost, card, nil, projectRowEndpoint(scope, row.Repo, since, asOf, pricing.CardVersion(card)))
		if row.BlendedCost == nil {
			// A priced component can coexist with a null blended when an
			// unclassifiable row poisons the rollup; name that reason so the
			// drill explains the number it is drilling into.
			for _, reason := range cost.Unknown {
				e.NullReasons["blended"] = reason
				break
			}
		}
		row.Explain = ptrExplain(e)
	}
}

func ptrExplain(e pricing.Explain) *pricing.Explain { return &e }

// projectRowEndpoint is the Projects endpoint URL pinned to one repo.
func projectRowEndpoint(scope uistate.Scope, repo string, since, asOf time.Time, cardVersion string) string {
	rowScope := scope
	rowScope.Projects = []string{repo}
	return projectsEndpoint(rowScope, since, asOf, cardVersion)
}

// projectsQuery is the scope in this endpoint's spelling: the canonical API
// grammar with the project list named `project`, as the design's wire
// example does. The handler accepts both names.
func projectsQuery(scope uistate.Scope) url.Values {
	v := uistate.EncodeQuery(scope)
	if repos, ok := v["repo"]; ok {
		delete(v, "repo")
		v["project"] = repos
	}
	return v
}

// projectsEndpoint reproduces the ranking as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func projectsEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	v := projectsQuery(scope)
	if !since.IsZero() {
		v.Set("since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	}
	if cardVersion != "" {
		v.Set("card_version", cardVersion)
	}
	return "/api/v1/projects/summary?" + v.Encode()
}

// projectsCLI is the command that reproduces the view.
func projectsCLI(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	parts := []string{"tokenbadger", "projects", "--format", "json",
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
	if cardVersion != "" {
		parts = append(parts, "--card-version", cardVersion)
	}
	return strings.Join(parts, " ")
}
