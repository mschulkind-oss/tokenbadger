package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// All fixtures are invented synthetic payloads; no real payload data.

func envelope(receivedAt, payload string) string {
	b, _ := json.Marshal(map[string]json.RawMessage{
		"received_at": json.RawMessage(`"` + receivedAt + `"`),
		"payload":     json.RawMessage(payload),
	})
	return string(b)
}

func TestAGYStatuslineQuotaExtractionPerModelID(t *testing.T) {
	line := envelope("2026-10-16T10:00:00Z", `{
		"model": {"id": "invented-model-x", "display_name": "Invented X"},
		"quota": {
			"bucket-a": {"remaining_fraction": 0.8, "reset_time": "2026-10-16T12:00:00Z", "reset_in_seconds": 3600},
			"bucket-b": {"remaining_fraction": 0.5, "reset_in_seconds": 90000}
		},
		"conversation_id": "conv-1", "plan_tier": "invented-tier", "version": "0.0-test"
	}`)
	res := Ingest(strings.NewReader(line + "\n"))
	if res.Grain != "agy-statusline" || len(res.QuotaEdges) != 2 {
		t.Fatalf("grain/observations: %+v", res)
	}
	byBucket := map[string]QuotaEdge{}
	for _, o := range res.QuotaEdges {
		byBucket[o.Bucket] = o
		if o.ModelID != "invented-model-x" || o.Provenance != "statusline-observed" || o.Grain != Grain {
			t.Fatalf("raw model.id / provenance not preserved: %+v", o)
		}
	}
	if a := byBucket["bucket-a"]; a.RemainingFraction == nil || *a.RemainingFraction != 0.8 || a.Window != "5h" || !strings.Contains(a.WindowProvenance, "reset_in_seconds") {
		t.Fatalf("bucket-a: %+v", a)
	}
	if b := byBucket["bucket-b"]; b.Window != "weekly" {
		t.Fatalf("bucket-b window: %+v", b)
	}
}

func TestAGYStatuslineResetBoundaryFractionJumpNoNegativeBurn(t *testing.T) {
	// Fraction jumps UP across a reset boundary. Observations are
	// recorded as observed; nothing derives a (negative) burn from them.
	in := envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":0.05,"reset_in_seconds":60}},"conversation_id":"c1"}`) + "\n" +
		envelope("2026-10-16T10:05:00Z", `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":0.99,"reset_in_seconds":18000}},"conversation_id":"c1"}`) + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.QuotaEdges) != 2 {
		t.Fatalf("edges: %+v", res.QuotaEdges)
	}
	if got := *res.QuotaEdges[1].RemainingFraction; got != 0.99 {
		t.Fatalf("post-reset fraction = %v, want 0.99 recorded as observed", got)
	}
}

func TestAGYStatuslineTokenDeltaDifferencing(t *testing.T) {
	mk := func(ts, conv string, in, out int) string {
		return envelope(ts, `{"model":{"id":"m1"},"conversation_id":"`+conv+
			`","context_window":{"total_input_tokens":`+itoa(in)+`,"total_output_tokens":`+itoa(out)+`}}`)
	}
	in := strings.Join([]string{
		mk("2026-10-16T10:00:00Z", "c1", 100, 10), // baseline: no delta
		mk("2026-10-16T10:01:00Z", "c1", 250, 30), // +150 / +20
		mk("2026-10-16T10:02:00Z", "c1", 40, 5),   // decrease: reset, unknown, never negative
		mk("2026-10-16T10:03:00Z", "c1", 90, 15),  // +50 / +10 from re-baseline
		mk("2026-10-16T10:03:30Z", "c2", 7, 1),    // other conversation: baseline
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.TokenDeltas) != 5 {
		t.Fatalf("deltas: %+v", res.TokenDeltas)
	}
	d := res.TokenDeltas
	if !d[0].Baseline || d[0].InputDelta != nil || d[0].OutputDelta != nil {
		t.Fatalf("first sighting must be baseline with unknown delta: %+v", d[0])
	}
	if *d[1].InputDelta != 150 || *d[1].OutputDelta != 20 {
		t.Fatalf("second delta: %+v", d[1])
	}
	if !d[2].CounterReset || d[2].InputDelta != nil || d[2].OutputDelta != nil {
		t.Fatalf("decrease must be unknown, never negative: %+v", d[2])
	}
	if *d[3].InputDelta != 50 || *d[3].OutputDelta != 10 {
		t.Fatalf("post-reset delta from new baseline: %+v", d[3])
	}
	if !d[4].Baseline || d[4].ConversationID != "c2" {
		t.Fatalf("new conversation baseline: %+v", d[4])
	}
}

func TestAGYStatuslineReplayIdempotent(t *testing.T) {
	line := envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":0.5,"reset_in_seconds":100}},"conversation_id":"c1","context_window":{"total_input_tokens":10,"total_output_tokens":1}}`)
	once := Ingest(strings.NewReader(line + "\n"))
	// Same line replayed (e.g. re-ingested capture segment) yields no
	// duplicate quota observations or deltas.
	dup := Ingest(strings.NewReader(line + "\n" + line + "\n" + line + "\n"))
	if len(dup.QuotaEdges) != len(once.QuotaEdges) || len(dup.TokenDeltas) != len(once.TokenDeltas) {
		t.Fatalf("replay duplicated evidence: once=%d/%d dup=%d/%d",
			len(once.QuotaEdges), len(once.TokenDeltas), len(dup.QuotaEdges), len(dup.TokenDeltas))
	}
	if dup.Stats.DuplicatesSkipped != 2 {
		t.Fatalf("duplicates not counted: %+v", dup.Stats)
	}
	if once.QuotaEdges[0].ID != dup.QuotaEdges[0].ID || once.TokenDeltas[0].ID != dup.TokenDeltas[0].ID {
		t.Fatal("IDs must be deterministic across re-ingestion")
	}
}

func TestAGYStatuslineMalformedAndMissingFieldsTolerated(t *testing.T) {
	in := strings.Join([]string{
		`{"not json"`, // malformed: skipped, counted
		envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1"}`),                                                                                                         // no quota/context_window: unknown, never zero
		`{"model":{"id":"m2"},"quota":{"b":{"remaining_fraction":null,"reset_in_seconds":null}},"conversation_id":"c2","context_window":{"total_input_tokens":null,"exceeds_200k_tokens":null}}`, // bare line, nulls: unknown
		envelope("2026-10-16T10:01:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"current_usage":{"invented":1}}}`),                                                       // current_usage alone: unknown tokens
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if res.Stats.MalformedSkipped != 1 || res.Stats.Parsed != 3 {
		t.Fatalf("stats: %+v", res.Stats)
	}
	if len(res.QuotaEdges) != 0 || len(res.TokenDeltas) != 0 {
		t.Fatalf("missing fields must contribute unknown, never zero: %+v / %+v", res.QuotaEdges, res.TokenDeltas)
	}
	// The current_usage-only payload is no longer unknown: its raw
	// current_usage survives as a raw observation (see P2-a test below).
	if len(res.RawObservations) != 1 || res.Stats.UnknownPayloads != 2 {
		t.Fatalf("raw/unknown: %+v / %+v", res.RawObservations, res.Stats)
	}
}

func TestAGYStatuslineOutOfOrderDifferencingSortedByObservedAt(t *testing.T) {
	// Reviewer probe: counters 100@10:00, 200@10:02, 150@10:01, 250@10:03
	// in file order. Chronological differencing yields +50/+50/+50, no
	// counter_reset mislabel, and the reordering is warned about.
	mk := func(ts string, in int) string {
		return envelope(ts, `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":`+itoa(in)+`,"total_output_tokens":`+itoa(in/10)+`}}`)
	}
	in := strings.Join([]string{
		mk("2026-10-16T10:00:00Z", 100), mk("2026-10-16T10:02:00Z", 200),
		mk("2026-10-16T10:01:00Z", 150), mk("2026-10-16T10:03:00Z", 250),
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.TokenDeltas) != 4 || !res.TokenDeltas[0].Baseline {
		t.Fatalf("deltas: %+v", res.TokenDeltas)
	}
	for i, want := range []int64{50, 50, 50} {
		d := res.TokenDeltas[i+1]
		if d.CounterReset || d.InputDelta == nil || *d.InputDelta != want {
			t.Fatalf("delta %d = %+v, want +%d chronological", i+1, d, want)
		}
	}
	if res.Stats.OutOfOrderPayloads != 1 || !strings.Contains(strings.Join(res.Warnings, " "), "out_of_order_payloads_reordered_by_observed_at:1") {
		t.Fatalf("out-of-order must be surfaced: %+v %v", res.Stats, res.Warnings)
	}
}

func TestAGYStatuslineUndatedRecordsKeepFileOrderAndAreFlagged(t *testing.T) {
	// Bare payload lines carry no received_at: file order is kept and
	// each record is flagged undated.
	in := `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":100,"total_output_tokens":10}}` + "\n" +
		`{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":150,"total_output_tokens":15}}` + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.TokenDeltas) != 2 || res.TokenDeltas[1].InputDelta == nil || *res.TokenDeltas[1].InputDelta != 50 {
		t.Fatalf("undated file-order deltas: %+v", res.TokenDeltas)
	}
	if !res.TokenDeltas[0].Undated || !res.TokenDeltas[1].Undated || res.Stats.UndatedPayloads != 2 {
		t.Fatalf("undated must be flagged: %+v %+v", res.TokenDeltas, res.Stats)
	}
}

func TestAGYStatuslineCurrentUsageSurvivesWithoutQuota(t *testing.T) {
	line := envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"current_usage":{"invented":1}}}`)
	res := Ingest(strings.NewReader(line + "\n"))
	if len(res.QuotaEdges) != 0 || len(res.RawObservations) != 1 {
		t.Fatalf("current_usage must survive with no quota bucket: %+v", res)
	}
	if string(res.RawObservations[0].CurrentUsage) != `{"invented":1}` || res.RawObservations[0].Provenance != Provenance {
		t.Fatalf("raw current_usage not stored verbatim/uninterpreted: %+v", res.RawObservations[0])
	}
}

func TestAGYStatuslineQuotaEdgesOnlyOnFractionChange(t *testing.T) {
	mk := func(ts, frac string) string {
		return envelope(ts, `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":`+frac+`,"reset_in_seconds":3600}},"conversation_id":"c1"}`)
	}
	in := strings.Join([]string{
		mk("2026-10-16T10:00:00Z", "0.8"), mk("2026-10-16T10:01:00Z", "0.8"),
		mk("2026-10-16T10:02:00Z", "0.8"), mk("2026-10-16T10:03:00Z", "0.6"),
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.QuotaEdges) != 2 || res.Stats.QuotaObservations != 4 {
		t.Fatalf("unchanged observations must not be edges: edges=%+v stats=%+v", res.QuotaEdges, res.Stats)
	}
	if *res.QuotaEdges[1].RemainingFraction != 0.6 || res.QuotaEdges[1].ObservationCount != 4 {
		t.Fatalf("change edge: %+v", res.QuotaEdges[1])
	}
}

func TestAGYStatuslineRepeatedNilFractionDoesNotEmitDuplicateEdges(t *testing.T) {
	in := strings.Join([]string{
		envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":0.8,"reset_in_seconds":3600}},"conversation_id":"c1"}`),
		envelope("2026-10-16T10:01:00Z", `{"model":{"id":"m1"},"quota":{"b":{"reset_in_seconds":3540}},"conversation_id":"c1"}`),
		envelope("2026-10-16T10:02:00Z", `{"model":{"id":"m1"},"quota":{"b":{"reset_in_seconds":3480}},"conversation_id":"c1"}`),
		envelope("2026-10-16T10:03:00Z", `{"model":{"id":"m1"},"quota":{"b":{"remaining_fraction":0.7,"reset_in_seconds":3420}},"conversation_id":"c1"}`),
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if res.Stats.QuotaObservations != 4 {
		t.Fatalf("expected 4 quota observations, got %d", res.Stats.QuotaObservations)
	}
	if len(res.QuotaEdges) != 3 {
		t.Fatalf("expected 3 edges (0.8, nil, 0.7), got %d: %+v", len(res.QuotaEdges), res.QuotaEdges)
	}
	if res.QuotaEdges[1].RemainingFraction != nil {
		t.Fatalf("expected second edge to have nil RemainingFraction, got %+v", res.QuotaEdges[1])
	}
	if res.QuotaEdges[2].RemainingFraction == nil || *res.QuotaEdges[2].RemainingFraction != 0.7 || res.QuotaEdges[2].ObservationCount != 4 {
		t.Fatalf("expected third edge to have 0.7 and ObservationCount 4, got %+v", res.QuotaEdges[2])
	}
}

func TestAGYStatuslinePartialCounterResetClearsBothDeltas(t *testing.T) {
	in := strings.Join([]string{
		envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":100,"total_output_tokens":50}}`),
		envelope("2026-10-16T10:01:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":20,"total_output_tokens":80}}`),
		envelope("2026-10-16T10:02:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":30,"total_output_tokens":90}}`),
		envelope("2026-10-16T10:02:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":25,"total_output_tokens":100}}`),
	}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.TokenDeltas) != 4 {
		t.Fatalf("expected 4 token deltas, got %d", len(res.TokenDeltas))
	}
	reset := res.TokenDeltas[1]
	if !reset.CounterReset || reset.AmbiguousOrder || reset.InputDelta != nil || reset.OutputDelta != nil {
		t.Fatalf("counter reset must clear both deltas: %+v", reset)
	}
	ambig := res.TokenDeltas[3]
	if !ambig.AmbiguousOrder || ambig.CounterReset || ambig.InputDelta != nil || ambig.OutputDelta != nil {
		t.Fatalf("ambiguous order must clear both deltas: %+v", ambig)
	}
}

func TestAGYStatuslineCurrentUsageNullIsAbsent(t *testing.T) {
	line := envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"current_usage":null}}`)
	res := Ingest(strings.NewReader(line + "\n"))
	if len(res.RawObservations) != 0 {
		t.Fatalf("\"current_usage\":null must not emit a raw observation: %+v", res.RawObservations)
	}
	if res.Stats.UnknownPayloads != 1 || len(res.QuotaEdges) != 0 || len(res.TokenDeltas) != 0 {
		t.Fatalf("null current_usage must stay unknown: stats=%+v edges=%+v deltas=%+v", res.Stats, res.QuotaEdges, res.TokenDeltas)
	}
}

func TestAGYStatuslineEqualTimestampCounterDecreaseIsAmbiguousNotReset(t *testing.T) {
	// Probe: 100, 150, 120 all @10:00. Stable file order is the
	// tiebreak (+50 first), but the decrease inside the equal-
	// timestamp group is ambiguous ordering, not a counter_reset.
	mk := func(in int) string {
		return envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":`+itoa(in)+`}}`)
	}
	in := strings.Join([]string{mk(100), mk(150), mk(120)}, "\n") + "\n"
	res := Ingest(strings.NewReader(in))
	if len(res.TokenDeltas) != 3 || !res.TokenDeltas[0].Baseline {
		t.Fatalf("deltas: %+v", res.TokenDeltas)
	}
	if d := res.TokenDeltas[1]; d.InputDelta == nil || *d.InputDelta != 50 || d.CounterReset || d.AmbiguousOrder {
		t.Fatalf("second delta must be +50 in stable file order: %+v", d)
	}
	if d := res.TokenDeltas[2]; d.CounterReset || !d.AmbiguousOrder || d.InputDelta != nil {
		t.Fatalf("equal-timestamp decrease must be ambiguous, unknown, never counter_reset/negative: %+v", d)
	}
	if res.Stats.AmbiguousOrderPayloads != 1 || res.Stats.OutOfOrderPayloads != 0 {
		t.Fatalf("ambiguous ordering must be counted separately: %+v", res.Stats)
	}
	if !strings.Contains(strings.Join(res.Warnings, " "), "ambiguous_equal_timestamp_ordering_counter_decrease:1") {
		t.Fatalf("ambiguous ordering must be warned about: %v", res.Warnings)
	}
}

func TestAGYStatuslineIngestFilesMultipleAndDedupe(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "jail-a.jsonl")
	f2 := filepath.Join(dir, "jail-b.jsonl")
	l1 := envelope("2026-10-16T10:00:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":100,"total_output_tokens":10}}`)
	l2 := envelope("2026-10-16T10:02:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":200,"total_output_tokens":20}}`)
	l3 := envelope("2026-10-16T10:01:00Z", `{"model":{"id":"m1"},"conversation_id":"c1","context_window":{"total_input_tokens":150,"total_output_tokens":15}}`)
	// Intentionally omit trailing newline in f1 to verify file boundaries stay separate.
	if err := os.WriteFile(f1, []byte(l1+"\n"+l2), 0o600); err != nil {
		t.Fatal(err)
	}
	// f2 contains an out-of-order point and a duplicate of l1.
	if err := os.WriteFile(f2, []byte(l3+"\n"+l1+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := IngestFiles(f1, f2)
	if err != nil {
		t.Fatalf("IngestFiles: %v", err)
	}
	if res.Stats.Lines != 4 || res.Stats.Parsed != 3 || res.Stats.DuplicatesSkipped != 1 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(res.TokenDeltas) != 3 {
		t.Fatalf("deltas = %+v, want 3", res.TokenDeltas)
	}
	if !res.TokenDeltas[0].Baseline || *res.TokenDeltas[1].InputDelta != 50 || *res.TokenDeltas[2].InputDelta != 50 {
		t.Fatalf("chronological cross-file differencing failed: %+v", res.TokenDeltas)
	}
}

func itoa(v int) string { return strconv.Itoa(v) }

func TestBuildModelAttributionIndex(t *testing.T) {
	input := strings.Join([]string{
		`{"received_at":"2026-09-20T00:05:00Z","payload":{"conversation_id":"conv-dated","model":{"id":"Gemini 4 Argon (High)"}}}`,
		`{"received_at":"2026-09-20T00:01:00Z","payload":{"conversation_id":"conv-dated","model":{"id":"Gemini 3.8 Flash (Low)"}}}`,
		`{"received_at":"2026-09-20T00:01:00Z","payload":{"conversation_id":"conv-dated","model":{"id":"Gemini 4 Hydrogen (Medium)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-agree","model":{"id":"Gemini 4 Argon (Medium)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-agree","model":{"id":"Gemini 4 Argon (Medium)"}}}`,
		`{"payload":{"conversation_id":"conv-undated-conflict","model":{"id":"Gemini 4 Argon"}}}`,
		`{"payload":{"conversation_id":"conv-undated-conflict","model":{"id":"Gemini 4 Hydrogen"}}}`,
		`not json`,
	}, "\n")
	got := BuildModelAttributionIndex(strings.NewReader(input))
	if got["conv-dated"] != "Gemini 3.8 Flash (Low)" {
		t.Fatalf("earliest dated should win (stable on file order), got %q", got["conv-dated"])
	}
	if got["conv-undated-agree"] != "Gemini 4 Argon (Medium)" {
		t.Fatalf("unanimous undated should resolve, got %q", got["conv-undated-agree"])
	}
	if _, ok := got["conv-undated-conflict"]; ok {
		t.Fatalf("conflicting undated must be omitted, got %q", got["conv-undated-conflict"])
	}
}

func TestIngestLiveShapedPayload(t *testing.T) {
	line1 := `{"cwd":"/workspace/example","session_id":"conv-redacted-1","conversation_id":"conv-redacted-1","conversation_title":"Redacted Title","transcript_path":"/home/user/.gemini/antigravity/brain/conv-redacted-1/.system_generated/logs/transcript.jsonl","model":{"id":"Orchestrator (Neon)","display_name":"Orchestrator (Neon)"},"workspace":{"current_dir":"/workspace/example","project_dir":"/workspace/example"},"version":"1.5.28","context_window":{"total_input_tokens":222759,"total_output_tokens":245501,"context_window_size":1048576,"used_percentage":21.243953704833984,"remaining_percentage":78.75604629516602,"current_usage":{"input_tokens":181586,"output_tokens":194,"cache_creation_input_tokens":0,"cache_read_input_tokens":23799}},"exceeds_200k_tokens":true,"product":"antigravity","quota":{"3p-5h":{"remaining_fraction":0.68511844,"reset_time":"2026-12-11T03:32:18Z","reset_in_seconds":3073},"3p-weekly":{"remaining_fraction":0.8425593,"reset_time":"2026-12-17T22:32:18Z","reset_in_seconds":589873},"gemini-5h":{"remaining_fraction":0.9003728,"reset_time":"2026-12-11T07:09:39Z","reset_in_seconds":16114},"gemini-weekly":{"remaining_fraction":0.5846495,"reset_time":"2026-12-16T05:10:05Z","reset_in_seconds":440940}},"agent_state":"working","vcs":{"type":"git"},"cycle_mode":"auto","sandbox":{"enabled":false},"plan_tier":"Google AI Ultra","email":"redacted@example.invalid","task_count":2,"terminal_width":141}`
	line2 := `{"cwd":"/workspace/example","session_id":"conv-redacted-1","conversation_id":"conv-redacted-1","conversation_title":"Redacted Title","transcript_path":"/home/user/.gemini/antigravity/brain/conv-redacted-1/.system_generated/logs/transcript.jsonl","model":{"id":"Orchestrator (Neon)","display_name":"Orchestrator (Neon)"},"workspace":{"current_dir":"/workspace/example","project_dir":"/workspace/example"},"version":"1.5.28","context_window":{"total_input_tokens":223057,"total_output_tokens":245591,"context_window_size":1048576,"used_percentage":21.27237319946289,"remaining_percentage":78.72762680053711,"current_usage":{"input_tokens":2425,"output_tokens":90,"cache_creation_input_tokens":0,"cache_read_input_tokens":203336}},"exceeds_200k_tokens":true,"product":"antigravity","quota":{"3p-5h":{"remaining_fraction":0.68511844,"reset_time":"2026-12-11T03:32:18Z","reset_in_seconds":3070},"3p-weekly":{"remaining_fraction":0.8425593,"reset_time":"2026-12-17T22:32:18Z","reset_in_seconds":589870},"gemini-5h":{"remaining_fraction":0.8968871,"reset_time":"2026-12-11T07:09:39Z","reset_in_seconds":16111},"gemini-weekly":{"remaining_fraction":0.5837781,"reset_time":"2026-12-16T05:10:05Z","reset_in_seconds":440937}},"agent_state":"idle","vcs":{"type":"git"},"cycle_mode":"auto","sandbox":{"enabled":false},"plan_tier":"Google AI Ultra","email":"redacted@example.invalid","task_count":2,"terminal_width":141}`

	res := Ingest(strings.NewReader(line1 + "\n" + line2 + "\n"))
	if res.Stats.Lines != 2 || res.Stats.Parsed != 2 || res.Stats.MalformedSkipped != 0 {
		t.Fatalf("unexpected stats: %+v", res.Stats)
	}
	if len(res.QuotaEdges) != 6 {
		t.Fatalf("QuotaEdges = %d, want 6 (4 initial + 2 changed)", len(res.QuotaEdges))
	}
	for _, edge := range res.QuotaEdges {
		if edge.ModelID != "Orchestrator (Neon)" {
			t.Fatalf("ModelID = %q, want Orchestrator (Neon)", edge.ModelID)
		}
		if edge.PlanTier != "Google AI Ultra" {
			t.Fatalf("PlanTier = %q, want Google AI Ultra", edge.PlanTier)
		}
		switch {
		case strings.HasSuffix(edge.Bucket, "-5h") && edge.Window != "5h":
			t.Fatalf("bucket %q window = %q, want 5h", edge.Bucket, edge.Window)
		case strings.HasSuffix(edge.Bucket, "-weekly") && edge.Window != "weekly":
			t.Fatalf("bucket %q window = %q, want weekly", edge.Bucket, edge.Window)
		}
	}
	if len(res.TokenDeltas) != 2 {
		t.Fatalf("TokenDeltas = %d, want 2", len(res.TokenDeltas))
	}
	if !res.TokenDeltas[0].Baseline {
		t.Fatalf("first delta should be baseline: %+v", res.TokenDeltas[0])
	}
	if res.TokenDeltas[1].InputDelta == nil || *res.TokenDeltas[1].InputDelta != 298 {
		t.Fatalf("InputDelta = %v, want 298", res.TokenDeltas[1].InputDelta)
	}
	if res.TokenDeltas[1].OutputDelta == nil || *res.TokenDeltas[1].OutputDelta != 90 {
		t.Fatalf("OutputDelta = %v, want 90", res.TokenDeltas[1].OutputDelta)
	}
	if len(res.RawObservations) != 2 || !strings.Contains(string(res.RawObservations[0].CurrentUsage), `"cache_read_input_tokens":23799`) {
		t.Fatalf("RawObservations missing cache_read_input_tokens: %+v", res.RawObservations)
	}

	out, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("json.Marshal(res) error = %v", err)
	}
	rawOut := string(out)
	for _, secret := range []string{"redacted@example.invalid", "Redacted Title", "/workspace/example", "transcript.jsonl"} {
		if strings.Contains(rawOut, secret) {
			t.Fatalf("emitted JSON leaked PII/path %q", secret)
		}
	}
}

func TestAGYStatuslineDerivesObservedAtFromQuotaReset(t *testing.T) {
	line := `{"model":{"id":"Orchestrator (Neon)"},"conversation_id":"conv-live","context_window":{"current_usage":{"input_tokens":100}},"quota":{"3p-weekly":{"remaining_fraction":0,"reset_time":"2026-12-17T22:32:18Z","reset_in_seconds":97351}}}`
	res := Ingest(strings.NewReader(line + "\n"))
	if len(res.RawObservations) != 1 {
		t.Fatalf("RawObservations = %d, want 1", len(res.RawObservations))
	}
	obs := res.RawObservations[0]
	if obs.ObservedAt == nil {
		t.Fatalf("ObservedAt is nil, want derived timestamp")
	}
	want := time.Date(2026, 12, 16, 19, 29, 47, 0, time.UTC)
	if !obs.ObservedAt.Equal(want) {
		t.Fatalf("ObservedAt = %s, want %s", obs.ObservedAt.UTC().Format(time.RFC3339), want.Format(time.RFC3339))
	}
	if res.Stats.UndatedPayloads != 0 {
		t.Fatalf("UndatedPayloads = %d, want 0", res.Stats.UndatedPayloads)
	}
}
