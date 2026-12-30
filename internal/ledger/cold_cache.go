package ledger

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

const (
	// DefaultColdCacheTTLMS is the default cache TTL threshold (4m30s) used for cold-cache root-cause attribution.
	DefaultColdCacheTTLMS int64 = 270 * 1000
	// DefaultColdCacheMinWarmTokens is the minimum warm token threshold (2000) for cold-cache transition detection.
	DefaultColdCacheMinWarmTokens int64 = 2000
	// DefaultColdCacheTop is the default limit for top offending sessions and workspaces.
	DefaultColdCacheTop = 10

	coldCacheHumanIdleFallbackMS int64 = 15 * 60 * 1000
	coldCachePicoPerUSD                = 1_000_000_000_000
)

// Cold-cache root causes in strict classification priority order.
const (
	CauseModelSwitch       = "model_switch"
	CauseProviderRetry     = "provider_retry_storm"
	CauseLocalBuildOrTest  = "local_build_or_test"
	CauseContextCompaction = "context_compaction"
	CauseHumanIdle         = "human_idle"
	CauseUnknown           = "unknown"
)

var coldCacheCauseOrder = []string{
	CauseModelSwitch,
	CauseProviderRetry,
	CauseLocalBuildOrTest,
	CauseContextCompaction,
	CauseHumanIdle,
	CauseUnknown,
}

// ColdCacheOptions configures ColdCacheAttribution.
type ColdCacheOptions struct {
	SinceMS       int64
	UntilMS       int64
	TTLMS         int64
	MinWarmTokens int64
	Top           int
	Provider      string
}

// ColdCacheCauseSummary aggregates cold-cache events and rebuild cost for one root cause.
type ColdCacheCauseSummary struct {
	Cause           string  `json:"cause"`
	Events          int     `json:"events"`
	SharePct        float64 `json:"share_pct"`
	RebuildCostPico int64   `json:"rebuild_cost_pico"`
	RebuildCostUSD  float64 `json:"rebuild_cost_usd"`
	UnpricedEvents  int     `json:"unpriced_events"`
}

// ColdCacheSessionSummary aggregates cold-cache impact for one session.
type ColdCacheSessionSummary struct {
	SessionID       string  `json:"session_id"`
	Harness         string  `json:"harness"`
	Workspace       string  `json:"workspace"`
	Events          int     `json:"events"`
	RebuildCostPico int64   `json:"rebuild_cost_pico"`
	RebuildCostUSD  float64 `json:"rebuild_cost_usd"`
	UnpricedEvents  int     `json:"unpriced_events"`
	TopCause        string  `json:"top_cause"`
}

// ColdCacheWorkspaceSummary aggregates cold-cache impact for one workspace.
type ColdCacheWorkspaceSummary struct {
	Workspace       string  `json:"workspace"`
	Events          int     `json:"events"`
	RebuildCostPico int64   `json:"rebuild_cost_pico"`
	RebuildCostUSD  float64 `json:"rebuild_cost_usd"`
	UnpricedEvents  int     `json:"unpriced_events"`
	TopCause        string  `json:"top_cause"`
}

// ColdCacheEvent is one detected cold-cache transition with its root cause and rebuild cost.
type ColdCacheEvent struct {
	FactID            int64   `json:"fact_id"`
	PrevFactID        int64   `json:"prev_fact_id"`
	Harness           string  `json:"harness"`
	SessionID         string  `json:"session_id"`
	Workspace         string  `json:"workspace"`
	AtMS              int64   `json:"at_ms"`
	GapMS             int64   `json:"gap_ms"`
	PrevModel         string  `json:"prev_model"`
	CurrModel         string  `json:"curr_model"`
	PrevProvider      string  `json:"prev_provider"`
	CurrProvider      string  `json:"curr_provider"`
	PrevWarmTokens    int64   `json:"prev_warm_tokens"`
	CurrCacheRead     int64   `json:"curr_cache_read"`
	CurrCacheWrite    int64   `json:"curr_cache_write"`
	CurrInput         int64   `json:"curr_input"`
	Cause             string  `json:"cause"`
	RebuildCostPico   int64   `json:"rebuild_cost_pico"`
	RebuildCostUSD    float64 `json:"rebuild_cost_usd"`
	RebuildCostPriced bool    `json:"rebuild_cost_priced"`
}

// ColdCacheReport summarizes cold-cache transitions, root causes, rebuild costs, and top offenders.
type ColdCacheReport struct {
	SinceMS         int64                       `json:"since_ms"`
	UntilMS         int64                       `json:"until_ms"`
	TTLMS           int64                       `json:"ttl_ms"`
	MinWarmTokens   int64                       `json:"min_warm_tokens"`
	Events          int                         `json:"events"`
	RebuildCostPico int64                       `json:"rebuild_cost_pico"`
	RebuildCostUSD  float64                     `json:"rebuild_cost_usd"`
	UnpricedEvents  int                         `json:"unpriced_events"`
	ByCause         []ColdCacheCauseSummary     `json:"by_cause"`
	TopSessions     []ColdCacheSessionSummary   `json:"top_sessions"`
	TopWorkspaces   []ColdCacheWorkspaceSummary `json:"top_workspaces"`
	RecentEvents    []ColdCacheEvent            `json:"recent_events,omitempty"`
}

// ColdCacheAttribution detects cold-cache transitions in facts+runs, prices incremental
// rebuild cost via price.Catalog, and classifies each event into one root cause.
func (s *Store) ColdCacheAttribution(ctx context.Context, opts ColdCacheOptions) (ColdCacheReport, error) {
	return coldCacheAttribution(ctx, s.db, s.cat, opts)
}

// ColdCacheAttribution detects cold-cache transitions in facts+runs, prices incremental
// rebuild cost via price.Catalog, and classifies each event into one root cause.
func (r *Reader) ColdCacheAttribution(ctx context.Context, opts ColdCacheOptions) (ColdCacheReport, error) {
	return coldCacheAttribution(ctx, r.db, r.cat, opts)
}

type coldCacheFactRow struct {
	factID        int64
	runID         int64
	harness       string
	responseKind  string
	sessionID     string
	workspace     string
	atMS          int64
	model         string
	wireModel     string
	tier          string
	bedrock       int
	otherProvider string
	input         int64
	cacheRead     int64
	cw5m          sql.NullInt64
	cw1h          sql.NullInt64
	cwUnsplit     sql.NullInt64
	wireProvider  string
}

func (f coldCacheFactRow) cacheWrite() int64 {
	var total int64
	if f.cw5m.Valid {
		total += f.cw5m.Int64
	}
	if f.cw1h.Valid {
		total += f.cw1h.Int64
	}
	if !f.cw5m.Valid && !f.cw1h.Valid && f.cwUnsplit.Valid {
		total += f.cwUnsplit.Int64
	}
	return total
}

func (f coldCacheFactRow) promptTotal() int64 {
	return f.input + f.cacheRead + f.cacheWrite()
}

func (f coldCacheFactRow) warmTokens() int64 {
	return max64(f.cacheRead, f.cacheWrite())
}

func (f coldCacheFactRow) effectiveProvider() string {
	return effectiveFactProvider(f.wireProvider, f.bedrock, f.otherProvider, f.harness)
}

type coldCacheWireRow struct {
	eventID       string
	atMS          int64
	durationMS    sql.NullInt64
	httpStatus    int
	agent         string
	matchedFactID sql.NullInt64
}

func coldCacheAttribution(ctx context.Context, db *sql.DB, cat *price.Catalog, opts ColdCacheOptions) (ColdCacheReport, error) {
	if opts.TTLMS <= 0 {
		opts.TTLMS = DefaultColdCacheTTLMS
	}
	if opts.MinWarmTokens <= 0 {
		opts.MinWarmTokens = DefaultColdCacheMinWarmTokens
	}
	if opts.Top <= 0 {
		opts.Top = DefaultColdCacheTop
	}

	report := ColdCacheReport{
		SinceMS:       opts.SinceMS,
		UntilMS:       opts.UntilMS,
		TTLMS:         opts.TTLMS,
		MinWarmTokens: opts.MinWarmTokens,
		ByCause:       []ColdCacheCauseSummary{},
		TopSessions:   []ColdCacheSessionSummary{},
		TopWorkspaces: []ColdCacheWorkspaceSummary{},
	}

	hasWireTable, err := ledgerTableExists(ctx, db, "wire_events")
	if err != nil {
		return report, err
	}

	facts, err := loadColdCacheFacts(ctx, db, opts, hasWireTable)
	if err != nil {
		return report, err
	}
	if len(facts) < 2 {
		return report, nil
	}

	// Detect candidate cold-cache transitions first so we only load wire/resource
	// context when at least one transition exists.
	type transition struct {
		prev coldCacheFactRow
		curr coldCacheFactRow
	}
	var transitions []transition
	var prev *coldCacheFactRow
	for i := range facts {
		curr := &facts[i]
		if !isCacheRetentionAssistantTurn(curr.harness, curr.responseKind) {
			prev = nil
			continue
		}
		if prev == nil || prev.runID != curr.runID {
			prev = curr
			continue
		}
		if opts.Provider != "" {
			if !strings.EqualFold(curr.effectiveProvider(), opts.Provider) {
				prev = curr
				continue
			}
		}
		prevWarm := prev.warmTokens()
		if prevWarm < opts.MinWarmTokens {
			prev = curr
			continue
		}
		// curr.cache_read < 0.25 * prev.warm_tokens  <=>  4 * curr.cache_read < prev.warm_tokens
		if 4*curr.cacheRead >= prevWarm {
			prev = curr
			continue
		}
		currCW := curr.cacheWrite()
		if currCW < opts.MinWarmTokens && curr.input < opts.MinWarmTokens {
			prev = curr
			continue
		}
		transitions = append(transitions, transition{prev: *prev, curr: *curr})
		prev = curr
	}
	if len(transitions) == 0 {
		return report, nil
	}

	minAt := transitions[0].prev.atMS
	maxAt := transitions[0].curr.atMS
	for _, tr := range transitions[1:] {
		if tr.prev.atMS < minAt {
			minAt = tr.prev.atMS
		}
		if tr.curr.atMS > maxAt {
			maxAt = tr.curr.atMS
		}
	}

	var wireRows []coldCacheWireRow
	if hasWireTable {
		wireRows, err = loadColdCacheWireEvents(ctx, db, minAt, maxAt)
		if err != nil {
			return report, err
		}
	}

	samples, err := queryResourceSamples(ctx, db, ResourceSampleQuery{
		SinceMS: minAt,
		UntilMS: maxAt + 1,
	})
	if err != nil {
		return report, err
	}

	causeTotals := make(map[string]*ColdCacheCauseSummary, len(coldCacheCauseOrder))
	for _, c := range coldCacheCauseOrder {
		causeTotals[c] = &ColdCacheCauseSummary{Cause: c}
	}

	type sessionAcc struct {
		summary     ColdCacheSessionSummary
		causeCounts map[string]int
		causeCost   map[string]int64
	}
	type workspaceAcc struct {
		summary     ColdCacheWorkspaceSummary
		causeCounts map[string]int
		causeCost   map[string]int64
	}
	sessionMap := make(map[string]*sessionAcc)
	workspaceMap := make(map[string]*workspaceAcc)

	events := make([]ColdCacheEvent, 0, len(transitions))
	for _, tr := range transitions {
		prev, curr := tr.prev, tr.curr
		gapMS := max64(0, curr.atMS-prev.atMS)
		cause := classifyColdCacheCause(prev, curr, gapMS, opts.TTLMS, wireRows, samples)
		rebuildPico, priced := priceColdCacheRebuild(cat, curr, opts.MinWarmTokens)

		ev := ColdCacheEvent{
			FactID:            curr.factID,
			PrevFactID:        prev.factID,
			Harness:           curr.harness,
			SessionID:         curr.sessionID,
			Workspace:         curr.workspace,
			AtMS:              curr.atMS,
			GapMS:             gapMS,
			PrevModel:         prev.model,
			CurrModel:         curr.model,
			PrevProvider:      prev.effectiveProvider(),
			CurrProvider:      curr.effectiveProvider(),
			PrevWarmTokens:    prev.warmTokens(),
			CurrCacheRead:     curr.cacheRead,
			CurrCacheWrite:    curr.cacheWrite(),
			CurrInput:         curr.input,
			Cause:             cause,
			RebuildCostPico:   rebuildPico,
			RebuildCostUSD:    float64(rebuildPico) / coldCachePicoPerUSD,
			RebuildCostPriced: priced,
		}
		events = append(events, ev)

		report.Events++
		report.RebuildCostPico += rebuildPico
		if !priced {
			report.UnpricedEvents++
		}

		cs := causeTotals[cause]
		cs.Events++
		cs.RebuildCostPico += rebuildPico
		if !priced {
			cs.UnpricedEvents++
		}

		sKey := curr.harness + "\x00" + curr.sessionID
		sa, ok := sessionMap[sKey]
		if !ok {
			sa = &sessionAcc{
				summary: ColdCacheSessionSummary{
					SessionID: curr.sessionID,
					Harness:   curr.harness,
					Workspace: curr.workspace,
				},
				causeCounts: make(map[string]int),
				causeCost:   make(map[string]int64),
			}
			sessionMap[sKey] = sa
		}
		sa.summary.Events++
		sa.summary.RebuildCostPico += rebuildPico
		if !priced {
			sa.summary.UnpricedEvents++
		}
		sa.causeCounts[cause]++
		sa.causeCost[cause] += rebuildPico

		wa, ok := workspaceMap[curr.workspace]
		if !ok {
			wa = &workspaceAcc{
				summary: ColdCacheWorkspaceSummary{
					Workspace: curr.workspace,
				},
				causeCounts: make(map[string]int),
				causeCost:   make(map[string]int64),
			}
			workspaceMap[curr.workspace] = wa
		}
		wa.summary.Events++
		wa.summary.RebuildCostPico += rebuildPico
		if !priced {
			wa.summary.UnpricedEvents++
		}
		wa.causeCounts[cause]++
		wa.causeCost[cause] += rebuildPico
	}

	report.RebuildCostUSD = float64(report.RebuildCostPico) / coldCachePicoPerUSD

	byCause := make([]ColdCacheCauseSummary, 0, len(coldCacheCauseOrder))
	for _, c := range coldCacheCauseOrder {
		cs := causeTotals[c]
		cs.SharePct = float64(cs.Events) * 100.0 / float64(report.Events)
		cs.RebuildCostUSD = float64(cs.RebuildCostPico) / coldCachePicoPerUSD
		byCause = append(byCause, *cs)
	}
	report.ByCause = byCause

	topSessions := make([]ColdCacheSessionSummary, 0, len(sessionMap))
	for _, sa := range sessionMap {
		sa.summary.RebuildCostUSD = float64(sa.summary.RebuildCostPico) / coldCachePicoPerUSD
		sa.summary.TopCause = pickTopCause(sa.causeCounts, sa.causeCost)
		topSessions = append(topSessions, sa.summary)
	}
	sort.Slice(topSessions, func(i, j int) bool {
		if topSessions[i].RebuildCostPico != topSessions[j].RebuildCostPico {
			return topSessions[i].RebuildCostPico > topSessions[j].RebuildCostPico
		}
		if topSessions[i].Events != topSessions[j].Events {
			return topSessions[i].Events > topSessions[j].Events
		}
		if topSessions[i].Harness != topSessions[j].Harness {
			return topSessions[i].Harness < topSessions[j].Harness
		}
		return topSessions[i].SessionID < topSessions[j].SessionID
	})
	if len(topSessions) > opts.Top {
		topSessions = topSessions[:opts.Top]
	}
	report.TopSessions = topSessions

	topWorkspaces := make([]ColdCacheWorkspaceSummary, 0, len(workspaceMap))
	for _, wa := range workspaceMap {
		wa.summary.RebuildCostUSD = float64(wa.summary.RebuildCostPico) / coldCachePicoPerUSD
		wa.summary.TopCause = pickTopCause(wa.causeCounts, wa.causeCost)
		topWorkspaces = append(topWorkspaces, wa.summary)
	}
	sort.Slice(topWorkspaces, func(i, j int) bool {
		if topWorkspaces[i].RebuildCostPico != topWorkspaces[j].RebuildCostPico {
			return topWorkspaces[i].RebuildCostPico > topWorkspaces[j].RebuildCostPico
		}
		if topWorkspaces[i].Events != topWorkspaces[j].Events {
			return topWorkspaces[i].Events > topWorkspaces[j].Events
		}
		return topWorkspaces[i].Workspace < topWorkspaces[j].Workspace
	})
	if len(topWorkspaces) > opts.Top {
		topWorkspaces = topWorkspaces[:opts.Top]
	}
	report.TopWorkspaces = topWorkspaces

	sort.Slice(events, func(i, j int) bool {
		if events[i].AtMS != events[j].AtMS {
			return events[i].AtMS > events[j].AtMS
		}
		return events[i].FactID > events[j].FactID
	})
	if len(events) > opts.Top {
		events = events[:opts.Top]
	}
	report.RecentEvents = events

	return report, nil
}

func classifyColdCacheCause(
	prev, curr coldCacheFactRow,
	gapMS, ttlMS int64,
	wireRows []coldCacheWireRow,
	samples []ResourceSample,
) string {
	// Priority 1: model_switch
	prevProv := prev.effectiveProvider()
	currProv := curr.effectiveProvider()
	if curr.model != prev.model || (prevProv != "" && currProv != "" && prevProv != currProv) {
		return CauseModelSwitch
	}

	// Priority 2: provider_retry_storm
	if hasProviderRetryStorm(prev.atMS, curr.atMS, gapMS, curr.harness, curr.factID, wireRows) {
		return CauseProviderRetry
	}

	// Priority 3: local_build_or_test (requires gap >= ttl_ms and resource samples above compute threshold)
	chosenSamples := selectColdCacheSamples(prev.atMS, curr.atMS, curr.harness, samples)
	if gapMS >= ttlMS && len(chosenSamples) > 0 && samplesShowBuildOrTest(chosenSamples) {
		return CauseLocalBuildOrTest
	}

	// Priority 4: context_compaction (gap < ttl_ms and >= 30% prompt size drop)
	if gapMS < ttlMS && curr.promptTotal()*100 <= prev.promptTotal()*70 {
		return CauseContextCompaction
	}

	// Priority 5: human_idle
	if gapMS >= ttlMS {
		if len(chosenSamples) > 0 {
			// Samples exist in [prev.at_ms, curr.at_ms] and were below compute thresholds.
			return CauseHumanIdle
		}
		if gapMS >= coldCacheHumanIdleFallbackMS {
			return CauseHumanIdle
		}
	}

	// Priority 6: unknown
	return CauseUnknown
}

func hasProviderRetryStorm(prevAtMS, currAtMS, gapMS int64, harness string, currFactID int64, wireRows []coldCacheWireRow) bool {
	for _, w := range wireRows {
		if w.atMS < prevAtMS || w.atMS > currAtMS {
			continue
		}
		matchedCurr := w.matchedFactID.Valid && w.matchedFactID.Int64 == currFactID
		matchedAgent := w.agent != "" && strings.EqualFold(w.agent, harness)
		if !matchedCurr && !matchedAgent {
			continue
		}
		if w.httpStatus == 429 || (w.httpStatus >= 500 && w.httpStatus < 600) {
			return true
		}
		if gapMS >= 30_000 && w.durationMS.Valid && float64(w.durationMS.Int64) >= 0.5*float64(gapMS) {
			return true
		}
	}
	return false
}

func selectColdCacheSamples(prevAtMS, currAtMS int64, harness string, samples []ResourceSample) []ResourceSample {
	var specific []ResourceSample
	var hostFallback []ResourceSample
	for _, s := range samples {
		if s.AtMS < prevAtMS || s.AtMS > currAtMS {
			continue
		}
		switch s.Scope {
		case ResourceScopeJail:
			specific = append(specific, s)
		case ResourceScopeAgent:
			if harness == "" || strings.EqualFold(s.ScopeID, harness) {
				specific = append(specific, s)
			}
		case ResourceScopeHost:
			hostFallback = append(hostFallback, s)
		}
	}
	if len(specific) > 0 {
		return specific
	}
	return hostFallback
}

func samplesShowBuildOrTest(samples []ResourceSample) bool {
	if len(samples) == 0 {
		return false
	}
	var sumCPU float64
	var maxCPU float64
	var sumGPU float64
	var gpuCount int
	for _, s := range samples {
		sumCPU += s.CPUPct
		if s.CPUPct > maxCPU {
			maxCPU = s.CPUPct
		}
		if s.GPUUtilPct != nil {
			sumGPU += *s.GPUUtilPct
			gpuCount++
		}
	}
	avgCPU := sumCPU / float64(len(samples))
	if avgCPU >= 50.0 || maxCPU >= 100.0 {
		return true
	}
	if gpuCount > 0 && (sumGPU/float64(gpuCount)) >= 25.0 {
		return true
	}
	return false
}

func priceColdCacheRebuild(cat *price.Catalog, curr coldCacheFactRow, minWarmTokens int64) (int64, bool) {
	if cat == nil {
		return 0, false
	}
	at := time.UnixMilli(curr.atMS).UTC()
	zero := int64(0)

	actualIn := curr.input
	actualCR := curr.cacheRead
	actualCW5m := nullIntPtr(curr.cw5m)
	actualCW1h := nullIntPtr(curr.cw1h)
	var actualCWUnsplit *int64
	if !curr.cw5m.Valid && !curr.cw1h.Valid && curr.cwUnsplit.Valid {
		v := curr.cwUnsplit.Int64
		actualCWUnsplit = &v
	}

	actualReq := price.Request{
		Model:     curr.model,
		WireModel: curr.wireModel,
		Tier:      curr.tier,
		At:        at,
		HasTime:   true,
		Tokens: price.Tokens{
			Input:             &actualIn,
			Output:            &zero,
			CacheRead:         &actualCR,
			CacheWrite5m:      actualCW5m,
			CacheWrite1h:      actualCW1h,
			CacheWriteUnsplit: actualCWUnsplit,
		},
		UnsplitDuration: unsplitDuration(curr.harness),
	}

	warmIn := curr.input
	warmCR := curr.cacheRead
	warmCW5m := actualCW5m
	warmCW1h := actualCW1h
	warmCWUnsplit := actualCWUnsplit
	currCW := curr.cacheWrite()
	if currCW >= minWarmTokens {
		warmCR += currCW
		if warmCW5m != nil {
			z := int64(0)
			warmCW5m = &z
		}
		if warmCW1h != nil {
			z := int64(0)
			warmCW1h = &z
		}
		if warmCWUnsplit != nil {
			z := int64(0)
			warmCWUnsplit = &z
		}
	} else {
		warmCR += curr.input
		warmIn = 0
	}

	warmReq := price.Request{
		Model:     curr.model,
		WireModel: curr.wireModel,
		Tier:      curr.tier,
		At:        at,
		HasTime:   true,
		Tokens: price.Tokens{
			Input:             &warmIn,
			Output:            &zero,
			CacheRead:         &warmCR,
			CacheWrite5m:      warmCW5m,
			CacheWrite1h:      warmCW1h,
			CacheWriteUnsplit: warmCWUnsplit,
		},
		UnsplitDuration: unsplitDuration(curr.harness),
	}

	actualRes := pricePromptRequest(cat, curr, actualReq)
	warmRes := pricePromptRequest(cat, curr, warmReq)
	if !actualRes.Priced || !warmRes.Priced {
		return 0, false
	}
	return max64(0, actualRes.CostPico-warmRes.CostPico), true
}

func pricePromptRequest(cat *price.Catalog, curr coldCacheFactRow, req price.Request) price.Result {
	ch := channelOf(curr.harness, curr.bedrock != 0, curr.otherProvider)
	if ch == chanMetered {
		req.Tier = inferredTier(curr.harness, curr.model, req.Tier, req.At, req.HasTime)
		return cat.Price(req)
	}
	if route, ok := perTokenProviders[curr.otherProvider]; ok {
		return cat.PriceRoute(route, req)
	}
	if curr.otherProvider != "" && curr.otherProvider != "?" {
		return cat.PriceRoute(curr.otherProvider, req)
	}
	return price.Result{Priced: false, Reason: "subscription-unpriced"}
}

func pickTopCause(counts map[string]int, costs map[string]int64) string {
	best := ""
	bestCount := -1
	var bestCost int64 = -1
	for _, c := range coldCacheCauseOrder {
		cnt := counts[c]
		if cnt == 0 {
			continue
		}
		cost := costs[c]
		if cnt > bestCount || (cnt == bestCount && cost > bestCost) {
			best = c
			bestCount = cnt
			bestCost = cost
		}
	}
	return best
}

func ledgerTableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func loadColdCacheFacts(ctx context.Context, db *sql.DB, opts ColdCacheOptions, hasWireTable bool) ([]coldCacheFactRow, error) {
	conds := []string{"f.terminal = 1", "f.at_ms IS NOT NULL"}
	var args []any
	if opts.SinceMS > 0 {
		conds = append(conds, "f.at_ms >= ?")
		args = append(args, opts.SinceMS)
	}
	if opts.UntilMS > 0 {
		conds = append(conds, "f.at_ms < ?")
		args = append(args, opts.UntilMS)
	}
	where := strings.Join(conds, " AND ")

	var query string
	if hasWireTable {
		query = fmt.Sprintf(`SELECT
  f.id, f.run_id, f.harness, f.response_kind, r.session_id, f.workspace, f.at_ms,
  f.model, f.wire_model, f.tier, f.bedrock, f.other_provider,
  COALESCE(f.input, 0), COALESCE(f.cache_read, 0),
  f.cw5m, f.cw1h, f.cw_unsplit,
  COALESCE((
    SELECT w.provider FROM wire_events w
    WHERE w.matched_fact_id = f.id AND w.provider != ''
    ORDER BY w.at_ms ASC, w.event_id ASC
    LIMIT 1
  ), '')
FROM facts f
JOIN runs r ON r.id = f.run_id
WHERE %s
ORDER BY f.run_id ASC, f.at_ms ASC, f.id ASC`, where)
	} else {
		query = fmt.Sprintf(`SELECT
  f.id, f.run_id, f.harness, f.response_kind, r.session_id, f.workspace, f.at_ms,
  f.model, f.wire_model, f.tier, f.bedrock, f.other_provider,
  COALESCE(f.input, 0), COALESCE(f.cache_read, 0),
  f.cw5m, f.cw1h, f.cw_unsplit,
  ''
FROM facts f
JOIN runs r ON r.id = f.run_id
WHERE %s
ORDER BY f.run_id ASC, f.at_ms ASC, f.id ASC`, where)
	}

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []coldCacheFactRow
	for rows.Next() {
		var r coldCacheFactRow
		if err := rows.Scan(
			&r.factID,
			&r.runID,
			&r.harness,
			&r.responseKind,
			&r.sessionID,
			&r.workspace,
			&r.atMS,
			&r.model,
			&r.wireModel,
			&r.tier,
			&r.bedrock,
			&r.otherProvider,
			&r.input,
			&r.cacheRead,
			&r.cw5m,
			&r.cw1h,
			&r.cwUnsplit,
			&r.wireProvider,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func loadColdCacheWireEvents(ctx context.Context, db *sql.DB, minAtMS, maxAtMS int64) ([]coldCacheWireRow, error) {
	rows, err := db.QueryContext(ctx, `SELECT
  event_id, at_ms, duration_ms, http_status, agent, matched_fact_id
FROM wire_events
WHERE at_ms >= ? AND at_ms <= ?
ORDER BY at_ms ASC, event_id ASC`, minAtMS, maxAtMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []coldCacheWireRow
	for rows.Next() {
		var r coldCacheWireRow
		if err := rows.Scan(&r.eventID, &r.atMS, &r.durationMS, &r.httpStatus, &r.agent, &r.matchedFactID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
