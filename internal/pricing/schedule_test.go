package pricing

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestDeepSeekPeakWindowsUTC(t *testing.T) {
	rule := DeepSeekDirectScheduleRule()
	if rule.WeeklyPeakHours != 35 || rule.PeakMultiplier != 2.0 {
		t.Fatalf("unexpected rule metadata: %+v", rule)
	}

	edt := time.FixedZone("EDT", -4*3600)
	cases := []struct {
		name string
		at   time.Time
		peak bool
	}{
		{"mon 00:59Z off-peak", time.Date(2026, 10, 5, 0, 59, 59, 0, time.UTC), false},
		{"mon 01:00Z peak1 start", time.Date(2026, 10, 5, 1, 0, 0, 0, time.UTC), true},
		{"mon 03:59Z peak1 end-1s", time.Date(2026, 10, 5, 3, 59, 59, 0, time.UTC), true},
		{"mon 04:00Z gap", time.Date(2026, 10, 5, 4, 0, 0, 0, time.UTC), false},
		{"mon 05:59Z gap end", time.Date(2026, 10, 5, 5, 59, 59, 0, time.UTC), false},
		{"mon 06:00Z peak2 start", time.Date(2026, 10, 5, 6, 0, 0, 0, time.UTC), true},
		{"mon 09:59Z peak2 end-1s", time.Date(2026, 10, 5, 9, 59, 59, 0, time.UTC), true},
		{"mon 10:00Z off-peak", time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC), false},
		{"sat 02:00Z weekend off-peak", time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC), false},
		{"sun 07:00Z weekend off-peak", time.Date(2026, 10, 11, 7, 0, 0, 0, time.UTC), false},
		{"sun 21:00 EDT == mon 01:00Z peak", time.Date(2026, 10, 4, 21, 0, 0, 0, edt), true},
		{"zero time", time.Time{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rule.IsPeakAt(tc.at); got != tc.peak {
				t.Fatalf("IsPeakAt(%s) = %v, want %v", tc.at, got, tc.peak)
			}
			wantMult := 1.0
			if tc.peak {
				wantMult = 2.0
			}
			if got := rule.MultiplierAt(tc.at); got != wantMult {
				t.Fatalf("MultiplierAt(%s) = %v, want %v", tc.at, got, wantMult)
			}
		})
	}
}

func TestEvaluatePeakScheduleWindowedVsFlat(t *testing.T) {
	ts := []time.Time{
		time.Date(2026, 10, 5, 2, 0, 0, 0, time.UTC),  // Mon peak
		time.Date(2026, 10, 5, 7, 30, 0, 0, time.UTC), // Mon peak
		time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC), // Mon off-peak
		time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC), // Sat off-peak
	}

	ds := EvaluatePeakSchedule("deepseek", ts)
	if !ds.HasWindowedSchedule || !ds.Exposed {
		t.Fatalf("expected deepseek to be windowed and exposed: %+v", ds)
	}
	if ds.PeakCount != 2 || ds.OffPeakCount != 2 || ds.TotalTimestamps != 4 {
		t.Fatalf("unexpected counts: %+v", ds)
	}
	if ds.PeakSharePct == nil || *ds.PeakSharePct != 50.0 {
		t.Fatalf("PeakSharePct = %v, want 50.0", ds.PeakSharePct)
	}
	if ds.LatestPeakTime != "2026-10-05T07:30:00Z" {
		t.Fatalf("LatestPeakTime = %q, want 2026-10-05T07:30:00Z", ds.LatestPeakTime)
	}

	// Flat 24/7 promo / marketplace tiers never expose peak surcharge.
	for _, flat := range []string{"deepinfra", "gmicloud", "kilo", "streamlake"} {
		exp := EvaluatePeakSchedule(flat, ts)
		if exp.HasWindowedSchedule || exp.Exposed || exp.PeakCount != 0 {
			t.Fatalf("%s should be flat 24/7: %+v", flat, exp)
		}
		if exp.PeakSharePct == nil || *exp.PeakSharePct != 0.0 {
			t.Fatalf("%s PeakSharePct = %v, want 0.0", flat, exp.PeakSharePct)
		}
	}

	// Empty timestamps: PeakSharePct must be nil, not 0.
	empty := EvaluatePeakSchedule("deepseek", nil)
	if empty.PeakSharePct != nil || empty.Exposed {
		t.Fatalf("empty timestamps should have nil PeakSharePct: %+v", empty)
	}
}

func makeTestDeepSeekCard() ScheduleCard {
	effFrom := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	checkedAt := time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC)
	return ScheduleCard{
		CardID:   "deepseek/deepseek-flash/direct",
		Provider: "deepseek",
		ModelKey: "deepseek-flash",
		Currency: CurrencyUSD,
		Unit:     UnitUSDPer1MTokens,
		Version:  "deepseek-flash@2026-09-21",
		Aliases:  []string{"deepseek/deepseek-v4.1-flash"},
		Rows: []ScheduleRow{
			{
				RowID:         "r1",
				EffectiveFrom: effFrom,
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 0.15, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 0.60, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.003, Billed: BoolPtr(true)},
					CacheWrite: FieldRate{Rate: 0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				Peak: &PeakSchedule{
					Multiplier: 2.0,
					Calendar: &HolidayCalendar{
						Name:                "cn-public-2026",
						PublicHolidays:      []string{"2026-10-01", "2026-10-02"},
						AdjustedWorkingDays: []string{"2026-10-09"},
					},
					Windows: []PeakWindow{
						{
							Days:     []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
							Start:    "01:00",
							End:      "04:00",
							Timezone: "UTC",
						},
						{
							Days:     []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday},
							Start:    "06:00",
							End:      "10:00",
							Timezone: "UTC",
						},
					},
				},
				Fees: []FeeComponent{
					{
						ComponentID: "ds-vat",
						Kind:        "vat",
						Basis:       "top_up_amount",
						Value:       0.06,
						Unit:        "fraction",
						Floor:       0,
						Recoverable: true,
					},
				},
				SourceURL:       "https://api-docs.deepseek.com/quick_start/pricing",
				SourceCheckedAt: checkedAt,
			},
		},
	}
}

func approxEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestScheduleCardValidation(t *testing.T) {
	base := makeTestDeepSeekCard()
	if err := base.Validate(); err != nil {
		t.Fatalf("valid card rejected: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*ScheduleCard)
		wantErr string
	}{
		{
			name:    "non-per-1M unit rejected",
			mutate:  func(c *ScheduleCard) { c.Unit = "USD per 1_000 tokens" },
			wantErr: "unit must be",
		},
		{
			name:    "non-USD currency rejected",
			mutate:  func(c *ScheduleCard) { c.Currency = "EUR" },
			wantErr: "currency must be",
		},
		{
			name:    "empty rows rejected",
			mutate:  func(c *ScheduleCard) { c.Rows = nil },
			wantErr: "at least one row",
		},
		{
			name:    "missing source_url rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].SourceURL = "" },
			wantErr: "source_url is required",
		},
		{
			name:    "missing source_checked_at rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].SourceCheckedAt = time.Time{} },
			wantErr: "source_checked_at is required",
		},
		{
			name:    "missing billed flag rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].Fields.CacheWrite.Billed = nil },
			wantErr: "explicitly set billed",
		},
		{
			name:    "missing reasoning policy rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].Fields.Reasoning.Reason = "" },
			wantErr: "subset_of_output",
		},
		{
			name:    "peak row with nil calendar rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].Peak.Calendar = nil },
			wantErr: "calendar",
		},
		{
			name:    "peak row with empty calendar name rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].Peak.Calendar.Name = "   " },
			wantErr: "calendar",
		},
		{
			name:    "invalid calendar date rejected",
			mutate:  func(c *ScheduleCard) { c.Rows[0].Peak.Calendar.PublicHolidays = []string{"2026/10/01"} },
			wantErr: "public_holiday",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := makeTestDeepSeekCard()
			// Deep copy rows/peak/calendar so mutations don't alias
			row := c.Rows[0]
			peak := *row.Peak
			cal := *peak.Calendar
			peak.Calendar = &cal
			row.Peak = &peak
			c.Rows = []ScheduleRow{row}

			tc.mutate(&c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestPriceWorkloadMidWindowRateChange(t *testing.T) {
	split := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	checked := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)

	card := ScheduleCard{
		CardID:   "openrouter/deepseek-v4.1-flash/streamlake",
		Provider: "openrouter",
		ModelKey: "deepseek/deepseek-v4.1-flash",
		Endpoint: "streamlake",
		Currency: CurrencyUSD,
		Unit:     UnitUSDPer1MTokens,
		Version:  "streamlake@2026-10-10",
		Rows: []ScheduleRow{
			{
				RowID:         "before",
				EffectiveFrom: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
				EffectiveTo:   &split,
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 0.20, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 0.80, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.01, Billed: BoolPtr(true)},
					CacheWrite: FieldRate{Rate: 0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				SourceURL:       "https://openrouter.ai/api/v1/models",
				SourceCheckedAt: checked,
			},
			{
				RowID:         "after",
				EffectiveFrom: split,
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 0.15, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 0.60, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.003, Billed: BoolPtr(true)},
					CacheWrite: FieldRate{Rate: 0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				SourceURL:       "https://openrouter.ai/api/v1/models",
				SourceCheckedAt: checked,
			},
		},
	}

	pinned := true
	events := []WorkloadEvent{
		{
			EventID:        "e1",
			Timestamp:      split.Add(-1 * time.Minute),
			ModelServed:    "deepseek/deepseek-v4.1-flash",
			ServedEndpoint: "streamlake",
			EndpointPinned: &pinned,
			Input:          TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
			Output:         TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheRead:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheWrite:     TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
		},
		{
			EventID:        "e2",
			Timestamp:      split, // exact EffectiveFrom of row "after"
			ModelServed:    "deepseek/deepseek-v4.1-flash",
			ServedEndpoint: "streamlake",
			EndpointPinned: &pinned,
			Input:          TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
			Output:         TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheRead:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheWrite:     TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
		},
	}

	res, err := PriceWorkload(events, card)
	if err != nil {
		t.Fatalf("PriceWorkload error: %v", err)
	}
	if res.CountKnown != 2 || res.SumKnownUSD == nil || !approxEqual(*res.SumKnownUSD, 0.35, 1e-9) {
		t.Fatalf("unexpected sum_known: %+v", res)
	}
	if len(res.RateSegments) != 2 {
		t.Fatalf("expected 2 rate_segments, got %d: %+v", len(res.RateSegments), res.RateSegments)
	}
	if res.RateSegments[0].RowID != "before" || res.RateSegments[1].RowID != "after" {
		t.Fatalf("unexpected segment row IDs: %+v", res.RateSegments)
	}
	if res.PriceFidelity != FidelityObserved || res.Counterfactual {
		t.Fatalf("expected observed confirmed price, got fidelity=%s counterfactual=%v", res.PriceFidelity, res.Counterfactual)
	}
}

func TestPriceWorkloadUTCPeakAndCalendarSuppression(t *testing.T) {
	card := makeTestDeepSeekCard()

	cases := []struct {
		name     string
		ts       time.Time
		wantMult float64
		wantPeak bool
	}{
		{"mon 00:59:59Z off-peak", time.Date(2026, 10, 5, 0, 59, 59, 0, time.UTC), 1.0, false},
		{"mon 01:00:00Z peak1 start", time.Date(2026, 10, 5, 1, 0, 0, 0, time.UTC), 2.0, true},
		{"mon 03:59:59Z peak1 end-1s", time.Date(2026, 10, 5, 3, 59, 59, 0, time.UTC), 2.0, true},
		{"mon 04:00:00Z off-peak gap", time.Date(2026, 10, 5, 4, 0, 0, 0, time.UTC), 1.0, false},
		{"mon 06:00:00Z peak2 start", time.Date(2026, 10, 5, 6, 0, 0, 0, time.UTC), 2.0, true},
		{"mon 09:59:59Z peak2 end-1s", time.Date(2026, 10, 5, 9, 59, 59, 0, time.UTC), 2.0, true},
		{"mon 10:00:00Z off-peak", time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC), 1.0, false},
		{"thu 2026-10-01 public holiday suppressed", time.Date(2026, 10, 1, 2, 0, 0, 0, time.UTC), 1.0, false},
		{"fri 2026-10-09 adjusted working day suppressed", time.Date(2026, 10, 9, 7, 0, 0, 0, time.UTC), 1.0, false},
		{"sat 2026-10-10 weekend off-peak", time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC), 1.0, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := WorkloadEvent{
				EventID:     "e1",
				Timestamp:   tc.ts,
				ModelServed: "deepseek-flash",
				Input:       TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
				Output:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				CacheWrite:  TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
			}
			res, err := PriceWorkload([]WorkloadEvent{ev}, card)
			if err != nil {
				t.Fatalf("PriceWorkload error: %v", err)
			}
			pe := res.Events[0]
			if pe.IsPeak != tc.wantPeak || pe.Multiplier != tc.wantMult {
				t.Fatalf("got peak=%v mult=%v, want peak=%v mult=%v", pe.IsPeak, pe.Multiplier, tc.wantPeak, tc.wantMult)
			}
			wantCost := 0.15 * tc.wantMult
			if pe.CostUSD == nil || !approxEqual(*pe.CostUSD, wantCost, 1e-9) {
				t.Fatalf("got cost=%v, want %v", pe.CostUSD, wantCost)
			}
		})
	}
}

func TestPriceWorkloadFeeFloorsAndRecoverableVAT(t *testing.T) {
	t.Run("recoverable VAT on DeepSeek direct", func(t *testing.T) {
		card := makeTestDeepSeekCard()
		events := []WorkloadEvent{
			{
				EventID:     "e1",
				Timestamp:   time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC), // off-peak
				ModelServed: "deepseek-flash",
				Input:       TokenFieldValue{Value: 10_000_000, Fidelity: FidelityObserved}, // $1.50
				Output:      TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},  // $0.60
				CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				CacheWrite:  TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
			},
		}
		res, err := PriceWorkload(events, card)
		if err != nil {
			t.Fatalf("PriceWorkload error: %v", err)
		}
		// inference = 2.10; 6% recoverable VAT = 0.126
		if !approxEqual(*res.SumKnownUSD, 2.10, 1e-9) {
			t.Fatalf("SumKnownUSD = %v, want 2.10", *res.SumKnownUSD)
		}
		if !approxEqual(*res.RecoverableFeesUSD, 0.126, 1e-9) || !approxEqual(*res.NonRecoverableFeesUSD, 0, 1e-9) {
			t.Fatalf("fees mismatch: rec=%v nonrec=%v", *res.RecoverableFeesUSD, *res.NonRecoverableFeesUSD)
		}
		if !approxEqual(*res.AllInGrossUSD, 2.226, 1e-9) || !approxEqual(*res.AllInNetOfRecoverableUSD, 2.10, 1e-9) {
			t.Fatalf("all-in mismatch: gross=%v net=%v", *res.AllInGrossUSD, *res.AllInNetOfRecoverableUSD)
		}
	})

	t.Run("OpenRouter 5.5% platform fee with $0.80 floor", func(t *testing.T) {
		checked := time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC)
		orCard := ScheduleCard{
			CardID:   "openrouter/deepseek-v4.1-flash/streamlake",
			Provider: "openrouter",
			ModelKey: "deepseek/deepseek-v4.1-flash",
			Currency: CurrencyUSD,
			Unit:     UnitUSDPer1MTokens,
			Version:  "or@2026-09-21",
			Rows: []ScheduleRow{
				{
					RowID:         "r1",
					EffectiveFrom: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC),
					Fields: ScheduleFields{
						Input:      FieldRate{Rate: 0.15, Billed: BoolPtr(true)},
						Output:     FieldRate{Rate: 0.60, Billed: BoolPtr(true)},
						CacheRead:  FieldRate{Rate: 0.003, Billed: BoolPtr(true)},
						CacheWrite: FieldRate{Rate: 0, Billed: BoolPtr(false)},
						Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
					},
					Fees: []FeeComponent{
						{
							ComponentID: "or-card-fee",
							Kind:        "platform_fee",
							Basis:       "purchase_amount",
							Value:       5.5,
							Unit:        "percent",
							Floor:       0.80,
							Recoverable: false,
						},
					},
					SourceURL:       "https://openrouter.ai/pricing",
					SourceCheckedAt: checked,
				},
			},
		}

		// Small workload ($1.50 inference -> 5.5% = $0.0825 < $0.80 floor -> floor hits)
		smallRes, err := PriceWorkload([]WorkloadEvent{
			{
				EventID:     "small",
				Timestamp:   time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
				ModelServed: "deepseek/deepseek-v4.1-flash",
				Input:       TokenFieldValue{Value: 10_000_000, Fidelity: FidelityObserved},
				Output:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			},
		}, orCard)
		if err != nil {
			t.Fatalf("small PriceWorkload error: %v", err)
		}
		if len(smallRes.Fees) != 1 || !smallRes.Fees[0].FloorHit || !approxEqual(smallRes.Fees[0].AmountUSD, 0.80, 1e-9) {
			t.Fatalf("expected $0.80 floor hit, got %+v", smallRes.Fees)
		}
		if !approxEqual(*smallRes.AllInGrossUSD, 2.30, 1e-9) || !approxEqual(*smallRes.AllInNetOfRecoverableUSD, 2.30, 1e-9) {
			t.Fatalf("small all-in mismatch: gross=%v net=%v", *smallRes.AllInGrossUSD, *smallRes.AllInNetOfRecoverableUSD)
		}

		// Large workload ($100.00 inference -> 5.5% = $5.50 > $0.80 floor -> no floor hit)
		largeRes, err := PriceWorkload([]WorkloadEvent{
			{
				EventID:     "large",
				Timestamp:   time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
				ModelServed: "deepseek/deepseek-v4.1-flash",
				Input:       TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				Output:      TokenFieldValue{Value: 100_000_000, Fidelity: FidelityObserved}, // $60
				CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			},
			{
				EventID:     "large2",
				Timestamp:   time.Date(2026, 10, 5, 12, 1, 0, 0, time.UTC),
				ModelServed: "deepseek/deepseek-v4.1-flash",
				Input:       TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
				Output:      TokenFieldValue{Value: 100_000_000, Fidelity: FidelityObserved}, // $60 (total $120)
				CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			},
		}, orCard)
		if err != nil {
			t.Fatalf("large PriceWorkload error: %v", err)
		}
		// Fee applied once to workload total ($120 * 5.5% = $6.60)
		if len(largeRes.Fees) != 1 || largeRes.Fees[0].FloorHit || !approxEqual(largeRes.Fees[0].AmountUSD, 6.60, 1e-9) {
			t.Fatalf("expected $6.60 fee without floor, got %+v", largeRes.Fees)
		}
	})
}

func TestPriceWorkloadNullNeverZeroAndEmpty(t *testing.T) {
	card := makeTestDeepSeekCard()

	// Empty workload -> nil SumKnownUSD with ReasonEmpty
	emptyRes, err := PriceWorkload(nil, card)
	if err != nil {
		t.Fatalf("empty PriceWorkload error: %v", err)
	}
	if emptyRes.SumKnownUSD != nil || emptyRes.NullReason != ReasonEmpty {
		t.Fatalf("empty workload: got sum=%v reason=%q, want nil / %q", emptyRes.SumKnownUSD, emptyRes.NullReason, ReasonEmpty)
	}

	// Zero with unavailable fidelity on a billed field -> null field_unavailable
	unavailEv := WorkloadEvent{
		EventID:     "claude-bridge-zero",
		Timestamp:   time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC),
		ModelServed: "deepseek-flash",
		Input:       TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
		Output:      TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
		CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
	}
	unavailRes, err := PriceWorkload([]WorkloadEvent{unavailEv}, card)
	if err != nil {
		t.Fatalf("unavail PriceWorkload error: %v", err)
	}
	if unavailRes.SumKnownUSD != nil || unavailRes.NullReason != ReasonFieldUnavailable {
		t.Fatalf("unavailable zero: got sum=%v reason=%q, want nil / %q", unavailRes.SumKnownUSD, unavailRes.NullReason, ReasonFieldUnavailable)
	}
	if unavailRes.Events[0].CostUSD != nil || unavailRes.Events[0].NullField != "input" {
		t.Fatalf("event should be null on input: %+v", unavailRes.Events[0])
	}

	// Zero with observed fidelity -> prices normally ($0.0006 for 1000 output tokens)
	obsZeroEv := WorkloadEvent{
		EventID:     "observed-zero",
		Timestamp:   time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC),
		ModelServed: "deepseek-flash",
		Input:       TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		Output:      TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
		CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		CacheWrite:  TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable}, // unbilled
	}
	obsRes, err := PriceWorkload([]WorkloadEvent{obsZeroEv}, card)
	if err != nil {
		t.Fatalf("obsZero PriceWorkload error: %v", err)
	}
	if obsRes.SumKnownUSD == nil || !approxEqual(*obsRes.SumKnownUSD, 0.0006, 1e-9) {
		t.Fatalf("observed zero should price normally, got %v", obsRes.SumKnownUSD)
	}
}

func TestPriceWorkloadEndpointMismatchAndPriceGapDedup(t *testing.T) {
	checked := time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)
	card := ScheduleCard{
		CardID:   "openrouter/deepseek-v4.1-flash/streamlake",
		Provider: "openrouter",
		ModelKey: "deepseek/deepseek-v4.1-flash",
		Endpoint: "streamlake",
		Currency: CurrencyUSD,
		Unit:     UnitUSDPer1MTokens,
		Version:  "streamlake@2026-10-07",
		Rows: []ScheduleRow{
			{
				RowID:         "r1",
				EffectiveFrom: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 0.15, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 0.60, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.003, Billed: BoolPtr(true)},
					CacheWrite: FieldRate{Rate: 0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				SourceURL:       "https://openrouter.ai/api/v1/models",
				SourceCheckedAt: checked,
			},
		},
	}

	ts := time.Date(2026, 10, 8, 12, 0, 0, 0, time.UTC)
	events := []WorkloadEvent{
		{
			EventID:        "mismatch-endpoint",
			Timestamp:      ts,
			ModelServed:    "deepseek/deepseek-v4.1-flash[1m]", // normalized match
			ServedEndpoint: "deepinfra",
			Input:          TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
			Output:         TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheRead:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
		{
			EventID:     "unconfirmed-endpoint",
			Timestamp:   ts,
			ModelServed: "deepseek/deepseek-v4.1-flash",
			Input:       TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
			Output:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
			CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
		{
			EventID:     "gap-1a",
			Timestamp:   ts,
			ModelServed: "glm-5.3-flash",
			Input:       TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
			Output:      TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
			CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
		{
			EventID:     "gap-1b",
			Timestamp:   ts,
			ModelServed: "glm-5.3-flash",
			Input:       TokenFieldValue{Value: 2000, Fidelity: FidelityObserved},
			Output:      TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
			CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
		{
			EventID:     "gap-2",
			Timestamp:   ts,
			ModelServed: "claude-opus-4",
			Input:       TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
			Output:      TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
			CacheRead:   TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
	}

	res, err := PriceWorkload(events, card)
	if err != nil {
		t.Fatalf("PriceWorkload error: %v", err)
	}
	if res.Events[0].EndpointStatus != EndpointStatusMismatch || !res.Events[0].Counterfactual || res.Events[0].PriceFidelity != FidelityEstimated {
		t.Fatalf("expected endpoint mismatch downgrade on event 0: %+v", res.Events[0])
	}
	if res.Events[1].EndpointStatus != EndpointStatusUnpinnedCounterfactual || !res.Events[1].Counterfactual || res.Events[1].PriceFidelity != FidelityEstimated {
		t.Fatalf("expected unpinned counterfactual downgrade on event 1: %+v", res.Events[1])
	}
	if !res.Counterfactual || res.PriceFidelity != FidelityEstimated {
		t.Fatalf("expected workload counterfactual estimated, got counterfactual=%v fidelity=%s", res.Counterfactual, res.PriceFidelity)
	}
	if len(res.PriceGaps) != 2 {
		t.Fatalf("expected 2 deduplicated price_gap records, got %d: %+v", len(res.PriceGaps), res.PriceGaps)
	}
	if res.PriceGaps[0].ModelKey != "claude-opus-4" || res.PriceGaps[0].Count != 1 {
		t.Fatalf("unexpected gap[0]: %+v", res.PriceGaps[0])
	}
	if res.PriceGaps[1].ModelKey != "glm-5.3-flash" || res.PriceGaps[1].Count != 2 {
		t.Fatalf("unexpected gap[1]: %+v", res.PriceGaps[1])
	}
	if res.CountKnown != 2 || res.CountUnavailable != 3 {
		t.Fatalf("unexpected counts: known=%d unavail=%d", res.CountKnown, res.CountUnavailable)
	}
	if res.Coverage == nil || !approxEqual(*res.Coverage, 0.4, 1e-9) {
		t.Fatalf("unexpected coverage: %v", res.Coverage)
	}
}

func TestPriceWorkloadEffectiveDatedFeeChange(t *testing.T) {
	checked := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	split := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	card := ScheduleCard{
		CardID:   "deepseek/deepseek-v4.1-flash/direct",
		Provider: "deepseek",
		ModelKey: "deepseek-v4.1-flash",
		Currency: CurrencyUSD,
		Unit:     UnitUSDPer1MTokens,
		Version:  "vat-change@2026-10",
		Rows: []ScheduleRow{
			{
				RowID:         "oct-early",
				EffectiveFrom: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
				EffectiveTo:   &split,
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 1.0, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 1.0, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					CacheWrite: FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				Fees: []FeeComponent{
					{ComponentID: "vat", Kind: "vat", Basis: "invoice_amount", Value: 5.0, Unit: "percent", Recoverable: true},
				},
				SourceURL:       "https://api-docs.deepseek.com/quick_start/pricing",
				SourceCheckedAt: checked,
			},
			{
				RowID:         "oct-late",
				EffectiveFrom: time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC),
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 1.0, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 1.0, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					CacheWrite: FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				Fees: []FeeComponent{
					{ComponentID: "vat", Kind: "vat", Basis: "invoice_amount", Value: 6.0, Unit: "percent", Recoverable: true},
				},
				SourceURL:       "https://api-docs.deepseek.com/quick_start/pricing",
				SourceCheckedAt: checked,
			},
		},
	}

	events := []WorkloadEvent{
		{
			EventID:     "e1",
			Timestamp:   time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
			ModelServed: "deepseek-v4.1-flash",
			Input:       TokenFieldValue{Value: 100_000_000, Fidelity: FidelityObserved}, // $100
			Output:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
		{
			EventID:     "e2",
			Timestamp:   time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC),
			ModelServed: "deepseek-v4.1-flash",
			Input:       TokenFieldValue{Value: 200_000_000, Fidelity: FidelityObserved}, // $200
			Output:      TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
	}

	res, err := PriceWorkload(events, card)
	if err != nil {
		t.Fatalf("PriceWorkload error: %v", err)
	}
	if !approxEqual(*res.SumKnownUSD, 300.0, 1e-9) {
		t.Fatalf("SumKnownUSD = %v, want 300.0", *res.SumKnownUSD)
	}
	if len(res.Fees) != 2 {
		t.Fatalf("len(Fees) = %d, want 2: %+v", len(res.Fees), res.Fees)
	}
	// 5% of $100 = $5.00, 6% of $200 = $12.00 -> total $17.00 (not 11% of $300 = $33.00).
	if !approxEqual(res.Fees[0].AmountUSD, 5.0, 1e-9) || !approxEqual(res.Fees[1].AmountUSD, 12.0, 1e-9) {
		t.Fatalf("fee amounts = [%v, %v], want [5.0, 12.0]", res.Fees[0].AmountUSD, res.Fees[1].AmountUSD)
	}
	if !approxEqual(*res.TotalFeesUSD, 17.0, 1e-9) || !approxEqual(*res.AllInGrossUSD, 317.0, 1e-9) {
		t.Fatalf("totalFees=%v gross=%v, want 17.0 and 317.0", *res.TotalFeesUSD, *res.AllInGrossUSD)
	}
}

func TestAuditP2S9_PriceWorkloadUnpriceableDoesNotDowngrade(t *testing.T) {
	checked := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	rowStart := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	card := ScheduleCard{
		CardID:   "anthropic/claude-sonnet-4/direct",
		Provider: "anthropic",
		ModelKey: "claude-sonnet-4",
		Endpoint: "api.anthropic.com",
		Currency: CurrencyUSD,
		Unit:     UnitUSDPer1MTokens,
		Version:  "v1",
		Rows: []ScheduleRow{
			{
				RowID:         "oct",
				EffectiveFrom: rowStart,
				Fields: ScheduleFields{
					Input:      FieldRate{Rate: 3.0, Billed: BoolPtr(true)},
					Output:     FieldRate{Rate: 15.0, Billed: BoolPtr(true)},
					CacheRead:  FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					CacheWrite: FieldRate{Rate: 0.0, Billed: BoolPtr(false)},
					Reasoning:  ReasoningFieldPolicy{Billed: BoolPtr(false), Reason: "subset_of_output"},
				},
				Peak: &PeakSchedule{
					Multiplier: 2.0,
					Windows: []PeakWindow{
						{Timezone: "America/New_York", Start: "09:00", End: "17:00"},
					},
					Calendar: &HolidayCalendar{Name: "us"},
				},
				SourceURL:       "https://anthropic.com/pricing",
				SourceCheckedAt: checked,
			},
		},
	}

	pinned := true
	unpinned := false
	events := []WorkloadEvent{
		// Unpriceable (before EffectiveFrom), also requested_fallback and unpinned:
		// must NOT taint workload fidelity or counterfactual flag.
		{
			EventID:        "unpriceable-before-effective",
			Timestamp:      time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC),
			ModelRequested: "claude-sonnet-4",
			EndpointPinned: &unpinned,
			Input:          TokenFieldValue{Value: 1000, Fidelity: FidelityEstimated},
			Output:         TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
		},
		// Unpriceable (field unavailable) with unpinned endpoint:
		{
			EventID:        "unpriceable-missing-field",
			Timestamp:      time.Date(2026, 10, 12, 14, 0, 0, 0, time.UTC),
			ModelServed:    "claude-sonnet-4",
			ServedEndpoint: "other.example.com",
			Input:          TokenFieldValue{Value: 0, Fidelity: FidelityUnavailable},
			Output:         TokenFieldValue{Value: 1000, Fidelity: FidelityObserved},
		},
		// Valid observed & pinned event during America/New_York peak (10:00 EDT = 14:00 UTC):
		{
			EventID:        "valid-peak",
			Timestamp:      time.Date(2026, 10, 12, 14, 0, 0, 0, time.UTC),
			ModelServed:    "claude-sonnet-4",
			ServedEndpoint: "api.anthropic.com",
			EndpointPinned: &pinned,
			Input:          TokenFieldValue{Value: 1_000_000, Fidelity: FidelityObserved},
			Output:         TokenFieldValue{Value: 0, Fidelity: FidelityObserved},
		},
	}

	res, err := PriceWorkload(events, card)
	if err != nil {
		t.Fatalf("PriceWorkload error: %v", err)
	}
	if res.PriceFidelity != FidelityObserved {
		t.Fatalf("PriceFidelity = %q, want %q", res.PriceFidelity, FidelityObserved)
	}
	if res.Counterfactual {
		t.Fatalf("expected Counterfactual=false, got true (reason=%q)", res.CounterfactualReason)
	}
	if res.CountKnown != 1 || res.CountUnavailable != 2 {
		t.Fatalf("counts known=%d unavail=%d, want 1/2", res.CountKnown, res.CountUnavailable)
	}
	// Peak multiplier 2.0 * $3.00 = $6.00
	if res.SumKnownUSD == nil || !approxEqual(*res.SumKnownUSD, 6.0, 1e-9) {
		t.Fatalf("SumKnownUSD = %v, want 6.0", res.SumKnownUSD)
	}
}
