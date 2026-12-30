package derive

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
)

// Counts describe exported evidence, never inferred server settings or temporal joins.
type ReadinessCount struct {
	Known         int            `json:"known"`
	Unknown       int            `json:"unknown"`
	Conflict      int            `json:"conflict"`
	NotApplicable int            `json:"not_applicable"`
	Reasons       map[string]int `json:"reasons"`
}

type CaptureReadinessGap struct {
	Field        string `json:"field"`
	Severity     string `json:"severity"`
	Affected     int    `json:"affected"`
	Denominator  int    `json:"denominator"`
	Owner        string `json:"fix_owner"`
	Action       string `json:"next_action"`
	Recoverable  string `json:"history_recoverable"`
	Availability string `json:"evidence_availability"`
}

type RouteReadiness struct {
	Route       string                    `json:"route"`
	Grain       string                    `json:"grain"`
	Denominator int                       `json:"denominator"`
	Fields      map[string]ReadinessCount `json:"fields"`
	Gaps        []CaptureReadinessGap     `json:"gaps"`
	Descriptive string                    `json:"descriptive_client_speed"`
	Settings    string                    `json:"settings_workload_matched"`
	Attribution string                    `json:"exact_sdk_attempt_attribution"`
	Upstream    string                    `json:"upstream_provider_readiness"`
}

type Readiness struct {
	Status           string           `json:"status"`
	Partial          bool             `json:"partial"`
	DenominatorScope string           `json:"denominator_scope"`
	Routes           []RouteReadiness `json:"routes"`
	Checklist        []string         `json:"capture_checklist"`
}

var readinessFields = []string{"requested_thinking", "serialized_reasoning_semantics", "reasoning_mode", "reasoning_effort", "reasoning_budget_tokens", "reasoning_display", "output_limit_tokens", "streaming", "usage_cache_convention", "completion", "returned_model", "transport_activation", "exact_sdk_core_join", "upstream_attribution"}

func baseFields(s sample) map[string]string {
	f := map[string]string{}
	for _, k := range readinessFields {
		f[k] = "producer_field_absent"
	}
	if s.completed != nil && s.reason == "" {
		f["completion"] = "known"
	}
	if s.prompt != nil && s.cache != nil {
		f["usage_cache_convention"] = "known"
	}
	if s.returned != "" && s.returned != "unknown" {
		f["returned_model"] = "known"
	}
	f["exact_sdk_core_join"] = "producer_field_absent"
	f["upstream_attribution"] = "provider_analytics_not_supplied"
	return f
}

func sdkFields(x local.SDKObservation, s sample) map[string]string {
	f := baseFields(s)
	switch x.Activation {
	case "enabled":
		f["transport_activation"] = "known"
	case "disabled":
		f["transport_activation"] = "capture_disabled"
	case "unsupported":
		f["transport_activation"] = "runtime_unsupported"
	}
	return f
}

func rawFields(x local.ComparisonRequest, s sample) map[string]string {
	f := baseFields(s)
	if x.RequestedSettings == nil {
		f["requested_thinking"] = "collector_omitted_existing_metadata"
		return f
	}
	switch x.RequestedSettings.Status {
	case "known":
		f["requested_thinking"] = "known"
	case "conflict":
		f["requested_thinking"] = "conflict"
	default:
		f["requested_thinking"] = "collector_omitted_existing_metadata"
		if x.RequestedSettings.Reason != nil {
			f["requested_thinking"] = *x.RequestedSettings.Reason
		}
	}
	return f
}

func coreSamples(e local.CoreEvidence) []sample {
	out := []sample{}
	for _, x := range e.Attempts {
		if x["grain"] != "transport_generation_attempt" {
			continue
		}
		tm, u, settings := record(x["timing"]), record(x["usage"]), record(x["effective_settings"])
		var t time.Time
		switch raw := x["time"].(type) {
		case time.Time:
			t = raw
		case string:
			if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
				t = parsed
			} else if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
				t = parsed
			}
		}
		s := sample{provider: label(x, "requested_provider"), repo: label(x, "repo"), model: label(x, "selected_model"), returned: label(x, "returned_model"), source: label(x, "source_format"), grain: "transport_generation_attempt", boundary: label(x, "transport") + ":" + label(tm, "observation_point") + "->" + label(tm, "completion_boundary"), outcome: label(x, "outcome"), time: t, output: numeric(u, "output"), completed: numeric(tm, "completed_offset_ms"), content: numeric(tm, "first_content_offset_ms"), reasoning: numeric(tm, "first_reasoning_offset_ms"), visible: numeric(tm, "first_visible_text_offset_ms")}
		if label(x, "disposition") == "excluded_conflict" {
			s.reason = "identity_conflict"
		} else if s.outcome != "success" {
			s.reason = "outcome_" + s.outcome
		} else if label(x, "purpose") != "assistant" {
			s.reason = "non_assistant_purpose"
		} else if label(tm, "completion_boundary") != "adapter_terminal" {
			s.reason = "unsupported_transport_boundary"
		}
		input, read, write := numeric(u, "input"), numeric(u, "cache_read"), numeric(u, "cache_write")
		if input != nil && read != nil && write != nil {
			p := *input
			switch label(u, "input_count_convention") {
			case "excludes_cache":
				p += *read + *write
			case "includes_cache":
			default:
				input = nil
			}
			if input != nil {
				s.prompt = &p
				if p > 0 {
					c := *read / p
					s.cache = &c
				}
			}
		}
		// Serialized fields remain distinct from requested-level cohorts, including unknowns and API semantics.
		b, err := json.Marshal(settings)
		if err != nil {
			s.settings = "serialized:" + label(x, "api") + ":invalid"
		} else {
			s.settings = "serialized:" + label(x, "api") + ":" + string(b)
		}
		s.fields = baseFields(s)
		s.fields["transport_activation"] = "known"
		for _, k := range readinessFields {
			if v, ok := settings[k]; ok {
				m := record(v)
				s.fields[k] = label(m, "availability")
				if s.fields[k] == "known_serialized" {
					s.fields[k] = "known"
				}
				if s.fields[k] == "" {
					s.fields[k] = "producer_field_absent"
				}
			}
		}
		if s.fields["reasoning_mode"] == "known" || s.fields["reasoning_effort"] == "known" {
			s.fields["serialized_reasoning_semantics"] = "known"
		}
		out = append(out, s)
	}
	return out
}

func availability(field, grain string, c ReadinessCount) string {
	if c.Reasons["collector_omitted_existing_metadata"] > 0 {
		return "existing_producer_metadata_requires_recollection"
	}
	if field == "upstream_attribution" {
		return "external_provider_analytics_required"
	}
	if field == "exact_sdk_core_join" {
		return "historical_producer_identity_absent"
	}
	if grain == "transport_generation_attempt" {
		return "consumer_ingests_recorded_fields_missing_producer_capability_or_value"
	}
	if field == "requested_thinking" && grain == "legacy_tokrate" {
		return "consumer_extracted_ancestry_unresolved_or_conflicting"
	}
	return "not_available_on_this_grain_no_temporal_attachment"
}

func gapFix(field, grain string) (string, string, string) {
	switch field {
	case "requested_thinking":
		if grain == "legacy_tokrate" {
			return "consumer", "Recollect original Pi trees with ancestry metadata; gaps/conflicts remain unknown.", "only if original ancestry survives"
		}
		return "producer", "Workflow producer must snapshot allowlisted invocation reasoning/maxTokens/thinkingBudgets at start and close, with version capability; never serialize options/context.", "no for historical absent options"
	case "exact_sdk_core_join":
		return "producer", "Expose shared logical-request identity after SDK correlation assembly; preserve retry identity. Never join by timestamps.", "no for historical null identities"
	case "upstream_attribution":
		return "provider_analytics", "Obtain authenticated current-day OpenRouter analytics/meta and analytics/query privately; endpoint hostname is not upstream attribution.", "provider retention dependent"
	case "transport_activation":
		return "deployment", "Configure private PI_API_PERFORMANCE_DIR in the actual jail and restart Pi/workflow; supply --performance-dir and --performance-repo to collect.", "no for uncaptured attempts"
	case "completion", "usage_cache_convention", "returned_model":
		return "producer", "Capture per-call normalized usage/cache conventions, returned model and compatible completion boundary; preserve unknown versus zero.", "only if original metadata survives"
	default:
		return "producer", "Supply standalone core attempts with serialized payload settings; producer must attest field presence/API capability. Requested levels are not effective settings; generic sampling needs allowlisted producer extension.", "only if original attempts survive"
	}
}

func readiness(ss []sample, routes []string, grain string, min int, partial, hasSource bool) Readiness {
	r := Readiness{Status: "NOT settings-ready", Partial: partial, DenominatorScope: "selected window/model/routes/grains; exported rows (capped inputs are lower bounds); grains nonadditive", Routes: []RouteReadiness{}, Checklist: []string{
		"For future capture only: umask 077; mkdir -p -m 0700 \"$HOME/pi/agent/performance\"; chmod 0700 \"$HOME/pi/agent/performance\"; export PI_API_PERFORMANCE_DIR=\"$HOME/pi/agent/performance\". Use the actual writable jail HOME; restart the actual Pi/workflow process in this environment. performanceDirectory:null disables capture. Collection never activates recording.",
		"Collect with --performance-dir ABSOLUTE_PRIVATE_DIRECTORY --performance-repo REPO --repo REPO --since FIXED_RFC3339 --as-of FIXED_RFC3339 --limit 0; compare --input evidence.json --grain all with identical bounds. Retain exit-2 artifacts. No root supplied does not prove no recording exists elsewhere.",
		"Upgrade workflow producer to capture allowlisted requested options and a shared SDK/core logical-ID hook; preserve retries. Historical options/identities cannot be invented from output tokens or today's config.",
		"Capture new OpenRouter workflow samples in matching workloads/settings (minimum five per route/cohort); missing route samples block matching. Obtain private current-day upstream analytics attribution separately.",
		"Archive attempts privately before rotation (default four 8 MiB files); require durable loss/unfinished-attempt health and field-presence capabilities from producer. Terminal records alone cannot prove capture completeness."}}
	grains := map[string]bool{}
	for _, s := range ss {
		grains[s.grain] = true
	}
	if grain != "all" {
		grains[grain] = true
	} else if len(grains) == 0 {
		grains["sdk_stream_invocation"] = true
	}
	keys := []string{}
	for k := range grains {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, route := range routes {
		for _, g := range keys {
			v := RouteReadiness{Route: route, Grain: g, Fields: map[string]ReadinessCount{}, Gaps: []CaptureReadinessGap{}, Descriptive: "unavailable", Settings: "blocked", Attribution: "unavailable", Upstream: "unavailable"}
			for _, k := range readinessFields {
				v.Fields[k] = ReadinessCount{Reasons: map[string]int{}}
			}
			for _, s := range ss {
				if s.provider != route || s.grain != g {
					continue
				}
				v.Denominator++
				if s.completed != nil && s.reason == "" {
					v.Descriptive = "available_noncausal"
				}
				for _, k := range readinessFields {
					c := v.Fields[k]
					state := s.fields[k]
					if state == "" {
						state = "producer_field_absent"
					}
					if k == "transport_activation" && !hasSource && state != "known" && state != "capture_disabled" && state != "runtime_unsupported" {
						state = "attempt_source_not_supplied"
					}
					switch state {
					case "known":
						c.Known++
					case "conflict", "invalid":
						c.Conflict++
					case "not_applicable":
						c.NotApplicable++
					default:
						c.Unknown++
						c.Reasons[state]++
					}
					v.Fields[k] = c
				}
			}
			for _, k := range readinessFields {
				c := v.Fields[k]
				missing := c.Unknown + c.Conflict
				if missing == 0 {
					continue
				}
				severity := "hard_settings_match"
				if k == "reasoning_budget_tokens" || k == "reasoning_display" || k == "reasoning_mode" || k == "reasoning_effort" {
					severity = "optional_conditional_unresolved"
				}
				if k == "requested_thinking" && g == "transport_generation_attempt" {
					severity = "optional_separate_requested_grain"
				}
				if k == "exact_sdk_core_join" {
					severity = "hard_sdk_transport_claim"
				}
				if k == "upstream_attribution" {
					severity = "hard_upstream_claim"
				}
				if k == "transport_activation" {
					severity = "hard_capture_completeness"
				}
				owner, action, recoverable := gapFix(k, g)
				if k == "requested_thinking" && c.Reasons["collector_omitted_existing_metadata"] > 0 {
					owner = "consumer"
				}
				v.Gaps = append(v.Gaps, CaptureReadinessGap{k, severity, missing, v.Denominator, owner, action, recoverable, availability(k, g, c)})
			}
			if v.Denominator < min {
				v.Gaps = append(v.Gaps, CaptureReadinessGap{"route_samples", "hard_settings_match", v.Denominator, v.Denominator, "deployment", fmt.Sprintf("Capture at least %d eligible samples per route in the same settings/workload cohort; available %d.", min, v.Denominator), "new capture required", "insufficient_route_samples"})
			}
			hardSettingsGap := false
			for _, g := range v.Gaps {
				if g.Severity == "hard_settings_match" {
					hardSettingsGap = true
					break
				}
			}
			if v.Denominator >= min && !hardSettingsGap {
				v.Settings = "ready"
			}
			if v.Denominator > 0 {
				if c := v.Fields["exact_sdk_core_join"]; c.Unknown == 0 && c.Conflict == 0 {
					v.Attribution = "available"
				}
				if c := v.Fields["upstream_attribution"]; c.Unknown == 0 && c.Conflict == 0 {
					v.Upstream = "available"
				}
			}
			r.Routes = append(r.Routes, v)
		}
	}
	if len(r.Routes) > 0 {
		allReady := true
		for _, v := range r.Routes {
			if v.Settings != "ready" {
				allReady = false
				break
			}
		}
		if allReady {
			r.Status = "settings-ready"
		}
	}
	return r
}

// CaptureReadiness uses complete pre-cap rows, so collect/report denominators survive detail caps.
func CaptureReadiness(r local.Result) Readiness {
	in := local.ComparisonInput{CoreEvidence: r.CoreEvidence, SDK: r.SDKObservations}
	for _, x := range r.Observations {
		session := ""
		if x.Session != "" {
			session = local.SessionKey(x.Session)
		}
		in.Requests = append(in.Requests, local.ComparisonRequest{Observation: x, SessionKey: session})
	}
	ss := samples(in)
	set := map[string]bool{}
	for _, s := range ss {
		set[s.provider] = true
	}
	routes := []string{}
	for k := range set {
		routes = append(routes, k)
	}
	sort.Strings(routes)
	partial := false
	for _, w := range r.Warnings {
		if w.Code != "missing_default_root" {
			partial = true
		}
	}
	return readiness(ss, routes, "all", 5, partial, len(r.CoreEvidence.Sources) > 0)
}

func RenderReadiness(r Readiness) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n## Comparison readiness: %s\n\nPartial evidence: %t. %s. Requested matching is not serialized/server-applied parity. Unknown settings are never equivalent.\n", r.Status, r.Partial, r.DenominatorScope)
	for _, v := range r.Routes {
		fmt.Fprintf(&b, "\n- %s / %s n=%d: descriptive=%s; settings=%s; exact SDK/core=%s; upstream=%s\n", v.Route, v.Grain, v.Denominator, v.Descriptive, v.Settings, v.Attribution, v.Upstream)
		for _, k := range readinessFields {
			c := v.Fields[k]
			reasons, _ := json.Marshal(c.Reasons)
			fmt.Fprintf(&b, "  - %s: missing=%d/%d known=%d conflict=%d not-applicable=%d reasons=%s\n", k, c.Unknown+c.Conflict, v.Denominator, c.Known, c.Conflict, c.NotApplicable, reasons)
		}
		for _, g := range v.Gaps {
			fmt.Fprintf(&b, "  - %s [%s] %d/%d; owner=%s; action: %s History: %s.\n", g.Field, g.Severity, g.Affected, g.Denominator, g.Owner, g.Action, g.Recoverable)
		}
	}
	if len(r.Routes) == 0 {
		b.WriteString("\nNo route samples: comparison readiness blocked; capture both requested routes.\n")
	}
	b.WriteString("\n### Capture checklist\n\n")
	for _, s := range r.Checklist {
		fmt.Fprintf(&b, "- %s\n", s)
	}
	return b.String()
}
