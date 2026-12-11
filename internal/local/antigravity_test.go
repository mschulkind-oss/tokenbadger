package local

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const brainMetered = `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:00Z","content":"SECRET"}` + "\n" +
	`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","content":"SECRET","thinking":"SECRET","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n" +
	`not json` + "\n" +
	`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:02:00Z","input_tokens":50,"cache_read_tokens":20,"output_tokens":5}` + "\n"

func brainPath(conversation string) string {
	return filepath.Join("gemini", "antigravity-cli", "brain", conversation, ".system_generated", "logs", "transcript.jsonl")
}

func TestGeminiBrainMeteredSessionSums(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-1"), brainMetered)
	// transcript_full mirrors transcript.jsonl; it must not double-count.
	put(t, d, filepath.Join("gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs", "transcript_full.jsonl"), brainMetered)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	x := r.Observations[0]
	if x.Agent != "gemini" || x.Grain != "session" || x.Model != "unknown" || x.Provider != "unknown" || x.ID != "conv-1" {
		t.Fatalf("identity: %+v", x)
	}
	if *x.Tokens.Input.Value != 150 || *x.Tokens.CacheRead.Value != 60 || *x.Tokens.Output.Value != 15 {
		t.Fatalf("sums: %+v", x.Tokens)
	}
	// input_tokens is the uncached prompt and cache_read_tokens the cached
	// prefix, so Total is their sum plus output (150+60+15).
	if x.Tokens.Total.Value == nil || *x.Tokens.Total.Value != 225 {
		t.Fatalf("total: %+v", x.Tokens.Total)
	}
	if *x.Steps != 3 || *x.MeteredResponses != 2 {
		t.Fatalf("steps/metered: %v/%v", x.Steps, x.MeteredResponses)
	}
	if x.Time.Format("2006-01-02T15:04:05Z") != "2026-09-20T00:02:00Z" {
		t.Fatalf("time: %v", x.Time)
	}
	var cov *Coverage
	for i := range r.Coverage {
		if r.Coverage[i].Agent == "gemini" {
			cov = &r.Coverage[i]
		}
	}
	if cov == nil || cov.Units != 1 || cov.Files != 1 || cov.First == nil || cov.Last == nil {
		t.Fatalf("coverage: %+v", cov)
	}
	// Malformed line was skipped (parse_failure) without failing the file.
	codes := map[string]bool{}
	for _, w := range r.Warnings {
		codes[w.Code] = true
	}
	if !codes["parse_failure"] {
		t.Fatalf("warnings: %+v", r.Warnings)
	}
	if codes["cache_read_containment_unverified"] {
		t.Fatalf("containment is verified; stale warning: %+v", r.Warnings)
	}
	if codes["tokens_unavailable"] || codes["unsupported_store"] {
		t.Fatalf("parsed store mislabelled: %+v", r.Warnings)
	}
}

func TestGeminiBrainUnmeteredSessionTokensUnknown(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-2"), `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:00Z","content":"SECRET"}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	x := r.Observations[0]
	if x.Tokens.Input.Value != nil || x.Tokens.CacheRead.Value != nil || x.Tokens.Output.Value != nil {
		t.Fatalf("unmetered tokens must be unknown, not zero: %+v", x.Tokens)
	}
	if *x.Steps != 1 || *x.MeteredResponses != 0 {
		t.Fatalf("steps/metered: %v/%v", x.Steps, x.MeteredResponses)
	}
}

func TestGeminiBrainUnparseableStoreStaysUnsupported(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-3"), "not json\n")
	r := run(d)
	if len(r.Observations) != 0 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	codes := map[string]bool{}
	for _, w := range r.Warnings {
		codes[w.Code] = true
	}
	if !codes["unsupported_store"] || !codes["tokens_unavailable"] {
		t.Fatalf("warnings: %+v", r.Warnings)
	}
	for _, c := range r.Coverage {
		if c.Agent == "gemini" && c.Status != "unsupported" {
			t.Fatalf("coverage: %+v", c)
		}
	}
}

func brainFullPath(conversation string) string {
	return filepath.Join("gemini", "antigravity-cli", "brain", conversation, ".system_generated", "logs", "transcript_full.jsonl")
}

func scanWindow(root string, since, asOf time.Time) Result {
	return Scan(Options{NoDefaults: true, Homes: []Home{{Path: root, Repo: "projects/sample", Label: "fixture", Explicit: true}}, Since: since, AsOf: asOf})
}

func warningCodes(r Result) map[string]bool {
	codes := map[string]bool{}
	for _, w := range r.Warnings {
		codes[w.Code] = true
	}
	return codes
}

func geminiCoverage(t *testing.T, r Result) *Coverage {
	t.Helper()
	for i := range r.Coverage {
		if r.Coverage[i].Agent == "gemini" {
			return &r.Coverage[i]
		}
	}
	t.Fatalf("no gemini coverage: %+v", r.Coverage)
	return nil
}

func TestGeminiBrainCorruptCanonicalFallsBackToFull(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-corrupt"), "not json\n")
	put(t, d, brainFullPath("conv-corrupt"), brainMetered)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	x := r.Observations[0]
	if *x.Tokens.Input.Value != 150 || *x.Tokens.CacheRead.Value != 60 || *x.Tokens.Output.Value != 15 || *x.MeteredResponses != 2 {
		t.Fatalf("fallback sums: %+v", x)
	}
}

func TestGeminiBrainMalformedOnlyCanonicalFallsBackToFull(t *testing.T) {
	d := t.TempDir()
	canonical := `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:00Z"}` + "\n" + `{"step_index":1,"input_tokens":999,` + "\n"
	put(t, d, brainPath("conv-partial"), canonical)
	put(t, d, brainFullPath("conv-partial"), brainMetered)
	r := run(d)
	if len(r.Observations) != 1 || *r.Observations[0].Tokens.Input.Value != 150 || *r.Observations[0].MeteredResponses != 2 {
		t.Fatalf("fallback observations: %+v", r.Observations)
	}
}

func TestGeminiBrainMissingCreatedAtRejected(t *testing.T) {
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n"
	for _, since := range []time.Time{{}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)} {
		d := t.TempDir()
		put(t, d, brainPath("conv-undated"), data)
		r := scanWindow(d, since, time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
		if len(r.Observations) != 0 {
			t.Fatalf("since=%v observations: %+v", since, r.Observations)
		}
		if !warningCodes(r)["missing_identity_or_usage"] {
			t.Fatalf("since=%v warnings: %+v", since, r.Warnings)
		}
		if cov := geminiCoverage(t, r); cov.Rejected != 1 {
			t.Fatalf("since=%v coverage: %+v", since, cov)
		}
		// The only session parsed but was dating-rejected: the store
		// must not be labelled unsupported purely for that.
		cov := geminiCoverage(t, r)
		codes := warningCodes(r)
		if cov.Status == "unsupported" || codes["unsupported_store"] || codes["tokens_unavailable"] {
			t.Fatalf("since=%v rejected-only store mislabelled: coverage=%+v warnings=%+v", since, cov, r.Warnings)
		}
	}
}

func TestGeminiBrainUndatedUnmeteredRejected(t *testing.T) {
	data := `{"step_index":0,"type":"USER_INPUT","status":"DONE"}` + "\n"
	windows := []struct {
		name        string
		since, asOf time.Time
	}{
		{"since2027", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Time{}},
		{"asOf2020", time.Time{}, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, w := range windows {
		d := t.TempDir()
		put(t, d, brainPath("conv-undated-unmetered"), data)
		r := scanWindow(d, w.since, w.asOf)
		if len(r.Observations) != 0 {
			t.Fatalf("%s observations: %+v", w.name, r.Observations)
		}
		if !warningCodes(r)["missing_identity_or_usage"] {
			t.Fatalf("%s warnings: %+v", w.name, r.Warnings)
		}
		if cov := geminiCoverage(t, r); cov.Rejected != 1 || cov.Status == "unsupported" {
			t.Fatalf("%s coverage: %+v", w.name, cov)
		}
	}
}

func TestGeminiBrainUnterminatedFinalLineCountsMalformed(t *testing.T) {
	d := t.TempDir()
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:00:00Z","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":50,"cache_read_tokens":20,"output_tokens":5}`
	put(t, d, brainPath("conv-unterminated"), data)
	r := run(d)
	if len(r.Observations) != 1 || *r.Observations[0].Tokens.Input.Value != 100 || *r.Observations[0].Steps != 1 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	if !warningCodes(r)["parse_failure"] {
		t.Fatalf("warnings: %+v", r.Warnings)
	}
}

func TestGeminiBrainWindowFilteredStoreNotUnsupported(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-window"), brainMetered)
	r := scanWindow(d, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC))
	if len(r.Observations) != 0 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	cov := geminiCoverage(t, r)
	if cov.Status == "unsupported" || cov.Units != 0 {
		t.Fatalf("coverage: %+v", cov)
	}
	codes := warningCodes(r)
	if codes["unsupported_store"] || codes["tokens_unavailable"] {
		t.Fatalf("warnings: %+v", r.Warnings)
	}
}

func TestGeminiBrainOversizedLineSkipped(t *testing.T) {
	d := t.TempDir()
	oversized := strings.Repeat("x", maxLine+1)
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:00:00Z","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n" + oversized + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":50,"cache_read_tokens":20,"output_tokens":5}` + "\n"
	put(t, d, brainPath("conv-oversized"), data)
	r := run(d)
	if len(r.Observations) != 1 || *r.Observations[0].Tokens.Input.Value != 150 || *r.Observations[0].MeteredResponses != 2 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	if !warningCodes(r)["parse_failure"] {
		t.Fatalf("warnings: %+v", r.Warnings)
	}
}

func TestGeminiBrainCRLF(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-crlf"), strings.ReplaceAll(brainMetered, "\n", "\r\n"))
	r := run(d)
	if len(r.Observations) != 1 || *r.Observations[0].Tokens.Input.Value != 150 || *r.Observations[0].Tokens.Output.Value != 15 {
		t.Fatalf("observations: %+v", r.Observations)
	}
}

func TestGeminiBrainPartialFieldMeteredLines(t *testing.T) {
	d := t.TempDir()
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:00:00Z","input_tokens":100,"output_tokens":10}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":50}` + "\n"
	put(t, d, brainPath("conv-fields"), data)
	r := run(d)
	if len(r.Observations) != 1 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	x := r.Observations[0]
	// Input was on every metered line; output/cache were not, so only input is summed.
	if *x.Tokens.Input.Value != 150 || x.Tokens.Output.Value != nil || x.Tokens.CacheRead.Value != nil || *x.MeteredResponses != 2 {
		t.Fatalf("tokens: %+v", x)
	}
}

func TestParseBrainTranscriptFullOnly(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "transcript_full.jsonl")
	put(t, d, "transcript_full.jsonl", brainMetered)
	s, ok := parseBrainTranscript(p, "conv-9", unknownModel, "")
	if !ok || s.Metered != 2 || *s.Input != 150 || s.Malformed != 1 {
		t.Fatalf("full-only parse: %+v ok=%v", s, ok)
	}
}

// A session that switches models mid-conversation must attribute each metered
// step to the model that was active when it ran: the initial model is
// unknownModel without positive per-session evidence, and a USER_INPUT "Model
// Selection ... to <label>." line switches it for the steps that follow.
func TestGeminiBrainModelSwitchAttributesPerModel(t *testing.T) {
	d := t.TempDir()
	data := `{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:00Z","content":"SECRET"}` + "\n" +
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":100,"cache_read_tokens":40,"output_tokens":10}` + "\n" +
		`{"step_index":2,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:02:00Z","content":"` + "`Model Selection`" + ` from Gemini 3.8 Flash (Medium) to Gemini 4 Argon (Medium). No need to comment"}` + "\n" +
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:03:00Z","input_tokens":50,"cache_read_tokens":20,"output_tokens":5}` + "\n"
	put(t, d, brainPath("conv-switch"), data)
	r := run(d)
	if len(r.Observations) != 2 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	byModel := map[string]Observation{}
	for _, x := range r.Observations {
		byModel[x.Model] = x
		if x.Session != "conv-switch" {
			t.Fatalf("session identity: %+v", x)
		}
	}
	initial, ok := byModel[unknownModel]
	if !ok {
		t.Fatalf("no unknown initial segment: %+v", r.Observations)
	}
	if *initial.Tokens.Input.Value != 100 || *initial.Tokens.CacheRead.Value != 40 || *initial.Tokens.Output.Value != 10 || *initial.Steps != 2 || *initial.MeteredResponses != 1 {
		t.Fatalf("initial segment: %+v", initial)
	}
	argon, ok := byModel["Gemini 4 Argon"]
	if !ok {
		t.Fatalf("no argon segment: %+v", r.Observations)
	}
	if *argon.Tokens.Input.Value != 50 || *argon.Tokens.CacheRead.Value != 20 || *argon.Tokens.Output.Value != 5 || *argon.Steps != 2 || *argon.MeteredResponses != 1 {
		t.Fatalf("argon segment: %+v", argon)
	}
	if initial.ID == argon.ID {
		t.Fatalf("segments must have distinct request keys: %q", initial.ID)
	}
	// The reasoning level is split off the label, not folded into it.
	if len(r.AntigravitySegments) != 2 || r.AntigravitySegments[0].ReasoningLevel != "" || r.AntigravitySegments[1].ReasoningLevel != "Medium" {
		t.Fatalf("segments: %+v", r.AntigravitySegments)
	}
}

// A model-switch line whose target carries a dot in its version ("Gemini 3.8
// Flash") must not be truncated at that dot: the sentence period ends the
// label, not the first '.' in it.
func TestModelSelectionKeepsVersionDot(t *testing.T) {
	d := t.TempDir()
	data := `{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":100,"output_tokens":10}` + "\n" +
		`{"step_index":2,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:02:00Z","content":"Model Selection from Gemini 4 Argon (Medium) to Gemini 3.8 Flash (High). No need to comment"}` + "\n" +
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:03:00Z","input_tokens":50,"output_tokens":5}` + "\n"
	put(t, d, brainPath("conv-dot"), data)
	r := run(d)
	byModel := map[string]Observation{}
	for _, x := range r.Observations {
		byModel[x.Model] = x
	}
	if _, ok := byModel[unknownModel]; !ok {
		t.Fatalf("expected unknown initial segment before Model Selection: %+v", r.Observations)
	}
	if _, ok := byModel["Gemini 3.8 Flash"]; !ok {
		t.Fatalf("version dot truncated: %+v", r.Observations)
	}
	level := ""
	for _, seg := range r.AntigravitySegments {
		if seg.Model == "Gemini 3.8 Flash" {
			level = seg.ReasoningLevel
		}
	}
	if level != "High" {
		t.Fatalf("level: %q in %+v", level, r.AntigravitySegments)
	}
}

// A home without settings.json keeps the initial model unknown; a transcript
// model-selection line still switches it.
func TestGeminiBrainModelSelectionWithoutSettings(t *testing.T) {
	d := t.TempDir()
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:00:00Z"}` + "\n" +
		`{"step_index":1,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:00:30Z","content":"Model Selection from None to Gemini 4 Argon (High)."}` + "\n" +
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":7}` + "\n"
	put(t, d, brainPath("conv-none"), data)
	r := run(d)
	if len(r.Observations) != 2 {
		t.Fatalf("observations: %+v", r.Observations)
	}
	if r.Observations[0].Model != unknownModel || r.Observations[1].Model != "Gemini 4 Argon" {
		t.Fatalf("models: %+v", r.Observations)
	}
	if r.Observations[0].Tokens.Input.Value != nil || *r.Observations[1].Tokens.Input.Value != 7 {
		t.Fatalf("tokens: %+v", r.Observations)
	}
}

func TestGeminiBrainHistoryWorkspaceAttribution(t *testing.T) {
	d := t.TempDir()
	put(t, d, "gemini/antigravity-cli/history.jsonl",
		`{"display":"secret prompt","timestamp":1784687598978,"workspace":"/home/user/code/alpha","conversationId":"conv-alpha"}`+"\n"+
			`{"display":"another prompt","timestamp":1784687600000,"workspace":"/home/user/projects/beta","conversationId":"conv-beta"}`+"\n")
	put(t, d, brainPath("conv-alpha"),
		`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Repo != "code/alpha" {
		t.Fatalf("expected repo code/alpha on observation, got %+v", r.Observations)
	}
	if len(r.AntigravitySegments) != 1 || r.AntigravitySegments[0].Repo != "code/alpha" {
		t.Fatalf("expected repo code/alpha on segment, got %+v", r.AntigravitySegments)
	}
}

func TestGeminiBrainHistoryContainerWorkspaceFallsBackToHomeRepo(t *testing.T) {
	d := t.TempDir()
	put(t, d, "gemini/antigravity-cli/history.jsonl",
		`{"display":"prompt","timestamp":1784687598978,"workspace":"/workspace","conversationId":"conv-jail"}`+"\n")
	put(t, d, brainPath("conv-jail"),
		`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Repo != "projects/sample" {
		t.Fatalf("expected fallback repo projects/sample, got %+v", r.Observations)
	}
}

func TestGeminiBrainHistoryWorkspacePreservesRawPath(t *testing.T) {
	d := t.TempDir()
	put(t, d, "gemini/antigravity-cli/history.jsonl",
		`{"display":"p1","timestamp":1784687598978,"workspace":"/home/user/code/alpha/","conversationId":"conv-a1"}`+"\n"+
			`{"display":"p2","timestamp":1784687599000,"workspace":"/home/user/code/alpha/worktrees/feat","conversationId":"conv-a2"}`+"\n"+
			`{"display":"p3","timestamp":1784687600000,"workspace":"/workspace","conversationId":"conv-jail"}`+"\n")
	for _, id := range []string{"conv-a1", "conv-a2", "conv-jail"} {
		put(t, d, brainPath(id),
			`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	}
	r := run(d)
	bySession := map[string]AntigravitySegment{}
	for _, seg := range r.AntigravitySegments {
		bySession[seg.Session] = seg
	}
	if got := bySession["conv-a1"]; got.Workspace != "/home/user/code/alpha" || got.Repo != "code/alpha" {
		t.Fatalf("conv-a1: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
	if got := bySession["conv-a2"]; got.Workspace != "/home/user/code/alpha/worktrees/feat" || got.Repo != "code/alpha" {
		t.Fatalf("conv-a2: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
	if got := bySession["conv-jail"]; got.Workspace != "" || got.Repo != "projects/sample" {
		t.Fatalf("conv-jail: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
}

func TestGeminiBrainIgnoresSettingsJSON(t *testing.T) {
	d := t.TempDir()
	put(t, d, filepath.Join("gemini", "antigravity-cli", "settings.json"), `{"model":"Gemini 4 Hydrogen (Medium)"}`)
	put(t, d, brainPath("conv-no-sel"),
		`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Model != unknownModel {
		t.Fatalf("expected unknown model when settings.json is present, got %+v", r.Observations)
	}
	if len(r.AntigravitySegments) != 1 || r.AntigravitySegments[0].Model != unknownModel || r.AntigravitySegments[0].ReasoningLevel != "" {
		t.Fatalf("expected unknown segment without level, got %+v", r.AntigravitySegments)
	}
}

func TestGeminiBrainScansAntigravityRootAndReportsRoots(t *testing.T) {
	t.Run("antigravity_only_under_gemini", func(t *testing.T) {
		d := t.TempDir()
		put(t, d, filepath.Join("gemini", "antigravity", "brain", "conv-agy", ".system_generated", "logs", "transcript.jsonl"), brainMetered)
		r := run(d)
		if len(r.Observations) != 1 || r.Observations[0].ID != "conv-agy" {
			t.Fatalf("observations: %+v", r.Observations)
		}
		cov := geminiCoverage(t, r)
		if cov.Status != "partial" || cov.Units != 1 || cov.Files != 1 {
			t.Fatalf("coverage counts: %+v", cov)
		}
		wantScanned := []string{"fixture/gemini/antigravity/brain"}
		wantAbsent := []string{"fixture/gemini/antigravity-cli/brain"}
		if !reflect.DeepEqual(cov.ScannedRoots, wantScanned) || !reflect.DeepEqual(cov.AbsentRoots, wantAbsent) {
			t.Fatalf("roots: scanned=%v absent=%v, want scanned=%v absent=%v", cov.ScannedRoots, cov.AbsentRoots, wantScanned, wantAbsent)
		}
	})

	t.Run("antigravity_only_under_dotgemini", func(t *testing.T) {
		d := t.TempDir()
		put(t, d, filepath.Join(".gemini", "antigravity", "brain", "conv-dot", ".system_generated", "logs", "transcript.jsonl"), brainMetered)
		r := run(d)
		if len(r.Observations) != 1 || r.Observations[0].ID != "conv-dot" {
			t.Fatalf("observations: %+v", r.Observations)
		}
		cov := geminiCoverage(t, r)
		wantScanned := []string{"fixture/.gemini/antigravity/brain"}
		wantAbsent := []string{"fixture/.gemini/antigravity-cli/brain"}
		if !reflect.DeepEqual(cov.ScannedRoots, wantScanned) || !reflect.DeepEqual(cov.AbsentRoots, wantAbsent) {
			t.Fatalf("roots: scanned=%v absent=%v, want scanned=%v absent=%v", cov.ScannedRoots, cov.AbsentRoots, wantScanned, wantAbsent)
		}
	})

	t.Run("both_roots_absent", func(t *testing.T) {
		d := t.TempDir()
		put(t, d, filepath.Join("gemini", "settings.json"), `{"model":"Gemini 4 Hydrogen (Medium)"}`)
		r := run(d)
		cov := geminiCoverage(t, r)
		wantAbsent := []string{"fixture/gemini/antigravity-cli/brain", "fixture/gemini/antigravity/brain"}
		if len(cov.ScannedRoots) != 0 || !reflect.DeepEqual(cov.AbsentRoots, wantAbsent) {
			t.Fatalf("roots: scanned=%v absent=%v, want empty scanned and absent=%v", cov.ScannedRoots, cov.AbsentRoots, wantAbsent)
		}
	})
}

func TestGeminiBrainDeduplicatesAcrossBothRoots(t *testing.T) {
	d := t.TempDir()
	put(t, d, brainPath("conv-shared"), brainMetered)
	put(t, d, filepath.Join("gemini", "antigravity", "brain", "conv-shared", ".system_generated", "logs", "transcript.jsonl"), brainMetered)
	put(t, d, filepath.Join("gemini", "antigravity", "brain", "conv-only-agy", ".system_generated", "logs", "transcript.jsonl"), brainMetered)
	r := run(d)
	if len(r.Observations) != 2 {
		t.Fatalf("expected 2 deduplicated observations, got %d: %+v", len(r.Observations), r.Observations)
	}
	if len(r.AntigravitySegments) != 2 {
		t.Fatalf("expected 2 deduplicated segments, got %d: %+v", len(r.AntigravitySegments), r.AntigravitySegments)
	}
	cov := geminiCoverage(t, r)
	if cov.Status != "partial" || cov.Units != 2 || cov.Files != 2 || cov.Read != 2 {
		t.Fatalf("coverage counts: %+v", cov)
	}
	wantScanned := []string{"fixture/gemini/antigravity-cli/brain", "fixture/gemini/antigravity/brain"}
	if !reflect.DeepEqual(cov.ScannedRoots, wantScanned) || len(cov.AbsentRoots) != 0 {
		t.Fatalf("roots: scanned=%v absent=%v", cov.ScannedRoots, cov.AbsentRoots)
	}
}

func TestGeminiBrainAntigravityHistoryWorkspaces(t *testing.T) {
	d := t.TempDir()
	put(t, d, filepath.Join("gemini", "antigravity", "history.jsonl"),
		`{"display":"secret prompt","timestamp":1784687598978,"workspace":"/home/user/code/beta","conversationId":"conv-agy"}`+"\n")
	put(t, d, filepath.Join("gemini", "antigravity", "brain", "conv-agy", ".system_generated", "logs", "transcript.jsonl"),
		`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	r := run(d)
	if len(r.Observations) != 1 || r.Observations[0].Repo != "code/beta" {
		t.Fatalf("expected repo code/beta on observation, got %+v", r.Observations)
	}
	if len(r.AntigravitySegments) != 1 || r.AntigravitySegments[0].Repo != "code/beta" {
		t.Fatalf("expected repo code/beta on segment, got %+v", r.AntigravitySegments)
	}
}

func TestGeminiBrainScanLabelsDoNotLeakHostPath(t *testing.T) {
	d := t.TempDir()
	put(t, d, filepath.Join(".gemini", "antigravity", "brain", "sensitive-conv", ".system_generated", "logs", "transcript.jsonl"), brainMetered)
	first, err := json.Marshal(run(d))
	if err != nil {
		t.Fatalf("marshal first: %v", err)
	}
	second, err := json.Marshal(run(d))
	if err != nil {
		t.Fatalf("marshal second: %v", err)
	}
	if string(first) != string(second) {
		t.Fatalf("unstable JSON output")
	}
	if strings.Contains(string(first), d) {
		t.Fatalf("leaked host filesystem path %q in output: %s", d, first)
	}
}

func TestGeminiBrainStatuslineAttributionJoin(t *testing.T) {
	d := t.TempDir()
	slPath := filepath.Join(d, "statusline.jsonl")
	sl := `{"received_at":"2026-09-20T00:00:30Z","payload":{"conversation_id":"conv-sl","model":{"id":"Gemini 3.8 Flash (Low)"}}}` + "\n"
	if err := os.WriteFile(slPath, []byte(sl), 0600); err != nil {
		t.Fatal(err)
	}
	put(t, d, filepath.Join("gemini", "antigravity-cli", "settings.json"), `{"model":"Gemini 4 Hydrogen (Medium)"}`)
	data := `{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":100,"output_tokens":10}` + "\n" +
		`{"step_index":1,"type":"USER_INPUT","status":"DONE","created_at":"2026-09-20T00:02:00Z","content":"Model Selection from Gemini 3.8 Flash (Low) to Gemini 4 Argon (High)."}` + "\n" +
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:03:00Z","input_tokens":50,"output_tokens":5}` + "\n"
	put(t, d, brainPath("conv-sl"), data)

	r := Scan(Options{
		NoDefaults:        true,
		Homes:             []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}},
		AsOf:              time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
		AGYStatuslinePath: slPath,
	})
	if len(r.Observations) != 2 || r.Observations[0].Model != "Gemini 3.8 Flash" || r.Observations[1].Model != "Gemini 4 Argon" {
		t.Fatalf("statusline + switch attribution: %+v", r.Observations)
	}
	if r.AntigravitySegments[0].ReasoningLevel != "Low" || r.AntigravitySegments[1].ReasoningLevel != "High" {
		t.Fatalf("levels: %+v", r.AntigravitySegments)
	}

	missing := Scan(Options{
		NoDefaults:        true,
		Homes:             []Home{{Path: d, Repo: "projects/sample", Label: "fixture", Explicit: true}},
		AsOf:              time.Date(2026, 9, 25, 0, 0, 0, 0, time.UTC),
		AGYStatuslinePath: filepath.Join(d, "missing.jsonl"),
	})
	if len(missing.Observations) != 2 || missing.Observations[0].Model != unknownModel {
		t.Fatalf("missing statusline should degrade to unknown: %+v", missing.Observations)
	}
	foundWarn := false
	for _, w := range missing.Warnings {
		if w.Code == "source_failure" && w.Source == "agy-statusline" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected source_failure warning for missing statusline, got %+v", missing.Warnings)
	}
}
