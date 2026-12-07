package quota

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
)

// TokenBreakdown records aggregated token metrics across session intervals.
type TokenBreakdown struct {
	Calls         int     `json:"calls"`
	UncachedInput int64   `json:"uncached_input"`
	CachedInput   int64   `json:"cached_input"`
	Output        int64   `json:"output"`
	Reasoning     int64   `json:"reasoning"`
	Total         int64   `json:"total"`
	ListCost      float64 `json:"list_cost"`
}

type EdgeModelStats struct {
	Calls         int     `json:"calls"`
	UncachedInput int64   `json:"uncached_input"`
	CachedInput   int64   `json:"cached_input"`
	CacheWrite    int64   `json:"cache_write,omitempty"`
	Output        int64   `json:"output"`
	Reasoning     int64   `json:"reasoning,omitempty"`
	TotalTokens   int64   `json:"total_tokens"`
	ListCost      float64 `json:"list_cost"`
}

// EdgeRecord documents a verified quota transition or reset edge.
type EdgeRecord struct {
	Plan          string     `json:"plan"`
	EdgeID        string     `json:"edge_id"`
	FromPercent   float64    `json:"from_percent"`
	ToPercent     float64    `json:"to_percent"`
	DeltaPercent  float64    `json:"delta_percent"`
	IsReset       bool       `json:"is_reset"`
	StartTime     time.Time  `json:"start_time"`
	EndTime       time.Time  `json:"end_time"`
	DurationSecs  float64    `json:"duration_secs"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	// WindowRoll marks an edge whose quota window re-based between the two
	// polls (a resets_at discontinuity beyond sliding-window drift): the source
	// closed one window and opened another, so the delta is a redefinition, not
	// burn.
	WindowRoll bool `json:"window_roll,omitempty"`
	// WindowSwitch marks an edge whose headline window identity (label +
	// window_minutes) changed between the two polls: the percent was
	// re-measured against a different window, so the delta is a redefinition,
	// not burn. It catches a same-minutes pool flip (antigravity Gemini ->
	// Claude & GPT OSS) and a vanished window that the resets_at-only
	// WindowRoll guard misses, and it suppresses token attribution like a reset.
	WindowSwitch bool `json:"window_switch,omitempty"`
	// HeadlineWindowLabel/HeadlineWindowRule name the window the ToPercent was
	// measured against, so any consumer can tell which window an edge's percent
	// belongs to. Omitted on rows recorded before the identity was retained.
	HeadlineWindowLabel string `json:"headline_window_label,omitempty"`
	HeadlineWindowRule  string `json:"headline_window_rule,omitempty"`
	// WindowSeries marks an edge recorded for a NON-headline window of the
	// plan (antigravity's 10080-minute weekly pools, its second 300-minute
	// pool). The headline edge already covers the pinned window, so a
	// window-series edge is a separate series: consumers that calibrate or
	// attribute the headline percent must skip it, and consumers that want
	// per-window burn read it by (HeadlineWindowLabel, WindowMinutes).
	WindowSeries bool `json:"window_series,omitempty"`
	// GapRecovery marks an edge whose comparison base was stale (the prev
	// snapshot predates the 3x-poll staleness threshold, e.g. the first
	// poll after a collection outage): the delta accumulated over the
	// whole hole, not over one poll interval. StartTime carries the prev
	// snapshot timestamp and GapSecs the prev-to-curr span explicitly, so
	// no consumer can mistake it for a 30s burn. No intermediate steps
	// are fabricated; the co-located restart_stale gap marker stays.
	GapRecovery bool                      `json:"gap_recovery,omitempty"`
	GapSecs     float64                   `json:"gap_secs,omitempty"`
	Source      string                    `json:"source"`
	Tokens      *TokenBreakdown           `json:"tokens,omitempty"`
	Models      map[string]EdgeModelStats `json:"models,omitempty"`

	// Balance transitions for credit / dollar-denominated accounts
	FromBalanceUSD *float64 `json:"from_balance_usd,omitempty"`
	ToBalanceUSD   *float64 `json:"to_balance_usd,omitempty"`
	DeltaUSD       *float64 `json:"delta_usd,omitempty"`
}

// EdgeCountsAsConsumption reports whether an edge's delta is burn. A reset, a
// window roll (a resets_at re-base), or a window switch (the headline window
// identity changed) re-bases or re-measures the percent against a different
// window, and a gap_recovery edge's delta accumulated over a collection hole
// rather than over one poll, so none of them is observed burn; only a positive
// in-window delta counts. This is the single Go definition of "this edge is
// consumption", shared by ConsumptionWithinWindow, the WebSocket rollup and
// EdgeIsCalibratedStep so none of them can drift from the classification the
// frontend renders.
func EdgeCountsAsConsumption(e *EdgeRecord) bool {
	return e != nil && !e.IsReset && !e.WindowRoll && !e.WindowSwitch && !e.GapRecovery && e.DeltaPercent > 0
}

// EdgeIsCalibratedStep reports whether an edge is a genuine calibrated single
// step: an in-window burn (not a reset, window roll, or window switch) whose
// delta is within the calibrated tolerance of +1.0%. It composes
// EdgeCountsAsConsumption so every step count shares item 32's single
// non-consumption notion, and mirrors the frontend's edgeCalibratedStepCount /
// edgeIsCalibratedSingle (which compose edgeIsNonConsumption): a window
// redefinition never reads as a step even when its delta lands in the
// tolerance, while a genuine same-identity ~1.0% burn still does.
func EdgeIsCalibratedStep(e *EdgeRecord) bool {
	return EdgeCountsAsConsumption(e) && math.Abs(e.DeltaPercent-1.0) <= 0.05
}

// edgeIsNonBurn reports whether an edge re-bases or re-measures the quota
// window rather than reporting burn: a reset or a window switch. Live
// recording (Tracker.createEdge) and historical backfill (BackfillEdges) share
// it so a switch edge is tokenless on both paths.
func edgeIsNonBurn(e *EdgeRecord) bool {
	return e != nil && (e.IsReset || e.WindowSwitch)
}

// UnmarshalJSON provides dual-schema compatibility for new and historical edges.
func (e *EdgeRecord) UnmarshalJSON(data []byte) error {
	type Alias EdgeRecord
	var aux struct {
		Alias
		PreviousPercent *float64                  `json:"previous_percent"`
		NewPercent      *float64                  `json:"new_percent"`
		StartTimestamp  string                    `json:"start_timestamp"`
		EndTimestamp    string                    `json:"end_timestamp"`
		Timestamp       string                    `json:"timestamp"`
		TotalTokens     int64                     `json:"total_tokens"`
		TotalListCost   float64                   `json:"total_list_cost"`
		FromBalanceUSD  *float64                  `json:"from_balance_usd"`
		ToBalanceUSD    *float64                  `json:"to_balance_usd"`
		DeltaUSD        *float64                  `json:"delta_usd"`
		Models          map[string]EdgeModelStats `json:"models"`
	}

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	*e = EdgeRecord(aux.Alias)
	if e.Plan == "" {
		e.Plan = "openai-codex"
	}
	if aux.PreviousPercent != nil {
		e.FromPercent = *aux.PreviousPercent
	}
	if aux.NewPercent != nil {
		e.ToPercent = *aux.NewPercent
	}
	if e.DeltaPercent == 0 && e.ToPercent != e.FromPercent {
		e.DeltaPercent = e.ToPercent - e.FromPercent
	}
	if aux.FromBalanceUSD != nil {
		e.FromBalanceUSD = aux.FromBalanceUSD
	}
	if aux.ToBalanceUSD != nil {
		e.ToBalanceUSD = aux.ToBalanceUSD
	}
	if aux.DeltaUSD != nil {
		e.DeltaUSD = aux.DeltaUSD
	}

	parseT := func(s string) time.Time {
		if s == "" {
			return time.Time{}
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t
		}
		return time.Time{}
	}

	if e.StartTime.IsZero() {
		e.StartTime = parseT(aux.StartTimestamp)
	}
	if e.EndTime.IsZero() {
		e.EndTime = parseT(aux.EndTimestamp)
		if e.EndTime.IsZero() {
			e.EndTime = parseT(aux.Timestamp)
		}
	}

	if e.Tokens == nil && (aux.TotalTokens > 0 || aux.TotalListCost > 0) {
		e.Tokens = &TokenBreakdown{
			Total:    aux.TotalTokens,
			ListCost: aux.TotalListCost,
		}
	}
	if aux.Models != nil {
		e.Models = aux.Models
	}
	if e.DurationSecs == 0 && !e.StartTime.IsZero() && !e.EndTime.IsZero() {
		e.DurationSecs = e.EndTime.Sub(e.StartTime).Seconds()
	}

	return nil
}

// PendingResetState holds an unconfirmed candidate reset transition while
// confirmation hysteresis waits for either a confirming poll/window or an
// upstream rollback/unreset (S14).
type PendingResetState struct {
	Plan              string         `json:"plan"`
	WindowKey         string         `json:"window_key,omitempty"`
	PreResetSnapshot  *QuotaSnapshot `json:"pre_reset_snapshot"`
	CandidateSnapshot *QuotaSnapshot `json:"candidate_snapshot"`
	FirstSeenAt       time.Time      `json:"first_seen_at"`
	LastSeenAt        time.Time      `json:"last_seen_at"`
	ConfirmCount      int            `json:"confirm_count"`
	PinSwitched       bool           `json:"pin_switched,omitempty"`
}

// TrackerState holds in-memory current state written atomically to quota_state.json.
type TrackerState struct {
	LastSnapshots map[string]*QuotaSnapshot     `json:"last_snapshots"`
	LastEdgeTimes map[string]time.Time          `json:"last_edge_times"`
	PendingResets map[string]*PendingResetState `json:"pending_resets,omitempty"`
	BuildVersion  string                        `json:"build_version,omitempty"`
	Updated       time.Time                     `json:"updated"`
}

// Tracker orchestrates periodic zero-token probing and edge recording.
type Tracker struct {
	mu           sync.Mutex
	registry     *Registry
	prober       Prober
	sessionIndex *SessionCache
	durableDir   string
	state        *TrackerState
	stateFile    string
	telemetryLog string
	edgesLog     string
	gapsLog      string
	sentinelsLog string
	lock         *RecorderLock
	// debugLog is the verbose per-probe debug log (quota_probe_debug.jsonl)
	// in the same data dir; debugEnabled gates writing (default true).
	debugLog           string
	debugEnabled       bool
	tickSeq            uint64
	pollInterval       time.Duration
	resetConfirmPolls  int
	resetConfirmWindow time.Duration
	periodicTasks      []*PeriodicTask
	// lastTick is the outcome of the most recent Tick, kept so a caller can
	// fail loudly at start-up (see LastTickSummary) without re-probing.
	lastTick *TickSummary
}

// TickSummary reports the most recent Tick's per-plan probe outcome. It lets
// `quota watch` name a broken probe at start-up even though Tick itself stays
// green by contract; Failures carries the redacted, bounded failure text.
// Total counts every plan the tick ingested, the no-reading sentinel bucket
// included: such a plan ticked (it is neither a success nor a probe failure),
// so Total is Succeeded+Failed+that bucket and equals the same tick's
// tick_summary plans_total.
type TickSummary struct {
	Total          int      `json:"total"`
	Succeeded      int      `json:"succeeded"`
	Failed         int      `json:"failed"`
	Failures       []string `json:"failures,omitempty"`
	GapWriteErrors []string `json:"gap_write_errors,omitempty"`
}

// LastTickSummary returns the most recent Tick's outcome; the zero value means
// no tick has run yet.
func (t *Tracker) LastTickSummary() TickSummary {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastTick == nil {
		return TickSummary{}
	}
	return *t.lastTick
}

// PeriodicTask defines an asynchronous recurring task managed by Tracker.
type PeriodicTask struct {
	Name     string
	Interval time.Duration
	LastRun  time.Time
	Fn       func(ctx context.Context)
}

// NewTracker constructs a Tracker configured for durable logging.
func NewTracker(reg *Registry, prober Prober, sessionIdx *SessionCache) (*Tracker, error) {
	durableDir := reg.DurableDir()
	if err := os.MkdirAll(durableDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create durable dir %q: %w", durableDir, err)
	}

	stateFile := filepath.Join(durableDir, "quota_state.json")
	t := &Tracker{
		registry:           reg,
		prober:             prober,
		sessionIndex:       sessionIdx,
		durableDir:         durableDir,
		stateFile:          stateFile,
		telemetryLog:       filepath.Join(durableDir, "quota_telemetry.jsonl"),
		edgesLog:           filepath.Join(durableDir, "quota_edges.jsonl"),
		gapsLog:            filepath.Join(durableDir, "quota_gaps.jsonl"),
		sentinelsLog:       filepath.Join(durableDir, ContinuitySentinelsFilename),
		debugLog:           filepath.Join(durableDir, "quota_probe_debug.jsonl"),
		debugEnabled:       true,
		resetConfirmPolls:  DefaultResetConfirmPolls,
		resetConfirmWindow: DefaultResetConfirmWindow,
		state: &TrackerState{
			LastSnapshots: make(map[string]*QuotaSnapshot),
			LastEdgeTimes: make(map[string]time.Time),
			PendingResets: make(map[string]*PendingResetState),
			Updated:       time.Now().UTC(),
		},
	}

	if err := t.loadState(); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to load quota state %s: %w", stateFile, err)
	}
	return t, nil
}

// AcquireRecorderLock acquires the exclusive advisory lockfile in the
// tracker's durable root.
func (t *Tracker) AcquireRecorderLock() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lock != nil {
		return nil
	}
	lock, err := AcquireRecorderLock(t.durableDir)
	if err != nil {
		return err
	}
	t.lock = lock
	return nil
}

// ReleaseRecorderLock releases the tracker's exclusive advisory lockfile.
func (t *Tracker) ReleaseRecorderLock() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lock == nil {
		return nil
	}
	err := t.lock.Release()
	t.lock = nil
	return err
}

func (t *Tracker) loadState() error {
	data, err := os.ReadFile(t.stateFile)
	if err != nil {
		return err
	}
	return unmarshalTrackerState(data, t.state)
}

// LoadTrackerState reads the latest saved quota snapshot state from quota_state.json in dbDir.
func LoadTrackerState(dbDir string) (*TrackerState, error) {
	stateFile := filepath.Join(dbDir, "quota_state.json")
	data, err := os.ReadFile(stateFile)
	if err != nil {
		return nil, err
	}
	var state TrackerState
	if err := unmarshalTrackerState(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

// SetDurableDir changes the durable telemetry directory and resets state.
func (t *Tracker) SetDurableDir(durableDir string) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if err := os.MkdirAll(durableDir, 0755); err != nil {
		return fmt.Errorf("failed to create durable dir %q: %w", durableDir, err)
	}

	t.durableDir = durableDir
	t.stateFile = filepath.Join(durableDir, "quota_state.json")
	t.telemetryLog = filepath.Join(durableDir, "quota_telemetry.jsonl")
	t.edgesLog = filepath.Join(durableDir, "quota_edges.jsonl")
	t.gapsLog = filepath.Join(durableDir, "quota_gaps.jsonl")
	t.sentinelsLog = filepath.Join(durableDir, ContinuitySentinelsFilename)
	t.debugLog = filepath.Join(durableDir, "quota_probe_debug.jsonl")
	t.state = &TrackerState{
		LastSnapshots: make(map[string]*QuotaSnapshot),
		LastEdgeTimes: make(map[string]time.Time),
		PendingResets: make(map[string]*PendingResetState),
		Updated:       time.Now().UTC(),
	}

	if err := t.loadState(); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to load quota state %s: %w", t.stateFile, err)
	}
	return nil
}

func (t *Tracker) saveState() error {
	t.state.Updated = time.Now().UTC()
	t.state.BuildVersion = buildinfo.Version()
	data, err := json.MarshalIndent(t.state, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", t.stateFile, os.Getpid())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, t.stateFile)
}

// Tick performs a single probe iteration across all enabled plans and available sources.
// Every probe attempt (bulk and per-plan, success or failure) appends one
// record to the verbose debug log quota_probe_debug.jsonl with the full
// redacted payload and per-plan edge decisions, followed by one tick_summary
// record; debug writes are best-effort and never fail the tick.
func (t *Tracker) Tick(ctx context.Context) ([]*EdgeRecord, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	tickStart := time.Now()
	t.tickSeq++
	seq := t.tickSeq

	var newEdges []*EdgeRecord
	handledPlans := make(map[string]bool)
	var allOutcomes []PlanDebugOutcome
	var telemErrs, edgeErrs, gapErrs, debugErrs []string
	var probeFailures []string
	plansSucceeded, plansFailed, plansNoReading := 0, 0, 0

	// countIngested classifies one ingested snapshot for the tick summary. A
	// no-reading row (a probe-failure sentinel, or a row carrying no window
	// identity -- see IsQuotaReading) ticked but carries no reading, so it is
	// neither a success (the summary's own contract: a tick that produced no
	// evidence is not a success) nor a probe failure (the attempt itself
	// returned). The per-plan plan_outcomes row already names it as
	// probe_missing, so the count is not a new record, only the totals' third
	// bucket.
	countIngested := func(snap *QuotaSnapshot) {
		if !IsQuotaReading(snap) {
			plansNoReading++
			return
		}
		plansSucceeded++
	}

	// ingestSnapshot stores one snapshot: telemetry row, staleness markers,
	// edge detection and state. Write errors are collected, never fatal.
	ingestSnapshot := func(plan *Plan, snap *QuotaSnapshot) PlanDebugOutcome {
		prev, hasPrev := t.state.LastSnapshots[plan.ID]

		// A no-reading snapshot is not a reading: the row is appended to telemetry
		// (recency and last-success scanning read the log), but it never becomes
		// the comparison base and never creates an edge. Two shapes carry no
		// reading: a probe-failure sentinel (the warning glyph) and a row with no
		// window identity at all -- a bare percent that does not say which window
		// it measures (see IsQuotaReading). The next real reading is compared
		// against the last REAL reading, and a hole longer than 3x the poll
		// interval is already covered by the stale/gap machinery when that reading
		// arrives.
		if !IsQuotaReading(snap) {
			if err := t.appendTelemetry(snap); err != nil {
				telemErrs = append(telemErrs, plan.ID+": "+err.Error())
			}
			out := PlanDebugOutcome{Plan: plan.ID, Decision: EdgeDecisionProbeMiss}
			if prev != nil {
				p := prev.UsedPercent
				out.PrevUsedPercent = &p
				out.PrevBalanceUSD = prev.BalanceUSD
			}
			c := snap.UsedPercent
			out.CurrUsedPercent = &c
			out.CurrBalanceUSD = snap.BalanceUSD
			return out
		}

		// pinSwitched is the pin's verdict: the previously selected window is
		// not the one this report measures. It is the only place that knows the
		// switch when the current identity looks blank (entry-level percent) or
		// matches a different same-length pool, so it drives edge creation.
		pinSwitched := false
		if hasPrev && prev != nil {
			// Pin the headline to the window the previous poll selected while it
			// is still reported; a vanished window is left on the stateless
			// selection and recorded as a window switch, not burn.
			pinSwitched = pinHeadlineWindow(prev, snap)
		}
		if err := t.appendTelemetry(snap); err != nil {
			telemErrs = append(telemErrs, plan.ID+": "+err.Error())
		}

		var stale bool
		if !hasPrev || prev == nil {
			if err := t.flagStaleRestart(plan.ID, nil, snap.Timestamp); err != nil {
				gapErrs = append(gapErrs, plan.ID+": "+err.Error())
			}
		} else {
			stale = t.isStaleComparison(prev, snap)
			if stale {
				if err := t.flagStaleRestart(plan.ID, prev, snap.Timestamp); err != nil {
					gapErrs = append(gapErrs, plan.ID+": "+err.Error())
				}
			}
		}
		decision := EdgeDecisionFirst
		if hasPrev && prev != nil {
			decision = edgeDecision(prev, snap, stale)
		}
		out := PlanDebugOutcome{Plan: plan.ID, Decision: decision, Stale: stale}
		if prev != nil {
			p := prev.UsedPercent
			out.PrevUsedPercent = &p
			out.PrevBalanceUSD = prev.BalanceUSD
		}
		c := snap.UsedPercent
		out.CurrUsedPercent = &c
		out.CurrBalanceUSD = snap.BalanceUSD

		keepPrevSnapshot := false
		if hasPrev && prev != nil {
			if t.state.PendingResets == nil {
				t.state.PendingResets = make(map[string]*PendingResetState)
			}
			if pr, ok := t.state.PendingResets[plan.ID]; ok && pr != nil && pr.PreResetSnapshot != nil && pr.CandidateSnapshot != nil {
				pre := pr.PreResetSnapshot
				cand := pr.CandidateSnapshot
				if isResetRollback(pre, cand, snap) {
					// Upstream retracted the candidate reset: record rollback/oscillation
					// sentinel event and resume from the pre-reset snapshot without
					// ever committing a permanent reset edge.
					winLabel := ""
					if id := pre.headlineIdentity(); id.present() {
						winLabel = windowSeriesKey(id.Label, id.WindowMinutes)
					}
					ev := &ContinuitySentinelEvent{
						Plan:              NormalizePlanID(plan.ID),
						Window:            winLabel,
						Kind:              SentinelKindUnreset,
						PrePercent:        pre.UsedPercent,
						TransientPercent:  cand.UsedPercent,
						RecoveredPercent:  snap.UsedPercent,
						PreResetsAt:       pre.ResetsAt,
						TransientResetsAt: cand.ResetsAt,
						RecoveredResetsAt: snap.ResetsAt,
						FirstSeenAt:       pr.FirstSeenAt,
						DetectedAt:        snap.Timestamp,
						HysteresisSecs:    snap.Timestamp.Sub(pr.FirstSeenAt).Seconds(),
						PollsObserved:     pr.ConfirmCount + 1,
						Detail: fmt.Sprintf("phantom reset %.0f%% -> %.0f%% reverted to %.0f%% after %.0fs",
							pre.UsedPercent, cand.UsedPercent, snap.UsedPercent, snap.Timestamp.Sub(pr.FirstSeenAt).Seconds()),
					}
					if err := t.appendSentinel(ev); err != nil {
						edgeErrs = append(edgeErrs, plan.ID+"/sentinel: "+err.Error())
					}
					delete(t.state.PendingResets, plan.ID)
					if t.isEdgeTransition(pre, snap) {
						edge := t.createEdge(plan, pre, snap, pinSwitched)
						newEdges = append(newEdges, edge)
						if err := t.appendEdge(edge); err != nil {
							edgeErrs = append(edgeErrs, plan.ID+": "+err.Error())
						}
						t.state.LastEdgeTimes[plan.ID] = snap.Timestamp
						out.EdgeRecorded = true
					}
					out.Decision = EdgeDecisionResetRollback
				} else {
					pr.ConfirmCount++
					pr.LastSeenAt = snap.Timestamp
					if t.isResetConfirmed(pr, snap.Timestamp) {
						edge := t.createEdge(plan, pre, cand, pr.PinSwitched)
						newEdges = append(newEdges, edge)
						if err := t.appendEdge(edge); err != nil {
							edgeErrs = append(edgeErrs, plan.ID+": "+err.Error())
						}
						t.state.LastEdgeTimes[plan.ID] = cand.Timestamp
						delete(t.state.PendingResets, plan.ID)
						if t.isEdgeTransition(cand, snap) {
							burnEdge := t.createEdge(plan, cand, snap, false)
							newEdges = append(newEdges, burnEdge)
							if err := t.appendEdge(burnEdge); err != nil {
								edgeErrs = append(edgeErrs, plan.ID+": "+err.Error())
							}
							t.state.LastEdgeTimes[plan.ID] = snap.Timestamp
						}
						out.EdgeRecorded = true
						out.Decision = EdgeDecisionResetConfirmed
					} else {
						keepPrevSnapshot = true
						out.Decision = EdgeDecisionPendingReset
					}
				}
			} else {
				windowSwitch := pinSwitched || headlineWindowMoved(prev, snap)
				isPercentResetCandidate := snap.UsedPercent < prev.UsedPercent && !windowSwitch
				if isPercentResetCandidate && t.hysteresisEnabled() {
					t.state.PendingResets[plan.ID] = &PendingResetState{
						Plan:              plan.ID,
						PreResetSnapshot:  prev,
						CandidateSnapshot: snap,
						FirstSeenAt:       snap.Timestamp,
						LastSeenAt:        snap.Timestamp,
						ConfirmCount:      1,
						PinSwitched:       pinSwitched,
					}
					keepPrevSnapshot = true
					out.Decision = EdgeDecisionPendingReset
				} else if t.isEdgeTransition(prev, snap) {
					edge := t.createEdge(plan, prev, snap, pinSwitched)
					newEdges = append(newEdges, edge)
					if err := t.appendEdge(edge); err != nil {
						edgeErrs = append(edgeErrs, plan.ID+": "+err.Error())
					}
					t.state.LastEdgeTimes[plan.ID] = snap.Timestamp
					out.EdgeRecorded = true
				}
			}
			// Every other reported window gets its own edge series, so burn
			// in a non-headline pool (antigravity's weekly pools) is logged
			// even though the headline series never measures it.
			for _, we := range t.createWindowEdges(plan, prev, snap) {
				newEdges = append(newEdges, we)
				if err := t.appendEdge(we); err != nil {
					edgeErrs = append(edgeErrs, plan.ID+"/"+we.HeadlineWindowLabel+": "+err.Error())
				}
			}
		}

		if _, err := RecordObservedTierIfChanged(t.durableDir, plan.ID, snap.PlanType, snap.Timestamp); err != nil {
			edgeErrs = append(edgeErrs, plan.ID+"/plan_era: "+err.Error())
		}

		if !keepPrevSnapshot {
			t.state.LastSnapshots[plan.ID] = snap
		}
		return out
	}

	resolvePlan := func(planID string) (*Plan, bool) {
		plan, ok := t.registry.Get(planID)
		if !ok {
			if p, okByVendor := t.registry.FindByVendor(planID); okByVendor {
				return p, true
			}
			return nil, false
		}
		return plan, true
	}

	// writeAttempt appends one probe debug record; a failure is collected
	// for the tick summary, never fatal to the tick.
	writeAttempt := func(rec *ProbeDebugRecord) {
		rec.TickSeq = seq
		if !t.debugEnabled {
			return
		}
		if err := t.appendProbeDebug(rec); err != nil {
			debugErrs = append(debugErrs, err.Error())
		}
	}

	// ai-usagebar's config is the source of truth for which vendors exist: a
	// plan it does not enable is not collectable, so the tick must neither probe
	// it nor leave a skip marker for it, even when a bulk report mentions it.
	// The config is resolved per tick (short TTL cache), so a vendor removed
	// from config.toml stops being collected without a restart and a vendor
	// added back resumes; an unreadable config leaves every target in place.
	aiUsageBarCfg, _ := LoadAIUsageBarConfig()

	// 1. Bulk query via AllProber if available (e.g. AIUsageBarProber usage --json)
	if _, ok := t.prober.(AllProber); ok {
		snaps, bulkDbg := t.probeAllWithDebug(ctx)
		var bulkOutcomes []PlanDebugOutcome
		var bulkExcluded []string
		for _, snap := range snaps {
			plan, ok := resolvePlan(snap.Plan)
			if !ok {
				// Unknown probe vendor: record telemetry naming the unknown
				// source without synthesizing a plan, creating edges, or
				// updating LastSnapshots.
				unknownSnap := *snap
				if unknownSnap.Source == "" {
					unknownSnap.Source = "unknown:" + snap.Plan
				} else if !strings.Contains(unknownSnap.Source, snap.Plan) {
					unknownSnap.Source = unknownSnap.Source + ":unknown:" + snap.Plan
				}
				if err := t.appendTelemetry(&unknownSnap); err != nil {
					telemErrs = append(telemErrs, snap.Plan+": "+err.Error())
				}
				bulkExcluded = append(bulkExcluded, snap.Plan)
				continue
			}
			if !IsPlanEnabledInAIUsageBar(plan.ID, plan.Vendor, aiUsageBarCfg) {
				// The report named a vendor ai-usagebar does not enable: the
				// tick collects nothing from it, and the attempt record names
				// the drop so plans_found and plan_outcomes cannot silently
				// disagree.
				bulkExcluded = append(bulkExcluded, plan.ID)
				continue
			}
			handledPlans[plan.ID] = true
			out := ingestSnapshot(plan, snap)
			bulkOutcomes = append(bulkOutcomes, out)
			allOutcomes = append(allOutcomes, out)
			countIngested(snap)
		}
		writeAttempt(newBulkDebugRecord(seq, bulkDbg, bulkOutcomes, bulkExcluded, len(snaps)))
	}

	// 2. Query any remaining enabled plans not covered by bulk probe
	for _, plan := range FilterCollectablePlans(t.registry.EnabledPlans(), aiUsageBarCfg) {
		if handledPlans[plan.ID] {
			continue
		}

		snap, fdbg := t.probeOneWithDebug(ctx, plan)
		if snap == nil {
			// Combine the exec/parse error with the tool's stderr so the
			// gap reason and doctor name the real cause, not just
			// "exit status 2". Redacted before it reaches any log.
			errMsg := probeFailureText(fdbg.Error, fdbg.Stderr)
			if errMsg == "" {
				errMsg = "probe returned no snapshot"
			}
			errMsg = redactForDebug(errMsg)
			probeFailures = append(probeFailures, plan.ID+": "+errMsg)
			// A failed poll leaves no snapshot behind, so without a
			// marker the hole is indistinguishable from a frozen
			// source. Record the skip; LastSnapshots stays untouched.
			if err := t.appendGap(CollectionGap{
				Kind:      GapKindTickSkip,
				Plan:      plan.ID,
				Reason:    fmt.Sprintf("probe failed: %s", errMsg),
				Timestamp: time.Now().UTC(),
			}); err != nil {
				gapErrs = append(gapErrs, plan.ID+": "+err.Error())
			}
			plansFailed++
			out := PlanDebugOutcome{Plan: plan.ID, Decision: EdgeDecisionProbeMiss}
			allOutcomes = append(allOutcomes, out)
			writeAttempt(newFallbackDebugRecord(seq, fdbg, []PlanDebugOutcome{out}))
			continue
		}

		out := ingestSnapshot(plan, snap)
		countIngested(snap)
		allOutcomes = append(allOutcomes, out)
		writeAttempt(newFallbackDebugRecord(seq, fdbg, []PlanDebugOutcome{out}))
	}

	// 3. Trigger any due periodic background tasks
	now := time.Now().UTC()
	for _, task := range t.periodicTasks {
		if task.LastRun.IsZero() || now.Sub(task.LastRun) >= task.Interval {
			task.LastRun = now
			fn := task.Fn
			go fn(context.Background())
		}
	}

	var stateErr string
	if err := t.saveState(); err != nil {
		stateErr = err.Error()
	}

	// 4. Per-tick summary: totals for performance/completeness/correctness
	// review. Session-scan timing is unavailable at this call site (the
	// watch command scans before Tick), so it is deliberately absent.
	// Success means the tick produced evidence cleanly: at least one plan
	// (or none configured) with no telemetry/state write errors. A tick
	// whose every probe failed is not a success even though Tick itself
	// stays green by contract, and neither is one whose every probe returned
	// a no-reading sentinel: it appended rows but measured nothing.
	tickOK := (plansSucceeded > 0 || plansSucceeded+plansFailed+plansNoReading == 0) && len(telemErrs) == 0 && len(gapErrs) == 0 && stateErr == ""
	writeAttempt(&ProbeDebugRecord{
		Timestamp:            time.Now().UTC(),
		Kind:                 ProbeDebugKindTickSummary,
		DurationSecs:         time.Since(tickStart).Seconds(),
		Success:              tickOK,
		TickDurationSecs:     time.Since(tickStart).Seconds(),
		PlansTotal:           plansSucceeded + plansFailed + plansNoReading,
		PlansSucceeded:       plansSucceeded,
		PlansFailed:          plansFailed,
		EdgesRecorded:        len(newEdges),
		PlanOutcomes:         allOutcomes,
		TelemetryWriteErrors: telemErrs,
		EdgeWriteErrors:      edgeErrs,
		GapWriteErrors:       gapErrs,
		StateWriteError:      stateErr,
		DebugWriteErrors:     debugErrs,
	})

	t.lastTick = &TickSummary{
		Total:          plansSucceeded + plansFailed + plansNoReading,
		Succeeded:      plansSucceeded,
		Failed:         plansFailed,
		Failures:       probeFailures,
		GapWriteErrors: gapErrs,
	}

	return newEdges, nil
}

// headlineWindowMoved reports whether the headline window identity (label +
// window_minutes) moved between two polls. It is the one identity condition: the
// edge gate triggers on it and createEdge's WindowSwitch marker composes it, so
// a window redefinition the marker names can never be a poll the gate dropped
// before createEdge ran. A pair with no previous identity has nothing to have
// moved away from, so it is not a move.
func headlineWindowMoved(prev, curr *QuotaSnapshot) bool {
	return prev.headlineIdentity().present() && !prev.headlineIdentity().same(curr.headlineIdentity())
}

// isEdgeTransition reports whether a poll pair is a change worth recording: a
// percent move, a balance move, or a window redefinition. The edge log is a
// change-only projection of telemetry, so an unchanged identity with an
// unchanged percent and balance records nothing.
func (t *Tracker) isEdgeTransition(prev, curr *QuotaSnapshot) bool {
	if curr.UsedPercent != prev.UsedPercent {
		return true
	}
	if curr.BalanceUSD != nil && prev.BalanceUSD != nil {
		diff := math.Abs(*curr.BalanceUSD - *prev.BalanceUSD)
		if diff >= 0.005 {
			return true
		}
	}
	// A window redefinition is a transition in its own right: the series was
	// re-measured against a different window even when no number moved. The
	// pin's verdict is deliberately not part of the trigger: a report that
	// carries no windows gives the pin no candidate to match, so it reports a
	// switch on every poll, and triggering on that would write a zero-delta row
	// per poll for every entry-level plan.
	return headlineWindowMoved(prev, curr)
}

// RegisterPeriodicTask registers a recurring asynchronous background task.
func (t *Tracker) RegisterPeriodicTask(name string, interval time.Duration, fn func(ctx context.Context)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.periodicTasks = append(t.periodicTasks, &PeriodicTask{
		Name:     name,
		Interval: interval,
		Fn:       fn,
	})
}

// resetsAtDriftTolerance absorbs the second-scale jitter a sliding quota window
// produces as its reset instant advances with wall-clock time (live antigravity
// moved 09:16:46 -> 09:17:05 between two polls).
const resetsAtDriftTolerance = 2 * time.Minute

// resetsAtRebase reports whether the reset instant moved further than elapsed
// can explain, i.e. the source closed one window and opened another. A sliding
// window advances its reset by roughly the elapsed poll span, so only a change
// beyond that (plus a small tolerance) is a re-base; second-scale drift is not.
func resetsAtRebase(prevResets, currResets *time.Time, elapsed time.Duration) bool {
	if prevResets == nil || currResets == nil || prevResets.Equal(*currResets) {
		return false
	}
	drift := currResets.Sub(*prevResets)
	if drift < 0 {
		drift = -drift
	}
	if elapsed < 0 {
		elapsed = -elapsed
	}
	return drift > elapsed+resetsAtDriftTolerance
}

// windowRestartBetween reports whether cur's percent scale began again relative
// to prev, the same plan's predecessor. A resets_at pair re-derives the verdict
// and outranks the recorded window_roll marker, which decides only when the pair
// carries no resets_at to compare: the re-derivation is the producer's own
// predicate, while the markers in the live log predate it and one is a
// second-scale sliding-window false positive. This is the one expression of
// that precedence, shared by MarkWindowRolls, CheckEdgesContinuity, and
// ConsumptionWithinWindow so a rule change cannot leave one surface behind.
func windowRestartBetween(prev, cur *EdgeRecord) bool {
	if cur == nil {
		return false
	}
	if prev != nil && prev.ResetsAt != nil && cur.ResetsAt != nil {
		return resetsAtRebase(cur.ResetsAt, prev.ResetsAt, cur.EndTime.Sub(prev.EndTime))
	}
	return cur.WindowRoll
}

// createEdge records the edge between two adjacent polls of one plan.
// pinSwitched is the pin verdict from ingestSnapshot: the previously pinned
// headline window is not the window curr measures, even when the two snapshot
// identities compare equal (a blank current label) or the previous identity
// carries no label to compare against. It is OR'd into WindowSwitch so such a
// redefinition is never attributed as burn; direct callers that do not run the
// pin pass false and fall back to the identity comparison.
func (t *Tracker) createEdge(plan *Plan, prev, curr *QuotaSnapshot, pinSwitched bool) *EdgeRecord {
	delta := curr.UsedPercent - prev.UsedPercent
	isReset := delta < 0

	var fromBal, toBal, deltaUSD *float64
	if prev.BalanceUSD != nil || curr.BalanceUSD != nil {
		if prev.BalanceUSD != nil {
			fb := *prev.BalanceUSD
			fromBal = &fb
		}
		if curr.BalanceUSD != nil {
			tb := *curr.BalanceUSD
			toBal = &tb
		}
		if fromBal != nil && toBal != nil {
			d := *toBal - *fromBal
			deltaUSD = &d
			if delta == 0 && d > 0 {
				isReset = true
			}
		}
	}

	var edgeID string
	if delta != 0 {
		edgeID = fmt.Sprintf("edge-%s-%d-%.0f-to-%.0f",
			plan.ID,
			curr.Timestamp.Unix(),
			prev.UsedPercent,
			curr.UsedPercent,
		)
	} else if deltaUSD != nil {
		edgeID = fmt.Sprintf("edge-%s-%d-$%.2f-to-$%.2f",
			plan.ID,
			curr.Timestamp.Unix(),
			*fromBal,
			*toBal,
		)
	} else {
		edgeID = fmt.Sprintf("edge-%s-%d", plan.ID, curr.Timestamp.Unix())
	}

	windowRoll := resetsAtRebase(prev.ResetsAt, curr.ResetsAt, curr.Timestamp.Sub(prev.Timestamp))
	// A switch needs a known previous identity; with no previous window (an
	// entry-level selection or an old state row) there is nothing to have moved
	// away from, so no switch.
	windowSwitch := pinSwitched || headlineWindowMoved(prev, curr)

	// A stale comparison base (first poll after an outage) means the delta
	// accumulated over the whole hole: mark it gap recovery with the gap
	// span so it can never read as a single-poll burn.
	var gapRecovery bool
	var gapSecs float64
	if t.isStaleComparison(prev, curr) {
		gapRecovery = true
		gapSecs = curr.Timestamp.Sub(prev.Timestamp).Seconds()
	}

	edge := &EdgeRecord{
		Plan:           plan.ID,
		EdgeID:         edgeID,
		FromPercent:    prev.UsedPercent,
		ToPercent:      curr.UsedPercent,
		DeltaPercent:   delta,
		FromBalanceUSD: fromBal,
		ToBalanceUSD:   toBal,
		DeltaUSD:       deltaUSD,
		IsReset:        isReset,
		StartTime:      prev.Timestamp,
		EndTime:        curr.Timestamp,
		DurationSecs:   curr.Timestamp.Sub(prev.Timestamp).Seconds(),
		WindowMinutes:  curr.WindowMinutes,
		ResetsAt:       curr.ResetsAt,
		Source:         curr.Source,
		WindowRoll:     windowRoll,
		WindowSwitch:   windowSwitch,
		GapRecovery:    gapRecovery,
		GapSecs:        gapSecs,

		HeadlineWindowLabel: curr.HeadlineWindowLabel,
		HeadlineWindowRule:  curr.HeadlineWindowRule,
	}

	// Correlate with session tokens if session index is available. Reset edges
	// stay tokenless: a re-based percent is not burn, so there is nothing to
	// attribute (the existing reset semantics leave IsReset edges without
	// Tokens/Models). A window switch is likewise a redefinition, so its delta
	// is not attributable burn either; edgeIsNonBurn is the shared guard for
	// both, and attributeEdgeWindow applies it again so the backfill path agrees.
	if t.sessionIndex != nil {
		// Edge-to-edge attribution: the window starts at the previous RECORDED
		// edge for this plan, not at the previous poll, so a turn that produced
		// a step observed only at a later poll is still attributed to this edge.
		// When no prior edge exists for the current window (this plan's first
		// recorded edge, or a resets_at window roll), edgeWindowStart falls back
		// to the start of the current window — resets_at minus window_minutes
		// when both are present, else the previous poll timestamp — so usage
		// from the previous window is never pulled across the boundary.
		// attributeEdgeWindow is the single attribution implementation shared
		// with the historical backfill (BackfillEdges).
		windowStart := t.edgeWindowStart(plan.ID, prev, curr, windowRoll)
		edge.Tokens, edge.Models = attributeEdgeWindow(t.sessionIndex, plan, plan.ID, edgeIsNonBurn(edge), windowStart, curr.Timestamp)
	}

	return edge
}

// windowSeriesKey names one reported window series: the label plus its length.
// It is the identity the per-window edge log is keyed by, so two same-length
// pools (antigravity's Gemini and Claude & GPT OSS 300-minute windows) stay
// separate series instead of collapsing into one.
func windowSeriesKey(label string, minutes int) string {
	return fmt.Sprintf("%s/%d", label, minutes)
}

// createWindowEdges records one edge per reported window that moved, for every
// window except the headline one (whose edge the caller already recorded). The
// comparison base is the previous poll's window with the same (label,
// window_minutes) key, so each series is compared against itself and a window
// that appears for the first time records nothing. A window that reports no
// percent is not a reading and is skipped. These edges carry no token
// attribution: the session index covers codex/pi turns, not AGY sessions.
func (t *Tracker) createWindowEdges(plan *Plan, prev, curr *QuotaSnapshot) []*EdgeRecord {
	if prev == nil || curr == nil || len(curr.Windows) == 0 {
		return nil
	}
	prevByKey := make(map[string]QuotaWindow, len(prev.Windows))
	for _, w := range prev.Windows {
		if !windowReportsPercent(w) {
			continue
		}
		prevByKey[windowSeriesKey(w.Label, w.WindowMinutes)] = w
	}
	headline := curr.headlineIdentity()
	seen := make(map[string]bool, len(curr.Windows))
	var out []*EdgeRecord
	for _, w := range curr.Windows {
		if !windowReportsPercent(w) {
			continue
		}
		key := windowSeriesKey(w.Label, w.WindowMinutes)
		// A report may repeat a window; one edge per (label, window_minutes)
		// key per poll keeps the series at one point per transition.
		if seen[key] {
			continue
		}
		seen[key] = true
		if headline.present() && w.Label == headline.Label && w.WindowMinutes == headline.WindowMinutes {
			continue
		}
		pw, ok := prevByKey[key]
		seriesKey := plan.ID + "/" + key
		if t.state != nil && t.state.PendingResets != nil {
			if pr, hasPending := t.state.PendingResets[seriesKey]; hasPending && pr != nil && pr.PreResetSnapshot != nil && pr.CandidateSnapshot != nil {
				preSnap := pr.PreResetSnapshot
				candSnap := pr.CandidateSnapshot
				currWinSnap := &QuotaSnapshot{
					Plan:                plan.ID,
					Timestamp:           curr.Timestamp,
					UsedPercent:         w.UsedPercent,
					WindowMinutes:       w.WindowMinutes,
					ResetsAt:            w.ResetsAt,
					Source:              curr.Source,
					HeadlineWindowLabel: w.Label,
				}
				if isResetRollback(preSnap, candSnap, currWinSnap) {
					_ = t.appendSentinel(&ContinuitySentinelEvent{
						Plan:              NormalizePlanID(plan.ID),
						Window:            key,
						Kind:              SentinelKindUnreset,
						PrePercent:        preSnap.UsedPercent,
						TransientPercent:  candSnap.UsedPercent,
						RecoveredPercent:  w.UsedPercent,
						PreResetsAt:       preSnap.ResetsAt,
						TransientResetsAt: candSnap.ResetsAt,
						RecoveredResetsAt: w.ResetsAt,
						FirstSeenAt:       pr.FirstSeenAt,
						DetectedAt:        curr.Timestamp,
						HysteresisSecs:    curr.Timestamp.Sub(pr.FirstSeenAt).Seconds(),
						PollsObserved:     pr.ConfirmCount + 1,
						Detail: fmt.Sprintf("phantom reset on %s %.0f%% -> %.0f%% reverted to %.0f%% after %.0fs",
							key, preSnap.UsedPercent, candSnap.UsedPercent, w.UsedPercent, curr.Timestamp.Sub(pr.FirstSeenAt).Seconds()),
					})
					delete(t.state.PendingResets, seriesKey)
					delta := w.UsedPercent - preSnap.UsedPercent
					roll := resetsAtRebase(preSnap.ResetsAt, w.ResetsAt, curr.Timestamp.Sub(preSnap.Timestamp))
					if delta != 0 || roll {
						out = append(out, &EdgeRecord{
							Plan:                plan.ID,
							EdgeID:              fmt.Sprintf("edge-%s-%s-%d-%.0f-to-%.0f", plan.ID, key, curr.Timestamp.Unix(), preSnap.UsedPercent, w.UsedPercent),
							FromPercent:         preSnap.UsedPercent,
							ToPercent:           w.UsedPercent,
							DeltaPercent:        delta,
							IsReset:             delta < 0,
							StartTime:           preSnap.Timestamp,
							EndTime:             curr.Timestamp,
							DurationSecs:        curr.Timestamp.Sub(preSnap.Timestamp).Seconds(),
							WindowMinutes:       w.WindowMinutes,
							ResetsAt:            w.ResetsAt,
							Source:              curr.Source,
							WindowRoll:          roll,
							HeadlineWindowLabel: w.Label,
							WindowSeries:        true,
						})
					}
					continue
				}
				pr.ConfirmCount++
				pr.LastSeenAt = curr.Timestamp
				if t.isResetConfirmed(pr, curr.Timestamp) {
					delta := candSnap.UsedPercent - preSnap.UsedPercent
					roll := resetsAtRebase(preSnap.ResetsAt, candSnap.ResetsAt, candSnap.Timestamp.Sub(preSnap.Timestamp))
					out = append(out, &EdgeRecord{
						Plan:                plan.ID,
						EdgeID:              fmt.Sprintf("edge-%s-%s-%d-%.0f-to-%.0f", plan.ID, key, candSnap.Timestamp.Unix(), preSnap.UsedPercent, candSnap.UsedPercent),
						FromPercent:         preSnap.UsedPercent,
						ToPercent:           candSnap.UsedPercent,
						DeltaPercent:        delta,
						IsReset:             delta < 0,
						StartTime:           preSnap.Timestamp,
						EndTime:             candSnap.Timestamp,
						DurationSecs:        candSnap.Timestamp.Sub(preSnap.Timestamp).Seconds(),
						WindowMinutes:       w.WindowMinutes,
						ResetsAt:            candSnap.ResetsAt,
						Source:              candSnap.Source,
						WindowRoll:          roll,
						HeadlineWindowLabel: w.Label,
						WindowSeries:        true,
					})
					delete(t.state.PendingResets, seriesKey)
					if w.UsedPercent != candSnap.UsedPercent {
						bDelta := w.UsedPercent - candSnap.UsedPercent
						bRoll := resetsAtRebase(candSnap.ResetsAt, w.ResetsAt, curr.Timestamp.Sub(candSnap.Timestamp))
						out = append(out, &EdgeRecord{
							Plan:                plan.ID,
							EdgeID:              fmt.Sprintf("edge-%s-%s-%d-%.0f-to-%.0f", plan.ID, key, curr.Timestamp.Unix(), candSnap.UsedPercent, w.UsedPercent),
							FromPercent:         candSnap.UsedPercent,
							ToPercent:           w.UsedPercent,
							DeltaPercent:        bDelta,
							IsReset:             bDelta < 0,
							StartTime:           candSnap.Timestamp,
							EndTime:             curr.Timestamp,
							DurationSecs:        curr.Timestamp.Sub(candSnap.Timestamp).Seconds(),
							WindowMinutes:       w.WindowMinutes,
							ResetsAt:            w.ResetsAt,
							Source:              curr.Source,
							WindowRoll:          bRoll,
							HeadlineWindowLabel: w.Label,
							WindowSeries:        true,
						})
					}
				}
				continue
			}
		}
		if !ok {
			continue
		}
		delta := w.UsedPercent - pw.UsedPercent
		roll := resetsAtRebase(pw.ResetsAt, w.ResetsAt, curr.Timestamp.Sub(prev.Timestamp))
		if delta == 0 && !roll {
			continue
		}
		if delta < 0 && t.hysteresisEnabled() && t.state != nil {
			if t.state.PendingResets == nil {
				t.state.PendingResets = make(map[string]*PendingResetState)
			}
			t.state.PendingResets[seriesKey] = &PendingResetState{
				Plan:      plan.ID,
				WindowKey: key,
				PreResetSnapshot: &QuotaSnapshot{
					Plan:                plan.ID,
					Timestamp:           prev.Timestamp,
					UsedPercent:         pw.UsedPercent,
					WindowMinutes:       pw.WindowMinutes,
					ResetsAt:            pw.ResetsAt,
					Source:              prev.Source,
					HeadlineWindowLabel: pw.Label,
				},
				CandidateSnapshot: &QuotaSnapshot{
					Plan:                plan.ID,
					Timestamp:           curr.Timestamp,
					UsedPercent:         w.UsedPercent,
					WindowMinutes:       w.WindowMinutes,
					ResetsAt:            w.ResetsAt,
					Source:              curr.Source,
					HeadlineWindowLabel: w.Label,
				},
				FirstSeenAt:  curr.Timestamp,
				LastSeenAt:   curr.Timestamp,
				ConfirmCount: 1,
			}
			continue
		}
		out = append(out, &EdgeRecord{
			Plan:                plan.ID,
			EdgeID:              fmt.Sprintf("edge-%s-%s-%d-%.0f-to-%.0f", plan.ID, windowSeriesKey(w.Label, w.WindowMinutes), curr.Timestamp.Unix(), pw.UsedPercent, w.UsedPercent),
			FromPercent:         pw.UsedPercent,
			ToPercent:           w.UsedPercent,
			DeltaPercent:        delta,
			IsReset:             delta < 0,
			StartTime:           prev.Timestamp,
			EndTime:             curr.Timestamp,
			DurationSecs:        curr.Timestamp.Sub(prev.Timestamp).Seconds(),
			WindowMinutes:       w.WindowMinutes,
			ResetsAt:            w.ResetsAt,
			Source:              curr.Source,
			WindowRoll:          roll,
			HeadlineWindowLabel: w.Label,
			WindowSeries:        true,
		})
	}
	return out
}

// attributeEdgeWindow computes the token attribution for a quota edge window
// [start, end]: the edge-level TokenBreakdown and the per-model split, grouped
// by model. It is the single attribution implementation shared by live
// recording (Tracker.createEdge) and historical backfill (BackfillEdges), so
// both apply the identical plan-matching and list-cost rules and the per-model
// entries always sum to the edge total. A nil session index or a non-burn edge
// (a reset or a window switch) yields (nil, nil): a re-based or re-measured
// percent is not burn, and a window with no matching turn is nil rather than a
// zero-valued breakdown, so callers can distinguish "no evidence" from a
// measured zero.
func attributeEdgeWindow(sc *SessionCache, plan *Plan, planID string, nonBurn bool, start, end time.Time) (*TokenBreakdown, map[string]EdgeModelStats) {
	if sc == nil || nonBurn {
		return nil, nil
	}
	tokens := sc.AggregateInterval(planID, start, end, plan)
	models := aggregateModelsByInterval(sc, planID, start, end, plan)
	if len(models) == 0 {
		models = nil
	}
	return tokens, models
}

// edgeWindowStart returns the start of the token-attribution window for a live
// edge that ends at curr.Timestamp, reading the plan's previous RECORDED edge
// from state.LastEdgeTimes and delegating the rule to resolveEdgeWindowStart.
func (t *Tracker) edgeWindowStart(planID string, prev, curr *QuotaSnapshot, windowRoll bool) time.Time {
	var prevEdgeEnd time.Time
	hasPrevEdge := false
	if t.state != nil {
		if last, ok := t.state.LastEdgeTimes[planID]; ok && !last.IsZero() {
			prevEdgeEnd = last
			hasPrevEdge = true
		}
	}
	return resolveEdgeWindowStart(prevEdgeEnd, hasPrevEdge, windowRoll, curr.ResetsAt, curr.WindowMinutes, prev.Timestamp)
}

// resolveEdgeWindowStart returns the start of the token-attribution window for
// an edge. It is the single edge-to-edge rule shared by live recording
// (Tracker.edgeWindowStart) and historical backfill (BackfillEdges). The window
// begins at the plan's previous RECORDED edge end (prevEdgeEnd) and a
// resets_at re-base (windowRoll) re-bases it, so chained steps each cover the
// burn between them rather than only the last poll, yet usage from an earlier
// window is never pulled across the boundary. When there is no prior recorded
// edge for the window, or the window re-based, the start falls back to
// resetsAt minus windowMinutes when both are known, else fallback (the previous
// poll timestamp live, or the edge's own recorded start during backfill). Reset
// edges never reach here — their attribution is guarded off — preserving the
// reset boundary. A prevEdgeEnd that predates the current window start (a long
// flat stretch, or a sliding window whose reset drifted without re-basing) is
// clamped to that window start so stale usage is never attributed.
func resolveEdgeWindowStart(prevEdgeEnd time.Time, hasPrevEdge, windowRoll bool, resetsAt *time.Time, windowMinutes int, fallback time.Time) time.Time {
	var derived time.Time
	if resetsAt != nil && windowMinutes > 0 {
		derived = resetsAt.Add(-time.Duration(windowMinutes) * time.Minute)
	}
	if hasPrevEdge && !windowRoll && !prevEdgeEnd.IsZero() {
		if !derived.IsZero() && prevEdgeEnd.Before(derived) {
			return derived
		}
		return prevEdgeEnd
	}
	if !derived.IsZero() {
		return derived
	}
	return fallback
}

// MarkWindowRolls reconstructs window rollovers from an edge list: an edge
// whose resets_at re-based relative to its same-plan neighbor. It both sets a
// marker the record-time pass predates and clears one a record-time
// second-scale sliding-window drift produced (resetsAtRebase), so a drift is
// never read as non-burn. Re-deriving outranks the recorded marker for the
// same reason it does in CheckEdgesContinuity: it is the producer's own
// predicate, and every recorded marker in the live log predates it, so a
// marker whose resets_at pair merely slides is a legacy false positive. The
// recorded marker decides only where the pair carries no resets_at to compare,
// since nothing can re-derive it then. Neighbors are paired per plan so
// mixed-plan lists never misalign windows across plans.
//
// The walk only means anything newest-first, so the function normalizes its own
// input instead of trusting the caller: replaying the log oldest-first pairs
// each edge with the wrong neighbor and silently reports a different total
// (1583.0 instead of the production 1327.0 at snapshot 8c8446b7). Sorting a
// copy by end time descending restores that order without reordering the
// caller's slice; canonicalized logs carry one edge per plan per instant, so
// the order is unique.
func MarkWindowRolls(edges []*EdgeRecord) {
	ordered := make([]*EdgeRecord, 0, len(edges))
	for _, e := range edges {
		if e != nil {
			ordered = append(ordered, e)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].EndTime.After(ordered[j].EndTime)
	})
	newerByPlan := map[string]*EdgeRecord{}
	for _, e := range ordered {
		planID := NormalizePlanID(e.Plan)
		if prev, ok := newerByPlan[planID]; ok {
			prev.WindowRoll = windowRestartBetween(e, prev)
		}
		newerByPlan[planID] = e
	}
}

// aggregateModelsByInterval groups session-cache turns matching planID within
// [start, end] by model. Matching and list-cost rules mirror
// SessionCache.AggregateInterval exactly so the per-model entries sum to the
// edge-level Tokens breakdown recorded alongside them. A nil plan applies the
// zero rate card so callers without a registry entry still get the split.
func aggregateModelsByInterval(sc *SessionCache, planID string, start, end time.Time, plan *Plan) map[string]EdgeModelStats {
	out := make(map[string]EdgeModelStats)
	if sc == nil {
		return out
	}
	for _, st := range sc.AllTurns() {
		turn := st.Turn
		if turn == nil {
			continue
		}
		if turn.Timestamp.Before(start) || turn.Timestamp.After(end) {
			continue
		}

		if !matchPlanTurn(planID, turn.Provider, turn.Model) {
			continue
		}

		stats := out[turn.Model]
		stats.Calls++
		stats.UncachedInput += turn.Input
		stats.CachedInput += turn.CacheRead
		stats.Output += turn.Output
		stats.Reasoning += turn.Reasoning
		stats.TotalTokens += turn.Input + turn.CacheRead + turn.Output

		rate := RateCard{}
		if plan != nil {
			rate = plan.DefaultRates
			if custom, ok := plan.ModelRates[turn.Model]; ok {
				rate = custom
			}
		}
		stats.ListCost += (float64(turn.Input) * rate.InputPerMillion / 1e6) +
			(float64(turn.CacheRead) * rate.CachedPerMillion / 1e6) +
			(float64(turn.Output) * rate.OutputPerMillion / 1e6)
		out[turn.Model] = stats
	}
	return out
}

func (t *Tracker) appendTelemetry(snap *QuotaSnapshot) error {
	if snap.BuildVersion == "" {
		snap.BuildVersion = buildinfo.Version()
	}
	data, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.telemetryLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

func (t *Tracker) appendEdge(edge *EdgeRecord) error {
	data, err := json.Marshal(edge)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.edgesLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ReadEdges returns recorded edges from quota_edges.jsonl, newest first. Plan
// ids are normalized to their registered id (e.g. legacy muse-code rows read as
// metamuse-coder) so a split identity reads as one continuous series; a
// same-instant collision of two aliases is resolved deterministically (see
// preferPlanID). The filter accepts any alias.
func (t *Tracker) ReadEdges(limit int, planFilter string) ([]*EdgeRecord, error) {
	return ReadEdgesFile(t.edgesLog, limit, planFilter)
}

// ReadEdgesFile reads recorded edges from edgesLogPath, newest first, without
// requiring a Tracker instance.
func ReadEdgesFile(edgesLogPath string, limit int, planFilter string) ([]*EdgeRecord, error) {
	f, err := os.Open(edgesLogPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	planFilter = NormalizePlanID(planFilter)

	var edges []*EdgeRecord
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var edge EdgeRecord
		if err := json.Unmarshal(scanner.Bytes(), &edge); err == nil {
			if planFilter == "" || NormalizePlanID(edge.Plan) == planFilter {
				edges = append(edges, &edge)
			}
		}
	}

	edges = canonicalizeEdgePlan(edges)

	// Reverse to newest first
	for i, j := 0, len(edges)-1; i < j; i, j = i+1, j-1 {
		edges[i], edges[j] = edges[j], edges[i]
	}

	if limit > 0 && len(edges) > limit {
		edges = edges[:limit]
	}

	return edges, nil
}

// CurrentSnapshots returns the latest snapshot reading for each active plan,
// normalized onto registered plan ids (aliases collapse, newest wins).
func (t *Tracker) CurrentSnapshots() map[string]*QuotaSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()

	return CanonicalSnapshotMap(t.state.LastSnapshots)
}

// DbDir returns the active database and telemetry directory.
func (t *Tracker) DbDir() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.durableDir
}

// DurableDir returns the active database and telemetry directory.
func (t *Tracker) DurableDir() string {
	return t.DbDir()
}

// TelemetryLogPath returns the path to the telemetry log file.
func (t *Tracker) TelemetryLogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.telemetryLog
}

// EdgesLogPath returns the path to the edges JSONL log file.
func (t *Tracker) EdgesLogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.edgesLog
}

// SentinelsLogPath returns the path to the continuity sentinels JSONL log file.
func (t *Tracker) SentinelsLogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sentinelsLog
}

// SetResetHysteresis configures the confirmation hysteresis thresholds used
// before committing a permanent reset edge. Zero or 1 polls with zero window
// disables hysteresis.
func (t *Tracker) SetResetHysteresis(minPolls int, minWindow time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.resetConfirmPolls = minPolls
	t.resetConfirmWindow = minWindow
}

func (t *Tracker) hysteresisEnabled() bool {
	return t.resetConfirmPolls > 1 || t.resetConfirmWindow > 0
}

func (t *Tracker) isResetConfirmed(pr *PendingResetState, now time.Time) bool {
	if pr == nil {
		return false
	}
	polls := t.resetConfirmPolls
	if polls <= 0 {
		polls = 1
	}
	return pr.ConfirmCount >= polls && now.Sub(pr.FirstSeenAt) >= t.resetConfirmWindow
}

func (t *Tracker) appendSentinel(ev *ContinuitySentinelEvent) error {
	if ev == nil || t.sentinelsLog == "" {
		return nil
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.sentinelsLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// ReadSentinels reads recorded continuity sentinel events, optionally filtered
// by canonical plan ID and capped by limit (<=0 returns all).
func (t *Tracker) ReadSentinels(limit int, planFilter string) ([]*ContinuitySentinelEvent, error) {
	t.mu.Lock()
	path := t.sentinelsLog
	t.mu.Unlock()
	events, err := ReadContinuitySentinelsFile(path)
	if err != nil {
		return nil, err
	}
	if planFilter != "" {
		want := NormalizePlanID(planFilter)
		filtered := make([]*ContinuitySentinelEvent, 0, len(events))
		for _, ev := range events {
			if NormalizePlanID(ev.Plan) == want {
				filtered = append(filtered, ev)
			}
		}
		events = filtered
	}
	if limit > 0 && len(events) > limit {
		events = events[len(events)-limit:]
	}
	return events, nil
}

// Registry returns the tracker's configured plan registry.
func (t *Tracker) Registry() *Registry {
	return t.registry
}

// Prober returns the tracker's prober instance.
func (t *Tracker) Prober() Prober {
	return t.prober
}

// SessionIndex returns the session cache index.
func (t *Tracker) SessionIndex() *SessionCache {
	return t.sessionIndex
}

// unmarshalTrackerState decodes a quota_state.json document and drops any
// persisted row that is not a reading from its comparison base (see
// IsQuotaReading). State is written only from real readings since the sentinel
// fix, but a file written before it can still hold one (live:
// anthropic-claude's glyph row), and seeding that would fabricate one more
// 0->X edge on the first real reading after deploy. The same holds for a row
// with no window identity: a file written before that guard can hold one (live:
// the Muse Code "Power Usage" 0% row).
func unmarshalTrackerState(data []byte, state *TrackerState) error {
	if err := json.Unmarshal(data, state); err != nil {
		return err
	}
	if state.LastSnapshots == nil {
		state.LastSnapshots = make(map[string]*QuotaSnapshot)
	}
	if state.LastEdgeTimes == nil {
		state.LastEdgeTimes = make(map[string]time.Time)
	}
	if state.PendingResets == nil {
		state.PendingResets = make(map[string]*PendingResetState)
	}
	for plan, snap := range state.LastSnapshots {
		if !IsQuotaReading(snap) {
			delete(state.LastSnapshots, plan)
		}
	}
	return nil
}
