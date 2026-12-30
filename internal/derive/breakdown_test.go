package derive

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func pv(v int64) *int64 { return &v }

func otok(v *int64) local.Token {
	if v == nil {
		return local.Token{Fidelity: "unavailable"}
	}
	return local.Token{Value: v, Fidelity: "observed"}
}

func mkObs(ts string, repo, model, provider, agent, session string, in, out, cr, cw, re, tot *int64, disp string) local.Observation {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return local.Observation{
		Agent:       agent,
		Repo:        repo,
		Model:       model,
		Provider:    provider,
		Session:     session,
		Time:        t,
		Tokens:      local.Tokens{Input: otok(in), Output: otok(out), CacheRead: otok(cr), CacheWrite: otok(cw), Reasoning: otok(re), Total: otok(tot)},
		Disposition: disp,
	}
}

func fixtureResult() local.Result {
	return local.Result{
		Observations: []local.Observation{
			mkObs("2026-10-10T10:00:00Z", "alpha", "deepseek/deepseek-v4.1-flash", "openrouter", "pi", "s1", pv(100), pv(50), pv(900), pv(10), pv(5), pv(1050), ""),
			mkObs("2026-10-10T12:00:00Z", "alpha", "deepseek/deepseek-v4.1-flash", "openrouter", "pi", "s1", pv(200), pv(100), pv(100), pv(20), nil, pv(400), ""),
			// Second model under alpha on the same day bucket: the two-level
			// fixture must split one parent into 2+ subgroups (not 1:1).
			mkObs("2026-10-10T13:00:00Z", "alpha", "claude-sonnet-4", "anthropic", "claude", "s4", pv(100), pv(50), nil, nil, nil, pv(500), ""),
			mkObs("2026-10-11T09:00:00Z", "beta", "claude-sonnet-4", "anthropic", "claude", "s2", pv(300), pv(300), nil, nil, nil, pv(600), ""),
			mkObs("2026-10-11T10:00:00Z", "beta", "claude-sonnet-4", "anthropic", "claude", "s2", nil, nil, nil, nil, nil, nil, ""),
			mkObs("2026-10-11T11:00:00Z", "alpha", "deepseek/deepseek-v4.1-flash", "openrouter", "pi", "s3", pv(10), pv(10), pv(10), pv(10), pv(10), pv(30), "ambiguous_identity"),
		},
		SDKObservations: []local.SDKObservation{{Key: "sdk-1"}, {Key: "sdk-2"}},
	}
}

func TestBreakdownDayByRepo(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if b.SchemaVersion != SchemaVersion {
		t.Fatalf("schema version %d", b.SchemaVersion)
	}
	if len(b.Buckets) != 2 {
		t.Fatalf("want 2 day buckets, got %d: %+v", len(b.Buckets), b.Buckets)
	}
	if b.Buckets[0].Period != "2026-10-10" || b.Buckets[1].Period != "2026-10-11" {
		t.Fatalf("bucket order %+v", b.Buckets)
	}
	got := map[string]int{}
	for _, g := range b.Buckets[0].Groups {
		got[g.Key] = g.Units
	}
	if got["alpha"] != 3 {
		t.Fatalf("day1 groups %+v", b.Buckets[0].Groups)
	}
	if b.Units != 5 {
		t.Fatalf("additive units want 5, got %d", b.Units)
	}
	if b.ExcludedConflictViews != 1 {
		t.Fatalf("excluded conflicts want 1, got %d", b.ExcludedConflictViews)
	}
	if b.SDKViewsExcluded != 2 {
		t.Fatalf("sdk excluded want 2, got %d", b.SDKViewsExcluded)
	}
	var total int64 = 1050 + 400 + 500 + 600
	if b.Buckets[0].Tokens.Total.Value == nil || *b.Buckets[0].Tokens.Total.Value != 1950 {
		t.Fatalf("day1 total %+v", b.Buckets[0].Tokens.Total)
	}
	var _ = total
}

func TestBreakdownTwoLevelThenBy(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", ThenBy: "model"})
	if err != nil {
		t.Fatal(err)
	}
	if b.ThenBy != "model" || b.GroupBy != "repo" {
		t.Fatalf("dimensions %+v", b)
	}
	// Day 1: alpha only, split into TWO model subgroups on the same
	// bucket; day 2: beta/claude + alpha/deepseek conflict excluded.
	day1 := b.Buckets[0]
	if len(day1.Groups) != 1 || day1.Groups[0].Key != "alpha" {
		t.Fatalf("day1 groups %+v", day1.Groups)
	}
	parent := day1.Groups[0]
	if parent.Units != 3 || parent.Tokens.Total.Value == nil || *parent.Tokens.Total.Value != 1950 {
		t.Fatalf("day1 alpha parent units/total %+v", parent)
	}
	subs := parent.SubGroups
	if len(subs) != 2 {
		t.Fatalf("alpha must split into 2 subgroups, got %+v", subs)
	}
	// Descending by total tokens: deepseek (1450, 2 units) before
	// claude (500, 1 unit); both keys, units and token sums asserted.
	if subs[0].Key != "deepseek/deepseek-v4.1-flash" || subs[0].Units != 2 || subs[0].Tokens.Total.Value == nil || *subs[0].Tokens.Total.Value != 1450 {
		t.Fatalf("subgroup[0] want deepseek 2u/1450, got %+v", subs[0])
	}
	if subs[1].Key != "claude-sonnet-4" || subs[1].Units != 1 || subs[1].Tokens.Total.Value == nil || *subs[1].Tokens.Total.Value != 500 {
		t.Fatalf("subgroup[1] want claude 1u/500, got %+v", subs[1])
	}
	if !(subs[0].Tokens.Total.Value != nil && subs[1].Tokens.Total.Value != nil && *subs[0].Tokens.Total.Value > *subs[1].Tokens.Total.Value) {
		t.Fatalf("subgroups not in descending token order: %+v", subs)
	}
	// Subgroup units/tokens must sum to the parent row on every bucket.
	for _, bk := range b.Buckets {
		for _, g := range bk.Groups {
			var u int
			var tot int64
			for _, sg := range g.SubGroups {
				u += sg.Units
				if sg.Tokens.Total.Value != nil {
					tot += *sg.Tokens.Total.Value
				}
			}
			if u != g.Units {
				t.Fatalf("bucket %s group %s: subgroup units %d != parent %d", bk.Period, g.Key, u, g.Units)
			}
			if g.Tokens.Total.Value != nil && tot != *g.Tokens.Total.Value {
				t.Fatalf("bucket %s group %s: subgroup tokens %d != parent %d", bk.Period, g.Key, tot, *g.Tokens.Total.Value)
			}
		}
	}
	// Validation: invalid and duplicate second dimensions are rejected.
	if _, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", ThenBy: "planet"}); err == nil {
		t.Fatal("want error for bad then-by")
	}
	if _, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", ThenBy: "repo"}); err == nil {
		t.Fatal("want error for then-by == group-by")
	}
	if _, err := BuildInsights(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", ThenBy: "model"}); err == nil {
		t.Fatal("want error for then-by on insights")
	}
}

func TestBreakdownSingleDimensionJSONUnchanged(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if b.ThenBy != "" {
		t.Fatalf("then_by %q", b.ThenBy)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "then_by") || strings.Contains(string(raw), "subgroups") {
		t.Fatalf("single-dimension JSON must omit two-level fields: %s", raw)
	}
	for _, bk := range b.Buckets {
		for _, g := range bk.Groups {
			if g.SubGroups != nil {
				t.Fatalf("single-dimension group carries subgroups: %+v", g)
			}
		}
	}
}

func TestBreakdownUnavailableVsZero(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "model"})
	if err != nil {
		t.Fatal(err)
	}
	// 2026-10-11 bucket: one observation has all-nil tokens, one has nil cache_read.
	day := b.Buckets[1]
	if day.Tokens.Total.Unavailable != 1 {
		t.Fatalf("total unavailable want 1, got %+v", day.Tokens.Total)
	}
	if day.Tokens.CacheRead.Unavailable != 2 {
		t.Fatalf("cache_read unavailable want 2, got %+v", day.Tokens.CacheRead)
	}
	if day.Tokens.Total.Value == nil || *day.Tokens.Total.Value != 600 {
		t.Fatalf("day2 total %+v", day.Tokens.Total)
	}
}

func TestBreakdownModelTypeUsesSharedClassifier(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "month", GroupBy: "model-type"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Buckets) != 1 || b.Buckets[0].Period != "2026-10" {
		t.Fatalf("month bucket %+v", b.Buckets)
	}
	keys := map[string]bool{}
	for _, g := range b.Buckets[0].Groups {
		keys[g.Key] = true
	}
	if !keys["deepseek"] || !keys["claude"] {
		t.Fatalf("model-type keys %+v", b.Buckets[0].Groups)
	}
}

func TestBreakdownRoleBucketsUnassigned(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "role"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bk := range b.Buckets {
		if len(bk.Groups) != 1 || bk.Groups[0].Key != "unassigned" {
			t.Fatalf("role groups %+v", bk.Groups)
		}
	}
}

func TestBreakdownRoleAndModelTypeFilters(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", ModelType: "deepseek"})
	if err != nil {
		t.Fatal(err)
	}
	if b.Units != 2 {
		t.Fatalf("model-type filter units want 2, got %d", b.Units)
	}
	b, err = BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", Role: "unassigned"})
	if err != nil {
		t.Fatal(err)
	}
	if b.Units != 5 {
		t.Fatalf("role=unassigned keeps all 5 units, got %d", b.Units)
	}
	b, err = BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", Role: "coordinator"})
	if err != nil {
		t.Fatal(err)
	}
	if b.Units != 0 || len(b.Buckets) != 0 {
		t.Fatalf("role=coordinator honestly empty: units=%d buckets=%d", b.Units, len(b.Buckets))
	}
	if len(b.Caveats) == 0 {
		t.Fatal("empty filtered result must still carry caveats")
	}
}

func TestBreakdownFiltersAndValidation(t *testing.T) {
	b, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", Projects: []string{"alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if b.Units != 3 {
		t.Fatalf("repo filter units want 3, got %d", b.Units)
	}
	since, _ := time.Parse(time.RFC3339, "2026-10-11T00:00:00Z")
	b, err = BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo", Since: since})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Buckets) != 1 || b.Buckets[0].Period != "2026-10-11" {
		t.Fatalf("since filter %+v", b.Buckets)
	}
	if _, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "fortnight", GroupBy: "repo"}); err == nil {
		t.Fatal("want error for bad granularity")
	}
	if _, err := BuildBreakdown(fixtureResult(), Filter{Granularity: "day", GroupBy: "planet"}); err == nil {
		t.Fatal("want error for bad group-by")
	}
	if _, err := BuildInsights(fixtureResult(), Filter{Granularity: "bogus", GroupBy: "repo"}); err == nil {
		t.Fatal("want error for bad insights granularity")
	}
}

func TestBreakdownMinuteBuckets(t *testing.T) {
	res := local.Result{
		Observations: []local.Observation{
			mkObs("2026-10-10T10:00:30Z", "alpha", "m", "p", "pi", "s1", pv(10), pv(10), nil, nil, nil, pv(20), ""),
			mkObs("2026-10-10T10:00:45Z", "alpha", "m", "p", "pi", "s1", pv(10), pv(10), nil, nil, nil, pv(20), ""),
			mkObs("2026-10-10T10:01:10Z", "alpha", "m", "p", "pi", "s2", pv(5), pv(5), nil, nil, nil, pv(10), ""),
			mkObs("2026-10-10T10:59:59Z", "beta", "m", "p", "pi", "s3", pv(7), pv(7), nil, nil, nil, pv(14), ""),
			mkObs("2026-10-10T11:00:00Z", "beta", "m", "p", "pi", "s4", pv(3), pv(3), nil, nil, nil, pv(6), ""),
		},
	}
	b, err := BuildBreakdown(res, Filter{Granularity: "minute", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"2026-10-10 10:00", "2026-10-10 10:01", "2026-10-10 10:59", "2026-10-10 11:00"}
	if len(b.Buckets) != len(want) {
		t.Fatalf("want %d minute buckets, got %d: %+v", len(want), len(b.Buckets), b.Buckets)
	}
	for i, p := range want {
		if b.Buckets[i].Period != p {
			t.Fatalf("bucket %d period want %q, got %q", i, p, b.Buckets[i].Period)
		}
	}
	if b.Buckets[0].Units != 2 {
		t.Fatalf("10:00 bucket units want 2, got %d", b.Buckets[0].Units)
	}
	if b.Buckets[0].Start != "2026-10-10T10:00:00Z" || b.Buckets[0].End != "2026-10-10T10:01:00Z" {
		t.Fatalf("10:00 bucket bounds %+v", b.Buckets[0])
	}
}

func TestBreakdownEmptyResult(t *testing.T) {
	b, err := BuildBreakdown(local.Result{}, Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Buckets) != 0 || b.Units != 0 {
		t.Fatalf("empty state %+v", b)
	}
	if len(b.Caveats) == 0 {
		t.Fatal("empty result must still carry caveats")
	}
}

// TestInsightsDriversAndCache pins the drivers half of the insights payload.
// The cache half is gone with the rival denominator: this package holds no
// cache rate at all (TestNoRivalCacheRate proves the absence).
func TestInsightsDriversAndCache(t *testing.T) {
	in, err := BuildInsights(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.TopRepos) != 2 || in.TopRepos[0].Key != "alpha" {
		t.Fatalf("top repos %+v", in.TopRepos)
	}
	if len(in.TopModels) != 2 || in.TopModels[0].Key != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("top models %+v", in.TopModels)
	}
	if in.SchemaVersion != SchemaVersion {
		t.Fatalf("schema version %d, want %d", in.SchemaVersion, SchemaVersion)
	}
	if len(in.Caveats) < 3 {
		t.Fatalf("insights must carry coverage, nonadditive, and era caveats: %+v", in.Caveats)
	}
	foundEra := false
	for _, c := range in.Caveats {
		if len(c) > 20 && strContains(c, "Era") {
			foundEra = true
		}
	}
	if !foundEra {
		t.Fatalf("era-split caveat missing: %+v", in.Caveats)
	}
}

// TestNoRivalCacheRate is a source scan of this package: the rival cache
// denominator (cached ÷ input + output + cache_read) is deleted, not
// out-voted, and `aggregate` must not grow a second cache rate.
func TestNoRivalCacheRate(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		text := string(src)
		for _, banned := range []struct{ token, why string }{
			{"CacheEfficiency", "the rival cache type"},
			{"DenominatorTokens", "the rival cache denominator accumulator"},
		} {
			if strings.Contains(text, banned.token) {
				t.Fatalf("%s carries %s (%q): the one cache rate is derive.CacheRate", name, banned.why, banned.token)
			}
		}
		if name == "breakdown.go" && strings.Contains(text, `json:"cache"`) {
			t.Fatalf("%s carries the insights cache key (%q): the one cache rate is derive.CacheRate", name, `json:"cache"`)
		}
	}
}

func strContains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestInsightsAnomalyVsTrailingMedian(t *testing.T) {
	var obs []local.Observation
	base, _ := time.Parse(time.RFC3339, "2026-10-01T12:00:00Z")
	for d := 0; d < 7; d++ {
		ts := base.AddDate(0, 0, d)
		obs = append(obs, mkObs(ts.Format(time.RFC3339), "alpha", "m", "p", "pi", "s", pv(60), pv(40), nil, nil, nil, pv(100), ""))
	}
	spike := base.AddDate(0, 0, 7)
	obs = append(obs, mkObs(spike.Format(time.RFC3339), "alpha", "m", "p", "pi", "s", pv(600), pv(400), nil, nil, nil, pv(1000), ""))
	in, err := BuildInsights(local.Result{Observations: obs}, Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.AnomalyDays) != 1 || in.AnomalyDays[0].Day != "2026-10-08" {
		t.Fatalf("anomalies %+v", in.AnomalyDays)
	}
	if in.AnomalyDays[0].TrailingMedian != 100 {
		t.Fatalf("median %+v", in.AnomalyDays[0])
	}
}

func TestInsightsExpensiveSessions(t *testing.T) {
	in, err := BuildInsights(fixtureResult(), Filter{Granularity: "day", GroupBy: "repo"})
	if err != nil {
		t.Fatal(err)
	}
	if len(in.ExpensiveSessions) == 0 {
		t.Fatal("want expensive sessions")
	}
	top := in.ExpensiveSessions[0]
	if top.Ref != "session-1" || top.TotalTokens != 1450 {
		t.Fatalf("top session %+v", top)
	}
	for _, s := range in.ExpensiveSessions {
		if s.Ref == "" || len(s.Ref) < 9 || s.Ref[:8] != "session-" {
			t.Fatalf("ordinal ref %+v", s)
		}
	}
}

func TestCostTotalSeparatesGrainsAndPricesSubscriptions(t *testing.T) {
	tm := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	res := local.Result{
		Observations: []local.Observation{
			{
				Agent: "pi", ID: "m1", Repo: "r", Provider: "deepseek", Model: "deepseek-v4.1-flash",
				Grain: "transcript", Time: tm, Disposition: "included",
				Tokens: local.Tokens{Input: otok(pv(1000)), Output: otok(pv(500)), CacheRead: otok(pv(0)), CacheWrite: otok(pv(0))},
			},
			{
				Agent: "gemini", ID: "s1", Repo: "r", Provider: "codex", Model: "gpt-5.4",
				Grain: "session", Time: tm, Disposition: "included",
				Tokens: local.Tokens{Input: otok(pv(1000)), Output: otok(pv(500)), CacheRead: otok(pv(0)), CacheWrite: otok(pv(0))},
			},
		},
	}
	fee := 200.0
	capTok := int64(1_000_000)
	measured := tm
	subs := []pricing.Subscription{{
		Route:          "codex",
		FeeUSD:         &fee,
		Period:         "30d",
		CapacityTokens: &capTok,
		Models:         []string{"gpt-5.4"},
		MeasuredAt:     &measured,
	}}
	b, err := BuildBreakdown(res, Filter{Granularity: "day", GroupBy: "repo", Subscriptions: subs, CardVersion: "streamlake-floor@2026-10-21"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Buckets) != 1 {
		t.Fatalf("buckets = %d, want 1", len(b.Buckets))
	}
	cost := b.Buckets[0].Cost
	if cost.Grain != "mixed_grains_not_pooled" || cost.USD != nil || cost.NullReason != "mixed_grains_not_pooled" {
		t.Fatalf("mixed grains must not pool in CostTotal: %+v", cost)
	}
	if len(cost.ByGrain) != 2 {
		t.Fatalf("expected 2 per-grain entries in ByGrain, got %+v", cost.ByGrain)
	}
	if cost.ByGrain["transcript"].ActualUSD == nil {
		t.Fatalf("expected metered actual_usd on transcript grain: %+v", cost.ByGrain["transcript"])
	}
	if cost.ByGrain["session"].ShadowUSD == nil || *cost.ByGrain["session"].ShadowUSD <= 0 {
		t.Fatalf("expected subscription shadow_usd on session grain: %+v", cost.ByGrain["session"])
	}
}

func TestFilterTagsRequiresResolvedWindow(t *testing.T) {
	f := Filter{Granularity: "day", GroupBy: "repo", Tags: []string{"sprint-1"}}
	if err := f.Validate(); err == nil {
		t.Fatal("expected Validate to reject Filter.Tags without resolved window")
	}
	f.TagSince = time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	if err := f.Validate(); err != nil {
		t.Fatalf("Validate with TagSince err = %v", err)
	}
}
