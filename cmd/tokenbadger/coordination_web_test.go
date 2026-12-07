package main

// Coordination and session endpoint contracts: the envelope key list and its
// partial/limited flags, byte-identical data between the endpoint and the CLI
// for one window, the unknown-key 404, the legacy-route precedence, and the
// no-secrets rule. Both consumers ride the same seams, so the fixture is
// injected through the snapshot cache (endpoints) and the scan var (CLI).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/provider"
)

const coordTestWindow = "since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z"

func coordTestAt(ts string) time.Time {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func coordToken(n int64) local.Token {
	return local.Token{Value: &n, Fidelity: "observed"}
}

func coordLaneTokens(in, out, cached int64) local.Tokens {
	total := in + out + cached
	return local.Tokens{
		Input: coordToken(in), Output: coordToken(out), CacheRead: coordToken(cached),
		CacheWrite: coordToken(0), Reasoning: coordToken(0), Total: coordToken(total),
	}
}

// coordinationFixtureResult is the shared priced fixture plus the workflow and
// SDK evidence the coordination payload needs: two runs under one project, one
// lane the run does not attribute, and paired frame-keyed observations.
func coordinationFixtureResult() local.Result {
	res := localfixture.PricedResult()
	// The priced fixture appends its three 2026-10-12 rows (the ones inside
	// coordTestWindow) last; the four 2026-10-10 rows stay outside it.
	inWindowSessions := []string{"sess-billed", "sess-sub", "sess-unclassified"}
	for i := range res.Observations {
		if i < 4 {
			res.Observations[i].Session = "sess-old-" + string(rune('a'+i))
			continue
		}
		res.Observations[i].Session = inWindowSessions[i-4]
	}
	session := local.SessionKey("sess-coord")
	res.WorkflowAgents = []local.WorkflowAgent{
		{
			RunKey: "run-a", AgentKey: "run-a/0", Index: 0, Repo: "alpha", Model: "deepseek/deepseek-v4.1-flash:floor",
			Provider: "unknown", Grain: "workflow_agent", Status: "completed",
			StartedAt: coordTestAt("2026-10-12T01:00:00Z"), EndedAt: coordTestAt("2026-10-12T01:30:00Z"),
			SessionKey: session, Disposition: "included", Tokens: coordLaneTokens(1000, 500, 0),
			RecordedUSD: usdOf(0.0012),
		},
		{
			RunKey: "run-a", AgentKey: "run-a/1", Index: 1, Repo: "alpha", Model: "deepseek/deepseek-v4.1-flash:floor",
			Provider: "unknown", Grain: "workflow_agent", Status: "completed",
			StartedAt: coordTestAt("2026-10-12T01:05:00Z"), EndedAt: coordTestAt("2026-10-12T01:35:00Z"),
			SessionKey: local.SessionKey("sess-lost"), Disposition: "usage_unavailable", Tokens: coordLaneTokens(9, 9, 9),
		},
		{
			RunKey: "run-b", AgentKey: "run-b/0", Index: 0, Repo: "beta", Model: "deepseek/deepseek-v4.1-flash:floor",
			Provider: "unknown", Grain: "workflow_agent", Status: "completed",
			StartedAt: coordTestAt("2026-10-12T02:00:00Z"), EndedAt: coordTestAt("2026-10-12T02:30:00Z"),
			Disposition: "included", Tokens: coordLaneTokens(2000, 1000, 500),
			RecordedUSD: usdOf(0.002),
		},
	}
	root := local.SDKObservation{
		Key: "obs-root", InvocationKey: "inv-root", SessionKey: session, Repo: "alpha",
		RootRunKey: "root-hash", FrameRunKey: "root-hash",
		Pairing: "paired", Disposition: "nonadditive_evidence", Grain: "sdk_stream_invocation",
		Outcome: "success", RetryRelation: "unknown", Time: coordTestAt("2026-10-12T01:01:00Z"),
		Tokens: local.Tokens{Total: coordToken(700)},
	}
	child := root
	child.Key, child.InvocationKey, child.FrameRunKey = "obs-child", "inv-child", "child-hash"
	child.ChildAttemptKey, child.RetryRelation = "attempt-1", "observed"
	child.Tokens = local.Tokens{Total: coordToken(300)}
	res.SDKObservations = []local.SDKObservation{root, child}
	return res
}

func usdOf(v float64) *float64 { return &v }

// coordinationMux wires the coordination and session routes onto a fresh mux
// over the shared snapshot cache, plus a stand-in legacy sessions route so the
// pattern precedence is asserted, not assumed.
func coordinationMux(t *testing.T, res local.Result, tagsPath string, subs []pricing.Subscription) *http.ServeMux {
	t.Helper()
	cache := &exploreSnapshotCache{
		wake: make(chan struct{}, 1), ttl: time.Hour,
		scan: func(string) local.Result { return res },
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/sessions/summary", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"legacy":"summary"}`))
	})
	registerCoordinationRoutes(mux, cache, tagsPath, func() []pricing.Subscription { return subs })
	registerSessionRoutes(mux, cache, tagsPath, func() []pricing.Subscription { return subs })
	return mux
}

// pinCoordinationSeams points both CLI seams at the fixture, so the CLI and
// the endpoints price the same rows.
func pinCoordinationSeams(t *testing.T, res local.Result, tagsPath string, subs []pricing.Subscription) {
	t.Helper()
	oldScan, oldSubs, oldTags := coordinationScan, coordinationSubscriptions, coordinationTagsPath
	oldSessionScan, oldSessionSubs, oldSessionTags := sessionScan, sessionSubscriptions, sessionTagsPath
	coordinationScan = func(local.Options) local.Result { return res }
	coordinationSubscriptions = func() []pricing.Subscription { return subs }
	coordinationTagsPath = func() string { return tagsPath }
	sessionScan = func(local.Options) local.Result { return res }
	sessionSubscriptions = func() []pricing.Subscription { return subs }
	sessionTagsPath = func() string { return tagsPath }
	t.Cleanup(func() {
		coordinationScan, coordinationSubscriptions, coordinationTagsPath = oldScan, oldSubs, oldTags
		sessionScan, sessionSubscriptions, sessionTagsPath = oldSessionScan, oldSessionSubs, oldSessionTags
	})
}

// getJSON fetches a route and decodes the envelope generically, keeping the
// raw data bytes so the parity test compares exactly what each consumer wrote.
func getJSON(t *testing.T, mux *http.ServeMux, path string) (int, map[string]json.RawMessage, []byte) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	body := rec.Body.Bytes()
	if rec.Code != http.StatusOK {
		return rec.Code, nil, body
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("%s: decode: %v\n%s", path, err, body)
	}
	return rec.Code, env, body
}

// runCLIJSON runs one CLI verb and decodes its envelope the same way.
func runCLIJSON(t *testing.T, args ...string) (map[string]json.RawMessage, []byte, int) {
	t.Helper()
	var out, diag bytes.Buffer
	code := run(args, &out, &diag, provider.Reader{})
	if code != 0 {
		t.Fatalf("%v: exit %d: %s", args, code, diag.String())
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("%v: decode: %v\n%s", args, err, out.String())
	}
	return env, out.Bytes(), code
}

// TestCoordinationEnvelope pins the envelope contract: the run count, the
// grain, the agent link naming both consumers, and partial/limited mirroring
// the scan's own flags.
func TestCoordinationEnvelope(t *testing.T) {
	res := coordinationFixtureResult()
	res.Limited, res.GapLimited = true, true
	res.Warnings = []local.Warning{{Code: "file_bound", Source: "alpha/pi", Count: 1}}
	subs := []pricing.Subscription{localfixture.Subscription()}
	mux := coordinationMux(t, res, writeTagFixture(t), subs)

	code, env, body := getJSON(t, mux, "/api/v1/coordination/rollups?"+coordTestWindow)
	if code != http.StatusOK {
		t.Fatalf("status = %d: %s", code, body)
	}
	var view CoordinationRollupsView
	if err := json.Unmarshal(env["data"], &view); err != nil {
		t.Fatalf("data: %v", err)
	}
	if view.Rollups.Runs != 2 || view.Rollups.AgentsN != 2 {
		t.Fatalf("runs/agents = %d/%d, want the 2 in-window runs and their 2 included lanes",
			view.Rollups.Runs, view.Rollups.AgentsN)
	}
	if view.Empty {
		t.Fatal("empty = true for a populated window")
	}
	for _, key := range []string{"coverage", "warnings", "stale", "matched", "limited", "sdk_limited", "partial", "as_of", "profile", "grain", "n", "n_unit", "rate_card_version", "subscription_model_version", "tag_scope", "agent_link", "scope"} {
		if _, ok := env[key]; !ok {
			t.Fatalf("envelope lost %q:\n%s", key, body)
		}
	}
	var grain, nUnit string
	var n int
	_ = json.Unmarshal(env["grain"], &grain)
	_ = json.Unmarshal(env["n"], &n)
	_ = json.Unmarshal(env["n_unit"], &nUnit)
	if grain != "workflow_agent" || nUnit != "runs" || n != view.Rollups.Runs {
		t.Fatalf("grain/n/n_unit = %q/%d/%q", grain, n, nUnit)
	}
	var partial, limited, sdkLimited bool
	_ = json.Unmarshal(env["partial"], &partial)
	_ = json.Unmarshal(env["limited"], &limited)
	_ = json.Unmarshal(env["sdk_limited"], &sdkLimited)
	if !partial || !limited {
		t.Fatalf("partial/limited = %v/%v, want both true for an exit-2 scan", partial, limited)
	}
	if sdkLimited {
		t.Fatal("sdk_limited is not a literal false")
	}
	var warnings []map[string]any
	_ = json.Unmarshal(env["warnings"], &warnings)
	if len(warnings) == 0 {
		t.Fatal("a limited scan reported no warning")
	}
	var link struct {
		CLI      string `json:"cli"`
		Endpoint string `json:"endpoint"`
	}
	_ = json.Unmarshal(env["agent_link"], &link)
	if !strings.HasPrefix(link.CLI, "tokenbadger coordination ") {
		t.Fatalf("agent_link.cli = %q", link.CLI)
	}
	if !strings.HasPrefix(link.Endpoint, "/api/v1/coordination/rollups?") {
		t.Fatalf("agent_link.endpoint = %q", link.Endpoint)
	}
	if !strings.Contains(link.Endpoint, "since=2026-10-12T00%3A00%3A00Z") {
		t.Fatalf("agent_link.endpoint lost the pinned window: %q", link.Endpoint)
	}
}

// TestCoordinationEndpointMatchesCLI pins acceptance check 2's machine half:
// for one window and one predicate the endpoint's data and the CLI's data are
// byte-identical for all three coordination payloads, and both envelopes agree
// on the window, the counts and the agent link.
func TestCoordinationEndpointMatchesCLI(t *testing.T) {
	res := coordinationFixtureResult()
	subs := []pricing.Subscription{localfixture.Subscription()}
	tagsPath := writeTagFixture(t)
	pinCoordinationSeams(t, res, tagsPath, subs)
	mux := coordinationMux(t, res, tagsPath, subs)

	cases := []struct {
		route string
		args  []string
	}{
		{"/api/v1/coordination/rollups?" + coordTestWindow,
			[]string{"coordination", "--view", "rollups", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z", "--format", "json"}},
		{"/api/v1/coordination/runs?" + coordTestWindow,
			[]string{"coordination", "--view", "runs", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z", "--format", "json"}},
		{"/api/v1/coordination/runs/run-a/lanes?" + coordTestWindow,
			[]string{"coordination", "--view", "lanes", "--run", "run-a", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z", "--format", "json"}},
	}
	for _, c := range cases {
		code, handlerEnv, body := getJSON(t, mux, c.route)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", c.route, code, body)
		}
		cliEnv, cliBody, _ := runCLIJSON(t, c.args...)
		if !sameJSON(t, handlerEnv["data"], cliEnv["data"]) {
			t.Fatalf("%s: data differs between consumers\nhandler: %s\ncli:     %s",
				c.route, handlerEnv["data"], cliEnv["data"])
		}
		for _, key := range []string{"grain", "n", "n_unit", "partial", "stale", "tag_scope", "rate_card_version", "agent_link", "as_of", "limited", "sdk_limited"} {
			if !sameJSON(t, handlerEnv[key], cliEnv[key]) {
				t.Fatalf("%s: envelope field %q differs: %s != %s", c.route, key, handlerEnv[key], cliEnv[key])
			}
		}
		if len(cliBody) == 0 {
			t.Fatalf("%s: empty CLI output", c.route)
		}
	}
	// The lanes view is the run's own lanes, not every lane in the window.
	_, env, _ := getJSON(t, mux, "/api/v1/coordination/runs/run-b/lanes?"+coordTestWindow)
	var lanes CoordinationLanesView
	if err := json.Unmarshal(env["data"], &lanes); err != nil {
		t.Fatal(err)
	}
	if lanes.RunKey != "run-b" || len(lanes.Lanes) != 1 || lanes.Lanes[0].AgentKey != "run-b/0" {
		t.Fatalf("run-b lanes = %+v", lanes)
	}
	// An unknown run is a 404, never an empty lane list.
	if code, _, _ := getJSON(t, mux, "/api/v1/coordination/runs/nope/lanes?"+coordTestWindow); code != http.StatusNotFound {
		t.Fatalf("unknown run status = %d, want 404", code)
	}
}

// sameJSON compares two JSON documents by value, not by whitespace: the CLI
// indents its envelope and the handler does not, so the bytes differ while the
// data does not.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var av, bv any
	if err := json.Unmarshal(a, &av); err != nil {
		t.Fatalf("decode a: %v (%s)", err, a)
	}
	if err := json.Unmarshal(b, &bv); err != nil {
		t.Fatalf("decode b: %v (%s)", err, b)
	}
	x, err := json.Marshal(av)
	if err != nil {
		t.Fatal(err)
	}
	y, err := json.Marshal(bv)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(x, y)
}

// TestCoordinationNoSecrets pins PC on every coordination route: no home
// path, no raw session id and no prompt/response key in the JSON.
func TestCoordinationNoSecrets(t *testing.T) {
	res := coordinationFixtureResult()
	subs := []pricing.Subscription{localfixture.Subscription()}
	mux := coordinationMux(t, res, writeTagFixture(t), subs)
	routes := []string{
		"/api/v1/coordination/rollups?" + coordTestWindow,
		"/api/v1/coordination/runs?" + coordTestWindow,
		"/api/v1/coordination/runs/run-a/lanes?" + coordTestWindow,
		"/api/v1/sessions?" + coordTestWindow,
		"/api/v1/sessions/" + local.SessionKey("sess-billed") + "?" + coordTestWindow,
	}
	for _, route := range routes {
		code, _, body := getJSON(t, mux, route)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", route, code, body)
		}
		text := string(body)
		for _, banned := range []string{"/home/", "sess-coord", "sess-billed", "sess-lost"} {
			if strings.Contains(text, banned) {
				t.Fatalf("%s: payload carries %q:\n%s", route, banned, text)
			}
		}
		for _, key := range []string{`"content"`, `"prompt"`, `"response"`, `"body"`, `"message"`} {
			if strings.Contains(text, key) {
				t.Fatalf("%s: payload carries a %s key:\n%s", route, key, text)
			}
		}
	}
}

// TestSessionEndpointEnvelope pins the list envelope and the detail's vitals.
func TestSessionEndpointEnvelope(t *testing.T) {
	res := coordinationFixtureResult()
	subs := []pricing.Subscription{localfixture.Subscription()}
	mux := coordinationMux(t, res, writeTagFixture(t), subs)

	code, env, body := getJSON(t, mux, "/api/v1/sessions?"+coordTestWindow)
	if code != http.StatusOK {
		t.Fatalf("list status = %d: %s", code, body)
	}
	var list derive.SessionsPayload
	if err := json.Unmarshal(env["data"], &list); err != nil {
		t.Fatalf("list data: %v", err)
	}
	if len(list.Rows) == 0 {
		t.Fatalf("no session rows: %s", body)
	}
	var nUnit string
	_ = json.Unmarshal(env["n_unit"], &nUnit)
	if nUnit != "sessions" {
		t.Fatalf("n_unit = %q", nUnit)
	}
	var link struct {
		CLI      string `json:"cli"`
		Endpoint string `json:"endpoint"`
	}
	_ = json.Unmarshal(env["agent_link"], &link)
	if !strings.HasPrefix(link.CLI, "tokenbadger session ") || !strings.HasPrefix(link.Endpoint, "/api/v1/sessions?") {
		t.Fatalf("agent_link = %+v", link)
	}

	key := local.SessionKey("sess-billed")
	code, env, body = getJSON(t, mux, "/api/v1/sessions/"+key+"?"+coordTestWindow)
	if code != http.StatusOK {
		t.Fatalf("detail status = %d: %s", code, body)
	}
	var detail derive.SessionPayload
	if err := json.Unmarshal(env["data"], &detail); err != nil {
		t.Fatalf("detail data: %v", err)
	}
	if detail.Header.SessionKey != key || detail.Header.Rows == 0 {
		t.Fatalf("header = %+v", detail.Header)
	}
	_ = json.Unmarshal(env["agent_link"], &link)
	if !strings.HasPrefix(link.CLI, "tokenbadger session --format json --key "+key) {
		t.Fatalf("detail agent_link.cli = %q", link.CLI)
	}
	if !strings.HasPrefix(link.Endpoint, "/api/v1/sessions/"+key+"?") {
		t.Fatalf("detail agent_link.endpoint = %q", link.Endpoint)
	}

	// The page-local `at` narrows the list and is named in the payload.
	code, env, _ = getJSON(t, mux, "/api/v1/sessions?"+coordTestWindow+"&at=2026-10-12T01:10:00Z")
	if code != http.StatusOK {
		t.Fatalf("at status = %d", code)
	}
	var narrowed derive.SessionsPayload
	_ = json.Unmarshal(env["data"], &narrowed)
	if narrowed.At != "2026-10-12T01:10:00Z" {
		t.Fatalf("at = %q", narrowed.At)
	}
	// An unparseable `at` fails closed instead of listing everything.
	if code, _, _ := getJSON(t, mux, "/api/v1/sessions?at=yesterday"); code != http.StatusBadRequest {
		t.Fatalf("bad at status = %d, want 400", code)
	}
}

// TestSessionEndpointUnknownKey pins the 404 code and the legacy-route
// precedence: a literal /api/v1/sessions/summary still reaches its own
// handler, so the {sessionKey} wildcard cannot swallow the legacy shape.
func TestSessionEndpointUnknownKey(t *testing.T) {
	res := coordinationFixtureResult()
	mux := coordinationMux(t, res, writeTagFixture(t), nil)

	code, _, body := getJSON(t, mux, "/api/v1/sessions/0123456789abcdef01234567?"+coordTestWindow)
	if code != http.StatusNotFound {
		t.Fatalf("status = %d: %s", code, body)
	}
	if !strings.Contains(string(body), `"unknown_session"`) {
		t.Fatalf("body = %s", body)
	}
	code, _, body = getJSON(t, mux, "/api/v1/sessions/summary?"+coordTestWindow)
	if code != http.StatusOK || !strings.Contains(string(body), `"legacy":"summary"`) {
		t.Fatalf("the {sessionKey} route swallowed the legacy summary route: %d %s", code, body)
	}
}

// TestSessionEndpointMatchesCLI pins byte-identical data for the list and the
// detail, and the same unknown-key code on both consumers.
func TestSessionEndpointMatchesCLI(t *testing.T) {
	res := coordinationFixtureResult()
	subs := []pricing.Subscription{localfixture.Subscription()}
	tagsPath := writeTagFixture(t)
	pinCoordinationSeams(t, res, tagsPath, subs)
	mux := coordinationMux(t, res, tagsPath, subs)
	key := local.SessionKey("sess-billed")

	cases := []struct {
		route string
		args  []string
	}{
		{"/api/v1/sessions?" + coordTestWindow,
			[]string{"session", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z", "--format", "json"}},
		{"/api/v1/sessions/" + key + "?" + coordTestWindow,
			[]string{"session", "--key", key, "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z", "--format", "json"}},
	}
	for _, c := range cases {
		code, handlerEnv, body := getJSON(t, mux, c.route)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", c.route, code, body)
		}
		cliEnv, _, _ := runCLIJSON(t, c.args...)
		if !sameJSON(t, handlerEnv["data"], cliEnv["data"]) {
			t.Fatalf("%s: data differs\nhandler: %s\ncli:     %s", c.route, handlerEnv["data"], cliEnv["data"])
		}
		for _, field := range []string{"grain", "n", "n_unit", "partial", "agent_link", "as_of", "matched"} {
			if !sameJSON(t, handlerEnv[field], cliEnv[field]) {
				t.Fatalf("%s: envelope field %q differs: %s != %s", c.route, field, handlerEnv[field], cliEnv[field])
			}
		}
	}

	// The CLI's unknown key is the same code the endpoint's 404 carries.
	var out, diag bytes.Buffer
	if code := run([]string{"session", "--key", "0123456789abcdef01234567", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z"}, &out, &diag, provider.Reader{}); code != 1 {
		t.Fatalf("unknown key exit = %d, want 1", code)
	}
	if !strings.Contains(diag.String(), derive.ErrUnknownSession.Error()) {
		t.Fatalf("unknown key diag = %q", diag.String())
	}
}
