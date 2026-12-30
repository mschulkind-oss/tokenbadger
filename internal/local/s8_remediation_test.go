package local

import (
	"path/filepath"
	"testing"
	"time"
)

func int64Ptr(v int64) *int64 { return &v }

func TestAddTokenConflictUpdatesCoverageAndDisambiguates(t *testing.T) {
	seen := map[string]Observation{}
	gen := map[string][]string{}
	cov := Coverage{}
	res := Result{}
	warn := func(string, string) {}
	h := Home{Label: "h", Repo: "repo"}
	t0 := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)

	mk := func(tm time.Time, out int64) Observation {
		return Observation{
			Agent:    "codex",
			ID:       "resp-1",
			Time:     tm,
			Model:    "gpt-5",
			Provider: "openai",
			Tokens: Tokens{
				Input:  observed(int64Ptr(10)),
				Output: observed(&out),
				Total:  observed(int64Ptr(10 + out)),
			},
		}
	}

	add(mk(t0, 5), h, "file.jsonl", &cov, &res, seen, gen, warn, time.Time{})
	add(mk(t1, 6), h, "file.jsonl", &cov, &res, seen, gen, warn, time.Time{})
	add(mk(t2, 7), h, "file.jsonl", &cov, &res, seen, gen, warn, time.Time{})

	if len(seen) != 3 {
		t.Fatalf("expected 3 distinct entries in seen, got %d (%+v)", len(seen), seen)
	}
	if cov.Units != 3 {
		t.Fatalf("expected Coverage.Units == 3, got %d", cov.Units)
	}
	if cov.Last == nil || !cov.Last.Equal(t2) {
		t.Fatalf("expected Coverage.Last == %v, got %v", t2, cov.Last)
	}
}

func TestReconcileWorkflowsPreservesTerminalDispositions(t *testing.T) {
	t0 := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	asOf := t0.Add(-time.Minute)
	tok := Tokens{
		Input:      observed(int64Ptr(10)),
		Output:     observed(int64Ptr(5)),
		CacheRead:  observed(int64Ptr(0)),
		CacheWrite: observed(int64Ptr(0)),
		Total:      observed(int64Ptr(15)),
	}
	r := Result{
		Observations: []Observation{
			{Agent: "pi", Session: "s1", Tokens: tok},
			{Agent: "pi", Session: "s2", Tokens: tok},
			{Agent: "pi", Session: "s3", Tokens: tok},
			{Agent: "pi", Session: "s4", Tokens: tok},
		},
		WorkflowAgents: []WorkflowAgent{
			{AgentKey: "k1", CallKey: "c1", Session: "s1", Status: "done", Disposition: "included", Tokens: tok, ObservedAt: t0},
			{AgentKey: "k2", CallKey: "c2", Session: "s2", Status: "done", Disposition: "usage_unavailable", Tokens: Tokens{}, ObservedAt: t0.Add(-2 * time.Minute)},
			{AgentKey: "k3a", CallKey: "c3", Session: "s3", Status: "done", Disposition: "included", Tokens: tok, ObservedAt: t0.Add(-2 * time.Minute)},
			{AgentKey: "k3b", CallKey: "c3", Session: "s3", Status: "done", Disposition: "included", Tokens: Tokens{Input: observed(int64Ptr(99)), Output: observed(int64Ptr(5)), CacheRead: observed(int64Ptr(0)), CacheWrite: observed(int64Ptr(0))}, ObservedAt: t0.Add(-2 * time.Minute)},
			{AgentKey: "k4", CallKey: "c4", Session: "s4", Status: "done", Disposition: "included", Tokens: tok, ObservedAt: t0.Add(-2 * time.Minute)},
		},
	}
	reconcileWorkflows(&r, func(string, string) {}, Options{AsOf: asOf})

	got := map[string]string{}
	for _, a := range r.WorkflowAgents {
		got[a.AgentKey] = a.Disposition
	}
	if got["k1"] != "historical_unavailable" {
		t.Fatalf("expected k1 historical_unavailable, got %q", got["k1"])
	}
	if got["k2"] != "usage_unavailable" {
		t.Fatalf("expected k2 usage_unavailable, got %q", got["k2"])
	}
	if got["k3a"] != "ambiguous_call_overlap" || got["k3b"] != "ambiguous_call_overlap" {
		t.Fatalf("expected k3a/k3b ambiguous_call_overlap, got %q / %q", got["k3a"], got["k3b"])
	}
	if got["k4"] != "raw_cross_check" {
		t.Fatalf("expected k4 raw_cross_check, got %q", got["k4"])
	}
}

func TestAntigravityHistoryWorkspacesDirectRoots(t *testing.T) {
	base := t.TempDir()
	agCLI := filepath.Join(base, "antigravity-cli")
	brain := filepath.Join(agCLI, "brain")
	put(t, agCLI, "history.jsonl", `{"conversationId":"conv-1","workspace":"/home/user/repo-one"}`+"\n")
	put(t, brain, "conv-1/.system_generated/logs/transcript.jsonl", `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T10:00:00Z","input_tokens":10,"output_tokens":5}`+"\n")

	for _, root := range []string{agCLI, brain} {
		meta := antigravityHistoryWorkspaces(root)
		if got := meta["conv-1"].Repo; got != "repo-one" {
			t.Fatalf("root %s: expected Repo=repo-one, got %q (%+v)", root, got, meta)
		}
	}
}

func TestReconcileSDKTwoConflictingOpenSnapshots(t *testing.T) {
	t0 := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)
	mono := 100.0
	r := Result{
		SDKObservations: []SDKObservation{
			{
				Key:                  "k1",
				Time:                 t0,
				StartedAtMonotonicMS: &mono,
				Provider:             "openai",
				Model:                "gpt-5",
				Pairing:              "open",
				Outcome:              "ok",
				Disposition:          "included",
			},
			{
				Key:                  "k1",
				Time:                 t0,
				StartedAtMonotonicMS: &mono,
				Provider:             "openai",
				Model:                "gpt-5",
				Pairing:              "open",
				Outcome:              "error",
				ReturnedModel:        "gpt-5-mini",
				Disposition:          "included",
			},
		},
	}
	var warnings []string
	reconcileSDK(&r, Options{}, func(code, _ string) { warnings = append(warnings, code) })

	if len(r.SDKObservations) != 1 {
		t.Fatalf("expected 1 SDKObservation, got %d", len(r.SDKObservations))
	}
	if r.SDKObservations[0].Pairing != "conflict" || r.SDKObservations[0].Disposition != "excluded_conflict" {
		t.Fatalf("expected conflict / excluded_conflict, got %q / %q", r.SDKObservations[0].Pairing, r.SDKObservations[0].Disposition)
	}
	if len(warnings) == 0 || warnings[0] != "sdk_identity_conflict" {
		t.Fatalf("expected sdk_identity_conflict warning, got %v", warnings)
	}
}

func TestCopilotModelChangeBeforeShutdownlessFallback(t *testing.T) {
	d := t.TempDir()
	line := `{"type":"session.start","timestamp":"2026-09-20T00:00:00Z","data":{"selectedModel":"claude-sonnet-4"}}` + "\n" +
		`{"type":"assistant.message","timestamp":"2026-09-20T00:01:00Z","data":{"outputTokens":10}}` + "\n" +
		`{"type":"session.compaction_complete","timestamp":"2026-09-20T00:02:00Z","data":{"compactionTokensUsed":{"input":100,"output":20,"cachedInput":50}}}` + "\n" +
		`{"type":"session.model_change","timestamp":"2026-09-20T00:03:00Z","data":{"newModel":"claude-opus-4.6"}}` + "\n" +
		`{"type":"assistant.message","timestamp":"2026-09-20T00:04:00Z","data":{"outputTokens":7}}` + "\n"
	put(t, d, "copilot/session-state/abc/events.jsonl", line)
	r := run(d)

	byModel := map[string]int64{}
	for _, o := range r.Observations {
		if o.Tokens.Output.Value != nil {
			byModel[o.Model] += *o.Tokens.Output.Value
		}
	}
	if byModel["claude-sonnet-4"] != 30 {
		t.Fatalf("expected claude-sonnet-4 output=30 (10 msg + 20 compaction), got %d (%+v)", byModel["claude-sonnet-4"], r.Observations)
	}
	if byModel["claude-opus-4.6"] != 7 {
		t.Fatalf("expected claude-opus-4.6 output=7, got %d (%+v)", byModel["claude-opus-4.6"], r.Observations)
	}
}
