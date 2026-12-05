package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, handler http.HandlerFunc) (*httptest.Server, Reader) {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	return s, Reader{KiloURL: s.URL, OpenRouterURL: s.URL, DeepSeekURL: s.URL, Lookup: func(k string) string { return "SECRET-" + k }}
}
func clock() time.Time { return time.Date(2026, 9, 25, 14, 0, 0, 0, time.UTC) }
func serve(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func TestIndependentProviderReports(t *testing.T) {
	_, r := fixture(t, func(w http.ResponseWriter, req *http.Request) {
		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer SECRET-") {
			t.Error("missing key")
		}
		switch req.URL.Path {
		case "/api/profile/usage":
			if req.URL.RawQuery != "period=all&viewType=personal" {
				t.Error("wrong query")
			}
			serve(w, map[string]any{"usage": []any{map[string]any{"date": "2026-09-24", "total_cost": 1234567, "request_count": 2}, map[string]any{"date": "2026-09-25", "total_cost": 100000, "request_count": 1}}})
		case "/api/profile/balance":
			serve(w, map[string]any{"balance_microdollars": 4000000})
		case "/user/balance":
			serve(w, map[string]any{"is_available": true, "balance_infos": []any{map[string]any{"currency": "CNY", "total_balance": "22"}, map[string]any{"currency": "USD", "total_balance": "3.50"}}})
		case "/api/v1/key":
			serve(w, map[string]any{"data": map[string]any{"usage": 9.75, "limit_remaining": 2.5, "label": "private", "workspace_id": "private"}})
		case "/api/v1/activity":
			serve(w, map[string]any{"data": []any{map[string]any{"date": "2026-09-25", "usage": 0.5, "requests": 1}}})
		default:
			t.Errorf("unexpected endpoint %s", req.URL.Path)
			w.WriteHeader(404)
		}
	})
	got := r.Fetch(context.Background(), clock())
	if got.Kilo.Status != "available" || len(got.Kilo.Days) != 2 || got.Kilo.Days[0].BilledUSD != "1.234567" || got.Kilo.Days[1].Status != "partial_day" {
		t.Fatalf("kilo: %+v", got.Kilo)
	}
	if got.OpenRouter.Days[0].Status != "partial_day" || *got.OpenRouter.KeyUsageUSD != "9.75" || *got.DeepSeek.BalanceUSD != "3.50" {
		t.Fatalf("provider data: %+v", got)
	}
	b, _ := json.Marshal(got)
	for _, secret := range []string{"SECRET", "private", "balance_infos", "generation_id"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("leaked %s", secret)
		}
	}
}
func TestFailuresDoNotReportZero(t *testing.T) {
	_, r := fixture(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/profile/usage" {
			w.WriteHeader(500)
			_, _ = w.Write([]byte(`{"error":"SECRET"}`))
			return
		}
		if req.URL.Path == "/user/balance" {
			_, _ = w.Write([]byte(`not json SECRET`))
			return
		}
		serve(w, map[string]any{"error": "SECRET"})
	})
	result := r.Fetch(context.Background(), clock())
	if result.Kilo.Status != "unavailable" || len(result.Kilo.Days) != 0 || result.DeepSeek.Status != "unavailable" {
		t.Fatalf("bad failures: %+v", result)
	}
	b, _ := json.Marshal(result)
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("leak: %s", b)
	}
	found := map[string]bool{}
	for _, w := range result.Warnings {
		found[w.Code] = true
	}
	if !found["http_error"] || !found["invalid_json"] || !found["invalid_response"] {
		t.Fatalf("warnings: %+v", result.Warnings)
	}
}
func TestMissingKeysAndDeadline(t *testing.T) {
	r := Reader{Lookup: func(string) string { return "" }}
	got := r.Fetch(context.Background(), clock())
	if len(got.Warnings) != 4 {
		t.Fatalf("missing key warnings: %+v", got.Warnings)
	}
	_, r = fixture(t, func(w http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got = r.Fetch(ctx, clock())
	if got.Kilo.Status != "unavailable" || got.Warnings[0].Code == "" {
		t.Fatalf("deadline: %+v", got)
	}
}
func TestLiveActivityDateAndDepletedBalance(t *testing.T) {
	var account Account
	payload := map[string]any{"data": []any{map[string]any{"date": "2026-09-24 00:00:00", "usage": json.Number("0.75"), "requests": json.Number("3")}}}
	if err := parseActivity(payload, clock(), &account); err != nil || len(account.Days) != 1 || account.Days[0].Date != "2026-09-24" || account.Days[0].BilledUSD != "0.75" {
		t.Fatalf("real activity date shape rejected: %+v %v", account, err)
	}
	balance, err := parseBalance(map[string]any{"balance": json.Number("-0.015331")})
	if err != nil || balance == nil || *balance != "-0.015331" {
		t.Fatalf("depleted balance rejected: %v %v", balance, err)
	}
	if parseActivity(map[string]any{"data": []any{map[string]any{"date": "2026-09-24 12:00:00", "usage": json.Number("1"), "requests": json.Number("1")}}}, clock(), &Account{}) == nil {
		t.Fatal("non-midnight date accepted")
	}
}

func TestBadShapesAndDates(t *testing.T) {
	cases := []map[string]any{{"usage": 0}, {"usage": []any{map[string]any{"date": "2026-09-26", "total_cost": 100, "request_count": 1}}}, {"usage": []any{map[string]any{"date": "2026-09-24", "total_cost": -1, "request_count": 1}}}}
	for _, p := range cases {
		a := Account{}
		if parseKilo(p, clock(), &a) == nil || len(a.Days) != 0 {
			t.Fatalf("accepted bad shape: %+v", p)
		}
	}
	if _, err := parseDeepSeek(map[string]any{"balance_infos": []any{map[string]any{"currency": "EUR", "total_balance": "5"}}}); err == nil {
		t.Fatal("treated EUR as USD")
	}
}
func TestAnalyticsChecksAndPrivateIDs(t *testing.T) {
	cases := []struct {
		name      string
		truncated bool
		missing   bool
		want      string
	}{{"matched", false, false, "complete"}, {"truncated", true, false, "incomplete_provider_data"}, {"unequal IDs", false, true, "incomplete_provider_data"}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, r := fixture(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/v1/activity":
					serve(w, map[string]any{"data": []any{map[string]any{"date": "2026-09-24", "usage": 0.125, "requests": 1}}})
				case "/api/v1/analytics/query":
					var q struct {
						Dimensions []string          `json:"dimensions"`
						TimeRange  map[string]string `json:"time_range"`
						Limit      int               `json:"limit"`
					}
					if json.NewDecoder(req.Body).Decode(&q) != nil || q.Limit != 10000 || q.TimeRange["end"] != "2026-09-25T00:00:00Z" {
						t.Error("unsafe query")
					}
					dim := q.Dimensions[1]
					id := "gen-private"
					if tc.missing && dim == "model" {
						id = "gen-other"
					}
					row := map[string]any{"created_at__day": "2026-09-24", "generation_id": id, "request_count": "1", "total_usage": 0.125, "tokens_prompt": "10", "tokens_completion": "2", "cached_tokens": "8", dim: "model-or-session"}
					serve(w, map[string]any{"data": map[string]any{"data": []any{row}, "metadata": map[string]any{"truncated": tc.truncated, "row_count": 1}}})
				case "/api/v1/key":
					serve(w, map[string]any{"data": map[string]any{"usage": 4}})
				case "/api/profile/usage":
					serve(w, map[string]any{"usage": []any{}})
				case "/api/profile/balance":
					serve(w, map[string]any{"balance": 0})
				case "/user/balance":
					serve(w, map[string]any{"balance_infos": []any{map[string]any{"currency": "USD", "total_balance": "0"}}})
				default:
					t.Error("unexpected URL")
				}
			})
			got := r.Fetch(context.Background(), clock())
			if got.OpenRouter.Days[0].Status != tc.want {
				t.Fatalf("day: %+v", got.OpenRouter.Days)
			}
			if tc.want == "complete" && (len(got.Generations) != 1 || got.Generations[0].ID != "gen-private") {
				t.Fatalf("generations: %+v", got.Generations)
			}
			if tc.want != "complete" && len(got.Generations) > 0 {
				t.Fatal("exposed incomplete generations")
			}
			b, _ := json.Marshal(got)
			if strings.Contains(string(b), "gen-private") {
				t.Fatal("leaked generation ID")
			}
		})
	}
}

func TestMatchGenerationRequiresAllIdentifiers(t *testing.T) {
	r := Result{Generations: []Generation{{ID: "gen-1", Session: "session-1", Model: "model-1", BilledUSD: "0.01"}}}
	for _, ids := range [][3]string{{"gen-1", "other", "model-1"}, {"gen-1", "session-1", "other"}, {"", "session-1", "model-1"}} {
		if _, ok := r.MatchGeneration(ids[0], ids[1], ids[2]); ok {
			t.Fatal("joined mismatched generation")
		}
	}
	if g, ok := r.MatchGeneration("gen-1", "session-1", "model-1"); !ok || g.BilledUSD != "0.01" {
		t.Fatal("exact join failed")
	}
}
