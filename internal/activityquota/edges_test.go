package activityquota

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"
)

func TestUnchangedAndUnknownTransitionsDoNotInventEdges(t *testing.T) {
	stamp := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	current := Window{ID: "five_hour", UtilizationPercent: floatPtr(20), ResetsAt: &stamp, Available: nil}
	if edges := compareWindows([]Window{current}, []Window{current}, true); len(edges) != 0 {
		t.Fatalf("unchanged observation edges: %#v", edges)
	}
	changed := Window{ID: "five_hour", UtilizationPercent: floatPtr(20), ResetsAt: nil, Available: boolPtr(false)}
	edges := compareWindows([]Window{current}, []Window{changed}, true)
	if len(edges) != 1 || edges[0].Kind != "availability_changed" {
		t.Fatalf("null reset should not invent reset edge: %#v", edges)
	}
}

func TestExtraUsageChangesUseOnlyPolicyEdgeIdentity(t *testing.T) {
	old := &ExtraUsage{Enabled: boolPtr(false), MonthlyLimit: floatPtr(100), UsedCredits: floatPtr(25), Currency: stringPtr("USD")}
	current := &ExtraUsage{Enabled: boolPtr(true), MonthlyLimit: floatPtr(200), UsedCredits: floatPtr(75), Currency: stringPtr("USD")}
	edges := compareExtra(old, current)
	if len(edges) != 3 {
		t.Fatalf("extra usage edges: %#v", edges)
	}
	if *edges[0].WindowID != "extra_usage" || edges[0].Kind != "availability_changed" || *edges[1].WindowID != "extra_usage" || edges[1].Kind != "limit_changed" || *edges[2].WindowID != "extra_usage" || edges[2].Kind != "usage_changed" {
		t.Fatalf("extra usage identity/edges: %#v", edges)
	}
}

func TestCompareWindowsResetJitterAndNegativeCorrection(t *testing.T) {
	reset := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	old := Window{ID: "five_hour", UtilizationPercent: floatPtr(20), ResetsAt: &reset}
	jittered := reset.Add(time.Second)
	newer := Window{ID: "five_hour", UtilizationPercent: floatPtr(17.5), ResetsAt: &jittered}
	edges := compareWindows([]Window{old}, []Window{newer}, true)
	if len(edges) != 1 || edges[0].Kind != "usage_changed" || edges[0].UtilizationDelta == nil || *edges[0].UtilizationDelta != -2.5 {
		t.Fatalf("jittered delta: %#v", edges)
	}
	moved := reset.Add(1*time.Second + time.Nanosecond)
	edges = compareWindows([]Window{old}, []Window{{ID: "five_hour", UtilizationPercent: floatPtr(25), ResetsAt: &moved}}, true)
	if len(edges) != 2 || edges[0].Kind != "reset_changed" || edges[1].Kind != "usage_changed" || edges[1].UtilizationDelta != nil {
		t.Fatalf("reset edge/delta: %#v", edges)
	}
	edges = compareWindows([]Window{old}, []Window{{ID: "five_hour", UtilizationPercent: floatPtr(10), ResetsAt: &reset}}, false)
	if edges[0].UtilizationDelta != nil {
		t.Fatalf("gap must suppress delta: %#v", edges)
	}
}

func TestCompareWindowMembershipAndSafeFields(t *testing.T) {
	old := []Window{{ID: "five_hour", Available: boolPtr(true), Limit: floatPtr(100), Remaining: floatPtr(40), Unit: stringPtr("requests")}, {ID: "old_window"}}
	current := []Window{{ID: "five_hour", Available: nil, Limit: floatPtr(120), Remaining: floatPtr(50), Unit: stringPtr("requests")}, {ID: "seven_day", Label: "7-day"}}
	edges := compareWindows(old, current, true)
	kinds := map[string]bool{}
	for _, edge := range edges {
		kinds[edge.Kind] = true
	}
	for _, kind := range []string{"availability_changed", "limit_changed", "window_added", "window_removed"} {
		if !kinds[kind] {
			t.Fatalf("missing %s: %#v", kind, edges)
		}
	}
}

func TestClaudeParserPreservesExplicitExtraUsageAndAmounts(t *testing.T) {
	data := []byte(`{"five_hour":{"utilization":104.5,"resets_at":"2026-10-09T12:00:00.123456789Z","limit_dollars":12.5,"used_dollars":2,"remaining_dollars":10.5,"available":true},"seven_day":null,"extra_usage":{"is_enabled":true,"is_user_disabled":false,"spend_limit_reached":false,"utilization":25,"monthly_limit":1000,"used_credits":250,"decimal_places":2,"currency":"USD","private_label":"must not persist"},"unknown_window":{"dollars":99}}`)
	got, err := parseClaude(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.windows) != 2 || got.windows[0].ID != "five_hour" || got.windows[0].UtilizationPercent == nil || *got.windows[0].UtilizationPercent != 104.5 {
		t.Fatalf("windows: %#v", got.windows)
	}
	if got.windows[0].Reported == nil || *got.windows[0].Reported.UsedDollars != 2 || got.windows[1].UtilizationPercent != nil {
		t.Fatalf("reported or null window lost: %#v", got.windows)
	}
	if got.extra == nil || got.extra.Currency == nil || *got.extra.Currency != "USD" || *got.extra.UsedCredits != 250 {
		t.Fatalf("extra usage lost: %#v", got.extra)
	}
	encoded, _ := json.Marshal(Observation{Windows: got.windows, ExtraUsage: got.extra})
	if string(encoded) == "" || contains(string(encoded), "private_label") || contains(string(encoded), "unknown_window") {
		t.Fatalf("unknown provider text persisted: %s", encoded)
	}
}

func TestClaudeParserRejectsInvalidKnownFields(t *testing.T) {
	for _, body := range []string{`{"five_hour":{"utilization":"80"}}`, `{"five_hour":{"resets_at":"not a date"}}`, `{"extra_usage":{"currency":"USD!"}}`, `{"seven_day":{"available":"yes"}}`, `{"seven_day":{"limit_dollars":1e999}}`, `{"five_hour":{"used_dollars":-0.1}}`} {
		if _, err := parseClaude([]byte(body)); err == nil {
			t.Errorf("accepted invalid known field: %s", body)
		}
	}
	if _, err := parseClaude([]byte(`{"extra_usage":{"currency":"USD"}}`)); err == nil {
		t.Fatal("extra usage alone must not substitute for an allowance window")
	}
	if _, err := parseClaude([]byte(`{"unknown":{"dollars":2}}`)); err == nil {
		t.Fatal("object without window fields must not become an observation")
	}
}

func TestObservationGapsDoNotBridgeDeltasAndRecoverOnce(t *testing.T) {
	state := &accountState{source: credentialSource{key: "claude-test", label: "Claude credential source 1"}}
	stamp := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	first := Observation{Status: "ok", ObservedAt: stamp, Windows: []Window{{ID: "five_hour", UtilizationPercent: floatPtr(40), ResetsAt: timePtr(stamp.Add(time.Hour))}}, Edges: []Edge{}}
	attachObservationEdges(state, &first)
	if len(first.Edges) != 1 || first.Edges[0].Kind != "baseline" {
		t.Fatalf("baseline %#v", first.Edges)
	}
	failure := Observation{Status: "transport_error", ObservedAt: stamp.Add(time.Minute), Windows: []Window{}, Edges: []Edge{}}
	attachObservationEdges(state, &failure)
	if len(failure.Edges) != 1 || failure.Edges[0].Kind != "gap_started" {
		t.Fatalf("first gap %#v", failure.Edges)
	}
	repeated := Observation{Status: "http_error", ObservedAt: stamp.Add(2 * time.Minute), Windows: []Window{}, Edges: []Edge{}}
	attachObservationEdges(state, &repeated)
	if len(repeated.Edges) != 0 {
		t.Fatalf("repeated failure repeated edge %#v", repeated.Edges)
	}
	updated := Observation{Status: "ok", ObservedAt: stamp.Add(3 * time.Minute), Windows: []Window{{ID: "five_hour", UtilizationPercent: floatPtr(35), ResetsAt: timePtr(stamp.Add(time.Hour))}}, Edges: []Edge{}}
	attachObservationEdges(state, &updated)
	if len(updated.Edges) != 2 || updated.Edges[0].Kind != "gap_recovered" || updated.Edges[1].Kind != "usage_changed" {
		t.Fatalf("recovery %#v", updated.Edges)
	}
	for _, edge := range updated.Edges {
		if edge.UtilizationDelta != nil {
			t.Fatalf("delta bridged failed observation: %#v", updated.Edges)
		}
	}
	if state.current == nil || state.current.ObservedAt != updated.ObservedAt || state.previous == nil || state.previous.ObservedAt != stamp {
		t.Fatalf("success history changed incorrectly: %#v", state)
	}
}

func TestRetryBackoffFloorsLongRetryAfterAndRecovery(t *testing.T) {
	if got := cycleDelay(60*time.Second, 15*time.Second, true, false); got != 45*time.Second {
		t.Fatalf("successful duration did not reduce wait: %s", got)
	}
	if got := cycleDelay(60*time.Second, 60*time.Second, true, false); got != 0 {
		t.Fatalf("overlong successful sample should not overlap: %s", got)
	}
	if got := cycleDelay(60*time.Second, 15*time.Second, true, true); got != 60*time.Second {
		t.Fatalf("errors must wait after completion: %s", got)
	}
	if got := cycleDelay(60*time.Second, 0, false, false); got != 60*time.Second {
		t.Fatalf("empty inventory must not spin: %s", got)
	}
	base := 60 * time.Second
	period := base
	failures, successes := 0, 0
	retry := floatPtr(7200)
	period = adjustPeriod(period, base, "http_error", retry, &failures, &successes, 429)
	if period != 2*time.Hour || failures != 1 {
		t.Fatalf("long Retry-After period=%s failures=%d", period, failures)
	}
	period = adjustPeriod(period, base, "http_error", nil, &failures, &successes, 500)
	if period != 2*time.Hour || failures != 2 {
		t.Fatalf("exponential floor should not shorten retry period: %s", period)
	}
	for i := 0; i < 12; i++ {
		period = adjustPeriod(period, base, "ok", nil, &failures, &successes, 200)
	}
	if period != time.Hour || successes != 0 || failures != 0 {
		t.Fatalf("success recovery period=%s streak=%d failures=%d", period, successes, failures)
	}
	for i := 0; i < 120; i++ {
		period = adjustPeriod(period, base, "ok", nil, &failures, &successes, 200)
	}
	if period != base {
		t.Fatalf("period did not recover to base: %s", period)
	}
	zero := floatPtr(0)
	if got := adjustPeriod(base, base, "http_error", zero, &failures, &successes, 429); got < 60*time.Second {
		t.Fatalf("zero retry caused spin: %s", got)
	}
	failures, successes = 0, 0
	period = base
	for i := 0; i < 8; i++ {
		period = adjustPeriod(period, base, "transport_error", nil, &failures, &successes, 0)
	}
	if period != 900*time.Second {
		t.Fatalf("backoff ceiling=%s", period)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		value string
		want  *float64
	}{{"5", floatPtr(5)}, {"-1", nil}, {"not-a-date", nil}, {now.Add(-time.Second).Format(http.TimeFormat), floatPtr(0)}, {now.Add(24 * time.Hour).Format(http.TimeFormat), floatPtr(86400)}}
	for _, tc := range cases {
		got := parseRetryAfter(tc.value, now)
		if tc.want == nil {
			if got != nil {
				t.Errorf("%q: got %v", tc.value, *got)
			}
		} else if got == nil || math.Abs(*got-*tc.want) > 0.001 {
			t.Errorf("%q: got %v want %v", tc.value, got, *tc.want)
		}
	}
}
func floatPtr(v float64) *float64 { return &v }
func boolPtr(v bool) *bool        { return &v }
func stringPtr(v string) *string  { return &v }
func contains(s, part string) bool {
	for i := 0; i+len(part) <= len(s); i++ {
		if s[i:i+len(part)] == part {
			return true
		}
	}
	return false
}
