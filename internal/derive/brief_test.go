package derive

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// The fixture rows below are the test's own: localfixture's observations
// carry no session key, so asserting sessions or concurrency on them would
// be vacuous.
const (
	marketModel = "deepseek/deepseek-v4.1-flash:floor"
	marketRoute = "streamlake"
)

func briefAt(ts string) time.Time {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func i64(v int64) *int64 { return &v }

// row is one additive observation priced by the default card.
func row(ts, repo, session, provider, model string, in, out, cached int64) local.Observation {
	return local.Observation{
		IdentityKey: "id-" + ts + repo + session + provider + model,
		Disposition: "included",
		Agent:       "pi",
		Repo:        repo,
		Session:     session,
		Model:       model,
		Provider:    provider,
		Time:        briefAt(ts),
		Tokens: local.Tokens{
			Input:     local.Token{Value: i64(in), Fidelity: "observed"},
			Output:    local.Token{Value: i64(out), Fidelity: "observed"},
			CacheRead: local.Token{Value: i64(cached), Fidelity: "observed"},
		},
	}
}

func card(t *testing.T) pricing.Card {
	t.Helper()
	c, err := pricing.ResolveCard("streamlake-floor@2026-10-21")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// costOf is the test's own arithmetic for one row's blended dollars on the
// default card: metered input + output + cache reads at the card's rates.
func costOf(in, out, cached int64) float64 {
	return float64(in)*0.150/1e6 + float64(out)*0.600/1e6 + float64(cached)*0.003/1e6
}

// briefWindowBounds are the fixture's window: 8h, seven 8h priors reaching
// back to 2026-10-09T08:00:00Z.
func briefWindowBounds() Filter {
	return Filter{Since: briefAt("2026-10-11T16:00:00Z"), AsOf: briefAt("2026-10-12T00:00:00Z")}
}

// anomalyFixture lays one prior row in each of the seven 8h prior windows and
// two in the brief window, so the last window is exactly 2x the median of
// the seven priors (the test computes both, never types a dollar).
func anomalyFixture() local.Result {
	priors := []string{
		"2026-10-11T09:00:00Z", "2026-10-11T01:00:00Z", "2026-10-10T17:00:00Z",
		"2026-10-10T09:00:00Z", "2026-10-10T01:00:00Z", "2026-10-09T17:00:00Z",
		"2026-10-09T09:00:00Z",
	}
	obs := make([]local.Observation, 0, len(priors)+2)
	for i, ts := range priors {
		obs = append(obs, row(ts, "alpha", "prior-"+string(rune('a'+i)), marketRoute, marketModel, 1_000_000, 0, 4_000_000))
	}
	obs = append(obs,
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 4_000_000),
		row("2026-10-11T20:00:00Z", "beta", "s2", marketRoute, marketModel, 1_000_000, 0, 4_000_000),
	)
	return local.Result{Observations: obs}
}

// TestBriefFixtureAnomalyScenario is acceptance check 1's machine form: the
// 30-second sentence, with every number recomputed by the test.
func TestBriefFixtureAnomalyScenario(t *testing.T) {
	f := briefWindowBounds()
	res := anomalyFixture()
	c := card(t)
	b := Brief(res, f, &c, nil, BriefInputs{TagSlugs: nil})

	priorCost := costOf(1_000_000, 0, 4_000_000)
	median := priorCost // seven identical priors
	if b.Totals.PriorsKnown != TrailingWindows {
		t.Fatalf("priors_known = %d, want %d", b.Totals.PriorsKnown, TrailingWindows)
	}
	if b.Totals.TrailingMedianCost == nil || math.Abs(*b.Totals.TrailingMedianCost-median) > 1e-12 {
		t.Fatalf("trailing median = %v, want %v", b.Totals.TrailingMedianCost, median)
	}
	if b.Totals.BlendedCost.Blended == nil {
		t.Fatalf("blended is null")
	}
	if math.Abs(*b.Totals.BlendedCost.Blended-2*median) > 1e-12 {
		t.Fatalf("window total = %v, want 2x median %v", *b.Totals.BlendedCost.Blended, 2*median)
	}

	// The sentence: "{project} workflow burned {X} across {N lanes}, cache
	// held at {H}%". Every number here is the test's own.
	if b.Totals.Sessions != 2 {
		t.Fatalf("sessions = %d, want the 2 distinct keys the fixture sets", b.Totals.Sessions)
	}
	wantHit := float64(4_000_000) / float64(1_000_000+4_000_000) * 100
	if b.Totals.CacheHitRate.Pct == nil || math.Abs(*b.Totals.CacheHitRate.Pct-wantHit) > 1e-9 {
		t.Fatalf("cache hit = %v, want %v", b.Totals.CacheHitRate.Pct, wantHit)
	}

	// Exactly one cost_anomaly, and its multiple is the ratio the payload
	// itself states.
	anomalies := 0
	for _, e := range b.Events {
		if e.Type != EventCostAnomaly {
			continue
		}
		anomalies++
		want := *b.Totals.BlendedCost.Blended / *b.Totals.TrailingMedianCost
		if e.Multiple == nil || math.Abs(*e.Multiple-want) > 1e-9 {
			t.Fatalf("event multiple = %v, want %v", e.Multiple, want)
		}
		if !strings.Contains(e.Text, "trailing median") {
			t.Fatalf("event text %q does not name the trailing median", e.Text)
		}
		if !strings.HasPrefix(e.Link, "#/projects?") {
			t.Fatalf("anomaly link = %q, want a projects hash", e.Link)
		}
	}
	if anomalies != 1 {
		t.Fatalf("cost_anomaly rows = %d, want 1", anomalies)
	}

	// top_projects[0] is R1's first row for the same filter.
	want := Projects(res, f, &c, nil).Rows[0]
	got := b.TopProjects[0]
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Fatalf("top_projects[0] = %s, want R1 row %s", gb, wb)
	}
}

func TestBriefWindowTotalsMatchPriceRollup(t *testing.T) {
	f := briefWindowBounds()
	res := anomalyFixture()
	c := card(t)
	b := Brief(res, f, &c, nil, BriefInputs{})
	roll := PriceRollup(res, f, &c, nil)
	if b.Totals.BlendedCost.Blended == nil || roll.Blended == nil {
		t.Fatalf("null totals")
	}
	if *b.Totals.BlendedCost.Blended != *roll.Blended {
		t.Fatalf("brief total %v != PriceRollup %v", *b.Totals.BlendedCost.Blended, *roll.Blended)
	}
	if b.MatchedRows() != roll.Matched {
		t.Fatalf("matched = %d, want %d", b.MatchedRows(), roll.Matched)
	}
}

func TestBriefTopProjectsMatchProjects(t *testing.T) {
	f := briefWindowBounds()
	res := anomalyFixture()
	c := card(t)
	b := Brief(res, f, &c, nil, BriefInputs{})
	want := Projects(res, f, &c, nil).Rows
	if len(want) < 2 {
		t.Fatalf("fixture has %d project rows, want 2", len(want))
	}
	if len(b.TopProjects) != len(want) {
		t.Fatalf("top_projects = %d rows, want %d (never padded)", len(b.TopProjects), len(want))
	}
	for i := range want {
		if b.TopProjects[i].Repo != want[i].Repo {
			t.Fatalf("top_projects[%d] = %q, want %q", i, b.TopProjects[i].Repo, want[i].Repo)
		}
	}
}

func TestBriefTrailingMedianSevenWindows(t *testing.T) {
	f := briefWindowBounds()
	c := card(t)
	// Seven priors with distinct totals: 1..7 rows' worth.
	obs := []local.Observation{}
	days := []string{
		"2026-10-11T09:00:00Z", "2026-10-11T01:00:00Z", "2026-10-10T17:00:00Z",
		"2026-10-10T09:00:00Z", "2026-10-10T01:00:00Z", "2026-10-09T17:00:00Z",
		"2026-10-09T09:00:00Z",
	}
	values := []float64{}
	for i, ts := range days {
		obs = append(obs, row(ts, "alpha", "p"+ts, marketRoute, marketModel, 1_000_000*int64(i+1), 0, 0))
		values = append(values, costOf(1_000_000*int64(i+1), 0, 0))
	}
	obs = append(obs, row("2026-10-11T17:00:00Z", "alpha", "w", marketRoute, marketModel, 1_000_000, 0, 0))
	res := local.Result{Observations: obs}
	b := Brief(res, f, &c, nil, BriefInputs{})

	sorted := append([]float64(nil), values...)
	for i := 0; i < len(sorted); i++ {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] < sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	want := sorted[len(sorted)/2]
	if b.Totals.PriorsKnown != 7 {
		t.Fatalf("priors_known = %d, want 7", b.Totals.PriorsKnown)
	}
	if b.Totals.TrailingMedianCost == nil || math.Abs(*b.Totals.TrailingMedianCost-want) > 1e-12 {
		t.Fatalf("median = %v, want %v", b.Totals.TrailingMedianCost, want)
	}
}

func TestBriefDeltaNullUnderThreePriors(t *testing.T) {
	f := briefWindowBounds()
	c := card(t)
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "p1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T01:00:00Z", "alpha", "p2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "w", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.Totals.PriorsKnown != 2 {
		t.Fatalf("priors_known = %d, want 2", b.Totals.PriorsKnown)
	}
	if b.Totals.Delta != nil {
		t.Fatalf("delta = %v, want null", *b.Totals.Delta)
	}
	if b.Totals.DeltaNullReason != DeltaNullFewerPriors {
		t.Fatalf("delta_null_reason = %q, want %q", b.Totals.DeltaNullReason, DeltaNullFewerPriors)
	}
	if b.DeltaBasis != DeltaBasisTrailingMedian {
		t.Fatalf("delta_basis = %q", b.DeltaBasis)
	}
}

// anomalyAt lays seven priors at cost C and a window at cost m*C.
func anomalyAt(m float64) local.Result {
	obs := []local.Observation{}
	for i, ts := range []string{
		"2026-10-11T09:00:00Z", "2026-10-11T01:00:00Z", "2026-10-10T17:00:00Z",
		"2026-10-10T09:00:00Z", "2026-10-10T01:00:00Z", "2026-10-09T17:00:00Z",
		"2026-10-09T09:00:00Z",
	} {
		obs = append(obs, row(ts, "alpha", "p"+string(rune('a'+i)), marketRoute, marketModel, 1_000_000, 0, 0))
	}
	// C = costOf(1e6,0,0). Scale the window by m with output tokens, whose
	// per-million rate makes the multiple exact only when m is a multiple of
	// the input rate; use integer input rows instead for exactness.
	rows := int(m)
	for i := 0; i < rows; i++ {
		obs = append(obs, row("2026-10-11T17:00:00Z", "alpha", "w"+string(rune('a'+i)), marketRoute, marketModel, 1_000_000, 0, 0))
	}
	return local.Result{Observations: obs}
}

func TestBriefAnomalyFiresAtMultiple(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	b := Brief(anomalyAt(2), f, &c, nil, BriefInputs{})
	found := false
	for _, e := range b.Events {
		if e.Type == EventCostAnomaly {
			found = true
		}
	}
	if !found {
		t.Fatalf("no cost_anomaly at exactly 2x the median")
	}
	// Just under: the same fixture minus one dollar's worth of output.
	res := anomalyAt(2)
	res.Observations[len(res.Observations)-1].Tokens.Input.Value = i64(900_000)
	b = Brief(res, f, &c, nil, BriefInputs{})
	for _, e := range b.Events {
		if e.Type == EventCostAnomaly {
			t.Fatalf("cost_anomaly fired below 2x: %s", e.Text)
		}
	}
}

func TestBriefAnomalyNeedsThreePriors(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "p1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T01:00:00Z", "alpha", "p2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "w1", marketRoute, marketModel, 3_000_000, 0, 0),
		row("2026-10-11T18:00:00Z", "alpha", "w2", marketRoute, marketModel, 3_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	for _, e := range b.Events {
		if e.Type == EventCostAnomaly {
			t.Fatalf("cost_anomaly fired with %d known priors", b.Totals.PriorsKnown)
		}
	}
}

func TestBriefCacheDropPoints(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	// Priors: 80% hit (4M cached of 5M input+cached). Window: 78% or 77.9%.
	build := func(cached int64) local.Result {
		obs := []local.Observation{}
		for i, ts := range []string{
			"2026-10-11T09:00:00Z", "2026-10-11T01:00:00Z", "2026-10-10T17:00:00Z",
		} {
			obs = append(obs, row(ts, "alpha", "p"+string(rune('a'+i)), marketRoute, marketModel, 1_000_000, 0, 4_000_000))
		}
		obs = append(obs, row("2026-10-11T17:00:00Z", "alpha", "w", marketRoute, marketModel, 1_000_000, 0, cached))
		return local.Result{Observations: obs}
	}
	// 2.1 pts below 80%: 77.9% -> cached = 0.779/(1-0.779) * 1M
	b := Brief(build(3_525_000), f, &c, nil, BriefInputs{})
	fired := false
	for _, e := range b.Events {
		if e.Type == EventCacheDrop {
			fired = true
			if e.DropPoints == nil || *e.DropPoints <= CacheDropPoints {
				t.Fatalf("drop = %v, want > %v", e.DropPoints, CacheDropPoints)
			}
			if e.Source != SourceWindowRollup {
				t.Fatalf("cache_drop source = %q", e.Source)
			}
			if !strings.Contains(e.Text, "pts below trailing median") {
				t.Fatalf("cache text = %q", e.Text)
			}
		}
	}
	if !fired {
		t.Fatalf("cache_drop did not fire at 2.1 pts (hit=%v med=%v)", *b.Totals.CacheHitRate.Pct, *b.Totals.MedianPriorHitRate)
	}
	// 1.9 pts below: 78.1% -> cached = 0.781/0.219 * 1M
	b = Brief(build(3_566_000), f, &c, nil, BriefInputs{})
	for _, e := range b.Events {
		if e.Type == EventCacheDrop {
			t.Fatalf("cache_drop fired at 1.9 pts: drop=%v", *e.DropPoints)
		}
	}
	if b.Totals.CacheHitRate.Denominator != CacheDenominator {
		t.Fatalf("denominator = %q, want %q", b.Totals.CacheHitRate.Denominator, CacheDenominator)
	}
}

func TestBriefNewProviderFirstSeen(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := anomalyFixture()
	day := briefAt("2026-10-11T00:00:00Z")
	in := BriefInputs{
		GenerationsPath: "/tmp/generations.jsonl",
		Generations: []GenerationDay{
			// In-window pair, no prior generation: fires.
			{Provider: "streamlake", Model: "new-model", Day: day.Add(18 * time.Hour)},
			{Provider: "streamlake", Model: "new-model", Day: day.Add(20 * time.Hour)},
			// Pair present in a prior window of the horizon: does not fire.
			{Provider: "streamlake", Model: "old-model", Day: briefAt("2026-10-10T00:00:00Z")},
			{Provider: "streamlake", Model: "old-model", Day: day.Add(18 * time.Hour)},
			// Absent from the horizon but with no in-window generation: not new.
			{Provider: "kilo", Model: "absent-model", Day: briefAt("2026-10-05T00:00:00Z")},
		},
	}
	b := Brief(res, f, &c, nil, in)
	rows := []BriefEvent{}
	for _, e := range b.Events {
		if e.Type == EventNewProviderFirst {
			rows = append(rows, e)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("first-seen rows = %d, want 1: %+v", len(rows), rows)
	}
	e := rows[0]
	if e.Time != "2026-10-11" || !e.DayPrecision {
		t.Fatalf("time = %q day_precision=%v, want the earliest in-window day", e.Time, e.DayPrecision)
	}
	if strings.Contains(e.Text, "T") || !strings.Contains(e.Text, "2026-10-11") {
		t.Fatalf("text = %q, want a date and no clock time", e.Text)
	}
	if e.Source != SourceGenerationsLogDay {
		t.Fatalf("source = %q", e.Source)
	}
	if !strings.HasPrefix(e.Link, "#/models?") {
		t.Fatalf("link = %q, want the models surface", e.Link)
	}

	// No generations at all, with a path: omitted with a reason.
	b = Brief(res, f, &c, nil, BriefInputs{GenerationsPath: "/tmp/generations.jsonl"})
	found := false
	for _, o := range b.EventsOmitted {
		if o.Type == EventNewProviderFirst && o.Reason == OmitGenerationsUnavailable {
			found = true
		}
	}
	if !found {
		t.Fatalf("omissions = %+v, want generations_log_unavailable", b.EventsOmitted)
	}
}

// TestBriefFirstSeenLinksModels is R2 PA-15's named trigger: R3's #/models
// page exists, so a first-seen provider/model event links there (not #/cache).
func TestBriefFirstSeenLinksModels(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := anomalyFixture()
	day := briefAt("2026-10-11T00:00:00Z")
	in := BriefInputs{
		GenerationsPath: "/tmp/generations.jsonl",
		Generations: []GenerationDay{
			{Provider: "streamlake", Model: "new-model", Day: day.Add(18 * time.Hour)},
		},
	}
	b := Brief(res, f, &c, nil, in)
	for _, e := range b.Events {
		if e.Type != EventNewProviderFirst {
			continue
		}
		if !strings.HasPrefix(e.Link, "#/models?") {
			t.Fatalf("link = %q, want a #/models link", e.Link)
		}
		if !strings.Contains(e.Link, "since=") || !strings.Contains(e.Link, "as_of=") {
			t.Fatalf("link = %q, want the window pinned", e.Link)
		}
		return
	}
	t.Fatal("no new_provider_first_seen event")
}

func TestBriefTagScopeExcludesOutOfTagPriors(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	obs := []local.Observation{
		// In-tag priors: three windows at one row each.
		row("2026-10-11T09:00:00Z", "alpha", "p1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T01:00:00Z", "alpha", "p2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-10T17:00:00Z", "alpha", "p3", marketRoute, marketModel, 1_000_000, 0, 0),
		// Out-of-tag priors: four windows at a cheaper row each.
		row("2026-10-10T09:00:00Z", "alpha", "p4", marketRoute, marketModel, 100_000, 0, 0),
		row("2026-10-10T01:00:00Z", "alpha", "p5", marketRoute, marketModel, 100_000, 0, 0),
		row("2026-10-09T17:00:00Z", "alpha", "p6", marketRoute, marketModel, 100_000, 0, 0),
		row("2026-10-09T09:00:00Z", "alpha", "p7", marketRoute, marketModel, 100_000, 0, 0),
		// The window itself, in tag.
		row("2026-10-11T17:00:00Z", "alpha", "w", marketRoute, marketModel, 1_000_000, 0, 0),
	}
	res := local.Result{Observations: obs}
	tagged := f
	tagged.TagSince, tagged.TagUntil = briefAt("2026-10-10T16:00:00Z"), briefAt("2026-10-12T00:00:00Z")

	scoped := Brief(res, tagged, &c, nil, BriefInputs{TagSlugs: []string{"focus"}})
	if scoped.Totals.PriorsKnown != 3 {
		t.Fatalf("priors_known = %d, want 3 in-tag priors", scoped.Totals.PriorsKnown)
	}
	if scoped.Totals.PriorsOutsideTag != 4 {
		t.Fatalf("priors_outside_tag = %d, want 4", scoped.Totals.PriorsOutsideTag)
	}
	wantInTag := costOf(1_000_000, 0, 0)
	if scoped.Totals.TrailingMedianCost == nil || math.Abs(*scoped.Totals.TrailingMedianCost-wantInTag) > 1e-12 {
		t.Fatalf("tagged median = %v, want %v", scoped.Totals.TrailingMedianCost, wantInTag)
	}

	// The identical fixture with no tag bounds gives a different median, so
	// the assertion above can fail.
	unscoped := Brief(res, f, &c, nil, BriefInputs{})
	if unscoped.Totals.TrailingMedianCost == nil {
		t.Fatalf("untagged median is null")
	}
	if math.Abs(*unscoped.Totals.TrailingMedianCost-*scoped.Totals.TrailingMedianCost) < 1e-12 {
		t.Fatalf("tag scope did not change the median: %v", *scoped.Totals.TrailingMedianCost)
	}
}

func TestBriefShareOfKnownCost(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "w1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T18:00:00Z", "beta", "w2", marketRoute, marketModel, 2_000_000, 0, 0),
		// An unpriceable row: unknown regime, so its cost is null, never 0.
		row("2026-10-11T19:00:00Z", "gamma", "w3", "", "mystery-model", 10, 5, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.ShareLabel != "known_cost" {
		t.Fatalf("share_label = %q, want known_cost", b.ShareLabel)
	}
	if b.UnknownRows != 1 {
		t.Fatalf("unknown_rows = %d, want 1", b.UnknownRows)
	}
	if b.KnownCost <= 0 {
		t.Fatalf("known_cost = %v", b.KnownCost)
	}
	sum := 0.0
	for _, r := range b.TopProjects {
		if r.SharePct == nil {
			continue
		}
		want := *r.BlendedCost / b.KnownCost * 100
		if math.Abs(*r.SharePct-want) > 1e-9 {
			t.Fatalf("%s share = %v, want %v", r.Repo, *r.SharePct, want)
		}
		sum += *r.SharePct
	}
	if math.Abs(sum-100) > 1e-9 {
		t.Fatalf("known shares sum to %v, want 100", sum)
	}
	// The window total is null: the unknown row poisons it, so a
	// window-total share would be undefined.
	if b.Totals.BlendedCost.Blended != nil {
		t.Fatalf("blended = %v, want null with an unpriceable row", *b.Totals.BlendedCost.Blended)
	}
}

func TestBriefExplainPayload(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	b := Brief(anomalyFixture(), f, &c, nil, BriefInputs{})
	e := pricing.ExplainCost(b.Priced(), &c, nil, "tokenbadger brief --format json")
	b.AttachExplain(e)
	got := b.Totals.BlendedCost.Explain
	if got == nil {
		t.Fatalf("explain is nil")
	}
	if got.Formula == "" || got.Inputs == "" {
		t.Fatalf("explain = %+v, want formula and inputs", got)
	}
	if got.Components.BlendedUSD == nil || *got.Components.BlendedUSD != *b.Totals.BlendedCost.Blended {
		t.Fatalf("explain components = %v, want the rollup's dollars", got.Components)
	}
	if got.NullReasons == nil {
		t.Fatalf("null_reasons missing")
	}
}

func TestBriefTagCreatedInWindow(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	in := BriefInputs{TagSlugs: []string{"fresh"}, Tags: []TagRef{
		{Slug: "fresh", Label: "Fresh", Since: briefAt("2026-10-11T16:00:00Z"), CreatedAt: briefAt("2026-10-11T17:00:00Z")},
		{Slug: "old", Since: briefAt("2026-10-01T00:00:00Z"), CreatedAt: briefAt("2026-10-01T00:00:00Z")},
	}}
	b := Brief(anomalyFixture(), f, &c, nil, in)
	rows := []BriefEvent{}
	for _, e := range b.Events {
		if e.Type == EventTagCreated {
			rows = append(rows, e)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("tag_created rows = %d, want 1", len(rows))
	}
	if rows[0].Tag != "fresh" || rows[0].Source != SourceTagStore || !rows[0].DayPrecision {
		t.Fatalf("tag event = %+v", rows[0])
	}
	if !strings.Contains(rows[0].Text, "Fresh") || !strings.Contains(rows[0].Text, "2026-10-11") {
		t.Fatalf("tag text = %q, want the label and range", rows[0].Text)
	}
}

func TestBriefMultiProviderCandidate(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T18:00:00Z", "alpha", "s1", "deepseek", marketModel, 1_000_000, 0, 0),
		row("2026-10-11T19:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000_000, 0, 0),
		// s3 and s4 carry no provider evidence, so the candidate cannot see
		// them: two sessions, not the one multi-provider session above.
		row("2026-10-11T20:00:00Z", "alpha", "s3", "", marketModel, 1_000_000, 0, 0),
		row("2026-10-11T21:00:00Z", "alpha", "s4", "", marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.SessionsWithoutProvider != 2 {
		t.Fatalf("sessions_without_provider = %d, want 2 (s3 and s4 carry no provider)", b.SessionsWithoutProvider)
	}
	rows := []BriefEvent{}
	for _, e := range b.Events {
		if e.Type == EventMultiProvider {
			rows = append(rows, e)
		}
	}
	if len(rows) != 1 {
		t.Fatalf("multi_provider rows = %d, want 1", len(rows))
	}
	if rows[0].Source != SourceObservationsProvider {
		t.Fatalf("source = %q", rows[0].Source)
	}
	if rows[0].SessionKey == "s1" {
		t.Fatalf("session key is the raw id")
	}
	if len(rows[0].SessionKey) != 24 {
		t.Fatalf("session key = %q, want a 24-char hash", rows[0].SessionKey)
	}
	// One row per session key: the sentence's N is sessions, not providers.
	if want := "1 session touched >1 provider; cache candidates on Cache."; rows[0].Text != want {
		t.Fatalf("text = %q, want %q", rows[0].Text, want)
	}
}

// TestBriefDeltaNullReasonNamesTheGap: a null delta names the gap that
// stopped it, never a reason the payload contradicts.
func TestBriefDeltaNullReasonNamesTheGap(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()

	// Three known priors, but the window total is unpriceable.
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "p1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T01:00:00Z", "alpha", "p2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-10T17:00:00Z", "alpha", "p3", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "w", "", "mystery-model", 10, 5, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.Totals.PriorsKnown < MinPriors {
		t.Fatalf("priors_known = %d, want >= %d", b.Totals.PriorsKnown, MinPriors)
	}
	if b.Totals.BlendedCost.Blended != nil || b.Totals.Delta != nil {
		t.Fatalf("blended/delta = %v/%v, want both null", b.Totals.BlendedCost.Blended, b.Totals.Delta)
	}
	if b.Totals.DeltaNullReason != DeltaNullUnknownCost {
		t.Fatalf("delta_null_reason = %q, want %q (the total is unknown, not the priors)",
			b.Totals.DeltaNullReason, DeltaNullUnknownCost)
	}

	// Three known priors that cost nothing: the median exists but is zero, so
	// a percentage change has no denominator.
	res = local.Result{Observations: []local.Observation{
		row("2026-10-11T09:00:00Z", "alpha", "p1", marketRoute, marketModel, 0, 0, 0),
		row("2026-10-11T01:00:00Z", "alpha", "p2", marketRoute, marketModel, 0, 0, 0),
		row("2026-10-10T17:00:00Z", "alpha", "p3", marketRoute, marketModel, 0, 0, 0),
		row("2026-10-11T17:00:00Z", "alpha", "w", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b = Brief(res, f, &c, nil, BriefInputs{})
	if b.Totals.TrailingMedianCost == nil || *b.Totals.TrailingMedianCost != 0 {
		t.Fatalf("trailing median = %v, want a measured zero", b.Totals.TrailingMedianCost)
	}
	if b.Totals.Delta != nil || b.Totals.DeltaNullReason != DeltaNullZeroPreviousCost {
		t.Fatalf("delta = %v/%q, want null/%q", b.Totals.Delta, b.Totals.DeltaNullReason, DeltaNullZeroPreviousCost)
	}
}

func TestBriefPeakConcurrencyOverlap(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	// Three sessions: s1 17:00-20:00, s2 18:00-19:00, s3 21:00 (zero-length).
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T20:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T18:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T19:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T21:00:00Z", "alpha", "s3", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	// The test's own sweep over the intervals it built.
	type iv struct{ start, end time.Time }
	ivs := []iv{
		{briefAt("2026-10-11T17:00:00Z"), briefAt("2026-10-11T20:00:00Z")},
		{briefAt("2026-10-11T18:00:00Z"), briefAt("2026-10-11T19:00:00Z")},
		{briefAt("2026-10-11T21:00:00Z"), briefAt("2026-10-11T21:00:00Z")},
	}
	peak, peakAt := 0, time.Time{}
	for _, a := range ivs {
		for _, probe := range []time.Time{a.start, a.end} {
			n := 0
			for _, b2 := range ivs {
				if b2.start.Equal(b2.end) {
					if b2.start.Equal(probe) {
						n++
					}
					continue
				}
				if !probe.Before(b2.start) && probe.Before(b2.end) {
					n++
				}
			}
			if n > peak || (n == peak && n > 0 && probe.Before(peakAt)) {
				peak, peakAt = n, probe
			}
		}
	}
	if b.PeakConcurrency.Peak != peak {
		t.Fatalf("peak = %d, want %d", b.PeakConcurrency.Peak, peak)
	}
	if b.PeakConcurrency.At != peakAt.UTC().Format(time.RFC3339) {
		t.Fatalf("at = %q, want %q", b.PeakConcurrency.At, peakAt.UTC().Format(time.RFC3339))
	}
	if b.PeakConcurrency.Source != SessionIntervalSource {
		t.Fatalf("source = %q", b.PeakConcurrency.Source)
	}
	if len(b.PeakConcurrency.Bins) != SparklineBins {
		t.Fatalf("bins = %d, want %d", len(b.PeakConcurrency.Bins), SparklineBins)
	}
	nilBins := 0
	for _, bin := range b.PeakConcurrency.Bins {
		if bin == nil {
			nilBins++
		}
	}
	if nilBins == 0 {
		t.Fatalf("every bin has a value; a bucket with no interval must be null")
	}
}

func TestBriefSessionLessRows(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T18:00:00Z", "alpha", "s1", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.Totals.RowsWithoutSession != 1 || b.SessionsWithoutKey != 1 {
		t.Fatalf("rows_without_session=%d sessions_without_key=%d, want 1/1",
			b.Totals.RowsWithoutSession, b.SessionsWithoutKey)
	}
	if len(b.TopSessions) != 1 {
		t.Fatalf("top_sessions = %d, want 1 (the keyless row never enters)", len(b.TopSessions))
	}
	if b.Totals.Sessions != 1 {
		t.Fatalf("sessions = %d, want 1", b.Totals.Sessions)
	}
}

func TestBriefUnknownCostNeverZero(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "s1", "", "mystery-model", 10, 5, 0),
		row("2026-10-11T18:00:00Z", "alpha", "s2", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	if b.Totals.BlendedCost.Blended != nil {
		t.Fatalf("blended = %v, want null", *b.Totals.BlendedCost.Blended)
	}
	if len(b.TopSessions) != 2 {
		t.Fatalf("top_sessions = %d, want 2", len(b.TopSessions))
	}
	// The unknown-cost session sorts below the known one.
	if b.TopSessions[0].BlendedCost == nil {
		t.Fatalf("known session sorted below an unknown one")
	}
	if b.TopSessions[1].BlendedCost != nil || b.TopSessions[1].NullReason == "" {
		t.Fatalf("unknown session = %+v, want null cost with a reason", b.TopSessions[1])
	}
	for _, e := range b.Events {
		if e.Type == EventCostAnomaly {
			t.Fatalf("anomaly fired on an unknown total")
		}
	}
}

func TestBriefEventOrderAndDedup(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	obs := anomalyAt(2).Observations
	// Two providers on one session key, and a tag created in the window.
	obs = append(obs,
		row("2026-10-11T18:00:00Z", "alpha", "mp", marketRoute, marketModel, 1_000_000, 0, 0),
		row("2026-10-11T19:00:00Z", "alpha", "mp", "deepseek", marketModel, 1_000_000, 0, 0),
	)
	res := local.Result{Observations: obs}
	in := BriefInputs{
		GenerationsPath: "/tmp/generations.jsonl",
		TagSlugs:        []string{"fresh"},
		Generations: []GenerationDay{
			{Provider: "streamlake", Model: "new-model", Day: briefAt("2026-10-11T00:00:00Z")},
			{Provider: "streamlake", Model: "new-model", Day: briefAt("2026-10-11T00:00:00Z")},
		},
		Tags: []TagRef{{Slug: "fresh", Label: "Fresh", Since: briefAt("2026-10-11T16:00:00Z"), CreatedAt: briefAt("2026-10-11T17:00:00Z")}},
	}
	b := Brief(res, f, &c, nil, in)
	if len(b.Events) != 4 {
		t.Fatalf("events = %d, want 4 (one per type, deduped): %+v", len(b.Events), b.Events)
	}
	want := []string{EventCostAnomaly, EventNewProviderFirst, EventMultiProvider, EventTagCreated}
	for i, typ := range want {
		if b.Events[i].Type != typ {
			t.Fatalf("event[%d] = %q, want %q (order %+v)", i, b.Events[i].Type, typ, b.Events)
		}
	}
	seen := map[string]bool{}
	for _, e := range b.Events {
		k := e.Type + "|" + e.Key
		if seen[k] {
			t.Fatalf("duplicate event key %q", k)
		}
		seen[k] = true
	}
}

func TestBriefQuietWindow(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	// Three identical priors and a window at the same cost: no anomaly, no
	// cache drop, no sessions, no tags, no generations.
	obs := []local.Observation{}
	for i, ts := range []string{"2026-10-11T09:00:00Z", "2026-10-11T01:00:00Z", "2026-10-10T17:00:00Z"} {
		obs = append(obs, row(ts, "alpha", "p"+string(rune('a'+i)), marketRoute, marketModel, 1_000_000, 0, 1_000_000))
	}
	obs = append(obs, row("2026-10-11T17:00:00Z", "alpha", "", marketRoute, marketModel, 1_000_000, 0, 1_000_000))
	b := Brief(local.Result{Observations: obs}, f, &c, nil, BriefInputs{})
	if b.Events == nil {
		t.Fatalf("events is nil, want []")
	}
	if len(b.Events) != 0 {
		t.Fatalf("events = %+v, want none", b.Events)
	}
	found := false
	for _, o := range b.EventsOmitted {
		if o.Type == EventMultiProvider && o.Reason == OmitNoSessionKeys {
			found = true
		}
	}
	if !found {
		t.Fatalf("omissions = %+v, want no_session_keys", b.EventsOmitted)
	}
}

func TestBriefNoRawSessionIDs(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	res := local.Result{Observations: []local.Observation{
		row("2026-10-11T17:00:00Z", "alpha", "raw-session-id-123", marketRoute, marketModel, 1_000_000, 0, 0),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "raw-session-id-123") {
		t.Fatalf("payload carries a raw session id: %s", raw)
	}
	if len(b.TopSessions) != 1 || b.TopSessions[0].Key == "" {
		t.Fatalf("top_sessions = %+v", b.TopSessions)
	}
}

func TestBriefQueueStallEvents(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	stallObs := row("2026-10-11T17:00:00Z", "alpha", "s-stall", "cloudflare", marketModel, 1000, 500, 0)
	stallObs.Grain = "tokstats"
	stallTTFT := 125_000.0
	e2e := int64(130_000)
	stallObs.TokStats = &local.TokStats{FirstDeltaMS: &stallTTFT, E2EMS: &e2e}

	normalObs := row("2026-10-11T17:05:00Z", "alpha", "s-ok", "gmicloud", marketModel, 1000, 500, 0)
	normalObs.Grain = "tokstats"
	okTTFT := 1_500.0
	okE2E := int64(6_500)
	normalObs.TokStats = &local.TokStats{FirstDeltaMS: &okTTFT, E2EMS: &okE2E}

	sdkTTFT := 171_300.0
	sdkCompleted := 175_000.0
	res := local.Result{
		Observations: []local.Observation{stallObs, normalObs},
		SDKObservations: []local.SDKObservation{
			{
				Key:            "sdk-1",
				RunKey:         "run-1",
				Repo:           "alpha",
				Provider:       "cloudflare",
				Model:          marketModel,
				Grain:          "sdk_stream_invocation",
				Outcome:        "success",
				Time:           briefAt("2026-10-11T17:10:00Z"),
				FirstContentMS: &sdkTTFT,
				CompletedMS:    &sdkCompleted,
			},
		},
	}

	b := Brief(res, f, &c, nil, BriefInputs{})
	var stalls []BriefEvent
	for _, ev := range b.Events {
		if ev.Type == EventQueueStall {
			stalls = append(stalls, ev)
		}
	}
	if len(stalls) != 2 {
		t.Fatalf("queue_stall events = %d (%+v), want 2 (tokstats and sdk kept separate, normal excluded)", len(stalls), stalls)
	}
	for _, ev := range stalls {
		if ev.TTFTMS == nil || *ev.TTFTMS <= QueueStallTTFTMS {
			t.Fatalf("queue_stall TTFTMS = %v, want > %v", ev.TTFTMS, QueueStallTTFTMS)
		}
		if ev.DecodeMS == nil || *ev.DecodeMS <= 0 {
			t.Fatalf("queue_stall DecodeMS = %v, want > 0 (separated from TTFT)", ev.DecodeMS)
		}
	}
}

func TestBriefCompactionPrefixBreakEvent(t *testing.T) {
	c := card(t)
	f := briefWindowBounds()
	turnRow := func(ts, sess, prov string, inTok, outTok, cacheRead int64, turnMS float64) local.Observation {
		r := row(ts, "alpha", sess, prov, marketModel, inTok, outTok, cacheRead)
		r.Grain = "sdk"
		r.Performance = &local.Performance{TurnMS: &turnMS}
		return r
	}
	res := local.Result{Observations: []local.Observation{
		// Session 1: warm context -> compaction prefix break above PD floor -> warm continuation.
		turnRow("2026-10-11T17:00:00Z", "s-compact", marketRoute, 5_000, 500, 400_000, 4_000),
		turnRow("2026-10-11T17:10:00Z", "s-compact", marketRoute, 540_000, 2_000, 0, 600_000),
		turnRow("2026-10-11T17:12:00Z", "s-compact", marketRoute, 2_000, 400, 120_000, 5_000),
		// Session 2: below PD cold-prefill floor -> no brief event.
		turnRow("2026-10-11T17:20:00Z", "s-small", marketRoute, 5_000, 500, 80_000, 2_000),
		turnRow("2026-10-11T17:25:00Z", "s-small", marketRoute, CompactionColdPrefillFloor-1, 500, 0, 10_000),
		// Session 3: provider switch (flapping) -> must NOT emit compaction_prefix_break.
		turnRow("2026-10-11T17:30:00Z", "s-flap", marketRoute, 5_000, 500, 300_000, 3_000),
		turnRow("2026-10-11T17:35:00Z", "s-flap", "deepseek", 310_000, 1_000, 0, 50_000),
	}}
	b := Brief(res, f, &c, nil, BriefInputs{})
	var got []BriefEvent
	for _, e := range b.Events {
		if e.Type == EventCompactionPrefixBreak {
			got = append(got, e)
		}
	}
	if len(got) != 1 {
		t.Fatalf("compaction_prefix_break events = %d, want 1: %+v", len(got), got)
	}
	ev := got[0]
	if ev.SessionKey != HashedSessionKey("s-compact") {
		t.Fatalf("session_key = %q, want %q", ev.SessionKey, HashedSessionKey("s-compact"))
	}
	if ev.Classification != ClassificationArchitecturalPrefixBreak {
		t.Fatalf("classification = %q, want %q", ev.Classification, ClassificationArchitecturalPrefixBreak)
	}
	if ev.ColdPrefillTokens == nil || *ev.ColdPrefillTokens != 540_000 {
		t.Fatalf("cold_prefill_tokens = %v, want 540000", ev.ColdPrefillTokens)
	}
	if ev.LatencyCostMS == nil || *ev.LatencyCostMS != 595_000 {
		t.Fatalf("latency_cost_ms = %v, want 595000 (600000 - 5000)", ev.LatencyCostMS)
	}
	if !strings.Contains(ev.Link, "#/sessions/"+HashedSessionKey("s-compact")) {
		t.Fatalf("link = %q, want deep link to session detail", ev.Link)
	}
}

func TestBriefPeakScheduleExposureEvent(t *testing.T) {
	c := card(t)
	since := time.Date(2026, 10, 5, 0, 0, 0, 0, time.UTC) // Monday
	asOf := time.Date(2026, 10, 6, 0, 0, 0, 0, time.UTC)
	f := Filter{Since: since, AsOf: asOf}

	res := local.Result{Observations: []local.Observation{
		// 1 of 2 deepseek requests in UTC weekday peak (06:00-10:00Z).
		row("2026-10-05T07:00:00Z", "alpha", "s1", "deepseek", marketModel, 1_000_000, 100_000, 5_000_000),
		row("2026-10-05T15:00:00Z", "alpha", "s2", "deepseek", marketModel, 1_000_000, 100_000, 5_000_000),
		// Flat 24/7 provider at 07:00Z must NOT emit peak_schedule_exposure.
		row("2026-10-05T07:00:00Z", "alpha", "s3", "deepinfra", marketModel, 1_000_000, 100_000, 5_000_000),
	}}

	b := Brief(res, f, &c, nil, BriefInputs{})
	var found []BriefEvent
	for _, ev := range b.Events {
		if ev.Type == EventPeakScheduleExposure {
			found = append(found, ev)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected 1 peak_schedule_exposure event, got %+v", found)
	}
	ev := found[0]
	if ev.Provider != "deepseek" || ev.PeakSharePct == nil || *ev.PeakSharePct != 50.0 {
		t.Fatalf("unexpected event fields: %+v", ev)
	}
	if ev.Link == "" || !strings.Contains(ev.Link, "#/models") {
		t.Fatalf("expected link to #/models, got %q", ev.Link)
	}
}

func TestBriefEvents_QuotaOscillation(t *testing.T) {
	f := Filter{
		Since: time.Date(2026, 10, 23, 0, 0, 0, 0, time.UTC),
		AsOf:  time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC),
	}
	c := card(t)
	in := BriefInputs{
		QuotaSentinels: []QuotaSentinelRef{
			{
				Plan:             "antigravity",
				Window:           "Gemini/300",
				Kind:             "unreset",
				PrePercent:       95,
				TransientPercent: 0,
				RecoveredPercent: 95,
				DetectedAt:       time.Date(2026, 10, 23, 16, 41, 0, 0, time.UTC),
				HysteresisSecs:   180,
			},
			{
				Plan:             "openai-codex",
				Window:           "Weekly/10080",
				Kind:             "unreset",
				PrePercent:       80,
				TransientPercent: 0,
				RecoveredPercent: 80,
				DetectedAt:       time.Date(2026, 10, 22, 10, 0, 0, 0, time.UTC), // outside window
				HysteresisSecs:   120,
			},
		},
	}

	b := Brief(local.Result{}, f, &c, nil, in)
	var osc []BriefEvent
	for _, ev := range b.Events {
		if ev.Type == EventQuotaOscillation {
			osc = append(osc, ev)
		}
	}
	if len(osc) != 1 {
		t.Fatalf("quota_oscillation events = %d (%+v), want 1 (in-window only)", len(osc), osc)
	}
	ev := osc[0]
	if ev.Plan != "antigravity" || ev.Window != "Gemini/300" || ev.Source != SourceQuotaSentinels {
		t.Fatalf("unexpected quota_oscillation event: %+v", ev)
	}
	if !strings.Contains(ev.Text, "95% -> 0% -> 95%") {
		t.Fatalf("unexpected quota_oscillation text: %q", ev.Text)
	}
}

func TestBriefEvents_SDKQueueStallSeparatesGrainsAndHonorsFilter(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 1, 0, 0, 0, time.UTC)
	ttft := 75_000.0
	done := 80_000.0
	res := local.Result{
		SDKObservations: []local.SDKObservation{
			{
				Key: "s1", Grain: SpeedGrainSDKStream, Provider: "anthropic", Model: "claude-sonnet-4-5",
				Repo: "alpha", Time: t0, FirstContentMS: &ttft, CompletedMS: &done,
			},
			{
				Key: "s2", Grain: SpeedGrainSDKMessage, Provider: "anthropic", Model: "claude-sonnet-4-5",
				Repo: "alpha", Time: t0, FirstContentMS: &ttft, CompletedMS: &done,
			},
		},
	}
	evs := queueStallEvents(res, nil, Filter{Agent: "pi"}, BriefInputs{})
	if len(evs) != 2 {
		t.Fatalf("expected 2 separate grain events, got %d (%+v)", len(evs), evs)
	}
	if evs[0].StallCount != 1 || evs[1].StallCount != 1 {
		t.Fatalf("expected StallCount=1 per grain, got %d and %d", evs[0].StallCount, evs[1].StallCount)
	}
	if evs := queueStallEvents(res, nil, Filter{Agent: "claude"}, BriefInputs{}); len(evs) != 0 {
		t.Fatalf("Agent=claude should filter out pi SDK stalls, got %+v", evs)
	}
	if evs := queueStallEvents(res, nil, Filter{ModelType: "open_weight"}, BriefInputs{}); len(evs) != 0 {
		t.Fatalf("ModelType=open_weight should filter out claude SDK stalls, got %+v", evs)
	}
}
