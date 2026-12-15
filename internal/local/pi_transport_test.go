package local

import (
	"testing"
	"time"
)

func piTransportSession(ms int64) Observation {
	return Observation{Agent: "pi", Grain: "request", Disposition: "included", Repo: "repo", Model: "m", Provider: "p", Session: "s", Tokens: Tokens{Output: observed(ptr(3))}, Performance: &Performance{EndedAt: ptr(1700000000000 + ms)}}
}
func piTransportAttempt(ms int64) CoreRecord {
	return CoreRecord{"repo": "repo", "selected_model": "m", "requested_provider": "p", "session_key": SessionKey("s"), "grain": "transport_generation_attempt", "purpose": "assistant", "outcome": "success", "time": time.UnixMilli(1700000000000 + ms - 500), "usage": CoreRecord{"output": 3.}, "timing": CoreRecord{"completed_offset_ms": 500., "completion_boundary": "adapter_terminal"}}
}

func TestPiTransportMutualUniqueness(t *testing.T) {
	for _, tc := range []struct {
		sessions, attempts []int64
		want               PiTransportComparison
	}{
		{[]int64{0, 4000}, []int64{1000, 5001}, PiTransportComparison{Pairs: 1, UnmatchedSessions: 1, UnmatchedAttempts: 1}},
		{[]int64{0}, []int64{0, 1}, PiTransportComparison{AmbiguousSessions: 1, AmbiguousAttempts: 2}},
		{[]int64{1, 0}, []int64{0}, PiTransportComparison{AmbiguousSessions: 2, AmbiguousAttempts: 1}},
		{[]int64{1500, 0}, []int64{2000, 500}, PiTransportComparison{AmbiguousSessions: 2, AmbiguousAttempts: 2}},
	} {
		var r Result
		for _, ms := range tc.sessions {
			r.Observations = append(r.Observations, piTransportSession(ms))
		}
		for _, ms := range tc.attempts {
			r.Attempts = append(r.Attempts, piTransportAttempt(ms))
		}
		got := SummarizePiTransport(r, nil)[0]
		if got.Heuristic == nil || *got.Heuristic != tc.want {
			t.Errorf("%v vs %v: %+v, want %+v", tc.sessions, tc.attempts, got.Heuristic, tc.want)
		}
	}
}

func TestPiTransportScopeAndEvidence(t *testing.T) {
	for _, key := range []string{"repo", "selected_model", "requested_provider"} {
		a := piTransportAttempt(0)
		a[key] = "other"
		got := SummarizePiTransport(Result{Observations: []Observation{piTransportSession(0)}, CoreEvidence: CoreEvidence{Attempts: []CoreRecord{a}}}, nil)
		if len(got) != 2 || got[0].Heuristic != nil || got[1].Heuristic != nil || got[0].Unavailable == "" || got[1].Unavailable == "" {
			t.Errorf("%s: %+v", key, got)
		}
	}
	s := piTransportSession(0)
	a := piTransportAttempt(0)
	r := Result{Observations: []Observation{s}, CoreEvidence: CoreEvidence{Attempts: []CoreRecord{a}}}
	a["session_key"] = SessionKey("other")
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic == nil || got.Heuristic.Pairs != 0 {
		t.Fatal(got)
	}
	a["session_key"] = SessionKey("s")
	a["usage"] = map[string]any{"output": 4.}
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic == nil || got.Heuristic.Pairs != 0 {
		t.Fatal(got)
	}
	a["usage"] = map[string]any{"output": 0.}
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic != nil || got.InsufficientAttempts != 1 {
		t.Fatal(got)
	}
	a["usage"] = map[string]any{"output": 3.}
	a["timing"] = map[string]any{"observation_closed_offset_ms": 500.}
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic != nil || got.InsufficientAttempts != 1 {
		t.Fatal(got)
	}
	a["timing"] = piTransportAttempt(0)["timing"]
	r.Observations[0].Performance = nil
	r.Observations[0].Time = time.UnixMilli(1700000000000)
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic != nil || got.InsufficientSessions != 1 {
		t.Fatal(got)
	}
	r.Observations[0].TokStats = &TokStats{RequestStartedAt: ptr(1699999999500), DurationMS: ptr(500)}
	if got := SummarizePiTransport(r, nil)[0]; got.Heuristic == nil || got.Heuristic.Pairs != 1 {
		t.Fatal(got)
	}
	r.Observations[0].Repo = "LOCAL"
	a["repo"] = "LOCAL"
	if got := SummarizePiTransport(r, []Home{{Repo: "LOCAL"}, {Repo: "LOCAL"}})[0]; got.Heuristic != nil || got.Unavailable != "multiple_local_homes" {
		t.Fatal(got)
	}
}

func TestPiTransportExclusions(t *testing.T) {
	r := Result{Observations: []Observation{piTransportSession(0), {Agent: "claude"}}}
	for key, value := range map[string]string{"grain": "transport_connection", "purpose": "recap", "outcome": "error", "session_key": ""} {
		a := piTransportAttempt(0)
		a[key] = value
		r.Attempts = append(r.Attempts, a)
	}
	a := piTransportAttempt(0)
	a["purpose"] = "unspecified"
	r.Attempts = append(r.Attempts, a)
	got := SummarizePiTransport(r, nil)[0]
	if got.Sessions != 1 || got.AssistantSuccesses != 1 || got.InsufficientAttempts != 1 || got.Auxiliary != 1 || got.Failed != 1 || got.Connections != 1 || got.Unknown != 1 || got.Heuristic != nil {
		t.Fatalf("%+v", got)
	}
}

func TestPiTransportInvalidAnchors(t *testing.T) {
	for _, s := range []Observation{
		{Performance: &Performance{EndedAt: ptr(1700000000)}},
		{Performance: &Performance{EndedAt: ptr(1700000000000), TurnStartedAt: ptr(1700000000001)}},
		{TokStats: &TokStats{RequestStartedAt: ptr(1700000000), DurationMS: ptr(500)}},
		{TokStats: &TokStats{RequestStartedAt: ptr(1700000000000), DurationMS: ptr(maxSaneTurnMS + 1)}},
	} {
		if !piSessionEnd(s).IsZero() {
			t.Errorf("accepted invalid end %v", piSessionEnd(s))
		}
	}
	a := piTransportAttempt(0)
	a["timing"].(CoreRecord)["completed_offset_ms"] = float64(maxSaneTurnMS + 1)
	if !piAttemptEnd(a).IsZero() {
		t.Fatal("accepted excessive duration")
	}
}
