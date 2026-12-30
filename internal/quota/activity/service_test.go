package activity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixture(t *testing.T) (string, string, string) {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, ".claude")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"test-access-token","refreshToken":"never-persist-this"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return home, dir, filepath.Join(home, "workspace-state")
}

func TestServiceCachesSyntheticObservationAndUnsupportedCoverage(t *testing.T) {
	home, config, state := fixture(t)
	lock := filepath.Join(t.TempDir(), "lock")
	var calls atomic.Int32
	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Hour}, func(ctx context.Context, token string, now time.Time, timeout time.Duration) (providerResponse, error) {
		calls.Add(1)
		if token != "test-access-token" {
			t.Fatalf("wrong access token %q", token)
		}
		usage := &ExtraUsage{Enabled: boolPtr(true), Currency: stringPtr("USD"), UsedCredits: floatPtr(37.5)}
		return providerResponse{status: 200, result: providerResult{windows: []Window{{ID: "five_hour", Label: "5-hour", UtilizationPercent: floatPtr(80)}}, extra: usage}}, nil
	}, lock, "")
	defer s.Close()
	waitSnapshot(t, s, func(v Snapshot) bool { return v.Status == "ready" && len(v.Accounts) >= 5 })
	if calls.Load() != 1 {
		t.Fatalf("provider calls=%d", calls.Load())
	}
	var snap Snapshot
	if err := json.Unmarshal(s.JSON(), &snap); err != nil {
		t.Fatal(err)
	}
	var claude *Account
	unsupported := map[string]bool{}
	for i := range snap.Accounts {
		a := &snap.Accounts[i]
		if a.Provider == "claude" && a.Latest != nil && a.Latest.Status == "ok" {
			claude = a
		}
		if a.Coverage == "unsupported" {
			unsupported[a.Provider] = true
		}
	}
	if claude == nil || claude.Identity != "unverified" || claude.Latest.ExtraUsage == nil || claude.Latest.ExtraUsage.UsedCredits == nil || *claude.Latest.ExtraUsage.UsedCredits != 37.5 {
		t.Fatalf("Claude observation lost: %#v", claude)
	}
	for _, p := range []string{"openai", "bedrock", "gemini", "other"} {
		if !unsupported[p] {
			t.Errorf("missing unsupported provider %s", p)
		}
	}
	data := string(s.JSON()) + string(s.HistoryJSON())
	for _, secret := range []string{"test-access-token", "never-persist-this", home} {
		if strings.Contains(data, secret) {
			t.Fatalf("secret/path leaked through API: %q", secret)
		}
	}
	if len(s.HistoryJSON()) > maxHistoryBytes {
		t.Fatalf("history response exceeded bound")
	}
	files, err := filepath.Glob(filepath.Join(state, "observations-*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("journal files %v, %v", files, err)
	}
	journalBytes, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(journalBytes), "test-access-token") || strings.Contains(string(journalBytes), "never-persist-this") {
		t.Fatal("credential material persisted")
	}
}

func TestServiceDeduplicatesEqualTokensAcrossSources(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	workspace := filepath.Join(home, "project")
	for _, dir := range []string{config, filepath.Join(workspace, ".claude")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"shared-access-token"}}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls atomic.Int32
	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, WorkspaceRoots: []string{workspace}, StateDir: filepath.Join(t.TempDir(), "state"), Interval: time.Hour}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		calls.Add(1)
		return providerResponse{status: 200, result: providerResult{windows: []Window{}}}, nil
	}, filepath.Join(t.TempDir(), "lock"), "")
	defer s.Close()
	waitSnapshot(t, s, func(v Snapshot) bool {
		n := 0
		for _, a := range v.Accounts {
			if a.Provider == "claude" && a.Latest != nil {
				n++
			}
		}
		return v.Status == "ready" && n >= 2
	})
	if calls.Load() != 1 {
		t.Fatalf("same token sampled %d times", calls.Load())
	}
	var got Snapshot
	if err := json.Unmarshal(s.JSON(), &got); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, a := range got.Accounts {
		if a.Provider == "claude" && a.Latest != nil && a.Latest.Status == "ok" {
			keys[a.AccountKey] = true
		}
	}
	if len(keys) != 2 {
		t.Fatalf("dedup lost source identities: %#v", keys)
	}
}

func TestServiceRetryAfterProducesFailedObservationAndDeadline(t *testing.T) {
	home, config, state := fixture(t)
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	retry := floatPtr(7200)
	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Minute, Now: func() time.Time { return now }}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		return providerResponse{status: 429, retryAfter: retry}, nil
	}, filepath.Join(t.TempDir(), "lock"), "")
	defer s.Close()
	waitSnapshot(t, s, func(v Snapshot) bool { return v.Status == "ready" && len(v.Accounts) > 0 })
	var got Snapshot
	if err := json.Unmarshal(s.JSON(), &got); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range got.Accounts {
		if a.Provider == "claude" && a.Latest != nil && a.Latest.Status == "http_error" {
			o := a.Latest
			found = true
			if len(o.Windows) != 0 || o.HTTPStatus == nil || *o.HTTPStatus != 429 || o.RetryAfterSeconds == nil || *o.RetryAfterSeconds != 7200 || o.NextAttemptAt.Sub(now) != 2*time.Hour {
				t.Fatalf("429 observation: %+v", o)
			}
		}
	}
	if !found {
		t.Fatalf("429 observation missing: %+v", got.Accounts)
	}
}

func TestStorageFailureStopsBeforeProviderSampling(t *testing.T) {
	home, config, _ := fixture(t)
	root := t.TempDir()
	target := filepath.Join(root, "real-state")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(root, "linked-state")
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: linked}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		calls.Add(1)
		return providerResponse{}, nil
	}, filepath.Join(t.TempDir(), "lock"), "")
	if err := s.Close(); err == nil {
		t.Fatal("storage failure was not returned")
	}
	if calls.Load() != 0 {
		t.Fatal("sampled without safe storage")
	}
	var got Snapshot
	if err := json.Unmarshal(s.JSON(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "unavailable" || len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != "storage-unavailable" {
		t.Fatalf("unsafe storage state: %+v", got)
	}
}

func TestServiceCancellationStopsInflightSampler(t *testing.T) {
	home, config, state := fixture(t)
	started := make(chan struct{})
	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Hour, Timeout: time.Hour}, func(ctx context.Context, _ string, _ time.Time, _ time.Duration) (providerResponse, error) {
		close(started)
		<-ctx.Done()
		return providerResponse{}, ctx.Err()
	}, filepath.Join(t.TempDir(), "lock"), "")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("sampler not started")
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("close did not cancel in-flight request")
	}
}

func TestPollerLockDisablesSecondService(t *testing.T) {
	home, config, state := fixture(t)
	lock := filepath.Join(t.TempDir(), "fixed-lock")
	started := make(chan struct{})
	s1 := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Hour}, func(ctx context.Context, _ string, _ time.Time, _ time.Duration) (providerResponse, error) {
		close(started)
		<-ctx.Done()
		return providerResponse{}, ctx.Err()
	}, lock, "")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first service did not start")
	}
	s2 := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: filepath.Join(t.TempDir(), "other-state"), Interval: time.Hour}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		t.Fatal("second process sampled while lock held")
		return providerResponse{}, nil
	}, lock, "")
	waitSnapshot(t, s2, func(v Snapshot) bool { return v.Status == "disabled" })
	var got Snapshot
	if err := json.Unmarshal(s2.JSON(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Diagnostics) != 1 || got.Diagnostics[0].Code != "poller-owned" {
		t.Fatalf("lock diagnostic: %+v", got.Diagnostics)
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s1.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestJournalReplayBoundDoesNotDeleteOlderEvidence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	old := time.Now().UTC().AddDate(0, 0, -8)
	filename := filepath.Join(dir, "observations-"+old.Format("2006-01-02")+".jsonl")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	o := Observation{SchemaVersion: SchemaVersion, ID: "old-run-1", RunID: "old-run", Provider: "claude", AccountKey: "claude-test", AccountLabel: "Claude credential source 1", Identity: "unverified", StartedAt: old, ObservedAt: old, NextAttemptAt: old, Status: "ok", Windows: []Window{}, Edges: []Edge{}}
	line, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, append(line, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	j, history, err := openJournal(dir, filepath.Join(t.TempDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	if len(history) != 0 || !j.truncated {
		t.Fatalf("old UI history should be bounded, got %d truncated=%v", len(history), j.truncated)
	}
	if _, err := os.Stat(filename); err != nil {
		t.Fatalf("durable old journal deleted: %v", err)
	}
}

func TestSnapshotFreshnessDistinguishesStaleErrorsAndClockSkew(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	state := func(currentAt, latestAt time.Time, latestStatus string) *accountState {
		current := &Observation{Status: "ok", ObservedAt: currentAt, NextAttemptAt: currentAt.Add(time.Minute), Windows: []Window{}, Edges: []Edge{}}
		latest := &Observation{Status: latestStatus, ObservedAt: latestAt, NextAttemptAt: latestAt.Add(time.Minute), Windows: []Window{}, Edges: []Edge{}}
		return &accountState{source: credentialSource{key: "claude-test", label: "Claude credential source 1"}, current: current, latest: latest}
	}
	fresh := makeSnapshot(now, []*accountState{state(now.Add(-DefaultClaudePollInterval), now, "ok")}, nil)
	if fresh.Accounts[0].Freshness != "fresh" {
		t.Fatalf("poll-interval observation not fresh: %+v", fresh.Accounts[0])
	}
	stale := makeSnapshot(now, []*accountState{state(now.Add(-(DefaultClaudePollInterval + 61*time.Second)), now, "ok")}, nil)
	if stale.Accounts[0].Freshness != "stale" {
		t.Fatalf("old observation not stale: %+v", stale.Accounts[0])
	}
	skew := makeSnapshot(now, []*accountState{state(now.Add(6*time.Second), now, "ok")}, nil)
	if skew.Accounts[0].Freshness != "unknown" || len(skew.Diagnostics) != 1 || skew.Diagnostics[0].Code != "clock-skew" {
		t.Fatalf("future observation: %+v", skew)
	}
	failed := makeSnapshot(now, []*accountState{state(now, now, "http_error")}, nil)
	if failed.Accounts[0].Freshness != "unavailable" {
		t.Fatalf("failed latest not unavailable: %+v", failed.Accounts[0])
	}
}

func TestDemoDoesNotWriteOrSample(t *testing.T) {
	state := filepath.Join(t.TempDir(), "must-not-exist")
	var calls atomic.Int32
	s := start(context.Background(), Options{Demo: true, StateDir: state}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		calls.Add(1)
		return providerResponse{}, errors.New("unexpected")
	}, "", "")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("demo sampled")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("demo created state directory: %v", err)
	}
}

func waitSnapshot(t *testing.T, s *Service, predicate func(Snapshot) bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var got Snapshot
		if err := json.Unmarshal(s.JSON(), &got); err == nil && predicate(got) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("snapshot condition not reached: %s", s.JSON())
}

func TestServiceRestartHydratesStateFromJournalHistory(t *testing.T) {
	home, config, state := fixture(t)
	lock := filepath.Join(t.TempDir(), "lock")
	resetAt := time.Now().UTC().Add(4 * time.Hour).Truncate(time.Second)
	t1 := time.Now().UTC().Add(-2 * time.Minute)
	t2 := t1.Add(30 * time.Second)
	t3 := t2.Add(30 * time.Second)
	t4 := t3.Add(30 * time.Second)
	shape := map[string]string{"mystery": "string"}

	runOnce := func(now time.Time, fn sampler) History {
		s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Hour, Now: func() time.Time { return now }}, fn, lock, "")
		waitSnapshot(t, s, func(v Snapshot) bool { return v.Status == "ready" })
		var h History
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if json.Unmarshal(s.HistoryJSON(), &h) == nil {
				for _, o := range h.Observations {
					if o.ObservedAt.Equal(now) {
						_ = s.Close()
						return h
					}
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = s.Close()
		t.Fatalf("observation at %v not recorded: %s", now, s.HistoryJSON())
		return History{}
	}

	sources, _ := discover(Options{HomeDir: home, ClaudeConfigDir: config})
	accountKey := sources[0].key
	filterAccount := func(obs []Observation) []Observation {
		var out []Observation
		for _, o := range obs {
			if o.AccountKey == accountKey {
				out = append(out, o)
			}
		}
		return out
	}

	h1 := runOnce(t1, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		return providerResponse{status: 200, result: providerResult{
			windows:      []Window{{ID: "five_hour", Label: "5-hour", UtilizationPercent: floatPtr(20), ResetsAt: &resetAt}},
			ignoredShape: shape,
		}}, nil
	})
	acc1 := filterAccount(h1.Observations)
	if len(acc1) != 1 || acc1[0].IgnoredShape["mystery"] != "string" {
		t.Fatalf("unexpected h1: %+v", acc1)
	}

	h2 := runOnce(t2, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		return providerResponse{status: 200, result: providerResult{
			windows:      []Window{{ID: "five_hour", Label: "5-hour", UtilizationPercent: floatPtr(35), ResetsAt: &resetAt}},
			ignoredShape: shape,
		}}, nil
	})
	acc2 := filterAccount(h2.Observations)
	if len(acc2) != 2 {
		t.Fatalf("expected 2 observations in h2, got %d", len(acc2))
	}
	obs2 := acc2[1]
	if obs2.PreviousSuccessAt == nil || !obs2.PreviousSuccessAt.Equal(t1) {
		t.Fatalf("obs2 PreviousSuccessAt=%v, want %v", obs2.PreviousSuccessAt, t1)
	}
	if len(obs2.IgnoredShape) != 0 {
		t.Fatalf("obs2 re-emitted unchanged IgnoredShape: %+v", obs2.IgnoredShape)
	}
	if len(obs2.Edges) != 1 || obs2.Edges[0].Kind != "usage_changed" || obs2.Edges[0].UtilizationDelta == nil || *obs2.Edges[0].UtilizationDelta != 15 {
		t.Fatalf("obs2 edges=%+v, want usage_changed (+15)", obs2.Edges)
	}

	h3 := runOnce(t3, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		return providerResponse{status: 500}, nil
	})
	acc3 := filterAccount(h3.Observations)
	if len(acc3) != 3 || len(acc3[2].Edges) != 1 || acc3[2].Edges[0].Kind != "gap_started" {
		t.Fatalf("obs3 edges=%+v, want gap_started", acc3)
	}

	h4 := runOnce(t4, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		return providerResponse{status: 200, result: providerResult{
			windows:      []Window{{ID: "five_hour", Label: "5-hour", UtilizationPercent: floatPtr(40), ResetsAt: &resetAt}},
			ignoredShape: shape,
		}}, nil
	})
	acc4 := filterAccount(h4.Observations)
	if len(acc4) != 4 {
		t.Fatalf("expected 4 observations in h4, got %d", len(acc4))
	}
	obs4 := acc4[3]
	if obs4.PreviousSuccessAt == nil || !obs4.PreviousSuccessAt.Equal(t2) {
		t.Fatalf("obs4 PreviousSuccessAt=%v, want %v", obs4.PreviousSuccessAt, t2)
	}
	hasGapRecovered := false
	hasUsageChanged := false
	for _, e := range obs4.Edges {
		if e.Kind == "baseline" {
			t.Fatalf("obs4 emitted spurious baseline: %+v", obs4.Edges)
		}
		if e.Kind == "gap_recovered" {
			hasGapRecovered = true
		}
		if e.Kind == "usage_changed" {
			hasUsageChanged = true
		}
	}
	if !hasGapRecovered || !hasUsageChanged {
		t.Fatalf("obs4 edges=%+v, want gap_recovered and usage_changed", obs4.Edges)
	}
}

func TestServiceClaudeEndToEndIgnoredKeysAndShape(t *testing.T) {
	home, config, state := fixture(t)
	lock := filepath.Join(t.TempDir(), "lock")
	coordDir := t.TempDir()
	brokerCache := filepath.Join(t.TempDir(), "usage-cache.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":25},"fable_extra":{"utilization":10},"unknown_scalar":"hi","unknown_obj":{"nested":123}}`))
	}))
	defer srv.Close()

	s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: state, Interval: time.Hour}, func(ctx context.Context, token string, now time.Time, timeout time.Duration) (providerResponse, error) {
		resp, err := FetchClaudeUsageCoordinated(ctx, srv.URL, token, now, srv.Client(), ClaudeCoordOptions{
			CacheDir:    coordDir,
			BrokerCache: brokerCache,
		})
		if err != nil {
			return providerResponse{}, err
		}
		return providerResponseFromClaude(resp), nil
	}, lock, "")
	defer s.Close()

	waitSnapshot(t, s, func(v Snapshot) bool { return v.Status == "ready" && len(v.Accounts) > 0 })

	var snap Snapshot
	if err := json.Unmarshal(s.JSON(), &snap); err != nil {
		t.Fatal(err)
	}
	var claude *Account
	for i := range snap.Accounts {
		a := &snap.Accounts[i]
		if a.Provider == "claude" && a.Latest != nil && a.Latest.Status == "ok" {
			claude = a
			break
		}
	}
	if claude == nil {
		t.Fatalf("claude ok account missing from snapshot: %+v", snap.Accounts)
	}
	if len(claude.Latest.IgnoredKeys) != 2 || claude.Latest.IgnoredKeys[0] != "unknown_obj" || claude.Latest.IgnoredKeys[1] != "unknown_scalar" {
		t.Fatalf("IgnoredKeys = %v, want [unknown_obj unknown_scalar]", claude.Latest.IgnoredKeys)
	}
	if claude.Latest.IgnoredShape["unknown_scalar"] != "string" || claude.Latest.IgnoredShape["unknown_obj"] != "object" {
		t.Fatalf("IgnoredShape = %v, want unknown_scalar=string and unknown_obj=object", claude.Latest.IgnoredShape)
	}
}
