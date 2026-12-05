package report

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
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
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
	r, code := Build(context.Background(), nil, false, true, now, provider.Reader{KiloURL: srv.URL, OpenRouterURL: srv.URL, DeepSeekURL: srv.URL, Lookup: func(string) string { return "fixture" }})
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
	if Render(&b, r, "text") != nil || !strings.Contains(b.String(), "Workflow cumulative agents: 1 included, 1 nonadditive/unavailable") || !strings.Contains(b.String(), "request timing unavailable") {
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
