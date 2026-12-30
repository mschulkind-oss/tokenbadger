package pricing

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
)

func TestSpillCacheHeavyFlipsBetweenBranchAAndBranchB(t *testing.T) {
	fee := 100.0
	capQuota := 1_000_000.0 // 1M quota units

	// Unit 1: Output-heavy (1M output tokens, $1.20 shadow at $1.20/M).
	// Unit 2: Cache-heavy (1M cache_read tokens, $0.006 shadow at $0.006/M).
	units := []SpillUnit{
		{
			UnitID:        "output-heavy",
			Model:         "deepseek-chat",
			Output:        1_000_000,
			ShadowCostUSD: pf(1.20),
		},
		{
			UnitID:        "cache-heavy",
			Model:         "deepseek-chat",
			CacheRead:     1_000_000,
			ShadowCostUSD: pf(0.006),
		},
	}

	// Branch A (a[cache_read] = 1.0): cache-heavy has lowest value_density
	// (0.006 / 1M) vs output-heavy (1.20 / 1M), so output-heavy goes to base
	// and cache-heavy SPILLS.
	branchA, err := NewBranchAWeights(1.0, "token-weighted branch A")
	if err != nil {
		t.Fatalf("NewBranchAWeights: %v", err)
	}
	resA, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:        &fee,
		CapacityQuota: &capQuota,
		Weights:       branchA,
		WindowShape:   WindowRolling,
		Units:         units,
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill(BranchA): %v", err)
	}
	if resA.BranchAssumption.Branch != BranchA {
		t.Fatalf("branch = %q, want %q", resA.BranchAssumption.Branch, BranchA)
	}

	byID := func(allocs []AllocatedUnit, id string) AllocatedUnit {
		for _, a := range allocs {
			if a.UnitID == id {
				return a
			}
		}
		t.Fatalf("missing unit %q", id)
		return AllocatedUnit{}
	}

	outA := byID(resA.Allocations, "output-heavy")
	cacheA := byID(resA.Allocations, "cache-heavy")
	if outA.BaseFraction != 1.0 || outA.SpillFraction != 0.0 {
		t.Fatalf("Branch A: output-heavy should be 100%% base, got base=%v spill=%v", outA.BaseFraction, outA.SpillFraction)
	}
	if cacheA.BaseFraction != 0.0 || cacheA.SpillFraction != 1.0 {
		t.Fatalf("Branch A: cache-heavy should be 100%% spill, got base=%v spill=%v", cacheA.BaseFraction, cacheA.SpillFraction)
	}
	near(t, resA.SpilledShadow, 0.006, "Branch A spilled_shadow")

	// Branch B (a[cache_read] = 0): cache-heavy has unbounded value_density
	// (shadow > 0, quota_demand = 0), so cache-heavy flips to BASE!
	branchB := NewBranchBWeights("cache-free branch B")
	resB, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:        &fee,
		CapacityQuota: &capQuota,
		Weights:       branchB,
		WindowShape:   WindowRolling,
		Units:         units,
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill(BranchB): %v", err)
	}
	if resB.BranchAssumption.Branch != BranchB {
		t.Fatalf("branch = %q, want %q", resB.BranchAssumption.Branch, BranchB)
	}

	cacheB := byID(resB.Allocations, "cache-heavy")
	outB := byID(resB.Allocations, "output-heavy")
	if cacheB.BaseFraction != 1.0 || cacheB.SpillFraction != 0.0 || !cacheB.UnboundedDensity || cacheB.ValueDensity != nil {
		t.Fatalf("Branch B: cache-heavy should flip to 100%% base with unbounded density and nil ValueDensity, got %+v", cacheB)
	}
	if resB.Allocations[0].UnitID != "cache-heavy" {
		t.Fatalf("Branch B: expected unbounded unit sorted first, got %q", resB.Allocations[0].UnitID)
	}
	if _, err := json.Marshal(resB); err != nil {
		t.Fatalf("json.Marshal(resB) failed: %v", err)
	}
	if outB.BaseFraction != 1.0 || outB.SpillFraction != 0.0 {
		t.Fatalf("Branch B: output-heavy also fits in 1M capacity, got %+v", outB)
	}
	near(t, resB.SpilledShadow, 0.0, "Branch B spilled_shadow")
}

func TestSpillEmpiricalQuotaWeights(t *testing.T) {
	w, err := quotaweights.Embedded()
	if err != nil {
		t.Fatalf("quotaweights.Embedded: %v", err)
	}
	spec, err := NewMeasuredWeights(w, quotaweights.FiveHour)
	if err != nil {
		t.Fatalf("NewMeasuredWeights: %v", err)
	}

	fee := 100.0
	capQuota := 100.0 // 100% of five_hour bar
	res, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:        &fee,
		CapacityQuota: &capQuota,
		Weights:       spec,
		WindowShape:   WindowRolling,
		Units: []SpillUnit{
			{
				UnitID:        "sonnet-run",
				Model:         "claude-sonnet-5-5",
				Input:         1_000_000,
				Output:        500_000,
				CacheRead:     5_000_000,
				ShadowCostUSD: pf(7.50),
			},
			{
				UnitID:        "unmeasured-model",
				Model:         "unknown-model-x",
				Input:         100_000,
				ShadowCostUSD: pf(1.00),
			},
		},
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill: %v", err)
	}
	if res.BranchAssumption.Branch != BranchMeasured || res.BranchAssumption.EmpiricalWindow != quotaweights.FiveHour {
		t.Fatalf("unexpected branch assumption: %+v", res.BranchAssumption)
	}
	if res.Allocations[0].UnitID != "sonnet-run" || !res.Allocations[0].QuotaMeasured || res.Allocations[0].BaseFraction != 1.0 {
		t.Fatalf("expected sonnet-run measured and absorbed in base, got %+v", res.Allocations[0])
	}
	if res.Allocations[1].UnitID != "unmeasured-model" || res.Allocations[1].QuotaMeasured || res.Allocations[1].SpillFraction != 1.0 {
		t.Fatalf("expected unmeasured-model to spill, got %+v", res.Allocations[1])
	}
	near(t, res.SpilledShadow, 1.00, "spilled_shadow for unmeasured model")
}

func TestSpillWindowShapeRollingVsFixedDeadline(t *testing.T) {
	fee := 200.0
	capQuota := 100.0
	branchA, err := NewBranchAWeights(1.0, "token-weighted")
	if err != nil {
		t.Fatalf("NewBranchAWeights: %v", err)
	}

	// Unit has value_density = 0.05 / 50 = 0.001, below RollingReserveMinDensity = 0.005.
	units := []SpillUnit{
		{
			UnitID:        "low-density",
			Model:         "gpt-5.1-codex",
			Input:         50,
			ShadowCostUSD: pf(0.05),
		},
	}

	// Rolling window preserves steady-state reserve and spills low-density work.
	rolling, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:                   &fee,
		CapacityQuota:            &capQuota,
		Weights:                  branchA,
		WindowShape:              WindowRolling,
		RollingReserveMinDensity: 0.005,
		Units:                    units,
	})
	if err != nil {
		t.Fatalf("rolling: %v", err)
	}
	if rolling.DeadlineAware {
		t.Fatal("rolling window must have DeadlineAware=false")
	}
	if rolling.Allocations[0].SpillFraction != 1.0 {
		t.Fatalf("rolling should spill low-density unit below reserve, got %+v", rolling.Allocations[0])
	}

	// Fixed window near reset (10m remaining of 7d) lowers threshold and absorbs it
	// rather than leaving quota on the floor at reset (§5.2).
	fixed, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:                   &fee,
		CapacityQuota:            &capQuota,
		Weights:                  branchA,
		WindowShape:              WindowFixed,
		WindowDuration:           7 * 24 * time.Hour,
		TimeRemaining:            10 * time.Minute,
		RollingReserveMinDensity: 0.005,
		Units:                    units,
	})
	if err != nil {
		t.Fatalf("fixed: %v", err)
	}
	if !fixed.DeadlineAware {
		t.Fatal("fixed window must have DeadlineAware=true")
	}
	if fixed.Allocations[0].BaseFraction != 1.0 {
		t.Fatalf("fixed window near reset should absorb work into base, got %+v", fixed.Allocations[0])
	}
}

func TestSpillOutputFieldsAndNeverSumAmortizedRate(t *testing.T) {
	fee := 200.0
	capQuota := 100.0
	capTokens := int64(1_000_000)
	branchA, _ := NewBranchAWeights(0.1, "price-weighted")

	res, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:         &fee,
		CapacityQuota:  &capQuota,
		CapacityTokens: &capTokens,
		Weights:        branchA,
		WindowShape:    WindowRolling,
		Units: []SpillUnit{
			{
				UnitID:        "u1",
				Model:         "m1",
				Output:        100,
				ShadowCostUSD: pf(10.0),
				ActualCostUSD: pf(9.5),
			},
			{
				UnitID:        "u2-priced-spill",
				Model:         "m1",
				Input:         100,
				ShadowCostUSD: pf(2.0),
				ActualCostUSD: pf(1.8),
			},
			{
				UnitID:        "u3-unpriced-spill",
				Model:         "m1",
				Input:         100,
				ShadowCostUSD: nil, // reduces spilled_shadow coverage
				ActualCostUSD: pf(1.2),
			},
		},
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill: %v", err)
	}

	near(t, res.BaseFee, 200.0, "base_fee")
	near(t, res.AmortizedRate, 200.0/1_000_000.0, "amortized_rate")
	near(t, res.SpilledShadow, 2.0, "spilled_shadow")
	// u2 (100 tokens, priced) and u3 (100 tokens, unpriced) both spilled => coverage 0.5.
	if math.Abs(res.SpilledShadowCoverage-0.5) > 1e-9 {
		t.Fatalf("spilled_shadow_coverage = %v, want 0.5", res.SpilledShadowCoverage)
	}
	near(t, res.SpilledActual, 3.0, "spilled_actual (1.8 + 1.2)")
	// TotalSpend = base_fee + spilled_actual ONLY (never amortized_rate, never spilled_shadow).
	near(t, res.TotalSpend, 203.0, "total_spend")
}

func TestSpillUnmeasuredCapacityYieldsNilAmortized(t *testing.T) {
	fee := 200.0
	branchB := NewBranchBWeights("cache-free")
	res, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:        &fee,
		CapacityQuota: nil, // unmeasured
		Weights:       branchB,
		WindowShape:   WindowFixed,
		Units: []SpillUnit{
			{UnitID: "u1", Model: "m1", Input: 1000, ShadowCostUSD: pf(0.5)},
		},
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill: %v", err)
	}
	if res.AmortizedRate != nil {
		t.Fatalf("expected nil amortized_rate when capacity unmeasured, got %v", *res.AmortizedRate)
	}
	if res.NullReason != ReasonCapacityUnknown {
		t.Fatalf("null_reason = %q, want %q", res.NullReason, ReasonCapacityUnknown)
	}
	if res.BaseShare != 0 {
		t.Fatalf("base_share = %v, want 0", res.BaseShare)
	}
}

func TestSpillValidationErrors(t *testing.T) {
	if _, err := NewBranchAWeights(0, "bad"); err == nil {
		t.Fatal("expected error for BranchA with 0 cache_read weight")
	}
	if _, err := NewMeasuredWeights(nil, quotaweights.FiveHour); err == nil {
		t.Fatal("expected error for nil empirical weights")
	}
	if _, err := AllocateBasePlusSpill(SpillInput{
		WindowShape: WindowRolling,
	}); err == nil {
		t.Fatal("expected error for missing branch assumption")
	}
	if _, err := AllocateBasePlusSpill(SpillInput{
		Weights:     NewBranchBWeights("ok"),
		WindowShape: WindowShape("invalid"),
	}); err == nil {
		t.Fatal("expected error for unknown window_shape")
	}
}

func TestAuditP2S9_SpillAccounting(t *testing.T) {
	fee := 100.0
	capQ := 100.0
	sHigh := 20.0
	sLow := 1.0
	act1 := 2.5

	res, err := AllocateBasePlusSpill(SpillInput{
		FeeUSD:                   &fee,
		CapacityQuota:            &capQ,
		Weights:                  NewBranchBWeights("test"),
		WindowShape:              WindowRolling,
		RollingReserveMinDensity: 0.5, // requires >= $0.50 per quota unit
		Units: []SpillUnit{
			// high density: 20 / 10 = 2.0 >= 0.5 -> base
			{UnitID: "u-high", Model: "m1", Input: 10, ShadowCostUSD: &sHigh, ActualCostUSD: &act1},
			// unknown density: ShadowCostUSD == nil -> must spill when EffectiveMinDensity > 0
			{UnitID: "u-unknown", Model: "m1", Input: 30, ShadowCostUSD: nil, ActualCostUSD: &act1},
			// low density: 1 / 60 = 0.0167 < 0.5 -> spill; ActualCostUSD == nil -> SpilledActual/TotalSpend must be nil
			{UnitID: "u-low", Model: "m1", Input: 60, ShadowCostUSD: &sLow, ActualCostUSD: nil},
		},
	})
	if err != nil {
		t.Fatalf("AllocateBasePlusSpill: %v", err)
	}
	if res.BaseQuotaUsed != 10 {
		t.Fatalf("BaseQuotaUsed = %v, want 10", res.BaseQuotaUsed)
	}
	if math.Abs(res.BaseShare-0.1) > 1e-9 {
		t.Fatalf("BaseShare = %v, want 0.1 (BaseQuotaUsed / TotalQuotaDemand)", res.BaseShare)
	}
	for _, au := range res.Allocations {
		if au.UnitID == "u-unknown" && au.SpillFraction != 1 {
			t.Fatalf("expected unknown-density unit to spill when EffectiveMinDensity > 0, got %+v", au)
		}
	}
	if res.SpilledActual != nil {
		t.Fatalf("expected nil SpilledActual when a spilled unit lacks ActualCostUSD, got %v", *res.SpilledActual)
	}
	if res.TotalSpend != nil {
		t.Fatalf("expected nil TotalSpend when a spilled unit lacks ActualCostUSD, got %v", *res.TotalSpend)
	}
}

func TestSpillJSONMarshalAllBranches(t *testing.T) {
	fee := 100.0
	capQuota := 1_000_000.0
	capTokens := int64(1_000_000)

	branchA, err := NewBranchAWeights(1.0, "branch-a")
	if err != nil {
		t.Fatalf("NewBranchAWeights: %v", err)
	}
	w, err := quotaweights.Embedded()
	if err != nil {
		t.Fatalf("quotaweights.Embedded: %v", err)
	}
	measured, err := NewMeasuredWeights(w, quotaweights.FiveHour)
	if err != nil {
		t.Fatalf("NewMeasuredWeights: %v", err)
	}

	units := []SpillUnit{
		{
			UnitID:        "sonnet-output",
			Model:         "claude-sonnet-5-5",
			Output:        500_000,
			ShadowCostUSD: pf(3.0),
			ActualCostUSD: pf(2.5),
		},
		{
			UnitID:        "cache-only",
			Model:         "claude-sonnet-5-5",
			CacheRead:     1_000_000,
			ShadowCostUSD: pf(0.05),
		},
	}

	cases := []struct {
		name string
		in   SpillInput
	}{
		{
			name: "branch_a_rolling",
			in: SpillInput{
				FeeUSD:         &fee,
				CapacityQuota:  &capQuota,
				CapacityTokens: &capTokens,
				Weights:        branchA,
				WindowShape:    WindowRolling,
				Units:          units,
			},
		},
		{
			name: "branch_b_fixed_unbounded_density",
			in: SpillInput{
				FeeUSD:         &fee,
				CapacityQuota:  &capQuota,
				CapacityTokens: &capTokens,
				Weights:        NewBranchBWeights("branch-b"),
				WindowShape:    WindowFixed,
				WindowDuration: 7 * 24 * time.Hour,
				TimeRemaining:  10 * time.Minute,
				Units:          units,
			},
		},
		{
			name: "branch_measured_rolling",
			in: SpillInput{
				FeeUSD:        &fee,
				CapacityQuota: &capQuota,
				Weights:       measured,
				WindowShape:   WindowRolling,
				Units:         units,
			},
		},
		{
			name: "branch_b_unmeasured_capacity",
			in: SpillInput{
				FeeUSD:        &fee,
				CapacityQuota: nil,
				Weights:       NewBranchBWeights("branch-b-unmeasured"),
				WindowShape:   WindowRolling,
				Units:         units,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := AllocateBasePlusSpill(tc.in)
			if err != nil {
				t.Fatalf("AllocateBasePlusSpill(%s): %v", tc.name, err)
			}
			raw, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("json.Marshal(%s): %v", tc.name, err)
			}
			var decoded WindowAllocation
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", tc.name, err)
			}
			if decoded.BranchAssumption.Branch != res.BranchAssumption.Branch {
				t.Fatalf("decoded branch = %q, want %q", decoded.BranchAssumption.Branch, res.BranchAssumption.Branch)
			}
		})
	}
}
