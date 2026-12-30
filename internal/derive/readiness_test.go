package derive

import (
	"encoding/json"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"strings"
	"testing"
)

func TestReadinessNoRoutesProminent(t *testing.T) {
	r, code, err := Compare(local.ComparisonInput{Schema: 3}, CompareOptions{Left: "deepseek", Right: "openrouter", Model: "deepseek-v4.1-flash", Grain: "all", Min: 5, PromptBin: 100000, OutputBin: 1000, CacheBin: .1})
	if err != nil || code != 2 {
		t.Fatalf("%v %d", err, code)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"comparison_readiness"`) {
		t.Fatal("missing comparison_readiness")
	}
	text := RenderComparisonText(r)
	if !strings.Contains(text, "NOT settings-ready") || strings.Index(text, "Capture checklist") > strings.Index(text, "Route populations") {
		t.Fatal("readiness not prominent")
	}
}

func TestReadinessCountsPartialAndUnknownNotEquivalent(t *testing.T) {
	in, o := compareFixture()
	in.Limited = true
	o.AllowPartial = true
	in.SDK[0].Activation = "disabled"
	in.SDK[1].Activation = "unsupported"
	r, code, err := Compare(in, o)
	if err != nil || code != 2 || !r.Readiness.Partial {
		t.Fatal(code, err)
	}
	for _, route := range r.Readiness.Routes {
		if route.Denominator != 5 || route.Fields["requested_thinking"].Unknown != 5 || route.Fields["output_limit_tokens"].Unknown != 5 || route.Fields["exact_sdk_core_join"].Unknown != 5 {
			t.Fatal(route)
		}
		if route.Settings != "blocked" {
			t.Fatal("unknown settings equivalent", route)
		}
	}
	if r.Cohorts[0].RequestedMatch || r.Cohorts[0].EffectiveParity {
		t.Fatal("unknown settings equivalent")
	}
	if r.Readiness.Routes[0].Fields["transport_activation"].Reasons["capture_disabled"] != 1 || r.Readiness.Routes[0].Fields["transport_activation"].Reasons["runtime_unsupported"] != 1 {
		t.Fatal(r.Readiness)
	}
}

func TestCoreComparisonSeparateSettingsAndBoundaries(t *testing.T) {
	in, o := compareFixture()
	o.Grain = "all"
	at := in.SDK[0].Time
	for _, route := range []string{"deepseek", "openrouter"} {
		for i := 0; i < 5; i++ {
			cap := 384000.
			if route == "openrouter" {
				cap = 943718.
			}
			in.Attempts = append(in.Attempts, local.CoreRecord{"grain": "transport_generation_attempt", "requested_provider": route, "selected_model": "deepseek-flash", "returned_model": "deepseek-flash", "repo": "repo", "source_format": "pi_core_performance_v1", "time": at, "purpose": "assistant", "outcome": "success", "transport": "http", "api": "openai-completions", "timing": local.CoreRecord{"completion_boundary": "adapter_terminal", "observation_point": "adapter_parsed_event", "completed_offset_ms": 1000.}, "usage": local.CoreRecord{"input": 100., "output": 200., "cache_read": 900., "cache_write": 0., "input_count_convention": "excludes_cache"}, "effective_settings": local.CoreRecord{"reasoning_effort": local.CoreRecord{"value": "high", "availability": "known_serialized"}, "output_limit_tokens": local.CoreRecord{"value": cap, "availability": "known_serialized"}, "streaming": local.CoreRecord{"value": true, "availability": "known_serialized"}}})
		}
	}
	// A connection must not count as a generation or completion.
	in.Attempts = append(in.Attempts, local.CoreRecord{"grain": "transport_connection", "requested_provider": "deepseek"})
	r, _, err := Compare(in, o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Left.Population != 10 || len(r.Boundaries) != 2 || r.Left.CompletionMS.P50 != nil {
		t.Fatal("grains pooled", r.Left, r.Boundaries)
	}
	coreCohorts := 0
	for _, c := range r.Cohorts {
		if strings.HasPrefix(c.Boundary, "transport_") {
			coreCohorts++
			if c.Comparable {
				t.Fatal("different caps matched")
			}
		}
	}
	if coreCohorts != 2 {
		t.Fatal(coreCohorts)
	}
	for _, route := range r.Readiness.Routes {
		if route.Grain == "transport_generation_attempt" {
			if route.Denominator != 5 || route.Fields["output_limit_tokens"].Known != 5 || route.Fields["requested_thinking"].Unknown != 5 {
				t.Fatal(route)
			}
		}
	}
	in.CoreEvidence.Limited = true
	o.AllowPartial = false
	if _, _, err := Compare(in, o); err == nil {
		t.Fatal("core capped input accepted")
	}
}

func TestCaptureReadinessPreCapCounts(t *testing.T) {
	in, _ := compareFixture()
	r := CaptureReadiness(local.Result{SDKObservations: in.SDK})
	if len(r.Routes) != 2 || r.Routes[0].Denominator != 5 {
		t.Fatal(r)
	}
}

func TestReadinessLegacyMetadataAndPartialRecording(t *testing.T) {
	in, o := compareFixture()
	in.Warnings = []local.Warning{{Code: "workflow_recording_unobserved", Count: 1}}
	in.Requests = []local.ComparisonRequest{{Observation: local.Observation{Provider: "deepseek", Model: "deepseek-flash", Time: in.SDK[0].Time}}}
	o.Grain = "all"
	r, _, err := Compare(in, o)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Readiness.Partial || r.Schema != 2 {
		t.Fatal(r.Readiness, r.Schema)
	}
	found := false
	for _, v := range r.Readiness.Routes {
		if v.Route == "deepseek" && v.Grain == "legacy_tokrate" {
			found = true
			if v.Fields["requested_thinking"].Reasons["collector_omitted_existing_metadata"] != 1 {
				t.Fatal(v)
			}
			for _, g := range v.Gaps {
				if g.Field == "requested_thinking" && g.Owner != "consumer" {
					t.Fatal(g)
				}
			}
		}
	}
	if !found {
		t.Fatal("missing legacy grain")
	}
	text := RenderComparisonText(r)
	for _, part := range []string{"output_limit_tokens: missing=5/5", "hard_settings_match", "optional_conditional_unresolved", "owner=producer", "PI_API_PERFORMANCE_DIR", "analytics/query", "NOT settings-ready"} {
		if !strings.Contains(text, part) {
			t.Fatal("missing prominent diagnosis", part)
		}
	}
}

func TestReadinessReadyWhenAllFieldsKnownAndRecordErrors(t *testing.T) {
	if got := record(func() {}); got != nil {
		t.Fatalf("expected nil for unmarshalable value, got %+v", got)
	}
	fields := map[string]string{}
	for _, k := range readinessFields {
		fields[k] = "known"
	}
	completed := 500.0
	var ss []sample
	for i := 0; i < 5; i++ {
		ss = append(ss, sample{
			provider:  "deepseek",
			grain:     "transport_generation_attempt",
			completed: &completed,
			fields:    fields,
		})
	}
	r := readiness(ss, []string{"deepseek"}, "transport_generation_attempt", 5, false, true)
	if r.Status != "settings-ready" {
		t.Fatalf("readiness Status = %q, want settings-ready", r.Status)
	}
	if len(r.Routes) != 1 || r.Routes[0].Settings != "ready" || r.Routes[0].Attribution != "available" || r.Routes[0].Upstream != "available" {
		t.Fatalf("unexpected route readiness: %+v", r.Routes)
	}
	// coreSamples handles RFC3339 string time without JSON round-trip error swallowing.
	cs := coreSamples(local.CoreEvidence{Attempts: []local.CoreRecord{
		{
			"grain":              "transport_generation_attempt",
			"requested_provider": "deepseek",
			"time":               "2026-10-10T12:00:00Z",
			"purpose":            "assistant",
			"outcome":            "success",
			"timing":             local.CoreRecord{"completion_boundary": "adapter_terminal", "completed_offset_ms": 100.0},
			"usage":              local.CoreRecord{"input": 10.0, "cache_read": 0.0, "cache_write": 0.0, "input_count_convention": "excludes_cache"},
			"effective_settings": local.CoreRecord{"streaming": local.CoreRecord{"availability": "known_serialized"}},
		},
	}})
	if len(cs) != 1 || cs[0].time.IsZero() {
		t.Fatalf("coreSamples failed to parse RFC3339 string time: %+v", cs)
	}
}
