package derive

import (
	"encoding/json"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"reflect"
	"strings"
	"testing"
	"time"
)

func count(n int64) local.Token   { return local.Token{Value: &n, Fidelity: "sdk_normalized"} }
func duration(n float64) *float64 { return &n }
func compareFixture() (local.ComparisonInput, CompareOptions) {
	at, _ := time.Parse(time.RFC3339, "2026-10-03T00:00:00Z")
	base := local.SDKObservation{Grain: "sdk_stream_invocation", Role: "request_evidence", Disposition: "nonadditive_evidence", Pairing: "paired", Model: "deepseek-v4.1-flash", ReturnedModel: "unknown", Repo: "repo", Source: "pi-workflow-run-v2", Outcome: "success", Time: at, StartBoundary: "sdk_stream_invocation", CompletionBoundary: "sdk_stream_result", ReasoningSettings: "unknown", CompletedMS: duration(1000), FirstContentMS: duration(100), Tokens: local.Tokens{Input: count(100), Output: count(200), CacheRead: count(900), CacheWrite: count(0), Reasoning: count(100), Total: count(1200)}}
	in := local.ComparisonInput{Schema: 3, SDK: []local.SDKObservation{}, Requests: []local.ComparisonRequest{}}
	for _, route := range []string{"deepseek", "openrouter"} {
		for i := 0; i < 5; i++ {
			x := base
			x.Provider = route
			x.Key = route + string(rune('a'+i))
			x.CompletedMS = duration(float64(i+1) * 1000)
			if route == "openrouter" {
				x.Model = "deepseek/deepseek-v4.1-flash-20260910"
			}
			in.SDK = append(in.SDK, x)
		}
	}
	return in, CompareOptions{Left: "deepseek", Right: "openrouter", Model: "deepseek-v4.1-flash", Grain: "sdk_stream_invocation", PromptBin: 100000, OutputBin: 1000, CacheBin: .1, Min: 5}
}
func TestCompareDeployedDirectFlashAlias(t *testing.T) {
	in, o := compareFixture()
	for i := range in.SDK {
		if in.SDK[i].Provider == "deepseek" {
			in.SDK[i].Model = "deepseek-flash"
		}
	}
	r, code, err := Compare(in, o)
	if err != nil || code != 0 || r.Left.Population != 5 || r.MatchedLeft != 5 || r.MatchedRight != 5 {
		t.Fatalf("deployed direct alias excluded: left=%d matched=%d/%d code=%d err=%v", r.Left.Population, r.MatchedLeft, r.MatchedRight, code, err)
	}
}

func TestCompareMatchedMechanicalMetrics(t *testing.T) {
	in, o := compareFixture()
	r, code, e := Compare(in, o)
	if e != nil || code != 0 || r.MatchedLeft != 5 || r.MatchedRight != 5 || len(r.Cohorts) != 1 || !r.Cohorts[0].Comparable {
		t.Fatalf("%+v %d %v", r, code, e)
	}
	if *r.Left.CompletionMS.P50 != 3000 || *r.Left.CompletionMS.P90 != 5000 || *r.Left.OutputRate.P50 != 200.0/3 || *r.Left.WeightedRate != 1000.0/15 {
		t.Fatal("wrong quantiles/numerator", r.Left)
	}
	// Reasoning is a subset, never added to output or throughput.
	if *r.Left.Output.P50 != 200 {
		t.Fatal(r.Left.Output)
	}
	again, _, _ := Compare(in, o)
	if !reflect.DeepEqual(r, again) {
		t.Fatal("nondeterministic")
	}
}
func TestCompareUnknownsOverlapAndBoundaries(t *testing.T) {
	in, o := compareFixture()
	in.SDK[0].SessionKey = "hashed-session"
	in.Requests = append(in.Requests, local.ComparisonRequest{Observation: local.Observation{Provider: "deepseek", Model: "deepseek-v4.1-flash", Time: in.SDK[0].Time}, SessionKey: "hashed-session"})
	in.SDK[1].Tokens.Output = local.Token{}
	in.SDK[2].Tokens.CacheRead = local.Token{}
	in.SDK[3].CompletedMS = nil
	in.SDK[4].Pairing = "close_only"
	in.SDK[5].CompletionBoundary = "sdk_message_end"
	in.SDK[6].Pairing = "open"
	in.SDK[7].Outcome = "error"
	r, code, e := Compare(in, o)
	if e != nil || code != 2 || r.MatchedLeft != 0 {
		t.Fatalf("%+v %d %v", r, code, e)
	}
	if r.Left.Population != 6 || r.Left.Exclusions["raw_session_sdk_overlap_unresolved"] != 1 || r.Left.Exclusions["unknown_output"] != 1 || r.Left.Exclusions["missing_start"] != 1 || r.Right.Exclusions["missing_close"] != 1 || r.Right.Exclusions["outcome_error"] != 1 {
		t.Fatal("missing denominators", r.Left, r.Right)
	}
	if r.OverallBoundary != "mixed_boundaries_not_pooled" || r.Left.CompletionMS.P50 != nil || r.Left.Prompt.P50 != nil || r.Left.Output.P50 != nil || r.Left.CacheShare.P50 != nil {
		t.Fatal("mixed boundaries pooled", r.Left)
	}
	found := false
	for _, b := range r.Boundaries {
		if b.Boundary == "sdk_stream_invocation:sdk_stream_invocation->sdk_stream_result" {
			found = true
			if b.Left.CompletionMS.Eligible != 3 || b.Left.OutputRate.Eligible != 2 || b.Left.Prompt.P50 == nil {
				t.Fatal("eligibility", b.Left)
			}
		}
	}
	if !found {
		t.Fatal("boundary summary missing")
	}
	for _, c := range r.Cohorts {
		if c.Comparable {
			t.Fatal("unknown/mixed boundary cohort claimed sufficient")
		}
	}
}
func TestCompareRejectCappedSchemaWindowAlias(t *testing.T) {
	in, o := compareFixture()
	in.Limited = true
	if _, _, e := Compare(in, o); e == nil {
		t.Fatal("accepted capped")
	}
	o.AllowPartial = true
	if r, code, e := Compare(in, o); e != nil || code != 2 || r.Status != "partial_observational_matched_cohorts" {
		t.Fatal(r, code, e)
	}
	in.Limited = false
	in.Schema = 2
	if _, _, e := Compare(in, o); e == nil {
		t.Fatal("old schema")
	}
	in.Schema = 3
	in.Since = in.SDK[0].Time
	if _, _, e := Compare(in, o); e == nil {
		t.Fatal("window outside input")
	}
	o.Since = in.Since
	if _, code, e := Compare(in, o); e != nil || code != 0 {
		t.Fatal(code, e)
	}
	in.SDK[0].Model = "my-deepseek-v4.1-flash-wrapper"
	r, _, _ := Compare(in, o)
	if r.Left.Population != 4 {
		t.Fatal("substring classification")
	}
	in.SDK = nil
	in.Requests = nil
	r, code, e := Compare(in, o)
	if e != nil || code != 2 || r.Left.CompletionMS.P50 != nil {
		t.Fatal("empty is zero", r, code, e)
	}
}
func TestCompareRawLegacyAndSDKNeverBlend(t *testing.T) {
	in, o := compareFixture()
	o.Grain = "all"
	a, b := int64(1000), int64(3000)
	in.Requests = []local.ComparisonRequest{{Observation: local.Observation{Provider: "deepseek", Model: o.Model, Time: in.SDK[0].Time, SourceKind: "pi_session", Tokens: in.SDK[0].Tokens, Performance: &local.Performance{RatesFrom: "usage", AnchoredBy: "turn_start", TurnStartedAt: &a, EndedAt: &b, TTFTMS: duration(80)}}}}
	r, _, e := Compare(in, o)
	if e != nil || r.Left.Population != 6 || len(r.Cohorts) != 2 {
		t.Fatal(r, e)
	}
	for _, c := range r.Cohorts {
		if c.Source == "pi_session" && c.Comparable {
			t.Fatal("legacy/SKD mixed")
		}
	}
	// Text must report cohort metrics, not a winner or raw identifiers.
	bts, _ := json.Marshal(r)
	if len(bts) == 0 || RenderComparisonText(r) == "" {
		t.Fatal("render")
	}
}
func TestPromptNormalizedTotalFallback(t *testing.T) {
	p, c := promptCounts(local.Tokens{Input: count(100), Output: count(200), CacheRead: count(900), Total: count(1200)})
	if p == nil || *p != 1000 || c == nil || *c != .9 {
		t.Fatal(p, c)
	}
}

func TestSDKConflictedEvidenceExcludedFromComparisonAndSummary(t *testing.T) {
	in, o := compareFixture()
	in.SDK[0].Disposition = "excluded_conflict"
	in.SDK[0].Pairing = "conflict"
	r, code, e := Compare(in, o)
	if e != nil || code != 2 || r.Left.OutputRate.Eligible != 4 || r.Left.Exclusions["identity_conflict"] != 1 {
		t.Fatal("conflict eligible for comparison", r, code, e)
	}
	summaries := SummarizeSDK(in.SDK)
	found := false
	for _, s := range summaries {
		if s.Provider == "deepseek" {
			found = true
			if s.Units != 4 || s.ConflictedViews != 1 {
				t.Fatal("conflict added to SDK summary", s)
			}
		}
	}
	if !found {
		t.Fatal("missing SDK summary")
	}
}

func TestRawComparisonRequestedSettingsProvenance(t *testing.T) {
	level := "low"
	known := &local.RequestedSettings{ThinkingLevel: &level, Provenance: "pi_parent_ancestry", Status: "known", Ancestry: "complete"}
	conflict := *known
	conflict.Status = "conflict"
	in := local.ComparisonInput{Requests: []local.ComparisonRequest{
		{Observation: local.Observation{RequestedSettings: known}},
		{Observation: local.Observation{RequestedSettings: &conflict}},
		{Observation: local.Observation{}},
	}}
	got := samples(in)
	if got[0].settings != known.CohortKey() || got[0].settings == got[1].settings || got[2].settings != "unknown" {
		t.Fatalf("settings strata: %+v", got)
	}
}

func TestRenderComparisonTextNilBlendedPerMUSD(t *testing.T) {
	blended := 0.003
	r := Comparison{
		Status: "ok",
		Counterfactuals: &pricing.CounterfactualSuite{
			BaselineCard: "v1",
			ParityBasis:  "observed_cache_hit_rate",
			Candidates: []pricing.CounterfactualResult{
				{
					CardVersion:          "v1",
					Route:                "cache-only",
					BlendedPerMUSD:       &blended,
					ActiveBlendedPerMUSD: nil,
				},
				{
					CardVersion:          "v2",
					Route:                "both-nil",
					BlendedPerMUSD:       nil,
					ActiveBlendedPerMUSD: nil,
				},
			},
		},
	}
	text := RenderComparisonText(r)
	if !strings.Contains(text, "blended $0.003000/Mtok (vs base unknown%), active n/a (vs base unknown%)") {
		t.Fatalf("unexpected nil active blended rendering:\n%s", text)
	}
	if !strings.Contains(text, "blended n/a (vs base unknown%), active n/a (vs base unknown%)") {
		t.Fatalf("unexpected nil blended rendering:\n%s", text)
	}
}
