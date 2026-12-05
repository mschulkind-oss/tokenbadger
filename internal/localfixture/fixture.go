// Package localfixture is the one local.Result fixture shared by the
// derive, pricing and cmd/tokenbadger tests. It lives outside package main
// so internal packages can use the same rows the HTTP tests do; the
// cmd/tokenbadger helper is a one-line wrapper over Result().
package localfixture

import (
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func i64(n int64) *int64 { return &n }

func tok(v int64) local.Token { return local.Token{Value: i64(v), Fidelity: "observed"} }

func obs(ts, repo, model, provider string, total int64) local.Observation {
	t, _ := time.Parse(time.RFC3339, ts)
	return local.Observation{
		IdentityKey: "id-" + ts + repo,
		Disposition: "included",
		Agent:       "pi",
		Repo:        repo,
		Model:       model,
		Provider:    provider,
		Time:        t.UTC(),
		Tokens: local.Tokens{
			Input: tok(10), Output: tok(5), CacheRead: tok(4),
			CacheWrite: tok(1), Reasoning: tok(0), Total: tok(total),
		},
	}
}

// Result is the token-only fixture: four rows across two repos, two models
// and two providers, with one day bucket that splits into subgroups.
func Result() local.Result {
	return local.Result{Observations: []local.Observation{
		obs("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", 20),
		obs("2026-10-10T02:00:00Z", "beta", "m1", "openrouter", 30),
		// Second model under alpha on the same day bucket: one parent
		// must split into 2+ subgroups (not a degenerate 1:1 fixture).
		obs("2026-10-10T03:00:00Z", "alpha", "m2", "direct", 50),
		obs("2026-10-11T01:00:00Z", "alpha", "m2", "direct", 40),
	}}
}

// PricedResult is Result() plus the three rows a priced rollup needs to be
// exercised: a provider-reported bill, a subscription row with a measured
// mix, and a row the regime table cannot classify.
func PricedResult() local.Result {
	r := Result()
	bill := "0.0012"
	t := func(ts string) time.Time {
		parsed, _ := time.Parse(time.RFC3339, ts)
		return parsed.UTC()
	}
	r.Observations = append(r.Observations,
		local.Observation{
			IdentityKey: "id-billed", Disposition: "included", Agent: "pi",
			Repo: "alpha", Model: "deepseek/deepseek-v4.1-flash", Provider: "openrouter",
			Time: t("2026-10-12T01:00:00Z"), ActualUSD: &bill,
			Tokens: local.Tokens{Input: tok(1_000), Output: tok(500), CacheRead: tok(0)},
		},
		local.Observation{
			IdentityKey: "id-subscription", Disposition: "included", Agent: "codex",
			Repo: "alpha", Model: "gpt-5.1-codex", Provider: "codex",
			Time:   t("2026-10-12T02:00:00Z"),
			Tokens: local.Tokens{Input: tok(2_000_000), Output: tok(500_000), CacheRead: tok(0)},
		},
		local.Observation{
			IdentityKey: "id-unclassified", Disposition: "included", Agent: "pi",
			Repo: "beta", Model: "mystery-model", Provider: "",
			Time:   t("2026-10-12T03:00:00Z"),
			Tokens: local.Tokens{Input: tok(10), Output: tok(5), CacheRead: tok(0)},
		},
	)
	return r
}

// Subscription is the configured capacity that prices PricedResult's
// subscription row: fee ÷ capacity at 100% utilization.
func Subscription() pricing.Subscription {
	fee := 200.0
	capacity := int64(721_000_000)
	measured, _ := time.Parse(time.RFC3339, "2026-10-01T00:00:00Z")
	m := measured.UTC()
	return pricing.Subscription{
		Route: "codex", FeeUSD: &fee, Period: "30d",
		CapacityTokens: &capacity, Models: []string{"gpt-5.1-codex"},
		MeasuredAt: &m, Source: "owner",
	}
}
