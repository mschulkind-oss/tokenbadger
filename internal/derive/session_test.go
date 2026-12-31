package derive

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// sessionKeyShape is the only session identity a payload carries or a route
// accepts: 24 lowercase hex characters, never a raw id.
var sessionKeyShape = regexp.MustCompile(`^[0-9a-f]{24}$`)

// TestSessionKeyOneDefinition pins the one session key: derive delegates to
// the collector, and the pre-R5 spelling is an alias, so a brief row key, a
// models waste key, a cache cold-heavy key and an SDK session_key are the
// same string (plan §2.1).
func TestSessionKeyOneDefinition(t *testing.T) {
	for _, raw := range []string{"sess-alpha", "sess-beta", "0f3c9a1b-2d4e-4f60-8a1b-2c3d4e5f6a7b"} {
		want := local.SessionKey(raw)
		if got := SessionKey(raw); got != want {
			t.Fatalf("SessionKey(%q) = %q, want local.SessionKey %q", raw, got, want)
		}
		if got := HashedSessionKey(raw); got != want {
			t.Fatalf("HashedSessionKey(%q) = %q, want %q", raw, got, want)
		}
		if !sessionKeyShape.MatchString(want) {
			t.Fatalf("SessionKey(%q) = %q, want 24 lowercase hex", raw, want)
		}
	}
	// Distinct raw ids never collide into one key: a shared key would merge
	// two sessions' dollars. (An empty raw id still hashes, so every
	// population skips rows with no session before keying them.)
	if SessionKey("sess-alpha") == SessionKey("sess-beta") {
		t.Fatal("two raw ids hashed to one key")
	}
}

// sessionFixture is the drill fixture: two additive sessions with known
// dollars, one the card cannot price, one workflow run whose lane sits under
// the first session, and paired evidence for its outcome.
func sessionFixture() local.Result {
	return local.Result{
		Observations: []local.Observation{
			{
				IdentityKey: "id-a1", Disposition: "included", Agent: "pi", Repo: "alpha",
				Session: "sess-a", Model: coordFloorModel, Provider: "openrouter",
				Grain: "tokstats", Time: briefAt("2026-10-10T01:00:00Z"),
				Tokens: local.Tokens{Input: wfToken(1_000), Output: wfToken(500), CacheRead: wfToken(2_000), Total: wfToken(3_500)},
			},
			{
				IdentityKey: "id-a2", Disposition: "included", Agent: "pi", Repo: "alpha",
				Session: "sess-a", Model: "m2", Provider: "openrouter",
				Grain: "tokstats", Time: briefAt("2026-10-10T02:00:00Z"),
				Tokens: local.Tokens{Input: wfToken(100), Output: wfToken(50), CacheRead: wfToken(0), Total: wfToken(150)},
			},
			{
				IdentityKey: "id-b1", Disposition: "included", Agent: "pi", Repo: "beta",
				Session: "sess-b", Model: coordFloorModel, Provider: "openrouter",
				Grain: "tokstats", Time: briefAt("2026-10-10T03:00:00Z"),
				Tokens: local.Tokens{Input: wfToken(10), Output: wfToken(5), CacheRead: wfToken(0), Total: wfToken(15)},
			},
			{
				// An ambiguous identity view is never additive: it is in no
				// session's totals.
				IdentityKey: "id-amb", Disposition: "ambiguous_identity", Agent: "pi", Repo: "alpha",
				Session: "sess-a", Model: "m2", Provider: "openrouter",
				Grain: "tokstats", Time: briefAt("2026-10-10T02:30:00Z"),
				Tokens: local.Tokens{Input: wfToken(9_999), Total: wfToken(9_999)},
			},
		},
		SDKObservations: []local.SDKObservation{
			pairedSDK("obs-a1", "alpha", "a", "2026-10-10T01:00:00Z", 3_500),
		},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), usd(0.001)),
		},
	}
}

// TestSessionListRanksAndFilters pins the list: cost desc with unknown last,
// the at-instant filter, the project scope, and that an ambiguous view is in
// no total.
func TestSessionListRanksAndFilters(t *testing.T) {
	c := card(t)
	res := sessionFixture()
	// A third session the card cannot price: it must sort last.
	unknown := local.Observation{
		IdentityKey: "id-u1", Disposition: "included", Agent: "pi", Repo: "alpha",
		Session: "sess-u", Model: "mystery-model", Provider: "",
		Grain: "tokstats", Time: briefAt("2026-10-10T04:00:00Z"),
		Tokens: local.Tokens{Input: wfToken(1), Output: wfToken(1), CacheRead: wfToken(0), Total: wfToken(2)},
	}
	res.Observations = append(res.Observations, unknown)

	list := Sessions(res, coordWindow(), time.Time{}, &c, nil)
	if len(list.Rows) != 3 {
		t.Fatalf("rows = %d, want 3 sessions", len(list.Rows))
	}
	// sess-a's own total: 3500 + 150, never the ambiguous 9_999.
	if got := list.Rows[0].Key; got != SessionKey("sess-a") {
		t.Fatalf("first row = %q, want the costliest session", got)
	}
	if list.Rows[0].Tokens == nil || *list.Rows[0].Tokens != 3_650 {
		t.Fatalf("sess-a tokens = %v, want 3650", list.Rows[0].Tokens)
	}
	if last := list.Rows[len(list.Rows)-1]; last.Key != SessionKey("sess-u") || last.Cost.Blended != nil {
		t.Fatalf("last row = %+v, want the unknown-cost session", last)
	}
	if list.Rows[0].Outcome != OutcomeOK {
		t.Fatalf("sess-a outcome = %q, want ok", list.Rows[0].Outcome)
	}
	if list.Rows[1].Outcome != OutcomeUnknown {
		t.Fatalf("a session with no paired evidence reads %q, want unknown", list.Rows[1].Outcome)
	}
	// Models are ordered by that session's own spend.
	if len(list.Rows[0].Models) != 2 || list.Rows[0].Models[0] != coordFloorModel {
		t.Fatalf("models = %v", list.Rows[0].Models)
	}

	// The at-instant filter keeps the sessions active then: sess-a runs
	// 01:00-02:00, sess-b at 03:00.
	at := briefAt("2026-10-10T01:30:00Z")
	narrowed := Sessions(res, coordWindow(), at, &c, nil)
	if len(narrowed.Rows) != 1 || narrowed.Rows[0].Key != SessionKey("sess-a") {
		t.Fatalf("at filter = %+v", narrowed.Rows)
	}
	if narrowed.At != "2026-10-10T01:30:00Z" {
		t.Fatalf("at = %q", narrowed.At)
	}

	// The project scope selects the same population the rows do.
	scoped := coordWindow()
	scoped.Projects = []string{"beta"}
	if got := Sessions(res, scoped, time.Time{}, &c, nil); len(got.Rows) != 1 || got.Rows[0].Project != "beta" {
		t.Fatalf("project scope = %+v", got.Rows)
	}
}

// TestSessionDetailFromAnyOutlierLink pins the drill: every key the four
// outlier payloads emit resolves to a header whose tokens and blended dollar
// are the test's own sums over that session's rows.
func TestSessionDetailFromAnyOutlierLink(t *testing.T) {
	c := card(t)
	subs := []pricing.Subscription{localfixtureSubscription()}
	res := sessionFixture()
	rows := additiveRows(res, coordWindow())

	// The four payloads' session keys: Brief top sessions, Models waste rows,
	// Cache cold-heavy rows, Coordination lanes.
	brief := Brief(res, coordWindow(), &c, subs, BriefInputs{})
	keys := []string{}
	for _, s := range brief.TopSessions {
		keys = append(keys, s.Key)
	}
	for _, row := range Models(res, coordWindow(), &c, subs, ModelsInputs{}).Waste.Rows {
		keys = append(keys, row.Key)
	}
	for _, row := range coldHeavy(rows, coordWindow(), nil).Rows {
		keys = append(keys, row.Key)
	}
	for _, run := range Coordination(res, coordWindow(), &c, subs).Runs {
		for _, lane := range run.Lanes {
			if lane.SessionKey != "" {
				keys = append(keys, lane.SessionKey)
			}
		}
	}
	if len(keys) < 3 {
		t.Fatalf("only %d outlier keys: the fixture must reach all four payloads", len(keys))
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		detail, err := SessionDetail(res, coordWindow(), key, "", &c, subs)
		if err != nil {
			t.Fatalf("SessionDetail(%q): %v", key, err)
		}
		if detail.Header.SessionKey != key {
			t.Fatalf("header key = %q, want %q", detail.Header.SessionKey, key)
		}
		// The test's own sums over the rows that session owns.
		var wantTokens int64
		var wantMixes []pricing.Mix
		found := false
		for _, o := range rows {
			if o.Session != "" && SessionKey(o.Session) == key {
				found = true
				wantTokens += *o.Tokens.Total.Value
				wantMixes = append(wantMixes, MixOf(o))
			}
		}
		if !found {
			// A lane-only session: the detail is real and its dollar is
			// unknown for a stated reason.
			if detail.Header.Cost.Blended != nil || detail.Header.Cost.NullReason == "" {
				t.Fatalf("%q: lane-only session = %+v", key, detail.Header.Cost)
			}
			continue
		}
		if detail.Header.Tokens.Total == nil || *detail.Header.Tokens.Total != wantTokens {
			t.Fatalf("%q: header tokens = %v, want %d", key, detail.Header.Tokens.Total, wantTokens)
		}
		want := pricing.Rollup(wantMixes, &c, subs)
		if detail.Header.Cost.Blended == nil || want.Blended == nil || !coordNear(*detail.Header.Cost.Blended, *want.Blended) {
			t.Fatalf("%q: header blended = %v, want %v", key, detail.Header.Cost.Blended, want.Blended)
		}
	}
}

// TestSessionDetailTimelineGrains pins that grains are never pooled: a
// requested grain keeps only its rows, each row names its own grain, and a
// row without that grain's timing carries the reason.
func TestSessionDetailTimelineGrains(t *testing.T) {
	c := card(t)
	res := sessionFixture()
	tokstats, _ := SessionDetail(res, coordWindow(), SessionKey("sess-a"), "", &c, nil)
	if tokstats.Header.Grain != "tokstats" {
		t.Fatalf("header grain = %q", tokstats.Header.Grain)
	}
	if len(tokstats.Requests) != 2 {
		t.Fatalf("requests = %d, want the session's 2 additive rows", len(tokstats.Requests))
	}
	for _, row := range tokstats.Requests {
		if row.Grain != "tokstats" {
			t.Fatalf("row grain = %q", row.Grain)
		}
		if row.CompletedMS != nil || row.TimingNAReason != TimingNAGrain {
			t.Fatalf("untimed row = %+v, want timing_na_reason %q", row, TimingNAGrain)
		}
	}
	// A grain the session has no rows on keeps nothing, and never merges the
	// tokstats rows into it.
	other, err := SessionDetail(res, coordWindow(), SessionKey("sess-a"), "sdk", &c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Requests) != 0 || other.Header.Grain != "sdk" {
		t.Fatalf("sdk grain = %d rows, grain %q", len(other.Requests), other.Header.Grain)
	}
	if other.Header.Tokens.Total == nil || *other.Header.Tokens.Total != 3_650 {
		t.Fatalf("the header totals changed with the grain: %v", other.Header.Tokens.Total)
	}
}

// TestSessionDetailLaneTree pins the lane tree: the session's run lanes are
// attributed, a non-included lane is grouped under the literal label and
// never summed, and the join is by session key only.
func TestSessionDetailLaneTree(t *testing.T) {
	c := card(t)
	res := sessionFixture()
	dropped := wfLane("run-a", "alpha", coordFloorModel, "a", "2026-10-10T01:30:00Z", "2026-10-10T01:40:00Z", laneTokens(1_000, 500, 0), nil)
	dropped.Disposition = "usage_unavailable"
	res.WorkflowAgents = append(res.WorkflowAgents, dropped)

	detail, err := SessionDetail(res, coordWindow(), SessionKey("sess-a"), "", &c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Lanes) != 1 || !detail.Lanes[0].Attributed {
		t.Fatalf("lanes = %+v, want one attributed lane", detail.Lanes)
	}
	if len(detail.UnattributedLanes) != 1 || detail.UnattributedLanes[0].Label != UnattributedLabel {
		t.Fatalf("unattributed = %+v", detail.UnattributedLanes)
	}
	if detail.UnattributedLanes[0].Attributed {
		t.Fatal("an unattributed lane claims attribution")
	}
	if detail.Lanes[0].Tokens.Total == nil || *detail.Lanes[0].Tokens.Total != 15 {
		t.Fatalf("lane tokens = %v", detail.Lanes[0].Tokens.Total)
	}
	if len(detail.WorkflowRuns) != 1 || detail.WorkflowRuns[0].Agents != 1 {
		t.Fatalf("runs = %+v, want one run with one included lane", detail.WorkflowRuns)
	}
	if detail.WorkflowRuns[0].Tokens.Total == nil || *detail.WorkflowRuns[0].Tokens.Total != 15 {
		t.Fatalf("run tokens = %v, want the included lane's 15", detail.WorkflowRuns[0].Tokens.Total)
	}
	if detail.Lanes[0].Outcome != OutcomeOK {
		t.Fatalf("lane outcome = %q, want the session's ok", detail.Lanes[0].Outcome)
	}

	// A lane whose session key belongs to another session never appears.
	other, err := SessionDetail(res, coordWindow(), SessionKey("sess-b"), "", &c, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Lanes) != 0 || len(other.WorkflowRuns) != 0 {
		t.Fatalf("sess-b inherited another session's lanes: %+v", other.Lanes)
	}
}

// TestSessionDetailNoContent pins PC: the payload carries keys, tokens and
// timings, never a prompt, response, transcript or home path.
func TestSessionDetailNoContent(t *testing.T) {
	c := card(t)
	res := sessionFixture()
	detail, err := SessionDetail(res, coordWindow(), SessionKey("sess-a"), "", &c, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(v any)
	walk = func(v any) {
		switch node := v.(type) {
		case map[string]any:
			for k, child := range node {
				switch strings.ToLower(k) {
				case "content", "prompt", "response", "text", "body", "message":
					t.Fatalf("payload carries a %q key", k)
				}
				walk(child)
			}
		case []any:
			for _, child := range node {
				walk(child)
			}
		case string:
			if strings.Contains(node, "/home/") {
				t.Fatalf("payload carries a home path: %q", node)
			}
		}
	}
	walk(doc)
}

// TestSessionDetailUnknownKey pins the unknown answer: an absent key is an
// error code, never an empty payload.
func TestSessionDetailUnknownKey(t *testing.T) {
	c := card(t)
	res := sessionFixture()
	for _, key := range []string{"", SessionKey("sess-absent"), "not-a-key"} {
		if _, err := SessionDetail(res, coordWindow(), key, "", &c, nil); !errors.Is(err, ErrUnknownSession) {
			t.Fatalf("SessionDetail(%q) err = %v, want %v", key, err, ErrUnknownSession)
		}
	}
	// A key outside the window is unknown for this window: the detail is
	// windowed like every other payload.
	outside := Filter{Since: briefAt("2026-10-09T00:00:00Z"), AsOf: briefAt("2026-10-09T01:00:00Z")}
	if _, err := SessionDetail(res, outside, SessionKey("sess-a"), "", &c, nil); !errors.Is(err, ErrUnknownSession) {
		t.Fatalf("out-of-window key err = %v, want %v", err, ErrUnknownSession)
	}
}

func TestSessionDetailTTFTVsDecode(t *testing.T) {
	c := card(t)
	stallObs := row("2026-10-10T01:00:00Z", "alpha", "sess-vitals", "cloudflare", marketModel, 10_000, 500, 0)
	stallObs.Grain = "tokstats"
	stallTTFT := 125_000.0
	stallDur := int64(130_000)
	stallObs.TokStats = &local.TokStats{FirstDeltaMS: &stallTTFT, DurationMS: &stallDur}

	fastObs := row("2026-10-10T01:05:00Z", "alpha", "sess-vitals", "gmicloud", marketModel, 1_000, 500, 0)
	fastObs.Grain = "tokstats"
	fastTTFT := 500.0
	fastDur := int64(5_500)
	fastObs.TokStats = &local.TokStats{FirstDeltaMS: &fastTTFT, DurationMS: &fastDur}

	// A row on a different grain ("core") is excluded when grain="tokstats".
	otherGrain := row("2026-10-10T01:06:00Z", "alpha", "sess-vitals", "gmicloud", marketModel, 1_000, 100, 0)
	otherGrain.Grain = "core"

	res := local.Result{Observations: []local.Observation{stallObs, fastObs, otherGrain}}
	got, err := SessionDetail(res, coordWindow(), SessionKey("sess-vitals"), "tokstats", &c, nil)
	if err != nil {
		t.Fatalf("SessionDetail err = %v", err)
	}
	if got.QueueStalls != 1 {
		t.Fatalf("QueueStalls = %d, want 1", got.QueueStalls)
	}
	if len(got.Requests) != 2 {
		t.Fatalf("requests = %d, want 2 (tokstats only, never pooled with core)", len(got.Requests))
	}
	req0 := got.Requests[0]
	if !req0.QueueStall || req0.TTFTMS == nil || *req0.TTFTMS != 125_000.0 {
		t.Fatalf("req0 = %+v, want QueueStall=true and TTFTMS=125000", req0)
	}
	if req0.DecodeMS == nil || *req0.DecodeMS != 5_000.0 {
		t.Fatalf("req0.DecodeMS = %v, want 5000", req0.DecodeMS)
	}
	if req0.DecodeRateTokS == nil || *req0.DecodeRateTokS != 100.0 {
		t.Fatalf("req0.DecodeRateTokS = %v, want 100.0 (500 tok / 5s)", req0.DecodeRateTokS)
	}
	req1 := got.Requests[1]
	if req1.QueueStall {
		t.Fatalf("req1.QueueStall = true, want false")
	}
}

func TestSessionDetailCompactionPrefixBreakFlagsTimeline(t *testing.T) {
	c := card(t)
	turnRow := func(ts, sess, prov string, inTok, outTok, cacheRead int64, turnMS float64) local.Observation {
		r := row(ts, "alpha", sess, prov, marketModel, inTok, outTok, cacheRead)
		r.Grain = "sdk"
		r.Performance = &local.Performance{TurnMS: &turnMS}
		return r
	}
	res := local.Result{Observations: []local.Observation{
		turnRow("2026-10-10T00:10:00Z", "sess-comp", marketRoute, 5_000, 500, 450_000, 3_000),
		turnRow("2026-10-10T00:20:00Z", "sess-comp", marketRoute, 480_000, 2_000, 0, 540_000),
		turnRow("2026-10-10T00:22:00Z", "sess-comp", marketRoute, 3_000, 400, 110_000, 4_000),
		// Provider-switch session must NOT flag compaction prefix break.
		turnRow("2026-10-10T00:10:00Z", "sess-flap", marketRoute, 5_000, 500, 450_000, 3_000),
		turnRow("2026-10-10T00:20:00Z", "sess-flap", "deepseek", 480_000, 2_000, 0, 45_000),
	}}

	detail, err := SessionDetail(res, coordWindow(), SessionKey("sess-comp"), "", &c, nil)
	if err != nil {
		t.Fatalf("SessionDetail(sess-comp): %v", err)
	}
	if len(detail.CompactionPrefixBreaks) != 1 {
		t.Fatalf("compaction_prefix_breaks = %d, want 1: %+v", len(detail.CompactionPrefixBreaks), detail.CompactionPrefixBreaks)
	}
	if len(detail.Requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(detail.Requests))
	}
	if detail.Requests[0].CompactionPrefixBreak || detail.Requests[2].CompactionPrefixBreak {
		t.Fatalf("warm turns should not be flagged: %+v", detail.Requests)
	}
	flagged := detail.Requests[1]
	if !flagged.CompactionPrefixBreak {
		t.Fatalf("request[1] compaction_prefix_break = false, want true")
	}
	if flagged.CompactionClassification != ClassificationArchitecturalPrefixBreak {
		t.Fatalf("classification = %q, want %q", flagged.CompactionClassification, ClassificationArchitecturalPrefixBreak)
	}
	if flagged.ColdPrefillTokens == nil || *flagged.ColdPrefillTokens != 480_000 {
		t.Fatalf("cold_prefill_tokens = %v, want 480000", flagged.ColdPrefillTokens)
	}
	if flagged.CompactionLatencyCostMS == nil || *flagged.CompactionLatencyCostMS != 536_000 {
		t.Fatalf("compaction_latency_cost_ms = %v, want 536000", flagged.CompactionLatencyCostMS)
	}

	flapDetail, err := SessionDetail(res, coordWindow(), SessionKey("sess-flap"), "", &c, nil)
	if err != nil {
		t.Fatalf("SessionDetail(sess-flap): %v", err)
	}
	if len(flapDetail.CompactionPrefixBreaks) != 0 {
		t.Fatalf("provider switch misclassified as compaction: %+v", flapDetail.CompactionPrefixBreaks)
	}
	for i, r := range flapDetail.Requests {
		if r.CompactionPrefixBreak {
			t.Fatalf("flap request[%d] unexpectedly flagged as compaction_prefix_break", i)
		}
	}
}

func TestRequestCompletedMS_LegacyTokrateAndTokstatsE2E(t *testing.T) {
	turnMS := 1234.0
	start := int64(10_000)
	end := int64(12_500)
	e2e := int64(3_456)
	dur := int64(3_000)

	legacyTurn := local.Observation{
		Grain:       "legacy_tokrate",
		Performance: &local.Performance{TurnMS: &turnMS},
	}
	if got := requestCompletedMS(legacyTurn); got == nil || *got != 1234.0 {
		t.Fatalf("legacy_tokrate TurnMS = %v, want 1234", got)
	}

	legacySpan := local.Observation{
		Grain: "legacy_tokrate",
		Performance: &local.Performance{
			AnchoredBy:    "turn_start",
			TurnStartedAt: &start,
			EndedAt:       &end,
		},
	}
	if got := requestCompletedMS(legacySpan); got == nil || *got != 2500.0 {
		t.Fatalf("legacy_tokrate span = %v, want 2500", got)
	}

	tokE2E := local.Observation{
		Grain:    "tokstats",
		TokStats: &local.TokStats{E2EMS: &e2e, DurationMS: &dur},
	}
	if got := requestCompletedMS(tokE2E); got == nil || *got != 3456.0 {
		t.Fatalf("tokstats E2EMS = %v, want 3456", got)
	}

	for _, sdkGrain := range []string{"sdk", "sdk_stream_invocation", "sdk_assistant_message"} {
		sdkObs := local.Observation{
			Grain:       sdkGrain,
			Performance: &local.Performance{TurnMS: &turnMS},
		}
		if got := requestCompletedMS(sdkObs); got == nil || *got != 1234.0 {
			t.Fatalf("%s TurnMS = %v, want 1234", sdkGrain, got)
		}
	}

	unknownGrain := local.Observation{
		Grain:       "core",
		Performance: &local.Performance{TurnMS: &turnMS},
	}
	if got := requestCompletedMS(unknownGrain); got != nil {
		t.Fatalf("unknown grain CompletedMS = %v, want nil", got)
	}
}
