// GET /api/v1/coordination/{rollups,runs,runs/{runKey}/lanes}: the one
// coordination payload (catalog entry 10), sliced per route. The handlers
// parse and serialize; every number comes from derive.Coordination over the
// shared evidence snapshot, the same call `tokenbadger coordination` makes, so
// a UI-only number cannot exist and the two consumers cannot disagree.
package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// The three views the coordination routes serve and the CLI's --view selects.
// Each is the window plus the slice that view owns, so the endpoint and the
// CLI emit byte-identical data for one window and one predicate.
const (
	CoordinationViewRollups = "rollups"
	CoordinationViewRuns    = "runs"
	CoordinationViewLanes   = "lanes"
	// CoordinationViewAll is the whole payload: the CLI default, and the one
	// shape that carries all three slices.
	CoordinationViewAll = "all"
)

// CoordinationRollupsView is the strip plus the per-project share table.
type CoordinationRollupsView struct {
	Window   derive.Window              `json:"window"`
	Rollups  derive.Rollups             `json:"rollups"`
	Projects []derive.CoordinationShare `json:"projects"`
	Empty    bool                       `json:"empty"`
}

// CoordinationRunsView is the per-run table without its lanes: the rows the
// table renders before a click expands one.
type CoordinationRunsView struct {
	Window derive.Window `json:"window"`
	Runs   []derive.Run  `json:"runs"`
	Empty  bool          `json:"empty"`
}

// CoordinationLanesView is one run's lane rows, the in-place expansion.
type CoordinationLanesView struct {
	Window       derive.Window `json:"window"`
	RunKey       string        `json:"run_key"`
	Project      string        `json:"project"`
	Lanes        []derive.Lane `json:"lanes"`
	Unattributed int           `json:"unattributed_lanes"`
	Partial      bool          `json:"partial"`
}

// CoordinationView slices the one payload for a view. An unknown view or a
// run key the window does not hold is an error code, never an empty answer
// that reads as "no lanes".
func CoordinationView(p derive.CoordinationPayload, view, runKey string) (any, string) {
	switch view {
	case CoordinationViewRollups:
		return CoordinationRollupsView{Window: p.Window, Rollups: p.Rollups, Projects: p.Projects, Empty: p.Empty}, ""
	case CoordinationViewRuns:
		return CoordinationRunsView{Window: p.Window, Runs: p.Runs, Empty: p.Empty}, ""
	case CoordinationViewLanes:
		for _, r := range p.Runs {
			if r.RunKey == runKey {
				return CoordinationLanesView{
					Window: p.Window, RunKey: r.RunKey, Project: r.Project,
					Lanes: r.Lanes, Unattributed: r.Unattributed, Partial: r.Partial,
				}, ""
			}
		}
		return nil, "unknown_run"
	case CoordinationViewAll:
		return p, ""
	}
	return nil, "view_invalid"
}

// registerDrillRoutes registers the drill's two route sets — coordination
// (catalog entry 10) and sessions — from the one call site buildMux has for
// them, so the two sets cannot drift apart or be wired twice.
func registerDrillRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	registerCoordinationRoutes(mux, cache, tagsPath, subs)
	registerSessionRoutes(mux, cache, tagsPath, subs)
}

// registerCoordinationRoutes wires the three coordination endpoints. They ride
// the shared snapshot cache and start no second evidence scan.
func registerCoordinationRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/coordination/rollups", func(w http.ResponseWriter, r *http.Request) {
		serveCoordination(w, r, cache, tagsPath, subs, CoordinationViewRollups, "")
	})
	mux.HandleFunc("/api/v1/coordination/runs", func(w http.ResponseWriter, r *http.Request) {
		serveCoordination(w, r, cache, tagsPath, subs, CoordinationViewRuns, "")
	})
	mux.HandleFunc("/api/v1/coordination/runs/{runKey}/lanes", func(w http.ResponseWriter, r *http.Request) {
		serveCoordination(w, r, cache, tagsPath, subs, CoordinationViewLanes, r.PathValue("runKey"))
	})
}

func serveCoordination(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache,
	tagsPath string, subs func() []pricing.Subscription, view, runKey string) {
	q := r.URL.Query()
	scope, err := coordinationScope(q)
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
	payload, resolved, code := buildCoordination(res, scope, since, asOf, card, subs(), tagsPath)
	if code != "" {
		writeCostError(w, code)
		return
	}
	env := coordinationEnvelope(payload, res, scope, resolved, card, view, runKey)
	if env == nil {
		_, code := CoordinationView(payload, view, runKey)
		if code == "unknown_run" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unknown_run"}`))
			return
		}
		writeCostError(w, code)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(env)
}

// coordinationScope parses the canonical scope, accepting the browser's
// `project` spelling on the API's `repo` name (one parser, one renamed pair).
func coordinationScope(q url.Values) (uistate.Scope, error) {
	if len(q["repo"]) == 0 && len(q["project"]) > 0 {
		q["repo"] = q["project"]
	}
	return uistate.ParseQuery(q)
}

// coordinationResolved is the window both consumers filter on: the requested
// bounds intersected with the tag union, plus the evidence facts the envelope
// reports.
type coordinationResolved struct {
	Since, AsOf        time.Time
	TagSince, TagUntil time.Time
	Warnings           []serve.Warning
	Partial            bool
}

// buildCoordination resolves the tag window and calls the one assembler. Both
// the endpoints and the CLI call it, so they cannot resolve a different
// population for one window.
func buildCoordination(res local.Result, scope uistate.Scope, since, asOf time.Time,
	card *pricing.Card, subs []pricing.Subscription, tagsPath string) (derive.CoordinationPayload, coordinationResolved, string) {
	resolved := coordinationResolved{Since: since, AsOf: asOf, Warnings: []serve.Warning{}}
	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		// An unreadable store cannot resolve a requested tag: fail closed
		// there. Without a tag scope it is an omission with a reason, never a
		// silent empty tag set.
		if len(scope.Tags) > 0 {
			return derive.CoordinationPayload{}, resolved, "tag_store_unreadable"
		}
		resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
		resolved.Partial = true
	} else {
		current := tags.Current(records)
		if len(scope.Tags) > 0 {
			from, to, unknown := tags.Window(current, scope.Tags, since, asOf)
			if len(unknown) > 0 {
				return derive.CoordinationPayload{}, resolved, "unknown_tag"
			}
			resolved.Since, resolved.AsOf = from, to
			resolved.TagSince, resolved.TagUntil, _ = tags.Window(current, scope.Tags, time.Time{}, time.Time{})
		}
		for _, tw := range tagWarnings {
			resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
		}
		if len(tagWarnings) > 0 {
			resolved.Partial = true
		}
	}

	payload := derive.Coordination(res, derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}, card, subs)
	return payload, resolved, ""
}

// coordinationEnvelope is the one envelope for a view; nil when the view
// cannot be sliced, so the caller writes the error and no empty answer.
func coordinationEnvelope(payload derive.CoordinationPayload, res local.Result, scope uistate.Scope,
	resolved coordinationResolved, card *pricing.Card, view, runKey string) *serve.Envelope {
	data, code := CoordinationView(payload, view, runKey)
	if code != "" {
		return nil
	}
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	grain := payload.EvidenceGrain()
	if grain == "" {
		grain = "workflow_agent"
	}
	all := make([]serve.Warning, 0, len(res.Warnings)+len(resolved.Warnings))
	all = append(all, res.Warnings...)
	all = append(all, resolved.Warnings...)
	env := serve.Build(data, serve.Params{
		Coverage: res.Coverage, Warnings: all,
		Matched: payload.MatchedRows(), Limited: res.Limited || res.GapLimited,
		// There is no SDK cap to mirror: local.Result has no SDKLimited field,
		// and every landed windowed handler writes the literal false.
		SDKLimited: false,
		Partial:    resolved.Partial || res.Limited || res.GapLimited,
		AsOf:       resolved.AsOf, Scope: reportScope, Grain: grain,
		N: len(payload.Runs), NUnit: "runs",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      coordinationCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), view, runKey),
			Endpoint: coordinationEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), view, runKey),
		},
	})
	return &env
}

// coordinationEndpoint reproduces a view as a URL with the effective window
// pinned, so a copied link cannot drift with the clock.
func coordinationEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion, view, runKey string) string {
	if view == CoordinationViewAll {
		return ""
	}
	path := "/api/v1/coordination/" + url.PathEscape(view)
	if view == CoordinationViewLanes {
		path = "/api/v1/coordination/runs/" + url.PathEscape(runKey) + "/lanes"
	}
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
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// coordinationCLI is the command that reproduces a view.
func coordinationCLI(scope uistate.Scope, since, asOf time.Time, cardVersion, view, runKey string) string {
	parts := []string{"tokenbadger", "coordination", "--format", "json", "--view", view}
	if !since.IsZero() {
		parts = append(parts, "--since", since.UTC().Format(time.RFC3339))
	}
	if !asOf.IsZero() {
		parts = append(parts, "--as-of", asOf.UTC().Format(time.RFC3339))
	}
	if runKey != "" {
		parts = append(parts, "--run", runKey)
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
