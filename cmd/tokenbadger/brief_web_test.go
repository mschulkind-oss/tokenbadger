package main

// Brief endpoint contract tests: the envelope key list, the scope filter, the
// unknown-tag 400, the partial flag, the omission reasons, the no-secrets
// rule and the provenance/single-total-source static scan. The endpoint
// rides the shared snapshot cache, so the fixture is injected through the
// cache's scan seam exactly as costs_web_test.go does.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func briefMux(t *testing.T, res local.Result, tagsPath, generationsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	registerBriefRoutes(mux, cache, tagsPath, generationsPath, func() []pricing.Subscription { return subs })
	return mux
}

// briefFixtureResult is the shared priced fixture with session keys added:
// localfixture's rows carry none, so sessions and concurrency would be
// vacuous on them.
func briefFixtureResult() local.Result {
	res := localfixture.PricedResult()
	for i := range res.Observations {
		res.Observations[i].Session = "sess-" + string(rune('a'+i))
	}
	return res
}

type briefEnvelope struct {
	Data     derive.BriefPayload `json:"data"`
	Partial  bool                `json:"partial"`
	AsOf     time.Time           `json:"as_of"`
	Grain    string              `json:"grain"`
	Matched  int                 `json:"matched"`
	N        int                 `json:"n"`
	NUnit    string              `json:"n_unit"`
	Scope    map[string]any      `json:"scope"`
	Warnings []struct {
		Code   string `json:"code"`
		Source string `json:"source"`
	} `json:"warnings"`
	AgentLink struct {
		CLI      string `json:"cli"`
		Endpoint string `json:"endpoint"`
	} `json:"agent_link"`
	RateCardVersion          string `json:"rate_card_version"`
	SubscriptionModelVersion string `json:"subscription_model_version"`
}

func getBrief(t *testing.T, mux *http.ServeMux, path string) (*httptest.ResponseRecorder, briefEnvelope) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var env briefEnvelope
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v\n%s", err, rec.Body.String())
		}
	}
	return rec, env
}

func TestBriefEnvelope(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, writeTagFixture(t), "", subs)
	rec, env := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if env.NUnit != "events" || env.N != len(env.Data.Events) {
		t.Fatalf("n_unit=%q n=%d events=%d", env.NUnit, env.N, len(env.Data.Events))
	}
	if env.Matched == 0 {
		t.Fatalf("matched = 0: the envelope must not leave it at its zero default")
	}
	if env.Grain == "" {
		t.Fatalf("grain is empty")
	}
	if env.AsOf.IsZero() {
		t.Fatalf("as_of is zero")
	}
	if env.AgentLink.CLI == "" || !strings.HasPrefix(env.AgentLink.Endpoint, "/api/v1/brief?") {
		t.Fatalf("agent_link = %+v", env.AgentLink)
	}
	if env.RateCardVersion != "" || env.SubscriptionModelVersion == "" {
		t.Fatalf("rate card / subscription model versions = %q/%q, want empty/non-empty",
			env.RateCardVersion, env.SubscriptionModelVersion)
	}
	if len(env.Scope) == 0 {
		t.Fatalf("scope missing")
	}
	// The total carries its explain (M1): without it the card's hover/click
	// promise is unbuildable.
	e := env.Data.Totals.BlendedCost.Explain
	if e == nil {
		t.Fatalf("totals.blended_cost.explain is nil")
	}
	if e.Formula == "" || e.Inputs == "" || e.NullReasons == nil {
		t.Fatalf("explain = %+v", e)
	}
	if env.Data.ShareLabel != "known_cost" || env.Data.CacheDenominator == "" || env.Data.IntervalSource == "" {
		t.Fatalf("labels missing: share=%q cache=%q interval=%q",
			env.Data.ShareLabel, env.Data.CacheDenominator, env.Data.IntervalSource)
	}
	if env.Data.Totals.CacheHitRate.Denominator != derive.CacheDenominator {
		t.Fatalf("cache denominator = %q", env.Data.Totals.CacheHitRate.Denominator)
	}
	if len(env.Data.PeakConcurrency.Bins) != derive.SparklineBins {
		t.Fatalf("bins = %d, want %d", len(env.Data.PeakConcurrency.Bins), derive.SparklineBins)
	}
	pinnedRec, pinnedEnv := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z&card_version=streamlake-floor@2026-10-21")
	if pinnedRec.Code != http.StatusOK {
		t.Fatalf("pinned status = %d: %s", pinnedRec.Code, pinnedRec.Body.String())
	}
	if pinnedEnv.RateCardVersion != "streamlake-floor@2026-10-21" {
		t.Fatalf("pinned rate_card_version = %q, want streamlake-floor@2026-10-21", pinnedEnv.RateCardVersion)
	}
}

func TestBriefScopeFilterApplies(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, writeTagFixture(t), "", subs)
	_, alpha := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z&project=alpha")
	_, beta := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z&project=beta")
	if alpha.Matched == beta.Matched {
		t.Fatalf("project scope did not change the matched count (%d both)", alpha.Matched)
	}
	if alpha.Matched <= beta.Matched {
		t.Fatalf("alpha matched %d, beta %d: the fixture has more alpha rows", alpha.Matched, beta.Matched)
	}
	for _, row := range alpha.Data.TopProjects {
		if row.Repo != "alpha" {
			t.Fatalf("project scope leaked: %q", row.Repo)
		}
	}
}

func TestBriefUnknownTag400(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, writeTagFixture(t), "", subs)
	rec, _ := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z&tag=nope")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "unknown_tag") {
		t.Fatalf("body = %s, want unknown_tag", rec.Body.String())
	}
}

func TestBriefEnvelopePartial(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tag_annotations.jsonl")
	// One valid record and one corrupt line: the store is partial, and the
	// envelope says so instead of dropping the warning.
	body := costTagFixture + "{not json\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, path, "", subs)
	rec, env := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !env.Partial {
		t.Fatalf("partial = false with a corrupt tag line")
	}
	found := false
	for _, w := range env.Warnings {
		if w.Source == "tags" {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings = %+v, want the tag warning", env.Warnings)
	}
}

func TestBriefOmittedEventReasons(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	// A resolved generations path with no readable log: the type is omitted
	// with its reason, never guessed from observations.
	mux := briefMux(t, res, writeTagFixture(t), filepath.Join(t.TempDir(), "missing.jsonl"), subs)
	_, env := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	found := false
	for _, o := range env.Data.EventsOmitted {
		if o.Type == derive.EventNewProviderFirst && o.Reason == derive.OmitGenerationsUnavailable {
			found = true
		}
	}
	if !found {
		t.Fatalf("events_omitted = %+v", env.Data.EventsOmitted)
	}
}

func TestBriefNoSecrets(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	mux := briefMux(t, res, writeTagFixture(t), "", subs)
	rec, env := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	body := rec.Body.String()
	for _, forbidden := range []string{"/home/", `"home"`, "prompt", "response", "sess-a"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("payload carries %q: %s", forbidden, body)
		}
	}
	for _, s := range env.Data.TopSessions {
		if len(s.Key) != 24 {
			t.Fatalf("session key = %q, want a 24-char hash", s.Key)
		}
	}
}

func TestBriefQuotaOscillationParity(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	durableDir := t.TempDir()
	tagsPath := writeTagFixture(t)
	gensPath := filepath.Join(durableDir, "openrouter_generations.jsonl")
	if err := os.WriteFile(gensPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	sentinel := quota.ContinuitySentinelEvent{
		Plan:             "claude-max",
		Window:           "5h",
		Kind:             quota.SentinelKindUnreset,
		PrePercent:       42,
		TransientPercent: 0,
		RecoveredPercent: 43,
		FirstSeenAt:      time.Date(2026, 10, 12, 5, 0, 0, 0, time.UTC),
		DetectedAt:       time.Date(2026, 10, 12, 5, 3, 0, 0, time.UTC),
		HysteresisSecs:   180,
	}
	raw, err := json.Marshal(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(durableDir, quota.ContinuitySentinelsFilename), append(raw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	mux := briefMux(t, res, tagsPath, gensPath, subs)
	_, webEnv := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")

	oldScan, oldSubs, oldPaths := briefScan, briefSubscriptions, briefPaths
	t.Cleanup(func() {
		briefScan, briefSubscriptions, briefPaths = oldScan, oldSubs, oldPaths
	})
	briefScan = func(local.Options) local.Result { return res }
	briefSubscriptions = func() []pricing.Subscription { return subs }
	briefPaths = func() (string, string) { return tagsPath, gensPath }

	var cliOut, cliDiag bytes.Buffer
	code := runBrief([]string{
		"--since", "2026-10-12T00:00:00Z",
		"--as-of", "2026-10-12T08:00:00Z",
		"--format", "json",
	}, &cliOut, &cliDiag)
	if code != 0 {
		t.Fatalf("runBrief code = %d, diag = %s", code, cliDiag.String())
	}
	var cliEnv struct {
		Data derive.BriefPayload `json:"data"`
	}
	if err := json.Unmarshal(cliOut.Bytes(), &cliEnv); err != nil {
		t.Fatal(err)
	}

	findOsc := func(evs []derive.BriefEvent) []derive.BriefEvent {
		var out []derive.BriefEvent
		for _, e := range evs {
			if e.Type == derive.EventQuotaOscillation {
				out = append(out, e)
			}
		}
		return out
	}
	webOsc := findOsc(webEnv.Data.Events)
	cliOsc := findOsc(cliEnv.Data.Events)
	if len(webOsc) != 1 || len(cliOsc) != 1 {
		t.Fatalf("quota_oscillation count web=%d cli=%d, want 1 each", len(webOsc), len(cliOsc))
	}
	if webOsc[0].Plan != "claude-max" || webOsc[0].Text != cliOsc[0].Text || webOsc[0].Link != cliOsc[0].Link {
		t.Fatalf("web vs cli mismatch: web=%+v cli=%+v", webOsc[0], cliOsc[0])
	}
}

func TestBriefReadsGenerationsFromDir(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	dir := t.TempDir()
	gensPath := filepath.Join(dir, "openrouter_generations.jsonl")
	genLine := `{"generation_id":"g1","model":"anthropic/claude-3.7-sonnet","provider":"StreamLake","session_id":"s1","tokens_prompt":100,"tokens_completion":50,"cached_tokens":20,"total_tokens":150,"cost":0.01,"created_at":"2026-10-12T04:00:00Z"}` + "\n"
	if err := os.WriteFile(gensPath, []byte(genLine), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := briefMux(t, res, writeTagFixture(t), gensPath, subs)
	rec, env := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	for _, om := range env.Data.EventsOmitted {
		if om.Reason == derive.OmitGenerationsUnavailable {
			t.Fatalf("brief failed to read generations from %s: omitted=%+v", gensPath, env.Data.EventsOmitted)
		}
	}
}

func TestBriefUnreadableTagStoreFailsClosedWithTagScope(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	// Passing a directory as tagsPath makes tags.Load fail with a read error.
	mux := briefMux(t, res, t.TempDir(), "", subs)
	rec, _ := getBrief(t, mux, "/api/v1/brief?since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z&tag=mid")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "tag_store_unreadable") {
		t.Fatalf("body = %s, want tag_store_unreadable", rec.Body.String())
	}
}
