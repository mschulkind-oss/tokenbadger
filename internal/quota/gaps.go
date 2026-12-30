package quota

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
)

// Collection-hole markers for the quota watcher. Most edge gaps are frozen
// sources (correctly unmarked); these records cover the true collection
// holes that were previously silent:
//   - tick_skip: a poll produced no snapshot for a plan (probe error or the
//     per-tick timeout), so LastSnapshots was left untouched.
//   - restart_stale: the first successful comparison ran against a stale
//     previous reading, so a transition may have been missed. No edge is
//     fabricated; the age is recorded so the window stays auditable.
//   - telemetry_gap: a span of the durable telemetry log with no readings,
//     derived by ComputeTelemetryGaps, not written by the tick path.
const (
	GapKindTickSkip     = "tick_skip"
	GapKindRestartStale = "restart_stale"
	GapKindTelemetry    = "telemetry_gap"

	// StaleSnapshotMultiple defines a stale previous reading as one older
	// than 3x the poll interval: beyond that a missed transition can no
	// longer be ruled out.
	StaleSnapshotMultiple = 3
	// DefaultPollInterval applies when the watcher never reported its
	// --interval (e.g. direct Tick callers and older tests).
	DefaultPollInterval = 120 * time.Second
	// DefaultTelemetryGapThreshold is the outage span worth surfacing:
	// routine poll jitter stays silent, multi-minute holes do not.
	DefaultTelemetryGapThreshold = 5 * time.Minute
)

// CollectionGap is one durable collection-hole marker. The JSONL encoding
// follows the quota_telemetry.jsonl / quota_edges.jsonl conventions
// (one JSON object per line, RFC3339 timestamps, build_version provenance).
type CollectionGap struct {
	Kind         string    `json:"kind"`
	Plan         string    `json:"plan,omitempty"`
	Reason       string    `json:"reason"`
	Timestamp    time.Time `json:"timestamp"`
	GapSecs      float64   `json:"gap_secs,omitempty"`
	BuildVersion string    `json:"build_version,omitempty"`
}

// StaleThreshold returns the prev-snapshot age beyond which a comparison is
// flagged as possibly missing a transition.
func StaleThreshold(pollInterval time.Duration) time.Duration {
	if pollInterval <= 0 {
		pollInterval = DefaultPollInterval
	}
	return StaleSnapshotMultiple * pollInterval
}

// ComputeTelemetryGaps returns one telemetry_gap per consecutive timestamp
// span longer than threshold. Input need not be sorted; equal or
// single-element inputs yield no gaps. A zero threshold selects the default.
func ComputeTelemetryGaps(stamps []time.Time, threshold time.Duration) []CollectionGap {
	if threshold <= 0 {
		threshold = DefaultTelemetryGapThreshold
	}
	if len(stamps) < 2 {
		return nil
	}
	sorted := append([]time.Time(nil), stamps...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Before(sorted[j]) })
	var gaps []CollectionGap
	for i := 1; i < len(sorted); i++ {
		span := sorted[i].Sub(sorted[i-1])
		if span > threshold {
			gaps = append(gaps, CollectionGap{
				Kind:         GapKindTelemetry,
				Reason:       fmt.Sprintf("no telemetry for %s (%.0fs > %.0fs threshold)", span.Round(time.Second), span.Seconds(), threshold.Seconds()),
				Timestamp:    sorted[i],
				GapSecs:      span.Seconds(),
				BuildVersion: buildinfo.Version(),
			})
		}
	}
	return gaps
}

// TelemetryGapsFromLog scans a quota_telemetry.jsonl file and reports spans
// without readings longer than threshold. Malformed rows are skipped, not
// fatal: a corrupt row is itself evidence of a hole, never a reason to hide
// the rest. A missing log yields no gaps (pending first poll, not an outage).
func TelemetryGapsFromLog(telemetryLog string, threshold time.Duration) ([]CollectionGap, error) {
	f, err := os.Open(telemetryLog)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var stamps []time.Time
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		var row struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			continue
		}
		if !row.Timestamp.IsZero() {
			stamps = append(stamps, row.Timestamp)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return ComputeTelemetryGaps(stamps, threshold), nil
}

// appendGap durably records one collection-hole marker in quota_gaps.jsonl.
// LastSnapshots is untouched: markers describe missing evidence, never
// stand in for a reading.
func (t *Tracker) appendGap(gap CollectionGap) error {
	if t.gapsLog == "" {
		return nil
	}
	if gap.BuildVersion == "" {
		gap.BuildVersion = buildinfo.Version()
	}
	data, err := json.Marshal(gap)
	if err != nil {
		return fmt.Errorf("marshal gap: %w", err)
	}
	f, err := os.OpenFile(t.gapsLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open %s: %w", t.gapsLog, err)
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("write %s: %w", t.gapsLog, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", t.gapsLog, err)
	}
	return nil
}

// isStaleComparison reports whether the prev snapshot is too old to rule out
// a missed transition: its age exceeds 3x the poll interval. Zero or
// inverted timestamps are never stale.
func (t *Tracker) isStaleComparison(prev, curr *QuotaSnapshot) bool {
	if prev == nil || curr == nil || prev.Timestamp.IsZero() {
		return false
	}
	if curr.Timestamp.Before(prev.Timestamp) {
		return false
	}
	return curr.Timestamp.Sub(prev.Timestamp) > StaleThreshold(t.pollInterval)
}

// flagStaleRestart records a restart_stale marker when the comparison base is
// too old to rule out a missed transition. A present-but-stale prev snapshot
// flags by its age; with no prev at all (first poll after restart or
// state-loss) the state file age decides, so a first-ever run against a fresh
// state stays marker-free. No edge is created here either way.
func (t *Tracker) flagStaleRestart(planID string, prev *QuotaSnapshot, curr time.Time) error {
	threshold := StaleThreshold(t.pollInterval)
	if prev != nil && !prev.Timestamp.IsZero() && !curr.Before(prev.Timestamp) {
		if age := curr.Sub(prev.Timestamp); age > threshold {
			return t.appendGap(CollectionGap{
				Kind:      GapKindRestartStale,
				Plan:      planID,
				Reason:    fmt.Sprintf("prev snapshot age %.0fs exceeds 3x poll interval %.0fs; possibly-missed transition", age.Seconds(), threshold.Seconds()),
				Timestamp: curr,
				GapSecs:   age.Seconds(),
			})
		}
		return nil
	}
	if t.state == nil || t.state.Updated.IsZero() || curr.Before(t.state.Updated) {
		return nil
	}
	if age := curr.Sub(t.state.Updated); age > threshold {
		return t.appendGap(CollectionGap{
			Kind:      GapKindRestartStale,
			Plan:      planID,
			Reason:    fmt.Sprintf("no prev snapshot; state age %.0fs exceeds 3x poll interval %.0fs; possibly-missed transition", age.Seconds(), threshold.Seconds()),
			Timestamp: curr,
			GapSecs:   age.Seconds(),
		})
	}
	return nil
}

// ReadGaps returns recorded collection-hole markers from quota_gaps.jsonl,
// newest first, mirroring ReadEdges. Plan ids are normalized to their
// registered id so a split identity never yields two plan entries; an empty
// plan id stays a global marker and is always included.
func (t *Tracker) ReadGaps(limit int, planFilter string) ([]*CollectionGap, error) {
	t.mu.Lock()
	gapsLog := t.gapsLog
	t.mu.Unlock()

	f, err := os.Open(gapsLog)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	planFilter = NormalizePlanID(planFilter)

	var gaps []*CollectionGap
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		var gap CollectionGap
		if err := json.Unmarshal(scanner.Bytes(), &gap); err == nil {
			if gap.Plan != "" {
				gap.Plan = NormalizePlanID(gap.Plan)
			}
			if planFilter == "" || gap.Plan == planFilter || gap.Plan == "" {
				gaps = append(gaps, &gap)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for i, j := 0, len(gaps)-1; i < j; i, j = i+1, j-1 {
		gaps[i], gaps[j] = gaps[j], gaps[i]
	}
	if limit > 0 && len(gaps) > limit {
		gaps = gaps[:limit]
	}
	return gaps, nil
}

// TelemetryGaps reports spans without telemetry readings longer than
// threshold over the tracker's durable telemetry log.
func (t *Tracker) TelemetryGaps(threshold time.Duration) ([]CollectionGap, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return TelemetryGapsFromLog(t.telemetryLog, threshold)
}

// GapsLogPath returns the path to the collection-gap marker log file.
func (t *Tracker) GapsLogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.gapsLog
}

// SetPollInterval records the watcher's poll cadence so Tick can tell a
// routine poll gap from a restart-with-age. The watch command sets this
// from its --interval flag; direct Tick callers get the default.
func (t *Tracker) SetPollInterval(d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pollInterval = d
}
