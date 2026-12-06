package spend

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type operationObservation struct {
	ObservationID, OperationID, WriterID, Session, Agent, Source, Phase, Role string
	Sequence                                                                  int64
	CompleteUsage                                                             bool
	Event                                                                     Event
}

var v2ID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,511}$`)
var v2Operation = regexp.MustCompile(`^local:[0-9a-f]{32}$`)

func safeV2ID(s string) bool {
	if !v2ID.MatchString(s) {
		return false
	}
	lower := strings.ToLower(s)
	for _, bad := range []string{"sk-", "sk_", "akia", "asia", "bearer", "secret", "password", "credential", "eyj", "-----", "glpat-", "aiza", "ya29.", "access_token", "private_key", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "xoxb-", "xoxa-", "xoxp-", "xoxr-", "xoxs-"} {
		if strings.Contains(lower, bad) {
			return false
		}
	}
	return true
}
func observedValue(v any) any {
	m := object(v)
	if m["state"] == "observed" {
		return m["value"]
	}
	return nil
}
func validEvidenceSource(v any) bool {
	source, ok := object(v)["source"].(string)
	return ok && len(source) <= 128 && safeV2ID(source)
}
func evidenceID(v any) *string {
	if !validEvidenceSource(v) {
		return nil
	}
	s, ok := observedValue(v).(string)
	if !ok || !safeV2ID(s) {
		return nil
	}
	return &s
}
func evidenceCount(v any) *int64 {
	if !validEvidenceSource(v) {
		return nil
	}
	n := count(observedValue(v))
	if n != nil && *n <= 9007199254740991 {
		return n
	}
	return nil
}
func parseV2(line []byte) (operationObservation, string) {
	var o operationObservation
	invalid := "cloud-usage-v2-invalid-record"
	row, err := parseRow(line)
	if err != nil {
		return o, invalid
	}
	allowed := strings.Fields("schema_version record_type producer writer_id sequence observation_id operation_id operation_id_origin captured_at source phase identity models request transport route tier usage usage_details cache outcome timing telemetry configuration provenance coverage")
	keys := map[string]bool{}
	for _, k := range allowed {
		keys[k] = true
	}
	for k := range row {
		if !keys[k] {
			return o, invalid
		}
	}
	version := count(row["schema_version"])
	seq := count(row["sequence"])
	if version == nil || *version != 2 || row["record_type"] != "inference_observation" || object(row["producer"])["name"] != "claude-code-cloud-usage" || object(row["producer"])["version"] != "2.0.0" || seq == nil || *seq < 1 || *seq > 9007199254740991 {
		return o, invalid
	}
	o.WriterID = str(meta(row["writer_id"]))
	o.Sequence = *seq
	o.ObservationID = str(meta(row["observation_id"]))
	o.OperationID = str(meta(row["operation_id"]))
	if !metadataWriter.MatchString(o.WriterID) || o.ObservationID != o.WriterID+":"+strconv.FormatInt(*seq, 10) || !v2Operation.MatchString(o.OperationID) || row["operation_id_origin"] != "producer-local" {
		return o, invalid
	}
	o.Source = str(meta(row["source"]))
	o.Phase = str(meta(row["phase"]))
	switch o.Source {
	case "turn.step", "model.complete", "session.compact":
		o.Role = "independent-operation"
	case "turn.complete", "model.fork", "collector.api_request":
		o.Role = "summary"
	case "model.classify", "agent.spawn", "session.append":
		o.Role = "diagnostic"
	default:
		return o, invalid
	}
	switch o.Phase {
	case "stop", "result", "failure", "cancelled":
	default:
		return o, invalid
	}
	timestamp := iso(row["captured_at"])
	if timestamp == nil {
		return o, invalid
	}
	identity := object(row["identity"])
	session := evidenceID(identity["session"])
	o.Session = str(session)
	o.Agent = str(evidenceID(identity["agent"]))
	ev := Event{Agent: "claude", Kind: o.Source, SessionID: session, RequestID: evidenceID(identity["provider_request"]), ResponseID: evidenceID(identity["provider_response"]), EntryID: evidenceID(identity["transcript_row"]), Timestamp: timestamp, Schema: "cloud-usage-v2", RawUsage: map[string]any{}, Warnings: []string{"independent-non-additive", "billing-completeness-unknown", "cross-source-correlation-unresolved"}, Tokens: Tokens{Writes: map[string]*int64{}}}
	// Only a response-reported model is an observed model. Configured/requested/
	// engine-step models and backend/region intent never become transport pricing.
	response := object(safeModelEvidence(object(row["models"])["response"])["value"])
	if model, ok := response["identifier"].(string); ok {
		ev.Model = &model
	}
	usage := object(row["usage"])
	if usage["state"] == "observed" {
		expected := "operation-total"
		if o.Source == "turn.step" {
			expected = "response-total"
		}
		if o.Source == "model.fork" {
			expected = "fork-total"
		}
		if o.Source == "turn.complete" {
			expected = "turn-total"
		}
		if usage["mode"] != "cumulative" || usage["unit"] != "token" || usage["input_cache_inclusion"] != "excludes-read-and-write" || usage["aggregation"] != expected || usage["billing_completeness"] != "unknown" {
			return o, invalid
		}
		schema := usage["source_schema"]
		if schema != "claude-mods-ModelUsage" && schema != "claude-mods-TurnUsage" {
			return o, invalid
		}
		normalization := str(meta(usage["normalization"]))
		switch normalization {
		case "runtime-defaults-omitted-counts-to-zero", "runtime-synthetic-failure-zeros", "runtime-partial-fork-total", "unknown-outcome-evidence":
		default:
			return o, invalid
		}
		ev.Warnings = append(ev.Warnings, normalization)
		counters := object(usage["counters"])
		valid := true
		for _, k := range tokenKeys["claude-messages"] {
			n := count(counters[k])
			if n == nil || *n > 9007199254740991 {
				valid = false
			} else {
				ev.RawUsage[k] = json.Number(strconv.FormatInt(*n, 10))
			}
		}
		if valid {
			ev.Tokens, _ = normalize(ev.RawUsage, "claude-messages")
			o.CompleteUsage = true
		} else {
			ev.RawUsage = map[string]any{}
			ev.Warnings = append(ev.Warnings, "normalized-usage-invalid")
		}
	} else {
		switch usage["state"] {
		case "unavailable", "invalid", "capture-failed":
			ev.Warnings = append(ev.Warnings, "normalized-usage-unavailable")
		default:
			return o, invalid
		}
	}
	if !o.CompleteUsage {
		counters := object(object(row["usage_details"])["readable_counters"])
		ev.Tokens.Input = evidenceCount(counters["input_tokens"])
		ev.Tokens.Output = evidenceCount(counters["output_tokens"])
		ev.Tokens.CacheRead = evidenceCount(counters["cache_read_input_tokens"])
		ev.Tokens.CacheWrite = evidenceCount(counters["cache_creation_input_tokens"])
		if ev.Tokens.CacheWrite != nil && *ev.Tokens.CacheWrite > 0 {
			ev.Tokens.Writes["unknown"] = ev.Tokens.CacheWrite
		}
	}
	if o.Source == "collector.api_request" {
		tel := object(row["telemetry"])
		if tel["usage_schema"] != "runtime-collector-api_request" || tel["aggregation"] != "summary-total" || tel["mode"] != "cumulative" || tel["token_unit"] != "token" || tel["input_cache_inclusion"] != "unknown" || tel["normalization"] != "runtime-summary-no-raw-provider-proof" {
			return o, invalid
		}
		ev.Tokens = Tokens{Input: evidenceCount(tel["input_tokens"]), Output: evidenceCount(tel["output_tokens"]), CacheRead: evidenceCount(tel["cache_read_tokens"]), CacheWrite: evidenceCount(tel["cache_creation_tokens"]), Writes: map[string]*int64{}}
		ev.SessionID = evidenceID(tel["session"])
		ev.RequestID = evidenceID(tel["provider_request"])
		ev.Warnings = append(ev.Warnings, "collector-input-cache-inclusion-unknown")
	}
	coverage := object(row["coverage"])
	if n := count(coverage["prior_capture_losses"]); n != nil && *n > 0 {
		ev.RawUsage["prior_capture_losses"] = *n
		ev.Warnings = append(ev.Warnings, "producer-capture-loss")
	}
	if len(object(row["outcome"])) > 0 {
		out := object(row["outcome"])
		if trigger := observedValue(out["compaction_trigger"]); trigger == "precompute" || trigger == "manual" || trigger == "auto" || trigger == "plugin" {
			ev.Warnings = append(ev.Warnings, "compaction-trigger-"+trigger.(string))
		}
	}
	ev.AccountingEvidence = projectV2Evidence(row, o)
	o.Event = ev
	return o, ""
}
func initializeIndependentEvidence(ctx context.Context, tx sqlRunner) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS independent_observations(path TEXT NOT NULL REFERENCES claude_metadata_sources(path) ON DELETE CASCADE,offset INTEGER NOT NULL,observation_id TEXT NOT NULL,operation_id TEXT NOT NULL,session TEXT NOT NULL,agent TEXT NOT NULL,source TEXT NOT NULL,phase TEXT NOT NULL,role TEXT NOT NULL,complete_usage INTEGER NOT NULL,stamp INTEGER NOT NULL,event TEXT NOT NULL,PRIMARY KEY(path,offset));
 CREATE INDEX IF NOT EXISTS independent_identity ON independent_observations(observation_id);
 CREATE INDEX IF NOT EXISTS independent_operation ON independent_observations(operation_id,session,agent);
 CREATE INDEX IF NOT EXISTS independent_time ON independent_observations(stamp);
 CREATE INDEX IF NOT EXISTS selected_transcript_uuid_safe ON selected_requests(CASE WHEN json_valid(event) THEN json_extract(event,'$.session_id') END,CASE WHEN json_valid(event) THEN json_extract(event,'$.entry_id') END);`)
	return err
}
func storeIndependent(ctx context.Context, tx sqlRunner, path, readPath string, offset int64, o operationObservation, workspace string, aliases ...string) error {
	ev := o.Event
	ev.Provenance = []Provenance{{PhysicalAgent: "claude", Path: readPath, Offset: offset, Aliases: aliases, SourceWorkspace: ptr(workspace)}}
	if workspace == "" {
		ev.Project = ptr("native:claude")
	} else {
		ev.Project = ptr(workspace)
	}
	ev.SourceWorkspace = ptr(workspace)
	ev.SourcePath = readPath
	ev.Offset = offset
	ev.EventID = o.ObservationID
	stamp, err := parseTime(str(ev.Timestamp))
	if err != nil {
		return fmt.Errorf("invalid observation time")
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO independent_observations(path,offset,observation_id,operation_id,session,agent,source,phase,role,complete_usage,stamp,event) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, path, offset, o.ObservationID, o.OperationID, o.Session, o.Agent, o.Source, o.Phase, o.Role, o.CompleteUsage, stamp.UnixMicro(), encode(ev))
	return err
}
