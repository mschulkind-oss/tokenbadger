package activity

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const fixture = `{"version":1,"producer":{"id":"startup-1","harness":"pi","sessionId":"session","workspace":"/not-a-path-to-scan","name":"Test"},"observedAt":"2026-10-09T05:00:00Z","sequence":1,"capabilities":{"children":"partial","tasks":"unsupported","attention":"partial","heartbeat":false},"items":[{"id":"main","parentId":null,"kind":"session","name":"Main","state":"idle","attention":"none","updatedAt":"2026-10-09T05:00:00Z"}],"omitted":0}`

func TestParseProjectionAndRequiredBounds(t *testing.T) {
	p, err := Parse([]byte(strings.Replace(fixture, `"omitted":0`, `"omitted":0,"rawTask":"PRIVATE","billing":{"secret":"PRIVATE"}`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(p)
	if strings.Contains(string(out), "PRIVATE") {
		t.Fatal("unknown raw data leaked")
	}
	cases := map[string]string{
		"null version":        strings.Replace(fixture, `"version":1`, `"version":null`, 1),
		"version type":        strings.Replace(fixture, `"version":1`, `"version":"1"`, 1),
		"future version":      strings.Replace(fixture, `"version":1`, `"version":2`, 1),
		"missing sequence":    strings.Replace(fixture, `"sequence":1,`, "", 1),
		"fractional sequence": strings.Replace(fixture, `"sequence":1`, `"sequence":1.5`, 1),
		"negative sequence":   strings.Replace(fixture, `"sequence":1`, `"sequence":-1`, 1),
		"null items":          strings.Replace(fixture, `"items":[`, `"items":null,"ignored":[`, 1),
		"missing parent":      strings.Replace(fixture, `"parentId":null,`, "", 1),
		"bad parent":          strings.Replace(fixture, `"parentId":null`, `"parentId":17`, 1),
		"null item":           strings.Replace(fixture, `"items":[`, `"items":[null,`, 1),
		"bad state":           strings.Replace(fixture, `"state":"idle"`, `"state":"dead"`, 1),
		"bad harness":         strings.Replace(fixture, `"harness":"pi"`, `"harness":"shell"`, 1),
		"missing heartbeat":   strings.Replace(fixture, `,"heartbeat":false`, "", 1),
		"bad attention":       strings.Replace(fixture, `"attention":"none"`, `"attention":"urgent"`, 1),
		"bad capabilities":    strings.Replace(fixture, `"children":"partial"`, `"children":true`, 1),
		"bad time":            strings.Replace(fixture, `2026-10-09T05:00:00Z`, "yesterday", 1),
		"missing updated":     strings.Replace(fixture, `,"updatedAt":"2026-10-09T05:00:00Z"`, "", 1),
		"negative omitted":    strings.Replace(fixture, `"omitted":0`, `"omitted":-1`, 1),
		"unsafe producer":     strings.Replace(fixture, "startup-1", "../escape", 1),
		"oversize name":       strings.Replace(fixture, `"name":"Main"`, `"name":"`+strings.Repeat("x", 161)+`"`, 1),
		"oversize workspace":  strings.Replace(fixture, "/not-a-path-to-scan", strings.Repeat("x", 4097), 1),
		"newline":             strings.Replace(fixture, `"name":"Main"`, `"name":"Main\ncommand"`, 1),
		"trailing object":     fixture + `{}`,
		"oversize file":       strings.Repeat(" ", MaxFileBytes+1),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(data)); err == nil {
				t.Fatal("accepted invalid input")
			}
		})
	}
	for _, field := range []struct {
		name  string
		limit int
	}{{"id", 128}, {"name", 160}, {"model", 160}, {"tool", 80}} {
		var raw map[string]any
		_ = json.Unmarshal([]byte(fixture), &raw)
		item := raw["items"].([]any)[0].(map[string]any)
		item[field.name] = strings.Repeat("x", field.limit)
		data, _ := json.Marshal(raw)
		if _, err := Parse(data); err != nil {
			t.Fatalf("%s exact bound: %v", field.name, err)
		}
		item[field.name] = strings.Repeat("x", field.limit+1)
		data, _ = json.Marshal(raw)
		if _, err := Parse(data); err == nil {
			t.Fatalf("%s over bound", field.name)
		}
	}
}
func TestRelationsAndItemLimit(t *testing.T) {
	p, _ := Parse([]byte(fixture))
	base := p.Items[0]
	for _, n := range []int{500, 501} {
		p.Items = nil
		for i := 0; i < n; i++ {
			item := base
			item.ID = strings.Repeat("x", i/100+1) + string(rune('a'+i%100))
			p.Items = append(p.Items, item)
		}
		data, _ := json.Marshal(p)
		_, err := Parse(data)
		if (err == nil) != (n == 500) {
			t.Fatalf("item bound %d: %v", n, err)
		}
	}
	p.Items = []Item{base}
	id := "main"
	p.Items[0].ParentID = &id
	data, _ := json.Marshal(p)
	if _, err := Parse(data); err == nil {
		t.Fatal("self-cycle accepted")
	}
	p.Items[0].ParentID = nil
	child := base
	child.ID = "child"
	child.ParentID = &id
	p.Items = append(p.Items, child)
	childID := "child"
	p.Items[0].ParentID = &childID
	data, _ = json.Marshal(p)
	if _, err := Parse(data); err == nil {
		t.Fatal("cycle accepted")
	}
	missing := "missing"
	p.Items[0].ParentID = &missing
	data, _ = json.Marshal(p)
	parsed, err := Parse(data)
	if err != nil || !HasMissingParent(parsed) {
		t.Fatal("partial dangling parent must remain explicit", err)
	}
}
func TestFreshnessAndTerminalRelations(t *testing.T) {
	p, _ := Parse([]byte(fixture))
	now := p.ObservedAt
	for _, tc := range []struct {
		delta time.Duration
		want  string
	}{{0, "fresh"}, {15 * time.Second, "fresh"}, {16 * time.Second, "stale"}, {-6 * time.Second, "unavailable"}} {
		s := Project(p, now.Add(tc.delta), 15*time.Second, 5*time.Minute)
		if s.Freshness != tc.want || s.Items[0].State != "idle" {
			t.Fatalf("freshness/state %+v", s)
		}
	}
	p.Items[0].State = "completed"
	id := "main"
	child := p.Items[0]
	child.ID = "child"
	child.ParentID = &id
	child.State = "running"
	p.Items = append(p.Items, child)
	s := Project(p, now.Add(time.Hour), 15*time.Second, 5*time.Minute)
	if len(s.Items) != 2 || s.Items[0].State != "completed" || s.Items[1].State != "running" {
		t.Fatal("terminal parent hid active child")
	}
	p.Items[1].State = "failed"
	s = Project(p, now.Add(time.Hour), 15*time.Second, 5*time.Minute)
	if len(s.Items) != 0 || s.Items == nil {
		t.Fatal("expired terminals not removed to empty array")
	}
}
func TestDemoSyntheticAndCoverage(t *testing.T) {
	s := Demo(time.Now())
	if s.Mode != "demo" || len(s.Workspaces) != 1 || len(s.Diagnostics) == 0 {
		t.Fatal("missing synthetic context")
	}
	states := map[string]bool{}
	kinds := map[string]bool{}
	freshness := map[string]bool{}
	attention := map[string]bool{}
	for _, w := range s.Workspaces {
		for _, source := range w.Sources {
			freshness[source.Freshness] = true
			for _, i := range source.Items {
				states[i.State] = true
				kinds[i.Kind] = true
				attention[i.Attention] = true
				if !strings.HasPrefix(i.Name, "Synthetic") {
					t.Fatal("ambiguous demo label")
				}
			}
		}
	}
	for _, k := range []string{"session", "workflow", "agent", "task"} {
		if !kinds[k] {
			t.Fatal("missing demo kind", k)
		}
	}
	for _, k := range []string{"fresh", "stale", "unavailable"} {
		if !freshness[k] {
			t.Fatal("missing demo freshness", k)
		}
	}
	if !states["idle"] || !states["running"] || !attention["user"] || !attention["supervisor"] || !attention["error"] {
		t.Fatal("incomplete demo")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(fixture))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Parse(data)
		if err == nil {
			out, e := json.Marshal(p)
			if e != nil || len(out) > MaxFileBytes {
				t.Fatal("invalid projected output")
			}
		}
	})
}

func TestOptionalTimesDuplicateIDsAndEmptyItems(t *testing.T) {
	for _, field := range []string{"startedAt", "endedAt"} {
		var raw map[string]any
		_ = json.Unmarshal([]byte(fixture), &raw)
		item := raw["items"].([]any)[0].(map[string]any)
		item[field] = "2026-10-09T07:00:00+02:00"
		data, _ := json.Marshal(raw)
		p, err := Parse(data)
		if err != nil {
			t.Fatal(field, err)
		}
		var parsed *time.Time
		if field == "startedAt" {
			parsed = p.Items[0].StartedAt
		} else {
			parsed = p.Items[0].EndedAt
		}
		if parsed == nil || !parsed.Equal(p.ObservedAt) {
			t.Fatal("optional timestamp projection", field)
		}
		for _, bad := range []any{true, 5, "not a time"} {
			item[field] = bad
			data, _ := json.Marshal(raw)
			if _, err := Parse(data); err == nil {
				t.Fatal("invalid optional time", field, bad)
			}
		}
	}
	p, _ := Parse([]byte(fixture))
	p.Items = append(p.Items, p.Items[0])
	data, _ := json.Marshal(p)
	if _, err := Parse(data); err == nil {
		t.Fatal("duplicate item identity accepted")
	}
	p.Items = []Item{}
	data, _ = json.Marshal(p)
	parsed, err := Parse(data)
	if err != nil || parsed.Items == nil || len(parsed.Items) != 0 {
		t.Fatal("empty work must be a valid explicit array")
	}
}

func TestObservationNotWorkTimestampControlsFreshness(t *testing.T) {
	p, _ := Parse([]byte(fixture))
	now := p.ObservedAt.Add(time.Minute)
	p.Items[0].UpdatedAt = now
	s := Project(p, now, 15*time.Second, 5*time.Minute)
	if s.Freshness != "stale" || s.Items[0].State != "idle" {
		t.Fatal("recent work timestamp masked stale observation")
	}
	p.ObservedAt = now
	p.Items[0].UpdatedAt = now.Add(-24 * time.Hour)
	s = Project(p, now, 15*time.Second, 5*time.Minute)
	if s.Freshness != "fresh" || s.Items[0].State != "idle" {
		t.Fatal("quiet work timestamp became agent death")
	}
}
