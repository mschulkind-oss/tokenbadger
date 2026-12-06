package activityquota

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func windowIDs(ws []Window) []string {
	var ids []string
	for _, w := range ws {
		ids = append(ids, w.ID)
	}
	return ids
}

func TestParserKeepsUnknownWindowWithDerivedLabel(t *testing.T) {
	got, err := parseClaude([]byte(`{"seven_day_fable":{"utilization":12.5,"resets_at":"2026-10-09T12:00:00Z"},"fable_weekly":{"limit":5},"five_hour":{"utilization":1},"seven_day_opus":null,"extra_usage":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"five_hour", "seven_day_opus", "fable_weekly", "seven_day_fable"}; !reflect.DeepEqual(windowIDs(got.windows), want) {
		t.Fatalf("order: %v", windowIDs(got.windows))
	}
	labels := map[string]string{}
	for _, w := range got.windows {
		labels[w.ID] = w.Label
	}
	if labels["seven_day_fable"] != "7-day Fable" || labels["fable_weekly"] != "Fable Weekly" || labels["five_hour"] != "5-hour" || labels["seven_day_opus"] != "7-day Opus" {
		t.Fatalf("labels: %v", labels)
	}
	for _, w := range got.windows {
		if w.ID == "seven_day_fable" && (w.UtilizationPercent == nil || *w.UtilizationPercent != 12.5 || w.ResetsAt == nil) {
			t.Fatalf("fields lost: %#v", w)
		}
	}
	if got.ignoredKeys != nil || got.ignoredKeysOmitted != 0 {
		t.Fatalf("nothing should be ignored: %v %d", got.ignoredKeys, got.ignoredKeysOmitted)
	}
}

func TestDerivedLabels(t *testing.T) {
	for id, want := range map[string]string{"five_hour_haiku": "5-hour Haiku", "seven_day_fable": "7-day Fable", "fable_weekly": "Fable Weekly", "fable": "Fable", "x_seven_day": "X Seven Day"} {
		if got := derivedLabel(id); got != want {
			t.Errorf("%s: %q want %q", id, got, want)
		}
	}
}

func TestParserIgnoresNonWindowKeysAndRecordsNames(t *testing.T) {
	got, err := parseClaude([]byte(`{"five_hour":{"utilization":1},"a_string":"x","a_number":3,"an_array":[{"utilization":1}],"no_fields":{"dollars":99},"null_unknown":null,"Bad-Id":{"utilization":5},"seven_day_x":{"utilization":2},"extra_usage":{"currency":"USD"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"five_hour", "seven_day_x"}; !reflect.DeepEqual(windowIDs(got.windows), want) {
		t.Fatalf("windows: %v", windowIDs(got.windows))
	}
	if want := []string{"a_number", "a_string", "an_array", "no_fields", "null_unknown"}; !reflect.DeepEqual(got.ignoredKeys, want) || got.ignoredKeysOmitted != 1 {
		t.Fatalf("ignored: %v omitted %d", got.ignoredKeys, got.ignoredKeysOmitted)
	}
}

func TestParserRejectsMalformedFieldInUnknownWindow(t *testing.T) {
	if _, err := parseClaude([]byte(`{"five_hour":{"utilization":1},"seven_day_fable":{"utilization":"high"}}`)); err == nil {
		t.Fatal("malformed recognized field must be an error")
	}
}

func TestParserWindowCapAndIgnoredKeyBounds(t *testing.T) {
	var parts []string
	for i := 0; i < 100; i++ {
		parts = append(parts, fmt.Sprintf(`"w_%03d":{"utilization":%d}`, i, i))
	}
	got, err := parseClaude([]byte(`{"five_hour":{"utilization":1},` + strings.Join(parts, ",") + `}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.windows) != maxWindows || got.windows[0].ID != "five_hour" || got.windows[maxWindows-1].ID != "w_062" {
		t.Fatalf("cap: %d %v", len(got.windows), windowIDs(got.windows))
	}
	if len(got.ignoredKeys) != maxIgnoredKeys || got.ignoredKeys[0] != "w_063" || got.ignoredKeysOmitted != 100-63-maxIgnoredKeys {
		t.Fatalf("ignored: %d %v omitted %d", len(got.ignoredKeys), got.ignoredKeys, got.ignoredKeysOmitted)
	}
	long := strings.Repeat("a", 65)
	got, err = parseClaude([]byte(`{"five_hour":{"utilization":1},"` + long + `":{"utilization":1}}`))
	if err != nil || len(got.windows) != 1 || got.ignoredKeys != nil || got.ignoredKeysOmitted != 1 {
		t.Fatalf("overlong id: %v %#v", err, got)
	}
}

func TestParserOrderIsDeterministic(t *testing.T) {
	body := []byte(`{"zz":{"unit":"x"},"seven_day_sonnet":null,"aa":{"unit":"x"},"seven_day":null,"five_hour":null}`)
	for i := 0; i < 20; i++ {
		got, err := parseClaude(body)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"five_hour", "seven_day", "seven_day_sonnet", "aa", "zz"}; !reflect.DeepEqual(windowIDs(got.windows), want) {
			t.Fatalf("order: %v", windowIDs(got.windows))
		}
	}
}

func TestNormalizedWindowsKeepKnownFirst(t *testing.T) {
	got := normalizedWindows([]Window{{ID: "aa"}, {ID: "seven_day"}, {ID: "five_hour"}})
	if want := []string{"five_hour", "seven_day", "aa"}; !reflect.DeepEqual(windowIDs(got), want) {
		t.Fatalf("order: %v", windowIDs(got))
	}
}

func TestUnknownWindowEdges(t *testing.T) {
	at := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	first := Observation{Status: "ok", ObservedAt: at, Windows: []Window{{ID: "seven_day_fable", Label: "7-day Fable", UtilizationPercent: floatPtr(10), ResetsAt: timePtr(at.Add(time.Hour))}}, Edges: []Edge{}}
	state := &accountState{}
	attachObservationEdges(state, &first)
	if len(first.Edges) != 1 || first.Edges[0].Kind != "baseline" || first.Edges[0].WindowID == nil || *first.Edges[0].WindowID != "seven_day_fable" {
		t.Fatalf("baseline: %#v", first.Edges)
	}
	changed := []Window{{ID: "seven_day_fable", UtilizationPercent: floatPtr(15), ResetsAt: timePtr(at.Add(time.Hour))}}
	edges := compareWindows(first.Windows, changed, true)
	if len(edges) != 1 || edges[0].Kind != "usage_changed" || *edges[0].WindowID != "seven_day_fable" || edges[0].UtilizationDelta == nil || *edges[0].UtilizationDelta != 5 {
		t.Fatalf("usage edge: %#v", edges)
	}
}

func TestIgnoredKeysSerializationAndOldLines(t *testing.T) {
	at := time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	data, err := json.Marshal(Observation{SchemaVersion: 1, ID: "r-1", StartedAt: at, ObservedAt: at, NextAttemptAt: at, Windows: []Window{}, Edges: []Edge{}})
	if err != nil || strings.Contains(string(data), "ignoredKeys") {
		t.Fatalf("empty ignored keys must be omitted: %v %s", err, data)
	}
	data, _ = json.Marshal(Observation{SchemaVersion: 1, ID: "r-1", Windows: []Window{}, Edges: []Edge{}, IgnoredKeys: []string{"fable"}, IgnoredKeysOmitted: 2})
	if !strings.Contains(string(data), `"ignoredKeys":["fable"]`) || !strings.Contains(string(data), `"ignoredKeysOmitted":2`) {
		t.Fatalf("keys: %s", data)
	}
	var old Observation
	if err := json.Unmarshal([]byte(`{"schemaVersion":1,"id":"old","windows":[],"edges":[]}`), &old); err != nil || old.IgnoredKeys != nil || old.IgnoredKeysOmitted != 0 {
		t.Fatalf("old line: %v %#v", err, old)
	}
}
