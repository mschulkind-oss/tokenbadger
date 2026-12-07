package quota

// Verbose per-probe debug log (quota_probe_debug.jsonl).
//
// The telemetry rows in quota_telemetry.jsonl cap each probe response at
// maxRawPayloadBytes (4096B) and fan the same blob into every plan's row, so
// a wrong number cannot always be explained after the fact and probe-level
// timing, stderr, and parse/edge context are absent entirely. This file
// defines the additive debug log that closes that gap: one JSONL record per
// probe attempt (bulk ProbeAll, per-plan fallbacks, and failures) carrying
// the FULL untruncated response AFTER REDACTION, plus one tick_summary
// record per Tick with the totals a performance/completeness review needs.
//
// The debug log never replaces telemetry: telemetry format and its
// raw_payload cap are unchanged (consumers depend on them). Debug writes are
// best-effort — a failure is collected into the tick summary, never fatal
// to Tick. Nothing written here may carry credential material: every
// payload passes through redactForDebug before it touches disk.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/buildinfo"
)

// Probe debug record kinds written to quota_probe_debug.jsonl.
const (
	ProbeDebugKindBulk        = "bulk"         // one bulk ProbeAll attempt
	ProbeDebugKindFallback    = "fallback"     // one per-plan fallback Probe attempt
	ProbeDebugKindTickSummary = "tick_summary" // per-tick totals for the whole Tick
)

// Per-plan edge-decision outcomes recorded on a probe debug record. The
// decision names what Tick did with this plan's snapshot this tick:
//   - edge_percent: used_percent changed vs prev (edge recorded)
//   - edge_balance: percent unchanged but balance moved >= $0.005 (edge recorded)
//   - edge_window_switch: percent and balance unchanged but the headline window
//     identity moved (edge recorded, marked window_switch)
//   - no_change: snapshot stored, no edge
//   - first_snapshot: no prev reading (seeded state, no edge)
//   - stale_gap_recovery: prev base older than 3x poll interval (edge still
//     recorded when the values moved; the restart_stale gap marker stays)
//   - probe_missing: the probe produced no reading this tick -- either it failed
//     with no snapshot (tick_skip gap marker stays), or it returned a no-reading
//     row (a failure sentinel, or a bare percent with no window identity -- see
//     IsQuotaReading), which is appended to telemetry without becoming the
//     comparison base or creating an edge
const (
	EdgeDecisionPercent        = "edge_percent"
	EdgeDecisionBalance        = "edge_balance"
	EdgeDecisionWindowSwitch   = "edge_window_switch"
	EdgeDecisionNoChange       = "no_change"
	EdgeDecisionFirst          = "first_snapshot"
	EdgeDecisionStaleGap       = "stale_gap_recovery"
	EdgeDecisionProbeMiss      = "probe_missing"
	EdgeDecisionPendingReset   = "pending_reset"
	EdgeDecisionResetRollback  = "reset_rollback"
	EdgeDecisionResetConfirmed = "reset_confirmed"
	balanceEdgeThreshold       = 0.005
	// maxStderrDebugBytes bounds the stderr copied into a debug record. It is
	// deliberately far above a "summary": the actionable line from a broken
	// tool (e.g. ai-usagebar's "unknown field `muse`") must survive verbatim.
	// Anything beyond it is clipped with an explicit omission marker.
	maxStderrDebugBytes = 8192
	redactedReplacement = "***REDACTED***"
)

// PlanDebugOutcome is the per-plan parse/edge context for one probed plan.
type PlanDebugOutcome struct {
	Plan            string   `json:"plan"`
	Decision        string   `json:"decision"`
	PrevUsedPercent *float64 `json:"prev_used_percent,omitempty"`
	CurrUsedPercent *float64 `json:"curr_used_percent,omitempty"`
	PrevBalanceUSD  *float64 `json:"prev_balance_usd,omitempty"`
	CurrBalanceUSD  *float64 `json:"curr_balance_usd,omitempty"`
	Stale           bool     `json:"stale,omitempty"`
	EdgeRecorded    bool     `json:"edge_recorded,omitempty"`
}

// ProbeDebugRecord is one append-only row of quota_probe_debug.jsonl. Attempt
// records (bulk/fallback) carry the probe timing, error, full redacted
// payload and per-plan outcomes; the tick_summary record carries the
// per-tick totals instead (payload fields empty).
type ProbeDebugRecord struct {
	Timestamp    time.Time `json:"timestamp"`
	TickSeq      uint64    `json:"tick_seq"`
	Kind         string    `json:"kind"`
	Plan         string    `json:"plan,omitempty"`
	Command      string    `json:"command,omitempty"`
	DurationSecs float64   `json:"duration_secs"`
	Success      bool      `json:"success"`
	Error        string    `json:"error,omitempty"`
	// ExitCode is the failed process's exit status (0 when the attempt did not
	// run or succeeded). Stderr is the FULL bounded child stderr, redacted.
	ExitCode int    `json:"exit_code,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
	// PayloadFull is the COMPLETE probe response (no 4096B cap) after
	// redactForDebug, and is captured even when the attempt failed but still
	// emitted stdout. PayloadBytes is its redacted length; StdoutBytes is the
	// raw stdout length the tool printed.
	PayloadFull  string `json:"payload_full,omitempty"`
	PayloadBytes int    `json:"payload_bytes,omitempty"`
	StdoutBytes  int    `json:"stdout_bytes,omitempty"`
	// AIUsageBarConfig pins the resolved ai-usagebar config file (path, mtime,
	// size, content hash) as it was when this attempt ran, so a config edit is
	// visible in the same row as the failure it caused.
	AIUsageBarConfig *AIUsageBarConfigFingerprint `json:"ai_usagebar_config,omitempty"`
	// Parse outcomes for a bulk report: plan IDs extracted vs expected.
	PlansFound   []string `json:"plans_found,omitempty"`
	PlansMissing []string `json:"plans_missing,omitempty"`
	// PlansExcluded names bulk-report plans the ai-usagebar collection gate
	// dropped this tick: they are neither probed nor ingested, so they get no
	// PlanOutcomes row. Naming them keeps the record's accounting checkable -
	// plans_found = plan_outcomes ∪ plans_excluded, nothing silently dropped -
	// and the co-located AIUsageBarConfig block names the config that decided
	// the drop. Empty when every found plan was collected.
	PlansExcluded []string `json:"plans_excluded,omitempty"`
	// Per-plan edge decisions for the tick (attempt records carry the
	// plans they resolved; the summary carries all of them).
	PlanOutcomes []PlanDebugOutcome `json:"plan_outcomes,omitempty"`
	// Tick summary fields (kind == tick_summary only). PlansTotal counts every
	// plan the tick ingested a row for; a plan whose probe returned a no-reading
	// sentinel is counted in neither PlansSucceeded nor PlansFailed (it produced
	// no evidence, and its attempt did not fail), so total >= succeeded+failed
	// and the gap is exactly those plans, named per plan in PlanOutcomes as
	// probe_missing.
	TickDurationSecs     float64  `json:"tick_duration_secs,omitempty"`
	PlansTotal           int      `json:"plans_total,omitempty"`
	PlansSucceeded       int      `json:"plans_succeeded,omitempty"`
	PlansFailed          int      `json:"plans_failed,omitempty"`
	EdgesRecorded        int      `json:"edges_recorded,omitempty"`
	TelemetryWriteErrors []string `json:"telemetry_write_errors,omitempty"`
	EdgeWriteErrors      []string `json:"edge_write_errors,omitempty"`
	GapWriteErrors       []string `json:"gap_write_errors,omitempty"`
	StateWriteError      string   `json:"state_write_error,omitempty"`
	DebugWriteErrors     []string `json:"debug_write_errors,omitempty"`
	BuildVersion         string   `json:"build_version,omitempty"`
}

// DetailedAllProber is implemented by bulk probers that can report the raw
// attempt (full payload, timing, parse outcomes) alongside the snapshots.
type DetailedAllProber interface {
	ProbeAllWithDebug(ctx context.Context) ([]*QuotaSnapshot, *BulkProbeDebug, error)
}

// DetailedProber is implemented by per-plan probers with raw-attempt reporting.
type DetailedProber interface {
	ProbeWithDebug(ctx context.Context, plan *Plan) (*QuotaSnapshot, *FallbackProbeDebug, error)
}

// BulkProbeDebug is the raw capture of one bulk ProbeAll attempt. RawPayload
// is the complete UNREDACTED response; redaction happens once, at write
// time in the tracker, so prober code never decides what is safe to log.
type BulkProbeDebug struct {
	Command      string
	RawPayload   string
	DurationSecs float64
	Success      bool
	Error        string
	ExitCode     int
	Stderr       string
	StdoutBytes  int
	PlansFound   []string
	PlansMissing []string
	Fallbacks    []FallbackProbeDebug
}

// FallbackProbeDebug is the raw capture of one per-plan fallback attempt.
type FallbackProbeDebug struct {
	PlanID       string
	Command      string
	RawPayload   string
	DurationSecs float64
	Success      bool
	Error        string
	ExitCode     int
	Stderr       string
	StdoutBytes  int
}

// boundStderr clips stderr to maxStderrDebugBytes with an explicit omission
// marker, so a truncated field is never mistaken for the complete output.
func boundStderr(s string) string {
	if len(s) <= maxStderrDebugBytes {
		return s
	}
	return s[:maxStderrDebugBytes] + fmt.Sprintf("\u2026[stderr truncated: %d bytes omitted]", len(s)-maxStderrDebugBytes)
}

// probeFailureText renders the human-facing probe failure: the exec/parse
// error plus the tool's stderr that explains it. Both the tick_skip gap reason
// and doctor's Plan Probe Health use it, so a bare "exit status 2" can never
// hide the actionable line (e.g. "unknown field `muse`").
func probeFailureText(errText, stderr string) string {
	errText = strings.TrimSpace(errText)
	stderr = strings.TrimSpace(stderr)
	if errText == "" {
		errText = "probe failed"
	}
	if stderr == "" || strings.Contains(errText, stderr) {
		return errText
	}
	return errText + ": " + stderr
}

// edgeDecision names what the tick did with curr given prev: first snapshot,
// stale-gap recovery, a percent, balance, or window-switch edge, or no change.
// A nil prev is the seed case. Stale takes precedence over the edge kinds
// because the comparison base (and its gap marker) is the audit-relevant fact;
// the recorded edge itself still lives in quota_edges.jsonl. The window-switch
// branch uses the same identity predicate as the gate (headlineWindowMoved), so
// a recorded switch is never reported here as no_change.
func edgeDecision(prev, curr *QuotaSnapshot, stale bool) string {
	if prev == nil || curr == nil {
		return EdgeDecisionFirst
	}
	if stale {
		return EdgeDecisionStaleGap
	}
	if curr.UsedPercent != prev.UsedPercent {
		return EdgeDecisionPercent
	}
	if curr.BalanceUSD != nil && prev.BalanceUSD != nil &&
		math.Abs(*curr.BalanceUSD-*prev.BalanceUSD) >= balanceEdgeThreshold {
		return EdgeDecisionBalance
	}
	if headlineWindowMoved(prev, curr) {
		return EdgeDecisionWindowSwitch
	}
	return EdgeDecisionNoChange
}

// redactForDebug returns payload with credential-shaped values replaced by
// ***REDACTED***. JSON documents are parsed and redacted recursively by key
// name (objects and arrays at any depth); anything else gets a conservative
// regex fallback covering key=value / key:value / "key": "value" shapes and
// Bearer tokens. It never fails: on any error the fallback runs instead.
func redactForDebug(payload string) string {
	if payload == "" {
		return ""
	}
	var v any
	if err := json.Unmarshal([]byte(payload), &v); err == nil {
		redactJSONValue(v)
		if out, err := json.Marshal(v); err == nil {
			return string(out)
		}
	}
	return redactTextFallback(payload)
}

// sensitiveDebugKey reports whether a JSON object key (or text key name)
// looks credential-shaped. Substring matching is deliberate: probe responses
// are third-party JSON with unpredictable key spellings, and over-redacting
// a debug log is safe while under-redacting leaks secrets.
func sensitiveDebugKey(key string) bool {
	lk := strings.ToLower(key)
	for _, sub := range []string{
		"token", "secret", "password", "passwd", "passphrase",
		"api_key", "apikey", "api-key", "auth", "credential",
		"cookie", "session_key", "sessionkey", "private_key", "client_secret",
	} {
		if strings.Contains(lk, sub) {
			return true
		}
	}
	return false
}

func redactJSONValue(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if sensitiveDebugKey(k) {
				t[k] = redactedReplacement
				continue
			}
			redactJSONValue(val)
		}
	case []any:
		for _, item := range t {
			redactJSONValue(item)
		}
	}
}

var (
	// "api_key": "value", api_key=value, api_key: value (stops at quote,
	// comma, brace, whitespace or line end).
	redactTextKV = regexp.MustCompile(`(?i)("?(?:[a-z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|auth|credential|cookie|session[_-]?key|private[_-]?key)[a-z0-9_.-]*)"?\s*[:=]\s*"?)([^"\s,;}]+)"?`)
	redactBearer = regexp.MustCompile(`(?i)\bearer\s+[A-Za-z0-9._~+/=-]+`)
	// sk- / xox- style long secrets that may appear outside any key.
	redactLongSecret = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{8,}|xox[bpas]-[A-Za-z0-9-]+)\b`)
)

func redactTextFallback(text string) string {
	text = redactTextKV.ReplaceAllString(text, `$1`+redactedReplacement)
	text = redactBearer.ReplaceAllString(text, "Bearer "+redactedReplacement)
	text = redactLongSecret.ReplaceAllString(text, redactedReplacement)
	return text
}

// newBulkDebugRecord builds the debug row for one bulk ProbeAll attempt.
// The payload is redacted here, once, at write time; success requires both
// a successful probe and at least one snapshot. excluded names the found plans
// the ai-usagebar collection gate dropped, so plans_found and plan_outcomes
// stay reconcilable.
func newBulkDebugRecord(seq uint64, dbg *BulkProbeDebug, outcomes []PlanDebugOutcome, excluded []string, snapCount int) *ProbeDebugRecord {
	if dbg == nil {
		dbg = &BulkProbeDebug{}
	}
	rec := &ProbeDebugRecord{
		Timestamp:     time.Now().UTC(),
		TickSeq:       seq,
		Kind:          ProbeDebugKindBulk,
		Command:       dbg.Command,
		DurationSecs:  dbg.DurationSecs,
		Success:       dbg.Success && snapCount > 0,
		Error:         redactForDebug(dbg.Error),
		ExitCode:      dbg.ExitCode,
		Stderr:        redactForDebug(dbg.Stderr),
		StdoutBytes:   dbg.StdoutBytes,
		PlansFound:    dbg.PlansFound,
		PlansMissing:  dbg.PlansMissing,
		PlansExcluded: excluded,
		PlanOutcomes:  outcomes,
	}
	if dbg.RawPayload != "" {
		rec.PayloadFull = redactForDebug(dbg.RawPayload)
		rec.PayloadBytes = len(rec.PayloadFull)
	}
	return rec
}

// newFallbackDebugRecord builds the debug row for one per-plan attempt.
func newFallbackDebugRecord(seq uint64, fdbg *FallbackProbeDebug, outcomes []PlanDebugOutcome) *ProbeDebugRecord {
	if fdbg == nil {
		fdbg = &FallbackProbeDebug{}
	}
	rec := &ProbeDebugRecord{
		Timestamp:    time.Now().UTC(),
		TickSeq:      seq,
		Kind:         ProbeDebugKindFallback,
		Plan:         fdbg.PlanID,
		Command:      fdbg.Command,
		DurationSecs: fdbg.DurationSecs,
		Success:      fdbg.Success,
		Error:        redactForDebug(fdbg.Error),
		ExitCode:     fdbg.ExitCode,
		Stderr:       redactForDebug(fdbg.Stderr),
		StdoutBytes:  fdbg.StdoutBytes,
		PlanOutcomes: outcomes,
	}
	if fdbg.RawPayload != "" {
		rec.PayloadFull = redactForDebug(fdbg.RawPayload)
		rec.PayloadBytes = len(rec.PayloadFull)
	}
	return rec
}

// ProbeDebugLogPath returns the path to the verbose per-probe debug log.
func (t *Tracker) ProbeDebugLogPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.debugLog
}

// SetProbeDebugEnabled gates writing of the verbose per-probe debug log.
// Enabled by default; the `quota watch --no-probe-debug` flag disables it.
func (t *Tracker) SetProbeDebugEnabled(enabled bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.debugEnabled = enabled
}

// SetProbeDebugLog overrides the debug log path (tests and operators).
func (t *Tracker) SetProbeDebugLog(path string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.debugLog = path
	return nil
}

// probeAllWithDebug runs the bulk probe, preferring raw-attempt reporting
// when the prober supports it and measuring timing otherwise. The returned
// capture is never nil. Call with the Tick mutex held.
func (t *Tracker) probeAllWithDebug(ctx context.Context) ([]*QuotaSnapshot, *BulkProbeDebug) {
	if dp, ok := t.prober.(DetailedAllProber); ok {
		snaps, dbg, _ := dp.ProbeAllWithDebug(ctx)
		if dbg == nil {
			dbg = &BulkProbeDebug{}
		}
		return snaps, dbg
	}
	if ap, ok := t.prober.(AllProber); ok {
		start := time.Now()
		snaps, err := ap.ProbeAll(ctx)
		dbg := &BulkProbeDebug{Command: "bulk ProbeAll", DurationSecs: time.Since(start).Seconds()}
		if err == nil && len(snaps) > 0 {
			dbg.Success = true
			for _, s := range snaps {
				dbg.PlansFound = append(dbg.PlansFound, s.Plan)
			}
		} else if err != nil {
			dbg.Error = err.Error()
		}
		return snaps, dbg
	}
	return nil, &BulkProbeDebug{Error: "prober does not support bulk probing"}
}

// probeOneWithDebug runs one per-plan probe with raw-attempt reporting when
// available. The returned capture is never nil; a nil snapshot means the
// probe failed (see capture Error). Call with the Tick mutex held.
func (t *Tracker) probeOneWithDebug(ctx context.Context, plan *Plan) (*QuotaSnapshot, *FallbackProbeDebug) {
	if dp, ok := t.prober.(DetailedProber); ok {
		snap, dbg, _ := dp.ProbeWithDebug(ctx, plan)
		if dbg == nil {
			dbg = &FallbackProbeDebug{PlanID: plan.ID}
		}
		return snap, dbg
	}
	start := time.Now()
	snap, err := t.prober.Probe(ctx, plan)
	fdbg := &FallbackProbeDebug{PlanID: plan.ID, DurationSecs: time.Since(start).Seconds()}
	if err != nil {
		fdbg.Error = err.Error()
		return nil, fdbg
	}
	fdbg.Success = true
	return snap, fdbg
}

// appendProbeDebug durably appends one debug record to
// quota_probe_debug.jsonl. Best-effort by contract: the caller collects the
// returned error into the tick summary and keeps the tick green.
func (t *Tracker) appendProbeDebug(rec *ProbeDebugRecord) error {
	if t.debugLog == "" {
		return nil
	}
	if rec.BuildVersion == "" {
		rec.BuildVersion = buildinfo.Version()
	}
	// Every probe attempt (not the tick summary) pins the ai-usagebar config
	// file as read at probe time, so an edit that starts a failure is visible
	// in the same row.
	if rec.Kind != ProbeDebugKindTickSummary && rec.AIUsageBarConfig == nil {
		rec.AIUsageBarConfig = aiUsageBarConfigFingerprint()
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.debugLog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// EstimateProbeDebugBytesPerDay bounds one day of quota_probe_debug.jsonl at
// a fixed poll cadence: two records per tick (attempt + summary) at roughly
// payloadBytes each plus a small constant per record. It exists so docs can
// quote a size estimate grounded in a measured payload size.
func EstimateProbeDebugBytesPerDay(payloadBytes, intervalSecs int) int {
	if intervalSecs <= 0 {
		intervalSecs = 30
	}
	ticks := 86400 / intervalSecs
	return ticks * (2*payloadBytes + 2048)
}
