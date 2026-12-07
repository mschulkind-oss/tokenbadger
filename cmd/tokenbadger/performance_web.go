// Architecture and invariants: docs/reference/performance-analytics.md
//
// Performance web API (D-P5/D-P6).
//
// GET /api/v1/performance/{speed,context,ttft,providers,matrix} answers
// the five performance analyses over the SAME aggregate core the
// `tokenbadger performance` CLI calls: handlers parse filters and read
// evidence, the core computes. No aggregation logic is forked here.
//
// Query params (all optional): grain=sdk|tokstats|legacy_tokrate|core|
// or-upstream|all (default all), model=FAMILY (exact alias), provider=
// NAME (exact), repo=X (exact repo filter, local sections only), since=
// RFC3339, as_of=RFC3339, era=era1|era2|all
// (providers/matrix default era2; an explicit non-all era also scopes
// the local sections as a time window, mirroring the CLI), range= and
// tag=. The canonical scope parses through internal/uistate (one grammar
// with the browser hash), so range=last-seen and an unknown tag= are
// 400s, never silent all-data. Bad values fail closed with 400, never a
// partial aggregate. Every section answers in the one envelope (design §6).
//
// Scan-backed sections (speed/context/ttft) share one snapshot cache
// with the Explore X-Snapshot-At pattern (120 s TTL); providers/matrix
// read the durable upstream logs and never scan.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/tags"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

func errInvalidGrain(grain string) error {
	return fmt.Errorf("invalid grain %q: want sdk|tokstats|legacy_tokrate|core|or-upstream|all", grain)
}

// parsePerformanceWebQuery parses the shared performance query contract.
// Local sections default era to all; provider sections default to era2.
// The canonical scope (range/since/as_of/model/provider/repo/tag) parses
// through internal/uistate; tag= intersects the window exactly as it does
// on Explore and the cost rollup, and an unknown tag is a 400. defaultAsOf
// is the snapshot instant the scan-backed handlers read.
func parsePerformanceWebQuery(r *http.Request, providerSection bool, tagsPath string, defaultAsOf time.Time) (aggregate.SpeedFilter, provider.EraFilter, map[string]string, uistate.Scope, error) {
	q := r.URL.Query()
	scope, err := uistate.ParseQuery(q)
	if err != nil {
		return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, err
	}
	grain := q.Get("grain")
	if grain == "" {
		grain = "all"
	}
	eraStr := q.Get("era")
	if eraStr == "" {
		if providerSection {
			eraStr = "era2"
		} else {
			eraStr = "all"
		}
	}
	era, err := provider.ParseEraFilter(eraStr)
	if err != nil {
		return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, err
	}
	switch grain {
	case "sdk", "tokstats", "legacy_tokrate", "core", "or-upstream", "all":
	default:
		return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, errInvalidGrain(grain)
	}
	since, asOf, err := scopeWindow(scope, q, defaultAsOf)
	if err != nil {
		return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, err
	}
	if eraStr != "all" && !providerSection {
		var err error
		since, asOf, err = aggregate.EraWindowForLocal(eraStr, since, asOf)
		if err != nil {
			return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, err
		}
	}
	if len(scope.Tags) > 0 {
		records, _, err := tags.Load(tagsPath)
		if err != nil {
			return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, fmt.Errorf("tag_store_unreadable")
		}
		from, to, unknown := tags.Window(tags.Current(records), scope.Tags, since, asOf)
		if len(unknown) > 0 {
			return aggregate.SpeedFilter{}, "", nil, uistate.Scope{}, fmt.Errorf("unknown_tag")
		}
		since, asOf = from, to
	}
	f := aggregate.SpeedFilter{
		Since: since, AsOf: asOf,
		Model: q.Get("model"), Provider: q.Get("provider"), Repo: q.Get("repo"),
		Grain: grain,
	}
	filters := map[string]string{"grain": grain, "era": eraStr}
	if !since.IsZero() {
		filters["since"] = since.UTC().Format(time.RFC3339)
	}
	if !asOf.IsZero() {
		filters["as-of"] = asOf.UTC().Format(time.RFC3339)
	}
	if q.Get("model") != "" {
		filters["model"] = q.Get("model")
	}
	if q.Get("provider") != "" {
		filters["provider"] = q.Get("provider")
	}
	if q.Get("repo") != "" {
		filters["repo"] = q.Get("repo")
	}
	return f, era, filters, scope, nil
}

// perfEnvelopeGrain names the single grain an envelope reports: a requested
// grain is already single, an all-grains request is not a grain, so the
// most-populated one is named (PickGrain, PA-6). No rows answers "" rather
// than inventing a grain.
func perfEnvelopeGrain(requested string, coverage []aggregate.SpeedGrainCoverage) string {
	if requested != "" && requested != aggregate.SpeedGrainAll {
		return requested
	}
	cands := make([]derive.GrainPopulation, 0, len(coverage))
	for _, c := range coverage {
		cands = append(cands, derive.GrainPopulation{Grain: c.Grain, N: c.NTotal})
	}
	g, _ := derive.PickGrain(cands)
	return g
}

// perfEnvelope wraps one performance section in the one envelope every
// derivation route carries (design §6, plan §7.1).
func perfEnvelope(r *http.Request, f aggregate.SpeedFilter, scope uistate.Scope, res local.Result, at time.Time, grain string, n int, data any, section string) serve.Envelope {
	return serve.Build(data, serve.Params{
		Coverage: res.Coverage, Warnings: res.Warnings,
		Matched: n, Limited: res.Limited || res.GapLimited,
		AsOf: at, Scope: scope, Grain: grain,
		N: n, NUnit: "rows",
		TagScope:  scope.Tags,
		AgentLink: &serve.AgentLink{CLI: performanceCLI(f, scope.Tags, section), Endpoint: r.URL.RequestURI()},
	})
}

// performanceCLI is the command that reproduces one section. Every flag it
// names is defined by `performance` in the same build.
func performanceCLI(f aggregate.SpeedFilter, tagScope []string, section string) string {
	parts := []string{"tokenbadger", "performance", "--section", section, "--format", "json", "--grain", f.Grain}
	if !f.Since.IsZero() {
		parts = append(parts, "--since", f.Since.UTC().Format(time.RFC3339))
	}
	if !f.AsOf.IsZero() {
		parts = append(parts, "--as-of", f.AsOf.UTC().Format(time.RFC3339))
	}
	for _, kv := range [][2]string{{"--model", f.Model}, {"--provider", f.Provider}, {"--repo", f.Repo}} {
		if kv[1] != "" {
			parts = append(parts, kv[0], kv[1])
		}
	}
	if len(tagScope) > 0 {
		parts = append(parts, "--tag", strings.Join(tagScope, ","))
	}
	return strings.Join(parts, " ")
}

func writePerformanceError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusBadRequest)
	msg, _ := json.Marshal(map[string]string{"error": err.Error()})
	_, _ = w.Write(msg)
}

// servePerformanceSpeed answers analysis A with the exact core struct.
func servePerformanceSpeed(cache *exploreSnapshotCache, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		res, at := cache.getWithTime()
		f, _, _, scope, err := parsePerformanceWebQuery(r, false, tagsPath, at)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		p, err := aggregate.BuildSpeedProfile(res, f)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		n := 0
		for _, c := range p.Coverage {
			n += c.NTotal
		}
		w.Header().Set("X-Snapshot-At", at.UTC().Format(time.RFC3339Nano))
		_ = json.NewEncoder(w).Encode(perfEnvelope(r, f, scope, res, at, perfEnvelopeGrain(f.Grain, p.Coverage), n, p, "speed"))
	}
}

// servePerformanceContext answers analysis B with the exact core struct.
func servePerformanceContext(cache *exploreSnapshotCache, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		res, at := cache.getWithTime()
		f, _, _, scope, err := parsePerformanceWebQuery(r, false, tagsPath, at)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		c, err := aggregate.BuildContextEffect(res, f)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		n := 0
		for _, cov := range c.Coverage {
			n += cov.NTotal
		}
		w.Header().Set("X-Snapshot-At", at.UTC().Format(time.RFC3339Nano))
		_ = json.NewEncoder(w).Encode(perfEnvelope(r, f, scope, res, at, perfEnvelopeGrain(f.Grain, c.Coverage), n, c, "context"))
	}
}

// servePerformanceTTFT answers analysis C with the exact core struct.
func servePerformanceTTFT(cache *exploreSnapshotCache, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		res, at := cache.getWithTime()
		f, _, _, scope, err := parsePerformanceWebQuery(r, false, tagsPath, at)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		t, err := aggregate.BuildTTFTDecomposition(res, f)
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		grain, n := f.Grain, 0
		cands := make([]derive.GrainPopulation, 0, len(t.Grains))
		for _, g := range t.Grains {
			cnt := len(g.Rows)
			if g.Coverage != nil {
				cnt = g.Coverage.NTotal
			}
			n += cnt
			cands = append(cands, derive.GrainPopulation{Grain: g.Grain, N: cnt})
		}
		if grain == "" || grain == aggregate.SpeedGrainAll {
			grain, _ = derive.PickGrain(cands)
		}
		w.Header().Set("X-Snapshot-At", at.UTC().Format(time.RFC3339Nano))
		_ = json.NewEncoder(w).Encode(perfEnvelope(r, f, scope, res, at, grain, n, t, "ttft"))
	}
}

// servePerformanceProviders answers analysis D from the durable upstream
// generations log. No evidence scan. A missing log yields the structured
// not_fetched section (same shape the CLI emits), never 404/500.
func servePerformanceProviders(durableDir, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		f, era, filters, scope, err := parsePerformanceWebQuery(r, true, tagsPath, time.Now().UTC())
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		gens := provider.ReadGenerationsLog(durableDir)
		p := aggregate.BuildProvidersSection(gens, era, filters)
		n := 0
		if p.Switching != nil {
			n = int(p.Switching.Sessions)
		}
		env := perfEnvelope(r, f, scope, local.Result{}, time.Now().UTC(), aggregate.SpeedGrainUpstream, n, p, "providers")
		env.NUnit = "sessions"
		_ = json.NewEncoder(w).Encode(env)
	}
}

// servePerformanceMatrix answers analysis E from the durable upstream
// timing + generations logs. No evidence scan. A missing timing log
// yields the structured not_fetched section (same shape the CLI emits).
func servePerformanceMatrix(durableDir, tagsPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		f, era, filters, scope, err := parsePerformanceWebQuery(r, true, tagsPath, time.Now().UTC())
		if err != nil {
			writePerformanceError(w, err)
			return
		}
		timing := provider.ReadTimingLog(durableDir)
		gens := provider.ReadGenerationsLog(durableDir)
		m := aggregate.BuildMatrixSection(timing, gens, era, filters)
		env := perfEnvelope(r, f, scope, local.Result{}, time.Now().UTC(), aggregate.SpeedGrainUpstream, len(m.Cells), m, "matrix")
		env.NUnit = "cells"
		_ = json.NewEncoder(w).Encode(env)
	}
}

// registerPerformanceRoutes wires the Performance API onto mux and returns
// the shared snapshot cache (one scan serves speed+context+ttft, backed by
// a private cache dir under the server's durable dir) so the server can
// warm it in the background — the same pattern as Explore.
func registerPerformanceRoutes(mux *http.ServeMux, cache *exploreSnapshotCache, durableDir, tagsPath string) {
	mux.HandleFunc("/api/v1/performance/speed", servePerformanceSpeed(cache, tagsPath))
	mux.HandleFunc("/api/v1/performance/context", servePerformanceContext(cache, tagsPath))
	mux.HandleFunc("/api/v1/performance/ttft", servePerformanceTTFT(cache, tagsPath))
	mux.HandleFunc("/api/v1/performance/providers", servePerformanceProviders(durableDir, tagsPath))
	mux.HandleFunc("/api/v1/performance/matrix", servePerformanceMatrix(durableDir, tagsPath))
}
