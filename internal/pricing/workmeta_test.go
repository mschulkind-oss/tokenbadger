package pricing

import (
	"errors"
	"strings"
	"testing"
)

func i64p(v int64) *int64 { return &v }

func TestWorkMetaGrainValidationAndAttachmentGuard(t *testing.T) {
	for _, g := range []CostActualGrain{
		CostActualGrainEvent, CostActualGrainSession, CostActualGrainDay, CostActualGrainAccount,
	} {
		if !ValidCostActualGrain(g) {
			t.Fatalf("expected valid cost_actual_grain %q", g)
		}
	}
	if ValidCostActualGrain("hour") {
		t.Fatal("expected invalid cost_actual_grain \"hour\"")
	}

	for _, g := range []AttributionGrain{
		AttributionGrainRequest, AttributionGrainKey, AttributionGrainWorkspace,
		AttributionGrainProject, AttributionGrainUser, AttributionGrainDay,
	} {
		if !ValidAttributionGrain(g) {
			t.Fatalf("expected valid attribution_grain %q", g)
		}
	}
	if ValidAttributionGrain("team") {
		t.Fatal("expected invalid attribution_grain \"team\"")
	}

	// Day/workspace-grain actuals must never be attached as event-grain actuals.
	dayRec := WorkAggregateRecord{
		Provider:         "anthropic",
		Day:              "2026-11-18",
		CostActualUSD:    f64(12.50),
		CostActualGrain:  CostActualGrainDay,
		AttributionGrain: AttributionGrainWorkspace,
		WorkspaceID:      "ws_1",
	}
	if _, err := AttachActualToEvent(dayRec); !errors.Is(err, ErrEventGrainAttachment) {
		t.Fatalf("expected ErrEventGrainAttachment for day/workspace record, got %v", err)
	}

	// Even if CostActualGrain is erroneously set to event, workspace/day attribution is rejected.
	badEventRec := WorkAggregateRecord{
		Provider:         "anthropic",
		Day:              "2026-11-18",
		CostActualUSD:    f64(1.0),
		CostActualGrain:  CostActualGrainEvent,
		AttributionGrain: AttributionGrainWorkspace,
		WorkspaceID:      "ws_1",
	}
	if _, err := AttachActualToEvent(badEventRec); !errors.Is(err, ErrEventGrainAttachment) {
		t.Fatalf("expected ErrEventGrainAttachment for event+workspace record, got %v", err)
	}

	// True event+request record attaches cleanly.
	eventRec := WorkAggregateRecord{
		Provider:         "openrouter",
		Day:              "2026-11-18",
		CostActualUSD:    f64(0.042),
		CostActualGrain:  CostActualGrainEvent,
		AttributionGrain: AttributionGrainRequest,
		RequestID:        "req_123",
	}
	got, err := AttachActualToEvent(eventRec)
	if err != nil {
		t.Fatalf("AttachActualToEvent unexpected error: %v", err)
	}
	if got == nil || *got != 0.042 {
		t.Fatalf("AttachActualToEvent = %v, want 0.042", got)
	}
}

func TestWorkMetaRejectsPromptAndTranscriptContentFields(t *testing.T) {
	jsonPayloads := []string{
		`[{"provider":"anthropic","day":"2026-11-18","prompt":"secret code"}]`,
		`{"provider":"openai","data":[{"day":"2026-11-18","results":[{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}]}]}`,
		`{"provider":"anthropic","day":"2026-11-18","transcript_path":"/home/user/.claude/projects/foo.jsonl"}`,
	}
	for i, raw := range jsonPayloads {
		if _, err := ParseWorkMetadataJSON([]byte(raw), ""); !errors.Is(err, ErrContentFieldForbidden) {
			t.Fatalf("json case %d: got %v, want ErrContentFieldForbidden", i, err)
		}
	}

	csvPayload := "provider,day,workspace_id,cost_actual_usd,response\nanthropic,2026-11-18,ws_1,10.00,secret\n"
	if _, err := ParseWorkMetadataCSV(strings.NewReader(csvPayload), ""); !errors.Is(err, ErrContentFieldForbidden) {
		t.Fatalf("csv case: got %v, want ErrContentFieldForbidden", err)
	}
}

func TestWorkMetaParseAdminAPIJSONAndCSV(t *testing.T) {
	// Anthropic-style Admin API envelope
	anthropicJSON := `{
		"provider": "anthropic",
		"data": [
			{
				"starting_at": "2026-11-18T00:00:00Z",
				"results": [
					{
						"workspace_id": "ws_eng",
						"model": "claude-sonnet-4-6",
						"amount": "14.25",
						"uncached_input_tokens": 100000,
						"output_tokens": 25000,
						"cache_read_input_tokens": 400000
					}
				]
			}
		]
	}`
	recs, err := ParseWorkMetadataJSON([]byte(anthropicJSON), "")
	if err != nil {
		t.Fatalf("ParseWorkMetadataJSON anthropic: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Provider != "anthropic" || r.Day != "2026-11-18" || r.WorkspaceID != "ws_eng" {
		t.Fatalf("unexpected record: %+v", r)
	}
	if r.CostActualGrain != CostActualGrainDay || r.AttributionGrain != AttributionGrainWorkspace {
		t.Fatalf("unexpected grains: cost=%q attr=%q", r.CostActualGrain, r.AttributionGrain)
	}
	if r.CostActualUSD == nil || *r.CostActualUSD != 14.25 {
		t.Fatalf("unexpected cost: %v", r.CostActualUSD)
	}
	if r.InputTokens == nil || *r.InputTokens != 100000 || r.CacheReadTokens == nil || *r.CacheReadTokens != 400000 {
		t.Fatalf("unexpected tokens: %+v", r)
	}

	// OpenAI-style Admin API envelope (start_time unix, amount.value)
	openaiJSON := `{
		"provider": "openai",
		"data": [
			{
				"start_time": 1795046400,
				"results": [
					{
						"project_id": "proj_core",
						"model": "gpt-5",
						"amount": {"value": 8.50, "currency": "usd"}
					}
				]
			}
		]
	}`
	openaiRecs, err := ParseWorkMetadataJSON([]byte(openaiJSON), "")
	if err != nil {
		t.Fatalf("ParseWorkMetadataJSON openai: %v", err)
	}
	if len(openaiRecs) != 1 || openaiRecs[0].ProjectID != "proj_core" || openaiRecs[0].AttributionGrain != AttributionGrainProject {
		t.Fatalf("unexpected openai record: %+v", openaiRecs)
	}
	if openaiRecs[0].CostActualUSD == nil || *openaiRecs[0].CostActualUSD != 8.50 {
		t.Fatalf("unexpected openai cost: %v", openaiRecs[0].CostActualUSD)
	}

	// CSV/manual fallback: empty cost stays nil, observed "0" stays 0.0
	csvData := strings.Join([]string{
		"provider,day,model,workspace_id,cost_actual_usd,input_tokens,output_tokens",
		"kilo,2026-11-18,deepseek-v4.1-flash,,4.20,5000,1000",
		"cerebras,2026-11-18,qwen-3,,0,,",
		"zai,2026-11-19,glm-4.6,,,,",
	}, "\n")
	csvRecs, err := ParseWorkMetadataCSV(strings.NewReader(csvData), "")
	if err != nil {
		t.Fatalf("ParseWorkMetadataCSV: %v", err)
	}
	if len(csvRecs) != 3 {
		t.Fatalf("got %d csv records, want 3", len(csvRecs))
	}
	if csvRecs[1].CostActualUSD == nil || *csvRecs[1].CostActualUSD != 0 {
		t.Fatalf("expected observed zero cost on row 2, got %v", csvRecs[1].CostActualUSD)
	}
	if csvRecs[2].CostActualUSD != nil {
		t.Fatalf("expected nil cost on row 3, got %v", *csvRecs[2].CostActualUSD)
	}
}

func TestWorkMetaTwoDimCoverageAndSingleNoProviderAPIFinding(t *testing.T) {
	// Empty summary -> nil ratios (null-never-zero).
	emptySum, err := SummarizeWorkMetadata(nil, nil)
	if err != nil {
		t.Fatalf("SummarizeWorkMetadata empty: %v", err)
	}
	if emptySum.Coverage.TokenCoverage.Ratio != nil || emptySum.Coverage.AttributionCoverage.Ratio != nil {
		t.Fatalf("expected nil ratios for empty summary, got %+v", emptySum.Coverage)
	}

	records := []WorkAggregateRecord{
		// 1. Anthropic: workspace-attributed + tokens present
		{
			Provider:         "anthropic",
			Day:              "2026-11-18",
			Model:            "claude-sonnet-4-6",
			Source:           WorkSourceAdminAPI,
			CostActualUSD:    f64(20.0),
			CostActualGrain:  CostActualGrainDay,
			AttributionGrain: AttributionGrainWorkspace,
			WorkspaceID:      "ws_1",
			InputTokens:      i64p(1000),
			OutputTokens:     i64p(500),
		},
		// 2. OpenAI: project-attributed, NO tokens reported
		{
			Provider:         "openai",
			Day:              "2026-11-18",
			Model:            "gpt-5",
			Source:           WorkSourceAdminAPI,
			CostActualUSD:    f64(10.0),
			CostActualGrain:  CostActualGrainDay,
			AttributionGrain: AttributionGrainProject,
			ProjectID:        "proj_1",
		},
		// 3. Kilo day 1: no provider API, tokens present, day-only attribution (unattributed)
		{
			Provider:         "kilo",
			Day:              "2026-11-18",
			Model:            "deepseek-v4.1-flash",
			Source:           WorkSourceCSV,
			CostActualGrain:  CostActualGrainDay,
			AttributionGrain: AttributionGrainDay,
			TotalTokens:      i64p(50000),
		},
		// 4. Kilo day 2: second record for same provider (must NOT emit a second finding)
		{
			Provider:         "Kilo",
			Day:              "2026-11-19",
			Model:            "deepseek-v4.1-flash",
			Source:           WorkSourceManual,
			CostActualUSD:    f64(3.50),
			CostActualGrain:  CostActualGrainDay,
			AttributionGrain: AttributionGrainDay,
		},
	}

	sum, err := SummarizeWorkMetadata(records, nil)
	if err != nil {
		t.Fatalf("SummarizeWorkMetadata: %v", err)
	}
	if sum.TotalActualUSD == nil || *sum.TotalActualUSD != 33.50 {
		t.Fatalf("TotalActualUSD = %v, want 33.50", sum.TotalActualUSD)
	}

	// Token coverage: records 1 & 3 have tokens -> 2/4 = 0.5
	if sum.Coverage.TokenCoverage.Covered != 2 || sum.Coverage.TokenCoverage.Total != 4 {
		t.Fatalf("token coverage = %+v, want 2/4", sum.Coverage.TokenCoverage)
	}
	if sum.Coverage.TokenCoverage.Ratio == nil || *sum.Coverage.TokenCoverage.Ratio != 0.5 {
		t.Fatalf("token coverage ratio = %v, want 0.5", sum.Coverage.TokenCoverage.Ratio)
	}

	// Attribution coverage: records 1 & 2 have identity attribution -> 2/4 = 0.5
	if sum.Coverage.AttributionCoverage.Covered != 2 || sum.Coverage.AttributionCoverage.Total != 4 {
		t.Fatalf("attribution coverage = %+v, want 2/4", sum.Coverage.AttributionCoverage)
	}
	if sum.Coverage.AttributionCoverage.Ratio == nil || *sum.Coverage.AttributionCoverage.Ratio != 0.5 {
		t.Fatalf("attribution coverage ratio = %v, want 0.5", sum.Coverage.AttributionCoverage.Ratio)
	}
	if sum.Coverage.AttributionCoverage.Grain != "mixed" {
		t.Fatalf("attribution coverage grain = %q, want mixed", sum.Coverage.AttributionCoverage.Grain)
	}

	// Exactly one no_provider_api finding for kilo.
	if len(sum.Findings) != 1 || sum.Findings[0].Code != ReasonNoProviderAPI || sum.Findings[0].Provider != "kilo" {
		t.Fatalf("findings = %+v, want single no_provider_api for kilo", sum.Findings)
	}
	if sum.Records[2].CostActualNull != ReasonNoProviderAPI {
		t.Fatalf("expected kilo nil cost reason %q, got %q", ReasonNoProviderAPI, sum.Records[2].CostActualNull)
	}

	// Second run passing existingFindings must NOT duplicate no_provider_api for kilo.
	sum2, err := SummarizeWorkMetadata(records[2:], sum.Findings)
	if err != nil {
		t.Fatalf("SummarizeWorkMetadata run 2: %v", err)
	}
	if len(sum2.Findings) != 1 {
		t.Fatalf("expected 1 deduplicated finding across runs, got %+v", sum2.Findings)
	}
}

func TestWorkMetaParseEmptyDataArray(t *testing.T) {
	emptyEnv := `{"provider":"anthropic","data":[]}`
	recs, err := ParseWorkMetadataJSON([]byte(emptyEnv), "")
	if err != nil {
		t.Fatalf("ParseWorkMetadataJSON empty data: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("got %d records, want 0: %+v", len(recs), recs)
	}
	sum, err := SummarizeWorkMetadata(recs, nil)
	if err != nil {
		t.Fatalf("SummarizeWorkMetadata empty: %v", err)
	}
	if sum.Coverage.TokenCoverage.Total != 0 || sum.Coverage.TokenCoverage.Ratio != nil {
		t.Fatalf("token coverage = %+v, want total=0 ratio=nil", sum.Coverage.TokenCoverage)
	}
	if sum.Coverage.AttributionCoverage.Total != 0 || sum.Coverage.AttributionCoverage.Ratio != nil {
		t.Fatalf("attribution coverage = %+v, want total=0 ratio=nil", sum.Coverage.AttributionCoverage)
	}
}
