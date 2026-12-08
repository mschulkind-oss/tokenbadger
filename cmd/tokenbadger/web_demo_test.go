package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWebDemoEndpoints(t *testing.T) {
	handler := NewWebHandler(WebServerOptions{
		DemoMode: true,
	})

	endpoints := []string{
		"/api/v1/brief?range=24h",
		"/api/v1/projects/summary?range=7d",
		"/api/v1/models?range=7d",
		"/api/v1/cache?range=7d",
		"/api/v1/coordination/rollups?range=7d",
		"/api/v1/sessions?range=24h",
	}

	for _, ep := range endpoints {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310"+ep, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status = %d, body = %s", ep, rec.Code, rec.Body.String())
		}
		var env map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("GET %s: decode JSON: %v", ep, err)
		}
		if env["data"] == nil {
			t.Fatalf("GET %s: missing data envelope field", ep)
		}
		if matched, ok := env["matched"].(float64); ok && matched <= 0 {
			t.Fatalf("GET %s: expected matched > 0, got %v", ep, matched)
		}
	}

	// Verify Brief specifically has non-null blended cost, sparkline, projects, and events.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8310/api/v1/brief?range=24h", nil))
	var brief briefEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &brief); err != nil {
		t.Fatalf("decode brief: %v", err)
	}
	if brief.Data.Totals.BlendedCost.Blended == nil || *brief.Data.Totals.BlendedCost.Blended <= 0 {
		t.Fatalf("demo brief blended_cost = %+v, want > 0", brief.Data.Totals.BlendedCost)
	}
	if len(brief.Data.TopProjects) < 3 {
		t.Fatalf("demo brief top_projects = %d, want >= 3", len(brief.Data.TopProjects))
	}
	if len(brief.Data.TopSessions) < 3 {
		t.Fatalf("demo brief top_sessions = %d, want >= 3", len(brief.Data.TopSessions))
	}
	if brief.Data.PeakConcurrency.Peak < 2 {
		t.Fatalf("demo brief peak_concurrency = %+v, want >= 2", brief.Data.PeakConcurrency)
	}
}
