// GET /api/v1/sessions and GET /api/v1/sessions/{sessionKey}: the drill's
// middle step and its target (S7). The handlers parse and serialize; every
// number comes from derive.Sessions / derive.SessionDetail over the shared
// evidence snapshot, the same calls `tokenbadger session` makes.
//
// The legacy /api/v1/sessions/{summary,query,repo,time-breakdown,
// time-increment-detail} routes stay exactly as they are: their literal
// patterns are more specific than the {sessionKey} wildcard, so this
// registration cannot swallow them (R6 owns their retirement, not R5).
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

// registerSessionRoutes wires the session list and detail endpoints.
func registerSessionRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
	mux.HandleFunc("/api/v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		serveSessions(w, r, cache, tagsPath, subs)
	})
	mux.HandleFunc("/api/v1/sessions/{sessionKey}", func(w http.ResponseWriter, r *http.Request) {
		serveSessionDetail(w, r, cache, tagsPath, subs, r.PathValue("sessionKey"))
	})
}

func serveSessions(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription) {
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
	// `at` is the page-local instant the peak-concurrency click writes: one
	// query key, parsed here so the list and the link agree.
	activeAt, err := parseAtParam(q.Get("at"))
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	card, err := pricing.ResolveOptionalCard(q.Get("card_version"))
	if err != nil {
		writeCostError(w, err.Error())
		return
	}
	payload, resolved, code := buildSessions(res, scope, since, asOf, card, subs(), tagsPath, activeAt)
	if code != "" {
		writeCostError(w, code)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(sessionListEnvelope(payload, res, scope, resolved, card, activeAt))
}

func serveSessionDetail(w http.ResponseWriter, r *http.Request, cache *exploreSnapshotCache, tagsPath string, subs func() []pricing.Subscription, key string) {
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
	payload, resolved, code := buildSessionDetail(res, scope, since, asOf, card, subs(), tagsPath, key, q.Get("grain"))
	if code != "" {
		if code == derive.ErrUnknownSession.Error() {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"unknown_session"}`))
			return
		}
		writeCostError(w, code)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(sessionDetailEnvelope(payload, res, scope, resolved, card, key))
}

// parseAtParam reads the page-local `at` instant. An unparseable one is a
// timestamp error, never a silently unfiltered list.
func parseAtParam(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, errCodeTimestampInvalid()
	}
	return t.UTC(), nil
}

// errCodeTimestampInvalid is the grammar's own code, so the API's error string
// is the one the URL layer uses.
func errCodeTimestampInvalid() error { return &uistate.Error{Code: uistate.CodeTimestampInvalid} }

// sessionResolved is the window both consumers filter on, plus the evidence
// facts the envelope reports.
type sessionResolved struct {
	Since, AsOf        time.Time
	TagSince, TagUntil time.Time
	Warnings           []serve.Warning
	Partial            bool
}

// sessionFilter resolves the tag window and returns the one filter both
// derivations take.
func sessionFilter(scope uistate.Scope, since, asOf time.Time, tagsPath string) (derive.Filter, sessionResolved, string) {
	resolved := sessionResolved{Since: since, AsOf: asOf, Warnings: []serve.Warning{}}
	records, tagWarnings, err := tags.Load(tagsPath)
	if err != nil {
		if len(scope.Tags) > 0 {
			return derive.Filter{}, resolved, "tag_store_unreadable"
		}
		resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: "tag_store_unreadable", Source: "tags", Count: 1})
		resolved.Partial = true
	} else {
		if len(scope.Tags) > 0 {
			from, to, unknown := tags.Window(tags.Current(records), scope.Tags, since, asOf)
			if len(unknown) > 0 {
				return derive.Filter{}, resolved, "unknown_tag"
			}
			resolved.Since, resolved.AsOf = from, to
			resolved.TagSince, resolved.TagUntil, _ = tags.Window(tags.Current(records), scope.Tags, time.Time{}, time.Time{})
		}
		for _, tw := range tagWarnings {
			resolved.Warnings = append(resolved.Warnings, serve.Warning{Code: tw.Code, Source: "tags", Count: 1})
		}
		if len(tagWarnings) > 0 {
			resolved.Partial = true
		}
	}
	return derive.Filter{
		Since: resolved.Since, AsOf: resolved.AsOf,
		Projects: scope.Projects, Models: scope.Models, Providers: scope.Providers,
		TagSince: resolved.TagSince, TagUntil: resolved.TagUntil,
	}, resolved, ""
}

// buildSessions is the one list call site both consumers use.
func buildSessions(res local.Result, scope uistate.Scope, since, asOf time.Time,
	card *pricing.Card, subs []pricing.Subscription, tagsPath string, at time.Time) (derive.SessionsPayload, sessionResolved, string) {
	f, resolved, code := sessionFilter(scope, since, asOf, tagsPath)
	if code != "" {
		return derive.SessionsPayload{}, resolved, code
	}
	return derive.Sessions(res, f, at, card, subs), resolved, ""
}

// buildSessionDetail is the one detail call site both consumers use.
func buildSessionDetail(res local.Result, scope uistate.Scope, since, asOf time.Time,
	card *pricing.Card, subs []pricing.Subscription, tagsPath, key, grain string) (derive.SessionPayload, sessionResolved, string) {
	f, resolved, code := sessionFilter(scope, since, asOf, tagsPath)
	if code != "" {
		return derive.SessionPayload{}, resolved, code
	}
	payload, err := derive.SessionDetail(res, f, key, grain, card, subs)
	if err != nil {
		return derive.SessionPayload{}, resolved, err.Error()
	}
	return payload, resolved, ""
}

func sessionListEnvelope(payload derive.SessionsPayload, res local.Result, scope uistate.Scope,
	resolved sessionResolved, card *pricing.Card, at time.Time) serve.Envelope {
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	grain := payload.EvidenceGrain()
	if grain == "" {
		grain = "transcript"
	}
	env := serve.Build(payload, serve.Params{
		Coverage: res.Coverage, Warnings: sessionWarnings(res, resolved),
		Matched: payload.MatchedRows(), Limited: res.Limited || res.GapLimited,
		SDKLimited: false,
		Partial:    resolved.Partial || res.Limited || res.GapLimited,
		AsOf:       resolved.AsOf, Scope: reportScope, Grain: grain,
		N: len(payload.Rows), NUnit: "sessions",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      sessionListCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), at),
			Endpoint: sessionListEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), at),
		},
	})
	return env
}

func sessionDetailEnvelope(payload derive.SessionPayload, res local.Result, scope uistate.Scope,
	resolved sessionResolved, card *pricing.Card, key string) serve.Envelope {
	reportScope := derive.ReportScopeOf(scope, resolved.Since, resolved.AsOf)
	grain := payload.EvidenceGrain()
	if grain == "" {
		grain = "transcript"
	}
	env := serve.Build(payload, serve.Params{
		Coverage: res.Coverage, Warnings: sessionWarnings(res, resolved),
		Matched: payload.MatchedRows(), Limited: res.Limited || res.GapLimited,
		SDKLimited: false,
		Partial:    resolved.Partial || res.Limited || res.GapLimited,
		AsOf:       resolved.AsOf, Scope: reportScope, Grain: grain,
		N: len(payload.Requests), NUnit: "requests",
		RateCardVersion: pricing.CardVersion(card), SubscriptionModelVersion: pricing.SubscriptionModelVersion,
		TagScope: reportScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      sessionDetailCLI(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), key, payload.Header.Grain),
			Endpoint: sessionDetailEndpoint(reportScope, resolved.Since, resolved.AsOf, pricing.CardVersion(card), key, payload.Header.Grain),
		},
	})
	return env
}

func sessionWarnings(res local.Result, resolved sessionResolved) []serve.Warning {
	all := make([]serve.Warning, 0, len(res.Warnings)+len(resolved.Warnings))
	all = append(all, res.Warnings...)
	all = append(all, resolved.Warnings...)
	return all
}

// sessionScopeQuery is the canonical scope in the API's query form with the
// effective window pinned, shared by both link builders.
func sessionScopeQuery(scope uistate.Scope, since, asOf time.Time, cardVersion string) url.Values {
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
	return v
}

func sessionListEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion string, at time.Time) string {
	v := sessionScopeQuery(scope, since, asOf, cardVersion)
	if !at.IsZero() {
		v.Set("at", at.UTC().Format(time.RFC3339))
	}
	if len(v) == 0 {
		return "/api/v1/sessions"
	}
	return "/api/v1/sessions?" + v.Encode()
}

func sessionDetailEndpoint(scope uistate.Scope, since, asOf time.Time, cardVersion, key, grain string) string {
	v := sessionScopeQuery(scope, since, asOf, cardVersion)
	if grain != "" {
		v.Set("grain", grain)
	}
	path := "/api/v1/sessions/" + url.PathEscape(key)
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

func sessionListCLI(scope uistate.Scope, since, asOf time.Time, cardVersion string, at time.Time) string {
	parts := []string{"tokenbadger", "session", "--format", "json"}
	parts = append(parts, sessionScopeFlags(scope, since, asOf, cardVersion)...)
	if !at.IsZero() {
		parts = append(parts, "--at", at.UTC().Format(time.RFC3339))
	}
	return strings.Join(parts, " ")
}

func sessionDetailCLI(scope uistate.Scope, since, asOf time.Time, cardVersion, key, grain string) string {
	parts := []string{"tokenbadger", "session", "--format", "json", "--key", key}
	parts = append(parts, sessionScopeFlags(scope, since, asOf, cardVersion)...)
	if grain != "" {
		parts = append(parts, "--grain", grain)
	}
	return strings.Join(parts, " ")
}

// sessionScopeFlags is the CLI spelling of one window, shared by both verbs so
// the reproducing command cannot name a different window than the payload.
func sessionScopeFlags(scope uistate.Scope, since, asOf time.Time, cardVersion string) []string {
	parts := []string{}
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
	return parts
}
