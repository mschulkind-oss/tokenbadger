package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/serve"
	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

type v1Envelope struct {
	Data      json.RawMessage  `json:"data"`
	Warnings  []serve.Warning  `json:"warnings"`
	Partial   bool             `json:"partial"`
	Profile   string           `json:"profile"`
	Scope     serve.ScopeView  `json:"scope"`
	Grain     string           `json:"grain"`
	N         int              `json:"n"`
	NUnit     string           `json:"n_unit"`
	AgentLink *serve.AgentLink `json:"agent_link"`
}

func decodeV1Envelope(t *testing.T, body []byte, into any) v1Envelope {
	t.Helper()
	var env v1Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("invalid envelope JSON: %v\n%s", err, body)
	}
	if len(env.Data) == 0 {
		t.Fatalf("envelope missing data: %s", body)
	}
	if into != nil {
		if err := json.Unmarshal(env.Data, into); err != nil {
			t.Fatalf("invalid envelope data: %v\n%s", err, env.Data)
		}
	}
	return env
}

func TestV1CapabilitiesLiveAndOfflineWithoutOpeningStores(t *testing.T) {
	ledger := &fakeLedger{}
	hosts, origins := LocalAuthorities("8310", nil)
	snap := activity.Empty(time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC))
	hub := NewHub(snap)

	profiles := func() ([]config.ProfileInfo, error) {
		return []config.ProfileInfo{
			{Name: "", Default: true, Exists: true, Path: "/home/secret/.config/tokenbadger/profile.json", StateDir: "/home/secret/.local/state/tokenbadger", Timezone: "America/New_York"},
			{Name: "work", Default: false, Exists: true, Path: "/home/secret/.config/tokenbadger/profiles/work.json", StateDir: "/home/secret/.local/state/tokenbadger/profiles/work", Timezone: "UTC"},
		}, nil
	}

	// Live mode with all planes enabled.
	liveHandler := Handler(hub, Config{
		Hosts:            hosts,
		Origins:          origins,
		Ledger:           ledger,
		DefaultProfile:   "default",
		Profiles:         profiles,
		QuotaSnapshot:    func() []byte { return []byte(`{"version":1,"mode":"live"}`) },
		AnalyticsHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }),
	})

	w := request(liveHandler, "GET", "http://localhost:8310/api/v1/capabilities", "localhost:8310", "")
	if w.Code != 200 {
		t.Fatalf("capabilities status %d: %s", w.Code, w.Body.String())
	}
	if len(ledger.calls) != 0 {
		t.Fatalf("capabilities opened heavy ledger store: %v", ledger.calls)
	}
	if strings.Contains(w.Body.String(), "/home/secret") {
		t.Fatalf("capabilities leaked filesystem path: %s", w.Body.String())
	}

	var caps Capabilities
	env := decodeV1Envelope(t, w.Body.Bytes(), &caps)
	if env.Grain != "capabilities" || caps.Mode != "live" || caps.DefaultProfile != "default" {
		t.Fatalf("unexpected live capabilities: %+v %+v", env, caps)
	}
	if !caps.Planes.Activity.Enabled || !caps.Planes.Ledger.Enabled || !caps.Planes.Quota.Enabled || !caps.Planes.Analytics.Enabled {
		t.Fatalf("expected all planes enabled: %+v", caps.Planes)
	}
	if len(caps.Profiles) != 2 || caps.Profiles[0].Name != "default" || caps.Profiles[1].Name != "work" {
		t.Fatalf("unexpected profiles: %+v", caps.Profiles)
	}
	if caps.Freshness.ActivityAt == nil {
		t.Fatalf("expected activity_at freshness timestamp")
	}

	// Offline mode with no ledger.
	offlineHandler := Handler(hub, Config{
		Hosts:    hosts,
		Origins:  origins,
		Offline:  true,
		Profiles: profiles,
	})
	w = request(offlineHandler, "GET", "http://localhost:8310/api/v1/capabilities", "localhost:8310", "")
	if w.Code != 200 {
		t.Fatalf("offline capabilities status %d: %s", w.Code, w.Body.String())
	}
	var offCaps Capabilities
	decodeV1Envelope(t, w.Body.Bytes(), &offCaps)
	if offCaps.Mode != "offline" {
		t.Fatalf("expected offline mode, got %q", offCaps.Mode)
	}
	if offCaps.Planes.Activity.Enabled || offCaps.Planes.Activity.Unavailable != "offline" {
		t.Fatalf("expected activity offline: %+v", offCaps.Planes.Activity)
	}
	if offCaps.Planes.Ledger.Enabled || offCaps.Planes.Ledger.Unavailable != "missing_ledger" {
		t.Fatalf("expected ledger missing_ledger: %+v", offCaps.Planes.Ledger)
	}
}

type todayTestLedger struct {
	*fakeLedger
	byGroup     map[string]wire.Series
	generations []int64
	reads       int
	lastQueries []wire.SeriesQuery
	sleep       time.Duration
}

func (l *todayTestLedger) Series(ctx context.Context, q wire.SeriesQuery) (wire.Series, error) {
	l.reads++
	l.lastQueries = append(l.lastQueries, q)
	if l.sleep > 0 {
		select {
		case <-time.After(l.sleep):
		case <-ctx.Done():
			return wire.Series{}, ctx.Err()
		}
	}
	s := l.byGroup[q.GroupBy]
	if len(l.generations) > 0 {
		s.Generation = l.generations[0]
		l.generations = l.generations[1:]
	}
	return s, l.err
}

func makeTodaySeries(groupBy string, groups ...wire.SeriesGroup) wire.Series {
	start := time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC) // midnight America/New_York
	buckets := make([]wire.BucketBound, 4)
	for i := range buckets {
		buckets[i] = wire.BucketBound{
			Start: wire.Instant(start.Add(time.Duration(i) * 15 * time.Minute)),
			End:   wire.Instant(start.Add(time.Duration(i+1) * 15 * time.Minute)),
		}
	}
	return wire.Series{
		Bucket:   "15min",
		Timezone: "America/New_York",
		GroupBy:  groupBy,
		Buckets:  buckets,
		Groups:   groups,
	}
}

func TestV1TodayGenerationMatchRetryBriefAndQuota(t *testing.T) {
	origNow := ledgerNow
	ledgerNow = func() time.Time { return time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC) }
	defer func() { ledgerNow = origNow }()

	projGroups := []wire.SeriesGroup{
		{
			Keys: []string{"/workspace/alpha", "metered"},
			Columns: &wire.SeriesColumns{
				BilledCostUSD: []string{"1.50", "0", "0", "0.50"},
				Responses:     []int64{2, 0, 0, 1},
			},
		},
		{
			Keys: []string{"/workspace/beta", "subscription"},
			Columns: &wire.SeriesColumns{
				SubscriptionResponses:     []int64{0, 3, 0, 1},
				SubscriptionWeeklyPercent: []float64{0, 1.5, 0, 0.5},
				SubscriptionPlanListUSD:   []string{"0", "2.00", "0", "1.00"},
			},
		},
	}
	modelGroups := []wire.SeriesGroup{
		{
			Keys: []string{"claude-sonnet-4", "metered"},
			Columns: &wire.SeriesColumns{
				BilledCostUSD: []string{"1.50", "0", "0", "0.50"},
				Responses:     []int64{2, 0, 0, 1},
			},
		},
		{
			Keys: []string{"claude-opus-4", "subscription"},
			Columns: &wire.SeriesColumns{
				SubscriptionResponses:     []int64{0, 3, 0, 1},
				SubscriptionWeeklyPercent: []float64{0, 1.5, 0, 0.5},
				SubscriptionPlanListUSD:   []string{"0", "2.00", "0", "1.00"},
			},
		},
	}

	// Simulate generation skew on attempt 1 (gen 1 vs gen 2), then settled on attempt 2 (gen 2 vs gen 2).
	tl := &todayTestLedger{
		fakeLedger: &fakeLedger{},
		byGroup: map[string]wire.Series{
			"workspace,channel": makeTodaySeries("workspace,channel", projGroups...),
			"model,channel":     makeTodaySeries("model,channel", modelGroups...),
		},
		generations: []int64{1, 2, 2, 2},
	}

	pctFive := 42.0
	pctWeek := 18.0
	qSnap := quota.Snapshot{
		SchemaVersion: 1,
		Mode:          "live",
		Accounts: []quota.Account{
			{
				Provider:     "claude",
				AccountLabel: "personal",
				Current: &quota.Observation{
					Provider:   "claude",
					Status:     "ok",
					ObservedAt: time.Date(2026, 12, 7, 10, 15, 0, 0, time.UTC),
					Windows: []quota.Window{
						{ID: "five_hour", UtilizationPercent: &pctFive},
						{ID: "seven_day", UtilizationPercent: &pctWeek},
					},
				},
			},
		},
	}
	qBytes, _ := json.Marshal(qSnap)

	hosts, origins := LocalAuthorities("8310", nil)
	h := Handler(NewHub(activity.Demo(ledgerNow())), Config{
		Hosts:         hosts,
		Origins:       origins,
		Ledger:        tl,
		QuotaSnapshot: func() []byte { return qBytes },
		TodayBrief: func(ctx context.Context, scope uistate.Scope) (*TodayBriefData, error) {
			return &TodayBriefData{
				Events: []derive.BriefEvent{
					{Type: "spend_anomaly", Source: "ledger", Text: "2.4x median spend"},
				},
				EventsOmitted: []derive.BriefOmission{},
			}, nil
		},
	})

	w := get(h, "/api/v1/today?profile=personal&project=alpha")
	if w.Code != 200 {
		t.Fatalf("today status %d: %s", w.Code, w.Body.String())
	}
	if tl.reads != 4 {
		t.Fatalf("expected 4 series reads (2 attempts), got %d", tl.reads)
	}

	var payload TodayPayload
	env := decodeV1Envelope(t, w.Body.Bytes(), &payload)
	if env.Profile != "personal" || env.Grain != "15min" || env.Partial {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	if env.AgentLink == nil || env.AgentLink.CLI != "tokenbadger spend today --profile personal --json" {
		t.Fatalf("unexpected agent link: %+v", env.AgentLink)
	}
	sawPartialScope := false
	for _, w := range env.Warnings {
		if w.Code == "scope-partially-applied" && w.Count == 1 {
			sawPartialScope = true
		}
	}
	if !sawPartialScope {
		t.Fatalf("expected scope-partially-applied warning for unsupported project filter, got %+v", env.Warnings)
	}
	if len(env.Scope.Projects) != 0 {
		t.Fatalf("expected unsupported project filter to be stripped from applied scope, got %+v", env.Scope)
	}

	// Verify supported scope filters (model, harness) are forwarded to SeriesQuery without partial-scope warning.
	tl.lastQueries = nil
	wScoped := get(h, "/api/v1/today?profile=personal&model=claude-sonnet-4&harness=pi")
	if wScoped.Code != 200 {
		t.Fatalf("scoped today status %d: %s", wScoped.Code, wScoped.Body.String())
	}
	var scopedPayload TodayPayload
	scopedEnv := decodeV1Envelope(t, wScoped.Body.Bytes(), &scopedPayload)
	for _, w := range scopedEnv.Warnings {
		if w.Code == "scope-partially-applied" {
			t.Fatalf("unexpected scope-partially-applied warning for supported filters: %+v", scopedEnv.Warnings)
		}
	}
	if len(tl.lastQueries) == 0 {
		t.Fatal("expected Series queries to be recorded")
	}
	for _, q := range tl.lastQueries {
		if q.Model != "claude-sonnet-4" || q.Harness != "pi" {
			t.Fatalf("expected Model=claude-sonnet-4 Harness=pi on SeriesQuery, got %+v", q)
		}
	}
	if !payload.Summary.GenerationSettled || payload.Summary.LedgerGeneration != 2 {
		t.Fatalf("expected settled gen 2: %+v", payload.Summary)
	}
	if payload.Summary.BilledUSD != 2.0 || payload.Summary.PlanWeeklyPct != 2.0 || payload.Summary.Responses != 7 {
		t.Fatalf("unexpected summary: %+v", payload.Summary)
	}
	if len(payload.Projects.Rows) != 2 || payload.Projects.Rows[0].Project != "alpha" {
		t.Fatalf("unexpected projects: %+v", payload.Projects.Rows)
	}
	if len(payload.BilledModels) != 1 || payload.BilledModels[0].Model != "claude-sonnet-4" {
		t.Fatalf("unexpected billed models: %+v", payload.BilledModels)
	}
	if len(payload.PlanModels) != 1 || payload.PlanModels[0].Model != "claude-opus-4" {
		t.Fatalf("unexpected plan models: %+v", payload.PlanModels)
	}
	if len(payload.Brief.Events) != 1 || payload.Brief.Events[0].Type != "spend_anomaly" {
		t.Fatalf("unexpected brief events: %+v", payload.Brief)
	}
	if len(payload.Quota) != 1 || payload.Quota[0].Provider != "claude" || len(payload.Quota[0].Windows) != 2 {
		t.Fatalf("unexpected quota strip: %+v", payload.Quota)
	}

	// Verify 3-retry exhaustion sets partial=true and ledger-generation-skew warning.
	tlSkew := &todayTestLedger{
		fakeLedger: &fakeLedger{},
		byGroup: map[string]wire.Series{
			"workspace,channel": makeTodaySeries("workspace,channel", projGroups...),
			"model,channel":     makeTodaySeries("model,channel", modelGroups...),
		},
		generations: []int64{1, 2, 2, 3, 3, 4},
	}
	hSkew := Handler(NewHub(activity.Empty(ledgerNow())), Config{Hosts: hosts, Origins: origins, Ledger: tlSkew})
	wSkew := get(hSkew, "/api/v1/today")
	if wSkew.Code != 200 {
		t.Fatalf("skew status %d", wSkew.Code)
	}
	var skewPayload TodayPayload
	skewEnv := decodeV1Envelope(t, wSkew.Body.Bytes(), &skewPayload)
	if tlSkew.reads != 6 || skewPayload.Summary.GenerationSettled || !skewEnv.Partial || len(skewEnv.Warnings) == 0 {
		t.Fatalf("expected 3-retry skew partial disclosure: reads=%d env=%+v summary=%+v", tlSkew.reads, skewEnv, skewPayload.Summary)
	}

	// Verify 503 when Ledger is nil.
	hNil := Handler(NewHub(activity.Empty(ledgerNow())), Config{Hosts: hosts, Origins: origins})
	if wNil := get(hNil, "/api/v1/today"); wNil.Code != 503 || errorCode(t, wNil) != "ledger-unavailable" {
		t.Fatalf("expected 503 ledger-unavailable, got %d %s", wNil.Code, wNil.Body.String())
	}

	// Verify 504 query-timeout on Today.
	tlSlow := &todayTestLedger{
		fakeLedger: &fakeLedger{},
		byGroup:    tl.byGroup,
		sleep:      100 * time.Millisecond,
	}
	hSlow := Handler(NewHub(activity.Empty(ledgerNow())), Config{
		Hosts:        hosts,
		Origins:      origins,
		Ledger:       tlSlow,
		QueryTimeout: 10 * time.Millisecond,
	})
	if wSlow := get(hSlow, "/api/v1/today"); wSlow.Code != 504 || errorCode(t, wSlow) != "query-timeout" {
		t.Fatalf("expected 504 query-timeout, got %d %s", wSlow.Code, wSlow.Body.String())
	}
}

func readTypedSSEFrame(t *testing.T, r *bufio.Reader) (string, string, string) {
	t.Helper()
	var id, event string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimSpace(strings.TrimPrefix(line, "id: "))
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
		case strings.HasPrefix(line, "data: "):
			return id, event, strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		}
	}
}

func TestV1TypedSSEEventsAndGuards(t *testing.T) {
	ts, hub := startHTTP(t)
	r, err := http.NewRequest("GET", ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "localhost:8310"
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("unexpected SSE status/type: %d %v", resp.StatusCode, resp.Header)
	}

	reader := bufio.NewReader(resp.Body)
	_, ev0, _ := readTypedSSEFrame(t, reader)
	if ev0 != EventActivitySnapshot {
		t.Fatalf("expected initial %s, got %q", EventActivitySnapshot, ev0)
	}

	hub.PublishEvent(EventLedgerGeneration, map[string]any{"generation": 42})
	_, ev1, data1 := readTypedSSEFrame(t, reader)
	if ev1 != EventLedgerGeneration || !strings.Contains(data1, `"generation":42`) {
		t.Fatalf("unexpected ledger_generation frame: %q %s", ev1, data1)
	}

	hub.PublishEvent(EventQuotaUpdated, map[string]any{"provider": "claude"})
	_, ev2, data2 := readTypedSSEFrame(t, reader)
	if ev2 != EventQuotaUpdated || !strings.Contains(data2, `"provider":"claude"`) {
		t.Fatalf("unexpected quota_updated frame: %q %s", ev2, data2)
	}

	hub.PublishEvent(EventExploreUpdated, map[string]any{"scope": "all"})
	_, ev3, data3 := readTypedSSEFrame(t, reader)
	if ev3 != EventExploreUpdated || !strings.Contains(data3, `"scope":"all"`) {
		t.Fatalf("unexpected explore_updated frame: %q %s", ev3, data3)
	}

	// Verify write deadline is set & cleared on /api/v1/events.
	hosts, origins := LocalAuthorities("8310", nil)
	h := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, PingInterval: 10 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("GET", "http://localhost:8310/api/v1/events", nil).WithContext(ctx)
	dr := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(dr, req)
	if len(dr.deadlines) != 4 {
		t.Fatalf("expected bounded write deadline + reset on /api/v1/events, got %d", len(dr.deadlines))
	}

	// Verify offline mode rejects both /api/v1/events and legacy /api/events with 503.
	hOff := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, Offline: true})
	if wOff := get(hOff, "/api/v1/events"); wOff.Code != 503 || errorCode(t, wOff) != "stream-unavailable" {
		t.Fatalf("expected 503 stream-unavailable in offline mode for /api/v1/events, got %d %s", wOff.Code, wOff.Body.String())
	}
	if wOffLegacy := get(hOff, "/api/events"); wOffLegacy.Code != 503 || errorCode(t, wOffLegacy) != "stream-unavailable" {
		t.Fatalf("expected 503 stream-unavailable in offline mode for /api/events, got %d %s", wOffLegacy.Code, wOffLegacy.Body.String())
	}
}

func TestLegacySSEIgnoresNonSnapshotTypedEvents(t *testing.T) {
	ts, hub := startHTTP(t)
	r, err := http.NewRequest("GET", ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "localhost:8310"
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	_, ev0, _ := readTypedSSEFrame(t, reader)
	if ev0 != "snapshot" {
		t.Fatalf("expected initial legacy event: snapshot, got %q", ev0)
	}

	// Publish non-snapshot typed events followed by a real snapshot.
	// Legacy /api/events must ignore the non-snapshot events and not drop the snapshot.
	hub.PublishEvent(EventLedgerGeneration, map[string]any{"generation": 99})
	hub.PublishEvent(EventQuotaUpdated, map[string]any{"provider": "claude"})
	hub.PublishEvent(EventExploreUpdated, map[string]any{"scope": "all"})

	nextSnap := activity.Empty(time.Date(2026, 12, 7, 12, 34, 56, 0, time.UTC))
	hub.Publish(nextSnap)

	_, ev1, data1 := readTypedSSEFrame(t, reader)
	if ev1 != "snapshot" {
		t.Fatalf("expected legacy event: snapshot, got %q (data=%s)", ev1, data1)
	}
	var got activity.Snapshot
	if err := json.Unmarshal([]byte(data1), &got); err != nil {
		t.Fatalf("legacy /api/events emitted invalid activity.Snapshot: %v\n%s", err, data1)
	}
	if !got.GeneratedAt.Equal(nextSnap.GeneratedAt) {
		t.Fatalf("expected snapshot at %v, got %v", nextSnap.GeneratedAt, got.GeneratedAt)
	}

	// Verify hub-level channel buffering: a queued snapshot on a legacy subscriber
	// is not evicted by non-snapshot typed events.
	ch, _, ok := hub.subscribeMode(false)
	if !ok {
		t.Fatal("subscribe(false) failed")
	}
	defer hub.unsubscribe(ch)
	hub.Publish(nextSnap)
	hub.PublishEvent(EventLedgerGeneration, map[string]any{"generation": 100})
	select {
	case f := <-ch:
		if f.Event != EventActivitySnapshot {
			t.Fatalf("expected buffered snapshot to remain intact, got event %q", f.Event)
		}
	default:
		t.Fatal("expected buffered snapshot in legacy subscriber channel")
	}
}

func TestV1RoutesSecurityEnvelopeAndTimeout(t *testing.T) {
	hosts, origins := LocalAuthorities("8310", nil)
	analytics := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("slow") == "1" {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"route":"` + r.URL.Path + `"}}`))
	})
	h := Handler(NewHub(activity.Empty(time.Now())), Config{
		Hosts:            hosts,
		Origins:          origins,
		AnalyticsHandler: analytics,
		QueryTimeout:     25 * time.Millisecond,
	})

	// Envelope-wrapped core /api/v1/* endpoints.
	for _, path := range []string{"/api/v1/activity/snapshot", "/api/v1/quota", "/api/v1/quota/history", "/api/v1/health"} {
		w := get(h, path)
		if w.Code != 200 {
			t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'self'") {
			t.Fatalf("GET %s missing security headers: %v", path, w.Header())
		}
		decodeV1Envelope(t, w.Body.Bytes(), nil)
	}

	// All migrated analytics/drill /api/v1/* routes behind GET-only, Host/Origin, CSP.
	analyticsRoutes := []string{
		"/api/v1/projects/summary",
		"/api/v1/models",
		"/api/v1/cache",
		"/api/v1/coordination/rollups",
		"/api/v1/coordination/runs",
		"/api/v1/coordination/runs/run-1/lanes",
		"/api/v1/sessions",
		"/api/v1/sessions/0123456789abcdef01234567",
		"/api/v1/costs/price",
		"/api/v1/tags",
		"/api/v1/explore/breakdown",
		"/api/v1/performance/speed",
		"/api/v1/system/doctor",
	}
	for _, path := range analyticsRoutes {
		if w := get(h, path); w.Code != 200 || !strings.Contains(w.Body.String(), path) {
			t.Fatalf("GET %s failed: %d %s", path, w.Code, w.Body.String())
		}
		if w := request(h, "POST", "http://localhost:8310"+path, "localhost:8310", ""); w.Code != 405 {
			t.Fatalf("POST %s expected 405, got %d", path, w.Code)
		}
		if w := request(h, "GET", "http://localhost:8310"+path, "evil.test:8310", ""); w.Code != 403 {
			t.Fatalf("evil host %s expected 403, got %d", path, w.Code)
		}
		if w := request(h, "GET", "http://localhost:8310"+path, "localhost:8310", "http://evil.test"); w.Code != 403 {
			t.Fatalf("evil origin %s expected 403, got %d", path, w.Code)
		}
	}

	// 504 query-timeout on slow analytics query.
	if w := get(h, "/api/v1/projects/summary?slow=1"); w.Code != 504 || errorCode(t, w) != "query-timeout" {
		t.Fatalf("expected 504 query-timeout, got %d %s", w.Code, w.Body.String())
	}

	// 404 on unknown /api/v1/ route.
	if w := get(h, "/api/v1/does-not-exist"); w.Code != 404 || errorCode(t, w) != "not-found" {
		t.Fatalf("expected 404 not-found, got %d %s", w.Code, w.Body.String())
	}

	// Legacy /api/* and /api/ledger/* aliases remain functional.
	if w := get(h, "/api/snapshot"); w.Code != 200 {
		t.Fatalf("legacy /api/snapshot failed: %d", w.Code)
	}
	if w := get(h, "/api/health"); w.Code != 200 {
		t.Fatalf("legacy /api/health failed: %d", w.Code)
	}
	if w := get(h, "/api/ledger/capabilities"); w.Code != 200 {
		t.Fatalf("legacy /api/ledger/capabilities failed: %d", w.Code)
	}
}

func TestV1AnalyticsRecoversPanicAndDoesNotDuplicateHeaders(t *testing.T) {
	hosts, origins := LocalAuthorities("8310", nil)

	// 1. Panic inside AnalyticsHandler is recovered and re-panics on the caller goroutine.
	hPanic := Handler(NewHub(activity.Empty(time.Now())), Config{
		Hosts:   hosts,
		Origins: origins,
		AnalyticsHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			panic("boom-analytics")
		}),
	})
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = get(hPanic, "/api/v1/projects/summary")
	}()
	if recovered != "boom-analytics" {
		t.Fatalf("expected re-panic %q on caller goroutine, got %v", "boom-analytics", recovered)
	}

	// 2. Headers set by AnalyticsHandler are not duplicated when outer handler already set them.
	hHeaders := Handler(NewHub(activity.Empty(time.Now())), Config{
		Hosts:   hosts,
		Origins: origins,
		AnalyticsHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	})
	w := get(hHeaders, "/api/v1/projects/summary")
	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if vals := w.Header().Values("Cache-Control"); len(vals) != 1 || vals[0] != "no-store" {
		t.Fatalf("expected single Cache-Control=no-store, got %v", vals)
	}
	if vals := w.Header().Values("Content-Type"); len(vals) != 1 || vals[0] != "application/json" {
		t.Fatalf("expected single Content-Type=application/json, got %v", vals)
	}
}

type captureQueryLedger struct {
	*todayTestLedger
	queries []wire.SeriesQuery
}

func (c *captureQueryLedger) Series(ctx context.Context, q wire.SeriesQuery) (wire.Series, error) {
	c.queries = append(c.queries, q)
	return c.todayTestLedger.Series(ctx, q)
}

func TestV1TodayScopeRangeFiltersAndAgentLink(t *testing.T) {
	origNow := ledgerNow
	ledgerNow = func() time.Time { return time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC) }
	defer func() { ledgerNow = origNow }()

	tl := &captureQueryLedger{
		todayTestLedger: &todayTestLedger{
			fakeLedger: &fakeLedger{},
			byGroup: map[string]wire.Series{
				"workspace,channel": makeTodaySeries("workspace,channel"),
				"model,channel":     makeTodaySeries("model,channel"),
			},
			generations: []int64{1, 1},
		},
	}

	var seenScope uistate.Scope
	hosts, origins := LocalAuthorities("8310", nil)
	h := Handler(NewHub(activity.Empty(ledgerNow())), Config{
		Hosts:   hosts,
		Origins: origins,
		Ledger:  tl,
		TodayBrief: func(ctx context.Context, scope uistate.Scope) (*TodayBriefData, error) {
			seenScope = scope
			return &TodayBriefData{Events: []derive.BriefEvent{}, EventsOmitted: []derive.BriefOmission{}}, nil
		},
	})

	// 1. Absent range defaults to "today" (not "24h"), and single model/harness + as_of are applied.
	w := get(h, "/api/v1/today?model=claude-sonnet-4&harness=pi&as_of=2026-12-07T09:00:00Z&profile=my%20profile")
	if w.Code != 200 {
		t.Fatalf("today status %d: %s", w.Code, w.Body.String())
	}
	if seenScope.Range != uistate.RangeToday {
		t.Fatalf("expected TodayBrief scope.Range=%q, got %q", uistate.RangeToday, seenScope.Range)
	}
	var payload TodayPayload
	env := decodeV1Envelope(t, w.Body.Bytes(), &payload)
	if env.Scope.Range != uistate.RangeToday {
		t.Fatalf("expected envelope scope.range=%q, got %q", uistate.RangeToday, env.Scope.Range)
	}
	if len(tl.queries) != 2 || tl.queries[0].Model != "claude-sonnet-4" || tl.queries[0].Harness != "pi" {
		t.Fatalf("expected model/harness filters in SeriesQuery, got %+v", tl.queries)
	}
	if env.AgentLink == nil || env.AgentLink.CLI != "tokenbadger spend today --profile 'my profile' --json" {
		t.Fatalf("expected shell-quoted AgentLink.CLI, got %+v", env.AgentLink)
	}

	// 2. Unsupported dimensions are cleared from echoed scope, TodayBrief scope, and disclosed via warning.
	wUnsup := get(h, "/api/v1/today?project=alpha&provider=aws&tag=prod&range=7d")
	if wUnsup.Code != 200 {
		t.Fatalf("today unsupported status %d: %s", wUnsup.Code, wUnsup.Body.String())
	}
	if seenScope.Range != uistate.RangeToday || len(seenScope.Projects) != 0 || len(seenScope.Providers) != 0 || len(seenScope.Tags) != 0 {
		t.Fatalf("expected TodayBrief to receive appliedScope without unsupported dimensions, got %+v", seenScope)
	}
	envUnsup := decodeV1Envelope(t, wUnsup.Body.Bytes(), &payload)
	if len(envUnsup.Scope.Projects) != 0 || len(envUnsup.Scope.Providers) != 0 || len(envUnsup.Scope.Tags) != 0 || envUnsup.Scope.Range != uistate.RangeToday {
		t.Fatalf("expected unsupported scope fields cleared from echoed scope, got %+v", envUnsup.Scope)
	}
	foundWarn := false
	for _, warn := range envUnsup.Warnings {
		if warn.Code == "scope-partially-applied" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected scope-partially-applied warning, got %+v", envUnsup.Warnings)
	}
}

func TestV1TypedSSECoalescesByEventTypeAndCompactsJSON(t *testing.T) {
	ts, hub := startHTTP(t)

	// 1. Hub-level: publishing distinct typed events followed by a snapshot does not evict earlier event types.
	tc, _, ok := hub.subscribeTyped()
	if !ok {
		t.Fatal("subscribeTyped failed")
	}
	defer hub.unsubscribeTyped(tc)

	hub.PublishEvent(EventLedgerGeneration, []byte("{\n  \"generation\": 1\n}"))
	hub.PublishEvent(EventLedgerGeneration, []byte("{\n  \"generation\": 2\n}"))
	hub.PublishEvent(EventQuotaUpdated, map[string]any{"provider": "claude"})
	hub.PublishEvent(EventExploreUpdated, map[string]any{"scope": "all"})
	hub.Publish(activity.Empty(time.Now()))

	var gotEvents []string
	var genData string
	for {
		f, has := tc.pop()
		if !has {
			break
		}
		gotEvents = append(gotEvents, f.Event)
		if f.Event == EventLedgerGeneration {
			genData = string(f.JSON)
		}
	}
	if len(gotEvents) != 4 {
		t.Fatalf("expected 4 distinct event types preserved, got %v", gotEvents)
	}
	if genData != `{"generation":2}` {
		t.Fatalf("expected compacted latest ledger_generation JSON, got %q", genData)
	}

	// 2. End-to-end SSE stream with multi-line raw JSON stays single-line per frame.
	r, err := http.NewRequest("GET", ts.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Host = "localhost:8310"
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	reader := bufio.NewReader(resp.Body)
	_, _, _ = readTypedSSEFrame(t, reader)

	hub.PublishEvent(EventLedgerGeneration, json.RawMessage("{\n  \"generation\": 77\n}"))
	_, ev, data := readTypedSSEFrame(t, reader)
	if ev != EventLedgerGeneration || data != `{"generation":77}` {
		t.Fatalf("expected compacted SSE frame, got event=%q data=%q", ev, data)
	}
}

func TestV1TodayPlanOnlyProjectAndPlanUnpricedPartial(t *testing.T) {
	origNow := ledgerNow
	ledgerNow = func() time.Time { return time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC) }
	defer func() { ledgerNow = origNow }()

	projSeries := makeTodaySeries("workspace,channel", wire.SeriesGroup{
		Keys: []string{"plan-only-repo", "subscription"},
		Columns: &wire.SeriesColumns{
			SubscriptionResponses:    []int64{3, 0, 0, 0},
			SubscriptionPlanListUSD:  []string{"1.50", "0", "0", "0"},
			SubscriptionPlanUnpriced: []int64{2, 0, 0, 0},
		},
	})
	modelSeries := makeTodaySeries("model,channel", wire.SeriesGroup{
		Keys: []string{"claude-sonnet", "subscription"},
		Columns: &wire.SeriesColumns{
			SubscriptionResponses:    []int64{3, 0, 0, 0},
			SubscriptionPlanListUSD:  []string{"1.50", "0", "0", "0"},
			SubscriptionPlanUnpriced: []int64{2, 0, 0, 0},
		},
	})
	projSeries.Generation = 5
	modelSeries.Generation = 5
	tl := &todayTestLedger{
		fakeLedger: &fakeLedger{},
		byGroup: map[string]wire.Series{
			"workspace,channel": projSeries,
			"model,channel":     modelSeries,
		},
	}
	hub := NewHub(activity.Empty(time.Now()))
	h := Handler(hub, Config{
		Hosts:  []string{"localhost:8310"},
		Ledger: tl,
		Mode:   "live",
	})

	req := httptest.NewRequest("GET", "/api/v1/today", nil)
	req.Host = "localhost:8310"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/today = %d: %s", rec.Code, rec.Body.String())
	}
	var env v1Envelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if !env.Partial {
		t.Fatalf("expected partial=true when PlanUnpricedResponses > 0")
	}
	var payload TodayPayload
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Projects.Rows) != 1 || payload.Projects.Rows[0].Project != "plan-only-repo" {
		t.Fatalf("expected plan-only-repo in Projects.Rows, got %+v", payload.Projects.Rows)
	}
	if payload.Summary.Responses != 3 || payload.Summary.PlanUnpricedResponses != 2 || payload.Summary.PlanListUSD != 1.5 {
		t.Fatalf("unexpected Summary: %+v", payload.Summary)
	}
}

func TestV1CapabilitiesProfilesErrorAndInvalidRawPayloads(t *testing.T) {
	hub := NewHub(activity.Snapshot{})
	hub.mu.Lock()
	hub.current = Frame{JSON: []byte("{invalid-json")}
	hub.mu.Unlock()

	h := Handler(hub, Config{
		Hosts: []string{"localhost:8310"},
		Mode:  "live",
		Profiles: func() ([]config.ProfileInfo, error) {
			return nil, errors.New("profiles dir unreadable")
		},
		QuotaSnapshot: func() []byte { return []byte{} },
		QuotaHistory:  func() []byte { return []byte("not-json") },
	})

	for _, path := range []string{"/api/v1/capabilities", "/api/v1/activity/snapshot", "/api/v1/quota", "/api/v1/quota/history"} {
		req := httptest.NewRequest("GET", path, nil)
		req.Host = "localhost:8310"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, rec.Code, rec.Body.String())
		}
		if path == "/api/v1/capabilities" {
			var env v1Envelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if !env.Partial || len(env.Warnings) == 0 || env.Warnings[0].Code != "profiles-unavailable" {
				t.Fatalf("expected partial=true and profiles-unavailable warning, got partial=%v warnings=%+v", env.Partial, env.Warnings)
			}
		}
	}
}
