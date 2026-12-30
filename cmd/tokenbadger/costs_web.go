// GET /api/v1/costs/price: the canonical priced rollup (design §3,
// parent §7.2 "Reprice"). The handler parses the query and serializes; it
// does not compute. Every dollar comes from derive.PriceRollup over the
// shared evidence snapshot, which is the same function `report --show-cost`
// calls, so a UI-only number cannot exist.
package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// costSubscriptions resolves the configured subscription capacity. It is a
// variable so tests pin a fixture capacity; production reads the config
// file, and an unconfigured route prices to null with a named reason.
var costSubscriptions = func() []pricing.Subscription {
	_, cfg, err := config.EnsureUserConfig()
	if err != nil || cfg == nil {
		return nil
	}
	return cfg.Pricing.Subscriptions
}

// registerCostRoutes wires the priced rollup endpoint. tagsPath is resolved
// once by NewWebHandler (the server never writes tags, so this is a read
// path only).
func registerCostRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/costs/price", func(w http.ResponseWriter, r *http.Request) {
		serveCostPrice(w, r, cache, tagsPath, subs)
	})
}

type costTotals struct {
	Cost              pricing.Cost `json:"cost"`
	Rows              int          `json:"rows"`
	CostUnknownN      int          `json:"cost_unknown_n"`
	CostUnknownModels []string     `json:"cost_unknown_models"`
	RegimeUnknownN    int          `json:"regime_unknown_n"`
	Matched           int          `json:"matched"`
	Grain             string       `json:"grain"`
}

type costPayload struct {
	Totals  costTotals      `json:"totals"`
	Explain pricing.Explain `json:"explain"`
}

func serveCostPrice(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	q := r.URL.Query()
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

	roll := derive.PriceRollup(res, derive.Filter{
		Since: since, AsOf: asOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
	}, card, subs())

	grain := roll.Grain
	if grain == "" {
		// The rollup reads additive transcript observations; when no row
		// carries a timing grain the envelope names the evidence layer it
		// read rather than reporting "" (an envelope never reports "all").
		grain = "transcript"
	}
	endpoint := costEndpoint(scope, since, asOf, pricing.CardVersion(card))
	// The envelope reports the window this handler priced, not the token the
	// query parsed to, so a pinned lower bound is never reported as a preset.
	reportScope := derive.ReportScopeOf(scope, since, asOf)
	warnings := make([]serve.Warning, 0, len(res.Warnings)+len(tagWarnings)+1)
	warnings = append(warnings, res.Warnings...)
	if tagStoreUnreadable {
		warnings = append(warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
	}
	for _, tw := range tagWarnings {
		warnings = append(warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
	}
	env := serve.Build(costPayload{
		Totals: costTotals{
			Cost: roll.Cost, Rows: roll.Rows,
			CostUnknownN: roll.CostUnknownN, CostUnknownModels: roll.CostUnknownModels,
			RegimeUnknownN: roll.RegimeUnknownN, Matched: roll.Matched, Grain: grain,
		},
		Explain: pricing.ExplainCost(roll.Cost, card, nil, endpoint),
	}, serve.Params{
		Coverage: res.Coverage, Warnings: warnings,
		Matched: roll.Matched, Limited: res.Limited || res.GapLimited,
		// local.Result records the local-unit caps but not the SDK-evidence
		// cap, so the envelope reports the cap it can prove and leaves the
		// SDK flag false rather than claiming a cap that did not bite.
		SDKLimited: false,
		Partial:    len(tagWarnings) > 0 || tagStoreUnreadable,
		AsOf:       asOf, Scope: reportScope, Grain: grain, N: roll.Matched, NUnit: "rows",
		RateCardVersion: roll.CardVersion, SubscriptionModelVersion: roll.SubscriptionModelVersion,
		TagScope:  reportScope.Tags,
		AgentLink: &serve.AgentLink{CLI: costCLI(scope, since, asOf, pricing.CardVersion(card)), Endpoint: endpoint},
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

func writeCostError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

// costEndpoint reproduces the rollup as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func costEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	v := uistate.EncodeQuery(scope)
	if !since.IsZero() {
		v.Set("since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		v.Set("as_of", asOf.UTC().Format(time.RFC3339))
	}
	if cardVersion != "" {
		v.Set("card_version", cardVersion)
	}
	if len(v) == 0 {
		return "/api/v1/costs/price"
	}
	return "/api/v1/costs/price?" + v.Encode()
}

// costCLI is the command that reproduces the view. Every flag it names is
// defined by `report` in the same commit that emits it.
func costCLI(scope uistate.Scope, since, asOf time.Time, cardVersion string) string {
	parts := []string{"tokenbadger", "report", "--show-cost", "--format", "json"}
	if !since.IsZero() {
		parts = append(parts, "--since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		parts = append(parts, "--as-of", asOf.UTC().Format(time.RFC3339))
	}
	if len(scope.Projects) > 0 {
		parts = append(parts, "--repo", strings.Join(scope.Projects, ","))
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
