package derive

import (
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func i64Ptr(v int64) *int64 { return &v }

func makeObs(ts time.Time, provider, model string, in, cr, out, reas int64) local.Observation {
	return local.Observation{
		Time:     ts,
		Provider: provider,
		Model:    model,
		Tokens: local.Tokens{
			Input:     local.Token{Value: i64Ptr(in), Fidelity: "measured"},
			CacheRead: local.Token{Value: i64Ptr(cr), Fidelity: "measured"},
			Output:    local.Token{Value: i64Ptr(out), Fidelity: "measured"},
			Reasoning: local.Token{Value: i64Ptr(reas), Fidelity: "measured"},
		},
	}
}

func attrByID(t *testing.T, got []EdgeTokenAttribution, id string) EdgeTokenAttribution {
	t.Helper()
	for _, r := range got {
		if r.EdgeID == id {
			return r
		}
	}
	t.Fatalf("missing edge %q in %+v", id, got)
	return EdgeTokenAttribution{}
}

func TestAttributeEdges_ChainedEdgeWindow(t *testing.T) {
	t0 := time.Date(2026, 10, 15, 18, 0, 0, 0, time.UTC)
	t1 := t0.Add(40 * time.Minute)
	t2 := t0.Add(41 * time.Minute)

	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "openai-codex", StartTime: t0.Add(-time.Minute), EndTime: t0, DeltaPercent: 1},
		{EdgeID: "e2", Plan: "openai-codex", StartTime: t1, EndTime: t2, DeltaPercent: 1},
	}
	obs := []local.Observation{
		makeObs(t0.Add(30*time.Minute), "openai-codex", "gpt-6-astra", 1000, 200, 300, 0),
		makeObs(t0.Add(30*time.Minute+30*time.Second), "openai-codex", "gpt-6.1-sol", 2000, 0, 100, 0),
	}

	got := AttributeEdges(edges, obs, nil)
	e2 := attrByID(t, got, "e2")
	if e2.Tokens == nil {
		t.Fatal("turn between recorded edges was not attributed to e2")
	}
	if e2.Tokens.Calls != 2 || e2.Tokens.Total != 3600 {
		t.Errorf("expected 2 calls totalling 3600, got %+v", e2.Tokens)
	}
	if len(e2.Models) != 2 {
		t.Fatalf("expected 2 per-model entries, got %v", e2.Models)
	}
	if e2.Provenance != EdgeProvenanceObserved {
		t.Errorf("expected observed provenance, got %q", e2.Provenance)
	}
}

func TestAttributeEdges_WindowRollRebasesWindow(t *testing.T) {
	prevEdge := time.Date(2026, 10, 15, 18, 0, 0, 0, time.UTC)
	newReset := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
	windowStart := newReset.Add(-5 * time.Hour) // 19:00
	end := time.Date(2026, 10, 15, 19, 10, 0, 0, time.UTC)
	prevReset := time.Date(2026, 10, 15, 23, 0, 0, 0, time.UTC)

	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "metamuse-coder", StartTime: prevEdge.Add(-time.Minute), EndTime: prevEdge, ResetsAt: &prevReset, WindowMinutes: 300, DeltaPercent: 1},
		{EdgeID: "e2", Plan: "metamuse-coder", StartTime: end.Add(-time.Minute), EndTime: end, ResetsAt: &newReset, WindowMinutes: 300, WindowRoll: true, DeltaPercent: 1},
	}
	obs := []local.Observation{
		makeObs(windowStart.Add(-10*time.Minute), "metamuse", "muse-spark-1.3", 5000, 0, 500, 0),
		makeObs(windowStart.Add(5*time.Minute), "metamuse", "muse-spark-1.3", 400, 0, 50, 0),
	}

	got := AttributeEdges(edges, obs, nil)
	e2 := attrByID(t, got, "e2")
	if e2.Tokens == nil || e2.Tokens.Total != 450 {
		t.Fatalf("expected only post-roll 450 tokens, got %+v", e2.Tokens)
	}
}

func TestAttributeEdges_NonBurnAndResetCarryNoTokens(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 13, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "sw", Plan: "antigravity", StartTime: t0, EndTime: t0.Add(time.Minute), WindowSwitch: true, DeltaPercent: 5},
		{EdgeID: "rst", Plan: "antigravity", StartTime: t0.Add(2 * time.Minute), EndTime: t0.Add(3 * time.Minute), IsReset: true, DeltaPercent: -10},
		{EdgeID: "burn", Plan: "antigravity", StartTime: t0.Add(4 * time.Minute), EndTime: t0.Add(5 * time.Minute), DeltaPercent: 2},
	}
	obs := []local.Observation{
		makeObs(t0.Add(30*time.Second), "antigravity", "gemini-2.5-pro", 1000, 0, 200, 0),
		makeObs(t0.Add(2*time.Minute+30*time.Second), "antigravity", "gemini-2.5-pro", 1000, 0, 200, 0),
		makeObs(t0.Add(4*time.Minute+30*time.Second), "antigravity", "gemini-2.5-pro", 400, 0, 50, 0),
	}

	got := AttributeEdges(edges, obs, nil)
	if sw := attrByID(t, got, "sw"); sw.Tokens != nil || len(sw.Models) != 0 {
		t.Errorf("switch edge must carry no tokens, got %+v", sw)
	}
	if rst := attrByID(t, got, "rst"); rst.Tokens != nil || len(rst.Models) != 0 {
		t.Errorf("reset edge must carry no tokens, got %+v", rst)
	}
	if burn := attrByID(t, got, "burn"); burn.Tokens == nil || burn.Tokens.Total != 450 {
		t.Errorf("burn edge must carry 450 tokens, got %+v", burn)
	}
}

func TestAttributeEdges_GapRecoveryLabeledReconstructedOrWithheld(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{
			EdgeID:       "gap-with-obs",
			Plan:         "openai-codex",
			StartTime:    t0,
			EndTime:      t0.Add(2 * time.Hour),
			DeltaPercent: 5,
			GapRecovery:  true,
			GapSecs:      7200,
		},
		{
			EdgeID:       "gap-no-obs",
			Plan:         "openai-codex",
			StartTime:    t0.Add(3 * time.Hour),
			EndTime:      t0.Add(5 * time.Hour),
			DeltaPercent: 3,
			GapRecovery:  true,
			GapSecs:      7200,
		},
	}
	obs := []local.Observation{
		makeObs(t0.Add(time.Hour), "openai-codex", "gpt-6-astra", 1000, 0, 200, 0),
	}

	got := AttributeEdges(edges, obs, nil)
	g1 := attrByID(t, got, "gap-with-obs")
	if g1.Provenance != EdgeProvenanceReconstructed {
		t.Errorf("gap-with-obs provenance = %q, want %q", g1.Provenance, EdgeProvenanceReconstructed)
	}
	if g1.Basis != "gap_recovery" || g1.GapSecs != 7200 {
		t.Errorf("gap-with-obs basis=%q gap_secs=%v, want gap_recovery / 7200", g1.Basis, g1.GapSecs)
	}
	if g1.Tokens == nil || g1.Tokens.Total != 1200 {
		t.Errorf("gap-with-obs tokens = %+v, want 1200", g1.Tokens)
	}

	g2 := attrByID(t, got, "gap-no-obs")
	if g2.Provenance != EdgeProvenanceWithheld {
		t.Errorf("gap-no-obs provenance = %q, want %q", g2.Provenance, EdgeProvenanceWithheld)
	}
	if g2.GapSecs != 7200 || g2.Tokens != nil {
		t.Errorf("gap-no-obs = %+v, want nil tokens and gap_secs 7200", g2)
	}
}

func TestAttributeEdges_MuseProviderAliasesAndModelSplit(t *testing.T) {
	t0 := time.Date(2026, 10, 13, 5, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Minute)
	mid := t0.Add(2 * time.Minute)

	edges := []*quota.EdgeRecord{
		{EdgeID: "m1", Plan: "metamuse-coder", StartTime: t0, EndTime: t1, DeltaPercent: 1},
	}
	obs := []local.Observation{
		makeObs(mid, "meta", "muse-wonder-full-1.0-contributor", 1000, 200, 300, 50),
		makeObs(mid.Add(time.Minute), "mimo", "muse-spark-1.3-contributor", 2000, 0, 100, 0),
		makeObs(mid.Add(2*time.Minute), "metamuse", "muse-spark-1.3-contributor", 500, 4000, 50, 0),
		// Out of window:
		makeObs(t0.Add(-time.Hour), "metamuse", "muse-wonder-full-1.0-contributor", 99999, 0, 99999, 0),
		// Wrong plan:
		makeObs(mid, "openai-codex", "gpt-6-astra", 77777, 0, 77777, 0),
		// Ambiguous identity:
		{
			Time: mid, Provider: "metamuse", Model: "muse-wonder-full-1.0-contributor",
			Disposition: "ambiguous_identity",
			Tokens:      local.Tokens{Input: local.Token{Value: i64Ptr(88888)}},
		},
	}

	p := quota.DefaultPlans()["metamuse-coder"]
	got := AttributeEdges(edges, obs, nil)
	m1 := attrByID(t, got, "m1")
	if m1.Tokens == nil {
		t.Fatal("expected tokens for metamuse edge")
	}
	if m1.Tokens.Calls != 3 || m1.Tokens.Total != 8150 {
		t.Errorf("expected 3 calls / 8150 total, got %+v", m1.Tokens)
	}
	if len(m1.Models) != 2 {
		t.Fatalf("expected 2 models, got %+v", m1.Models)
	}

	// Verify list cost with metamuse-coder default rates (0.20/0.005/0.80).
	tb, models := AttributeEdgeWindow(obs, p, "metamuse-coder", false, t0, t1)
	if tb == nil || models == nil {
		t.Fatal("expected non-nil breakdown")
	}
	wantWonderCost := 1000*0.20/1e6 + 200*0.005/1e6 + 300*0.80/1e6
	if math.Abs(models["muse-wonder-full-1.0-contributor"].ListCost-wantWonderCost) > 1e-9 {
		t.Errorf("wonder cost = %f, want %f", models["muse-wonder-full-1.0-contributor"].ListCost, wantWonderCost)
	}
}

func TestAttributeEdges_SlidingDriftClampsToWindowStart(t *testing.T) {
	resetsAt := time.Date(2026, 10, 17, 9, 17, 5, 0, time.UTC)
	windowStart := resetsAt.Add(-300 * time.Minute)
	staleEdge := time.Date(2026, 10, 15, 21, 25, 43, 0, time.UTC)
	driftA := time.Date(2026, 10, 17, 9, 16, 46, 0, time.UTC)

	edges := []*quota.EdgeRecord{
		{EdgeID: "prev", Plan: "antigravity", StartTime: staleEdge.Add(-time.Minute), EndTime: staleEdge, ResetsAt: &driftA, WindowMinutes: 300, DeltaPercent: 1},
		{EdgeID: "curr", Plan: "antigravity", StartTime: windowStart.Add(15 * time.Second), EndTime: windowStart.Add(46 * time.Second), ResetsAt: &resetsAt, WindowMinutes: 300, DeltaPercent: 12},
	}
	obs := []local.Observation{
		makeObs(time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC), "antigravity", "gemini-2.5-pro", 9000, 0, 9000, 0),
		makeObs(windowStart.Add(time.Second), "antigravity", "gemini-2.5-pro", 400, 0, 50, 0),
	}

	got := AttributeEdges(edges, obs, nil)
	curr := attrByID(t, got, "curr")
	if curr.Tokens == nil {
		t.Fatal("expected the fresh-window turn to be attributed")
	}
	if curr.Tokens.Calls != 1 || curr.Tokens.Total != 450 {
		t.Errorf("stale previous-window usage leaked into the drift edge: %+v", curr.Tokens)
	}
}

func TestAttributeEdges_BoundaryNoDoubleCountWindowRollAndPlanNorm(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(5 * time.Minute)
	t2 := t0.Add(10 * time.Minute)
	t3 := t0.Add(15 * time.Minute)
	r1 := t0.Add(5 * time.Hour)
	r2 := t2.Add(5 * time.Hour)

	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "openai", StartTime: t0, EndTime: t1, ResetsAt: &r1, WindowMinutes: 300, DeltaPercent: 1},
		{EdgeID: "e2", Plan: "openai-codex", StartTime: t1, EndTime: t2, ResetsAt: &r1, WindowMinutes: 300, DeltaPercent: 1},
		{EdgeID: "e3", Plan: "openai-codex", StartTime: t2, EndTime: t3, ResetsAt: &r2, WindowMinutes: 300, DeltaPercent: 1, WindowRoll: true},
	}
	// Observation at exact boundary t1 should belong only to e1 (not double-counted into e2),
	// and e3 has WindowRoll=true which must not be cleared by ResetsAtRebase.
	obs := []local.Observation{
		makeObs(t1, "openai-codex", "gpt-6.3-astra", 100, 0, 50, 0),
	}
	got := AttributeEdges(edges, obs, nil)
	e1 := attrByID(t, got, "e1")
	e2 := attrByID(t, got, "e2")
	e3 := attrByID(t, got, "e3")
	if e1.Tokens == nil || e1.Tokens.Total != 150 {
		t.Fatalf("e1 tokens = %+v, want 150", e1.Tokens)
	}
	if e2.Tokens != nil {
		t.Fatalf("e2 tokens = %+v, want nil (boundary obs at t1 must not double-count)", e2.Tokens)
	}
	if e3.Tokens != nil {
		t.Fatalf("e3 tokens = %+v, want nil (WindowRoll=true re-bases to t2)", e3.Tokens)
	}
	if MatchPlanObservation("", makeObs(t0, "anything", "any", 1, 0, 1, 0)) {
		t.Fatalf("MatchPlanObservation(\"\") must return false")
	}
}
