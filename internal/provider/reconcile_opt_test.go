package provider

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// legacyObsLocalCost and legacyObsLocalUsageZero preserve the original
// by-value helper semantics for the differential reference implementation.
func legacyObsLocalCost(o local.Observation) float64 {
	if o.ActualUSD == nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(*o.ActualUSD), 64)
	if err != nil {
		return 0
	}
	return v
}

func legacyObsLocalUsageZero(o local.Observation) bool {
	for _, tok := range []local.Token{
		o.Tokens.Input, o.Tokens.Output, o.Tokens.CacheRead,
		o.Tokens.CacheWrite, o.Tokens.Reasoning, o.Tokens.Total,
	} {
		if tok.Value != nil && *tok.Value != 0 {
			return false
		}
	}
	return true
}

// referenceReconcileSessions is the pre-optimization nested scan, kept only
// for differential equivalence tests.
func referenceReconcileSessions(gens []*UpstreamGeneration, obs []local.Observation) *ReconciliationResult {
	matchedLocal := make([]bool, len(obs))
	matchedGens := make(map[string]bool)

	res := &ReconciliationResult{
		TotalUpstreamGenerations: len(gens),
		Details:                  make([]TurnReconciliation, 0, len(gens)),
	}

	for _, gen := range gens {
		if gen.GenerationID == "" {
			continue
		}
		for idx, o := range obs {
			if matchedLocal[idx] {
				continue
			}
			if o.ID != "" && o.ID == gen.GenerationID {
				matchedLocal[idx] = true
				matchedGens[gen.GenerationID] = true
				res.MatchedTurns++
				localCost := legacyObsLocalCost(o)
				if localCost == 0 && legacyObsLocalUsageZero(o) {
					res.ZeroLocalUsageMatches++
					res.ZeroLocalUsageMatchCostUSD += gen.Cost
				} else {
					res.NormalMatchedTurns++
				}
				res.TotalLocalEstimatedCost += localCost
				res.TotalUpstreamBilledCost += gen.Cost

				adherent := isProviderAdherent(gen)
				recordAdherence(&res.AdherenceStats, gen, adherent)

				res.Details = append(res.Details, TurnReconciliation{
					GenerationID: gen.GenerationID,
					SessionID:    gen.SessionID,
					Model:        gen.Model,
					Provider:     gen.Provider,
					MatchMethod:  "generation_id",
					LocalCost:    localCost,
					UpstreamCost: gen.Cost,
					CostVariance: localCost - gen.Cost,
					Timestamp:    gen.CreatedAt,
					Adherent:     adherent,
				})
				break
			}
		}
	}

	for _, gen := range gens {
		if matchedGens[gen.GenerationID] {
			continue
		}

		res.UnmatchedUpstream++
		res.ProviderOnlyUnmatched++
		res.TotalUpstreamBilledCost += gen.Cost

		adherent := isProviderAdherent(gen)
		recordAdherence(&res.AdherenceStats, gen, adherent)

		res.Details = append(res.Details, TurnReconciliation{
			GenerationID: gen.GenerationID,
			SessionID:    gen.SessionID,
			Model:        gen.Model,
			Provider:     gen.Provider,
			MatchMethod:  "unmatched",
			LocalCost:    0.0,
			UpstreamCost: gen.Cost,
			CostVariance: -gen.Cost,
			Timestamp:    gen.CreatedAt,
			Adherent:     adherent,
		})
	}

	res.CostVarianceUSD = res.TotalLocalEstimatedCost - res.TotalUpstreamBilledCost
	if res.TotalUpstreamBilledCost > 0 {
		res.CostVariancePercent = (res.CostVarianceUSD / res.TotalUpstreamBilledCost) * 100.0
	}

	if res.AdherenceStats.TotalFloorRequests > 0 {
		rate := float64(res.AdherenceStats.StreamLakeCount) / float64(res.AdherenceStats.TotalFloorRequests)
		res.AdherenceStats.AdherenceRate = &rate
	} else {
		res.AdherenceStats.AdherenceRate = nil
	}

	return res
}

func TestReconcileSessionsMatchesReferenceNestedScan(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	prompt := int64(10)
	explicit := []struct {
		name string
		gens []*UpstreamGeneration
		obs  []local.Observation
	}{
		{
			name: "empty inputs",
		},
		{
			name: "gens only",
			gens: []*UpstreamGeneration{
				{GenerationID: "gen-a", Model: "deepseek-floor", Provider: "Together", Cost: 0.002, CreatedAt: t0},
				{GenerationID: "", Model: "deepseek-floor", Provider: "StreamLake", Cost: 0.003, CreatedAt: t0},
			},
		},
		{
			name: "obs only",
			obs: []local.Observation{
				{ID: "gen-a", Time: t0, ActualUSD: strPtr("0.002")},
				{ID: "", Time: t0, ActualUSD: strPtr("0.001")},
			},
		},
		{
			name: "non chronological observations and conflict suffix",
			gens: []*UpstreamGeneration{
				{GenerationID: "gen-late", Model: "deepseek-floor", Provider: "StreamLake", Cost: 0.004, SessionID: "s-late", CreatedAt: t0.Add(time.Hour)},
				{GenerationID: "gen-early", Model: "deepseek-floor", Provider: "Together", Cost: 0.001, SessionID: "s-early", CreatedAt: t0},
				{GenerationID: "gen-conflict", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.002, CreatedAt: t0},
			},
			obs: []local.Observation{
				{ID: "gen-conflict/hash", Time: t0, ActualUSD: strPtr("0.002")},
				{ID: "gen-early", Time: t0, ActualUSD: strPtr("0.0005")},
				{ID: "gen-late", Time: t0, Tokens: local.Tokens{Input: local.Token{Value: &prompt}}},
			},
		},
		{
			name: "duplicate ids and zero local usage",
			gens: []*UpstreamGeneration{
				{GenerationID: "dup", Model: "deepseek-floor", Provider: "StreamLake", Cost: 0.001, CreatedAt: t0},
				{GenerationID: "dup", Model: "deepseek-floor", Provider: "Together", Cost: 0.002, CreatedAt: t0},
				{GenerationID: "dup", Model: "deepseek-floor", Provider: "Together", Cost: 0.003, CreatedAt: t0},
				{GenerationID: "", Model: "deepseek-floor", Provider: "Together", Cost: 0.004, CreatedAt: t0},
				{GenerationID: "zero", Model: "deepseek-floor", Provider: "DeepInfra", Cost: 0.005, CreatedAt: t0},
			},
			obs: []local.Observation{
				{ID: "dup", Time: t0, ActualUSD: strPtr("0.0015")},
				{ID: "dup", Time: t0},
				{ID: "zero", Time: t0, ActualUSD: strPtr("0")},
				{ID: "", Time: t0, ActualUSD: strPtr("0.009")},
			},
		},
	}

	for seed := int64(1); seed <= 6; seed++ {
		gens, obs := syntheticReconcileCase(seed, 120, 180)
		explicit = append(explicit, struct {
			name string
			gens []*UpstreamGeneration
			obs  []local.Observation
		}{
			name: fmt.Sprintf("synthetic-seed-%d", seed),
			gens: gens,
			obs:  obs,
		})
	}

	for _, tc := range explicit {
		t.Run(tc.name, func(t *testing.T) {
			gensBefore := make([]UpstreamGeneration, len(tc.gens))
			for i, g := range tc.gens {
				gensBefore[i] = *g
			}
			obsBefore := append([]local.Observation(nil), tc.obs...)

			got, err := ReconcileSessions(tc.gens, tc.obs)
			if err != nil {
				t.Fatalf("ReconcileSessions failed: %v", err)
			}
			want := referenceReconcileSessions(tc.gens, tc.obs)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("result differs from reference nested scan:\n got: %+v\nwant: %+v", got, want)
			}
			gotJSON, err := json.Marshal(got)
			if err != nil {
				t.Fatalf("marshal got: %v", err)
			}
			wantJSON, err := json.Marshal(want)
			if err != nil {
				t.Fatalf("marshal want: %v", err)
			}
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("JSON differs from reference nested scan:\n got: %s\nwant: %s", gotJSON, wantJSON)
			}

			for i, g := range tc.gens {
				if *g != gensBefore[i] {
					t.Fatalf("generation %d mutated by ReconcileSessions", i)
				}
			}
			if !reflect.DeepEqual(tc.obs, obsBefore) {
				t.Fatal("observations mutated by ReconcileSessions")
			}
		})
	}
}

func TestReconcileSessionsDuplicateIDConsumptionSemantics(t *testing.T) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)

	t.Run("one generation consumes first duplicate observation", func(t *testing.T) {
		gens := []*UpstreamGeneration{{
			GenerationID: "dup", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0,
		}}
		obs := []local.Observation{
			{ID: "dup", Time: t0, ActualUSD: strPtr("0.0007")},
			{ID: "dup", Time: t0, ActualUSD: strPtr("0.0099")},
		}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 1 || len(recon.Details) != 1 {
			t.Fatalf("matched=%d details=%d, want 1/1", recon.MatchedTurns, len(recon.Details))
		}
		if recon.Details[0].LocalCost != 0.0007 {
			t.Errorf("local cost = %v, want first observation cost 0.0007", recon.Details[0].LocalCost)
		}
		if recon.TotalLocalEstimatedCost != 0.0007 {
			t.Errorf("total local cost = %v, want 0.0007", recon.TotalLocalEstimatedCost)
		}
		if recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
			t.Errorf("unexpected unmatched counts: %+v", recon)
		}
	})

	t.Run("two generations consume two duplicate observations in slice order", func(t *testing.T) {
		gens := []*UpstreamGeneration{
			{GenerationID: "dup", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
			{GenerationID: "dup", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
		}
		obs := []local.Observation{
			{ID: "dup", Time: t0, ActualUSD: strPtr("0.0007")},
			{ID: "dup", Time: t0, ActualUSD: strPtr("0.0021")},
		}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 2 || len(recon.Details) != 2 {
			t.Fatalf("matched=%d details=%d, want 2/2", recon.MatchedTurns, len(recon.Details))
		}
		if recon.Details[0].LocalCost != 0.0007 || recon.Details[1].LocalCost != 0.0021 {
			t.Errorf("detail local costs = [%v %v], want [0.0007 0.0021]", recon.Details[0].LocalCost, recon.Details[1].LocalCost)
		}
	})

	t.Run("duplicate generation without remaining observation is skipped as unmatched", func(t *testing.T) {
		gens := []*UpstreamGeneration{
			{GenerationID: "dup", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0},
			{GenerationID: "dup", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.002, CreatedAt: t0},
		}
		obs := []local.Observation{{ID: "dup", Time: t0, ActualUSD: strPtr("0.0007")}}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 1 || recon.UnmatchedUpstream != 0 || recon.ProviderOnlyUnmatched != 0 {
			t.Errorf("matched=%d unmatched=%d provider_only=%d, want 1/0/0", recon.MatchedTurns, recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched)
		}
		if len(recon.Details) != 1 || recon.Details[0].MatchMethod != "generation_id" {
			t.Errorf("details = %+v, want only first matched generation", recon.Details)
		}
	})

	t.Run("local only observation is ignored", func(t *testing.T) {
		gens := []*UpstreamGeneration{{
			GenerationID: "gen-a", Model: "qwen/qwen3", Provider: "DeepInfra", Cost: 0.001, CreatedAt: t0,
		}}
		obs := []local.Observation{
			{ID: "gen-a", Time: t0, ActualUSD: strPtr("0.0007")},
			{ID: "local-only", Time: t0, ActualUSD: strPtr("0.5")},
		}
		recon, err := ReconcileSessions(gens, obs)
		if err != nil {
			t.Fatalf("ReconcileSessions failed: %v", err)
		}
		if recon.MatchedTurns != 1 || recon.TotalLocalEstimatedCost != 0.0007 {
			t.Errorf("matched=%d local total=%v, want 1/0.0007", recon.MatchedTurns, recon.TotalLocalEstimatedCost)
		}
	})
}

func TestReconcileSessionsLargeSyntheticExactID(t *testing.T) {
	const totalGens = 50000
	const matched = 45000
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	gens := make([]*UpstreamGeneration, totalGens)
	for i := range gens {
		model := "qwen/qwen3"
		if i%5 == 0 {
			model = "deepseek-floor"
		}
		gens[i] = &UpstreamGeneration{
			GenerationID: fmt.Sprintf("gen-%d", i),
			Model:        model,
			Provider:     "StreamLake",
			Cost:         0.001,
			CreatedAt:    t0.Add(time.Duration(i) * time.Second),
		}
	}
	obs := make([]local.Observation, matched+5000)
	for i := 0; i < matched; i++ {
		obs[i] = local.Observation{
			ID:        fmt.Sprintf("gen-%d", matched-1-i),
			Time:      t0.Add(time.Duration(i) * time.Second),
			ActualUSD: strPtr("0.001"),
		}
	}
	for i := matched; i < len(obs); i++ {
		obs[i] = local.Observation{
			ID:        fmt.Sprintf("obs-only-%d", i-matched),
			Time:      t0,
			ActualUSD: strPtr("0.5"),
		}
	}

	recon, err := ReconcileSessions(gens, obs)
	if err != nil {
		t.Fatalf("ReconcileSessions failed: %v", err)
	}
	if recon.TotalUpstreamGenerations != totalGens || recon.MatchedTurns != matched || recon.NormalMatchedTurns != matched {
		t.Fatalf("total=%d matched=%d normal=%d, want %d/%d/%d",
			recon.TotalUpstreamGenerations, recon.MatchedTurns, recon.NormalMatchedTurns, totalGens, matched, matched)
	}
	if recon.UnmatchedUpstream != totalGens-matched || recon.ProviderOnlyUnmatched != totalGens-matched {
		t.Fatalf("unmatched=%d provider_only=%d, want %d", recon.UnmatchedUpstream, recon.ProviderOnlyUnmatched, totalGens-matched)
	}
	if recon.AdherenceStats.TotalFloorRequests != totalGens/5 || recon.AdherenceStats.UnexpectedHops != 0 {
		t.Fatalf("adherence stats = %+v", recon.AdherenceStats)
	}
	if len(recon.Details) != totalGens {
		t.Fatalf("details=%d, want %d", len(recon.Details), totalGens)
	}
	if recon.Details[0].GenerationID != "gen-0" || recon.Details[0].MatchMethod != "generation_id" {
		t.Errorf("first detail = %+v", recon.Details[0])
	}
	if recon.Details[matched-1].GenerationID != fmt.Sprintf("gen-%d", matched-1) {
		t.Errorf("last matched detail = %+v", recon.Details[matched-1])
	}
	if recon.Details[matched].GenerationID != fmt.Sprintf("gen-%d", matched) || recon.Details[matched].MatchMethod != "unmatched" {
		t.Errorf("first unmatched detail = %+v", recon.Details[matched])
	}
}

func syntheticReconcileCase(seed int64, nGens, nObs int) ([]*UpstreamGeneration, []local.Observation) {
	rng := rand.New(rand.NewSource(seed))
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	models := []string{"deepseek/deepseek-v4.1-flash:floor", "deepseek-floor", "qwen/qwen3"}
	providers := []string{"StreamLake", "Together", "DeepInfra", "streamlake"}
	commonIDs := []string{"", "dup", "dup", "dup", "shared", "shared", "conflict-x/hash", "conflict-x", "session/1"}

	idFor := func(prefix string, limit int) string {
		if rng.Intn(3) != 0 {
			return commonIDs[rng.Intn(len(commonIDs))]
		}
		return fmt.Sprintf("%s-%d", prefix, rng.Intn(limit))
	}

	gens := make([]*UpstreamGeneration, nGens)
	for i := range gens {
		gens[i] = &UpstreamGeneration{
			GenerationID: idFor("gen", 60),
			Model:        models[rng.Intn(len(models))],
			Provider:     providers[rng.Intn(len(providers))],
			SessionID:    fmt.Sprintf("sess-%d", rng.Intn(8)),
			Cost:         float64(rng.Intn(5)) * 0.0005,
			CreatedAt:    t0.Add(time.Duration(rng.Intn(120)) * time.Second),
		}
	}
	usdChoices := []*string{nil, strPtr("0"), strPtr("0.0005"), strPtr("0.0010"), strPtr("bad"), strPtr("-0.0002")}
	tokenVals := []*int64{nil, new(int64), func() *int64 { v := int64(7); return &v }()}
	obs := make([]local.Observation, nObs)
	for i := range obs {
		obs[i] = local.Observation{
			ID:        idFor("gen", 60),
			Time:      t0.Add(time.Duration(rng.Intn(120)) * time.Second),
			ActualUSD: usdChoices[rng.Intn(len(usdChoices))],
			Tokens: local.Tokens{
				Input:  local.Token{Value: tokenVals[rng.Intn(len(tokenVals))]},
				Output: local.Token{Value: tokenVals[rng.Intn(len(tokenVals))]},
			},
		}
	}
	return gens, obs
}

func BenchmarkReconcileSessions(b *testing.B) {
	cases := []struct {
		name    string
		gens    int
		obs     int
		matched int
	}{
		{name: "G347k_O20k_0pct", gens: 347198, obs: 20000, matched: 0},
		{name: "G347k_O100k_50pct", gens: 347198, obs: 100000, matched: 50000},
		{name: "G347k_O347k_100pct", gens: 347198, obs: 347198, matched: 347198},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			gens, obs := buildReconcileBenchFixture(tc.gens, tc.obs, tc.matched)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				recon, err := ReconcileSessions(gens, obs)
				if err != nil {
					b.Fatalf("ReconcileSessions failed: %v", err)
				}
				if recon.MatchedTurns != tc.matched {
					b.Fatalf("matched=%d, want %d", recon.MatchedTurns, tc.matched)
				}
			}
		})
	}
}

func buildReconcileBenchFixture(nGens, nObs, nMatched int) ([]*UpstreamGeneration, []local.Observation) {
	t0 := time.Date(2026, 10, 10, 15, 0, 0, 0, time.UTC)
	gens := make([]*UpstreamGeneration, nGens)
	for i := range gens {
		gens[i] = &UpstreamGeneration{
			GenerationID: fmt.Sprintf("gen-%d", i),
			Model:        "deepseek/deepseek-v4.1-flash:floor",
			Provider:     "StreamLake",
			SessionID:    fmt.Sprintf("sess-%d", i%1000),
			Cost:         0.001,
			CreatedAt:    t0,
		}
	}
	obs := make([]local.Observation, nObs)
	cost := "0.001"
	for i := range obs {
		id := fmt.Sprintf("obs-%d", i)
		if i < nMatched && nMatched <= nGens {
			id = fmt.Sprintf("gen-%d", (i*nGens)/nMatched)
		}
		obs[i] = local.Observation{
			ID:        id,
			Time:      t0,
			ActualUSD: &cost,
		}
	}
	return gens, obs
}
