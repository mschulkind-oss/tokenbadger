package main

// Explore API tests (S3): handler JSON == core JSON for the same fixture
// and filter (the S2 parity pattern extended to HTTP), golden/contract
// cases for bad params and empty windows, plus the shared-scan assertion.

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/aggregate"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
)

// exploreFixtureResult is the shared fixture in internal/localfixture; the
// derive, pricing and HTTP tests all price the same rows.
func exploreFixtureResult() local.Result {
	return localfixture.Result()
}

func withExploreFixture(t *testing.T, res local.Result) {
	t.Helper()
	old := exploreScan
	exploreScan = func(cacheDir string) local.Result { return res }
	t.Cleanup(func() { exploreScan = old })
}

// TestExploreSnapshotSharesOneScan proves the S3 perf fix structurally:
// sequential breakdown+insights requests (and repeats) reuse one shared
// scan instead of re-scanning per request. Timing-independent: it counts
// scan invocations, not wall time. The ttl lives on the cache itself, and
// the non-nil wake channel makes the freshness explicit: a stale snapshot
// would nudge the warmer on the second request, which the tail check
// catches (with a tiny ttl this test fails).
func TestExploreSnapshotSharesOneScan(t *testing.T) {
	calls := 0
	fixture := exploreFixtureResult()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1),
		ttl:  time.Hour,
		scan: func(cacheDir string) local.Result {
			calls++
			return fixture
		},
	}
	mux := http.NewServeMux()
	registerExploreRoutes(mux, cache, "")
	for _, path := range []string{
		"/api/v1/explore/breakdown?granularity=day",
		"/api/v1/explore/insights?granularity=day",
		"/api/v1/explore/breakdown?granularity=month&group_by=model",
		"/api/v1/explore/buckets?granularity=day",
	} {
		rec := getExplore(t, mux, path)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status %d; expected 200", path, rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("want 1 shared scan for 4 requests, got %d", calls)
	}
	select {
	case <-cache.wake:
		t.Fatal("a request nudged the warmer: the snapshot went stale despite its hour-long ttl")
	default:
	}
}

func getExplore(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestExploreBreakdownParityWithCore(t *testing.T) {
	res := exploreFixtureResult()
	withExploreFixture(t, res)
	handler := setupTestWebHandler(t)

	path := "/api/v1/explore/breakdown?granularity=day&group_by=repo&since=2026-10-10T00:00:00Z&as_of=2026-10-12T00:00:00Z"
	rec := getExplore(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.Breakdown
	decodeData(t, rec.Body.Bytes(), &httpOut)
	since, _ := time.Parse(time.RFC3339, "2026-10-10T00:00:00Z")
	asOf, _ := time.Parse(time.RFC3339, "2026-10-12T00:00:00Z")
	coreOut, err := aggregate.BuildBreakdown(res, aggregate.Filter{
		Since: since, AsOf: asOf, Granularity: "day", GroupBy: "repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if httpOut.SchemaVersion != aggregate.SchemaVersion || len(httpOut.Buckets) != 2 {
		t.Fatalf("unexpected buckets: %s", hj)
	}
	if len(httpOut.Caveats) == 0 {
		t.Fatalf("expected caveats in envelope: %s", hj)
	}
}

func TestExploreInsightsParityWithCore(t *testing.T) {
	res := exploreFixtureResult()
	withExploreFixture(t, res)
	handler := setupTestWebHandler(t)

	path := "/api/v1/explore/insights?granularity=day&group_by=repo&since=2026-10-10T00:00:00Z&as_of=2026-10-12T00:00:00Z"
	rec := getExplore(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.Insights
	decodeData(t, rec.Body.Bytes(), &httpOut)
	since, _ := time.Parse(time.RFC3339, "2026-10-10T00:00:00Z")
	asOf, _ := time.Parse(time.RFC3339, "2026-10-12T00:00:00Z")
	coreOut, err := aggregate.BuildInsights(res, aggregate.Filter{
		Since: since, AsOf: asOf, Granularity: "day", GroupBy: "repo",
	})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if httpOut.SchemaVersion != aggregate.SchemaVersion || len(httpOut.TopRepos) == 0 {
		t.Fatalf("unexpected insights: %s", hj)
	}
}

func TestExploreBreakdownThenBy(t *testing.T) {
	res := exploreFixtureResult()
	withExploreFixture(t, res)
	handler := setupTestWebHandler(t)
	path := "/api/v1/explore/breakdown?granularity=day&group_by=repo&then_by=model"
	rec := getExplore(t, handler, path)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var httpOut aggregate.Breakdown
	decodeData(t, rec.Body.Bytes(), &httpOut)
	// An open window (no bound, no range) still applies the snapshot instant
	// it read, so the core filter is given that same as_of (PA-12, plan §7.1).
	var env struct {
		AsOf time.Time `json:"as_of"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	coreOut, err := aggregate.BuildBreakdown(res, aggregate.Filter{Granularity: "day", GroupBy: "repo", ThenBy: "model", AsOf: env.AsOf})
	if err != nil {
		t.Fatal(err)
	}
	hj, _ := json.Marshal(httpOut)
	cj, _ := json.Marshal(coreOut)
	if string(hj) != string(cj) {
		t.Fatalf("parity mismatch:\nhttp: %s\ncore: %s", hj, cj)
	}
	if httpOut.ThenBy != "model" {
		t.Fatalf("then_by %q", httpOut.ThenBy)
	}
	// 2026-10-10: alpha splits into m2 (50) + m1 (20) on the same
	// bucket; beta has the single subgroup m1 (30).
	day := httpOut.Buckets[0]
	byKey := map[string]aggregate.GroupRow{}
	for _, g := range day.Groups {
		byKey[g.Key] = g
		// Parent reconciliation and descending subgroup order.
		var u int
		var tot int64
		for i, sg := range g.SubGroups {
			u += sg.Units
			if sg.Tokens.Total.Value != nil {
				tot += *sg.Tokens.Total.Value
			}
			if i > 0 && g.SubGroups[i-1].Tokens.Total.Value != nil && sg.Tokens.Total.Value != nil && *g.SubGroups[i-1].Tokens.Total.Value < *sg.Tokens.Total.Value {
				t.Fatalf("group %s subgroups not descending: %+v", g.Key, g.SubGroups)
			}
		}
		if u != g.Units || g.Tokens.Total.Value == nil || tot != *g.Tokens.Total.Value {
			t.Fatalf("group %s subgroups (units %d, tokens %d) do not reconcile to parent (%d, %+v)", g.Key, u, tot, g.Units, g.Tokens.Total)
		}
	}
	alpha := byKey["alpha"]
	if alpha.Units != 2 || alpha.Tokens.Total.Value == nil || *alpha.Tokens.Total.Value != 70 {
		t.Fatalf("alpha parent want 2u/70, got %+v", alpha)
	}
	if len(alpha.SubGroups) != 2 {
		t.Fatalf("alpha must split into 2 subgroups, got %+v", alpha.SubGroups)
	}
	if s := alpha.SubGroups[0]; s.Key != "m2" || s.Units != 1 || s.Tokens.Total.Value == nil || *s.Tokens.Total.Value != 50 {
		t.Fatalf("alpha subgroup[0] want m2 1u/50, got %+v", s)
	}
	if s := alpha.SubGroups[1]; s.Key != "m1" || s.Units != 1 || s.Tokens.Total.Value == nil || *s.Tokens.Total.Value != 20 {
		t.Fatalf("alpha subgroup[1] want m1 1u/20, got %+v", s)
	}
	beta := byKey["beta"]
	if len(beta.SubGroups) != 1 || beta.SubGroups[0].Key != "m1" || beta.SubGroups[0].Units != 1 || beta.SubGroups[0].Tokens.Total.Value == nil || *beta.SubGroups[0].Tokens.Total.Value != 30 {
		t.Fatalf("beta subgroup want m1 1u/30, got %+v", beta.SubGroups)
	}
}

// exploreCostedFixtureResult seeds one day bucket where parents split
// into 2+ subgroups with DISTINCT costs (the pre-existing fixtures set
// no ActualUSD, so Cost.USD was nil and cost reconciliation was never
// asserted), and where token-descending order differs from cost order
// inside alpha (m2: 60 tok/$0.15 before m1: 20 tok/$0.30).
func exploreCostedFixtureResult() local.Result {
	i := func(n int64) *int64 { return &n }
	tok := func(v int64) local.Token { return local.Token{Value: i(v), Fidelity: "observed"} }
	mk := func(ts, repo, model, provider string, total int64, cost string) local.Observation {
		t, _ := time.Parse(time.RFC3339, ts)
		c := cost
		return local.Observation{
			IdentityKey: "costed-" + ts + repo + model,
			Disposition: "included",
			Agent:       "pi",
			Repo:        repo,
			Model:       model,
			Provider:    provider,
			Time:        t.UTC(),
			ActualUSD:   &c,
			Tokens: local.Tokens{
				Input: tok(10), Output: tok(5), CacheRead: tok(4),
				CacheWrite: tok(1), Reasoning: tok(0), Total: tok(total),
			},
		}
	}
	return local.Result{Observations: []local.Observation{
		mk("2026-10-10T01:00:00Z", "alpha", "m1", "openrouter", 20, "0.30"),
		mk("2026-10-10T02:00:00Z", "alpha", "m2", "direct", 50, "0.10"),
		mk("2026-10-10T03:00:00Z", "alpha", "m2", "direct", 10, "0.05"),
		mk("2026-10-10T04:00:00Z", "beta", "m1", "openrouter", 30, "0.20"),
		mk("2026-10-10T05:00:00Z", "beta", "m2", "direct", 60, "0.40"),
	}}
}

func decodeExploreBreakdown(t *testing.T, rec *httptest.ResponseRecorder, path string) aggregate.Breakdown {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status %d; expected 200 (body %s)", path, rec.Code, rec.Body.String())
	}
	var out aggregate.Breakdown
	decodeData(t, rec.Body.Bytes(), &out)
	return out
}

func findGroupRow(t *testing.T, rows []aggregate.GroupRow, key string) aggregate.GroupRow {
	t.Helper()
	for _, r := range rows {
		if r.Key == key {
			return r
		}
	}
	t.Fatalf("group %q not in %+v", key, rows)
	return aggregate.GroupRow{}
}

func assertCost(t *testing.T, label string, got aggregate.CostTotal, wantUSD float64, wantUnits int) {
	t.Helper()
	if got.USD == nil || math.Abs(*got.USD-wantUSD) > 1e-9 || got.Units != wantUnits || got.Unavailable != 0 {
		t.Fatalf("%s cost want $%.2f/%du/0-unavailable, got %+v", label, wantUSD, wantUnits, got)
	}
}

// assertTwoLevelReconciles checks descending order at both levels and
// that subgroup units, token totals AND cost sums reconcile to parent.
func assertTwoLevelReconciles(t *testing.T, out aggregate.Breakdown) {
	t.Helper()
	for _, bk := range out.Buckets {
		for gi, g := range bk.Groups {
			if gi > 0 && bk.Groups[gi-1].Tokens.Total.Value != nil && g.Tokens.Total.Value != nil && *bk.Groups[gi-1].Tokens.Total.Value < *g.Tokens.Total.Value {
				t.Fatalf("bucket %s groups not descending: %+v", bk.Period, bk.Groups)
			}
			var units, costUnits int
			var tot int64
			var usd float64
			for si, sg := range g.SubGroups {
				if si > 0 && g.SubGroups[si-1].Tokens.Total.Value != nil && sg.Tokens.Total.Value != nil && *g.SubGroups[si-1].Tokens.Total.Value < *sg.Tokens.Total.Value {
					t.Fatalf("bucket %s group %s subgroups not descending: %+v", bk.Period, g.Key, g.SubGroups)
				}
				units += sg.Units
				costUnits += sg.Cost.Units
				if sg.Tokens.Total.Value != nil {
					tot += *sg.Tokens.Total.Value
				}
				if sg.Cost.USD != nil {
					usd += *sg.Cost.USD
				}
			}
			if units != g.Units || g.Tokens.Total.Value == nil || tot != *g.Tokens.Total.Value || g.Cost.USD == nil || math.Abs(usd-*g.Cost.USD) > 1e-9 || costUnits != g.Cost.Units {
				t.Fatalf("bucket %s group %s: subgroups (units %d, tokens %d, cost $%v/%du) do not reconcile to parent (%d, %+v, %+v)", bk.Period, g.Key, units, tot, usd, costUnits, g.Units, g.Tokens.Total, g.Cost)
			}
		}
	}
}

// TestExploreBreakdownThenByCostedCacheEndToEnd is the strictly-stronger
// HTTP proof missing from TestExploreBreakdownThenBy: distinct COSTS
// (previously nil/unasserted), and the snapshot-cache path — the second
// identical request must serve the same two-level shape with no rescan and
// no stale-snapshot nudge. Routes come from the production registration
// (registerExploreRoutes); the cache is owned by the test so its ttl is
// pinned on the cache itself.
func TestExploreBreakdownThenByCostedCacheEndToEnd(t *testing.T) {
	calls := 0
	fixture := exploreCostedFixtureResult()
	// ttl on the cache itself, plus a wake channel so the freshness claim
	// is asserted below rather than implied by an unconsumed channel.
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1),
		ttl:  time.Hour,
		scan: func(cacheDir string) local.Result { calls++; return fixture },
	}
	mux := http.NewServeMux()
	registerExploreRoutes(mux, cache, "")
	path := "/api/v1/explore/breakdown?granularity=day&group_by=repo&then_by=model"
	first := getExplore(t, mux, path)
	out := decodeExploreBreakdown(t, first, path)
	second := getExplore(t, mux, path)
	cached := decodeExploreBreakdown(t, second, path)
	if calls != 1 {
		t.Fatalf("second request must hit snapshot cache: scans=%d, want 1", calls)
	}
	select {
	case <-cache.wake:
		t.Fatal("second request nudged the warmer: the snapshot went stale despite its hour-long ttl")
	default:
	}
	if first.Body.String() != second.Body.String() {
		t.Fatalf("cached response differs:\nfirst: %s\nsecond: %s", first.Body.String(), second.Body.String())
	}
	if out.GroupBy != "repo" || out.ThenBy != "model" || out.Units != 5 || len(out.Buckets) != 1 {
		t.Fatalf("envelope group_by=%q then_by=%q units=%d buckets=%d", out.GroupBy, out.ThenBy, out.Units, len(out.Buckets))
	}
	assertTwoLevelReconciles(t, out)
	assertTwoLevelReconciles(t, cached)
	groups := out.Buckets[0].Groups
	if len(groups) != 2 || groups[0].Key != "beta" || groups[1].Key != "alpha" {
		t.Fatalf("parent order want [beta(90) alpha(80)], got %+v", groups)
	}
	beta := findGroupRow(t, groups, "beta")
	assertCost(t, "beta", beta.Cost, 0.60, 2)
	if len(beta.SubGroups) != 2 || beta.SubGroups[0].Key != "m2" || beta.SubGroups[1].Key != "m1" {
		t.Fatalf("beta subgroups want [m2 m1], got %+v", beta.SubGroups)
	}
	assertCost(t, "beta/m2", beta.SubGroups[0].Cost, 0.40, 1)
	assertCost(t, "beta/m1", beta.SubGroups[1].Cost, 0.20, 1)
	alpha := findGroupRow(t, groups, "alpha")
	assertCost(t, "alpha", alpha.Cost, 0.45, 3)
	if len(alpha.SubGroups) != 2 || alpha.SubGroups[0].Key != "m2" || alpha.SubGroups[0].Units != 2 || alpha.SubGroups[1].Key != "m1" || alpha.SubGroups[1].Units != 1 {
		t.Fatalf("alpha subgroups want [m2(2u) m1(1u)] token-descending despite cost order, got %+v", alpha.SubGroups)
	}
	assertCost(t, "alpha/m2", alpha.SubGroups[0].Cost, 0.15, 2)
	assertCost(t, "alpha/m1", alpha.SubGroups[1].Cost, 0.30, 1)
}

// TestExploreBreakdownThenByReversedDimensions proves then_by is a real
// second dimension: model&then_by=repo transposes repo&then_by=model
// over the same fixture (same grand totals, swapped parent/subgroup keys).
func TestExploreBreakdownThenByReversedDimensions(t *testing.T) {
	withExploreFixture(t, exploreCostedFixtureResult())
	handler := setupTestWebHandler(t)
	path := "/api/v1/explore/breakdown?granularity=day&group_by=model&then_by=repo"
	out := decodeExploreBreakdown(t, getExplore(t, handler, path), path)
	if out.GroupBy != "model" || out.ThenBy != "repo" || out.Units != 5 || len(out.Buckets) != 1 {
		t.Fatalf("envelope group_by=%q then_by=%q units=%d buckets=%d", out.GroupBy, out.ThenBy, out.Units, len(out.Buckets))
	}
	assertTwoLevelReconciles(t, out)
	groups := out.Buckets[0].Groups
	if len(groups) != 2 || groups[0].Key != "m2" || groups[1].Key != "m1" {
		t.Fatalf("parent order want [m2(120) m1(50)], got %+v", groups)
	}
	m2 := findGroupRow(t, groups, "m2")
	assertCost(t, "m2", m2.Cost, 0.55, 3)
	// alpha and beta tie at 60 tokens under m2: key-ascending tie-break.
	if len(m2.SubGroups) != 2 || m2.SubGroups[0].Key != "alpha" || m2.SubGroups[0].Units != 2 || m2.SubGroups[1].Key != "beta" || m2.SubGroups[1].Units != 1 {
		t.Fatalf("m2 subgroups want [alpha(2u/60) beta(1u/60)], got %+v", m2.SubGroups)
	}
	assertCost(t, "m2/alpha", m2.SubGroups[0].Cost, 0.15, 2)
	assertCost(t, "m2/beta", m2.SubGroups[1].Cost, 0.40, 1)
	m1 := findGroupRow(t, groups, "m1")
	assertCost(t, "m1", m1.Cost, 0.50, 2)
	if len(m1.SubGroups) != 2 || m1.SubGroups[0].Key != "beta" || m1.SubGroups[1].Key != "alpha" {
		t.Fatalf("m1 subgroups want [beta(30) alpha(20)], got %+v", m1.SubGroups)
	}
	assertCost(t, "m1/beta", m1.SubGroups[0].Cost, 0.20, 1)
	assertCost(t, "m1/alpha", m1.SubGroups[1].Cost, 0.30, 1)
}

// TestExploreBreakdownThenByWithFilter proves then_by still partitions
// correctly when combined with repo= and provider= filters over HTTP.
func TestExploreBreakdownThenByWithFilter(t *testing.T) {
	withExploreFixture(t, exploreCostedFixtureResult())
	handler := setupTestWebHandler(t)
	for _, tc := range []struct {
		path        string
		wantUnits   int
		wantParents []string
		parent      string
		wantSubs    []string
		parentCost  float64
	}{
		{"/api/v1/explore/breakdown?granularity=day&group_by=repo&then_by=model&repo=alpha", 3, []string{"alpha"}, "alpha", []string{"m2", "m1"}, 0.45},
		{"/api/v1/explore/breakdown?granularity=day&group_by=repo&then_by=model&provider=direct", 3, []string{"alpha", "beta"}, "alpha", []string{"m2"}, 0.15},
	} {
		out := decodeExploreBreakdown(t, getExplore(t, handler, tc.path), tc.path)
		if out.Units != tc.wantUnits || len(out.Buckets) != 1 || len(out.Buckets[0].Groups) != len(tc.wantParents) {
			t.Fatalf("%s: units=%d buckets=%+v, want %d units/%v", tc.path, out.Units, out.Buckets, tc.wantUnits, tc.wantParents)
		}
		for i, k := range tc.wantParents {
			if out.Buckets[0].Groups[i].Key != k {
				t.Fatalf("%s: parent[%d]=%q want %q (%+v)", tc.path, i, out.Buckets[0].Groups[i].Key, k, out.Buckets[0].Groups)
			}
		}
		assertTwoLevelReconciles(t, out)
		parent := findGroupRow(t, out.Buckets[0].Groups, tc.parent)
		assertCost(t, tc.path+" "+tc.parent, parent.Cost, tc.parentCost, parent.Cost.Units)
		if len(parent.SubGroups) != len(tc.wantSubs) {
			t.Fatalf("%s: %s subgroups %+v, want keys %v", tc.path, tc.parent, parent.SubGroups, tc.wantSubs)
		}
		for i, k := range tc.wantSubs {
			if parent.SubGroups[i].Key != k {
				t.Fatalf("%s: %s subgroup[%d]=%q want %q", tc.path, tc.parent, i, parent.SubGroups[i].Key, k)
			}
		}
	}
}

func TestParseExploreFilterThenBy(t *testing.T) {
	for path, want := range map[string]string{
		"/api/v1/explore/breakdown?then_by=model":                   "model",
		"/api/v1/explore/breakdown?then_by=planet":                  "",
		"/api/v1/explore/breakdown?then_by=repo":                    "", // equals default group_by=repo
		"/api/v1/explore/breakdown?group_by=model&then_by=provider": "provider",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		f, _, err := parseExploreFilter(req, "", time.Time{})
		if want == "" {
			if err == nil {
				t.Errorf("GET %s: want error, got filter %+v", path, f)
			}
			continue
		}
		if err != nil {
			t.Errorf("GET %s: %v", path, err)
		} else if f.ThenBy != want {
			t.Errorf("GET %s: ThenBy %q want %q", path, f.ThenBy, want)
		}
	}
}

func TestExploreAliasesMatchBreakdown(t *testing.T) {
	withExploreFixture(t, exploreFixtureResult())
	handler := setupTestWebHandler(t)
	q := "?granularity=month&group_by=model"
	base := getExplore(t, handler, "/api/v1/explore/breakdown"+q)
	for _, alias := range []string{"/api/v1/explore/buckets", "/api/v1/explore/detail"} {
		rec := getExplore(t, handler, alias+q)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status %d; expected 200", alias, rec.Code)
		}
		var got, want aggregate.Breakdown
		decodeData(t, rec.Body.Bytes(), &got)
		decodeData(t, base.Body.Bytes(), &want)
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want)
		if string(gj) != string(wj) {
			t.Fatalf("alias %s differs from breakdown:\n%s\n%s", alias, gj, wj)
		}
	}
}

func TestExploreBadParams(t *testing.T) {
	withExploreFixture(t, exploreFixtureResult())
	handler := setupTestWebHandler(t)
	cases := map[string]string{
		"/api/v1/explore/breakdown?granularity=fortnight":                                 "granularity",
		"/api/v1/explore/breakdown?group_by=planet":                                       "group-by",
		"/api/v1/explore/breakdown?since=not-a-time":                                      "timestamp_invalid",
		"/api/v1/explore/breakdown?since=2026-10-12T00:00:00Z&as_of=2026-10-10T00:00:00Z": "since_not_before_as_of",
		"/api/v1/explore/insights?granularity=fortnight":                                  "granularity",
		"/api/v1/explore/insights?group_by=planet":                                        "group-by",
		"/api/v1/explore/breakdown?then_by=planet":                                        "then-by",
		"/api/v1/explore/breakdown?group_by=repo&then_by=repo":                            "then-by",
		"/api/v1/explore/insights?group_by=repo&then_by=model":                            "then-by",
	}
	for path, want := range cases {
		rec := getExplore(t, handler, path)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status %d; expected 400", path, rec.Code)
			continue
		}
		var obj map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &obj); err != nil || obj["error"] == "" {
			t.Errorf("GET %s: want JSON {error}, got %q", path, rec.Body.String())
			continue
		}
		if !containsFold(obj["error"], want) {
			t.Errorf("GET %s: error %q should mention %q", path, obj["error"], want)
		}
	}
}

func TestExploreEmptyWindow(t *testing.T) {
	withExploreFixture(t, exploreFixtureResult())
	handler := setupTestWebHandler(t)
	rec := getExplore(t, handler, "/api/v1/explore/breakdown?since=2020-01-01T00:00:00Z&as_of=2020-02-01T00:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty window status %d; expected 200", rec.Code)
	}
	var out aggregate.Breakdown
	decodeData(t, rec.Body.Bytes(), &out)
	if len(out.Buckets) != 0 || out.Units != 0 {
		t.Fatalf("want explainable empty result, got %+v", out)
	}
	if len(out.Caveats) == 0 {
		t.Fatalf("empty result must still carry caveats")
	}
	rec = getExplore(t, handler, "/api/v1/explore/insights?since=2020-01-01T00:00:00Z&as_of=2020-02-01T00:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("insights empty window status %d; expected 200", rec.Code)
	}
	var in aggregate.Insights
	decodeData(t, rec.Body.Bytes(), &in)
	if in.Units != 0 || len(in.Caveats) == 0 {
		t.Fatalf("want explainable empty insights, got %+v", in)
	}
}

// TestExploreSnapshotAgeHeader proves the P2 disclosure: every Explore
// response carries X-Snapshot-At outside the parity-compared core
// payload, and it equals the serving snapshot's instant.
func TestExploreSnapshotAgeHeader(t *testing.T) {
	withExploreFixture(t, exploreFixtureResult())
	cache := &exploreSnapshotCache{}
	for path, serve := range map[string]http.HandlerFunc{
		"/api/v1/explore/breakdown?granularity=day": serveExploreBreakdown(cache, ""),
		"/api/v1/explore/insights?granularity=day":  serveExploreInsights(cache, ""),
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		serve.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status %d; expected 200", path, rec.Code)
		}
		got := rec.Header().Get("X-Snapshot-At")
		if got == "" {
			t.Fatalf("GET %s: missing X-Snapshot-At header", path)
		}
		want := cache.at.UTC().Format(time.RFC3339Nano)
		if got != want {
			t.Fatalf("GET %s: X-Snapshot-At %q != snapshot time %q", path, got, want)
		}
	}
}

// TestExploreSnapshotStaleWhileRevalidate proves the D3 fix: once a
// snapshot exists, a request past the TTL is served the built snapshot
// immediately (no inline scan on the request path) and instead nudges
// the background warmer via the wake channel. On the live corpus a cold
// scan (194s measured) far exceeds the 120s TTL, so the old
// scan-on-request behaviour pinned Explore on "Loading…" for minutes.
func TestExploreSnapshotStaleWhileRevalidate(t *testing.T) {
	calls := 0
	old := exploreScan
	exploreScan = func(cacheDir string) local.Result {
		calls++
		return exploreFixtureResult()
	}
	t.Cleanup(func() { exploreScan = old })

	cache := &exploreSnapshotCache{wake: make(chan struct{}, 1), ttl: time.Minute}
	first, _ := cache.getWithTime() // cold build: the one inline scan
	if calls != 1 || len(first.Observations) != 4 {
		t.Fatalf("cold build: scans=%d observations=%d; want 1 scan, 4 observations", calls, len(first.Observations))
	}
	// Age the snapshot well past any TTL and confirm the next request
	// neither rescans nor waits, but wakes the warmer exactly once.
	cache.mu.Lock()
	cache.at = time.Now().Add(-time.Hour)
	cache.mu.Unlock()
	second, _ := cache.getWithTime()
	if calls != 1 {
		t.Fatalf("stale request rescanned inline: scans=%d; want 1", calls)
	}
	if len(second.Observations) != 4 {
		t.Fatalf("stale request served %d observations; want the built snapshot (4)", len(second.Observations))
	}
	select {
	case <-cache.wake:
	default:
		t.Fatal("stale request did not nudge the background warmer (wake channel empty)")
	}
}

// TestExploreSnapshotServedDuringBackgroundScan proves the second half
// of the D3 fix: while the warmer's multi-minute rescan is in flight, a
// request still serves the built snapshot instead of blocking on the
// cache mutex for the scan's whole duration.
func TestExploreSnapshotServedDuringBackgroundScan(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	scanFn := func(cacheDir string) local.Result {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return exploreFixtureResult()
	}

	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond, ttl: time.Minute}
	cache.res = exploreFixtureResult()
	cache.at = time.Now().Add(-time.Hour) // stale: request must revalidate, not block
	cache.ok = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("background scan did not start")
	}
	done := make(chan int, 1)
	go func() { res, _ := cache.getWithTime(); done <- len(res.Observations) }()
	select {
	case n := <-done:
		if n != 4 {
			t.Fatalf("served %d observations during in-flight scan; want built snapshot (4)", n)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request blocked behind the in-flight background scan")
	}
	close(release)
}

// TestExploreSnapshotStaleWhileRevalidateInFlight forces the interleaving
// the two tests above do not: a request arriving WHILE a background
// refresh is blocked in flight. Choreography is channel-driven (no
// sleeps, no natural TTL wait, no real scan): v1 is built, expired by
// TTL injection (TTL=0 keeps v1's build instant intact for the
// X-Snapshot-At provenance check), a stale request nudges the warmer,
// the refresh blocks on a channel, requests during the block must
// return v1 before the block is released, then release installs v2
// and the next request serves it. The code's singleflight guarantee
// asserted here is what it actually provides: scans never run
// concurrently, and concurrent RefreshNow nudges collapse into at
// most one queued wake (buffered chan), so the during-block requests
// produce exactly one follow-up scan, not a herd.
func TestExploreSnapshotStaleWhileRevalidateInFlight(t *testing.T) {
	v1 := exploreFixtureResult()
	v2 := exploreFixtureResult()
	extra := v1.Observations[0]
	extra.IdentityKey = "id-v2-extra"
	extra.Time = time.Date(2026, 10, 12, 1, 0, 0, 0, time.UTC)
	v2.Observations = append(v2.Observations, extra)

	release := make(chan struct{})
	refreshEntered := make(chan int, 4)
	var mu sync.Mutex
	calls, inFlight, maxInFlight := 0, 0, 0
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		calls++
		n := calls
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		defer func() { mu.Lock(); inFlight--; mu.Unlock() }()
		if n == 1 {
			return v1
		}
		refreshEntered <- n
		<-release // closed once; later scans pass through
		return v2
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// initialDelay keeps the timer out of this test (wake-driven only);
	// ttl 0 makes every built snapshot instantly stale.
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: time.Hour, ttl: 0}
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)

	// Cold build installs v1 (the one inline scan).
	first, v1At := cache.getWithTime()
	if len(first.Observations) != len(v1.Observations) {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("cold build served %d observations; want v1 (%d)", len(first.Observations), len(v1.Observations))
	}

	// Trigger: a stale request serves v1 and nudges the warmer; the
	// refresh then blocks inside the scan.
	trigger, triggerAt := cache.getWithTime()
	if len(trigger.Observations) != len(v1.Observations) || !triggerAt.Equal(v1At) {
		t.Fatalf("stale trigger served (%d obs, at %v); want v1 (%d obs, at %v)", len(trigger.Observations), triggerAt, len(v1.Observations), v1At)
	}
	select {
	case n := <-refreshEntered:
		if n != 2 {
			t.Fatalf("first refresh is scan #%d; want #2", n)
		}
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("stale request did not start a background refresh")
	}

	// During the block: several handler requests must all return v1
	// promptly — asserted by collecting them BEFORE releasing the
	// refresh — with X-Snapshot-At pinned to v1's build instant.
	handler := serveExploreBreakdown(cache, "")
	type outcome struct {
		code  int
		at    string
		units int
	}
	done := make(chan outcome, 3)
	for i := 0; i < 3; i++ {
		go func() {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/explore/breakdown?granularity=day", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			var b aggregate.Breakdown
			var env struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || json.Unmarshal(env.Data, &b) != nil {
				done <- outcome{code: -1}
				return
			}
			done <- outcome{code: rec.Code, at: rec.Header().Get("X-Snapshot-At"), units: b.Units}
		}()
	}
	wantAt := v1At.UTC().Format(time.RFC3339Nano)
	for i := 0; i < 3; i++ {
		select {
		case o := <-done:
			if o.code != http.StatusOK || o.at != wantAt || o.units != len(v1.Observations) {
				t.Fatalf("during-refresh request = (status %d, X-Snapshot-At %q, units %d); want (200, %q, %d = v1)", o.code, o.at, o.units, wantAt, len(v1.Observations))
			}
		case <-time.After(3 * time.Second): // deadlock guard only
			t.Fatal("request blocked behind the in-flight refresh (stale serve not prompt)")
		}
	}
	mu.Lock()
	if calls != 2 || maxInFlight != 1 {
		t.Fatalf("during refresh: scans=%d maxConcurrent=%d; want 2 scans, never concurrent", calls, maxInFlight)
	}
	mu.Unlock()

	// Release: the blocked refresh installs v2, then the single queued
	// wake (all during-block nudges collapsed into one) starts exactly
	// one follow-up scan. Its entry proves v2 was already installed:
	// the warmer installs before looping back for the next scan.
	close(release)
	select {
	case n := <-refreshEntered:
		if n != 3 {
			t.Fatalf("follow-up scan is #%d; want exactly #3 (one queued wake, no herd)", n)
		}
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("queued follow-up refresh did not start")
	}
	mu.Lock()
	if calls != 3 || maxInFlight != 1 {
		t.Fatalf("after release: scans=%d maxConcurrent=%d; want 3 scans, never concurrent", calls, maxInFlight)
	}
	mu.Unlock()

	// Next request serves v2 with a newer snapshot instant.
	cache.mu.Lock()
	cache.ttl = time.Hour // v2 is fresh now; no further nudge
	cache.mu.Unlock()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/explore/breakdown?granularity=day", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var b aggregate.Breakdown
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &env) != nil || json.Unmarshal(env.Data, &b) != nil {
		t.Fatalf("post-refresh request status %d body %s", rec.Code, rec.Body.String())
	}
	if b.Units != len(v2.Observations) || rec.Header().Get("X-Snapshot-At") == wantAt {
		t.Fatalf("post-refresh served (units %d, X-Snapshot-At %q); want v2 (units %d, newer than %q)", b.Units, rec.Header().Get("X-Snapshot-At"), len(v2.Observations), wantAt)
	}
}

// TestBackgroundRefreshWarmsAndNotifies proves the eager snapshot design:
// the warmer scans without any request, and onChange fires only when the
// observation count actually moves (identical rescans stay silent).
func TestBackgroundRefreshWarmsAndNotifies(t *testing.T) {
	var mu sync.Mutex
	scans := 0
	growth := 1
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		defer mu.Unlock()
		scans++
		res := local.Result{}
		for i := 0; i < growth; i++ {
			res.Observations = append(res.Observations, local.Observation{})
		}
		return res
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond}
	var cmu sync.Mutex
	changes := 0
	cache.startBackgroundRefresh(ctx, 40*time.Millisecond, nil, func(oldUnits, newUnits int) {
		cmu.Lock()
		changes++
		cmu.Unlock()
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := scans
		mu.Unlock()
		cache.mu.Lock()
		ok := cache.ok
		cache.mu.Unlock()
		if ok && n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("warmer did not scan: scans=%d ok=%v", n, ok)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Grow the evidence: the next refresh must notify exactly for growth.
	cmu.Lock()
	base := changes
	cmu.Unlock()
	mu.Lock()
	growth = 3
	mu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
	for {
		cmu.Lock()
		c := changes
		cmu.Unlock()
		if c > base {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("warmer did not notify on evidence growth")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Steady state: identical rescans stay silent.
	time.Sleep(200 * time.Millisecond)
	cmu.Lock()
	final := changes
	cmu.Unlock()
	if final != base+1 {
		t.Fatalf("want exactly 1 growth notification, got %d total", final)
	}
}

// TestBackgroundRefreshIdleSkipsAndWakes proves the CPU bargain: with no
// viewers the warmer performs zero scans, and RefreshNow wakes exactly one
// out-of-band scan on first viewer arrival.
func TestBackgroundRefreshIdleSkipsAndWakes(t *testing.T) {
	var mu sync.Mutex
	scans := 0
	scanFn := func(cacheDir string) local.Result {
		mu.Lock()
		defer mu.Unlock()
		scans++
		return local.Result{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 10 * time.Millisecond}
	cache.startBackgroundRefresh(ctx, 40*time.Millisecond, func() bool { return false }, nil)
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if scans != 0 {
		mu.Unlock()
		t.Fatalf("idle warmer scanned %d times; want 0", scans)
	}
	mu.Unlock()
	// RefreshNow on an idle cache still wakes one scan (first viewer).
	cache.RefreshNow()
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := scans
		mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RefreshNow did not trigger a scan")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// onChange=nil must not panic (covered above); cache is warm now.
	cache.mu.Lock()
	ok := cache.ok
	cache.mu.Unlock()
	if !ok {
		t.Fatal("cache not warm after RefreshNow scan")
	}
}

// TestBackgroundRefreshCapturesScanAtStart proves the warmer's scanner is
// resolved once, before its goroutine starts: a nil c.scan means the
// package-level exploreScan, and repointing that global later (a later
// test's fixture, a caller's override) must not reach a warmer that
// outlived its owner. Both handshakes are channels, so a late read shows up
// as a missing scan, never as a slow one.
func TestBackgroundRefreshCapturesScanAtStart(t *testing.T) {
	old := exploreScan
	t.Cleanup(func() { exploreScan = old })
	fixture := exploreFixtureResult()
	scanned := make(chan struct{}, 4)
	exploreScan = func(cacheDir string) local.Result {
		select {
		case scanned <- struct{}{}:
		default:
		}
		return fixture
	}

	// initialDelay 0: the captured scanner runs without waiting for a wake.
	cache := &exploreSnapshotCache{initialDelay: 0, ttl: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, nil)
	select {
	case <-scanned:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("warmer never scanned with the scanner captured at start")
	}

	// Repoint the global while the warmer runs, then force one rescan.
	repointed := make(chan struct{}, 4)
	exploreScan = func(cacheDir string) local.Result {
		select {
		case repointed <- struct{}{}:
		default:
		}
		return local.Result{}
	}
	cache.RefreshNow()
	select {
	case <-scanned: // the captured scanner again
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("woken warmer did not scan: it read exploreScan after starting instead of the scanner captured at start")
	}
	select {
	case <-repointed:
		t.Fatal("woken warmer called the repointed exploreScan instead of its captured scanner")
	default:
	}
}

// TestExploreSnapshotWarmUpKnobsArePerCache pins the isolation the per-cache
// warm-up knobs exist for. A warmer can outlive whoever started it, so the
// first-scan delay and the staleness bound must be the cache's own copies,
// read before its goroutine starts, never package vars read later: a warmer
// that outlived its test would otherwise act on a later test's values. Both
// handshakes are channels, and the package vars hold a later test's values
// (an hour), so a late read shows up as a missing scan, never as a slow one.
func TestExploreSnapshotWarmUpKnobsArePerCache(t *testing.T) {
	fixture := exploreFixtureResult()
	want := len(fixture.Observations)
	scanned := make(chan struct{}, 4)
	installed := make(chan struct{}, 4)
	scanFn := func(cacheDir string) local.Result {
		select {
		case scanned <- struct{}{}:
		default:
		}
		return fixture
	}
	onChange := func(oldUnits, newUnits int) {
		select {
		case installed <- struct{}{}:
		default:
		}
	}
	oldDelay := backgroundRefreshInitialDelay
	oldTTL := exploreSnapshotTTL
	backgroundRefreshInitialDelay = time.Hour // a later test's value: no first scan
	exploreSnapshotTTL = 0                    // this test's starting value
	t.Cleanup(func() {
		backgroundRefreshInitialDelay = oldDelay
		exploreSnapshotTTL = oldTTL
	})

	// initialDelay 0: the warmer must scan at once although the package var
	// says an hour. ttl 0: every built snapshot is instantly stale.
	cache := &exploreSnapshotCache{scan: scanFn, initialDelay: 0, ttl: 0}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.startBackgroundRefresh(ctx, time.Hour, nil, onChange)

	// Repoint the global while the warmer runs, as a later test would.
	exploreSnapshotTTL = time.Hour

	select {
	case <-installed:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("warmer never installed a snapshot: it read backgroundRefreshInitialDelay after starting instead of the cache's captured delay")
	}

	// Staleness is the cache's too: a minute-old snapshot is stale for the
	// cache (ttl 0) and fresh for the global (an hour), so reading the
	// global shows up as a missing wake, hence a missing second scan.
	select {
	case <-scanned:
	default:
		t.Fatal("warmer did not record its first scan")
	}
	cache.mu.Lock()
	cache.at = time.Now().Add(-time.Minute)
	aged := cache.at
	cache.mu.Unlock()
	res, at := cache.getWithTime()
	if !at.Equal(aged) || len(res.Observations) != want {
		t.Fatalf("stale request served (%d observations, at %v); want the built snapshot (%d, %v)", len(res.Observations), at, want, aged)
	}
	select {
	case <-scanned:
	case <-time.After(3 * time.Second): // deadlock guard only
		t.Fatal("stale request did not wake the warmer: the staleness check read exploreSnapshotTTL (an hour) instead of the cache's captured ttl")
	}
}

func containsFold(hay, needle string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			a, b := hay[i+j], needle[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
