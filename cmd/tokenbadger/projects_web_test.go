package main

// Projects endpoint contract tests: the envelope key list, the scope filter,
// the tag-store failure modes, the partial flag, the explain block and the
// no-secrets rule. The endpoint rides the shared snapshot cache, so the
// fixture is injected through the cache's scan seam exactly as
// costs_web_test.go does.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func projectMux(t *testing.T, res local.Result, tagsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	registerProjectRoutes(mux, cache, tagsPath, func() []pricing.Subscription { return subs })
	return mux
}

func projectFixture() (local.Result, []pricing.Subscription) {
	return localfixture.PricedResult(), []pricing.Subscription{localfixture.Subscription()}
}

type projectEnvelope struct {
	Data     derive.ProjectRanking `json:"data"`
	Partial  bool                  `json:"partial"`
	Grain    string                `json:"grain"`
	Matched  int                   `json:"matched"`
	N        int                   `json:"n"`
	NUnit    string                `json:"n_unit"`
	Warnings []struct {
		Code   string `json:"code"`
		Source string `json:"source"`
	} `json:"warnings"`
}

func getProjects(t *testing.T, mux *http.ServeMux, path string) (*httptest.ResponseRecorder, projectEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env projectEnvelope
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
	}
	return rec, env
}

// TestProjectsEnvelope: every R0 envelope key is present, plus the ranking's
// own window/known/unknown fields.
func TestProjectsEnvelope(t *testing.T) {
	res, subs := projectFixture()
	mux := projectMux(t, res, "", subs)
	rec, _ := getProjects(t, mux, "/api/v1/projects/summary?since=2026-10-10T00:00:00Z&as_of=2026-10-13T00:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &top); err != nil {
		t.Fatal(err)
	}
	want := []string{"agent_link", "as_of", "coverage", "data", "grain", "limited", "matched",
		"n", "n_unit", "partial", "profile", "rate_card_version", "scope", "sdk_limited", "stale",
		"subscription_model_version", "tag_scope", "warnings"}
	got := make([]string, 0, len(top))
	for k := range top {
		got = append(got, k)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("envelope keys = %v, want %v", got, want)
	}

	var data map[string]json.RawMessage
	if err := json.Unmarshal(top["data"], &data); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"window", "total_blended_cost", "known_cost", "unknown_rows",
		"sessions", "rows_without_session", "delta_basis", "rows"} {
		if _, ok := data[key]; !ok {
			t.Fatalf("data missing %q", key)
		}
	}
}

// TestProjectsScopeFilterApplies: project= narrows the ranking to one row.
func TestProjectsScopeFilterApplies(t *testing.T) {
	res, subs := projectFixture()
	mux := projectMux(t, res, "", subs)
	_, env := getProjects(t, mux, "/api/v1/projects/summary?project=alpha")
	if len(env.Data.Rows) != 1 || env.Data.Rows[0].Repo != "alpha" {
		t.Fatalf("rows = %+v, want alpha only", env.Data.Rows)
	}
}

// TestProjectsUnknownTagIs400: an unknown tag fails closed, like costs/price.
func TestProjectsUnknownTagIs400(t *testing.T) {
	res, subs := projectFixture()
	mux := projectMux(t, res, writeTagFixture(t), subs)
	rec, _ := getProjects(t, mux, "/api/v1/projects/summary?tag=nope")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "unknown_tag") {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// TestProjectsEnvelopePartial: a corrupt tag line sets partial through the
// same tagWarnings → partial rule serveCostPrice uses.
func TestProjectsEnvelopePartial(t *testing.T) {
	res, subs := projectFixture()
	path := filepath.Join(t.TempDir(), "tag_annotations.jsonl")
	if err := os.WriteFile(path, []byte("{not json}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := projectMux(t, res, path, subs)
	_, env := getProjects(t, mux, "/api/v1/projects/summary")
	if !env.Partial {
		t.Fatal("partial = false, want true for an unreadable tag record")
	}
	found := false
	for _, w := range env.Warnings {
		if w.Source == "tags" {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %+v, want a tags warning", env.Warnings)
	}
}

// TestProjectsNoSecrets: the payload carries no home paths, session keys or
// content fields.
func TestProjectsNoSecrets(t *testing.T) {
	res, subs := projectFixture()
	res.Observations[0].Session = "raw-session-id"
	res.Observations[0].Home = "/home/agent/private"
	mux := projectMux(t, res, "", subs)
	rec, _ := getProjects(t, mux, "/api/v1/projects/summary")
	body := rec.Body.String()
	for _, banned := range []string{"/home/", "raw-session-id", `"prompt"`, `"response"`} {
		if strings.Contains(body, banned) {
			t.Fatalf("payload contains %q", banned)
		}
	}
}

// TestProjectsRowExplain: attachExplain fills every row from its own priced
// components, names the repo in the inputs, and keeps the null reason.
func TestProjectsRowExplain(t *testing.T) {
	res, subs := projectFixture()
	mux := projectMux(t, res, "", subs)
	_, env := getProjects(t, mux, "/api/v1/projects/summary?card_version=streamlake-floor@2026-10-21")
	if len(env.Data.Rows) == 0 {
		t.Fatal("no rows")
	}
	for _, row := range env.Data.Rows {
		if row.Explain == nil {
			t.Fatalf("row %q has no explain", row.Repo)
		}
		if row.Explain.Formula != pricing.ExplainFormula {
			t.Fatalf("row %q formula = %q", row.Repo, row.Explain.Formula)
		}
		if !strings.Contains(row.Explain.Inputs, "project="+row.Repo) {
			t.Fatalf("row %q inputs = %q, want project=%s", row.Repo, row.Explain.Inputs, row.Repo)
		}
		if row.Explain.CardVersion != "streamlake-floor@2026-10-21" || row.Explain.SubscriptionModelVersion == "" {
			t.Fatalf("row %q explain versions = %q/%q", row.Repo, row.Explain.CardVersion, row.Explain.SubscriptionModelVersion)
		}
		if row.BlendedCost == nil {
			// The blended null is the poisoned component's reason; the other
			// component may legitimately be none_by_regime.
			if row.Explain.NullReasons["blended"] != pricing.ReasonRegimeUnknown {
				t.Fatalf("row %q null reasons = %v, want blended=regime_unknown", row.Repo, row.Explain.NullReasons)
			}
		}
	}

	_, omitted := getProjects(t, mux, "/api/v1/projects/summary")
	for _, row := range omitted.Data.Rows {
		if row.Explain == nil {
			t.Fatalf("omitted row %q has no explain", row.Repo)
		}
		if row.Explain.CardVersion != "" {
			t.Fatalf("omitted row %q card_version = %q, want empty", row.Repo, row.Explain.CardVersion)
		}
		if row.Repo == "alpha" && (row.BlendedCost != nil || row.Explain.NullReasons["blended"] != pricing.ReasonRateUnknown) {
			t.Fatalf("omitted synthetic row alpha = cost=%v reasons=%v, want nil/%s", row.BlendedCost, row.Explain.NullReasons, pricing.ReasonRateUnknown)
		}
	}
}
