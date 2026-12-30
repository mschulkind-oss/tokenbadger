package pricing

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/quotaweights"
)

// CacheQuotaBranch names the explicit cache-quota assumption (§6.1).
type CacheQuotaBranch string

const (
	// BranchA assumes cache reads consume quota (a[cache_read] > 0).
	BranchA CacheQuotaBranch = "branch_a"
	// BranchB assumes cache reads consume negligible/zero quota (a[cache_read] ≈ 0).
	BranchB CacheQuotaBranch = "branch_b"
	// BranchMeasured uses empirically fitted weights from internal/ledger/quotaweights.
	BranchMeasured CacheQuotaBranch = "measured"
)

// WindowShape distinguishes rolling refill windows from fixed deadline caps (§5.2).
type WindowShape string

const (
	WindowRolling WindowShape = "rolling"
	WindowFixed   WindowShape = "fixed"
)

// QuotaWeightsSpec defines the per-token quota weights and explicit branch
// assumption for base-plus-spill allocation (§6.1, §7.1).
type QuotaWeightsSpec struct {
	Branch          CacheQuotaBranch      `json:"branch"`
	Description     string                `json:"description,omitempty"`
	Input           float64               `json:"input"`
	Output          float64               `json:"output"`
	CacheRead       float64               `json:"cache_read"`
	CacheWrite      float64               `json:"cache_write"`
	Empirical       *quotaweights.Weights `json:"-"`
	EmpiricalWindow string                `json:"empirical_window,omitempty"`
}

// NewBranchAWeights constructs a Branch A weight spec where cache reads
// consume quota (a[cache_read] > 0, normalized to input = 1).
func NewBranchAWeights(cacheReadWeight float64, description string) (QuotaWeightsSpec, error) {
	if cacheReadWeight <= 0 || math.IsNaN(cacheReadWeight) || math.IsInf(cacheReadWeight, 0) {
		return QuotaWeightsSpec{}, errors.New("branch_a requires cache_read weight > 0")
	}
	return QuotaWeightsSpec{
		Branch:      BranchA,
		Description: description,
		Input:       1.0,
		Output:      1.0,
		CacheRead:   cacheReadWeight,
		CacheWrite:  1.0,
	}, nil
}

// NewBranchBWeights constructs a Branch B weight spec where cache reads
// consume zero quota (a[cache_read] = 0).
func NewBranchBWeights(description string) QuotaWeightsSpec {
	return QuotaWeightsSpec{
		Branch:      BranchB,
		Description: description,
		Input:       1.0,
		Output:      1.0,
		CacheRead:   0.0,
		CacheWrite:  1.0,
	}
}

// NewMeasuredWeights constructs a weight spec backed by empirical weights
// from internal/ledger/quotaweights for the given window ("five_hour" or "seven_day").
func NewMeasuredWeights(w *quotaweights.Weights, window string) (QuotaWeightsSpec, error) {
	if w == nil {
		return QuotaWeightsSpec{}, errors.New("measured weights require non-nil quotaweights.Weights")
	}
	if window != quotaweights.FiveHour && window != quotaweights.Weekly {
		return QuotaWeightsSpec{}, fmt.Errorf("measured weights: unsupported window %q", window)
	}
	return QuotaWeightsSpec{
		Branch:          BranchMeasured,
		Description:     fmt.Sprintf("empirical quotaweights (%s)", window),
		Empirical:       w,
		EmpiricalWindow: window,
	}, nil
}

// Valid checks that the QuotaWeightsSpec states a valid explicit branch.
func (s QuotaWeightsSpec) Valid() error {
	switch s.Branch {
	case BranchA:
		if s.CacheRead <= 0 || s.Input < 0 || s.Output < 0 || s.CacheWrite < 0 {
			return errors.New("branch_a requires cache_read > 0 and non-negative weights")
		}
		return nil
	case BranchB:
		if s.CacheRead < 0 || s.CacheRead > 1e-9 || s.Input < 0 || s.Output < 0 || s.CacheWrite < 0 {
			return errors.New("branch_b requires cache_read ≈ 0 and non-negative weights")
		}
		if s.Input == 0 && s.Output == 0 && s.CacheWrite == 0 {
			return errors.New("branch_b requires at least one positive non-cache-read weight")
		}
		return nil
	case BranchMeasured:
		if s.Empirical == nil {
			return errors.New("measured branch requires non-nil Empirical weights")
		}
		if s.EmpiricalWindow != quotaweights.FiveHour && s.EmpiricalWindow != quotaweights.Weekly {
			return fmt.Errorf("measured branch: unsupported empirical_window %q", s.EmpiricalWindow)
		}
		return nil
	default:
		return fmt.Errorf("unknown cache-quota branch %q", s.Branch)
	}
}

// SpillUnit is one unit of workload (request, session, or batch) eligible for
// base-plus-spill allocation (§7.1).
type SpillUnit struct {
	UnitID        string   `json:"unit_id"`
	Model         string   `json:"model"`
	Input         int64    `json:"input"`
	Output        int64    `json:"output"`
	CacheRead     int64    `json:"cache_read"`
	CacheWrite    int64    `json:"cache_write"`
	CacheWrite1h  int64    `json:"cache_write_1h,omitempty"`
	ShadowCostUSD *float64 `json:"shadow_cost_usd"`
	ActualCostUSD *float64 `json:"actual_cost_usd,omitempty"`
}

func (u SpillUnit) totalTokens() int64 {
	return u.Input + u.Output + u.CacheRead + u.CacheWrite + u.CacheWrite1h
}

// SpillInput configures a base-plus-spill allocation for one subscription window.
type SpillInput struct {
	FeeUSD         *float64         `json:"fee_usd"`
	CapacityQuota  *float64         `json:"capacity_quota"`
	CapacityTokens *int64           `json:"capacity_tokens,omitempty"`
	Weights        QuotaWeightsSpec `json:"weights"`
	WindowShape    WindowShape      `json:"window_shape"`
	// WindowDuration and TimeRemaining apply deadline-aware behavior when
	// WindowShape == WindowFixed (§5.2).
	WindowDuration time.Duration `json:"window_duration,omitempty"`
	TimeRemaining  time.Duration `json:"time_remaining,omitempty"`
	// RollingReserveMinDensity is an optional steady-state value_density
	// threshold for rolling windows; under WindowFixed it scales down toward 0
	// as TimeRemaining approaches 0 so unused quota is not left on the floor.
	RollingReserveMinDensity float64     `json:"rolling_reserve_min_density,omitempty"`
	Units                    []SpillUnit `json:"units"`
}

// AllocatedUnit records the greedy value_density routing decision for one unit.
type AllocatedUnit struct {
	UnitID            string   `json:"unit_id"`
	Model             string   `json:"model"`
	TotalTokens       int64    `json:"total_tokens"`
	QuotaDemand       float64  `json:"quota_demand"`
	QuotaMeasured     bool     `json:"quota_measured"`
	ValueDensity      *float64 `json:"value_density"`
	ValueDensityKnown bool     `json:"value_density_known"`
	UnboundedDensity  bool     `json:"unbounded_density,omitempty"`
	BaseFraction      float64  `json:"base_fraction"`
	SpillFraction     float64  `json:"spill_fraction"`
	ShadowCostUSD     *float64 `json:"shadow_cost_usd,omitempty"`
	ActualCostUSD     *float64 `json:"actual_cost_usd,omitempty"`
}

// WindowAllocation is the base-plus-spill report for one window (§7.3).
// AmortizedRate is a derived ratio (fee / capacity) and is never added to any
// dollar total.
type WindowAllocation struct {
	BaseFee               *float64         `json:"base_fee"`
	AmortizedRate         *float64         `json:"amortized_rate"`
	SpilledShadow         *float64         `json:"spilled_shadow"`
	SpilledShadowCoverage float64          `json:"spilled_shadow_coverage"`
	SpilledActual         *float64         `json:"spilled_actual"`
	TotalSpend            *float64         `json:"total_spend,omitempty"`
	BranchAssumption      QuotaWeightsSpec `json:"branch_assumption"`
	WindowShape           WindowShape      `json:"window_shape"`
	DeadlineAware         bool             `json:"deadline_aware"`
	EffectiveMinDensity   float64          `json:"effective_min_density"`
	BaseShare             float64          `json:"base_share"`
	TotalQuotaDemand      float64          `json:"total_quota_demand"`
	BaseQuotaUsed         float64          `json:"base_quota_used"`
	SpilledQuota          float64          `json:"spilled_quota"`
	NullReason            string           `json:"null_reason,omitempty"`
	Allocations           []AllocatedUnit  `json:"allocations"`
}

// AllocateBasePlusSpill runs the greedy value_density base-plus-spill
// allocator (§7) for a single window. It requires an explicit cache-quota
// branch and window shape, never mutates inputs, and never sums amortized_rate
// into a dollar total.
func AllocateBasePlusSpill(in SpillInput) (WindowAllocation, error) {
	if err := in.Weights.Valid(); err != nil {
		return WindowAllocation{}, err
	}
	if in.WindowShape != WindowRolling && in.WindowShape != WindowFixed {
		return WindowAllocation{}, fmt.Errorf("unknown window_shape %q", in.WindowShape)
	}

	effectiveMinDensity := in.RollingReserveMinDensity
	if effectiveMinDensity < 0 {
		effectiveMinDensity = 0
	}
	deadlineAware := in.WindowShape == WindowFixed
	if deadlineAware && effectiveMinDensity > 0 {
		if in.WindowDuration > 0 {
			frac := float64(in.TimeRemaining) / float64(in.WindowDuration)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			effectiveMinDensity *= frac
		} else if in.TimeRemaining <= 0 {
			effectiveMinDensity = 0
		}
	}

	out := WindowAllocation{
		BaseFee:             in.FeeUSD,
		BranchAssumption:    in.Weights,
		WindowShape:         in.WindowShape,
		DeadlineAware:       deadlineAware,
		EffectiveMinDensity: effectiveMinDensity,
		Allocations:         make([]AllocatedUnit, 0, len(in.Units)),
	}

	type scoredUnit struct {
		unit  SpillUnit
		alloc AllocatedUnit
	}

	scored := make([]scoredUnit, 0, len(in.Units))
	var totalQuotaDemand float64
	var totalMeasuredTokens int64

	for _, u := range in.Units {
		au := AllocatedUnit{
			UnitID:        u.UnitID,
			Model:         u.Model,
			TotalTokens:   u.totalTokens(),
			ShadowCostUSD: u.ShadowCostUSD,
			ActualCostUSD: u.ActualCostUSD,
		}

		demand, measured := unitQuotaDemand(u, in.Weights)
		au.QuotaDemand = demand
		au.QuotaMeasured = measured
		if measured {
			totalQuotaDemand += demand
			totalMeasuredTokens += au.TotalTokens
		}

		if measured && u.ShadowCostUSD != nil {
			au.ValueDensityKnown = true
			if demand == 0 {
				if *u.ShadowCostUSD > 0 {
					// Leave ValueDensity nil when unbounded so JSON marshaling never fails on +Inf.
					au.UnboundedDensity = true
				} else {
					v := 0.0
					au.ValueDensity = &v
				}
			} else {
				v := *u.ShadowCostUSD / demand
				au.ValueDensity = &v
			}
		}

		scored = append(scored, scoredUnit{unit: u, alloc: au})
	}
	out.TotalQuotaDemand = totalQuotaDemand

	// Sort by QuotaMeasured desc, ValueDensityKnown desc, UnboundedDensity desc, ValueDensity desc, UnitID asc.
	sort.SliceStable(scored, func(i, j int) bool {
		a, b := scored[i].alloc, scored[j].alloc
		if a.QuotaMeasured != b.QuotaMeasured {
			return a.QuotaMeasured
		}
		if a.ValueDensityKnown != b.ValueDensityKnown {
			return a.ValueDensityKnown
		}
		if a.UnboundedDensity != b.UnboundedDensity {
			return a.UnboundedDensity
		}
		if a.ValueDensityKnown && a.ValueDensity != nil && b.ValueDensity != nil && *a.ValueDensity != *b.ValueDensity {
			return *a.ValueDensity > *b.ValueDensity
		}
		return a.UnitID < b.UnitID
	})

	hasCapQuota := in.CapacityQuota != nil && *in.CapacityQuota > 0
	hasCapTokens := in.CapacityTokens != nil && *in.CapacityTokens > 0
	hasFee := in.FeeUSD != nil && *in.FeeUSD > 0

	if !hasCapQuota && !hasCapTokens {
		out.NullReason = ReasonCapacityUnknown
	} else if !hasFee {
		out.NullReason = ReasonFeeUnknown
	}

	// AmortizedRate is fee / capacity_tokens (a derived ratio, never summed).
	if hasFee {
		if hasCapTokens {
			r := *in.FeeUSD / float64(*in.CapacityTokens)
			out.AmortizedRate = &r
		} else if hasCapQuota && totalQuotaDemand > 0 && totalMeasuredTokens > 0 {
			capTokens := (*in.CapacityQuota) * float64(totalMeasuredTokens) / totalQuotaDemand
			if capTokens > 0 {
				r := *in.FeeUSD / capTokens
				out.AmortizedRate = &r
			}
		}
	}

	// Greedy fill up to CapacityQuota.
	var remC float64
	if hasCapQuota {
		remC = *in.CapacityQuota
	}

	var spilledShadowSum float64
	var hasSpilledShadow bool
	var spilledTokens, spilledShadowCoveredTokens int64
	var spilledActualSum float64
	var hasSpilledActual bool
	var missingSpilledActual bool
	var anySpilled bool

	for i := range scored {
		au := &scored[i].alloc
		if !hasCapQuota || !au.QuotaMeasured {
			au.BaseFraction = 0
			au.SpillFraction = 1
		} else if au.QuotaDemand == 0 {
			if au.UnboundedDensity || effectiveMinDensity == 0 {
				au.BaseFraction = 1
				au.SpillFraction = 0
			} else {
				au.BaseFraction = 0
				au.SpillFraction = 1
			}
		} else if effectiveMinDensity > 0 && !au.ValueDensityKnown {
			au.BaseFraction = 0
			au.SpillFraction = 1
		} else if au.ValueDensityKnown && !au.UnboundedDensity && au.ValueDensity != nil && *au.ValueDensity < effectiveMinDensity {
			au.BaseFraction = 0
			au.SpillFraction = 1
		} else if remC <= 0 {
			au.BaseFraction = 0
			au.SpillFraction = 1
		} else if au.QuotaDemand <= remC {
			au.BaseFraction = 1
			au.SpillFraction = 0
			remC -= au.QuotaDemand
		} else {
			au.BaseFraction = remC / au.QuotaDemand
			au.SpillFraction = 1 - au.BaseFraction
			remC = 0
		}

		out.BaseQuotaUsed += au.QuotaDemand * au.BaseFraction
		out.SpilledQuota += au.QuotaDemand * au.SpillFraction

		if au.SpillFraction > 0 {
			anySpilled = true
			unitSpillTok := int64(math.Round(float64(au.TotalTokens) * au.SpillFraction))
			spilledTokens += unitSpillTok
			if au.ShadowCostUSD != nil {
				spilledShadowSum += *au.ShadowCostUSD * au.SpillFraction
				hasSpilledShadow = true
				spilledShadowCoveredTokens += unitSpillTok
			}
			if au.ActualCostUSD != nil {
				spilledActualSum += *au.ActualCostUSD * au.SpillFraction
				hasSpilledActual = true
			} else {
				missingSpilledActual = true
			}
		}
		out.Allocations = append(out.Allocations, *au)
	}

	if hasCapQuota && totalQuotaDemand > 0 {
		out.BaseShare = out.BaseQuotaUsed / totalQuotaDemand
	}

	if !anySpilled {
		zero := 0.0
		out.SpilledShadow = &zero
		out.SpilledShadowCoverage = 1.0
	} else {
		if hasSpilledShadow {
			out.SpilledShadow = &spilledShadowSum
		}
		if spilledTokens > 0 {
			out.SpilledShadowCoverage = float64(spilledShadowCoveredTokens) / float64(spilledTokens)
		} else if hasSpilledShadow {
			out.SpilledShadowCoverage = 1.0
		}
	}

	if hasSpilledActual && !missingSpilledActual {
		out.SpilledActual = &spilledActualSum
	}

	// TotalSpend is ONLY base_fee + spilled_actual (§7.3). AmortizedRate is
	// never added to a dollar amount.
	if hasFee {
		if !anySpilled {
			spend := *in.FeeUSD
			out.TotalSpend = &spend
		} else if hasSpilledActual && !missingSpilledActual {
			spend := *in.FeeUSD + spilledActualSum
			out.TotalSpend = &spend
		}
	}

	return out, nil
}

func unitQuotaDemand(u SpillUnit, w QuotaWeightsSpec) (float64, bool) {
	if w.Branch == BranchMeasured {
		tok := quotaweights.Tokens{
			Input:        u.Input,
			Output:       u.Output,
			CacheRead:    u.CacheRead,
			CacheWrite5m: u.CacheWrite,
			CacheWrite1h: u.CacheWrite1h,
		}
		pct, ok := w.Empirical.Percent(w.EmpiricalWindow, u.Model, tok)
		if !ok {
			return 0, false
		}
		return pct, true
	}
	demand := float64(u.Input)*w.Input +
		float64(u.Output)*w.Output +
		float64(u.CacheRead)*w.CacheRead +
		float64(u.CacheWrite+u.CacheWrite1h)*w.CacheWrite
	return demand, true
}
