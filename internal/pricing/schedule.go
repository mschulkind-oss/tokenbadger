package pricing

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Schedule kind constants for rate-card time-of-day pricing rules.
const (
	ScheduleKindFlat              = "flat_24_7"
	ScheduleKindWindowedSurcharge = "windowed_surcharge"
)

// ScheduleWindow is a half-open [StartHourUTC, EndHourUTC) interval in UTC.
type ScheduleWindow struct {
	StartHourUTC int `json:"start_hour_utc"`
	EndHourUTC   int `json:"end_hour_utc"`
}

// ScheduleRule describes whether a provider/route applies time-of-day
// surcharges (e.g. DeepSeek Direct 35h/wk 2x peak) or flat 24/7 pricing.
type ScheduleRule struct {
	ID              string           `json:"id"`
	Provider        string           `json:"provider"`
	Kind            string           `json:"kind"`
	PeakMultiplier  float64          `json:"peak_multiplier"`
	WeeklyPeakHours int              `json:"weekly_peak_hours"`
	WeekdaysOnly    bool             `json:"weekdays_only"`
	WindowsUTC      []ScheduleWindow `json:"windows_utc,omitempty"`
	Description     string           `json:"description,omitempty"`
}

// DeepSeekDirectScheduleRule returns the published DeepSeek Direct 35h/wk
// 2x peak schedule: 01:00-04:00 and 06:00-10:00 UTC, Monday-Friday.
func DeepSeekDirectScheduleRule() ScheduleRule {
	return ScheduleRule{
		ID:              "deepseek-direct-35h-peak",
		Provider:        "deepseek",
		Kind:            ScheduleKindWindowedSurcharge,
		PeakMultiplier:  2.0,
		WeeklyPeakHours: 35,
		WeekdaysOnly:    true,
		WindowsUTC: []ScheduleWindow{
			{StartHourUTC: 1, EndHourUTC: 4},
			{StartHourUTC: 6, EndHourUTC: 10},
		},
		Description: "01:00-04:00 & 06:00-10:00 UTC Mon-Fri (2x peak surcharge)",
	}
}

// FlatScheduleRule returns a flat 24/7 schedule rule with no peak surcharge.
func FlatScheduleRule(provider string) ScheduleRule {
	return ScheduleRule{
		ID:              "flat-24-7",
		Provider:        provider,
		Kind:            ScheduleKindFlat,
		PeakMultiplier:  1.0,
		WeeklyPeakHours: 0,
		Description:     "flat 24/7 (no peak surcharge)",
	}
}

// ScheduleRuleForProvider returns the schedule rule for provider and reports
// whether the provider uses a windowed surcharge schedule.
func ScheduleRuleForProvider(provider string) (ScheduleRule, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	switch p {
	case "deepseek", "deepseek-direct", "deepseek_direct":
		r := DeepSeekDirectScheduleRule()
		r.Provider = provider
		return r, true
	default:
		return FlatScheduleRule(provider), false
	}
}

// IsPeakAt reports whether instant t falls inside r's peak surcharge windows.
func (r ScheduleRule) IsPeakAt(t time.Time) bool {
	if r.Kind != ScheduleKindWindowedSurcharge || len(r.WindowsUTC) == 0 || t.IsZero() {
		return false
	}
	u := t.UTC()
	if r.WeekdaysOnly && (u.Weekday() == time.Saturday || u.Weekday() == time.Sunday) {
		return false
	}
	h := u.Hour()
	for _, w := range r.WindowsUTC {
		if h >= w.StartHourUTC && h < w.EndHourUTC {
			return true
		}
	}
	return false
}

// MultiplierAt returns r.PeakMultiplier when t is inside a peak window, or 1.0
// otherwise.
func (r ScheduleRule) MultiplierAt(t time.Time) float64 {
	if r.IsPeakAt(t) && r.PeakMultiplier > 0 {
		return r.PeakMultiplier
	}
	return 1.0
}

// PeakScheduleExposure summarizes how many timestamps for a provider fell
// inside windowed provider surcharge hours (§7.2 "Peak schedule exposure").
type PeakScheduleExposure struct {
	Provider            string       `json:"provider"`
	Rule                ScheduleRule `json:"rule"`
	HasWindowedSchedule bool         `json:"has_windowed_schedule"`
	Exposed             bool         `json:"exposed"`
	TotalTimestamps     int          `json:"total_timestamps"`
	PeakCount           int          `json:"peak_count"`
	OffPeakCount        int          `json:"off_peak_count"`
	PeakSharePct        *float64     `json:"peak_share_pct"`
	LatestPeakTime      string       `json:"latest_peak_time,omitempty"`
}

// EvaluatePeakSchedule evaluates timestamps against the schedule rule for
// provider. Zero timestamps are skipped; PeakSharePct is nil when no valid
// timestamps exist.
func EvaluatePeakSchedule(provider string, timestamps []time.Time) PeakScheduleExposure {
	rule, windowed := ScheduleRuleForProvider(provider)
	return EvaluatePeakScheduleWithRule(provider, rule, windowed, timestamps)
}

// EvaluatePeakScheduleWithRule evaluates timestamps against an explicit rule.
func EvaluatePeakScheduleWithRule(provider string, rule ScheduleRule, windowed bool, timestamps []time.Time) PeakScheduleExposure {
	out := PeakScheduleExposure{
		Provider:            provider,
		Rule:                rule,
		HasWindowedSchedule: windowed || rule.Kind == ScheduleKindWindowedSurcharge,
	}
	var latestPeak time.Time
	for _, ts := range timestamps {
		if ts.IsZero() {
			continue
		}
		out.TotalTimestamps++
		if rule.IsPeakAt(ts) {
			out.PeakCount++
			if ts.After(latestPeak) {
				latestPeak = ts
			}
		} else {
			out.OffPeakCount++
		}
	}
	if out.TotalTimestamps > 0 {
		pct := float64(out.PeakCount) / float64(out.TotalTimestamps) * 100
		out.PeakSharePct = &pct
	}
	out.Exposed = out.HasWindowedSchedule && out.PeakCount > 0
	if !latestPeak.IsZero() {
		out.LatestPeakTime = latestPeak.UTC().Format(time.RFC3339)
	}
	return out
}

// Schedule-aware rate cards, peak/holiday calendars, separate fees, and
// price_gap tracking (docs/reference/price-model.md).

const (
	CurrencyUSD        = "USD"
	UnitUSDPer1MTokens = "USD per 1_000_000 tokens"
)

const (
	ReasonEmpty                 = "empty"
	ReasonFieldUnavailable      = "field_unavailable"
	ReasonNoCard                = "no_card"
	ReasonNoRateForTimestamp    = "no_rate_for_timestamp"
	ReasonEventTimestampMissing = "timestamp_missing"
)

const (
	EndpointStatusPinnedConfirmed        = "pinned_confirmed"
	EndpointStatusMismatch               = "endpoint_mismatch"
	EndpointStatusUnpinnedCounterfactual = "unpinned_counterfactual"
)

// FieldFidelity is the three-valued ledger fidelity for a token field (§3.1).
type FieldFidelity string

const (
	FidelityObserved    FieldFidelity = "observed"
	FidelityEstimated   FieldFidelity = "estimated"
	FidelityUnavailable FieldFidelity = "unavailable"
)

// BoolPtr returns a pointer to b for explicit FieldRate.Billed declarations.
func BoolPtr(b bool) *bool { return &b }

// FieldRate is one token field's per-1M rate and explicit billed flag (§4.1).
type FieldRate struct {
	Rate   float64 `json:"rate"`
	Billed *bool   `json:"billed"`
	Unit   string  `json:"unit,omitempty"`
}

// ReasoningFieldPolicy explicitly declares that reasoning tokens are a subset
// of output tokens and are not billed separately (§3.2, §4.1).
type ReasoningFieldPolicy struct {
	Billed *bool  `json:"billed"`
	Reason string `json:"reason"`
}

// ScheduleFields holds the four token fields plus explicit reasoning policy.
type ScheduleFields struct {
	Input      FieldRate            `json:"input"`
	Output     FieldRate            `json:"output"`
	CacheRead  FieldRate            `json:"cache_read"`
	CacheWrite FieldRate            `json:"cache_write"`
	Reasoning  ReasoningFieldPolicy `json:"reasoning"`
}

// HolidayCalendar suppresses peak windows on public holidays and adjusted
// working days in the window's timezone (§4.5).
type HolidayCalendar struct {
	Name                string   `json:"name"`
	PublicHolidays      []string `json:"public_holidays,omitempty"`       // YYYY-MM-DD
	AdjustedWorkingDays []string `json:"adjusted_working_days,omitempty"` // YYYY-MM-DD
}

// PeakWindow is a timezone-aware half-open [Start, End) window on Days.
type PeakWindow struct {
	Days     []time.Weekday `json:"days,omitempty"` // empty = all days
	Start    string         `json:"start"`          // "HH:MM"
	End      string         `json:"end"`            // "HH:MM" (up to "24:00")
	Timezone string         `json:"timezone"`       // IANA timezone, e.g. "UTC"
}

// PeakSchedule defines peak surcharge windows and their mandatory calendar (§4.5).
type PeakSchedule struct {
	Windows    []PeakWindow     `json:"windows"`
	Multiplier float64          `json:"multiplier"`
	Calendar   *HolidayCalendar `json:"calendar"`
}

// FeeComponent is a separate purchase tax or platform fee applied once to the
// workload inference total, never folded into per-token rates (§4.5).
type FeeComponent struct {
	ComponentID string  `json:"component_id,omitempty"`
	Kind        string  `json:"kind"`        // e.g. "vat", "platform_fee"
	Basis       string  `json:"basis"`       // e.g. "top_up_amount", "purchase_amount"
	Value       float64 `json:"value"`       // rate (fraction/percent) or flat USD
	Unit        string  `json:"unit"`        // "fraction", "percent", "USD"
	Floor       float64 `json:"floor"`       // minimum fee in USD (0 = none)
	Recoverable bool    `json:"recoverable"` // true for recoverable VAT
	SourceURL   string  `json:"source_url,omitempty"`
}

// ScheduleRow is one effective-dated rate row on a ScheduleCard (§4.1).
type ScheduleRow struct {
	RowID           string         `json:"row_id,omitempty"`
	EffectiveFrom   time.Time      `json:"effective_from"`
	EffectiveTo     *time.Time     `json:"effective_to,omitempty"`
	Fields          ScheduleFields `json:"fields"`
	Peak            *PeakSchedule  `json:"peak,omitempty"`
	Fees            []FeeComponent `json:"fees,omitempty"`
	SourceURL       string         `json:"source_url"`
	SourceCheckedAt time.Time      `json:"source_checked_at"`
}

// ScheduleCard is a versioned, sourced, unit-checked rate card (§4.1).
type ScheduleCard struct {
	CardID   string        `json:"card_id"`
	Provider string        `json:"provider"`
	ModelKey string        `json:"model_key"`
	Endpoint string        `json:"endpoint,omitempty"`
	Currency string        `json:"currency"`
	Unit     string        `json:"unit"`
	Version  string        `json:"version"`
	Aliases  []string      `json:"aliases,omitempty"`
	Rows     []ScheduleRow `json:"rows"`
}

// TokenFieldValue pairs a token count with its three-valued fidelity (§3.1).
type TokenFieldValue struct {
	Value    int64         `json:"value"`
	Fidelity FieldFidelity `json:"fidelity"`
}

// WorkloadEvent is a single usage event input to PriceWorkload.
type WorkloadEvent struct {
	EventID        string          `json:"event_id"`
	Timestamp      time.Time       `json:"timestamp"`
	ModelRequested string          `json:"model_requested,omitempty"`
	ModelServed    string          `json:"model_served,omitempty"`
	ServedEndpoint string          `json:"served_endpoint,omitempty"`
	EndpointPinned *bool           `json:"endpoint_pinned,omitempty"`
	Input          TokenFieldValue `json:"input"`
	Output         TokenFieldValue `json:"output"`
	CacheRead      TokenFieldValue `json:"cache_read"`
	CacheWrite     TokenFieldValue `json:"cache_write"`
}

// PricedEvent is the per-event output of PriceWorkload (§3.3).
type PricedEvent struct {
	EventID              string             `json:"event_id"`
	CostUSD              *float64           `json:"cost_usd"`
	NullReason           string             `json:"null_reason,omitempty"`
	NullField            string             `json:"null_field,omitempty"`
	PricedFields         map[string]float64 `json:"priced_fields,omitempty"`
	PriceFidelity        FieldFidelity      `json:"price_fidelity"`
	ModelMatch           string             `json:"model_match,omitempty"` // "exact" | "normalized" | "requested_fallback" | "none"
	EndpointStatus       string             `json:"endpoint_status,omitempty"`
	Counterfactual       bool               `json:"counterfactual,omitempty"`
	CounterfactualReason string             `json:"counterfactual_reason,omitempty"`
	RowID                string             `json:"row_id,omitempty"`
	Multiplier           float64            `json:"multiplier,omitempty"`
	IsPeak               bool               `json:"is_peak,omitempty"`
}

// RateSegment summarizes a contiguous or grouped rate row + peak regime used
// during a workload reprice (§3.3, §4.5).
type RateSegment struct {
	SegmentID     string     `json:"segment_id"`
	RowID         string     `json:"row_id,omitempty"`
	EffectiveFrom time.Time  `json:"effective_from"`
	EffectiveTo   *time.Time `json:"effective_to,omitempty"`
	Multiplier    float64    `json:"multiplier"`
	IsPeak        bool       `json:"is_peak"`
	Events        int        `json:"events"`
}

// AppliedFee is a fee component evaluated once on the workload inference total.
type AppliedFee struct {
	ComponentID string  `json:"component_id,omitempty"`
	Kind        string  `json:"kind"`
	Basis       string  `json:"basis"`
	Value       float64 `json:"value"`
	Unit        string  `json:"unit"`
	Floor       float64 `json:"floor"`
	FloorHit    bool    `json:"floor_hit,omitempty"`
	Recoverable bool    `json:"recoverable"`
	AmountUSD   float64 `json:"amount_usd"`
}

// ComponentCoverage reports field-level priceability across the workload (§3.3).
type ComponentCoverage struct {
	KnownCount       int      `json:"known_count"`
	UnavailableCount int      `json:"unavailable_count"`
	UnbilledCount    int      `json:"unbilled_count"`
	Coverage         *float64 `json:"coverage"`
}

// PriceGap records an unmatched (model_key, card_id) pair (§4.2, §15).
type PriceGap struct {
	ModelKey string `json:"model_key"`
	CardID   string `json:"card_id"`
	Count    int    `json:"count"`
}

// PricedWorkload is the complete output of PriceWorkload (§3.3).
type PricedWorkload struct {
	CardID                   string                       `json:"card_id"`
	CardVersion              string                       `json:"card_version"`
	Events                   []PricedEvent                `json:"events"`
	SumKnownUSD              *float64                     `json:"sum_known_usd"`
	NullReason               string                       `json:"null_reason,omitempty"`
	CountKnown               int                          `json:"count_known"`
	CountUnavailable         int                          `json:"count_unavailable"`
	Coverage                 *float64                     `json:"coverage"`
	Components               map[string]ComponentCoverage `json:"components"`
	RateSegments             []RateSegment                `json:"rate_segments,omitempty"`
	Fees                     []AppliedFee                 `json:"fees,omitempty"`
	TotalFeesUSD             *float64                     `json:"total_fees_usd"`
	RecoverableFeesUSD       *float64                     `json:"recoverable_fees_usd"`
	NonRecoverableFeesUSD    *float64                     `json:"non_recoverable_fees_usd"`
	AllInGrossUSD            *float64                     `json:"all_in_gross_usd"`
	AllInNetOfRecoverableUSD *float64                     `json:"all_in_net_of_recoverable_usd"`
	PriceFidelity            FieldFidelity                `json:"price_fidelity"`
	Counterfactual           bool                         `json:"counterfactual,omitempty"`
	CounterfactualReason     string                       `json:"counterfactual_reason,omitempty"`
	PriceGaps                []PriceGap                   `json:"price_gaps,omitempty"`
}

// Validate checks all structural invariants on a ScheduleCard (§4.1, §4.5, §15).
func (c ScheduleCard) Validate() error {
	if strings.TrimSpace(c.CardID) == "" {
		return fmt.Errorf("schedule_card: card_id is required")
	}
	if strings.TrimSpace(c.ModelKey) == "" {
		return fmt.Errorf("schedule_card: model_key is required")
	}
	if c.Currency != CurrencyUSD {
		return fmt.Errorf("schedule_card: currency must be %q, got %q", CurrencyUSD, c.Currency)
	}
	if c.Unit != UnitUSDPer1MTokens {
		return fmt.Errorf("schedule_card: unit must be %q, got %q", UnitUSDPer1MTokens, c.Unit)
	}
	if len(c.Rows) == 0 {
		return fmt.Errorf("schedule_card: at least one row is required")
	}
	for i, row := range c.Rows {
		if err := row.validate(i); err != nil {
			return err
		}
	}
	return nil
}

func (r ScheduleRow) validate(idx int) error {
	if r.EffectiveFrom.IsZero() {
		return fmt.Errorf("schedule_row[%d]: effective_from is required", idx)
	}
	if r.EffectiveTo != nil && !r.EffectiveTo.After(r.EffectiveFrom) {
		return fmt.Errorf("schedule_row[%d]: effective_to must be after effective_from", idx)
	}
	if strings.TrimSpace(r.SourceURL) == "" {
		return fmt.Errorf("schedule_row[%d]: source_url is required", idx)
	}
	if r.SourceCheckedAt.IsZero() {
		return fmt.Errorf("schedule_row[%d]: source_checked_at is required", idx)
	}
	for name, f := range map[string]FieldRate{
		"input":       r.Fields.Input,
		"output":      r.Fields.Output,
		"cache_read":  r.Fields.CacheRead,
		"cache_write": r.Fields.CacheWrite,
	} {
		if f.Billed == nil {
			return fmt.Errorf("schedule_row[%d]: field %s must explicitly set billed", idx, name)
		}
		if math.IsNaN(f.Rate) || math.IsInf(f.Rate, 0) || f.Rate < 0 {
			return fmt.Errorf("schedule_row[%d]: field %s rate must be finite and >= 0", idx, name)
		}
	}
	if r.Fields.Reasoning.Billed == nil || *r.Fields.Reasoning.Billed {
		return fmt.Errorf("schedule_row[%d]: reasoning.billed must be explicitly false", idx)
	}
	if strings.TrimSpace(r.Fields.Reasoning.Reason) != "subset_of_output" {
		return fmt.Errorf("schedule_row[%d]: reasoning.reason must be \"subset_of_output\"", idx)
	}
	if r.Peak != nil {
		if err := r.Peak.validate(idx); err != nil {
			return err
		}
	}
	for j, fee := range r.Fees {
		if err := fee.validate(idx, j); err != nil {
			return err
		}
	}
	return nil
}

func (p PeakSchedule) validate(rowIdx int) error {
	if p.Calendar == nil || strings.TrimSpace(p.Calendar.Name) == "" {
		return fmt.Errorf("schedule_row[%d]: peak row requires a named holiday/adjusted-working-day calendar", rowIdx)
	}
	for _, d := range p.Calendar.PublicHolidays {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return fmt.Errorf("schedule_row[%d]: invalid public_holiday %q: %w", rowIdx, d, err)
		}
	}
	for _, d := range p.Calendar.AdjustedWorkingDays {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return fmt.Errorf("schedule_row[%d]: invalid adjusted_working_day %q: %w", rowIdx, d, err)
		}
	}
	if math.IsNaN(p.Multiplier) || math.IsInf(p.Multiplier, 0) || p.Multiplier <= 0 {
		return fmt.Errorf("schedule_row[%d]: peak multiplier must be finite and > 0", rowIdx)
	}
	if len(p.Windows) == 0 {
		return fmt.Errorf("schedule_row[%d]: peak schedule requires at least one window", rowIdx)
	}
	for j, w := range p.Windows {
		if strings.TrimSpace(w.Timezone) == "" {
			return fmt.Errorf("schedule_row[%d].peak.windows[%d]: timezone is required", rowIdx, j)
		}
		if _, err := time.LoadLocation(w.Timezone); err != nil {
			return fmt.Errorf("schedule_row[%d].peak.windows[%d]: invalid timezone %q: %w", rowIdx, j, w.Timezone, err)
		}
		s, err := parseClockSeconds(w.Start)
		if err != nil {
			return fmt.Errorf("schedule_row[%d].peak.windows[%d]: invalid start %q: %w", rowIdx, j, w.Start, err)
		}
		e, err := parseClockSeconds(w.End)
		if err != nil {
			return fmt.Errorf("schedule_row[%d].peak.windows[%d]: invalid end %q: %w", rowIdx, j, w.End, err)
		}
		if e <= s {
			return fmt.Errorf("schedule_row[%d].peak.windows[%d]: end %q must be after start %q", rowIdx, j, w.End, w.Start)
		}
	}
	return nil
}

func (f FeeComponent) validate(rowIdx, feeIdx int) error {
	if strings.TrimSpace(f.Kind) == "" {
		return fmt.Errorf("schedule_row[%d].fees[%d]: kind is required", rowIdx, feeIdx)
	}
	if strings.TrimSpace(f.Basis) == "" {
		return fmt.Errorf("schedule_row[%d].fees[%d]: basis is required", rowIdx, feeIdx)
	}
	switch f.Unit {
	case "fraction", "percent", "USD":
	default:
		return fmt.Errorf("schedule_row[%d].fees[%d]: unsupported unit %q", rowIdx, feeIdx, f.Unit)
	}
	if math.IsNaN(f.Value) || math.IsInf(f.Value, 0) || f.Value < 0 {
		return fmt.Errorf("schedule_row[%d].fees[%d]: value must be finite and >= 0", rowIdx, feeIdx)
	}
	if math.IsNaN(f.Floor) || math.IsInf(f.Floor, 0) || f.Floor < 0 {
		return fmt.Errorf("schedule_row[%d].fees[%d]: floor must be finite and >= 0", rowIdx, feeIdx)
	}
	return nil
}

func parseClockSeconds(hhmm string) (int, error) {
	if hhmm == "24:00" {
		return 24 * 3600, nil
	}
	parts := strings.Split(hhmm, ":")
	if len(parts) != 2 {
		return 0, fmt.Errorf("expected HH:MM")
	}
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, fmt.Errorf("invalid hour")
	}
	m, err := strconv.Atoi(parts[1])
	if err != nil || m < 0 || m > 59 {
		return 0, fmt.Errorf("invalid minute")
	}
	return h*3600 + m*60, nil
}

func (c HolidayCalendar) isSuppressed(dateYYYYMMDD string) bool {
	for _, d := range c.PublicHolidays {
		if d == dateYYYYMMDD {
			return true
		}
	}
	for _, d := range c.AdjustedWorkingDays {
		if d == dateYYYYMMDD {
			return true
		}
	}
	return false
}

// IsPeakAt reports whether instant t falls inside any peak window after
// timezone conversion and holiday/adjusted-working-day suppression.
func (p PeakSchedule) IsPeakAt(t time.Time) bool {
	return p.isPeakAt(t, nil)
}

func (p PeakSchedule) isPeakAt(t time.Time, preloadedLocs map[string]*time.Location) bool {
	if t.IsZero() {
		return false
	}
	for _, w := range p.Windows {
		var loc *time.Location
		if preloadedLocs != nil {
			var ok bool
			loc, ok = preloadedLocs[w.Timezone]
			if !ok {
				var err error
				loc, err = time.LoadLocation(w.Timezone)
				if err != nil {
					loc = nil
				}
				preloadedLocs[w.Timezone] = loc
			}
			if loc == nil {
				continue
			}
		} else {
			var err error
			loc, err = time.LoadLocation(w.Timezone)
			if err != nil {
				continue
			}
		}
		lt := t.In(loc)
		if p.Calendar != nil && p.Calendar.isSuppressed(lt.Format("2006-01-02")) {
			continue
		}
		if len(w.Days) > 0 {
			dayMatch := false
			wd := lt.Weekday()
			for _, d := range w.Days {
				if d == wd {
					dayMatch = true
					break
				}
			}
			if !dayMatch {
				continue
			}
		}
		s, err1 := parseClockSeconds(w.Start)
		e, err2 := parseClockSeconds(w.End)
		if err1 != nil || err2 != nil {
			continue
		}
		sec := lt.Hour()*3600 + lt.Minute()*60 + lt.Second()
		if sec >= s && sec < e {
			return true
		}
	}
	return false
}

func normalizeScheduleModelKey(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	if idx := strings.LastIndex(s, "["); idx > 0 && strings.HasSuffix(s, "]") {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return s
}

func matchModelToCard(ev WorkloadEvent, card ScheduleCard) (matched bool, matchKind string, unmatchedKey string) {
	candidate := strings.TrimSpace(ev.ModelServed)
	fromRequested := false
	if candidate == "" {
		candidate = strings.TrimSpace(ev.ModelRequested)
		fromRequested = true
	}
	if candidate == "" {
		return false, "none", ""
	}
	if candidate == card.ModelKey {
		if fromRequested {
			return true, "requested_fallback", ""
		}
		return true, "exact", ""
	}
	normCand := normalizeScheduleModelKey(candidate)
	if normCand == normalizeScheduleModelKey(card.ModelKey) {
		if fromRequested {
			return true, "requested_fallback", ""
		}
		return true, "normalized", ""
	}
	for _, alias := range card.Aliases {
		if candidate == alias || normCand == normalizeScheduleModelKey(alias) {
			if fromRequested {
				return true, "requested_fallback", ""
			}
			return true, "normalized", ""
		}
	}
	return false, "none", candidate
}

func (c ScheduleCard) rowForTimestamp(t time.Time) (int, *ScheduleRow) {
	for i := range c.Rows {
		r := &c.Rows[i]
		if !t.Before(r.EffectiveFrom) && (r.EffectiveTo == nil || t.Before(*r.EffectiveTo)) {
			return i, r
		}
	}
	return -1, nil
}

// PriceWorkload is a pure, clock-free function that prices a workload against
// a validated ScheduleCard (§3, §4, §15).
func PriceWorkload(events []WorkloadEvent, card ScheduleCard) (PricedWorkload, error) {
	if err := card.Validate(); err != nil {
		return PricedWorkload{}, err
	}

	out := PricedWorkload{
		CardID:        card.CardID,
		CardVersion:   card.Version,
		Events:        make([]PricedEvent, 0, len(events)),
		Components:    make(map[string]ComponentCoverage, 4),
		PriceFidelity: FidelityObserved,
	}

	compCounts := map[string]*ComponentCoverage{
		"input":       {},
		"output":      {},
		"cache_read":  {},
		"cache_write": {},
	}

	if len(events) == 0 {
		out.NullReason = ReasonEmpty
		out.PriceFidelity = FidelityUnavailable
		for k, cc := range compCounts {
			out.Components[k] = *cc
		}
		return out, nil
	}

	type segKey struct {
		rowIdx int
		isPeak bool
	}
	segIndex := map[segKey]int{}
	gapCounts := map[string]*PriceGap{}
	seenFees := map[string]FeeComponent{}
	feeSubtotal := map[string]float64{}
	feeOrder := make([]string, 0)

	var sumKnown float64
	var firstNullReason string

	peakLocs := make(map[string]*time.Location)
	for _, row := range card.Rows {
		if row.Peak == nil {
			continue
		}
		for _, w := range row.Peak.Windows {
			if _, ok := peakLocs[w.Timezone]; !ok {
				loc, err := time.LoadLocation(w.Timezone)
				if err != nil {
					loc = nil
				}
				peakLocs[w.Timezone] = loc
			}
		}
	}

	for _, ev := range events {
		pe := PricedEvent{
			EventID:       ev.EventID,
			PriceFidelity: FidelityObserved,
		}

		if ev.Timestamp.IsZero() {
			pe.NullReason = ReasonEventTimestampMissing
			pe.PriceFidelity = FidelityUnavailable
			out.CountUnavailable++
			if firstNullReason == "" {
				firstNullReason = pe.NullReason
			}
			out.Events = append(out.Events, pe)
			continue
		}

		matched, matchKind, unmatchedKey := matchModelToCard(ev, card)
		pe.ModelMatch = matchKind
		if !matched {
			pe.NullReason = ReasonNoCard
			pe.PriceFidelity = FidelityUnavailable
			out.CountUnavailable++
			if firstNullReason == "" {
				firstNullReason = pe.NullReason
			}
			if unmatchedKey != "" {
				gKey := unmatchedKey + "\x00" + card.CardID
				if g, ok := gapCounts[gKey]; ok {
					g.Count++
				} else {
					gapCounts[gKey] = &PriceGap{
						ModelKey: unmatchedKey,
						CardID:   card.CardID,
						Count:    1,
					}
				}
			}
			out.Events = append(out.Events, pe)
			continue
		}
		if matchKind == "requested_fallback" {
			pe.PriceFidelity = FidelityEstimated
		}

		// Endpoint pinning & mismatch downgrade (§4.4).
		if card.Endpoint != "" {
			switch {
			case ev.ServedEndpoint != "" && !strings.EqualFold(ev.ServedEndpoint, card.Endpoint):
				pe.EndpointStatus = EndpointStatusMismatch
				pe.PriceFidelity = FidelityEstimated
				pe.Counterfactual = true
				pe.CounterfactualReason = "served_endpoint_mismatch"
			case ev.ServedEndpoint == "" || (ev.EndpointPinned != nil && !*ev.EndpointPinned):
				pe.EndpointStatus = EndpointStatusUnpinnedCounterfactual
				pe.PriceFidelity = FidelityEstimated
				pe.Counterfactual = true
				pe.CounterfactualReason = "unpinned_counterfactual"
			default:
				pe.EndpointStatus = EndpointStatusPinnedConfirmed
			}
		}

		rowIdx, row := card.rowForTimestamp(ev.Timestamp)
		if row == nil {
			pe.NullReason = ReasonNoRateForTimestamp
			pe.PriceFidelity = FidelityUnavailable
			out.CountUnavailable++
			if firstNullReason == "" {
				firstNullReason = pe.NullReason
			}
			out.Events = append(out.Events, pe)
			continue
		}

		rowID := row.RowID
		if rowID == "" {
			rowID = fmt.Sprintf("row-%d", rowIdx)
		}
		pe.RowID = rowID

		mult := 1.0
		isPeak := false
		if row.Peak != nil && row.Peak.isPeakAt(ev.Timestamp, peakLocs) {
			mult = row.Peak.Multiplier
			isPeak = true
		}
		pe.Multiplier = mult
		pe.IsPeak = isPeak

		fieldSpecs := []struct {
			name string
			rate FieldRate
			val  TokenFieldValue
		}{
			{"input", row.Fields.Input, ev.Input},
			{"output", row.Fields.Output, ev.Output},
			{"cache_read", row.Fields.CacheRead, ev.CacheRead},
			{"cache_write", row.Fields.CacheWrite, ev.CacheWrite},
		}

		var evCost float64
		var unavailField string
		pricedFields := make(map[string]float64, 4)

		for _, fs := range fieldSpecs {
			cc := compCounts[fs.name]
			if !*fs.rate.Billed {
				cc.UnbilledCount++
				pricedFields[fs.name] = 0
				continue
			}
			if fs.val.Fidelity != FidelityObserved && fs.val.Fidelity != FidelityEstimated {
				cc.UnavailableCount++
				if unavailField == "" {
					unavailField = fs.name
				}
				continue
			}
			cc.KnownCount++
			if fs.val.Fidelity == FidelityEstimated {
				pe.PriceFidelity = FidelityEstimated
			}
			fc := float64(fs.val.Value) * (fs.rate.Rate * mult) / 1_000_000.0
			pricedFields[fs.name] = fc
			evCost += fc
		}

		if unavailField != "" {
			pe.NullReason = ReasonFieldUnavailable
			pe.NullField = unavailField
			pe.PriceFidelity = FidelityUnavailable
			out.CountUnavailable++
			if firstNullReason == "" {
				firstNullReason = pe.NullReason
			}
			out.Events = append(out.Events, pe)
			continue
		}

		pe.CostUSD = f64(evCost)
		pe.PricedFields = pricedFields
		out.CountKnown++
		sumKnown += evCost
		if pe.PriceFidelity == FidelityEstimated {
			out.PriceFidelity = FidelityEstimated
		}
		if pe.Counterfactual {
			out.Counterfactual = true
			if out.CounterfactualReason == "" {
				out.CounterfactualReason = pe.CounterfactualReason
			}
		}

		sk := segKey{rowIdx: rowIdx, isPeak: isPeak}
		if idx, ok := segIndex[sk]; ok {
			out.RateSegments[idx].Events++
		} else {
			segID := fmt.Sprintf("%s:%s", rowID, map[bool]string{true: "peak", false: "off_peak"}[isPeak])
			if row.Peak == nil {
				segID = fmt.Sprintf("%s:flat", rowID)
			}
			segIndex[sk] = len(out.RateSegments)
			out.RateSegments = append(out.RateSegments, RateSegment{
				SegmentID:     segID,
				RowID:         rowID,
				EffectiveFrom: row.EffectiveFrom,
				EffectiveTo:   row.EffectiveTo,
				Multiplier:    mult,
				IsPeak:        isPeak,
				Events:        1,
			})
		}

		seenInRow := make(map[string]bool, len(row.Fees))
		for _, fee := range row.Fees {
			fk := fmt.Sprintf("%s|%s|%g|%s|%g|%t", fee.Kind, fee.Basis, fee.Value, fee.Unit, fee.Floor, fee.Recoverable)
			if _, ok := seenFees[fk]; !ok {
				seenFees[fk] = fee
				feeOrder = append(feeOrder, fk)
			}
			if !seenInRow[fk] {
				seenInRow[fk] = true
				feeSubtotal[fk] += evCost
			}
		}

		out.Events = append(out.Events, pe)
	}

	for k, cc := range compCounts {
		denom := cc.KnownCount + cc.UnavailableCount
		if denom > 0 {
			cov := float64(cc.KnownCount) / float64(denom)
			cc.Coverage = &cov
		}
		out.Components[k] = *cc
	}

	if len(gapCounts) > 0 {
		out.PriceGaps = make([]PriceGap, 0, len(gapCounts))
		for _, g := range gapCounts {
			out.PriceGaps = append(out.PriceGaps, *g)
		}
		sort.Slice(out.PriceGaps, func(i, j int) bool {
			if out.PriceGaps[i].ModelKey != out.PriceGaps[j].ModelKey {
				return out.PriceGaps[i].ModelKey < out.PriceGaps[j].ModelKey
			}
			return out.PriceGaps[i].CardID < out.PriceGaps[j].CardID
		})
	}

	totalEvents := out.CountKnown + out.CountUnavailable
	if totalEvents > 0 {
		cov := float64(out.CountKnown) / float64(totalEvents)
		out.Coverage = &cov
	}

	if out.CountKnown == 0 {
		out.NullReason = firstNullReason
		out.PriceFidelity = FidelityUnavailable
		return out, nil
	}

	out.SumKnownUSD = f64(sumKnown)

	if len(feeOrder) > 0 {
		var totalFees, recFees, nonRecFees float64
		out.Fees = make([]AppliedFee, 0, len(feeOrder))
		for _, fk := range feeOrder {
			fee := seenFees[fk]
			basisSum := feeSubtotal[fk]
			var raw float64
			switch fee.Unit {
			case "fraction":
				raw = basisSum * fee.Value
			case "percent":
				raw = basisSum * (fee.Value / 100.0)
			case "USD":
				raw = fee.Value
			}
			applied := raw
			floorHit := false
			if basisSum > 0 && fee.Floor > 0 && applied < fee.Floor {
				applied = fee.Floor
				floorHit = true
			}
			out.Fees = append(out.Fees, AppliedFee{
				ComponentID: fee.ComponentID,
				Kind:        fee.Kind,
				Basis:       fee.Basis,
				Value:       fee.Value,
				Unit:        fee.Unit,
				Floor:       fee.Floor,
				FloorHit:    floorHit,
				Recoverable: fee.Recoverable,
				AmountUSD:   applied,
			})
			totalFees += applied
			if fee.Recoverable {
				recFees += applied
			} else {
				nonRecFees += applied
			}
		}
		out.TotalFeesUSD = f64(totalFees)
		out.RecoverableFeesUSD = f64(recFees)
		out.NonRecoverableFeesUSD = f64(nonRecFees)
		out.AllInGrossUSD = f64(sumKnown + totalFees)
		out.AllInNetOfRecoverableUSD = f64(sumKnown + nonRecFees)
	} else {
		out.AllInGrossUSD = f64(sumKnown)
		out.AllInNetOfRecoverableUSD = f64(sumKnown)
	}

	return out, nil
}
