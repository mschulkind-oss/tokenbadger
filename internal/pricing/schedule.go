package pricing

import (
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
