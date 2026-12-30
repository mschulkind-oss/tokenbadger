package quota

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Per-plan probe health surfacing.
//
// A plan whose probe breaks while the daemon keeps ticking (other plans still
// record fresh telemetry) used to stay invisible: doctor/UI only saw the
// healthy plans, and the failure survived only as tick_skip rows in
// quota_gaps.jsonl / quota_probe_debug.jsonl. ComputePlanHealth classifies
// every known plan from the durable files the watcher already writes (state
// last snapshots, gap markers, debug log) so that hole fails loudly.
//
// Failing threshold: PlanHealthFailAfter = 15m = 3x DefaultTelemetryGapThreshold
// (5m), the same 3x multiple StaleSnapshotMultiple applies to the poll
// interval. A plan is FAILING only while ticks are proceeding (some plan's
// telemetry is fresh): it then has probe-failure markers and/or no successful
// telemetry for >15m. When nothing is fresh the daemon itself is stopped and
// stale plans report "stale", never "failing", so a stopped daemon does not
// misreport per-plan breakage.
const (
	PlanHealthOK      = "ok"
	PlanHealthFailing = "failing"
	PlanHealthStale   = "stale"

	// PlanHealthFailAfter is the age beyond which missing successful
	// telemetry marks a plan failing (while ticks proceed) or stale
	// (while nothing is fresh). 15m = 3x the 5m telemetry-gap threshold.
	PlanHealthFailAfter = 15 * time.Minute

	// maxPlanHealthErrorChars caps the surfaced error text after redaction
	// so a pathological probe message cannot bloat the API/doctor output.
	maxPlanHealthErrorChars = 300

	// probeWarningGlyph is the ai-usagebar no-reading marker: when a probe
	// cannot produce a quota reading (a config or credentials error) the
	// tool emits this glyph as the row's text instead of a percentage, so a
	// telemetry row carrying it is a probe-failure sentinel, never a real
	// reading. See docs/reference/host-layout-and-quota-pipeline.md (the
	// 2026-10-16 metamuse outage: "each used_percent 0 with the warning
	// glyph"); the same glyph is the doctor/UI warning icon.
	probeWarningGlyph = "\u26a0" // ⚠

	// MaxWindowSeriesPoints bounds each per-window percent series returned
	// for plotting. Longer histories are decimated by stride (every Nth
	// point) with the newest point always kept.
	MaxWindowSeriesPoints = 500
)

// PlanHealth is the additive per-plan health block: status ok|failing|stale
// plus the last successful telemetry instant, its age, and the redacted
// truncated probe error when failing.
type PlanHealth struct {
	Plan string `json:"plan"`
	// Status is "ok" (fresh successful telemetry), "failing" (ticks proceed
	// but this plan has failure markers and/or no successful reading for
	// longer than PlanHealthFailAfter), or "stale" (nothing fresh anywhere;
	// the daemon itself, not this plan, needs attention).
	Status string `json:"status"`
	// LastTelemetryAt is the RFC3339 UTC instant of the plan's newest
	// telemetry row received, INCLUDING probe-failure sentinels: freshness
	// and "data as of" legitimately depend on it. It comes from the telemetry
	// record (LatestRows), not from TrackerState.LastSnapshots, which holds the
	// last REAL reading and is the edge comparison base. null when the plan has
	// no row at all. Use LastSuccessfulAt, never this, to claim a reading
	// succeeded.
	LastTelemetryAt *time.Time `json:"last_telemetry_at,omitempty"`
	// LastSuccessfulAt is the RFC3339 UTC instant of the plan's newest
	// telemetry row that is a real reading (see IsQuotaReading); it equals
	// LastTelemetryAt for a healthy plan and lags it when a failed tick or a
	// bare percent with no window identity wrote the newest row. null when the
	// plan never reported a successful reading.
	LastSuccessfulAt *time.Time `json:"last_success_at,omitempty"`
	// LastError is the redacted, truncated text of the most recent
	// probe-failure marker for the plan; empty when there is none.
	LastError string `json:"last_error,omitempty"`
	// AgeSecs is now-LastTelemetryAt at computation time, clamped at 0;
	// null exactly when LastTelemetryAt is null. It is data recency, not
	// reading success.
	AgeSecs *float64 `json:"age_secs,omitempty"`
	// SuccessAgeSecs is now-LastSuccessfulAt at computation time, clamped at
	// 0; null exactly when LastSuccessfulAt is null.
	SuccessAgeSecs *float64 `json:"success_age_secs,omitempty"`
}

// IsProbeFailureSnapshot reports whether a telemetry row is a probe-failure
// sentinel rather than a real reading: its raw_text is the ai-usagebar warning
// glyph, which the probe emits in place of a quota reading when it cannot read
// the source (config/credentials errors). A plan's newest row can be such a
// sentinel while its last real reading is older, so any consumer that claims a
// reading succeeded must use LastSuccessfulAt, not LastTelemetryAt.
func IsProbeFailureSnapshot(snap *QuotaSnapshot) bool {
	if snap == nil || snap.Timestamp.IsZero() {
		return false
	}
	return strings.TrimSpace(snap.RawText) == probeWarningGlyph
}

// HasWindowIdentity reports whether a snapshot says WHICH quota window its
// used_percent measures: it reports at least one window that carries a
// percent measurement (a percent-less window's UsedPercent zero value is not
// a measurement), a reset instant, a headline window label or length, or a
// monetary reading (balance/used/limit
// USD). The test is field PRESENCE, never the value, so a plan that genuinely
// reports 0% carries its window and stays a reading (live: antigravity's 0%
// with 8 windows, deepseek's 0% rows with balance_usd). A row with none of
// these carries a bare percent whose window is unknown -- the shape of the
// 2026-10-13 "Muse Code Power Usage" zero run and the 2026-10-13T03:46:49Z
// openai-codex burst (30/31/35 within 1.6ms) -- so it cannot be a comparison
// base: comparing it to a windowed reading measures a window change, not burn.
func HasWindowIdentity(snap *QuotaSnapshot) bool {
	if snap == nil {
		return false
	}
	if anyWindowReportsPercent(snap.Windows) || snap.ResetsAt != nil {
		return true
	}
	if snap.BalanceUSD != nil || snap.UsedUSD != nil || snap.LimitUSD != nil {
		return true
	}
	return snap.WindowMinutes != 0 || strings.TrimSpace(snap.HeadlineWindowLabel) != ""
}

// IsQuotaReading reports whether a telemetry row is a real quota reading: not a
// probe-failure sentinel (see IsProbeFailureSnapshot) and carrying a window
// identity (see HasWindowIdentity). Both halves are reported-vs-absent tests,
// so a genuine 0% reading stays a reading. It is the predicate the ingest
// funnel uses to decide whether a row may become the edge comparison base.
func IsQuotaReading(snap *QuotaSnapshot) bool {
	return !IsProbeFailureSnapshot(snap) && HasWindowIdentity(snap)
}

// ComputePlanHealth classifies plans from already-durable evidence. latest
// maps plan -> newest telemetry row (LatestRows; sentinels included, absent
// when the plan has no row); lastSuccess maps plan -> newest real reading
// instant (LastSuccessfulReadings, or nil when the caller has no telemetry
// scan); gaps
// carries tick_skip/restart markers; debug carries probe attempt records.
// Only tick_skip gaps and unsuccessful debug attempts count as failure
// markers; only markers newer than PlanHealthFailAfter count as recent. Status
// is judged on the last SUCCESSFUL reading, so a fresh sentinel row never makes
// a plan look ok.
func ComputePlanHealth(now time.Time, plans []string, latest map[string]*QuotaSnapshot, lastSuccess map[string]time.Time, gaps []*CollectionGap, debug []*ProbeDebugRecord) []PlanHealth {
	// Normalize plan identity first: aliases (muse-code/muse) collapse onto
	// the registered id so one subscription never yields two health entries.
	latest = CanonicalSnapshotMap(latest)

	// Ticks proceeding is judged on the newest row per plan, sentinel or not:
	// a sentinel row still proves the daemon ran a tick for this plan. Per-plan
	// status, below, is judged on the last SUCCESSFUL reading instead.
	freshAny := false
	for _, snap := range latest {
		if snap == nil || snap.Timestamp.IsZero() {
			continue
		}
		if age := now.Sub(snap.Timestamp); age <= PlanHealthFailAfter {
			freshAny = true
		}
	}

	// Canonicalize and merge the caller's last-success instants, keeping the
	// newest per registered plan so an alias and its registered id never split
	// one subscription's history.
	successByPlan := map[string]time.Time{}
	for plan, at := range lastSuccess {
		if at.IsZero() {
			continue
		}
		c := NormalizePlanID(plan)
		if c == "" {
			continue
		}
		if prev, ok := successByPlan[c]; !ok || at.After(prev) {
			successByPlan[c] = at
		}
	}

	type marker struct {
		at  time.Time
		err string
	}
	markers := map[string][]marker{}
	since := now.Add(-PlanHealthFailAfter)
	for _, g := range gaps {
		if g == nil || g.Kind != GapKindTickSkip {
			continue
		}
		if g.Timestamp.Before(since) || g.Timestamp.After(now) {
			continue
		}
		plan := NormalizePlanID(g.Plan)
		markers[plan] = append(markers[plan], marker{at: g.Timestamp, err: g.Reason})
	}
	for _, d := range debug {
		if d == nil || d.Success {
			continue
		}
		if d.Timestamp.Before(since) || d.Timestamp.After(now) {
			continue
		}
		// Attempt records name the plan directly; bulk records without a
		// plan name them via PlansMissing. Attribute both, so a bulk
		// ai-usagebar failure (exit 2 shapes the metamuse outage took)
		// marks the plans it failed to return. The failure text combines
		// the exec/parse error with the stored stderr so the schema error
		// is surfaced, not just "exit status 2".
		errText := probeFailureText(d.Error, d.Stderr)
		if d.Plan != "" {
			p := NormalizePlanID(d.Plan)
			markers[p] = append(markers[p], marker{at: d.Timestamp, err: errText})
			continue
		}
		for _, p := range d.PlansMissing {
			p = NormalizePlanID(p)
			markers[p] = append(markers[p], marker{at: d.Timestamp, err: errText})
		}
	}

	// Canonicalize and dedupe the plan list so an alias and its registered id
	// never produce two entries for one subscription.
	var ordered []string
	seen := make(map[string]struct{}, len(plans))
	for _, p := range plans {
		c := NormalizePlanID(p)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		ordered = append(ordered, c)
	}
	sort.Strings(ordered)
	out := make([]PlanHealth, 0, len(ordered))
	for _, plan := range ordered {
		ms := markers[plan]
		snap := latest[plan]
		// No evidence of any kind (never reported, never failed): the plan
		// is not tracked here (disabled or pending first poll), so it stays
		// absent rather than misreporting as broken. A configured-but-broken
		// plan always leaves markers on the first tick and then appears.
		if (snap == nil || snap.Timestamp.IsZero()) && len(ms) == 0 {
			continue
		}
		ph := PlanHealth{Plan: plan, Status: PlanHealthOK}
		if snap := latest[plan]; snap != nil && !snap.Timestamp.IsZero() {
			ts := snap.Timestamp.UTC()
			if ts.After(now) {
				ts = now.UTC()
			}
			ph.LastTelemetryAt = &ts
			age := now.Sub(ts).Seconds()
			if age < 0 {
				age = 0
			}
			ph.AgeSecs = &age
		}
		// Last successful reading: the newest row that is a real reading,
		// preferring the newest row itself when it is one, else the
		// telemetry-derived newest success. A plan whose rows are all
		// sentinels or bare percents keeps LastSuccessfulAt nil, never a
		// fabricated instant.
		var successAt time.Time
		hasSuccess := false
		if snap := latest[plan]; snap != nil && !snap.Timestamp.IsZero() && IsQuotaReading(snap) {
			successAt = snap.Timestamp.UTC()
			if successAt.After(now) {
				successAt = now.UTC()
			}
			hasSuccess = true
		}
		if at, ok := successByPlan[plan]; ok {
			if at.After(now) {
				at = now.UTC()
			}
			if !hasSuccess || at.After(successAt) {
				successAt = at
				hasSuccess = true
			}
		}
		if hasSuccess {
			ts := successAt.UTC()
			ph.LastSuccessfulAt = &ts
			age := now.Sub(ts).Seconds()
			if age < 0 {
				age = 0
			}
			ph.SuccessAgeSecs = &age
		}
		hasActiveFailure := false
		if len(ms) > 0 {
			sort.Slice(ms, func(i, j int) bool { return ms[i].at.After(ms[j].at) })
			if !hasSuccess || ms[0].at.After(successAt) {
				hasActiveFailure = true
				ph.LastError = truncateHealthError(redactForDebug(ms[0].err))
			}
		}
		// Status keys on the last SUCCESSFUL reading: a fresh sentinel row is
		// not a reading, so it cannot make a plan ok. missing = never a real
		// reading; expired = last real reading older than the fail threshold.
		missing := !hasSuccess
		expired := hasSuccess && now.Sub(successAt) > PlanHealthFailAfter
		switch {
		case hasActiveFailure && freshAny:
			ph.Status = PlanHealthFailing
		case (missing || expired) && freshAny:
			// Ticks proceed but this plan records no successful reading: a
			// silent hole, failing even without an explicit marker.
			ph.Status = PlanHealthFailing
		case missing || expired:
			ph.Status = PlanHealthStale
		default:
			ph.Status = PlanHealthOK
		}
		out = append(out, ph)
	}
	return out
}

// LastSuccessfulReadings returns the newest real reading instant per canonical
// plan id (see IsQuotaReading): aliases merge onto the registered id, and a
// newer probe-failure sentinel or bare percent with no window identity never
// counts as the last success. A missing file yields an empty map (pending first
// poll); malformed rows are skipped, never fatal.
//
// It is served from the shared telemetry scan cache (see TelemetryScanCache),
// keyed by the canonical (filepath.Clean) telemetry path: a cold read
// full-scans the file once and each later read only reads bytes appended since,
// so repeated Edges/doctor reads are cheap; scanLastSuccessfulReadings is the
// uncached reference.
func LastSuccessfulReadings(telemetryPath string) (map[string]time.Time, error) {
	return defaultTelemetryScanCache().LastSuccessfulReadings(telemetryPath)
}

// LatestRows returns the newest telemetry row per plan id, sentinel rows
// included: the record of when each plan was last HEARD FROM. It is the health
// recency source, so LastSnapshots can stay the last REAL reading (the edge
// comparison base) without losing the fact that a failed tick arrived. The
// returned snapshot carries the row's window-identity fields, so a consumer
// that asks whether it is a reading gets IsQuotaReading's answer. A plan with
// no row is absent (recency unknown); see TelemetryScanCache.LatestRows. It
// shares the scan with LastSuccessfulReadings.
func LatestRows(telemetryPath string) (map[string]*QuotaSnapshot, error) {
	return defaultTelemetryScanCache().LatestRows(telemetryPath)
}

// truncateHealthError shortens redacted error text to maxPlanHealthErrorChars
// with an explicit omission marker, so truncation is never mistaken for the
// full message.
func truncateHealthError(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxPlanHealthErrorChars {
		return s
	}
	return s[:maxPlanHealthErrorChars] + fmt.Sprintf("…[truncated: %d chars omitted]", len(s)-maxPlanHealthErrorChars)
}

// WindowLabelFor returns the human label for a quota window: the source
// label when the telemetry row reported one (e.g. "Session"), otherwise
// derived from the window length (300m -> "5h", 10080m -> "Weekly", other
// lengths -> "Nd"/"Nh"/"Nm"). A zero/unknown length is labeled honestly as
// "unknown window", never a fabricated duration.
func WindowLabelFor(windowMinutes int, sourceLabel string) string {
	if strings.TrimSpace(sourceLabel) != "" {
		return sourceLabel
	}
	switch windowMinutes {
	case 300:
		return "5h"
	case 10080:
		return "Weekly"
	case 0:
		return "unknown window"
	default:
		if windowMinutes%1440 == 0 {
			return fmt.Sprintf("%dd", windowMinutes/1440)
		}
		if windowMinutes%60 == 0 {
			return fmt.Sprintf("%dh", windowMinutes/60)
		}
		return fmt.Sprintf("%dm", windowMinutes)
	}
}

// WindowPoint is one telemetry-derived percent sample for plotting.
// ResetsAt names the window instance the sample was measured against when
// the row reported it; point pairs whose instance differs are a window
// re-base (a reset), never burn.
type WindowPoint struct {
	Timestamp   string     `json:"timestamp"`
	UsedPercent float64    `json:"used_percent"`
	ResetsAt    *time.Time `json:"resets_at,omitempty"`
}

// PlanWindowSeries is the telemetry-derived percent progression of one quota
// window over the requested range. SingleWindow is true when the telemetry
// rows carried no windows[] at all, so the series was synthesized from the
// snapshots' headline fields: the source genuinely reports one window, and
// WindowMinutes is that headline value (possibly 0/unknown, labeled
// honestly via WindowLabelFor).
type PlanWindowSeries struct {
	Group         string `json:"group,omitempty"`
	WindowMinutes int    `json:"window_minutes"`
	Label         string `json:"label"`
	SingleWindow  bool   `json:"single_window"`
	// ResetsAt names the window instance this series covers: the first reset
	// instant its rows reported. A (label, minutes) pool whose instant
	// genuinely re-bases between rows (antigravity Gemini 10080 alternation)
	// yields one series per instance so pool alternation cannot read as
	// spend; an instant that only slides with wall-clock time keeps one
	// series. Nil means the rows carried no per-window instant.
	ResetsAt *time.Time    `json:"resets_at,omitempty"`
	Points   []WindowPoint `json:"points"`
}

// WindowSeriesForPlan returns the distinct windows seen for plan with a
// percent series per window over [since, now]. The plan id is normalized to
// its registered id and rows for every alias of that plan (e.g.
// muse-code/metamuse-coder) merge into one series; a same-instant collision
// resolves deterministically (see preferPlanID). Histories longer than
// maxPoints per window are decimated by stride (every Nth point, oldest first)
// with the newest point always kept; maxPoints <= 0 selects
// MaxWindowSeriesPoints. Malformed rows are skipped, never fatal. A missing
// log yields no series (pending first poll).
//
// It is served from the shared telemetry scan cache (see TelemetryScanCache)
// so repeated Edges reads only read appended bytes; scanWindowSeriesForPlan
// is the uncached reference.
func WindowSeriesForPlan(telemetryPath, plan string, since time.Time, maxPoints int) ([]PlanWindowSeries, error) {
	return defaultTelemetryScanCache().WindowSeriesForPlan(telemetryPath, plan, since, maxPoints)
}

// ReadProbeDebugRecords returns probe debug rows from a
// quota_probe_debug.jsonl file, newest first, mirroring ReadGaps. A missing
// file yields no records (probing never ran, not an error).
func ReadProbeDebugRecords(path string, limit int, planFilter string) ([]*ProbeDebugRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	planFilter = NormalizePlanID(planFilter)

	var recs []*ProbeDebugRecord
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		var rec ProbeDebugRecord
		if err := json.Unmarshal(scanner.Bytes(), &rec); err != nil {
			continue
		}
		if rec.Plan != "" {
			rec.Plan = NormalizePlanID(rec.Plan)
		}
		if planFilter == "" || rec.Plan == planFilter || rec.Plan == "" {
			recs = append(recs, &rec)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(recs)-1; i < j; i, j = i+1, j-1 {
		recs[i], recs[j] = recs[j], recs[i]
	}
	if limit > 0 && len(recs) > limit {
		recs = recs[:limit]
	}
	return recs, nil
}

// ReadProbeDebug returns probe debug rows from the tracker's debug log,
// newest first.
func (t *Tracker) ReadProbeDebug(limit int, planFilter string) ([]*ProbeDebugRecord, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return ReadProbeDebugRecords(t.debugLog, limit, planFilter)
}

// knownHealthPlans unions every plan the tracker knows: registry plans plus
// any plan seen in snapshots, gaps, or debug records, so health covers plans
// the registry predates or no longer lists.
func knownHealthPlans(registryIDs []string, latest map[string]*QuotaSnapshot, gaps []*CollectionGap, debug []*ProbeDebugRecord) []string {
	set := map[string]struct{}{}
	for _, id := range registryIDs {
		if id != "" {
			set[id] = struct{}{}
		}
	}
	for plan := range latest {
		if plan != "" {
			set[plan] = struct{}{}
		}
	}
	for _, g := range gaps {
		if g != nil && g.Plan != "" {
			set[g.Plan] = struct{}{}
		}
	}
	for _, d := range debug {
		if d == nil {
			continue
		}
		if d.Plan != "" {
			set[d.Plan] = struct{}{}
		}
		for _, p := range d.PlansMissing {
			if p != "" {
				set[p] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for plan := range set {
		out = append(out, plan)
	}
	sort.Strings(out)
	return out
}

// PlanHealth classifies every plan the tracker knows, reading the telemetry
// log, gap markers, and debug log once each. It never probes: health is
// derived from evidence the watcher already wrote. Recency comes from the
// telemetry record (LatestRows) because LastSnapshots holds the last REAL
// reading only; both reads share one scan.
func (t *Tracker) PlanHealth(now time.Time) []PlanHealth {
	t.mu.Lock()
	defer t.mu.Unlock()
	var registryIDs []string
	if t.registry != nil {
		for _, p := range t.registry.List() {
			registryIDs = append(registryIDs, p.ID)
		}
	}
	since := now.Add(-PlanHealthFailAfter)
	latest, _ := LatestRows(t.telemetryLog)
	gaps, gapPlans, _ := readGapsForHealth(t.gapsLog, since)
	debug, debugPlans, _ := readProbeDebugForHealth(t.debugLog, since)
	lastSuccess, _ := LastSuccessfulReadings(t.telemetryLog)
	plans := knownHealthPlans(append(registryIDs, append(gapPlans, debugPlans...)...), latest, gaps, debug)
	return ComputePlanHealth(now, plans, latest, lastSuccess, gaps, debug)
}

// PlanHealthReport is PlanHealthForDir's additive companion: the per-plan
// health entries plus the known plans from the registry and durable evidence.
type PlanHealthReport struct {
	// Health is every known plan's health; a plan with no evidence is
	// absent (never reported, never failed).
	Health []PlanHealth
	// KnownPlans is the plan set the directory knows: the registry's enabled
	// plan ids plus the plan ids its evidence names, canonical and sorted.
	KnownPlans []string
	// Evidence is true when the directory holds any probe evidence (telemetry
	// rows, gap markers, probe-debug rows, or quota_state.json's last real
	// readings). With no evidence at all the daemon has not polled yet.
	Evidence bool
}

// PlanHealthReportForDir classifies every plan known in a durable directory from
// its quota_telemetry.jsonl, quota_gaps.jsonl, quota_probe_debug.jsonl, and
// quota_state.json files, plus the registry's enabled plans.
func PlanHealthReportForDir(durableDir string, now time.Time) PlanHealthReport {
	report := PlanHealthReport{}
	// Recency is the telemetry record; quota_state.json only fills in a plan
	// the log no longer names (a rotated log or a failed append), so a
	// sentinel-only run still looks like silence there.
	since := now.Add(-PlanHealthFailAfter)
	latest := latestRowsForHealth(durableDir)
	gaps, gapPlans, hasGaps := readGapsForHealth(durableDir+"/quota_gaps.jsonl", since)
	debug, debugPlans, hasDebug := readProbeDebugForHealth(durableDir+"/quota_probe_debug.jsonl", since)
	lastSuccess, _ := LastSuccessfulReadings(durableDir + "/quota_telemetry.jsonl")
	report.Evidence = len(latest) > 0 || hasGaps || hasDebug

	// The known set is the registry's ENABLED plans plus every plan the durable
	// evidence still names (a plan removed from the registry keeps its history
	// readable). Canonicalized so one subscription is never split across alias
	// spellings.
	reg, _ := NewRegistry(durableDir + "/quota_config.json")
	var registryIDs []string
	if reg != nil {
		for _, p := range reg.EnabledPlans() {
			registryIDs = append(registryIDs, p.ID)
		}
	}
	report.KnownPlans = canonicalPlanIDs(knownHealthPlans(append(registryIDs, append(gapPlans, debugPlans...)...), latest, gaps, debug))

	// Health is evaluated on the evidence-bearing plans only (as before): a
	// plan with no row of its own stays absent, so enabling one plan never
	// fails the others.
	evidencePlans := knownHealthPlans(append(gapPlans, debugPlans...), latest, gaps, debug)
	report.Health = ComputePlanHealth(now, evidencePlans, latest, lastSuccess, gaps, debug)
	return report
}

type probeDebugHealthRow struct {
	Timestamp    time.Time `json:"timestamp"`
	Plan         string    `json:"plan"`
	Success      bool      `json:"success"`
	Error        string    `json:"error"`
	Stderr       string    `json:"stderr"`
	PlansMissing []string  `json:"plans_missing"`
}

type probeDebugHealthCacheEntry struct {
	dev, ino  uint64
	mtime     int64
	offset    int64
	hasAny    bool
	seen      map[string]struct{}
	recent    []*ProbeDebugRecord
	maxTS     time.Time
	scanCount int
}

type gapsHealthCacheEntry struct {
	dev, ino  uint64
	mtime     int64
	offset    int64
	hasAny    bool
	seen      map[string]struct{}
	recent    []CollectionGap
	maxTS     time.Time
	scanCount int
}

type healthLogCache struct {
	mu    sync.Mutex
	debug map[string]*probeDebugHealthCacheEntry
	gaps  map[string]*gapsHealthCacheEntry
}

func newHealthLogCache() *healthLogCache {
	return &healthLogCache{
		debug: map[string]*probeDebugHealthCacheEntry{},
		gaps:  map[string]*gapsHealthCacheEntry{},
	}
}

var defaultHealthLogCache = newHealthLogCache()

const healthRecentPruneThreshold = 1024

func pruneHealthRecent[T any](items []T, keep func(T) bool) []T {
	kept := items[:0]
	for _, item := range items {
		if keep(item) {
			kept = append(kept, item)
		}
	}
	clear(items[len(kept):])
	if cap(items) > 2*healthRecentPruneThreshold && cap(items) > 2*len(kept) {
		shrunk := make([]T, len(kept))
		copy(shrunk, kept)
		return shrunk
	}
	return kept
}

// readLineReuse reads one '\n'-terminated (or EOF-terminated) line from r
// without allocating when the line fits in r's internal buffer.
func readLineReuse(r *bufio.Reader, scratch []byte) ([]byte, []byte, error) {
	frag, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return frag, scratch, err
	}
	scratch = append(scratch[:0], frag...)
	for err == bufio.ErrBufferFull {
		frag, err = r.ReadSlice('\n')
		scratch = append(scratch, frag...)
	}
	return scratch, scratch, err
}

// readProbeDebugForHealth incrementally scans quota_probe_debug.jsonl without
// retaining payload_full or unbounded history, keeping PlanHealthReportForDir
// O(appended bytes) on multi-gigabyte debug logs.
func readProbeDebugForHealth(path string, since time.Time) (recent []*ProbeDebugRecord, seenPlans []string, hasAny bool) {
	return defaultHealthLogCache.readProbeDebug(path, since)
}

func (c *healthLogCache) readProbeDebug(path string, since time.Time) (recent []*ProbeDebugRecord, seenPlans []string, hasAny bool) {
	path = filepath.Clean(path)
	dev, ino, size, mtime, ok := telemetryFileIdentity(path)
	if !ok {
		return nil, nil, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.debug[path]
	reset := e == nil || e.dev != dev || e.ino != ino || size < e.offset || (size == e.offset && e.mtime != 0 && mtime != e.mtime)
	if !reset && size > e.offset && e.offset > 0 && !newlineBefore(path, e.offset) {
		reset = true
	}
	if reset {
		e = &probeDebugHealthCacheEntry{seen: map[string]struct{}{}}
		c.debug[path] = e
	}

	if size > e.offset || reset {
		f, err := os.Open(path)
		if err != nil {
			delete(c.debug, path)
			return nil, nil, false
		}
		if e.offset > 0 {
			if _, err := f.Seek(e.offset, io.SeekStart); err != nil {
				f.Close()
				delete(c.debug, path)
				return nil, nil, false
			}
		}
		e.scanCount++
		r := bufio.NewReaderSize(f, 1<<20)
		var scratch []byte
		pos := e.offset
		nextPrune := 2 * healthRecentPruneThreshold
		for {
			var line []byte
			line, scratch, err = readLineReuse(r, scratch)
			if len(line) > 0 && (line[len(line)-1] == '\n' || err == io.EOF) {
				var row probeDebugHealthRow
				if json.Unmarshal(line, &row) == nil {
					e.hasAny = true
					plan := NormalizePlanID(row.Plan)
					if plan != "" {
						e.seen[plan] = struct{}{}
					}
					for _, p := range row.PlansMissing {
						if np := NormalizePlanID(p); np != "" {
							e.seen[np] = struct{}{}
						}
					}
					if row.Timestamp.After(e.maxTS) {
						e.maxTS = row.Timestamp
					}
					if !row.Success {
						e.recent = append(e.recent, &ProbeDebugRecord{
							Timestamp:    row.Timestamp,
							Plan:         plan,
							Success:      false,
							Error:        row.Error,
							Stderr:       row.Stderr,
							PlansMissing: row.PlansMissing,
						})
						if len(e.recent) >= nextPrune && !e.maxTS.IsZero() {
							cutoff := e.maxTS.Add(-2 * PlanHealthFailAfter)
							e.recent = pruneHealthRecent(e.recent, func(rec *ProbeDebugRecord) bool {
								return !rec.Timestamp.Before(cutoff)
							})
							if len(e.recent) >= nextPrune {
								nextPrune = len(e.recent) + healthRecentPruneThreshold
							}
						}
					}
				}
				pos += int64(len(line))
			}
			if err != nil {
				if err == io.EOF {
					break
				}
				f.Close()
				delete(c.debug, path)
				return nil, nil, false
			}
		}
		f.Close()
		e.offset = pos
		e.dev, e.ino, e.mtime = dev, ino, mtime
		if len(e.recent) > healthRecentPruneThreshold && !e.maxTS.IsZero() {
			cutoff := e.maxTS.Add(-2 * PlanHealthFailAfter)
			e.recent = pruneHealthRecent(e.recent, func(rec *ProbeDebugRecord) bool {
				return !rec.Timestamp.Before(cutoff)
			})
		}
	}

	for _, rec := range e.recent {
		if !rec.Timestamp.Before(since) {
			cp := *rec
			recent = append(recent, &cp)
		}
	}
	seenPlans = make([]string, 0, len(e.seen))
	for p := range e.seen {
		seenPlans = append(seenPlans, p)
	}
	sort.Strings(seenPlans)
	return recent, seenPlans, e.hasAny
}

// readGapsForHealth incrementally scans quota_gaps.jsonl and retains only
// recent tick_skip markers while tracking all plan names seen in the log.
func readGapsForHealth(path string, since time.Time) (recent []*CollectionGap, seenPlans []string, hasAny bool) {
	return defaultHealthLogCache.readGaps(path, since)
}

func (c *healthLogCache) readGaps(path string, since time.Time) (recent []*CollectionGap, seenPlans []string, hasAny bool) {
	path = filepath.Clean(path)
	dev, ino, size, mtime, ok := telemetryFileIdentity(path)
	if !ok {
		return nil, nil, false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	e := c.gaps[path]
	reset := e == nil || e.dev != dev || e.ino != ino || size < e.offset || (size == e.offset && e.mtime != 0 && mtime != e.mtime)
	if !reset && size > e.offset && e.offset > 0 && !newlineBefore(path, e.offset) {
		reset = true
	}
	if reset {
		e = &gapsHealthCacheEntry{seen: map[string]struct{}{}}
		c.gaps[path] = e
	}

	if size > e.offset || reset {
		f, err := os.Open(path)
		if err != nil {
			delete(c.gaps, path)
			return nil, nil, false
		}
		if e.offset > 0 {
			if _, err := f.Seek(e.offset, io.SeekStart); err != nil {
				f.Close()
				delete(c.gaps, path)
				return nil, nil, false
			}
		}
		e.scanCount++
		r := bufio.NewReaderSize(f, 256<<10)
		var scratch []byte
		pos := e.offset
		nextPrune := 2 * healthRecentPruneThreshold
		for {
			var line []byte
			line, scratch, err = readLineReuse(r, scratch)
			if len(line) > 0 && (line[len(line)-1] == '\n' || err == io.EOF) {
				var gap CollectionGap
				if json.Unmarshal(line, &gap) == nil {
					e.hasAny = true
					if gap.Plan != "" {
						gap.Plan = NormalizePlanID(gap.Plan)
						e.seen[gap.Plan] = struct{}{}
					}
					if gap.Timestamp.After(e.maxTS) {
						e.maxTS = gap.Timestamp
					}
					if gap.Kind == GapKindTickSkip {
						e.recent = append(e.recent, gap)
						if len(e.recent) >= nextPrune && !e.maxTS.IsZero() {
							cutoff := e.maxTS.Add(-2 * PlanHealthFailAfter)
							e.recent = pruneHealthRecent(e.recent, func(g CollectionGap) bool {
								return !g.Timestamp.Before(cutoff)
							})
							if len(e.recent) >= nextPrune {
								nextPrune = len(e.recent) + healthRecentPruneThreshold
							}
						}
					}
				}
				pos += int64(len(line))
			}
			if err != nil {
				if err == io.EOF {
					break
				}
				f.Close()
				delete(c.gaps, path)
				return nil, nil, false
			}
		}
		f.Close()
		e.offset = pos
		e.dev, e.ino, e.mtime = dev, ino, mtime
		if len(e.recent) > healthRecentPruneThreshold && !e.maxTS.IsZero() {
			cutoff := e.maxTS.Add(-2 * PlanHealthFailAfter)
			e.recent = pruneHealthRecent(e.recent, func(g CollectionGap) bool {
				return !g.Timestamp.Before(cutoff)
			})
		}
	}

	for _, g := range e.recent {
		if !g.Timestamp.Before(since) {
			cp := g
			recent = append(recent, &cp)
		}
	}
	seenPlans = make([]string, 0, len(e.seen))
	for p := range e.seen {
		seenPlans = append(seenPlans, p)
	}
	sort.Strings(seenPlans)
	return recent, seenPlans, e.hasAny
}

// latestRowsForHealth returns the newest telemetry row per plan, with
// quota_state.json's last REAL reading filling in any plan the telemetry log no
// longer names. Telemetry stays the recency record; state is only a fallback
// for a plan it has no row for, and its PRESENCE, never its age, is what makes
// that plan evaluable.
func latestRowsForHealth(durableDir string) map[string]*QuotaSnapshot {
	latest, _ := LatestRows(durableDir + "/quota_telemetry.jsonl")
	if latest == nil {
		latest = map[string]*QuotaSnapshot{}
	}
	state, err := LoadTrackerState(durableDir)
	if err != nil || state == nil {
		return latest
	}
	for plan, snap := range CanonicalSnapshotMap(state.LastSnapshots) {
		if _, ok := latest[plan]; ok || snap == nil || snap.Timestamp.IsZero() {
			continue
		}
		latest[plan] = snap
	}
	return latest
}

// canonicalPlanIDs normalizes plan ids (alias spellings collapse onto the
// registered id), drops empties and duplicates, and sorts the result.
func canonicalPlanIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		c := NormalizePlanID(id)
		if c == "" {
			continue
		}
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// PlanHealthForDir classifies every plan known in a durable directory; it is
// PlanHealthReportForDir's health list, for callers that need nothing else.
func PlanHealthForDir(durableDir string, now time.Time) []PlanHealth {
	return PlanHealthReportForDir(durableDir, now).Health
}
