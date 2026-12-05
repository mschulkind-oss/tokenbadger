package quota

import (
	"fmt"
	"sort"
	"time"
)

// Per-window steps derived from a deduped telemetry window series.
//
// Scalar edges conflate every window of a plan into one percent stream, so a
// headline that moves windows (Session resets into Weekly, a Gemini pool flip)
// reads as spend. A WindowStep moves within one window instance only: from/to
// come from consecutive points of one PlanWindowSeries, so a Weekly roll can
// never pollute the Session steps. Steps carry no token totals (telemetry
// rows have none); the regression entry points below convert steps to
// edge-shaped records so the same analysis runs on both shapes comparably.
type WindowStep struct {
	Plan          string
	Label         string
	WindowMinutes int
	FromPercent   float64
	ToPercent     float64
	DeltaPercent  float64
	StartTime     time.Time
	EndTime       time.Time
	DurationSecs  float64
	// ResetsAt is the window instance the endpoint was measured against,
	// when the rows reported one.
	ResetsAt *time.Time
	// IsReset marks a step across a window-instance change (the endpoint
	// resets_at values are both known and differ): the window re-based, so
	// the delta is a redefinition, never burn.
	IsReset bool
}

// WindowStepsFromPoints derives steps from one deduped window series: every
// consecutive point pair whose used_percent changes yields one step carrying
// the interval and the endpoint instance. Unparseable timestamps are skipped
// pairwise (the step needs its interval); equal consecutive values yield no
// step. Pure function over the points the caller selected.
func WindowStepsFromPoints(plan, label string, minutes int, points []WindowPoint) []WindowStep {
	var out []WindowStep
	for i := 1; i < len(points); i++ {
		prev, curr := points[i-1], points[i]
		if curr.UsedPercent == prev.UsedPercent {
			continue
		}
		start, errPrev := time.Parse(time.RFC3339, prev.Timestamp)
		end, errCurr := time.Parse(time.RFC3339, curr.Timestamp)
		if errPrev != nil || errCurr != nil {
			continue
		}
		out = append(out, WindowStep{
			Plan:          plan,
			Label:         label,
			WindowMinutes: minutes,
			FromPercent:   prev.UsedPercent,
			ToPercent:     curr.UsedPercent,
			DeltaPercent:  curr.UsedPercent - prev.UsedPercent,
			StartTime:     start,
			EndTime:       end,
			DurationSecs:  end.Sub(start).Seconds(),
			ResetsAt:      curr.ResetsAt,
			IsReset:       windowInstanceRebased(prev.ResetsAt, curr.ResetsAt, end.Sub(start)),
		})
	}
	return out
}

// SelectWindowSeries returns the series for one (label, minutes) window out
// of a plan's full set. The label matches either the stored series label
// (the source label when rows reported one) or the source label the display
// name derives from, so "Session quota" selects a series labeled exactly
// that. Instance series (one resets_at each) for the same pool all match;
// pass the result through WindowStepsFromPoints per series.
func SelectWindowSeries(all []PlanWindowSeries, label string, minutes int) []PlanWindowSeries {
	var out []PlanWindowSeries
	for _, s := range all {
		if s.WindowMinutes != minutes {
			continue
		}
		if s.Label == label || s.Label == WindowLabelFor(minutes, label) {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := out[i].ResetsAt, out[j].ResetsAt
		if ri == nil || rj == nil {
			return ri != nil
		}
		return ri.Before(*rj)
	})
	return out
}

// CheckWindowSeriesContinuity audits one window's derived steps against that
// window's own series, reusing CheckEdgesContinuity's five-rule ordering:
//
//  1. window switches cannot occur inside one window's steps (a step never
//     re-measures against a different window), so the switch rule is
//     vacuous by construction rather than a finding that could clear a jump;
//  2. telemetry-derived steps carry no gap_recovery marker, so a stale-span
//     jump cannot be excused by one: it fails loudly under rule 4 instead;
//  3. a resets_at re-base (IsReset) reads OK/info: the window closed and
//     reopened, so the delta is a redefinition, not burn;
//  4. an upward jump over ContinuityJumpThreshold spanning more than
//     ContinuityStaleSpan is a FAILURE (a silent recovery misreading as
//     burn), even when the instance also re-based without a recorded marker
//     ... except telemetry re-bases ARE the recorded fact here (both
//     endpoints carry their resets_at), so IsReset outranks the stale span
//     the way a recorded marker would on edges;
//  5. remaining upward jumps over the threshold are warnings carrying the
//     window's data-derived quantum.
//
// Resets and sub-threshold steps stay silent. Findings arrive oldest-first.
func CheckWindowSeriesContinuity(plan, label string, minutes int, steps []WindowStep) []ContinuityFinding {
	var observed []float64
	for _, s := range steps {
		observed = append(observed, s.FromPercent, s.ToPercent)
	}
	quantum := EstimatePercentQuantum(observed)

	var out []ContinuityFinding
	for _, s := range steps {
		if s.IsReset || s.DeltaPercent <= ContinuityJumpThreshold {
			continue
		}
		id := fmt.Sprintf("window/%s/%s/%d/%d", NormalizePlanID(plan), label, minutes, s.EndTime.Unix())
		staleSpan := s.DurationSecs > ContinuityStaleSpan.Seconds()
		window := label
		if staleSpan {
			out = append(out, ContinuityFinding{
				Plan:         NormalizePlanID(plan),
				Window:       window,
				EdgeID:       id,
				Class:        ContinuityFailure,
				DeltaPercent: s.DeltaPercent,
				DurationSecs: s.DurationSecs,
				Quantum:      quantum,
				Detail:       fmt.Sprintf("UNMARKED +%.0f%% spanning %.1fh (>5m) within %q: silent gap recovery misreading as burn", s.DeltaPercent, s.DurationSecs/3600, window),
			})
			continue
		}
		out = append(out, ContinuityFinding{
			Plan:         NormalizePlanID(plan),
			Window:       label,
			EdgeID:       id,
			Class:        ContinuityWarning,
			DeltaPercent: s.DeltaPercent,
			DurationSecs: s.DurationSecs,
			Quantum:      quantum,
			Detail:       fmt.Sprintf("unmarked short-span +%.0f%% over %.0fs at quantum %.1f within %q: in-window burn reported at integer precision", s.DeltaPercent, s.DurationSecs, quantum, label),
		})
	}
	return out
}

// WindowStepsToEdges converts derived per-window steps to edge-shaped records
// so RunRegressionAnalysis and CorrelateEmpirical run on them unchanged. A
// reset step becomes WindowRoll (a re-base, excluded from consumption exactly
// like a scalar roll); every step carries its window identity so the analysis
// stays attributable. Steps have no token totals (telemetry rows carry none),
// so token-solved burn rates fall back to priors while counts, deltas, and
// durations stay directly comparable across windows.
func WindowStepsToEdges(plan, label string, minutes int, steps []WindowStep) []*EdgeRecord {
	out := make([]*EdgeRecord, 0, len(steps))
	for _, s := range steps {
		out = append(out, &EdgeRecord{
			Plan:                NormalizePlanID(plan),
			EdgeID:              fmt.Sprintf("window/%s/%s/%d/%d", NormalizePlanID(plan), label, minutes, s.EndTime.Unix()),
			FromPercent:         s.FromPercent,
			ToPercent:           s.ToPercent,
			DeltaPercent:        s.DeltaPercent,
			StartTime:           s.StartTime,
			EndTime:             s.EndTime,
			DurationSecs:        s.DurationSecs,
			WindowMinutes:       minutes,
			ResetsAt:            s.ResetsAt,
			WindowRoll:          s.IsReset,
			HeadlineWindowLabel: label,
			Source:              "window_series",
		})
	}
	return out
}

// RunRegressionAnalysisOnWindow runs the standard regression on one window's
// derived steps (selected by plan, label, minutes), so the same analysis runs
// on Session-300 steps versus Weekly-10080 steps over the same interval and
// the results compare directly. The edge-based RunRegressionAnalysis is
// unchanged for current callers.
func RunRegressionAnalysisOnWindow(plan, label string, minutes int, steps []WindowStep) *PlanRegressionReport {
	return RunRegressionAnalysis(WindowStepsToEdges(plan, label, minutes, steps), plan)
}

// CorrelateEmpiricalOnWindow runs the standard empirical correlation on one
// window's derived steps. The edge-based CorrelateEmpirical is unchanged for
// current callers.
func CorrelateEmpiricalOnWindow(plan, label string, minutes int, steps []WindowStep) *EmpiricalReport {
	return CorrelateEmpirical(WindowStepsToEdges(plan, label, minutes, steps), plan)
}
