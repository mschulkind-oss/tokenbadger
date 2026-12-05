package local

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPiBranchSettingsRegression(t *testing.T) {
	d := t.TempDir()
	put(t, d, "pi/agent/sessions/work/session.jsonl", `{"type":"session","id":"s","version":3}
{"type":"thinking_level_change","id":"a","parentId":null,"thinkingLevel":"low"}
{"type":"thinking_level_change","id":"b","parentId":null,"thinkingLevel":"high"}
{"type":"message","id":"answer","parentId":"tool","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","thinkingLevel":"low","model":"m","provider":"p","usage":{"input":1,"output":2}}}
{"type":"custom","id":"tool","parentId":"a","data":"SECRET"}
`)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("rows: %d", len(r.Observations))
	}
	b, _ := json.Marshal(r.Observations[0])
	var v struct {
		Settings struct {
			Level      *string `json:"thinking_level"`
			Provenance string  `json:"provenance"`
		} `json:"requested_settings"`
	}
	json.Unmarshal(b, &v)
	if v.Settings.Level == nil || *v.Settings.Level != "low" || v.Settings.Provenance != "pi_parent_ancestry" {
		t.Fatalf("branch metadata missing: %s", b)
	}
}

func TestPiThinkingAncestryFailuresAndAssertions(t *testing.T) {
	cases := []struct{ name, entries, parent, annotation, level, status, reason, ancestry string }{
		{"root", ``, `null`, ``, "", "unknown", "no_explicit_setting", "complete"},
		{"missing-field", ``, ``, ``, "", "unknown", "missing_parent_field", "gap"},
		{"dangling", ``, `"absent"`, ``, "", "unknown", "dangling_parent", "gap"},
		{"annotation-only", ``, `"absent"`, `,"thinkingLevel":"high"`, "", "unknown", "dangling_parent", "gap"},
		{"invalid-parent", ``, `{"secret":"SECRET"}`, ``, "", "unknown", "invalid_parent", "invalid"},
		{"local-after-gap", `{"type":"thinking_level_change","id":"setting","parentId":"absent","thinkingLevel":"off"}`, `"setting"`, ``, "off", "known", "", "gap"},
		{"invalid-nearest", `{"type":"thinking_level_change","id":"old","parentId":null,"thinkingLevel":"low"}
{"type":"thinking_level_change","id":"setting","parentId":"old","thinkingLevel":"SECRET"}`, `"setting"`, ``, "", "unknown", "invalid_nearest_change", "complete"},
		{"cycle", `{"type":"custom","id":"setting","parentId":"other"}
{"type":"custom","id":"other","parentId":"setting"}`, `"setting"`, ``, "", "unknown", "cycle", "invalid"},
		{"self-cycle", `{"type":"thinking_level_change","id":"setting","parentId":"setting","thinkingLevel":"high"}`, `"setting"`, ``, "", "unknown", "cycle", "invalid"},
		{"duplicate", `{"type":"thinking_level_change","id":"setting","parentId":null,"thinkingLevel":"low"}
{"type":"thinking_level_change","id":"setting","parentId":null,"thinkingLevel":"high"}`, `"setting"`, ``, "", "unknown", "duplicate_entry_id", "invalid"},
		{"conflicting-annotation", `{"type":"thinking_level_change","id":"setting","parentId":null,"thinkingLevel":"low"}`, `"setting"`, `,"thinkingLevel":"high"`, "low", "conflict", "message_ancestry_conflict", "complete"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := ""
			if tc.parent != "" {
				parent = `,"parentId":` + tc.parent
			}
			raw := `{"type":"message","id":"answer"` + parent + `,"message":{"role":"assistant"` + tc.annotation + `}}`
			var lines []json.RawMessage
			for _, line := range strings.Split(tc.entries+"\n"+raw, "\n") {
				if line != "" {
					lines = append(lines, project([]byte(line)))
				}
			}
			tree := newThinkingTree(lines)
			r, a := tree.settings(obj(lines[len(lines)-1]))
			level := ""
			if r.ThinkingLevel != nil {
				level = *r.ThinkingLevel
			}
			reason := ""
			if r.Reason != nil {
				reason = *r.Reason
			}
			if level != tc.level || r.Status != tc.status || reason != tc.reason || r.Ancestry != tc.ancestry {
				t.Fatalf("settings: %+v level=%s reason=%s", r, level, reason)
			}
			if tc.annotation != "" && a.Provenance != "assistant_message" {
				t.Fatalf("annotation: %+v", a)
			}
		})
	}
}

func TestPiSettingsCacheMigrationPrivacyAndWindow(t *testing.T) {
	d := t.TempDir()
	cache := t.TempDir()
	os.Chmod(cache, 0700)
	path := "pi/agent/sessions/work/session.jsonl"
	put(t, d, path, `{"type":"session","version":3,"id":"PRIVATE_SESSION","parentSession":"PRIVATE_PATH"}
{"type":"thinking_level_change","id":"PRIVATE_SETTING","parentId":null,"thinkingLevel":"max","timestamp":"2026-09-19T00:00:00Z"}
{"type":"message","id":"PRIVATE_USER","parentId":"PRIVATE_SETTING","message":{"role":"user","content":"SECRET_BODY"}}
{"type":"message","id":"PRIVATE_ASSISTANT","parentId":"PRIVATE_USER","timestamp":"2026-09-20T00:00:00Z","message":{"role":"assistant","thinkingLevel":"max","model":"m","provider":"p","content":"SECRET_BODY","usage":{"input":1,"output":2}}}
`)
	o := Options{Homes: []Home{{Path: d, Repo: "fixture"}}, NoDefaults: true, CacheDir: cache, Since: time.Date(2026, 9, 20, 0, 0, 0, 0, time.UTC)}
	cold := Scan(o)
	warm := Scan(o)
	o.Revalidate = true
	fresh := Scan(o)
	if len(cold.Observations) != 1 || cold.Observations[0].RequestedSettings.ThinkingLevel == nil || *cold.Observations[0].RequestedSettings.ThinkingLevel != "max" {
		t.Fatalf("cold: %+v", cold.Observations)
	}
	a, _ := json.Marshal(cold.Observations)
	b, _ := json.Marshal(warm.Observations)
	c, _ := json.Marshal(fresh.Observations)
	if string(a) != string(b) || string(a) != string(c) || warm.Collection.PartialsReused != 1 || warm.Collection.Reused != 0 {
		t.Fatal("cache/window parity")
	}
	files, _ := filepath.Glob(filepath.Join(cache, "*.json"))
	// One v8 line cache plus one partial sidecar for the single file.
	if len(files) != 2 {
		t.Fatal("cache not written")
	}
	data, _ := os.ReadFile(files[0])
	for _, secret := range []string{"PRIVATE_", "SECRET_BODY"} {
		if strings.Contains(string(data), secret) || strings.Contains(string(a), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
	var fc fileCache
	json.Unmarshal(data, &fc)
	for _, line := range fc.Lines {
		if string(project(line)) != string(line) {
			t.Fatalf("projection not idempotent: %s => %s", line, project(line))
		}
	}
	fc.Version = 4
	fc.Lines = []json.RawMessage{json.RawMessage(`{"type":"session","id":"old"}`)}
	// Poison the v8 line cache (not the sidecar): remove stored partials
	// so this scan exercises the line-cache version fallback alone.
	for _, f := range files {
		if strings.HasSuffix(f, "-partial.json") {
			os.Remove(f)
			continue
		}
		writeCache(f, fc)
	}
	o.Revalidate = false
	migrated := Scan(o)
	if migrated.Collection.Parsed != 1 || migrated.Collection.PartialsReused != 0 || len(migrated.Observations) != 1 {
		t.Fatal("v4 cache reused")
	}
}

func TestPiUnsupportedSchemaAndDepthBound(t *testing.T) {
	for _, version := range []string{"1", "99"} {
		lines := []json.RawMessage{json.RawMessage(`{"type":"session","version":` + version + `}`), project([]byte(`{"type":"thinking_level_change","id":"s","parentId":null,"thinkingLevel":"high"}`))}
		r := newThinkingTree(lines).resolve(ProtectedIdentity("s"))
		if r.Status != "unknown" || r.Reason == nil || *r.Reason != "unsupported_schema" {
			t.Fatalf("schema: %+v", r)
		}
	}
	tree := newThinkingTree(nil)
	for i := 0; i < 10001; i++ {
		tree.nodes[fmt.Sprint(i)] = thinkingNode{parent: fmt.Sprint(i + 1), parentState: "parent"}
	}
	r := tree.resolve("0")
	if r.Reason == nil || *r.Reason != "resource_bound" {
		t.Fatalf("bound: %+v", r)
	}
}

func TestPiIndependentBranchesReordering(t *testing.T) {
	raw := []string{
		`{"type":"thinking_level_change","id":"a","parentId":null,"thinkingLevel":"low"}`,
		`{"type":"thinking_level_change","id":"b","parentId":null,"thinkingLevel":"high"}`,
		`{"type":"message","id":"user","parentId":"a","message":{"role":"user","content":"SECRET"}}`,
		`{"type":"message","id":"tool","parentId":"b","message":{"role":"toolResult","content":"SECRET"}}`,
		`{"type":"custom","id":"custom","parentId":"user","data":"SECRET"}`,
		`{"type":"message","id":"aa","parentId":"custom","message":{"role":"assistant","thinkingLevel":"low"}}`,
		`{"type":"message","id":"bb","parentId":"tool","message":{"role":"assistant","thinkingLevel":"high"}}`,
	}
	for _, reverse := range []bool{false, true} {
		var lines []json.RawMessage
		for i := range raw {
			j := i
			if reverse {
				j = len(raw) - 1 - i
			}
			lines = append(lines, project([]byte(raw[j])))
		}
		tree := newThinkingTree(lines)
		for _, test := range []struct{ id, level string }{{"aa", "low"}, {"bb", "high"}} {
			r := tree.resolve(ProtectedIdentity(test.id))
			if r.ThinkingLevel == nil || *r.ThinkingLevel != test.level || r.Ancestry != "complete" {
				t.Fatalf("reverse=%v %+v", reverse, r)
			}
		}
	}
}
