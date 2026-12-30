package quota

import (
	"bufio"
	"encoding/json"
	"os"
	"sort"
	"time"
)

// Early-reset audit over the append-only telemetry log.
//
// Every poll records the reset instant each reported window announces
// (windows[].resets_at, with resets_in as its display text). The edge log
// carries only the *headline* window's instant, so a window that re-bases early
// while it is not the headline writes no edge at all: on 2026-10-23T13:22:16Z
// antigravity's two weekly windows restarted 14.4h and 14.9h before the
// instants they had been announcing, while the pinned headline (Gemini 300m)
// sat at 0% throughout, and quota_edges.jsonl recorded nothing for it. This
// audit reads telemetry per window instead, so an early reset is visible
// whatever the headline happens to be.
//
// Four live shapes must not read as an early reset, and each one is a condition
// in resetWasEarly:
//
//   - A window sitting at 0% slides its instant forward with wall-clock time
//     (antigravity Gemini 300m advances one minute per poll), so its instant
//     never stays pinned for ResetAuditPinSpan. The same window reports a fixed
//     instant once it carries usage (verified on the live log: Gemini 300m held
//     2026-10-20T22:53:19Z from 17:54 to 22:53 and reset on time).
//   - Two pools under one label alternate their instants (antigravity
//     Gemini 10080m alternates between two weekly pools), so consecutive polls
//     disagree and neither pins.
//   - A pool flip to a fresher window moves the instant forward while the
//     percent *rises*, which a reset never does; the not-higher condition
//     excludes it. That flip produced the 3%->20% "jump" on 2026-10-20T01:35Z.
//   - A fixed instant jitters by a second or two (openai-codex announced
//     19:25:08Z and reported 19:25:09Z on 2026-10-14T11:30:45Z), which is why a
//     re-base must clear ResetAuditTolerance and not merely move forward.
//
// Only rows carrying windows[] are audited. A headline-only row has no window
// identity, so a headline that flips between two pools reads exactly like an
// early reset: the 13%->0% antigravity rows of 2026-10-15T21:11-21:25Z (which
// reverse minutes later) and the 100%->100% row of 2026-10-14T01:53:44Z all pass
// every other condition. Plans whose probe reports no per-window structure
// (openai-codex, anthropic-claude, deepseek) are therefore not audited, rather
// than audited with guesses.
//
// A window that is announced, then re-bases forward while the announced
// instant is still in the future by more than ResetAuditTolerance, is an early
// reset: the source closed the window before its own announced boundary.
const (
	// ResetAuditTolerance is how close to the announced instant a re-base must
	// be to read as on time. It matches resetsAtRebase's drift tolerance, so
	// the audit and the edge classifier agree on what counts as a re-base
	// rather than a sliding-window wobble.
	ResetAuditTolerance = 2 * time.Minute

	// ResetAuditPinSpan is how long a window's instant must have been reported
	// unchanged before it counts as announced. A sliding window's instant moves
	// one minute per poll, so it can repeat across at most two 30s polls; four
	// minutes of an identical instant is a fixed boundary, not a slide.
	ResetAuditPinSpan = 4 * time.Minute
)

// EarlyReset is one quota window that re-based before the reset instant it had
// been announcing. AnnouncedAt is the instant the window reported while it was
// live; ObservedAt is the first poll that reported a different instant, so
// EarlySecs is how far ahead of its own announcement the window restarted, at
// poll granularity (30s in the live daemon).
type EarlyReset struct {
	Plan          string    `json:"plan"`
	Label         string    `json:"label,omitempty"`
	WindowMinutes int       `json:"window_minutes,omitempty"`
	AnnouncedAt   time.Time `json:"announced_at"`
	ObservedAt    time.Time `json:"observed_at"`
	NewResetsAt   time.Time `json:"new_resets_at"`
	EarlySecs     float64   `json:"early_secs"`
	PinnedSecs    float64   `json:"pinned_secs"`
	FromPercent   float64   `json:"from_percent"`
	ToPercent     float64   `json:"to_percent"`
	PercentKnown  bool      `json:"percent_known"`
}

// resetSeriesKey identifies one window stream: a plan's window of a given
// label and length. The raw plan id is used, not the normalized one, so two
// aliases that report at the same instant (the muse-code/metamuse-coder rename
// junction) stay separate streams and cannot manufacture a re-base against each
// other.
type resetSeriesKey struct {
	plan    string
	group   string
	label   string
	minutes int
}

// resetSeriesState is the announced instance currently in force for one window
// stream: its instant, the poll span over which that instant has been reported
// unchanged (firstSeen..lastSeen), and the newest percent measured in it.
type resetSeriesState struct {
	instant   time.Time
	firstSeen time.Time
	lastSeen  time.Time
	percent   float64
	hasPct    bool
}

// resetObservation is one window reading from one telemetry row.
type resetObservation struct {
	group   string
	label   string
	minutes int
	instant time.Time
	percent float64
	hasPct  bool
}

// CheckEarlyResets reports every window instance in telemetryPath that re-based
// before its announced reset instant. Rows are read in file order (the log is
// append-only), so pinning is established from the full history; a non-zero
// since filters the *findings* by their observed instant, never the state
// history, so a window announced before since is still judged against its own
// announcement. A missing log yields no findings (pending first poll), and a
// malformed row is skipped, never fatal.
func CheckEarlyResets(telemetryPath string, since time.Time) ([]EarlyReset, error) {
	f, err := os.Open(telemetryPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	states := map[resetSeriesKey]*resetSeriesState{}
	var out []EarlyReset

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		var row telemetryScanRow
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			continue
		}
		if row.Plan == "" || row.Timestamp.IsZero() {
			continue
		}
		for _, o := range resetObservations(row) {
			key := resetSeriesKey{plan: row.Plan, group: o.group, label: o.label, minutes: o.minutes}
			st := states[key]
			if st == nil {
				states[key] = &resetSeriesState{
					instant:   o.instant,
					firstSeen: row.Timestamp,
					lastSeen:  row.Timestamp,
					percent:   o.percent,
					hasPct:    o.hasPct,
				}
				continue
			}
			diff := o.instant.Sub(st.instant)
			if diff < 0 {
				diff = -diff
			}
			if diff <= ResetAuditTolerance {
				st.lastSeen = row.Timestamp
				st.percent, st.hasPct = o.percent, o.hasPct
				continue
			}
			if resetWasEarly(st, o, row.Timestamp) && !row.Timestamp.Before(since) {
				out = append(out, EarlyReset{
					Plan:          NormalizePlanID(row.Plan),
					Label:         o.label,
					WindowMinutes: o.minutes,
					AnnouncedAt:   st.instant,
					ObservedAt:    row.Timestamp,
					NewResetsAt:   o.instant,
					EarlySecs:     st.instant.Sub(row.Timestamp).Seconds(),
					PinnedSecs:    st.lastSeen.Sub(st.firstSeen).Seconds(),
					FromPercent:   st.percent,
					ToPercent:     o.percent,
					PercentKnown:  st.hasPct && o.hasPct,
				})
			}
			states[key] = &resetSeriesState{
				instant:   o.instant,
				firstSeen: row.Timestamp,
				lastSeen:  row.Timestamp,
				percent:   o.percent,
				hasPct:    o.hasPct,
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ObservedAt.Equal(out[j].ObservedAt) {
			return out[i].ObservedAt.Before(out[j].ObservedAt)
		}
		if out[i].Plan != out[j].Plan {
			return out[i].Plan < out[j].Plan
		}
		if out[i].Label != out[j].Label {
			return out[i].Label < out[j].Label
		}
		return out[i].WindowMinutes < out[j].WindowMinutes
	})
	return out, nil
}

// resetWasEarly applies the conditions that separate an early reset from the
// live shapes documented above: the announced instant was pinned, the new
// instant moved forward by more than jitter, the announced instant was still in
// the future when the re-base was observed, and the percent did not rise.
func resetWasEarly(st *resetSeriesState, o resetObservation, at time.Time) bool {
	if st.lastSeen.Sub(st.firstSeen) < ResetAuditPinSpan {
		return false
	}
	if o.instant.Sub(st.instant) <= ResetAuditTolerance {
		return false
	}
	if st.instant.Sub(at) <= ResetAuditTolerance {
		return false
	}
	if st.hasPct && o.hasPct && o.percent > st.percent {
		return false
	}
	return true
}

// resetObservations returns the window readings one telemetry row carries: every
// windows[] entry with a valid instant. A row without windows[] yields nothing
// (see the package comment: a headline-only row cannot distinguish a re-base
// from a headline flip). windows[] repeats each entry, so identical (label,
// minutes, instant) entries are collapsed to one observation; without that, a
// single re-base would be reported twice.
func resetObservations(row telemetryScanRow) []resetObservation {
	if len(row.Windows) == 0 {
		return nil
	}
	out := make([]resetObservation, 0, len(row.Windows))
	for _, w := range row.Windows {
		if w.ResetsAt == nil {
			continue
		}
		obs := resetObservation{
			group:   w.Group,
			label:   w.Label,
			minutes: w.WindowMinutes,
			instant: *w.ResetsAt,
			percent: w.UsedPercent,
			hasPct:  !w.NoPercent,
		}
		dup := false
		for _, seen := range out {
			if seen.group == obs.group && seen.label == obs.label && seen.minutes == obs.minutes && seen.instant.Equal(obs.instant) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, obs)
		}
	}
	return out
}
