package main

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

type legacyQueryFilter struct {
	Repo     string
	Role     string
	Provider string
	Model    string
	Since    time.Time
}

type legacyRoleSummary struct {
	Turns   int     `json:"turns"`
	Input   int64   `json:"input"`
	Output  int64   `json:"output"`
	CostUSD float64 `json:"cost_usd"`
}

type legacyRepoSummary struct {
	Repo          string  `json:"repo"`
	Sessions      int     `json:"sessions,omitempty"`
	Turns         int     `json:"turns"`
	TotalTokens   int64   `json:"total_tokens"`
	ActualCostUSD float64 `json:"actual_cost_usd,omitempty"`
}

type legacySessionsSummary struct {
	TotalTurns    int                          `json:"total_turns"`
	TotalTokens   int64                        `json:"total_tokens"`
	TotalInput    int64                        `json:"total_input"`
	TotalOutput   int64                        `json:"total_output"`
	TotalCache    int64                        `json:"total_cache"`
	ActualCostUSD float64                      `json:"actual_cost_usd"`
	ShadowCostUSD float64                      `json:"shadow_cost_usd"`
	ByRole        map[string]legacyRoleSummary `json:"by_role"`
	ByRepository  []legacyRepoSummary          `json:"by_repository,omitempty"`
	TopRepos      []legacyRepoSummary          `json:"top_repos,omitempty"`
}

type legacyQueryResult struct {
	TotalTurns int     `json:"total_turns"`
	TotalInp   int64   `json:"total_input"`
	TotalOut   int64   `json:"total_output"`
	TotalCache int64   `json:"total_cache"`
	TotalCost  float64 `json:"total_cost"`
}

type legacyTimeBreakdownFilter struct {
	Granularity string
	Repo        string
	Model       string
	ModelType   string
	Provider    string
	Since       time.Time
	Until       time.Time
	Limit       int
}

type legacyTimeIncrement struct {
	Period     string `json:"period"`
	Turns      int    `json:"turns"`
	Input      int64  `json:"input"`
	Output     int64  `json:"output"`
	CacheRead  int64  `json:"cache_read"`
	TotalToken int64  `json:"total_tokens"`
}

type legacyTimeBreakdownResponse struct {
	Granularity string                `json:"granularity"`
	TotalTurns  int                   `json:"total_turns"`
	Increments  []legacyTimeIncrement `json:"increments"`
}

type legacyIncrementSession struct {
	SessionID string `json:"session_id"`
	Turns     int    `json:"turns"`
}

type legacyIncrementDetailResponse struct {
	Period     string                   `json:"period"`
	TotalTurns int                      `json:"total_turns"`
	Sessions   []legacyIncrementSession `json:"sessions"`
}

func legacyTok(t local.Token) int64 {
	if t.Value == nil {
		return 0
	}
	return *t.Value
}

func legacyObsCost(o local.Observation) float64 {
	if o.ActualUSD == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(*o.ActualUSD), 64)
	if err != nil {
		return 0
	}
	return v
}

func legacyFormatPeriod(ts time.Time, granularity string) string {
	u := ts.UTC()
	switch strings.ToLower(granularity) {
	case "hour", "hourly":
		return u.Format("2006-01-02 15:00")
	case "month", "monthly":
		return u.Format("2006-01")
	default:
		return u.Format("2006-01-02")
	}
}

func summarizeObservations(obs []local.Observation, q legacyQueryFilter) *legacySessionsSummary {
	res := &legacySessionsSummary{
		ByRole: map[string]legacyRoleSummary{
			"coordinator": {},
			"worker":      {},
		},
	}
	repoMap := map[string]*legacyRepoSummary{}
	for _, o := range obs {
		if !q.Since.IsZero() && o.Time.Before(q.Since) {
			continue
		}
		if q.Repo != "" && !strings.Contains(o.Repo, q.Repo) {
			continue
		}
		role := o.Agent
		if q.Role != "" && !strings.EqualFold(role, q.Role) {
			continue
		}
		if q.Provider != "" && !strings.EqualFold(o.Provider, q.Provider) {
			continue
		}
		if q.Model != "" && !strings.EqualFold(o.Model, q.Model) {
			continue
		}
		in := legacyTok(o.Tokens.Input)
		out := legacyTok(o.Tokens.Output)
		cr := legacyTok(o.Tokens.CacheRead)
		tot := in + out + cr
		cost := legacyObsCost(o)

		res.TotalTurns++
		res.TotalInput += in
		res.TotalOutput += out
		res.TotalCache += cr
		res.TotalTokens += tot
		res.ActualCostUSD += cost

		rs := res.ByRole[role]
		rs.Turns++
		rs.Input += in
		rs.Output += out
		rs.CostUSD += cost
		res.ByRole[role] = rs

		if o.Repo != "" {
			rp := repoMap[o.Repo]
			if rp == nil {
				rp = &legacyRepoSummary{Repo: o.Repo}
				repoMap[o.Repo] = rp
			}
			rp.Turns++
			rp.TotalTokens += tot
		}
	}
	for _, rp := range repoMap {
		res.TopRepos = append(res.TopRepos, *rp)
	}
	sort.Slice(res.TopRepos, func(i, j int) bool {
		return res.TopRepos[i].TotalTokens > res.TopRepos[j].TotalTokens
	})
	res.ByRepository = res.TopRepos
	return res
}

func queryObservations(obs []local.Observation, q legacyQueryFilter) *legacyQueryResult {
	s := summarizeObservations(obs, q)
	return &legacyQueryResult{
		TotalTurns: s.TotalTurns,
		TotalInp:   s.TotalInput,
		TotalOut:   s.TotalOutput,
		TotalCache: s.TotalCache,
		TotalCost:  s.ActualCostUSD,
	}
}

func timeBreakdownObservations(obs []local.Observation, q legacyTimeBreakdownFilter) *legacyTimeBreakdownResponse {
	gran := q.Granularity
	if gran == "" {
		gran = "day"
	}
	byPeriod := map[string]*legacyTimeIncrement{}
	total := 0
	for _, o := range obs {
		if !q.Since.IsZero() && o.Time.Before(q.Since) {
			continue
		}
		if !q.Until.IsZero() && !o.Time.Before(q.Until) {
			continue
		}
		if q.Repo != "" && !strings.Contains(o.Repo, q.Repo) {
			continue
		}
		if q.Model != "" && !strings.EqualFold(o.Model, q.Model) {
			continue
		}
		if q.Provider != "" && !strings.EqualFold(o.Provider, q.Provider) {
			continue
		}
		p := legacyFormatPeriod(o.Time, gran)
		inc := byPeriod[p]
		if inc == nil {
			inc = &legacyTimeIncrement{Period: p}
			byPeriod[p] = inc
		}
		in := legacyTok(o.Tokens.Input)
		out := legacyTok(o.Tokens.Output)
		cr := legacyTok(o.Tokens.CacheRead)
		inc.Turns++
		inc.Input += in
		inc.Output += out
		inc.CacheRead += cr
		inc.TotalToken += in + out + cr
		total++
	}
	increments := make([]legacyTimeIncrement, 0, len(byPeriod))
	for _, inc := range byPeriod {
		increments = append(increments, *inc)
	}
	sort.Slice(increments, func(i, j int) bool {
		return increments[i].Period < increments[j].Period
	})
	if q.Limit > 0 && len(increments) > q.Limit {
		increments = increments[len(increments)-q.Limit:]
	}
	return &legacyTimeBreakdownResponse{
		Granularity: gran,
		TotalTurns:  total,
		Increments:  increments,
	}
}

func timeIncrementDetailObservations(obs []local.Observation, period string, q legacyTimeBreakdownFilter) *legacyIncrementDetailResponse {
	gran := q.Granularity
	if gran == "" {
		gran = "day"
	}
	bySess := map[string]int{}
	total := 0
	for _, o := range obs {
		if q.Repo != "" && !strings.Contains(o.Repo, q.Repo) {
			continue
		}
		if q.Model != "" && !strings.EqualFold(o.Model, q.Model) {
			continue
		}
		if q.Provider != "" && !strings.EqualFold(o.Provider, q.Provider) {
			continue
		}
		if legacyFormatPeriod(o.Time, gran) != period {
			continue
		}
		sid := o.Session
		if sid == "" {
			sid = o.Source
		}
		bySess[sid]++
		total++
	}
	sessions := make([]legacyIncrementSession, 0, len(bySess))
	for sid, turns := range bySess {
		sessions = append(sessions, legacyIncrementSession{SessionID: sid, Turns: turns})
	}
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].SessionID < sessions[j].SessionID
	})
	return &legacyIncrementDetailResponse{
		Period:     period,
		TotalTurns: total,
		Sessions:   sessions,
	}
}
