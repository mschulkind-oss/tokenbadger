package spend

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// Field-local safe availability survives independently of the normalized tuple.
// These counters overlap Tokens; they are never a second usage contribution.
func availability(v any, kind string, values string) map[string]any {
	m := object(v)
	out := map[string]any{}
	state, ok := m["state"].(string)
	if !ok {
		return map[string]any{"state": "unavailable", "reason": "not-reported"}
	}
	switch state {
	case "observed":
		source, ok := m["source"].(string)
		if !ok || !validEvidenceSource(v) {
			return map[string]any{"state": "invalid", "reason": "privacy-rejected"}
		}
		var value any
		switch kind {
		case "count":
			if n := count(m["value"]); n != nil && *n <= 9007199254740991 {
				value = *n
			}
		case "elapsed":
			if n, ok := m["value"].(json.Number); ok {
				if f, err := strconv.ParseFloat(string(n), 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) && f >= 0 && f <= 1e12 {
					value = n
				}
			}
		case "time":
			if timestamp := iso(m["value"]); timestamp != nil {
				value = *timestamp
			}
		case "id":
			if id := evidenceID(v); id != nil {
				value = *id
			}
		case "boolean":
			if b, ok := m["value"].(bool); ok {
				value = b
			}
		case "enum":
			if s, ok := m["value"].(string); ok {
				for _, candidate := range strings.Fields(values) {
					if s == candidate {
						value = s
					}
				}
			}
		}
		if value == nil {
			return map[string]any{"state": "invalid", "reason": "privacy-rejected"}
		}
		out["state"] = "observed"
		out["source"] = source
		out["value"] = value
	case "unavailable":
		reason, _ := m["reason"].(string)
		switch reason {
		case "api-not-exposed", "not-reported", "scope-not-visible", "no-invocation":
			out["state"] = state
			out["reason"] = reason
		default:
			out["state"] = "invalid"
			out["reason"] = "privacy-rejected"
		}
	case "invalid":
		out["state"] = state
		out["reason"] = "privacy-rejected"
	case "capture-failed":
		out["state"] = state
		out["reason"] = "snapshot-failed"
	default:
		out["state"] = "invalid"
		out["reason"] = "privacy-rejected"
	}
	return out
}
func projectV2Evidence(row map[string]any, o operationObservation) map[string]any {
	out := map[string]any{"observation_id": o.ObservationID, "operation_id": o.OperationID, "source": o.Source, "phase": o.Phase, "normalized_complete": o.CompleteUsage, "non_additive": true}
	usage := object(row["usage"])
	out["usage_state"] = usage["state"]
	if usage["state"] == "observed" {
		out["normalization"] = usage["normalization"]
		out["source_schema"] = usage["source_schema"]
		out["aggregation"] = usage["aggregation"]
		out["input_cache_inclusion"] = usage["input_cache_inclusion"]
	}
	counters := map[string]any{}
	readable := object(object(row["usage_details"])["readable_counters"])
	for _, k := range tokenKeys["claude-messages"] {
		counters[k] = availability(readable[k], "count", "")
	}
	out["readable_counters"] = counters
	ids := map[string]any{}
	identity := object(row["identity"])
	for _, k := range strings.Fields("session telemetry_session agent parent turn provider_request client_request provider_response provider_attempt transcript_row transcript_row_intent tool_use workflow_run") {
		ids[k] = availability(identity[k], "id", "")
	}
	out["identity"] = ids
	for _, k := range []string{"step", "workflow_agent_index"} {
		ids[k] = availability(identity[k], "count", "")
	}
	models := map[string]any{}
	for _, k := range strings.Fields("configured requested engine_step sent response resolved_agent parent_configured") {
		models[k] = safeModelEvidence(object(row["models"])[k])
	}
	out["models"] = models
	config := map[string]any{}
	for _, k := range strings.Fields("bedrock vertex gateway managed foundry mantle anthropic_aws anthropic_google") {
		config[k] = availability(object(row["configuration"])[k], "enum", "unset off on invalid unreadable")
	}
	out["configuration_intent"] = config
	request := object(row["request"])
	safeRequest := map[string]any{}
	for _, k := range strings.Fields("max_output_tokens timeout_ms message_count") {
		safeRequest[k] = availability(request[k], "count", "")
	}
	for _, k := range strings.Fields("background fork") {
		safeRequest[k] = availability(request[k], "boolean", "")
	}
	safeRequest["effort"] = availability(request["effort"], "enum", "low medium high xhigh max")
	if evidenceCount(request["effort"]) != nil {
		safeRequest["effort"] = availability(request["effort"], "count", "")
	}
	out["request_intent"] = safeRequest
	timing := object(row["timing"])
	safeTiming := map[string]any{"meaning": "local-hook-bracket-not-sdk"}
	for _, k := range strings.Fields("operation_started_at operation_ended_at") {
		if timestamp := iso(timing[k]); timestamp != nil {
			safeTiming[k] = *timestamp
		}
	}
	safeTiming["runtime_duration_ms"] = availability(timing["runtime_duration_ms"], "elapsed", "")
	out["timing"] = safeTiming
	provenance := object(row["provenance"])
	out["provenance"] = map[string]any{"plugin": availability(provenance["plugin"], "id", ""), "hook_tier": availability(provenance["hook_tier"], "enum", "prepend user append builtin core")}
	coverage := object(row["coverage"])
	safeCoverage := map[string]any{"attempts": "not-exposed", "partial_usage": "not-exposed", "cross_source_correlation": "unresolved", "snapshot_semantics": "not-a-charge"}
	if n := count(coverage["prior_capture_losses"]); n != nil && *n <= 9007199254740991 {
		safeCoverage["prior_capture_losses"] = *n
	}
	out["coverage"] = safeCoverage
	outcome := object(row["outcome"])
	safeOutcome := map[string]any{}
	for _, k := range strings.Fields("tokens_before tokens_after status") {
		safeOutcome[k] = availability(outcome[k], "count", "")
		if k == "status" {
			if n := count(object(outcome[k])["value"]); n != nil && *n > 599 {
				safeOutcome[k] = map[string]any{"state": "invalid", "reason": "privacy-rejected"}
			}
		}
	}
	for _, k := range strings.Fields("is_answered is_aborted") {
		safeOutcome[k] = availability(outcome[k], "boolean", "")
	}
	for k, allowed := range map[string]string{
		"value":              "appended append-denied turn-completed agent-started agent-denied compaction-skipped answered api-error aborted empty-reply nothing-to-fork compacted response-reported no-usage-reported summary-reported result-reported downstream-rejected cancelled",
		"model_reason":       "api-error aborted empty-reply nothing-to-fork",
		"turn_reason":        "answer aborted refusal error",
		"error_code":         "authentication_failed oauth_org_not_allowed account_on_hold verification_required billing_error rate_limit overloaded invalid_request model_not_found server_error unknown max_output_tokens cloud_credential_error",
		"stop_reason":        "end_turn max_tokens stop_sequence tool_use pause_turn compaction refusal model_context_window_exceeded",
		"compaction_trigger": "manual auto plugin precompute",
	} {
		safeOutcome[k] = availability(outcome[k], "enum", allowed)
	}
	out["outcome"] = safeOutcome
	coverage = object(row["coverage"])
	if n := count(coverage["prior_capture_losses"]); n != nil && *n <= 9007199254740991 {
		out["prior_capture_losses"] = *n
	}
	// Collector availability uses different normalization and unknown cache inclusion.
	if o.Source == "collector.api_request" {
		tel := object(row["telemetry"])
		safeTelemetry := map[string]any{"normalization": "runtime-summary-no-raw-provider-proof", "input_cache_inclusion": "unknown", "aggregation": "summary-total"}
		for _, k := range strings.Fields("input_tokens output_tokens cache_read_tokens cache_creation_tokens") {
			safeTelemetry[k] = availability(tel[k], "count", "")
		}
		for _, k := range strings.Fields("duration_ms ttft_ms") {
			safeTelemetry[k] = availability(tel[k], "elapsed", "")
		}
		safeTelemetry["logged_at"] = availability(tel["logged_at"], "time", "")
		for _, k := range strings.Fields("session provider_request client_request") {
			safeTelemetry[k] = availability(tel[k], "id", "")
		}
		out["telemetry"] = safeTelemetry
	}
	return out
}
