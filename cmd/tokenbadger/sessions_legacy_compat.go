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
