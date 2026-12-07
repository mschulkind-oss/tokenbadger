package quota

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Permanent continuity audit over the append-only edge log. The watcher
// records every percent transition faithfully (isEdgeTransition fires per
// poll), but two honest data properties need every consumer to read edges
// with care:
//
//   - integer-percent quantization: ai-usagebar reports whole percents
//     only (61k+ live telemetry rows, zero fractional values), so a
//     single-poll 3-9% step on a fast-burning plan is coarse by
//     construction, not a detector bug. Quantization does not explain a
//     40-100% step: those come from a base reading that was a probe-failure
//     sentinel rendered as 0% (see the warning text below);
//   - silent recovery edges: the first poll after an outage compared
//     against a hours-old prev wrote a normal edge claiming ~30s duration.
//     New edges carry GapRecovery for that case; historical rows predate
//     the marker and must fail loudly rather than read as burn.
const (
	// ContinuityJumpThreshold is the upward-jump size worth auditing:
	// at integer quantum, steps up to 2% are routine poll noise.
	ContinuityJumpThreshold = 2.0
	// ContinuityStaleSpan is the edge span beyond which an UNMARKED
	// upward jump cannot be a single poll and must be a silent recovery.
	ContinuityStaleSpan = 5 * time.Minute

	// DefaultResetConfirmPolls is the minimum number of polls observing a
	// post-reset state (initial candidate + at least 1 confirming poll) before
	// committing a permanent reset edge.
	DefaultResetConfirmPolls = 2
	// DefaultResetConfirmWindow is the minimum elapsed duration a candidate
	// reset must persist before committing a permanent reset edge, protecting
	// against upstream phantom resets that unreset within a few minutes (S14).
	DefaultResetConfirmWindow = 4 * time.Minute
	// ResetHysteresisDriftPercent is the tolerance in percentage points for
	// recognizing a rollback to the pre-reset quota level (accounting for minor
	// burn during the transient blip).
	ResetHysteresisDriftPercent = 3.0

	// SentinelKindUnreset names a continuity sentinel event recorded when a
	// candidate reset (transient 0% or early resets_at flip) reverted back to
	// the pre-reset state inside the confirmation hysteresis window.
	SentinelKindUnreset = "unreset"

	// ContinuitySentinelsFilename is the append-only JSONL log of continuity
	// rollback/oscillation sentinel events in the durable directory.
	ContinuitySentinelsFilename = "quota_sentinels.jsonl"
)

// ContinuityClass is the audit verdict for one upward edge jump.
type ContinuityClass int

const (
	// ContinuityOK is a gap_recovery-marked jump: auditable, not burn.
	ContinuityOK ContinuityClass = iota
	// ContinuityWarning is an unmarked short-span jump within the plan
	// quantum/fast-burn range: coarse but plausibly genuine.
	ContinuityWarning
	// ContinuityFailure is an unmarked jump spanning a stale window:
	// a silent recovery misreading as burn.
	ContinuityFailure
)

func (c ContinuityClass) String() string {
	switch c {
	case ContinuityOK:
		return "OK"
	case ContinuityWarning:
		return "WARNING"
	case ContinuityFailure:
		return "FAILURE"
	default:
		return "UNKNOWN"
	}
}

// ContinuityFinding is the audit verdict for one upward edge jump >2%.
type ContinuityFinding struct {
	Plan string
	// Window names the (label, minutes) window the verdict belongs to for
	// per-window audits; empty for scalar edge audits, which predate the
	// per-window series and judge the conflated headline stream.
	Window       string
	EdgeID       string
	Class        ContinuityClass
	DeltaPercent float64
	DurationSecs float64
	Quantum      float64
	Detail       string
}

// EstimatePercentQuantum derives a plan's reporting quantum from observed
// percent values: 1.0 when every observation is integer-valued (the live
// ai-usagebar case), else the finest decimal resolution present (tenths,
// else hundredths). No fractional precision is invented: the quantum only
// ever coarsens to what the data evidences. Empty input defaults to 1.0,
// the coarsest honest assumption.
func EstimatePercentQuantum(values []float64) float64 {
	if len(values) == 0 {
		return 1.0
	}
	const eps = 1e-6
	integral := true
	tenths := true
	for _, v := range values {
		if math.Abs(v-math.Round(v)) > eps {
			integral = false
		}
		if math.Abs(v*10-math.Round(v*10)) > eps {
			tenths = false
		}
	}
	switch {
	case integral:
		return 1.0
	case tenths:
		return 0.1
	default:
		return 0.01
	}
}

// CheckEdgesContinuity replays edges per plan in time order and classifies
// every non-reset upward jump over ContinuityJumpThreshold. The order is the
// contract, because a later check must never un-report an earlier one:
//
//  1. window_switch-marked jumps (the headline window identity changed) are
//     OK/info: the percent was re-measured against a different window, not
//     burned;
//  2. gap_recovery-marked jumps are OK/info regardless of size;
//  3. a resets_at re-base (window_roll) beyond sliding-window drift reads
//     OK/info: the re-derivation is the rule the producer itself applies, so
//     second-scale drift is not mistaken for a re-base and a real re-base the
//     marker predates still reads as one. Re-derivation outranks the recorded
//     marker because it is the same predicate with the same tolerance the
//     producer runs, and the marker's provenance is not uniform: rows written
//     before ff5d066 carry a marker set by ANY resets_at change, so a marker
//     whose pair merely slides is drift, not a re-base. The recorded marker
//     decides only where re-derivation cannot run at all (no resets_at to
//     compare). The inference never relaxes rule 4's stale-span failure;
//  4. an UNMARKED jump spanning more than ContinuityStaleSpan is a FAILURE
//     (silent recoveries misreading as burn, incl. historical rows that
//     predate the marker) even when resets_at also re-based: a source that
//     starts reporting resets_at cannot launder an unmarked >5m jump into OK;
//  5. remaining unmarked short-span jumps are warnings carrying the
//     plan's data-derived quantum. This audit sees only edge records, so it
//     cannot tell a real burn reported at integer resolution from a base
//     reading that was a no-reading sentinel rendered as 0%; the warning
//     names both readings and points at the base snapshot.
//
// Resets and sub-threshold steps stay silent. Findings arrive oldest-first.
func CheckEdgesContinuity(edges []*EdgeRecord) []ContinuityFinding {
	byPlan := map[string][]*EdgeRecord{}
	for _, e := range edges {
		if e == nil {
			continue
		}
		// A window-series edge measures a different window of the same plan,
		// so it is not a step in the headline series this audit walks.
		if e.WindowSeries {
			continue
		}
		// Canonicalize so a split plan identity (muse-code/metamuse-coder) is
		// audited as one continuous series, not two that hide a boundary jump.
		byPlan[NormalizePlanID(e.Plan)] = append(byPlan[NormalizePlanID(e.Plan)], e)
	}

	planIDs := make([]string, 0, len(byPlan))
	for id := range byPlan {
		planIDs = append(planIDs, id)
	}
	sort.Strings(planIDs)

	var out []ContinuityFinding
	for _, planID := range planIDs {
		group := byPlan[planID]
		sort.SliceStable(group, func(i, j int) bool {
			if !group[i].EndTime.Equal(group[j].EndTime) {
				return group[i].EndTime.Before(group[j].EndTime)
			}
			return group[i].StartTime.Before(group[j].StartTime)
		})

		var observed []float64
		for _, e := range group {
			observed = append(observed, e.FromPercent, e.ToPercent)
		}
		quantum := EstimatePercentQuantum(observed)

		var prevEdge *EdgeRecord
		for _, e := range group {
			// rollMarked is the record-time marker the row itself carries; roll is
			// the read-time re-derivation from this edge's same-plan neighbor. The
			// re-derivation decides whenever the pair carries resets_at, because it
			// is the producer's own predicate: a real re-base the marker predates
			// still reads as one, and a marker whose resets_at pair merely slides is
			// drift, not a re-base. The live log settles the second case - all 22
			// recorded markers predate ff5d066's tolerance, and the antigravity
			// 0->12 row (2026-10-17T04:17:51.317999Z) is a legacy false positive: a
			// 19s resets_at slide across a 30.3s poll while the 7-day window rose
			// 0->6->11->15%. The marker decides only where nothing can re-derive it
			// (no resets_at). The re-derivation is an inference, not a recorded
			// fact: it may relax a short-span warning to OK, but it must never clear
			// a stale-span failure (see the roll branch below), because a source
			// that starts reporting resets_at could otherwise launder an unmarked
			// >5m jump back into OK.
			rollMarked := e.WindowRoll
			roll := windowRestartBetween(prevEdge, e)
			prevEdge = e

			if e.IsReset || e.DeltaPercent <= ContinuityJumpThreshold {
				continue
			}
			id := edgeRecordID(e)
			staleSpan := e.DurationSecs > ContinuityStaleSpan.Seconds()
			if e.WindowSwitch {
				out = append(out, ContinuityFinding{
					Plan:         planID,
					EdgeID:       id,
					Class:        ContinuityOK,
					DeltaPercent: e.DeltaPercent,
					DurationSecs: e.DurationSecs,
					Quantum:      quantum,
					Detail:       fmt.Sprintf("window_switch-marked +%.0f%%: headline re-measured against a different window, not burn", e.DeltaPercent),
				})
				continue
			}
			if e.GapRecovery {
				out = append(out, ContinuityFinding{
					Plan:         planID,
					EdgeID:       id,
					Class:        ContinuityOK,
					DeltaPercent: e.DeltaPercent,
					DurationSecs: e.DurationSecs,
					Quantum:      quantum,
					Detail:       fmt.Sprintf("gap_recovery-marked +%.0f%% over %.1fh (not single-poll burn)", e.DeltaPercent, e.DurationSecs/3600),
				})
				continue
			}
			if roll {
				// A stale span with no recorded roll marker is a silent gap
				// recovery by the audit's own definition, and a read-time re-base
				// inference must not talk the audit out of it. Report the failure
				// and name the inferred re-base alongside it instead of choosing
				// the reassuring reading silently.
				if staleSpan && !rollMarked {
					out = append(out, ContinuityFinding{
						Plan:         planID,
						EdgeID:       id,
						Class:        ContinuityFailure,
						DeltaPercent: e.DeltaPercent,
						DurationSecs: e.DurationSecs,
						Quantum:      quantum,
						Detail:       fmt.Sprintf("UNMARKED +%.0f%% spanning %.1fh (>5m): silent gap recovery misreading as burn (resets_at also re-based: read-time window_roll inference, not a recorded marker)", e.DeltaPercent, e.DurationSecs/3600),
					})
					continue
				}
				out = append(out, ContinuityFinding{
					Plan:         planID,
					EdgeID:       id,
					Class:        ContinuityOK,
					DeltaPercent: e.DeltaPercent,
					DurationSecs: e.DurationSecs,
					Quantum:      quantum,
					Detail:       fmt.Sprintf("window_roll-marked +%.0f%%: window re-base, not burn", e.DeltaPercent),
				})
				continue
			}
			if staleSpan {
				out = append(out, ContinuityFinding{
					Plan:         planID,
					EdgeID:       id,
					Class:        ContinuityFailure,
					DeltaPercent: e.DeltaPercent,
					DurationSecs: e.DurationSecs,
					Quantum:      quantum,
					Detail:       fmt.Sprintf("UNMARKED +%.0f%% spanning %.1fh (>5m): silent gap recovery misreading as burn", e.DeltaPercent, e.DurationSecs/3600),
				})
				continue
			}
			out = append(out, ContinuityFinding{
				Plan:         planID,
				EdgeID:       id,
				Class:        ContinuityWarning,
				DeltaPercent: e.DeltaPercent,
				DurationSecs: e.DurationSecs,
				Quantum:      quantum,
				Detail:       fmt.Sprintf("unmarked short-span +%.0f%% over %.0fs at quantum %.1f: a burn reported at integer precision, or a base reading that was a no-reading sentinel rendered as 0%% - the audit sees only edge records and cannot tell which; check the base snapshot", e.DeltaPercent, e.DurationSecs, quantum),
			})
		}
	}
	return out
}

// edgeRecordID is the audit's identity for one edge row: the recorded edge_id,
// or a plan-and-instant key for rows that predate it. Both audits name rows the
// same way so a finding can be matched back to the log.
func edgeRecordID(e *EdgeRecord) string {
	if e.EdgeID != "" {
		return e.EdgeID
	}
	return NormalizePlanID(e.Plan) + "@" + e.EndTime.UTC().Format(time.RFC3339Nano)
}

// ContinuitySentinelEvent records an upstream quota rollback or oscillation
// caught by confirmation hysteresis before a permanent reset edge was committed.
type ContinuitySentinelEvent struct {
	Plan              string     `json:"plan"`
	Window            string     `json:"window,omitempty"`
	Kind              string     `json:"kind"`
	PrePercent        float64    `json:"pre_percent"`
	TransientPercent  float64    `json:"transient_percent"`
	RecoveredPercent  float64    `json:"recovered_percent"`
	PreResetsAt       *time.Time `json:"pre_resets_at,omitempty"`
	TransientResetsAt *time.Time `json:"transient_resets_at,omitempty"`
	RecoveredResetsAt *time.Time `json:"recovered_resets_at,omitempty"`
	FirstSeenAt       time.Time  `json:"first_seen_at"`
	DetectedAt        time.Time  `json:"detected_at"`
	HysteresisSecs    float64    `json:"hysteresis_secs"`
	PollsObserved     int        `json:"polls_observed"`
	Detail            string     `json:"detail"`
}

// isResetRollback reports whether curr retracts a pending candidate reset (cand)
// relative to the pre-reset snapshot (pre), either by restoring the pre-reset
// percent (within ResetHysteresisDriftPercent) or by reverting a candidate
// resets_at re-base back to pre's window.
func isResetRollback(pre, cand, curr *QuotaSnapshot) bool {
	if pre == nil || cand == nil || curr == nil {
		return false
	}
	if pre.UsedPercent > cand.UsedPercent && curr.UsedPercent > cand.UsedPercent {
		if curr.UsedPercent >= pre.UsedPercent-ResetHysteresisDriftPercent {
			return true
		}
	}
	candRebased := resetsAtRebase(pre.ResetsAt, cand.ResetsAt, cand.Timestamp.Sub(pre.Timestamp))
	if candRebased && pre.ResetsAt != nil && curr.ResetsAt != nil {
		if !resetsAtRebase(pre.ResetsAt, curr.ResetsAt, curr.Timestamp.Sub(pre.Timestamp)) {
			return true
		}
	}
	return false
}

// ReadContinuitySentinels reads all continuity sentinel events from
// quota_sentinels.jsonl in durableDir. A missing file returns (nil, nil).
func ReadContinuitySentinels(durableDir string) ([]*ContinuitySentinelEvent, error) {
	return ReadContinuitySentinelsFile(filepath.Join(durableDir, ContinuitySentinelsFilename))
}

// ReadContinuitySentinelsFile reads continuity sentinel events from path.
// A missing file returns (nil, nil).
func ReadContinuitySentinelsFile(path string) ([]*ContinuitySentinelEvent, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var events []*ContinuitySentinelEvent
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev ContinuitySentinelEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, err
		}
		events = append(events, &ev)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return events, nil
}
