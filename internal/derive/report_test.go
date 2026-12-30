package derive

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

func TestOpenRouterVersionedModelAliasJoin(t *testing.T) {
	day := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	observed := []local.Observation{{Agent: "pi", Provider: "openrouter", ID: "gen_1", Session: "s", Model: "deepseek/deepseek-v4.1-flash", Time: day}}
	billed := []provider.Generation{{ID: "gen_1", Session: "s", Model: "deepseek/deepseek-v4.1-flash-20260910", Date: "2026-09-22"}}
	if got := generationMatchCounts(observed, billed); got["2026-09-22"] != [2]int{1, 0} {
		t.Fatalf("versioned provider model not joined: %+v", got)
	}
	observed[0].Provider = "kilo"
	if got := generationMatchCounts(observed, billed); got["2026-09-22"] != [2]int{0, 1} {
		t.Fatalf("other provider incorrectly joined: %+v", got)
	}
}

func TestGenerationMatchCountsRequireDaySessionAndModel(t *testing.T) {
	observations := []local.Observation{
		{Agent: "pi", Provider: "openrouter", ID: "same", Session: "session", Model: "model", Time: time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)},
		{Agent: "pi", Provider: "openrouter", ID: "same", Session: "session", Model: "model", Time: time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)},
		{Agent: "claude", ID: "other", Session: "session", Model: "model", Time: time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)},
	}
	generations := []provider.Generation{
		{ID: "same", Session: "session", Model: "model", Date: "2026-09-22"},
		{ID: "other", Session: "session", Model: "model", Date: "2026-09-22"},
		{ID: "same", Session: "different", Model: "model", Date: "2026-09-23"},
	}
	counts := generationMatchCounts(observations, generations)
	if counts["2026-09-22"] != [2]int{1, 1} || counts["2026-09-23"] != [2]int{0, 1} {
		t.Fatalf("unexpected matches: %+v", counts)
	}
}

func TestPartialDayNeverReconciled(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/activity":
			w.Write([]byte(`{"data":[{"date":"2026-09-25","usage":0.5,"requests":1}]}`))
		case "/api/v1/key":
			w.Write([]byte(`{"data":{"usage":1}}`))
		case "/api/profile/usage":
			w.Write([]byte(`{"usage":[]}`))
		case "/api/profile/balance":
			w.Write([]byte(`{"balance":0}`))
		case "/user/balance":
			w.Write([]byte(`{"balance_infos":[{"currency":"USD","total_balance":"1"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	r, code := BuildReport(context.Background(), nil, false, true, now, provider.Reader{KiloURL: srv.URL, OpenRouterURL: srv.URL, DeepSeekURL: srv.URL, Lookup: func(string) string { return "fixture" }})
	if code != 2 || len(r.Reconciliation) != 1 || r.Reconciliation[0].Status != "partial_day" || r.Reconciliation[0].BilledUSD != nil {
		t.Fatalf("bad partial day: %d %+v", code, r.Reconciliation)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), "fixture") {
		t.Fatal("credential leak")
	}
}

func TestWorkflowTextIsNotRequestTiming(t *testing.T) {
	var b bytes.Buffer
	r := Report{Local: Local{WorkflowAgents: []local.WorkflowAgent{{Disposition: "included", Tokens: local.Tokens{Output: local.Token{Value: new(int64)}}}, {Disposition: "ambiguous_overlap"}}}}
	if RenderReport(&b, r, "text") != nil || !strings.Contains(b.String(), "Workflow cumulative agents: 1 included, 1 nonadditive/unavailable") || !strings.Contains(b.String(), "request timing unavailable") {
		t.Fatal(b.String())
	}
}

func TestConflictedEvidenceExcludedFromSummaryAndProviderMatch(t *testing.T) {
	tm := time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC)
	n := int64(2)
	o := local.Observation{Agent: "pi", Provider: "openrouter", Model: "m", ID: "gen-r", Session: "s", Time: tm, Disposition: "ambiguous_identity", Tokens: local.Tokens{Output: local.Token{Value: &n}}}
	observations := []local.Observation{o, o}
	healthy := o
	healthy.ID = "gen-healthy"
	healthy.Disposition = "included"
	observations = append(observations, healthy)
	s := Summarize(observations)
	if len(s) != 1 || s[0].ConflictedViews != 2 || s[0].Units != 1 || s[0].Output.Value == nil || *s[0].Output.Value != 2 || s[0].Output.Unavailable != 2 {
		t.Fatal("additive summary", s)
	}
	g := []provider.Generation{{ID: "gen-r", Session: "s", Model: "m", Date: "2026-10-02"}}
	if c := generationMatchCounts(observations, g); c["2026-10-02"] != [2]int{0, 1} {
		t.Fatal("conflicted provider identity matched", c)
	}
}

func TestReportReconciliationNoProviderAPIAndUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/activity", "/api/v1/key":
			http.Error(w, "down", http.StatusBadGateway)
		case "/api/profile/usage":
			w.Write([]byte(`{"usage":[]}`))
		case "/api/profile/balance":
			w.Write([]byte(`{"balance":0}`))
		case "/user/balance":
			w.Write([]byte(`{"balance_infos":[{"currency":"USD","total_balance":"1"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	day := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	tok := int64(1000)
	lr := local.Result{
		Observations: []local.Observation{
			{Agent: "pi", Provider: "kilo", Model: "deepseek/deepseek-v4.1-flash", Time: day, Tokens: local.Tokens{Total: local.Token{Value: &tok}}},
			{Agent: "pi", Provider: "zai", Model: "glm-4.5", Time: day, Tokens: local.Tokens{Total: local.Token{Value: &tok}}},
			{Agent: "pi", Provider: "cerebras", Model: "qwen-3", Time: day, Tokens: local.Tokens{Total: local.Token{Value: &tok}}},
		},
	}
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	r, code := BuildPricedFromResult(context.Background(), lr, false, true, now, provider.Reader{
		KiloURL: srv.URL, OpenRouterURL: srv.URL, DeepSeekURL: srv.URL,
		Lookup: func(string) string { return "fixture" },
	}, CostOptions{})
	if code != 2 {
		t.Fatalf("expected partial exit 2, got %d", code)
	}

	got := map[string]reconcile.ReasonClass{}
	for _, f := range r.Reconciliation {
		if f.ReasonClass != "" {
			got[f.Provider] = f.ReasonClass
		}
	}
	for _, prov := range []string{"kilo", "zai", "cerebras"} {
		if got[prov] != reconcile.ReasonNoProviderAPI {
			t.Fatalf("expected no_provider_api for %s, got %q (all=%+v)", prov, got[prov], r.Reconciliation)
		}
	}
	if got["openrouter"] != reconcile.ReasonProviderUnreachable {
		t.Fatalf("expected provider_unreachable for openrouter, got %q (all=%+v)", got["openrouter"], r.Reconciliation)
	}
}

func TestReportReconciliationDriftAndCleanMatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/activity":
			w.Write([]byte(`{"data":[{"date":"2026-09-22","usage":0.10,"requests":1}]}`))
		case "/api/v1/analytics/query":
			var q struct {
				Dimensions []string `json:"dimensions"`
			}
			_ = json.NewDecoder(r.Body).Decode(&q)
			dim := ""
			if len(q.Dimensions) > 1 {
				dim = q.Dimensions[1]
			}
			switch dim {
			case "provider":
				w.Write([]byte(`{"data":{"data":[{"generation_id":"gen_1","created_at__day":"2026-09-22","provider":"DeepInfra","request_count":1,"total_usage":0.10,"tokens_prompt":600,"tokens_completion":400,"cached_tokens":0}],"metadata":{"truncated":false,"row_count":1}}}`))
			case "model":
				w.Write([]byte(`{"data":{"data":[{"generation_id":"gen_1","created_at__day":"2026-09-22","model":"openai/gpt-4o","request_count":1,"total_usage":0.10,"tokens_prompt":600,"tokens_completion":400,"cached_tokens":0}],"metadata":{"truncated":false,"row_count":1}}}`))
			case "session_id":
				w.Write([]byte(`{"data":{"data":[{"generation_id":"gen_1","created_at__day":"2026-09-22","session_id":"s1","request_count":1,"total_usage":0.10,"tokens_prompt":600,"tokens_completion":400,"cached_tokens":0}],"metadata":{"truncated":false,"row_count":1}}}`))
			}
		case "/api/v1/key":
			w.Write([]byte(`{"data":{"usage":1}}`))
		case "/api/profile/usage":
			w.Write([]byte(`{"usage":[]}`))
		case "/api/profile/balance":
			w.Write([]byte(`{"balance":0}`))
		case "/user/balance":
			w.Write([]byte(`{"balance_infos":[{"currency":"USD","total_balance":"1"}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	day := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	now := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	reader := provider.Reader{
		KiloURL: srv.URL, OpenRouterURL: srv.URL, DeepSeekURL: srv.URL,
		Lookup: func(string) string { return "fixture" },
	}

	// Case 1: double_count (observed 5000 tokens vs billed 1000 tokens)
	obsDouble := int64(5000)
	lrDouble := local.Result{
		Observations: []local.Observation{
			{Agent: "pi", Provider: "openrouter", ID: "gen_1", Session: "s1", Model: "openai/gpt-4o", Time: day, Tokens: local.Tokens{Total: local.Token{Value: &obsDouble}}},
		},
	}
	r1, code1 := BuildPricedFromResult(context.Background(), lrDouble, false, true, now, reader, CostOptions{})
	if code1 != 0 {
		t.Fatalf("expected exit 0, got %d (warnings=%+v)", code1, r1.Warnings)
	}
	var sawDouble bool
	var sawDayRow bool
	for _, f := range r1.Reconciliation {
		if f.Day == "2026-09-22" && f.ReasonClass == "" && f.BilledUSD != nil && *f.BilledUSD == "0.10" && f.Matched == 1 {
			sawDayRow = true
		}
		if f.ReasonClass == reconcile.ReasonDoubleCount && f.Provider == "openrouter" && f.Model == "openai/gpt-4o" && f.TokenDrift != nil && *f.TokenDrift == 4000 {
			sawDouble = true
		}
	}
	if !sawDayRow || !sawDouble {
		t.Fatalf("expected backward-compatible day row and double_count finding, got %+v", r1.Reconciliation)
	}

	// Case 2: clean match within threshold (1000 tokens, $0.10 reported cost)
	obsMatch := int64(1000)
	costMatch := "0.10"
	lrMatch := local.Result{
		Observations: []local.Observation{
			{Agent: "pi", Provider: "openrouter", ID: "gen_1", Session: "s1", Model: "openai/gpt-4o", Time: day, ActualUSD: &costMatch, Tokens: local.Tokens{Total: local.Token{Value: &obsMatch}}},
		},
	}
	r2, code2 := BuildPricedFromResult(context.Background(), lrMatch, false, true, now, reader, CostOptions{})
	if code2 != 0 {
		t.Fatalf("expected exit 0, got %d", code2)
	}
	for _, f := range r2.Reconciliation {
		if f.ReasonClass != "" {
			t.Fatalf("expected zero discrepancy findings on clean match, got %+v", r2.Reconciliation)
		}
	}
}

func TestSummarizeAndRenderReportActualUSDAndLocalCost(t *testing.T) {
	day := time.Date(2026, 9, 22, 12, 0, 0, 0, time.UTC)
	c1, c2 := "0.10", "0.25"
	tot := int64(100)
	full := Summarize([]local.Observation{
		{Provider: "openrouter", Agent: "pi", Repo: "r1", Model: "m1", Time: day, ActualUSD: &c1, Tokens: local.Tokens{Total: local.Token{Value: &tot}}},
		{Provider: "openrouter", Agent: "pi", Repo: "r1", Model: "m1", Time: day, ActualUSD: &c2, Tokens: local.Tokens{Total: local.Token{Value: &tot}}},
	})
	if len(full) != 1 || full[0].ActualUSD == nil || *full[0].ActualUSD != "0.35" {
		t.Fatalf("Summarize full ActualUSD = %+v, want 0.35", full)
	}
	partial := Summarize([]local.Observation{
		{Provider: "openrouter", Agent: "pi", Repo: "r1", Model: "m1", Time: day, ActualUSD: &c1, Tokens: local.Tokens{Total: local.Token{Value: &tot}}},
		{Provider: "openrouter", Agent: "pi", Repo: "r1", Model: "m1", Time: day, ActualUSD: nil, Tokens: local.Tokens{Total: local.Token{Value: &tot}}},
	})
	if len(partial) != 1 || partial[0].ActualUSD != nil {
		t.Fatalf("Summarize partial ActualUSD = %+v, want nil", partial)
	}
	actualCost, blendedCost := 0.35, 0.35
	r := Report{
		GeneratedAt: "2026-09-22T12:00:00Z",
		Local: Local{
			Summaries: full,
			Cost:      &pricing.Cost{Actual: &actualCost, Blended: &blendedCost},
		},
	}
	var b strings.Builder
	if err := RenderReport(&b, r, "text"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "actual USD $0.35") {
		t.Fatalf("expected rendered actual USD $0.35, got:\n%s", out)
	}
	if !strings.Contains(out, "Local cost: actual=$0.3500 blended=$0.3500") {
		t.Fatalf("expected rendered Local cost, got:\n%s", out)
	}
}
