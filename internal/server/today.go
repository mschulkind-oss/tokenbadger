package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

const (
	TodayDefaultTop    = 12
	TodaySeriesColumns = "billedCostUSD,billedUnpriced,responses,subscriptionResponses,subscriptionWeeklyPercent,subscriptionWeeklyUnweighted,subscriptionFiveHourPercent,subscriptionPlanListUSD,subscriptionPlanUnpriced"
)

// TodaySeriesPair holds the dual-query today series (projects and models)
// pinned to a single ledger generation when Settled is true.
type TodaySeriesPair struct {
	Projects   wire.Series
	Models     wire.Series
	Generation int64
	Settled    bool
}

// TodayBriefData carries the Brief events and peak concurrency for Today.
type TodayBriefData struct {
	Events          []derive.BriefEvent     `json:"events"`
	EventsOmitted   []derive.BriefOmission  `json:"events_omitted"`
	PeakConcurrency *derive.PeakConcurrency `json:"peak_concurrency,omitempty"`
	Warnings        []serve.Warning         `json:"-"`
	Partial         bool                    `json:"-"`
}

// TodaySummary is the single-line KPI strip for the Today view.
type TodaySummary struct {
	BilledUSD             float64 `json:"billed_usd"`
	LastHourUSD           float64 `json:"last_hour_usd"`
	MeteredUSD            float64 `json:"metered_usd"`
	CopilotUSD            float64 `json:"copilot_usd"`
	PlanWeeklyPct         float64 `json:"plan_weekly_pct"`
	PlanListUSD           float64 `json:"plan_list_usd"`
	Responses             int64   `json:"responses"`
	UnpricedResponses     int64   `json:"unpriced_responses"`
	PlanUnpricedResponses int64   `json:"plan_unpriced_responses"`
	ActiveAgents          int     `json:"active_agents"`
	Mode                  string  `json:"mode"`
	LedgerGeneration      int64   `json:"ledger_generation"`
	GenerationSettled     bool    `json:"generation_settled"`
}

// TodayProjectRow is one row in the Today By-project table.
type TodayProjectRow struct {
	Project           string    `json:"project"`
	TodayUSD          float64   `json:"today_usd"`
	LastHourUSD       float64   `json:"last_hour_usd"`
	SharePct          float64   `json:"share_pct"`
	WeeklyPct         float64   `json:"weekly_pct"`
	PlanListUSD       float64   `json:"plan_list_usd"`
	Responses         int64     `json:"responses"`
	UnpricedResponses int64     `json:"unpriced_responses"`
	HourlyUSD         []float64 `json:"hourly_usd"`
	HourlyWeeklyPct   []float64 `json:"hourly_weekly_pct"`
}

// TodayProjectTable is the ranked project table with top-12 folding and TOTAL.
type TodayProjectTable struct {
	Rows        []TodayProjectRow `json:"rows"`
	FoldedCount int               `json:"folded_count,omitempty"`
	More        *TodayProjectRow  `json:"more,omitempty"`
	Total       TodayProjectRow   `json:"total"`
}

// TodayModelRow is one row in the Today Billed-by-model table.
type TodayModelRow struct {
	Model             string    `json:"model"`
	Channel           string    `json:"channel"`
	TodayUSD          float64   `json:"today_usd"`
	LastHourUSD       float64   `json:"last_hour_usd"`
	SharePct          float64   `json:"share_pct"`
	Responses         int64     `json:"responses"`
	UnpricedResponses int64     `json:"unpriced_responses"`
	HourlyUSD         []float64 `json:"hourly_usd"`
}

// TodayPlanModelRow is one row in the Today Plan-by-model table.
type TodayPlanModelRow struct {
	Model                 string    `json:"model"`
	WeeklyPct             float64   `json:"weekly_pct"`
	LastHourWeeklyPct     float64   `json:"last_hour_weekly_pct"`
	LastFiveHoursPct      float64   `json:"last_five_hours_pct"`
	PlanListUSD           float64   `json:"plan_list_usd"`
	SharePct              float64   `json:"share_pct"`
	Responses             int64     `json:"responses"`
	PlanUnpricedResponses int64     `json:"plan_unpriced_responses"`
	UnweightedResponses   int64     `json:"unweighted_responses"`
	HourlyWeeklyPct       []float64 `json:"hourly_weekly_pct"`
}

// TodayQuotaWindow is one observed quota window on the Today quota strip.
type TodayQuotaWindow struct {
	ID                 string     `json:"id"`
	UtilizationPercent *float64   `json:"utilization_percent"`
	ResetsAt           *time.Time `json:"resets_at,omitempty"`
}

// TodayQuotaAccount is one deduplicated observed provider account.
type TodayQuotaAccount struct {
	Provider     string             `json:"provider"`
	AccountLabel string             `json:"account_label,omitempty"`
	Status       string             `json:"status"`
	ObservedAt   time.Time          `json:"observed_at"`
	Windows      []TodayQuotaWindow `json:"windows"`
}

// TodayPayload is the unified /api/v1/today response data inside serve.Envelope.
type TodayPayload struct {
	Summary      TodaySummary        `json:"summary"`
	Projects     TodayProjectTable   `json:"projects"`
	BilledModels []TodayModelRow     `json:"billed_models"`
	PlanModels   []TodayPlanModelRow `json:"plan_models"`
	Brief        TodayBriefData      `json:"brief"`
	Quota        []TodayQuotaAccount `json:"quota"`
}

// QueryTodaySeries runs the dual-query (workspace,channel and model,channel)
// today series queries against reader, retrying up to 3 times on ledger
// generation skew so both tables come from one ledger generation.
func QueryTodaySeries(
	ctx context.Context,
	reader wire.Reader,
	parseSeries func(url.Values, time.Time) (wire.SeriesQuery, error),
	now time.Time,
	zone string,
	loc *time.Location,
) (TodaySeriesPair, error) {
	return queryTodaySeries(ctx, reader, parseSeries, now, zone, loc, uistate.Scope{Range: uistate.RangeToday})
}

func queryTodaySeries(
	ctx context.Context,
	reader wire.Reader,
	parseSeries func(url.Values, time.Time) (wire.SeriesQuery, error),
	now time.Time,
	zone string,
	loc *time.Location,
	scope uistate.Scope,
) (TodaySeriesPair, error) {
	if parseSeries == nil {
		parseSeries = wire.ParseSeries
	}
	if loc == nil {
		loc = time.UTC
	}
	anchor := now
	if !scope.AsOf.IsZero() {
		anchor = scope.AsOf
	}
	local := anchor.In(loc)
	from := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	switch scope.Range {
	case uistate.Range8h:
		from = anchor.Add(-8 * time.Hour)
	case uistate.Range24h:
		from = anchor.Add(-24 * time.Hour)
	case uistate.RangeCustom:
		if !scope.Since.IsZero() {
			from = scope.Since
		}
	}
	groupings := []string{"workspace,channel", "model,channel"}
	queries := make([]wire.SeriesQuery, len(groupings))
	for i, groupBy := range groupings {
		values := url.Values{
			"from":     {from.Format(time.RFC3339)},
			"bucket":   {"15min"},
			"timezone": {zone},
			"groupBy":  {groupBy},
			"layout":   {"columns"},
			"columns":  {TodaySeriesColumns},
		}
		if !scope.AsOf.IsZero() {
			values.Set("to", anchor.UTC().Format(time.RFC3339))
		}
		if len(scope.Models) == 1 {
			values.Set("model", scope.Models[0])
		}
		if len(scope.Harnesses) == 1 {
			values.Set("harness", scope.Harnesses[0])
		}
		var err error
		if queries[i], err = parseSeries(values, anchor); err != nil {
			return TodaySeriesPair{}, err
		}
	}
	answers := make([]wire.Series, len(queries))
	settled := false
	for attempt := 0; attempt < 3 && !settled; attempt++ {
		for i, q := range queries {
			var err error
			if answers[i], err = reader.Series(ctx, q); err != nil {
				return TodaySeriesPair{}, err
			}
		}
		settled = answers[0].Generation == answers[1].Generation
	}
	return TodaySeriesPair{
		Projects:   answers[0],
		Models:     answers[1],
		Generation: answers[0].Generation,
		Settled:    settled,
	}, nil
}

func (h *handler) v1Today(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q["repo"]) == 0 && len(q["project"]) > 0 {
		q["repo"] = q["project"]
	}
	if strings.TrimSpace(q.Get("range")) == "" {
		q.Set("range", uistate.RangeToday)
	}
	scope, err := uistate.ParseQuery(q)
	if err != nil {
		safeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.config.Ledger == nil {
		safeError(w, http.StatusServiceUnavailable, "ledger-unavailable")
		return
	}

	zone := q.Get("timezone")
	if zone == "" {
		zone = h.config.LedgerZone
	}
	if zone == "" {
		zone = config.DefaultTimezone
	}
	loc, err := config.Zone(zone)
	if err != nil {
		safeError(w, http.StatusBadRequest, "invalid-timezone")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), h.queryTimeout())
	defer cancel()

	appliedScope, unsupportedCount := todayAppliedScope(scope)

	now := ledgerNow()
	pair, err := queryTodaySeries(ctx, h.config.Ledger, nil, now, zone, loc, appliedScope)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			safeError(w, http.StatusGatewayTimeout, "query-timeout")
			return
		}
		ledgerError(w, err)
		return
	}

	var brief *TodayBriefData
	if h.config.TodayBrief != nil {
		brief, err = h.config.TodayBrief(ctx, appliedScope)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				safeError(w, http.StatusGatewayTimeout, "query-timeout")
				return
			}
			safeError(w, http.StatusInternalServerError, "today-brief-failed")
			return
		}
	}

	var quotaSnap *quota.Snapshot
	if h.config.QuotaSnapshot != nil {
		var qs quota.Snapshot
		if json.Unmarshal(h.config.QuotaSnapshot(), &qs) == nil {
			quotaSnap = &qs
		}
	}

	activeAgents := 0
	if !h.isOffline() {
		var snap activity.Snapshot
		if json.Unmarshal(h.hub.Current().JSON, &snap) == nil {
			for _, ws := range snap.Workspaces {
				activeAgents += len(ws.Sources)
			}
		}
	}

	payload := BuildTodayPayload(pair, loc, TodayDefaultTop, h.mode(), activeAgents, brief, quotaSnap)

	var warnings []serve.Warning
	partial := !pair.Settled || payload.Summary.UnpricedResponses > 0 || payload.Summary.PlanUnpricedResponses > 0
	if !pair.Settled {
		warnings = append(warnings, serve.Warning{
			Code:   "ledger-generation-skew",
			Source: "ledger",
			Count:  1,
		})
	}
	if unsupportedCount > 0 {
		warnings = append(warnings, serve.Warning{
			Code:   "scope-partially-applied",
			Source: "ledger",
			Count:  unsupportedCount,
		})
	}
	if brief != nil {
		warnings = append(warnings, brief.Warnings...)
		if brief.Partial {
			partial = true
		}
	}

	profile := scope.Profile
	if profile == "" {
		profile = h.requestProfile(r)
	}
	cli := "tokenbadger spend today --json"
	if profile != "" && profile != "default" {
		cli = fmt.Sprintf("tokenbadger spend today --profile %s --json", shellQuote(profile))
	}

	asOf := now.UTC()
	if !scope.AsOf.IsZero() {
		asOf = scope.AsOf.UTC()
	}

	writeEnvelope(w, serve.Build(payload, serve.Params{
		Warnings: warnings,
		Matched:  int(payload.Summary.Responses),
		Partial:  partial,
		AsOf:     asOf,
		Profile:  profile,
		Scope:    appliedScope,
		Grain:    "15min",
		N:        int(payload.Summary.Responses),
		NUnit:    "responses",
		TagScope: appliedScope.Tags,
		AgentLink: &serve.AgentLink{
			CLI:      cli,
			Endpoint: "/api/v1/today",
		},
	}))
}

func todayAppliedScope(scope uistate.Scope) (uistate.Scope, int) {
	applied := scope
	unsupported := 0
	if len(scope.Projects) > 0 {
		applied.Projects = nil
		unsupported++
	}
	if len(scope.Providers) > 0 {
		applied.Providers = nil
		unsupported++
	}
	if len(scope.Tags) > 0 {
		applied.Tags = nil
		unsupported++
	}
	if len(scope.Models) > 1 {
		applied.Models = nil
		unsupported++
	}
	if len(scope.Harnesses) > 1 {
		applied.Harnesses = nil
		unsupported++
	}
	if scope.Range == uistate.Range7d || scope.Range == uistate.Range30d {
		applied.Range = uistate.RangeToday
		unsupported++
	}
	return applied, unsupported
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '/' || c == ':') {
			return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
		}
	}
	return s
}

// BuildTodayPayload projects dual-query series, Brief events, and observed
// quota into the TodayPayload structure.
func BuildTodayPayload(
	pair TodaySeriesPair,
	loc *time.Location,
	top int,
	mode string,
	activeAgents int,
	brief *TodayBriefData,
	quotaSnap *quota.Snapshot,
) TodayPayload {
	if top <= 0 {
		top = TodayDefaultTop
	}
	if loc == nil {
		loc = time.UTC
	}

	projRows := projectTodayRows("project", pair.Projects, loc)
	modelRows := projectTodayRows("model", pair.Models, loc)

	var filteredProj []*todayRowAcc
	for _, r := range projRows {
		if r.billedAny() || r.quota != 0 || r.planList != 0 || r.planUnpriced != 0 {
			filteredProj = append(filteredProj, r)
		}
	}

	projHours := seriesHours(pair.Projects, loc)
	projSum := newTodayRowAcc([]string{"TOTAL"}, len(pair.Projects.Buckets), projHours)
	for _, r := range projRows {
		r.addTo(&projSum)
	}
	slices.SortStableFunc(filteredProj, func(x, y *todayRowAcc) int {
		return cmp.Compare(projectRankScore(y, &projSum), projectRankScore(x, &projSum))
	})

	var foldedCount int
	var moreRow *TodayProjectRow
	visibleProj := filteredProj
	if len(filteredProj) > top {
		foldedCount = len(filteredProj) - top
		rest := newTodayRowAcc([]string{fmt.Sprintf("%d more", foldedCount)}, len(pair.Projects.Buckets), projHours)
		for _, r := range filteredProj[top:] {
			r.addTo(&rest)
		}
		mr := toTodayProjectRow(&rest, &projSum)
		moreRow = &mr
		visibleProj = filteredProj[:top]
	}

	projOut := make([]TodayProjectRow, 0, len(visibleProj))
	for _, r := range visibleProj {
		projOut = append(projOut, toTodayProjectRow(r, &projSum))
	}

	var billedAcc, planAcc []*todayRowAcc
	var billedSum = newTodayRowAcc([]string{"TOTAL"}, len(pair.Models.Buckets), seriesHours(pair.Models, loc))
	var planSum = newTodayRowAcc([]string{"TOTAL"}, len(pair.Models.Buckets), seriesHours(pair.Models, loc))
	for _, r := range modelRows {
		if r.billedAny() {
			billedAcc = append(billedAcc, r)
			r.addTo(&billedSum)
		}
		if len(r.labels) > 1 && r.labels[1] == "plan" && (r.quota != 0 || r.responses != 0) {
			planAcc = append(planAcc, r)
			r.addTo(&planSum)
		}
	}

	billedOut := make([]TodayModelRow, 0, len(billedAcc))
	for _, r := range billedAcc {
		channel := ""
		if len(r.labels) > 1 {
			channel = r.labels[1]
		}
		billedOut = append(billedOut, TodayModelRow{
			Model:             r.labels[0],
			Channel:           channel,
			TodayUSD:          picoToUSD(r.total()),
			LastHourUSD:       picoToUSD(r.lastHour),
			SharePct:          sharePct(float64(r.total()), float64(billedSum.total())),
			Responses:         r.responses,
			UnpricedResponses: r.totalUnpriced(),
			HourlyUSD:         picosToUSDs(r.hourly),
		})
	}

	planOut := make([]TodayPlanModelRow, 0, len(planAcc))
	for _, r := range planAcc {
		planOut = append(planOut, TodayPlanModelRow{
			Model:                 r.labels[0],
			WeeklyPct:             r.quota,
			LastHourWeeklyPct:     r.lastHourWeekly,
			LastFiveHoursPct:      r.lastFiveHours,
			PlanListUSD:           picoToUSD(r.planList),
			SharePct:              sharePct(r.quota, planSum.quota),
			Responses:             r.responses,
			PlanUnpricedResponses: r.planUnpriced,
			UnweightedResponses:   r.unweighted,
			HourlyWeeklyPct:       append([]float64(nil), r.hourlyWeekly...),
		})
	}

	briefOut := TodayBriefData{
		Events:        []derive.BriefEvent{},
		EventsOmitted: []derive.BriefOmission{},
	}
	if brief != nil {
		if brief.Events != nil {
			briefOut.Events = brief.Events
		}
		if brief.EventsOmitted != nil {
			briefOut.EventsOmitted = brief.EventsOmitted
		}
		briefOut.PeakConcurrency = brief.PeakConcurrency
	}

	quotaOut := extractTodayQuota(quotaSnap)

	return TodayPayload{
		Summary: TodaySummary{
			BilledUSD:             picoToUSD(projSum.total()),
			LastHourUSD:           picoToUSD(projSum.lastHour),
			MeteredUSD:            picoToUSD(projSum.metered),
			CopilotUSD:            picoToUSD(projSum.copilot),
			PlanWeeklyPct:         projSum.quota,
			PlanListUSD:           picoToUSD(projSum.planList),
			Responses:             projSum.responses,
			UnpricedResponses:     projSum.totalUnpriced(),
			PlanUnpricedResponses: projSum.planUnpriced,
			ActiveAgents:          activeAgents,
			Mode:                  mode,
			LedgerGeneration:      pair.Generation,
			GenerationSettled:     pair.Settled,
		},
		Projects: TodayProjectTable{
			Rows:        projOut,
			FoldedCount: foldedCount,
			More:        moreRow,
			Total:       toTodayProjectRow(&projSum, &projSum),
		},
		BilledModels: billedOut,
		PlanModels:   planOut,
		Brief:        briefOut,
		Quota:        quotaOut,
	}
}

func extractTodayQuota(s *quota.Snapshot) []TodayQuotaAccount {
	if s == nil || len(s.Accounts) == 0 {
		return []TodayQuotaAccount{}
	}
	out := []TodayQuotaAccount{}
	seen := map[string]bool{}
	for _, a := range s.Accounts {
		o := a.Current
		if o == nil {
			continue
		}
		var key []string
		var windows []TodayQuotaWindow
		for _, w := range o.Windows {
			if w.UtilizationPercent != nil {
				k := fmt.Sprintf("%s=%.0f", w.ID, *w.UtilizationPercent)
				if w.ResetsAt != nil {
					k += "@" + w.ResetsAt.Add(150*time.Second).Truncate(5*time.Minute).Format(time.RFC3339)
				}
				key = append(key, k)
			}
			windows = append(windows, TodayQuotaWindow{
				ID:                 w.ID,
				UtilizationPercent: w.UtilizationPercent,
				ResetsAt:           w.ResetsAt,
			})
		}
		if id := a.Provider + ":" + strings.Join(key, ","); len(key) > 0 && seen[id] {
			continue
		} else if len(key) > 0 {
			seen[id] = true
		}
		label := o.AccountLabel
		if label == "" || label == "Retained account" {
			label = a.AccountLabel
		}
		out = append(out, TodayQuotaAccount{
			Provider:     a.Provider,
			AccountLabel: label,
			Status:       o.Status,
			ObservedAt:   o.ObservedAt,
			Windows:      windows,
		})
	}
	return out
}

type todayRowAcc struct {
	labels         []string
	billed         []int64
	unpriced       []int64
	metered        int64
	copilot        int64
	responses      int64
	quota          float64
	weekly         []float64
	fiveHour       []float64
	unweighted     int64
	planList       int64
	planUnpriced   int64
	lastHour       int64
	lastHourWeekly float64
	lastFiveHours  float64
	hourly         []int64
	hourlyWeekly   []float64
}

func newTodayRowAcc(labels []string, buckets, hours int) todayRowAcc {
	return todayRowAcc{
		labels:       labels,
		billed:       make([]int64, buckets),
		unpriced:     make([]int64, buckets),
		weekly:       make([]float64, buckets),
		fiveHour:     make([]float64, buckets),
		hourly:       make([]int64, hours),
		hourlyWeekly: make([]float64, hours),
	}
}

func (r *todayRowAcc) total() int64 {
	var t int64
	for _, v := range r.billed {
		t += v
	}
	return t
}

func (r *todayRowAcc) totalUnpriced() int64 {
	var t int64
	for _, v := range r.unpriced {
		t += v
	}
	return t
}

func (r *todayRowAcc) billedAny() bool {
	return r.total() != 0 || r.totalUnpriced() != 0
}

func (r *todayRowAcc) addTo(sum *todayRowAcc) {
	for i := range r.billed {
		sum.billed[i] += r.billed[i]
		sum.unpriced[i] += r.unpriced[i]
	}
	for i := range r.hourly {
		sum.hourly[i] += r.hourly[i]
		sum.hourlyWeekly[i] += r.hourlyWeekly[i]
	}
	sum.lastHour += r.lastHour
	sum.lastHourWeekly += r.lastHourWeekly
	sum.lastFiveHours += r.lastFiveHours
	sum.metered += r.metered
	sum.copilot += r.copilot
	sum.responses += r.responses
	sum.quota += r.quota
	sum.unweighted += r.unweighted
	sum.planList += r.planList
	sum.planUnpriced += r.planUnpriced
}

func seriesHours(s wire.Series, loc *time.Location) int {
	hours := 0
	for _, b := range s.Buckets {
		if h := time.Time(b.Start).In(loc).Hour() + 1; h > hours {
			hours = h
		}
	}
	return hours
}

func projectTodayRows(by string, s wire.Series, loc *time.Location) []*todayRowAcc {
	n := len(s.Buckets)
	hours := seriesHours(s, loc)
	hourOf := make([]int, n)
	for i, b := range s.Buckets {
		hourOf[i] = time.Time(b.Start).In(loc).Hour()
	}

	rows := map[string]*todayRowAcc{}
	var order []string
	for _, g := range s.Groups {
		if len(g.Keys) != 2 || g.Columns == nil {
			continue
		}
		key, channel := g.Keys[0], g.Keys[1]
		labels := []string{key}
		if by == "model" {
			if key == "" {
				labels[0] = "(unknown)"
			}
			labels = append(labels, todayChannelLabel(channel))
		}
		id := strings.Join(labels, "\x00")
		r := rows[id]
		if r == nil {
			acc := newTodayRowAcc(labels, n, hours)
			r = &acc
			rows[id] = r
			order = append(order, id)
		}
		c := g.Columns
		for i := range n {
			b := parseDecimalPico(sliceAt(c.BilledCostUSD, i))
			r.billed[i] += b
			r.unpriced[i] += sliceAt(c.BilledUnpriced, i)
			r.responses += sliceAt(c.Responses, i) + sliceAt(c.SubscriptionResponses, i)
			wk := sliceAt(c.SubscriptionWeeklyPercent, i)
			fh := sliceAt(c.SubscriptionFiveHourPercent, i)
			r.quota += wk
			r.weekly[i] += wk
			r.fiveHour[i] += fh
			r.unweighted += sliceAt(c.SubscriptionWeeklyUnweighted, i)
			r.planList += parseDecimalPico(sliceAt(c.SubscriptionPlanListUSD, i))
			r.planUnpriced += sliceAt(c.SubscriptionPlanUnpriced, i)
			switch channel {
			case "metered":
				r.metered += b
			case "subscription:github-copilot":
				r.copilot += b
			}
			r.hourly[hourOf[i]] += b
			r.hourlyWeekly[hourOf[i]] += wk
			if i >= n-4 {
				r.lastHour += b
				r.lastHourWeekly += wk
			}
			if i >= n-20 {
				r.lastFiveHours += fh
			}
		}
	}

	out := make([]*todayRowAcc, 0, len(order))
	for _, id := range order {
		out = append(out, rows[id])
	}
	if by == "project" {
		shortenProjectLabels(out)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.total() != b.total() {
			return a.total() > b.total()
		}
		if a.quota != b.quota {
			return a.quota > b.quota
		}
		if a.responses != b.responses {
			return a.responses > b.responses
		}
		return strings.Join(a.labels, " ") < strings.Join(b.labels, " ")
	})
	return out
}

func shortenProjectLabels(rows []*todayRowAcc) {
	short := func(k string) string {
		if k == "" {
			return "(none)"
		}
		if filepath.IsAbs(k) {
			return filepath.Base(k)
		}
		return k
	}
	count := map[string]int{}
	for _, r := range rows {
		count[short(r.labels[0])]++
	}
	for _, r := range rows {
		s := short(r.labels[0])
		if count[s] == 1 || r.labels[0] == "" {
			r.labels[0] = s
		} else if filepath.IsAbs(r.labels[0]) {
			// Avoid leaking raw home paths even on basename collision.
			r.labels[0] = filepath.Base(filepath.Dir(r.labels[0])) + "/" + s
		}
	}
}

func todayChannelLabel(c string) string {
	switch {
	case c == "subscription":
		return "plan"
	case c == "subscription:github-copilot":
		return "copilot"
	case c == "metered":
		return "bedrock"
	default:
		return strings.TrimPrefix(c, "subscription:")
	}
}

func projectRankScore(r, sum *todayRowAcc) float64 {
	var a, b float64
	if sum.total() > 0 {
		a = float64(r.total()) / float64(sum.total())
	}
	if sum.quota > 0 {
		b = r.quota / sum.quota
	}
	return max(a, b)
}

func toTodayProjectRow(r, sum *todayRowAcc) TodayProjectRow {
	return TodayProjectRow{
		Project:           r.labels[0],
		TodayUSD:          picoToUSD(r.total()),
		LastHourUSD:       picoToUSD(r.lastHour),
		SharePct:          sharePct(float64(r.total()), float64(sum.total())),
		WeeklyPct:         r.quota,
		PlanListUSD:       picoToUSD(r.planList),
		Responses:         r.responses,
		UnpricedResponses: r.totalUnpriced(),
		HourlyUSD:         picosToUSDs(r.hourly),
		HourlyWeeklyPct:   append([]float64(nil), r.hourlyWeekly...),
	}
}

func sharePct(part, whole float64) float64 {
	if whole <= 0 || part <= 0 {
		return 0
	}
	return part / whole * 100
}

func parseDecimalPico(s string) int64 {
	if s == "" {
		return 0
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0
	}
	r.Mul(r, big.NewRat(1_000_000_000_000, 1))
	return new(big.Int).Quo(r.Num(), r.Denom()).Int64()
}

func picoToUSD(p int64) float64 {
	return float64(p) / 1e12
}

func picosToUSDs(p []int64) []float64 {
	out := make([]float64, len(p))
	for i, v := range p {
		out[i] = picoToUSD(v)
	}
	return out
}

func sliceAt[T any](s []T, i int) T {
	var zero T
	if i < len(s) {
		return s[i]
	}
	return zero
}
