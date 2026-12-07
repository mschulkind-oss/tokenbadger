package aggregate

// R3 task 2: per-model speed within one named grain. Fixtures are built here
// so grain populations can be tuned per case; every expectation is a literal
// count or a name the plan states.

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

func modelSpeedSDKRow(model string, tm time.Time, output, completedMS int64) local.SDKObservation {
	return local.SDKObservation{
		Provider: "p", Model: model, Repo: "r", Time: tm,
		Outcome: "success", Pairing: "paired", Grain: "sdk_stream_invocation",
		Tokens: local.Tokens{
			Input:  local.Token{Value: i64(100)},
			Output: local.Token{Value: i64(output)},
		},
		CompletedMS:    f64(float64(completedMS)),
		FirstContentMS: f64(200),
	}
}

func modelSpeedTokStatsRow(model string, tm time.Time, output, e2eMS int64) local.Observation {
	return local.Observation{
		Repo: "r", Model: model, Provider: "p", Time: tm,
		Tokens:   local.Tokens{Input: local.Token{Value: i64(100)}, Output: local.Token{Value: i64(output)}},
		TokStats: &local.TokStats{E2EMS: i64(e2eMS)},
	}
}

// TestModelSpeedGrainDefaultMostPopulated: the resolved grain is the
// most-populated one and every row carries it.
func TestModelSpeedGrainDefaultMostPopulated(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < 7; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("deepseek-v4.1-flash", tm, 100, 1000))
	}
	for i := 0; i < 3; i++ {
		res.Observations = append(res.Observations, modelSpeedTokStatsRow("deepseek-v4.1-flash", tm, 100, 1000))
	}
	payload := ModelSpeed(res, SpeedFilter{}, "")
	if payload.Grain != SpeedGrainSDKStream {
		t.Fatalf("grain = %q, want the most-populated sdk_stream_invocation", payload.Grain)
	}
	if len(payload.Rows) != 1 || payload.Rows[0].Family != "deepseek-v4.1-flash" {
		t.Fatalf("rows = %+v, want one folded family row", payload.Rows)
	}
	if payload.Rows[0].N != 7 {
		t.Fatalf("n = %d, want the sdk grain's 7 samples only", payload.Rows[0].N)
	}
	if payload.Rows[0].P50 == nil {
		t.Fatal("p50 is null at n=7; the median gate is 5")
	}
	// 100 output tokens over 1000 ms is 100 tok/s.
	if got := *payload.Rows[0].P50; got < 99.999 || got > 100.001 {
		t.Fatalf("p50 = %v, want 100 tok/s", got)
	}
}

// TestModelSpeedGrainTie: equal populations resolve by derive.PickGrain and
// the payload names both tied grains; no row carries a second grain.
func TestModelSpeedGrainTie(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < 6; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("m-sdk", tm, 100, 1000))
	}
	for i := 0; i < 6; i++ {
		res.Observations = append(res.Observations, modelSpeedTokStatsRow("m-tok", tm, 100, 1000))
	}
	populations := modelSpeedPopulations(res, SpeedFilter{})
	want, _ := derive.PickGrain(populations)
	payload := ModelSpeed(res, SpeedFilter{}, "")
	if payload.Grain != want {
		t.Fatalf("grain = %q, want derive.PickGrain's %q", payload.Grain, want)
	}
	if len(payload.TiedGrains) != 2 {
		t.Fatalf("tied_grains = %v, want both tied grains named", payload.TiedGrains)
	}
	for _, row := range payload.Rows {
		if row.Grain != payload.Grain {
			t.Fatalf("row %s grain = %q, want the resolved grain only", row.Family, row.Grain)
		}
	}
}

// TestModelSpeedInsufficientN: below derive.MinMedianN the cells are null and
// flagged; at the threshold they are numbers.
func TestModelSpeedInsufficientN(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < derive.MinMedianN-1; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("below", tm, 100, 1000))
	}
	payload := ModelSpeed(res, SpeedFilter{}, SpeedGrainSDK)
	if len(payload.Rows) != 1 {
		t.Fatalf("rows = %+v, want one", payload.Rows)
	}
	if !payload.Rows[0].InsufficientN || payload.Rows[0].P50 != nil || payload.Rows[0].P90 != nil {
		t.Fatalf("row = %+v, want insufficient_n with null quantiles", payload.Rows[0])
	}

	res = local.Result{}
	for i := 0; i < derive.MinMedianN; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("at", tm, 100, 1000))
	}
	payload = ModelSpeed(res, SpeedFilter{}, SpeedGrainSDK)
	if payload.Rows[0].InsufficientN || payload.Rows[0].P50 == nil {
		t.Fatalf("row at the threshold = %+v, want numbers", payload.Rows[0])
	}
}

// TestModelSpeedLegacyUnsupported: the legacy boundary emits no cells.
func TestModelSpeedLegacyUnsupported(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < 8; i++ {
		start := tm.Add(time.Duration(i) * time.Minute).UnixMilli()
		end := start + 1000
		res.Observations = append(res.Observations, local.Observation{
			Repo: "r", Model: "legacy", Provider: "p", Time: tm,
			Performance: &local.Performance{RatesFrom: "usage", AnchoredBy: "turn_start",
				TurnStartedAt: &start, EndedAt: &end},
		})
	}
	payload := ModelSpeed(res, SpeedFilter{}, SpeedGrainLegacy)
	if payload.Status != "unsupported_legacy_completion_boundary" {
		t.Fatalf("status = %q, want unsupported_legacy_completion_boundary", payload.Status)
	}
	if len(payload.Rows) != 0 {
		t.Fatalf("rows = %+v, want none on the legacy grain", payload.Rows)
	}
}

// TestModelSpeedNeverPoolsGrains: two grains in the fixture yield only the
// resolved one, and grain=all resolves rather than concatenating.
func TestModelSpeedNeverPoolsGrains(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < 5; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("same-family", tm, 100, 1000))
	}
	for i := 0; i < 2; i++ {
		res.Observations = append(res.Observations, modelSpeedTokStatsRow("same-family", tm, 100, 1000))
	}
	payload := ModelSpeed(res, SpeedFilter{Grain: SpeedGrainAll}, SpeedGrainAll)
	if payload.Grain != SpeedGrainSDKStream {
		t.Fatalf("grain = %q, want the resolved sdk_stream_invocation", payload.Grain)
	}
	if payload.Rows[0].N != 5 {
		t.Fatalf("n = %d, want 5 (never the 2 tokstats samples added in)", payload.Rows[0].N)
	}
}

// TestSpeedMedianMinNAliasesDerive: the median gate has one definition.
func TestSpeedMedianMinNAliasesDerive(t *testing.T) {
	if SpeedMedianMinN != derive.MinMedianN {
		t.Fatalf("SpeedMedianMinN = %d, derive.MinMedianN = %d: one spelling only", SpeedMedianMinN, derive.MinMedianN)
	}
}

// TestPerformanceGroupingUnchanged is B1's guard: the shipped speed section
// still emits deepseek-floor as its own row beside deepseek-v4.1-flash, so
// pricing.ModelFamily's pinned table did not fold the floor alias.
func TestPerformanceGroupingUnchanged(t *testing.T) {
	tm := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	res := local.Result{}
	for i := 0; i < 6; i++ {
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("deepseek-floor", tm, 100, 1000))
		res.SDKObservations = append(res.SDKObservations, modelSpeedSDKRow("deepseek-v4.1-flash", tm, 100, 1000))
	}
	profile, err := BuildSpeedProfile(res, SpeedFilter{Grain: SpeedGrainSDK})
	if err != nil {
		t.Fatal(err)
	}
	families := map[string]bool{}
	for _, row := range profile.Rows {
		families[row.ModelFamily] = true
	}
	if !families["deepseek-floor"] || !families["deepseek-v4.1-flash"] || len(families) != 2 {
		t.Fatalf("speed section families = %v, want deepseek-floor and deepseek-v4.1-flash as two rows", families)
	}
}
