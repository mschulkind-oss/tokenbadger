package activityquota

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func shapeOf(t *testing.T, body string) (map[string]string, int) {
	t.Helper()
	got, err := parseClaude([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return got.ignoredShape, got.ignoredShapeOmitted
}

func TestShapeNestedObjectAndArrays(t *testing.T) {
	shape, omitted := shapeOf(t, `{"five_hour":{"utilization":1},"limits":[{"kind":"weekly","utilization_x":3,"at":"2026-10-09T12:00:00Z","empty":""},{"kind":"b"}],"seven_day_omelette":null,"pace":{"on":true,"inner":{"deep":{"deeper":{"deepest":1}}}},"mixed":[1,"a",null],"none":[]}`)
	want := map[string]string{
		"limits": "array[2]", "limits[]": "object", "limits[].kind": "string", "limits[].utilization_x": "number",
		"limits[].at": "string:timestamp", "limits[].empty": "string:empty",
		"seven_day_omelette": "null",
		"pace":               "object", "pace.on": "bool", "pace.inner": "object", "pace.inner.deep": "object", "pace.inner.deep.deeper": "object",
		"mixed": "array[3]", "mixed[]": "mixed:null|number|string", "none": "array[0]",
	}
	if !reflect.DeepEqual(shape, want) || omitted != 0 {
		t.Fatalf("shape: %v omitted %d", shape, omitted)
	}
}

func TestShapeNeverContainsStringValues(t *testing.T) {
	secrets := []string{"supersecretvalue", "hunter2text", "private-label"}
	shape, _ := shapeOf(t, `{"five_hour":{"utilization":1},"a":"supersecretvalue","b":{"c":["hunter2text"],"d":{"e":"private-label"}}}`)
	data, _ := json.Marshal(shape)
	for _, s := range secrets {
		if strings.Contains(string(data), s) {
			t.Fatalf("leaked %q in %s", s, data)
		}
	}
	if shape["a"] != "string" || shape["b.c[]"] != "string" || shape["b.d.e"] != "string" {
		t.Fatalf("shape: %v", shape)
	}
}

func TestShapeBadKeyNamesAndCaps(t *testing.T) {
	shape, _ := shapeOf(t, `{"five_hour":{"utilization":1},"ok":{"has space":1,"secret-name":"x","fine":2}}`)
	if shape["ok.<key>"] != "number" || shape["ok.fine"] != "number" {
		t.Fatalf("shape: %v", shape)
	}
	for path := range shape {
		if strings.Contains(path, "space") || strings.Contains(path, "secret") {
			t.Fatalf("bad key leaked: %s", path)
		}
	}
	var parts []string
	for i := 0; i < 300; i++ {
		parts = append(parts, fmt.Sprintf(`"k%03d":1`, i))
	}
	shape, omitted := shapeOf(t, `{"five_hour":{"utilization":1},"wide":{`+strings.Join(parts, ",")+`}}`)
	if len(shape) != maxShapeEntries || omitted != 301-maxShapeEntries {
		t.Fatalf("cap: %d entries, %d omitted", len(shape), omitted)
	}
	shape, _ = shapeOf(t, `{"five_hour":{"utilization":1},"a":{"b":{"c":{"d":{"e":1}}}}}`)
	if _, ok := shape["a.b.c.d"]; !ok {
		t.Fatalf("depth 4 missing: %v", shape)
	}
	if _, ok := shape["a.b.c.d.e"]; ok {
		t.Fatalf("depth 5 present: %v", shape)
	}
	shape, _ = shapeOf(t, `{"five_hour":{"utilization":1},"long":`+"["+strings.Repeat("1,", 150)+"1]}")
	if shape["long"] != "array[100+]" {
		t.Fatalf("length cap: %v", shape)
	}
}

func TestNestedArrayWindows(t *testing.T) {
	got, err := parseClaude([]byte(`{"five_hour":{"utilization":1},"limits":[{"name":"Fable Weekly.v2","utilization":4,"resets_at":"2026-10-09T12:00:00Z"},{"name":"No Fields","color":"x"},{"utilization":9},{"name":"bad/name!","utilization":1},{"kind":"usage-cap","remaining":2}],"zz":{"seven_day_fable":{"utilization":3},"plain":{"color":"x"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"five_hour", "limits.fable_weekly_v2", "limits.usage_cap", "zz.seven_day_fable"}
	if !reflect.DeepEqual(windowIDs(got.windows), want) {
		t.Fatalf("ids: %v", windowIDs(got.windows))
	}
	labels := map[string]string{}
	for _, w := range got.windows {
		labels[w.ID] = w.Label
	}
	if labels["limits.fable_weekly_v2"] != "Limits Fable Weekly V2" || labels["limits.usage_cap"] != "Usage Cap" || labels["zz.seven_day_fable"] != "Zz Seven Day Fable" {
		t.Fatalf("labels: %v", labels)
	}
	if got.ignoredKeys != nil {
		t.Fatalf("keys that yielded windows must not be ignored: %v", got.ignoredKeys)
	}
	if got.ignoredShape["limits[]"] != "object" || got.ignoredShape["zz.plain"] != "object" {
		t.Fatalf("shape must still describe whole keys: %v", got.ignoredShape)
	}
}

func TestNestedMapWindowAndSiblingsWithoutWindowFieldsAreIgnored(t *testing.T) {
	got, err := parseClaude([]byte(`{"five_hour":{"utilization":1},"seven_day_breakdown":{"fable":{"utilization":3},"Other Thing":{"limit":1},"junk":{"x":1}},"only_junk":{"a":{"b":1}},"arr":[{"name":"x"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"five_hour", "seven_day_breakdown.fable", "seven_day_breakdown.other_thing"}; !reflect.DeepEqual(windowIDs(got.windows), want) {
		t.Fatalf("ids: %v", windowIDs(got.windows))
	}
	if want := []string{"arr", "only_junk"}; !reflect.DeepEqual(got.ignoredKeys, want) {
		t.Fatalf("ignored: %v", got.ignoredKeys)
	}
	if got.windows[1].Label != "7-day Breakdown Fable" {
		t.Fatalf("label: %q", got.windows[1].Label)
	}
}

func TestNestedWindowCapAndDuplicates(t *testing.T) {
	var parts []string
	for i := 0; i < 70; i++ {
		parts = append(parts, fmt.Sprintf(`{"name":"n%03d","utilization":%d}`, i, i))
	}
	parts = append(parts, `{"name":"N000","utilization":99}`)
	got, err := parseClaude([]byte(`{"five_hour":{"utilization":1},"w":[` + strings.Join(parts, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.windows) != maxWindows || got.windows[1].ID != "w.n000" || got.windows[maxWindows-1].ID != "w.n062" {
		t.Fatalf("cap: %d %v", len(got.windows), windowIDs(got.windows))
	}
	if *got.windows[1].UtilizationPercent != 0 {
		t.Fatalf("first duplicate must win")
	}
	long := strings.Repeat("a", 60)
	got, err = parseClaude([]byte(`{"five_hour":{"utilization":1},"toplevelname":[{"name":"` + long + `","utilization":1}]}`))
	if err != nil || len(got.windows) != 1 {
		t.Fatalf("overlong id must be skipped: %v %v", err, windowIDs(got.windows))
	}
}

func TestNestedWindowEdges(t *testing.T) {
	first, err := parseClaude([]byte(`{"seven_day_breakdown":{"fable":{"utilization":3,"resets_at":"2026-10-09T12:00:00Z"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	second, err := parseClaude([]byte(`{"seven_day_breakdown":{"fable":{"utilization":5,"resets_at":"2026-10-09T12:00:00Z"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	state := &accountState{}
	a := Observation{ID: "r-1", RunID: "r", Status: "ok", ObservedAt: time.Date(2026, 10, 9, 1, 0, 0, 0, time.UTC), Windows: first.windows}
	attachObservationEdges(state, &a)
	b := Observation{ID: "r-2", RunID: "r", Status: "ok", ObservedAt: a.ObservedAt.Add(time.Minute), Windows: second.windows}
	attachObservationEdges(state, &b)
	id := func(e Edge) string {
		if e.WindowID == nil {
			return ""
		}
		return *e.WindowID
	}
	var kinds []string
	for _, e := range a.Edges {
		kinds = append(kinds, id(e)+":"+e.Kind)
	}
	for _, e := range b.Edges {
		kinds = append(kinds, id(e)+":"+e.Kind)
	}
	joined := strings.Join(kinds, ",")
	if !strings.Contains(joined, "seven_day_breakdown.fable:baseline") && !strings.Contains(joined, "seven_day_breakdown.fable:window_added") || !strings.Contains(joined, "seven_day_breakdown.fable:usage_changed") {
		t.Fatalf("edges: %s", joined)
	}
}

func TestServiceEmitsShapeOnFirstObservationAndOnChange(t *testing.T) {
	home, config, state := fixture(t)
	shared := filepath.Join(home, ".local/share/yolo-jail/home")
	if err := os.MkdirAll(shared, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(config, filepath.Join(shared, ".claude-shared-credentials")); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	shapeA := map[string]string{"limits": "array[1]"}
	shapeB := map[string]string{"limits": "array[2]"}
	s := start(context.Background(), Options{HomeDir: home, StateDir: state, Interval: 10 * time.Millisecond}, func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		n := calls.Add(1)
		shape := shapeA
		if n >= 3 {
			shape = shapeB
		}
		return providerResponse{status: 200, result: providerResult{windows: []Window{{ID: "five_hour", Label: "5-hour", UtilizationPercent: floatPtr(float64(n))}}, ignoredShape: shape}}, nil
	}, t.TempDir()+"/lock", "")
	defer s.Close()
	deadline := time.Now().Add(3 * time.Second)
	var obs []Observation
	for time.Now().Before(deadline) {
		var h History
		if json.Unmarshal(s.HistoryJSON(), &h) == nil && len(h.Observations) >= 5 {
			obs = h.Observations
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if obs == nil {
		t.Fatalf("not enough observations: calls=%d %s", calls.Load(), strings.Join(rg2(s.HistoryJSON()), " "))
	}
	for _, o := range obs {
		n, _ := strconv.Atoi(o.ID[strings.LastIndex(o.ID, "-")+1:])
		var want map[string]string
		switch n {
		case 1:
			want = shapeA
		case 3:
			want = shapeB
		}
		if !reflect.DeepEqual(o.IgnoredShape, want) {
			t.Fatalf("observation %d shape %v want %v", n, o.IgnoredShape, want)
		}
	}
}

func TestIgnoredShapeSerializationAndOldLines(t *testing.T) {
	data, err := json.Marshal(Observation{SchemaVersion: 1, ID: "r-1", Windows: []Window{}, Edges: []Edge{}})
	if err != nil || strings.Contains(string(data), "ignoredShape") {
		t.Fatalf("empty shape must be omitted: %v %s", err, data)
	}
	var o Observation
	if err := json.Unmarshal([]byte(`{"schemaVersion":1,"id":"r-1","ignoredShape":{"a":"null"},"ignoredShapeOmitted":3}`), &o); err != nil || o.IgnoredShape["a"] != "null" || o.IgnoredShapeOmitted != 3 {
		t.Fatalf("round trip: %v %#v", err, o)
	}
}

func rg2(b []byte) []string {
	var h History
	_ = json.Unmarshal(b, &h)
	var out []string
	for _, o := range h.Observations {
		out = append(out, o.ID[len(o.ID)-2:]+":"+o.Status)
	}
	return out
}

const limitsBody = `{"five_hour":{"utilization":1},"limits":[
{"kind":"session","percent":10,"resets_at":null,"scope":null,"is_active":true,"severity":"ok","group":"a"},
{"kind":"weekly_all","percent":20,"resets_at":"2026-10-09T12:00:00Z","scope":null},
{"kind":"weekly_scoped","percent":30.5,"resets_at":"2026-10-09T12:00:00Z","scope":{"model":"Fable"}}],
"weekly_scoped_shares":[{"limit_index":2,"allowance_percent_of_weekly":40,"used_percent_of_weekly":12.5},{"limit_index":9,"allowance_percent_of_weekly":1,"used_percent_of_weekly":1}]}`

func TestLimitsEntriesBecomeWindows(t *testing.T) {
	got, err := parseClaude([]byte(limitsBody))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"five_hour", "limits.session", "limits.weekly_all", "limits.weekly_scoped.fable"}; !reflect.DeepEqual(windowIDs(got.windows), want) {
		t.Fatalf("ids: %v", windowIDs(got.windows))
	}
	labels := []string{got.windows[1].Label, got.windows[2].Label, got.windows[3].Label}
	if !reflect.DeepEqual(labels, []string{"Session", "Weekly (all models)", "Weekly (Fable)"}) {
		t.Fatalf("labels: %v", labels)
	}
	for i, want := range []float64{10, 20, 30.5} {
		if u := got.windows[i+1].UtilizationPercent; u == nil || *u != want {
			t.Fatalf("window %d utilization: %v", i+1, u)
		}
	}
	if got.windows[1].ResetsAt != nil || got.windows[2].ResetsAt == nil {
		t.Fatalf("resets: %+v %+v", got.windows[1], got.windows[2])
	}
	s := got.windows[3]
	if s.AllowancePercentOfWeekly == nil || *s.AllowancePercentOfWeekly != 40 || *s.UsedPercentOfWeekly != 12.5 {
		t.Fatalf("share: %+v", s)
	}
	if got.windows[1].AllowancePercentOfWeekly != nil || got.windows[2].UsedPercentOfWeekly != nil {
		t.Fatalf("share leaked to other windows")
	}
}

func TestLimitsScopeVariants(t *testing.T) {
	body := func(entries string) []providerResult {
		got, err := parseClaude([]byte(`{"limits":[` + entries + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return []providerResult{got}
	}
	w := body(`{"kind":"weekly_scoped","percent":1,"scope":"Claude Opus-4"},{"kind":"weekly_scoped","percent":2},{"kind":"weekly_scoped","percent":3,"scope":{"display_name":"bad/name"}},{"kind":"weekly_scoped","percent":4,"scope":{"id":"x","model":"Fable"}}`)[0].windows
	if want := []string{"limits.weekly_scoped", "limits.weekly_scoped.claude_opus_4", "limits.weekly_scoped.fable", "limits.weekly_scoped_2"}; !reflect.DeepEqual(windowIDs(w), want) {
		t.Fatalf("ids: %v", windowIDs(w))
	}
	if w[0].Label != "Weekly (scoped)" || w[1].Label != "Weekly (Claude Opus-4)" || w[2].Label != "Weekly (Fable)" {
		t.Fatalf("labels: %q %q %q", w[0].Label, w[1].Label, w[2].Label)
	}
	w = body(`{"kind":"weekly_scoped","percent":1,"scope":{"model":"Fable"}},{"kind":"weekly_scoped","percent":2,"scope":"fable"},{"kind":"weekly_scoped","percent":3,"scope":"fable"},{"kind":"extra_thing","percent":4}`)[0].windows
	if want := []string{"limits.extra_thing", "limits.weekly_scoped.fable", "limits.weekly_scoped.fable_2", "limits.weekly_scoped.fable_3"}; !reflect.DeepEqual(windowIDs(w), want) {
		t.Fatalf("ids: %v", windowIDs(w))
	}
	if w[0].Label != "Extra Thing" || *w[2].UtilizationPercent != 2 {
		t.Fatalf("label %q or input order wrong", w[0].Label)
	}
}

func TestPercentIsUtilizationAndValidated(t *testing.T) {
	if _, err := parseClaude([]byte(`{"limits":[{"kind":"session","percent":-1}]}`)); err == nil {
		t.Fatal("negative percent must be rejected")
	}
	got, err := parseClaude([]byte(`{"limits":[{"kind":"session","percent":5,"utilization":7}]}`))
	if err != nil || *got.windows[0].UtilizationPercent != 7 {
		t.Fatalf("utilization must win: %v %+v", err, got.windows)
	}
}

func TestSharesValidatedAndIndexIsLimitsPosition(t *testing.T) {
	got, err := parseClaude([]byte(`{"limits":[{"color":"x"},{"kind":"weekly_scoped","percent":1}],"weekly_scoped_shares":[{"limit_index":1,"allowance_percent_of_weekly":5,"used_percent_of_weekly":2},{"limit_index":0,"allowance_percent_of_weekly":9},{"limit_index":-1},{"limit_index":"x"}]}`))
	if err != nil || len(got.windows) != 1 || *got.windows[0].AllowancePercentOfWeekly != 5 {
		t.Fatalf("share by position: %v %+v", err, got.windows)
	}
	if _, err = parseClaude([]byte(`{"limits":[{"kind":"weekly_scoped","percent":1}],"weekly_scoped_shares":[{"limit_index":0,"used_percent_of_weekly":-2}]}`)); err == nil {
		t.Fatal("negative share must be rejected")
	}
}

func TestShapeUnionOverElements(t *testing.T) {
	shape, _ := shapeOf(t, `{"five_hour":{"utilization":1},"limits":[{"kind":"a","resets_at":null,"scope":null},{"kind":"b","resets_at":"2026-10-09T12:00:00Z","scope":{"model":"secretmodel","n":1}},{"extra":true}]}`)
	want := map[string]string{
		"limits": "array[3]", "limits[]": "object", "limits[].kind": "string", "limits[].resets_at": "null|string:timestamp",
		"limits[].scope": "null|object", "limits[].scope.model": "string", "limits[].scope.n": "number", "limits[].extra": "bool",
	}
	if !reflect.DeepEqual(shape, want) {
		t.Fatalf("shape: %v", shape)
	}
	data, _ := json.Marshal(shape)
	if strings.Contains(string(data), "secretmodel") {
		t.Fatalf("value leaked: %s", data)
	}
	var parts []string
	for i := 0; i < 70; i++ {
		parts = append(parts, `{"a":1}`)
	}
	parts = append(parts, `{"late":1}`)
	shape, _ = shapeOf(t, `{"five_hour":{"utilization":1},"l":[`+strings.Join(parts, ",")+`]}`)
	if _, ok := shape["l[].late"]; ok {
		t.Fatalf("elements past 64 must not be described: %v", shape)
	}
}

func TestScopedPercentChangeProducesEdge(t *testing.T) {
	parse := func(p int) []Window {
		got, err := parseClaude([]byte(fmt.Sprintf(`{"limits":[{"kind":"weekly_scoped","percent":%d,"resets_at":"2026-10-09T12:00:00Z","scope":{"model":"Fable"}}]}`, p)))
		if err != nil {
			t.Fatal(err)
		}
		return got.windows
	}
	edges := compareWindows(parse(10), parse(12), true)
	if len(edges) != 1 || edges[0].Kind != "usage_changed" || *edges[0].WindowID != "limits.weekly_scoped.fable" || edges[0].UtilizationDelta == nil || *edges[0].UtilizationDelta != 2 {
		t.Fatalf("edges: %+v", edges)
	}
	a, b := parse(10), parse(10)
	b[0].UsedPercentOfWeekly = floatPtr(3)
	edges = compareWindows(a, b, true)
	if len(edges) != 1 || edges[0].Kind != "usage_changed" || edges[0].UtilizationDelta != nil {
		t.Fatalf("share edge: %+v", edges)
	}
}
