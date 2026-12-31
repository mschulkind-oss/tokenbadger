package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func projectTime(t *testing.T, ts string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		t.Fatal(err)
	}
	return v.UTC()
}

func token(v *int64) local.Token {
	if v == nil {
		return local.Token{Fidelity: "unavailable"}
	}
	return local.Token{Value: v, Fidelity: "observed"}
}

func obsAt(ts, repo, model, provider string, in, out, cache *int64) local.Observation {
	return local.Observation{
		IdentityKey: "id-" + ts + repo + model,
		Disposition: "included",
		Repo:        repo,
		Model:       model,
		Provider:    provider,
		Time:        at2(ts),
		Tokens: local.Tokens{
			Input: token(in), Output: token(out), CacheRead: token(cache),
		},
	}
}

func at2(ts string) time.Time {
	v, _ := time.Parse(time.RFC3339, ts)
	return v.UTC()
}

func ptrI(v int64) *int64 { return &v }

func projectRow(t *testing.T, r ProjectRanking, repo string) ProjectRow {
	t.Helper()
	for _, row := range r.Rows {
		if row.Repo == repo {
			return row
		}
	}
	t.Fatalf("no row for %q in %+v", repo, r.Rows)
	return ProjectRow{}
}

// TestProjectsTotalsMatchPriceRollup: the window total is the canonical
// repricer's blended value, not a sum of rows.
func TestProjectsTotalsMatchPriceRollup(t *testing.T) {
	card := streamlakeCard(t)
	subs := []pricing.Subscription{localfixture.Subscription()}
	res := localfixture.PricedResult()
	f := Filter{Since: projectTime(t, "2026-10-10T00:00:00Z"), AsOf: projectTime(t, "2026-10-12T02:30:00Z")}

	got := Projects(res, f, &card, subs)
	want := PriceRollup(res, f, &card, subs).Blended
	if want == nil || got.TotalBlendedCost == nil {
		t.Fatalf("total = %v, want %v", got.TotalBlendedCost, want)
	}
	if *got.TotalBlendedCost != *want {
		t.Fatalf("total = %v, want %v", *got.TotalBlendedCost, *want)
	}
	if got.UnknownRows != 0 {
		t.Fatalf("unknown_rows = %d, want 0 in the pre-unclassified window", got.UnknownRows)
	}
}

// TestProjectsRowsSumToWindow: with nothing null the rows sum to the total;
// with one null row the total is null and known_cost is the non-null sum.
func TestProjectsRowsSumToWindow(t *testing.T) {
	card := streamlakeCard(t)
	subs := []pricing.Subscription{localfixture.Subscription()}
	res := localfixture.PricedResult()

	clean := Projects(res, Filter{Since: projectTime(t, "2026-10-10T00:00:00Z"), AsOf: projectTime(t, "2026-10-12T02:30:00Z")}, &card, subs)
	sum := 0.0
	for _, row := range clean.Rows {
		if row.BlendedCost == nil {
			t.Fatalf("unexpected null row %q", row.Repo)
		}
		sum += *row.BlendedCost
	}
	if math.Abs(sum-*clean.TotalBlendedCost) > 1e-12 {
		t.Fatalf("Σ rows = %v, total = %v", sum, *clean.TotalBlendedCost)
	}

	full := Projects(res, Filter{Since: projectTime(t, "2026-10-10T00:00:00Z"), AsOf: projectTime(t, "2026-10-13T00:00:00Z")}, &card, subs)
	if full.TotalBlendedCost != nil {
		t.Fatalf("total = %v, want null while beta's rollup is poisoned", *full.TotalBlendedCost)
	}
	known := 0.0
	for _, row := range full.Rows {
		if row.BlendedCost != nil {
			known += *row.BlendedCost
		}
	}
	if math.Abs(known-full.KnownCost) > 1e-12 {
		t.Fatalf("known_cost = %v, Σ known rows = %v", full.KnownCost, known)
	}
}

// TestProjectsUnknownCostRow: a cost-unknown repo is null everywhere, has no
// share, sorts below every known row, and is ordered by tokens among unknown
// rows with null-token rows last.
func TestProjectsUnknownCostRow(t *testing.T) {
	card := streamlakeCard(t)
	res := localfixture.PricedResult()
	res.Observations = append(res.Observations,
		obsAt("2026-10-12T04:00:00Z", "gamma", "no-such-model", "acme", ptrI(100), ptrI(10), ptrI(0)),
		obsAt("2026-10-12T05:00:00Z", "delta", "no-such-model", "acme", ptrI(5), ptrI(1), ptrI(0)),
		obsAt("2026-10-12T06:00:00Z", "epsilon", "no-such-model", "acme", nil, ptrI(1), ptrI(0)),
	)
	subs := []pricing.Subscription{localfixture.Subscription()}
	got := Projects(res, Filter{}, &card, subs)

	row := projectRow(t, got, "gamma")
	if row.BlendedCost != nil || row.ActualCost != nil || row.ShadowCost != nil {
		t.Fatalf("gamma costs = %v/%v/%v, want all null", row.BlendedCost, row.ActualCost, row.ShadowCost)
	}
	if row.SharePct != nil || row.DominantModel != nil {
		t.Fatalf("gamma share/model = %v/%v, want null", row.SharePct, row.DominantModel)
	}
	if got.UnknownRows != 4 {
		t.Fatalf("unknown_rows = %d, want 4 (beta is poisoned by its unclassifiable row)", got.UnknownRows)
	}
	for _, known := range got.Rows {
		if known.BlendedCost == nil {
			continue
		}
		for i, r := range got.Rows {
			if r.Repo == "gamma" && i < indexOf(got.Rows, known.Repo) {
				t.Fatalf("unknown row sorted above known row %q", known.Repo)
			}
		}
	}
	order := []string{}
	for _, r := range got.Rows {
		if r.BlendedCost == nil {
			order = append(order, r.Repo)
		}
	}
	if len(order) != 4 || order[0] != "gamma" || order[1] != "beta" || order[2] != "delta" || order[3] != "epsilon" {
		t.Fatalf("unknown order = %v, want gamma, beta, delta, epsilon (null token last)", order)
	}
}

func indexOf(rows []ProjectRow, repo string) int {
	for i, r := range rows {
		if r.Repo == repo {
			return i
		}
	}
	return -1
}

// TestProjectsShareDenominator: shares divide by known_cost and sum to 100
// over known rows only.
func TestProjectsShareDenominator(t *testing.T) {
	card := streamlakeCard(t)
	subs := []pricing.Subscription{localfixture.Subscription()}
	res := localfixture.PricedResult()
	got := Projects(res, Filter{}, &card, subs)

	if got.UnknownRows != 1 {
		t.Fatalf("unknown_rows = %d, want 1", got.UnknownRows)
	}
	sum := 0.0
	for _, row := range got.Rows {
		if row.BlendedCost == nil {
			if row.SharePct != nil {
				t.Fatalf("null row %q has share %v", row.Repo, *row.SharePct)
			}
			continue
		}
		sum += *row.SharePct
	}
	if math.Abs(sum-100) > 1e-9 {
		t.Fatalf("Σ share = %v, want 100", sum)
	}
	known := 0.0
	for _, row := range got.Rows {
		if row.BlendedCost != nil {
			known += *row.BlendedCost
		}
	}
	if math.Abs(known-got.KnownCost) > 1e-12 {
		t.Fatalf("known_cost = %v, Σ known = %v", got.KnownCost, known)
	}
}

// TestProjectsDeltaPreviousWindow: the basis is the previous equal window.
func TestProjectsDeltaPreviousWindow(t *testing.T) {
	card := streamlakeCard(t)
	res := local.Result{Observations: []local.Observation{
		obsAt("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", ptrI(1000), ptrI(0), ptrI(0)),
		obsAt("2026-10-11T01:00:00Z", "alpha", "m1", "openrouter", ptrI(500), ptrI(0), ptrI(0)),
	}}
	f := Filter{Since: projectTime(t, "2026-10-11T00:00:00Z"), AsOf: projectTime(t, "2026-10-12T00:00:00Z")}
	got := Projects(res, f, &card, nil)
	row := projectRow(t, got, "alpha")
	if row.DeltaPct == nil {
		t.Fatalf("delta = nil (%q), want -50", row.DeltaNullReason)
	}
	if math.Abs(*row.DeltaPct+50) > 1e-9 {
		t.Fatalf("delta = %v, want -50", *row.DeltaPct)
	}
	if got.DeltaBasis != DeltaBasisPreviousEqualWindow {
		t.Fatalf("delta_basis = %q", got.DeltaBasis)
	}

	none := Projects(res, Filter{Since: projectTime(t, "2026-10-11T00:00:00Z"), AsOf: projectTime(t, "2026-10-12T00:00:00Z"), Projects: []string{"beta"}}, &card, nil)
	if len(none.Rows) != 0 {
		t.Fatalf("rows = %+v, want none", none.Rows)
	}

	missing := Projects(local.Result{Observations: []local.Observation{
		obsAt("2026-10-11T01:00:00Z", "alpha", "m1", "openrouter", ptrI(500), ptrI(0), ptrI(0)),
	}}, f, &card, nil)
	if r := projectRow(t, missing, "alpha"); r.DeltaPct != nil || r.DeltaNullReason != DeltaNullNoPreviousRow {
		t.Fatalf("delta = %v/%q, want null/no_previous_row", r.DeltaPct, r.DeltaNullReason)
	}

	open := Projects(res, Filter{}, &card, nil)
	if r := projectRow(t, open, "alpha"); r.DeltaPct != nil || r.DeltaNullReason != DeltaNullOpenWindow {
		t.Fatalf("delta = %v/%q, want null/open_window", r.DeltaPct, r.DeltaNullReason)
	}
}

// TestProjectsDominantModel: the model with the largest blended cost wins,
// and an all-unknown row has no token-fallback winner.
func TestProjectsDominantModel(t *testing.T) {
	card := streamlakeCard(t)
	res := local.Result{Observations: []local.Observation{
		obsAt("2026-10-10T01:00:00Z", "alpha", "cheap", "openrouter", ptrI(10), ptrI(0), ptrI(0)),
		obsAt("2026-10-10T02:00:00Z", "alpha", "pricey", "openrouter", ptrI(1000), ptrI(0), ptrI(0)),
	}}
	got := Projects(res, Filter{}, &card, nil)
	row := projectRow(t, got, "alpha")
	if row.DominantModel == nil || *row.DominantModel != "pricey" {
		t.Fatalf("dominant = %v, want pricey", row.DominantModel)
	}

	unknown := local.Result{Observations: []local.Observation{
		obsAt("2026-10-10T01:00:00Z", "beta", "no-such-model", "acme", ptrI(1000), ptrI(0), ptrI(0)),
	}}
	row = projectRow(t, Projects(unknown, Filter{}, &card, nil), "beta")
	if row.DominantModel != nil {
		t.Fatalf("dominant = %v, want null (no token fallback)", *row.DominantModel)
	}
}

// TestProjectsSessionsAndTokenSplit: sessions count once across repos, the
// token split adds input+cache for tokens_in, and a nil token nulls its sum.
func TestProjectsSessionsAndTokenSplit(t *testing.T) {
	card := streamlakeCard(t)
	res := local.Result{Observations: []local.Observation{
		withSession(obsAt("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", ptrI(10), ptrI(5), ptrI(4)), "s1"),
		withSession(obsAt("2026-10-10T02:00:00Z", "beta", "m1", "openrouter", ptrI(20), ptrI(6), ptrI(7)), "s1"),
		withSession(obsAt("2026-10-10T03:00:00Z", "alpha", "m1", "openrouter", ptrI(30), ptrI(8), ptrI(9)), "s2"),
		obsAt("2026-10-10T04:00:00Z", "alpha", "m1", "openrouter", ptrI(40), ptrI(1), ptrI(2)),
	}}
	got := Projects(res, Filter{}, &card, nil)
	if got.Sessions != 2 {
		t.Fatalf("window sessions = %d, want 2 (one session spans two repos)", got.Sessions)
	}
	if got.RowsWithoutSession != 1 {
		t.Fatalf("rows_without_session = %d, want 1", got.RowsWithoutSession)
	}
	alpha := projectRow(t, got, "alpha")
	if alpha.Sessions != 2 || alpha.RowsWithoutSession != 1 {
		t.Fatalf("alpha sessions = %d/%d", alpha.Sessions, alpha.RowsWithoutSession)
	}
	if alpha.TokensIn == nil || *alpha.TokensIn != 10+4+30+9+40+2 {
		t.Fatalf("tokens_in = %v", alpha.TokensIn)
	}
	if alpha.TokensUncached == nil || *alpha.TokensUncached != 80 {
		t.Fatalf("tokens_uncached = %v", alpha.TokensUncached)
	}
	if alpha.TokensCached == nil || *alpha.TokensCached != 15 {
		t.Fatalf("tokens_cached = %v", alpha.TokensCached)
	}

	missing := local.Result{Observations: []local.Observation{
		obsAt("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", ptrI(100), ptrI(5), ptrI(4)),
		obsAt("2026-10-10T02:00:00Z", "alpha", "m1", "openrouter", nil, ptrI(5), ptrI(4)),
	}}
	row := projectRow(t, Projects(missing, Filter{}, &card, nil), "alpha")
	if row.TokensIn != nil || row.TokensUncached != nil {
		t.Fatalf("tokens = %v/%v, want null when a contributor is unavailable across multiple rows", row.TokensIn, row.TokensUncached)
	}
}

func withSession(o local.Observation, session string) local.Observation {
	o.Session = session
	return o
}

// TestProjectsExcludesAmbiguousAndSDK: ambiguous-identity rows and SDK or
// workflow evidence change no number.
func TestProjectsExcludesAmbiguousAndSDK(t *testing.T) {
	card := streamlakeCard(t)
	base := localfixture.PricedResult()
	want := Projects(base, Filter{}, &card, nil)

	withAmbiguous := localfixture.PricedResult()
	amb := obsAt("2026-10-10T05:00:00Z", "alpha", "m1", "openrouter", ptrI(999), ptrI(999), ptrI(999))
	amb.Disposition = "ambiguous_identity"
	withAmbiguous.Observations = append(withAmbiguous.Observations, amb)
	got := Projects(withAmbiguous, Filter{}, &card, nil)
	if len(got.Rows) != len(want.Rows) || got.KnownCost != want.KnownCost || got.UnknownRows != want.UnknownRows {
		t.Fatalf("ambiguous row changed the ranking: %+v vs %+v", got, want)
	}

	withSDK := localfixture.PricedResult()
	withSDK.SDKObservations = append(withSDK.SDKObservations, local.SDKObservation{})
	withSDK.WorkflowAgents = append(withSDK.WorkflowAgents, local.WorkflowAgent{})
	if sdk := Projects(withSDK, Filter{}, &card, nil); sdk.KnownCost != want.KnownCost {
		t.Fatalf("SDK/workflow evidence entered the ranking: %v vs %v", sdk.KnownCost, want.KnownCost)
	}
}

func TestProjectsNoPartialTokenSumsOnTrailingUnavailable(t *testing.T) {
	card := streamlakeCard(t)
	res := local.Result{
		Observations: []local.Observation{
			obsAt("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", ptrI(100), ptrI(50), ptrI(200)),
			obsAt("2026-10-10T02:00:00Z", "alpha", "m1", "openrouter", nil, nil, nil),
		},
	}
	row := projectRow(t, Projects(res, Filter{}, &card, nil), "alpha")
	if row.TokensUncached != nil || row.TokensCached != nil || row.TokensOut != nil || row.TokensIn != nil {
		t.Fatalf("expected all nil token sums when trailing row has unavailable tokens, got uncached=%v cached=%v out=%v in=%v",
			row.TokensUncached, row.TokensCached, row.TokensOut, row.TokensIn)
	}
}
