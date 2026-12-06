package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/bedrock-spend/bridge"
	"github.com/mschulkind-oss/tokenbadger/internal/collector"
)

var testNow = time.Date(2026, 10, 9, 12, 30, 0, 0, time.UTC)

func number(n int64) *int64 { return &n }
func text(s string) *string { return &s }
func event(id, model string, tokens bridge.Tokens) bridge.Event {
	return bridge.Event{EventID: id, Agent: "pi", Model: text(model), Timestamp: text(testNow.Add(-time.Minute).Format(time.RFC3339)), SourcePath: "/registered/.yolo/home/pi/agent/sessions/test.jsonl", Tokens: tokens}
}
func roots() []collector.Root {
	return []collector.Root{{Path: "/registered/.yolo/agent-activity/v1", Workspace: "/registered", Name: "Registered", Kind: collector.WorkspaceRegistration}}
}
func bounds(t *testing.T) bridge.Report {
	t.Helper()
	engine, err := bridge.Open(context.Background(), ":memory:", bridge.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	report, err := engine.Report(context.Background(), query(testNow))
	if err != nil {
		t.Fatal(err)
	}
	return report
}
func TestAllProviderObservedTokensMissingZeroAndUnknownFullCost(t *testing.T) {
	events := []bridge.Event{event("bedrock", "bedrock-model", bridge.Tokens{Input: number(2), Output: number(3), CacheRead: number(0), CacheWrite: number(4), Writes: map[string]*int64{"5m": number(4)}}), event("openai", "openai-model", bridge.Tokens{Input: number(9), Output: nil, CacheRead: nil, CacheWrite: number(0)})}
	prices := map[string]bridge.Price{"bedrock": {Status: "priced", KnownCostUSD: "0.0123", CostUSD: text("0.0123"), Tokens: &events[0].Tokens}, "openai": {Status: "excluded", KnownCostUSD: "0", Reasons: []string{"non-bedrock-provider"}}}
	facts, diagnostics := prepare(events, prices, roots())
	report := bounds(t)
	report.CoverageWarnings = nil
	snapshot, err := project(context.Background(), testNow, report, facts, diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	window := snapshot.Windows.Today
	if window.Observed.Events != 2 || *window.Observed.Tokens.Input != 11 || *window.Observed.Tokens.Output != 3 || window.Observed.Missing.Output != 1 || *window.Observed.Tokens.CacheRead != 0 || window.Observed.Missing.CacheRead != 1 || window.Observed.Writes["5m"] != 4 {
		t.Fatal(window)
	}
	if window.Pricing.KnownCostUSD != "0.0123" || window.Pricing.CostUSD != nil || !window.Pricing.Partial || window.Pricing.ExcludedEvents != 1 || window.Pricing.Reasons["non-bedrock-provider"] != 1 {
		t.Fatal(window.Pricing)
	}
	for _, group := range window.ByModel {
		if group.Key == "openai-model" && (group.Observed.Tokens.Input == nil || *group.Observed.Tokens.Input != 9 || group.Pricing.CostUSD != nil || !group.Pricing.Partial) {
			t.Fatal("excluded provider hidden or called free", group)
		}
	}
	empty := snapshot.Windows.LastHour
	_ = empty
}
func TestProjectionPrivacyTrustedWorkspaceAndCounterOverflow(t *testing.T) {
	ev := event("SECRET-REQUEST-ID", "raw model prompt SECRET", bridge.Tokens{Input: number(maxSafeInteger), Output: nil})
	ev.SourcePath = "/outside/history.jsonl"
	ev.SourceWorkspace = text("/registered")
	ev.Project = text("/registered")
	ev.Cwd = text("/registered")
	ev.RawUsage = map[string]any{"prompt": "SECRET RAW"}
	facts, diagnostics := prepare([]bridge.Event{ev}, map[string]bridge.Price{ev.EventID: {Status: "unpriced", KnownCostUSD: "0", Reasons: []string{"SECRET REASON"}}}, roots())
	if len(facts) != 0 || diagnostics["history-outside-inventory"] != 1 {
		t.Fatal("reused DB outside registered inventory was included")
	}
	ev.SourcePath = "/registered/.yolo/home/pi/agent/sessions/test.jsonl"
	ev.SourceWorkspace = text("/attacker-workspace")
	ev.Cwd = text("/attacker-workspace")
	second := event("second", "safe-model", bridge.Tokens{Input: number(1), Output: number(0)})
	prices := map[string]bridge.Price{ev.EventID: {Status: "unpriced", KnownCostUSD: "0", Reasons: []string{"model-price-unknown", "SECRET REASON"}}, second.EventID: {Status: "excluded", KnownCostUSD: "0"}}
	facts, diagnostics = prepare([]bridge.Event{ev, second}, prices, roots())
	report := bounds(t)
	report.CoverageWarnings = nil
	snapshot, err := project(context.Background(), testNow, report, facts, diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Windows.Today.Observed.Tokens.Input != nil || snapshot.Windows.Today.Observed.Tokens.Output == nil || *snapshot.Windows.Today.Observed.Tokens.Output != 0 || snapshot.Windows.Today.Observed.Missing.Output != 1 {
		t.Fatal(snapshot.Windows.Today.Observed)
	}
	if len(snapshot.Windows.Today.ByWorkspace) != 1 || snapshot.Windows.Today.ByWorkspace[0].Key != "/registered" {
		t.Fatal("untrusted producer created workspace", snapshot.Windows.Today.ByWorkspace)
	}
	data, _ := json.Marshal(snapshot)
	if strings.Contains(string(data), "SECRET") || strings.Contains(string(data), "attacker-workspace") {
		t.Fatal("raw fields escaped projection", string(data))
	}
}
func TestEmptyWindowsUndatedAndFutureSelection(t *testing.T) {
	report := bounds(t)
	report.CoverageWarnings = []bridge.Diagnostic{{Code: "no-history-sources", Path: "SECRET"}}
	empty, err := project(context.Background(), testNow, report, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Status != "ready" || empty.Windows == nil || len(empty.Daily) != 7 || empty.Windows.AllTime.Start != "1970-01-01T00:00:00+00:00" {
		t.Fatal(empty)
	}
	for _, window := range []Window{empty.Windows.Today, empty.Windows.LastHour, empty.Windows.MonthToDate, empty.Windows.AllTime} {
		if window.Observed.Events != 0 || window.Observed.Tokens.Input != nil || window.Observed.Missing.Input != 0 || window.Pricing.KnownCostUSD != "0" || window.Pricing.CostUSD == nil || *window.Pricing.CostUSD != "0" || window.Pricing.Partial || window.ByModel == nil || window.ByAgent == nil || window.ByWorkspace == nil {
			t.Fatal(window)
		}
	}
	undated := event("undated", "safe", bridge.Tokens{Input: number(3)})
	undated.Timestamp = nil
	future := event("future", "safe", bridge.Tokens{Input: number(5)})
	future.Timestamp = text(testNow.AddDate(0, 0, 2).Format(time.RFC3339))
	facts, ds := prepare([]bridge.Event{undated, future}, map[string]bridge.Price{"undated": {Status: "excluded", KnownCostUSD: "0"}, "future": {Status: "excluded", KnownCostUSD: "0"}}, roots())
	snapshot, err := project(context.Background(), testNow, report, facts, ds)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.UndatedEvents != 1 || snapshot.Windows.AllTime.Observed.Events != 0 || snapshot.Windows.Today.Observed.Events != 0 {
		t.Fatal("undated/future entered dated totals", snapshot)
	}
}

func TestGroupsAreBoundedWithoutLosingTokensOrOriginalPriceIdentity(t *testing.T) {
	events := []bridge.Event{}
	prices := map[string]bridge.Price{}
	for i := 0; i < maxModelGroups+20; i++ {
		id := fmt.Sprintf("selected-%d", i)
		model := fmt.Sprintf("model-%d", i)
		ev := event(id, model, bridge.Tokens{Input: number(1), Output: number(0), CacheRead: number(0), CacheWrite: number(0)})
		events = append(events, ev)
		prices[id] = bridge.Price{Status: "excluded", KnownCostUSD: "0"}
	}
	facts, diagnostics := prepare(events, prices, roots())
	report := bounds(t)
	report.CoverageWarnings = nil
	out, err := project(context.Background(), testNow, report, facts, diagnostics)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Windows.Today.ByModel) > maxModelGroups || *out.Windows.Today.Observed.Tokens.Input != int64(len(events)) || out.Windows.Today.Pricing.ExcludedEvents != int64(len(events)) || out.Windows.Today.Pricing.CostUSD != nil {
		t.Fatal("group bound dropped observed usage or changed price identity", out.Windows.Today)
	}
	found := false
	for _, group := range out.Windows.Today.ByModel {
		if group.Key == unknownKey {
			found = true
			if group.Observed.Events < 20 {
				t.Fatal("overflow models were lost", group)
			}
		}
	}
	if !found {
		t.Fatal("missing bounded unknown group")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := project(ctx, testNow, report, facts, diagnostics); err != context.Canceled {
		t.Fatal("projection ignored cancellation", err)
	}
}
func TestUnknownFullCostAndAllMissingCountersNeverBecomeZero(t *testing.T) {
	ev := event("missing", "unpriced-model", bridge.Tokens{})
	facts, ds := prepare([]bridge.Event{ev}, map[string]bridge.Price{ev.EventID: {Status: "unpriced", KnownCostUSD: "0", Reasons: []string{"missing-token-count", "model-price-unknown"}}}, roots())
	report := bounds(t)
	report.CoverageWarnings = nil
	out, err := project(context.Background(), testNow, report, facts, ds)
	if err != nil {
		t.Fatal(err)
	}
	observed := out.Windows.Today.Observed
	price := out.Windows.Today.Pricing
	if observed.Tokens.Input != nil || observed.Tokens.Output != nil || observed.Tokens.CacheRead != nil || observed.Tokens.CacheWrite != nil || observed.Missing.Input != 1 || observed.Missing.Output != 1 || observed.Missing.CacheRead != 1 || observed.Missing.CacheWrite != 1 || len(observed.Writes) != 0 || price.KnownCostUSD != "0" || price.CostUSD != nil || !price.Partial {
		t.Fatal(observed, price)
	}
}
func TestHistoryConfigUsesWorkspaceRegistrationNotActivityPathOrEmitter(t *testing.T) {
	cwd := t.TempDir()
	activityOnly := filepath.Join(t.TempDir(), "activity-only")
	inventory, err := collector.Register([]string{cwd}, []string{activityOnly}, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	config := WorkspaceConfig(inventory)
	if config.NativeDefaults || len(config.NativeRoots) != 0 || len(config.WorkspaceRoots) != 1 || config.WorkspaceRoots[0] != cwd {
		t.Fatal(config)
	}
	env, err := collector.Register(nil, nil, cwd, activityOnly)
	if err != nil {
		t.Fatal(err)
	}
	if got := WorkspaceConfig(env); len(got.WorkspaceRoots) != 1 || got.WorkspaceRoots[0] != cwd {
		t.Fatal("environment activity override authorized independent history root", got)
	}
	exact, err := collector.Register(nil, []string{activityOnly}, cwd, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(WorkspaceConfig(exact).WorkspaceRoots) != 0 {
		t.Fatal("exact activity root implicitly authorized recursive history")
	}
}
