// Architecture and invariants: docs/reference/agy-token-accounting.md

// Package agy ingests AGY statusline capture JSONL (see
// docs/handoffs/agy-statusline-capture.md) under the single grain label
// "agy-statusline". This grain is never pooled with sdk, tokstats,
// legacy_tokrate, core, or-upstream, or with transcript-derived AGY
// sessions: statusline numbers share only the statusline measurement
// boundary (one payload per agent-state change, as reported by AGY).
//
// Live AGY 1.5.28 statusline payloads have been observed and confirmed:
// every payload field path below lives in this one file (statuslinePayload
// and its nested types) so future schema updates stay isolated. Unknown or
// missing fields contribute unknown (nil), never zero, never a crash.
package agy

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"time"
)

// Grain is the sole evidence label for statusline-derived evidence.
const Grain = "agy-statusline"

// Source and Provenance mark every emitted value as statusline-observed.
const (
	Source     = "agy-statusline"
	Provenance = "statusline-observed"
)

// ---------------------------------------------------------------------------
// Field-name isolation: the ONLY place payload field paths appear.
//
// CONFIRMED against live AGY 1.5.28 statusline.jsonl payloads:
//
//	model.id, model.display_name
//	quota.<bucket>.remaining_fraction, quota.<bucket>.reset_time,
//	  quota.<bucket>.reset_in_seconds
//	  (live buckets observed: 3p-5h, 3p-weekly, gemini-5h, gemini-weekly)
//	context_window.total_input_tokens, context_window.total_output_tokens,
//	  context_window.context_window_size, context_window.used_percentage,
//	  context_window.remaining_percentage, context_window.current_usage
//	  (confirmed shape: {input_tokens, output_tokens,
//	   cache_creation_input_tokens, cache_read_input_tokens})
//	conversation_id, session_id, plan_tier, version
//
// Ignored/dropped PII and local-path fields (never emitted):
//
//	transcript_path, cwd, workspace, conversation_title, email
//	(plus unparsed metadata: product, agent_state, vcs, cycle_mode,
//	 sandbox, task_count, terminal_width, exceeds_200k_tokens)
//
// The capture-envelope field names (received_at, payload, payload_raw) are
// ours, defined by scripts/agy-statusline-capture.py, and are confirmed by
// construction. transcript_path and cwd are parsed only to be dropped:
// they are never emitted (metadata only; the named file is never opened).
// ---------------------------------------------------------------------------

type statuslinePayload struct {
	Model struct {
		ID          string `json:"id"`
		DisplayName string `json:"display_name"`
	} `json:"model"`
	Quota          map[string]statuslineQuotaEntry `json:"quota"`
	ContextWindow  *statuslineContextWindow        `json:"context_window"`
	ConversationID string                          `json:"conversation_id"`
	SessionID      string                          `json:"session_id"`
	PlanTier       string                          `json:"plan_tier"`
	Version        string                          `json:"version"`
	// Parsed for completeness of the mapping only; never emitted.
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
}

type statuslineQuotaEntry struct {
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	ResetInSeconds    *float64 `json:"reset_in_seconds"`
}

type statuslineContextWindow struct {
	TotalInputTokens  *int64 `json:"total_input_tokens"`
	TotalOutputTokens *int64 `json:"total_output_tokens"`
	ContextWindowSize *int64 `json:"context_window_size"`
	// CurrentUsage is stored raw as json.RawMessage; live AGY 1.5.28
	// payloads confirm the shape {input_tokens, output_tokens,
	// cache_creation_input_tokens, cache_read_input_tokens}.
	CurrentUsage json.RawMessage `json:"current_usage"`
}

// captureEnvelope is the recorder's line shape; bare payload lines (the
// handoff's jq variant) are also accepted.
type captureEnvelope struct {
	ReceivedAt string          `json:"received_at"`
	Payload    json.RawMessage `json:"payload"`
	PayloadRaw string          `json:"payload_raw"`
}

// QuotaEdge is one statusline-observed quota edge: a change in
// remaining_fraction for (model, bucket, window) versus the previous
// observation of that key (the first sighting is the initial edge).
// This mirrors the dashboard quota-edge pipeline, where an edge is a
// transition, not every poll/observation. Unchanged observations are
// counted in Stats.QuotaObservations and in ObservationCount, not
// emitted. Keyed by the raw model.id and the raw quota bucket key,
// both recorded verbatim and never normalized. Nil fields are unknown,
// never zero.
type QuotaEdge struct {
	ID                string     `json:"id"`
	Grain             string     `json:"grain"`
	Source            string     `json:"source"`
	Provenance        string     `json:"provenance"`
	ModelID           string     `json:"model_id"`
	Bucket            string     `json:"bucket"`
	RemainingFraction *float64   `json:"remaining_fraction"`
	ResetTime         *time.Time `json:"reset_time,omitempty"`
	ResetInSeconds    *float64   `json:"reset_in_seconds"`
	// Window is derived from the reset horizon: "5h", "weekly", or
	// "unknown". WindowProvenance states the derivation explicitly.
	Window           string     `json:"window"`
	WindowProvenance string     `json:"window_provenance"`
	ObservedAt       *time.Time `json:"observed_at,omitempty"`
	PlanTier         string     `json:"plan_tier,omitempty"`
	// Disabled marks a limit the account has but that does not currently
	// apply (the 5-hour limit while the weekly limit is exhausted).
	Disabled bool `json:"disabled,omitempty"`
	// ObservationCount is the number of observations of this
	// (model,bucket,window) key up to and including this edge.
	ObservationCount int             `json:"observation_count"`
	Undated          bool            `json:"undated,omitempty"`
	CurrentUsage     json.RawMessage `json:"current_usage,omitempty"`
}

// RawObservation stores context_window.current_usage raw and
// uninterpreted whenever present, even when no quota bucket (and no
// token totals) is present, so it is never silently dropped (RQ-1).
type RawObservation struct {
	ID             string          `json:"id"`
	Grain          string          `json:"grain"`
	Source         string          `json:"source"`
	Provenance     string          `json:"provenance"`
	ConversationID string          `json:"conversation_id,omitempty"`
	ModelID        string          `json:"model_id,omitempty"`
	ObservedAt     *time.Time      `json:"observed_at,omitempty"`
	Undated        bool            `json:"undated,omitempty"`
	CurrentUsage   json.RawMessage `json:"current_usage"`
}

// TokenDelta is one differencing step of the cumulative context_window
// totals for one conversation. Baseline and counter-reset steps carry
// nil deltas (unknown), never zero and never negative. AmbiguousOrder marks a
// counter decrease inside an equal-ObservedAt group: stable file order is the
// tiebreak for equal timestamps, but such a decrease cannot be distinguished
// from a mis-ordered file, so it is flagged ambiguous instead of being
// silently labelled a counter reset.
type TokenDelta struct {
	ID             string     `json:"id"`
	Grain          string     `json:"grain"`
	Source         string     `json:"source"`
	Provenance     string     `json:"provenance"`
	ConversationID string     `json:"conversation_id"`
	ModelID        string     `json:"model_id,omitempty"`
	ObservedAt     *time.Time `json:"observed_at,omitempty"`
	Undated        bool       `json:"undated,omitempty"`
	Baseline       bool       `json:"baseline,omitempty"`
	CounterReset   bool       `json:"counter_reset,omitempty"`
	AmbiguousOrder bool       `json:"ambiguous_order,omitempty"`
	InputDelta     *int64     `json:"input_delta"`
	OutputDelta    *int64     `json:"output_delta"`
}

// Stats counts line outcomes so skipped evidence is visible, not silent.
type Stats struct {
	Lines             int `json:"lines"`
	Parsed            int `json:"parsed"`
	MalformedSkipped  int `json:"malformed_skipped"`
	DuplicatesSkipped int `json:"duplicates_skipped"`
	UnknownPayloads   int `json:"unknown_payloads"`
	// QuotaObservations counts every quota observation seen, including
	// unchanged ones suppressed from QuotaEdges.
	QuotaObservations  int `json:"quota_observations"`
	UndatedPayloads    int `json:"undated_payloads"`
	OutOfOrderPayloads int `json:"out_of_order_payloads"`
	// AmbiguousOrderPayloads counts counter decreases inside an
	// equal-ObservedAt group (see TokenDelta.AmbiguousOrder).
	AmbiguousOrderPayloads int `json:"ambiguous_order_payloads"`
}

// Result is the evidence document emitted by `tokenbadger agy ingest`.
type Result struct {
	SchemaVersion   int              `json:"schema_version"`
	Grain           string           `json:"grain"`
	Source          string           `json:"source"`
	Provenance      string           `json:"provenance"`
	QuotaEdges      []QuotaEdge      `json:"quota_edges"`
	RawObservations []RawObservation `json:"raw_observations"`
	TokenDeltas     []TokenDelta     `json:"token_deltas"`
	Stats           Stats            `json:"stats"`
	Warnings        []string         `json:"warnings"`
}

const (
	fiveHourSeconds = 5 * 3600
	weeklySeconds   = 7 * 24 * 3600
)

// deriveWindow classifies a reset horizon. Provenance is returned
// alongside so the derivation is stored on every observation.
func deriveWindow(resetInSeconds *float64, resetTime *time.Time, observedAt *time.Time) (string, string) {
	horizon, basis := resetInSeconds, "reset_in_seconds"
	if horizon == nil && resetTime != nil && observedAt != nil {
		h := resetTime.Sub(*observedAt).Seconds()
		horizon, basis = &h, "reset_time_minus_observed_at"
	}
	if horizon == nil || *horizon < 0 {
		return "unknown", "window_unknown:no_reset_horizon_documented_fields_absent_or_invalid"
	}
	switch {
	case *horizon <= fiveHourSeconds:
		return "5h", "derived_from_" + basis + "_horizon:<=5h:unconfirmed"
	case *horizon <= weeklySeconds:
		return "weekly", "derived_from_" + basis + "_horizon:<=7d:unconfirmed"
	default:
		return "unknown", "window_unknown:" + basis + "_horizon_exceeds_weekly:unconfirmed"
	}
}

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	return nil
}

type parsedStatuslineRecord struct {
	payload    statuslinePayload
	line       string
	dedupeKey  string
	observedAt *time.Time
}

func newIngestResult() Result {
	return Result{
		SchemaVersion:   1,
		Grain:           Grain,
		Source:          Source,
		Provenance:      Provenance,
		QuotaEdges:      []QuotaEdge{},
		RawObservations: []RawObservation{},
		TokenDeltas:     []TokenDelta{},
		Warnings:        []string{},
	}
}

func scanStatuslineLines(r io.Reader, res *Result, seen map[string]bool, records *[]parsedStatuslineRecord) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		res.Stats.Lines++
		sum := sha256.Sum256([]byte(line))
		dedupeKey := hex.EncodeToString(sum[:])
		if seen[dedupeKey] {
			res.Stats.DuplicatesSkipped++
			continue
		}
		seen[dedupeKey] = true

		payloadRaw, receivedAt, ok := unwrapLine(line)
		if !ok {
			res.Stats.MalformedSkipped++
			continue
		}
		var p statuslinePayload
		if err := json.Unmarshal(payloadRaw, &p); err != nil {
			res.Stats.MalformedSkipped++
			continue
		}
		res.Stats.Parsed++
		observedAt := parseTime(receivedAt)
		if observedAt == nil {
			observedAt = deriveObservedAtFromQuota(p.Quota)
		}
		*records = append(*records, parsedStatuslineRecord{payload: p, line: line, dedupeKey: dedupeKey, observedAt: observedAt})
	}
	return sc.Err()
}

func deriveObservedAtFromQuota(quota map[string]statuslineQuotaEntry) *time.Time {
	if len(quota) == 0 {
		return nil
	}
	keys := make([]string, 0, len(quota))
	for k := range quota {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		entry := quota[k]
		if entry.ResetInSeconds == nil || *entry.ResetInSeconds < 0 {
			continue
		}
		resetAt := parseTime(entry.ResetTime)
		if resetAt == nil {
			continue
		}
		t := resetAt.Add(-time.Duration(math.Round(*entry.ResetInSeconds)) * time.Second).UTC()
		return &t
	}
	return nil
}

// BuildModelAttributionIndex reads statusline JSONL from r and maps each
// conversation_id to its attributed model.id.
//
// When a conversation has dated records (non-empty observed_at) with a non-empty
// model.id, the earliest observed_at ascending (stable on file order) wins.
// When all records for a conversation lack observed_at, model.id is emitted only
// if all non-empty model.id values agree; conflicting undated records omit the
// conversation. Malformed lines are skipped without aborting.
func BuildModelAttributionIndex(r io.Reader) map[string]string {
	out := map[string]string{}
	if r == nil {
		return out
	}
	type convEntry struct {
		hasDated        bool
		earliestAt      time.Time
		datedModel      string
		undatedModel    string
		undatedConflict bool
	}
	entries := map[string]*convEntry{}

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		payloadRaw, receivedAt, ok := unwrapLine(line)
		if !ok {
			continue
		}
		var p statuslinePayload
		if err := json.Unmarshal(payloadRaw, &p); err != nil {
			continue
		}
		if p.ConversationID == "" || p.Model.ID == "" {
			continue
		}
		e := entries[p.ConversationID]
		if e == nil {
			e = &convEntry{}
			entries[p.ConversationID] = e
		}
		observedAt := parseTime(receivedAt)
		if observedAt == nil {
			observedAt = deriveObservedAtFromQuota(p.Quota)
		}
		if observedAt != nil {
			if !e.hasDated || observedAt.Before(e.earliestAt) {
				e.hasDated = true
				e.earliestAt = *observedAt
				e.datedModel = p.Model.ID
			}
			continue
		}
		if e.undatedConflict {
			continue
		}
		if e.undatedModel == "" {
			e.undatedModel = p.Model.ID
		} else if e.undatedModel != p.Model.ID {
			e.undatedConflict = true
		}
	}

	for convID, e := range entries {
		switch {
		case e.hasDated:
			out[convID] = e.datedModel
		case !e.undatedConflict && e.undatedModel != "":
			out[convID] = e.undatedModel
		}
	}
	if err := sc.Err(); err != nil {
		return out
	}
	return out
}

// Ingest parses capture JSONL from r. Malformed lines are skipped and
// counted. Exact duplicate lines (replay/re-ingest of the same capture)
// are skipped and counted, and every emitted record carries a
// deterministic ID, so downstream re-ingestion yields no duplicate
// deltas. Dated records are differenced/edge-detected in ObservedAt
// order (not file order), so out-of-order payloads cannot corrupt
// differencing silently; the reordering is counted and warned about.
// Equal ObservedAt values keep stable file order as the tiebreak; a
// counter decrease within such an equal-timestamp group is flagged
// AmbiguousOrder (counted/warned), never silently labelled a reset.
// Undated records keep file order, stay at their file position among
// the dated records, and are flagged (Undated / undated_payloads).
func Ingest(r io.Reader) Result {
	res := newIngestResult()
	seen := map[string]bool{}
	var records []parsedStatuslineRecord
	if err := scanStatuslineLines(r, &res, seen, &records); err != nil {
		res.Warnings = append(res.Warnings, "read_error:"+err.Error())
	}
	processStatuslineRecords(&res, records)
	return res
}

// IngestFiles parses and merges capture JSONL across all given file paths,
// deduplicating identical lines and ordering dated records chronologically.
func IngestFiles(paths ...string) (Result, error) {
	res := newIngestResult()
	seen := map[string]bool{}
	var records []parsedStatuslineRecord
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return Result{}, err
		}
		scanErr := scanStatuslineLines(f, &res, seen, &records)
		f.Close()
		if scanErr != nil {
			res.Warnings = append(res.Warnings, "read_error:"+scanErr.Error())
		}
	}
	processStatuslineRecords(&res, records)
	return res, nil
}

func processStatuslineRecords(res *Result, records []parsedStatuslineRecord) {
	type counters struct{ input, output *int64 }
	last := map[string]*counters{}
	lastObservedAt := map[string]*time.Time{}

	// Chronological processing order: dated records sorted by
	// ObservedAt into the positions dated records occupied in file
	// order; undated records stay pinned at their file position.
	{
		var maxSeen *time.Time
		for _, rec := range records {
			if rec.observedAt == nil {
				res.Stats.UndatedPayloads++
				continue
			}
			if maxSeen != nil && rec.observedAt.Before(*maxSeen) {
				res.Stats.OutOfOrderPayloads++
			} else if maxSeen == nil || rec.observedAt.After(*maxSeen) {
				t := *rec.observedAt
				maxSeen = &t
			}
		}
		dated := make([]parsedStatuslineRecord, 0, len(records))
		for _, rec := range records {
			if rec.observedAt != nil {
				dated = append(dated, rec)
			}
		}
		sort.SliceStable(dated, func(i, j int) bool { return dated[i].observedAt.Before(*dated[j].observedAt) })
		ordered := make([]parsedStatuslineRecord, len(records))
		copy(ordered, records)
		n := 0
		for i, rec := range ordered {
			if rec.observedAt != nil {
				ordered[i] = dated[n]
				n++
			}
		}
		records = ordered
	}

	lastFraction := map[string]*float64{}
	observationCounts := map[string]int{}
	fractionChanged := func(prev, cur *float64) bool {
		if prev == nil || cur == nil {
			return prev != cur
		}
		return *prev != *cur
	}
	for _, rec := range records {
		p, line, dedupeKey, observedAt := rec.payload, rec.line, rec.dedupeKey, rec.observedAt
		unknown := true
		// Raw current_usage: stored whenever present, quota or not.
		// The exact JSON literal null is absent, not present: it must
		// not create a raw observation or clear unknown discipline.
		if p.ContextWindow != nil && currentUsagePresent(p.ContextWindow.CurrentUsage) {
			unknown = false
			res.RawObservations = append(res.RawObservations, RawObservation{
				ID: dedupeKey[:32], Grain: Grain, Source: Source, Provenance: Provenance,
				ConversationID: p.ConversationID, ModelID: p.Model.ID, ObservedAt: observedAt,
				Undated: observedAt == nil, CurrentUsage: p.ContextWindow.CurrentUsage,
			})
		}
		// (a) Quota observations, one per raw bucket key.
		buckets := make([]string, 0, len(p.Quota))
		for b := range p.Quota {
			buckets = append(buckets, b)
		}
		sort.Strings(buckets)
		for _, bucket := range buckets {
			e := p.Quota[bucket]
			if e.RemainingFraction == nil && e.ResetInSeconds == nil && e.ResetTime == "" {
				continue
			}
			unknown = false
			res.Stats.QuotaObservations++
			resetAt := parseTime(e.ResetTime)
			window, windowProv := deriveWindow(e.ResetInSeconds, resetAt, observedAt)
			key := p.Model.ID + "|" + bucket + "|" + window
			observationCounts[key]++
			prevFraction, seenKey := lastFraction[key]
			if e.RemainingFraction != nil {
				v := *e.RemainingFraction
				lastFraction[key] = &v
			} else {
				lastFraction[key] = nil
			}
			if seenKey && !fractionChanged(prevFraction, e.RemainingFraction) {
				continue // unchanged observation: counted, not an edge
			}
			idSrc := fmt.Sprintf("quota|%s|%s|%s|%v|%s", p.ConversationID, p.Model.ID, bucket, observedAt, line)
			idSum := sha256.Sum256([]byte(idSrc))
			obs := QuotaEdge{
				ID: hex.EncodeToString(idSum[:16]), Grain: Grain, Source: Source,
				Provenance: Provenance, ModelID: p.Model.ID, Bucket: bucket,
				RemainingFraction: e.RemainingFraction, ResetTime: resetAt,
				ResetInSeconds: e.ResetInSeconds, Window: window,
				WindowProvenance: windowProv, ObservedAt: observedAt,
				PlanTier: p.PlanTier, ObservationCount: observationCounts[key],
				Undated: observedAt == nil,
			}
			if p.ContextWindow != nil && currentUsagePresent(p.ContextWindow.CurrentUsage) {
				obs.CurrentUsage = p.ContextWindow.CurrentUsage
			}
			res.QuotaEdges = append(res.QuotaEdges, obs)
		}

		// (b) Token deltas by differencing cumulative totals.
		if p.ContextWindow != nil && (p.ContextWindow.TotalInputTokens != nil || p.ContextWindow.TotalOutputTokens != nil) && p.ConversationID != "" {
			unknown = false
			prev := last[p.ConversationID]
			d := TokenDelta{
				Grain: Grain, Source: Source, Provenance: Provenance,
				ConversationID: p.ConversationID, ModelID: p.Model.ID, ObservedAt: observedAt,
				Undated: observedAt == nil,
			}
			if prev == nil {
				d.Baseline = true // first sighting: baseline, no delta
				prev = &counters{}
				last[p.ConversationID] = prev
			} else {
				d.InputDelta, d.CounterReset = diffField(prev.input, p.ContextWindow.TotalInputTokens, d.CounterReset)
				d.OutputDelta, d.CounterReset = diffField(prev.output, p.ContextWindow.TotalOutputTokens, d.CounterReset)
				// A decrease within an equal-timestamp group may be a
				// mis-ordered file, not a reset: flag it ambiguous
				// (delta already unknown) instead of mislabelling it.
				if d.CounterReset && observedAt != nil && lastObservedAt[p.ConversationID] != nil && observedAt.Equal(*lastObservedAt[p.ConversationID]) {
					d.CounterReset = false
					d.AmbiguousOrder = true
					res.Stats.AmbiguousOrderPayloads++
				}
				if d.CounterReset || d.AmbiguousOrder {
					d.InputDelta = nil
					d.OutputDelta = nil
				}
			}
			if observedAt != nil {
				t := *observedAt
				lastObservedAt[p.ConversationID] = &t
			} else {
				delete(lastObservedAt, p.ConversationID)
			}
			if p.ContextWindow.TotalInputTokens != nil {
				v := *p.ContextWindow.TotalInputTokens
				prev.input = &v
			}
			if p.ContextWindow.TotalOutputTokens != nil {
				v := *p.ContextWindow.TotalOutputTokens
				prev.output = &v
			}
			// Deterministic ID from the source line: a replayed line
			// re-derives the same ID and is already deduped above.
			d.ID = dedupeKey[:32]
			res.TokenDeltas = append(res.TokenDeltas, d)
		}
		if unknown {
			res.Stats.UnknownPayloads++
		}
	}
	if res.Stats.OutOfOrderPayloads > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("out_of_order_payloads_reordered_by_observed_at:%d", res.Stats.OutOfOrderPayloads))
	}
	if res.Stats.AmbiguousOrderPayloads > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("ambiguous_equal_timestamp_ordering_counter_decrease:%d", res.Stats.AmbiguousOrderPayloads))
	}
	if res.Stats.UndatedPayloads > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("undated_payloads_kept_in_file_order:%d", res.Stats.UndatedPayloads))
	}
	if res.Stats.MalformedSkipped > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("malformed_lines_skipped:%d", res.Stats.MalformedSkipped))
	}
	if res.Stats.UnknownPayloads > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("payloads_without_documented_quota_or_context_window:%d", res.Stats.UnknownPayloads))
	}
}

// currentUsagePresent reports whether current_usage is present: the
// exact JSON literal null (like a missing field) is absent/unknown.
func currentUsagePresent(raw json.RawMessage) bool {
	return len(raw) > 0 && strings.TrimSpace(string(raw)) != "null"
}

// diffField differences one cumulative counter. A decrease is a
// counter reset / new conversation: delta stays unknown (nil), never
// negative, and the caller re-baselines to the new value.
func diffField(prev, cur *int64, reset bool) (*int64, bool) {
	if prev == nil || cur == nil {
		return nil, reset
	}
	if *cur < *prev {
		return nil, true
	}
	d := *cur - *prev
	return &d, reset
}

// unwrapLine accepts a capture-envelope line or a bare payload line and
// returns the payload bytes plus the envelope received_at, if any.
func unwrapLine(line string) (payload []byte, receivedAt string, ok bool) {
	var env captureEnvelope
	if err := json.Unmarshal([]byte(line), &env); err == nil {
		if len(env.Payload) > 0 && string(env.Payload) != "null" {
			return env.Payload, env.ReceivedAt, true
		}
		if env.PayloadRaw != "" {
			return []byte(env.PayloadRaw), env.ReceivedAt, true
		}
		if env.ReceivedAt != "" {
			return nil, "", false // envelope without a payload: malformed
		}
	}
	// Bare payload line.
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &probe); err != nil {
		return nil, "", false
	}
	return []byte(line), "", true
}
