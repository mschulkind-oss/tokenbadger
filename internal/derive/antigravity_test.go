package derive

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestAttributeAntigravityJoinsSegmentsToEdges(t *testing.T) {
	base := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "e1", StartTime: base, EndTime: base.Add(5 * time.Minute), DeltaPercent: 4, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
		{Plan: "antigravity", EdgeID: "e2", StartTime: base.Add(5 * time.Minute), EndTime: base.Add(10 * time.Minute), DeltaPercent: 6, HeadlineWindowLabel: "Weekly", WindowMinutes: 10080},
		{Plan: "antigravity", EdgeID: "e3", StartTime: base.Add(10 * time.Minute), EndTime: base.Add(15 * time.Minute), DeltaPercent: -3, IsReset: true, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
	}
	in, cache, out := int64(1000), int64(400), int64(100)
	segments := []local.AntigravitySegment{
		{Session: "s1", Model: "Gemini 3.8 Flash", ReasoningLevel: "Medium", First: base.Add(time.Minute), Last: base.Add(2 * time.Minute), Input: &in, CacheRead: &cache, Output: &out},
		{Session: "s2", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(6 * time.Minute), Last: base.Add(7 * time.Minute), Input: &in, CacheRead: &cache, Output: &out},
		// Outside every consumption edge (the reset edge is not burn).
		{Session: "s3", Model: "Gemini 4 Hydrogen", First: base.Add(11 * time.Minute), Last: base.Add(12 * time.Minute), Input: &in},
	}
	rep := AttributeAntigravity(edges, segments)
	if rep.AttributedTokens != 3000 {
		t.Fatalf("attributed tokens = %d, want 3000", rep.AttributedTokens)
	}
	if rep.UnattributedTokens != 1000 || rep.UnattributedSegments != 1 {
		t.Fatalf("unattributed = %d/%d, want 1000/1", rep.UnattributedTokens, rep.UnattributedSegments)
	}
	if rep.ConsumptionEdges != 2 || rep.TotalDeltaPercent != 10 {
		t.Fatalf("edges = %d delta = %.1f, want 2/10", rep.ConsumptionEdges, rep.TotalDeltaPercent)
	}
	byModel := map[string]AntigravityModelAttribution{}
	for _, m := range rep.Models {
		byModel[m.Model] = m
	}
	if m := byModel["Gemini 3.8 Flash"]; m.Total != 1500 || m.Edges != 1 || m.DeltaPercent != 4 {
		t.Fatalf("flash attribution: %+v", m)
	}
	if m := byModel["Gemini 4 Argon"]; m.Total != 1500 || m.Edges != 1 || m.DeltaPercent != 6 {
		t.Fatalf("argon attribution: %+v", m)
	}
	byLabel := map[string]AntigravityLabelAttribution{}
	for _, l := range rep.Labels {
		byLabel[l.Label] = l
	}
	if l := byLabel["Gemini"]; l.AttributedTokens != 1500 || l.DeltaPercent != 4 || l.WindowMinutes != 300 {
		t.Fatalf("gemini label: %+v", l)
	}
	if l := byLabel["Weekly"]; l.AttributedTokens != 1500 || l.DeltaPercent != 6 || len(l.Models) != 1 || l.Models[0] != "Gemini 4 Argon" {
		t.Fatalf("weekly label: %+v", l)
	}
	if len(rep.Notes) == 0 {
		t.Fatal("the operator-supplied label mapping must be disclosed as a note")
	}
}

func TestAttributeAntigravitySplitsMultiEdgeBracketedSegment(t *testing.T) {
	base := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "e1", StartTime: base.Add(1 * time.Minute), EndTime: base.Add(90 * time.Second), DeltaPercent: 1, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
		{Plan: "antigravity", EdgeID: "e2", StartTime: base.Add(3 * time.Minute), EndTime: base.Add(210 * time.Second), DeltaPercent: 2, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
	}
	in, cache, out := int64(2000), int64(700), int64(300)
	segments := []local.AntigravitySegment{
		{Session: "s1", Model: "Gemini 3.8 Flash", ReasoningLevel: "Medium", First: base, Last: base.Add(5 * time.Minute), Input: &in, CacheRead: &cache, Output: &out},
	}
	rep := AttributeAntigravity(edges, segments)
	if rep.AttributedTokens != 3000 || rep.UnattributedTokens != 0 {
		t.Fatalf("attributed/unattributed = %d/%d, want 3000/0", rep.AttributedTokens, rep.UnattributedTokens)
	}
	if len(rep.Labels) != 1 || rep.Labels[0].Edges != 2 || rep.Labels[0].DeltaPercent != 3 || rep.Labels[0].AttributedTokens != 3000 {
		t.Fatalf("unexpected label attribution: %+v", rep.Labels)
	}
	if len(rep.Models) != 1 || rep.Models[0].Edges != 2 || rep.Models[0].DeltaPercent != 3 {
		t.Fatalf("unexpected model attribution: %+v", rep.Models)
	}
}

func TestAttributeAntigravityProjectModelsBreakdown(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 2},
	}
	segments := []local.AntigravitySegment{
		{Session: "s1", Repo: "code/alpha", Model: "Gemini 3.8 Flash", ReasoningLevel: "High", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Input: p64(1000), CacheRead: p64(4000), Output: p64(500)},
		{Session: "s2", Repo: "code/beta", Model: "Gemini 3.8 Flash", ReasoningLevel: "High", First: base.Add(4 * time.Minute), Last: base.Add(6 * time.Minute), Input: p64(200), CacheRead: p64(800), Output: p64(100)},
	}
	rep := AttributeAntigravity(edges, segments)
	if len(rep.ProjectModels) != 2 {
		t.Fatalf("expected 2 project-model rows, got %+v", rep.ProjectModels)
	}
	if rep.ProjectModels[0].Repo != "code/alpha" || rep.ProjectModels[0].Total != 5500 {
		t.Fatalf("unexpected top project-model row: %+v", rep.ProjectModels[0])
	}
	if rep.ProjectModels[1].Repo != "code/beta" || rep.ProjectModels[1].Total != 1100 {
		t.Fatalf("unexpected second project-model row: %+v", rep.ProjectModels[1])
	}
}

func TestRenderAntigravityAttributionProjectTableOmitsNonadditiveDelta(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 10, 14, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 4.0},
	}
	segments := []local.AntigravitySegment{
		{Session: "s1", Repo: "code/alpha", Model: "Gemini 3.8 Flash", ReasoningLevel: "High", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Input: p64(3000), CacheRead: p64(0), Output: p64(0)},
		{Session: "s2", Repo: "code/beta", Model: "Gemini 3.8 Flash", ReasoningLevel: "High", First: base.Add(4 * time.Minute), Last: base.Add(6 * time.Minute), Input: p64(1000), CacheRead: p64(0), Output: p64(0)},
	}
	rep := AttributeAntigravity(edges, segments)

	var buf bytes.Buffer
	RenderAntigravityAttribution(&buf, rep)
	rendered := buf.String()

	projIdx := strings.Index(rendered, "PROJECT")
	if projIdx < 0 {
		t.Fatalf("rendered output missing PROJECT table:\n%s", rendered)
	}
	rest := rendered[projIdx:]
	winIdx := strings.Index(rest, "WINDOW LABEL")
	if winIdx < 0 {
		t.Fatalf("rendered output missing WINDOW LABEL table:\n%s", rendered)
	}
	projSection := rest[:winIdx]
	winSection := rest[winIdx:]

	if strings.Contains(projSection, "DELTA%") {
		t.Fatalf("per-project table must not contain nonadditive DELTA%% column:\n%s", projSection)
	}
	for _, want := range []string{"PROJECT", "MODEL", "LEVEL", "TOTAL", "SHARE%", "EDGES", "TOK/1%", "code/alpha", "75.0%", "code/beta", "25.0%"} {
		if !strings.Contains(projSection, want) {
			t.Fatalf("per-project table missing %q:\n%s", want, projSection)
		}
	}
	if !strings.Contains(winSection, "DELTA%") {
		t.Fatalf("window label table should still contain DELTA%%:\n%s", winSection)
	}
}

func TestAttributeAntigravityDedupesSharedSegments(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 6, 17, 50, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(5 * time.Minute), DeltaPercent: 1},
	}
	segments := []local.AntigravitySegment{
		{Session: "s1", Repo: "LOCAL", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Input: p64(100), CacheRead: p64(900), Output: p64(50)},
		{Session: "s1", Repo: "code/tokenbadger", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Input: p64(100), CacheRead: p64(900), Output: p64(50)},
	}
	rep := AttributeAntigravity(edges, segments)
	if rep.Segments != 1 || rep.AttributedTokens != 1050 {
		t.Fatalf("expected 1 deduped segment with 1050 tokens, got segments=%d tokens=%d", rep.Segments, rep.AttributedTokens)
	}
	if len(rep.ProjectModels) != 1 || rep.ProjectModels[0].Repo != "code/tokenbadger" {
		t.Fatalf("expected preferred repo code/tokenbadger, got %+v", rep.ProjectModels)
	}
}

func TestAttributeAntigravityEdgesWithoutSessionEvidence(t *testing.T) {
	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "e1", StartTime: base, EndTime: base.Add(5 * time.Minute), DeltaPercent: 5, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
		{Plan: "antigravity", EdgeID: "e2", StartTime: base.Add(10 * time.Minute), EndTime: base.Add(15 * time.Minute), DeltaPercent: 3, HeadlineWindowLabel: "Weekly", WindowMinutes: 10080},
		{Plan: "antigravity", EdgeID: "e3", StartTime: base.Add(20 * time.Minute), EndTime: base.Add(25 * time.Minute), DeltaPercent: -5, IsReset: true, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
	}

	rep := AttributeAntigravity(edges, nil)
	if rep.ConsumptionEdges != 2 || rep.UnattributedEdges != 2 || !rep.NoSessionEvidence {
		t.Fatalf("expected 2/2 unattributed edges with NoSessionEvidence=true, got consumption=%d unattributed=%d noSession=%v",
			rep.ConsumptionEdges, rep.UnattributedEdges, rep.NoSessionEvidence)
	}
	if len(rep.Labels) != 2 {
		t.Fatalf("expected 2 window labels even with no segments, got %+v", rep.Labels)
	}
	for _, l := range rep.Labels {
		if l.Edges != 1 || l.UnattributedEdges != 1 || !l.NoSessionEvidence || l.AttributedTokens != 0 {
			t.Fatalf("expected unattributed window label with NoSessionEvidence=true, got %+v", l)
		}
	}

	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if decoded["no_session_evidence"] != true {
		t.Fatalf("expected no_session_evidence=true in JSON, got %v", decoded["no_session_evidence"])
	}
	if decoded["unattributed_edges"] != float64(2) {
		t.Fatalf("expected unattributed_edges=2 in JSON, got %v", decoded["unattributed_edges"])
	}

	var buf bytes.Buffer
	RenderAntigravityAttribution(&buf, rep)
	rendered := buf.String()
	for _, want := range []string{
		"Session Evidence:      none (2 consumption edge(s) with no matching session segments)",
		"Gemini",
		"Weekly",
		"no session evidence",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, rendered)
		}
	}
}

func TestAttributeAntigravityMixedAndPartialWindowEvidence(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 7, 11, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "e1", StartTime: base, EndTime: base.Add(5 * time.Minute), DeltaPercent: 4, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
		{Plan: "antigravity", EdgeID: "e2", StartTime: base.Add(10 * time.Minute), EndTime: base.Add(15 * time.Minute), DeltaPercent: 2, HeadlineWindowLabel: "Gemini", WindowMinutes: 300},
		{Plan: "antigravity", EdgeID: "e3", StartTime: base.Add(20 * time.Minute), EndTime: base.Add(25 * time.Minute), DeltaPercent: 6, HeadlineWindowLabel: "Weekly", WindowMinutes: 10080},
	}
	segments := []local.AntigravitySegment{
		{Session: "s1", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Input: p64(1000), CacheRead: p64(500), Output: p64(100)},
	}

	rep := AttributeAntigravity(edges, segments)
	if rep.ConsumptionEdges != 3 || rep.UnattributedEdges != 2 || rep.NoSessionEvidence {
		t.Fatalf("expected consumption=3 unattributed=2 NoSessionEvidence=false, got %d/%d/%v",
			rep.ConsumptionEdges, rep.UnattributedEdges, rep.NoSessionEvidence)
	}
	byLabel := map[string]AntigravityLabelAttribution{}
	for _, l := range rep.Labels {
		byLabel[l.Label] = l
	}
	gem := byLabel["Gemini"]
	if gem.Edges != 2 || gem.UnattributedEdges != 1 || gem.NoSessionEvidence || gem.DeltaPercent != 6 || gem.AttributedTokens != 1600 {
		t.Fatalf("unexpected Gemini window attribution: %+v", gem)
	}
	weekly := byLabel["Weekly"]
	if weekly.Edges != 1 || weekly.UnattributedEdges != 1 || !weekly.NoSessionEvidence || weekly.DeltaPercent != 6 || weekly.AttributedTokens != 0 {
		t.Fatalf("unexpected Weekly window attribution: %+v", weekly)
	}

	var buf bytes.Buffer
	RenderAntigravityAttribution(&buf, rep)
	rendered := buf.String()
	for _, want := range []string{
		"Unattributed Edges:    2 of 3 consumption edge(s) have no matching session evidence",
		"partial (1/2 edges unmatched)",
		"no session evidence",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered output missing %q:\n%s", want, rendered)
		}
	}
}

func TestAttributeAntigravityByWindow_PartitionsAcrossResets(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	reset2 := time.Date(2026, 12, 1, 22, 0, 0, 0, time.UTC)

	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "w1-e1", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 25, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1},
		{Plan: "antigravity", EdgeID: "w2-reset", StartTime: base.Add(5 * time.Hour), EndTime: base.Add(5*time.Hour + time.Minute), DeltaPercent: -25, IsReset: true, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset2},
		{Plan: "antigravity", EdgeID: "w2-e1", StartTime: base.Add(5*time.Hour + 5*time.Minute), EndTime: base.Add(5*time.Hour + 15*time.Minute), DeltaPercent: 50, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset2},
	}
	segments := []local.AntigravitySegment{
		{Session: "s1", Repo: "code/alpha", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(time.Minute), Last: base.Add(5 * time.Minute), Input: p64(2_000_000), CacheRead: p64(400_000), Output: p64(100_000)},
		{Session: "s2", Repo: "code/beta", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(5*time.Hour + 6*time.Minute), Last: base.Add(5*time.Hour + 10*time.Minute), Input: p64(8_000_000), CacheRead: p64(1_500_000), Output: p64(500_000)},
		{Session: "s-unattr", Repo: "code/gamma", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(2 * time.Hour), Last: base.Add(2*time.Hour + time.Minute), Input: p64(500_000)},
	}

	rep, err := AttributeAntigravityByWindow(edges, segments)
	if err != nil {
		t.Fatalf("AttributeAntigravityByWindow failed: %v", err)
	}
	if len(rep.Windows) != 2 {
		t.Fatalf("expected 2 antigravity windows, got %d", len(rep.Windows))
	}
	if rep.UnattributedTokens != 500_000 || rep.UnattributedSegments != 1 {
		t.Fatalf("unattributed = %d/%d, want 500000/1", rep.UnattributedTokens, rep.UnattributedSegments)
	}

	w1 := rep.Windows[0]
	if w1.ResetsAt == nil || !w1.ResetsAt.Equal(reset1) {
		t.Errorf("window 1 ResetsAt = %v, want %v", w1.ResetsAt, reset1)
	}
	if w1.TotalDeltaPercent != 25 || w1.AttributedTokens != 2_500_000 {
		t.Errorf("window 1 delta/tokens = %.1f/%d, want 25.0/2500000", w1.TotalDeltaPercent, w1.AttributedTokens)
	}
	if len(w1.Models) != 1 || w1.Models[0].TokensPerPercent != 100_000 {
		t.Errorf("window 1 models = %+v", w1.Models)
	}

	w2 := rep.Windows[1]
	if w2.ResetsAt == nil || !w2.ResetsAt.Equal(reset2) {
		t.Errorf("window 2 ResetsAt = %v, want %v", w2.ResetsAt, reset2)
	}
	if w2.TotalDeltaPercent != 50 || w2.AttributedTokens != 10_000_000 {
		t.Errorf("window 2 delta/tokens = %.1f/%d, want 50.0/10000000", w2.TotalDeltaPercent, w2.AttributedTokens)
	}
	if len(w2.Models) != 1 || w2.Models[0].TokensPerPercent != 200_000 {
		t.Errorf("window 2 models = %+v", w2.Models)
	}

	var buf bytes.Buffer
	RenderAntigravityWindowedAttribution(&buf, rep)
	out := buf.String()
	if strings.Count(out, "=== ANTIGRAVITY QUOTA / AGY TOKEN ATTRIBUTION ===") != 2 {
		t.Errorf("expected 2 rendered antigravity blocks, got:\n%s", out)
	}
	if !strings.Contains(out, "Window Resets At:      2026-12-01T17:00:00Z") ||
		!strings.Contains(out, "Window Resets At:      2026-12-01T22:00:00Z") {
		t.Errorf("expected both ResetsAt timestamps in output, got:\n%s", out)
	}
	if strings.Count(out, "Unattributed Tokens:") != 1 {
		t.Errorf("expected Unattributed Tokens printed once globally, got:\n%s", out)
	}
}

func TestAttributeAntigravityByWindow_ErrorsWhenWindowExceeds100Percent(t *testing.T) {
	base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	reset1 := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)

	t.Run("exactly 100 percent succeeds", func(t *testing.T) {
		edges := []*quota.EdgeRecord{
			{Plan: "antigravity", EdgeID: "w1-e1", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 60, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1},
			{Plan: "antigravity", EdgeID: "w1-e2", StartTime: base.Add(10 * time.Minute), EndTime: base.Add(20 * time.Minute), DeltaPercent: 40, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1},
		}
		rep, err := AttributeAntigravityByWindow(edges, nil)
		if err != nil {
			t.Fatalf("expected 100.0%% window to succeed, got %v", err)
		}
		if len(rep.Windows) != 1 || rep.Windows[0].TotalDeltaPercent != 100 {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("over 100 percent fails", func(t *testing.T) {
		edges := []*quota.EdgeRecord{
			{Plan: "antigravity", EdgeID: "w1-e1", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 70, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1},
			{Plan: "antigravity", EdgeID: "w1-e2", StartTime: base.Add(10 * time.Minute), EndTime: base.Add(20 * time.Minute), DeltaPercent: 40, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset1},
		}
		rep, err := AttributeAntigravityByWindow(edges, nil)
		if err == nil {
			t.Fatalf("expected error for 110.0%% pooled delta, got %+v", rep)
		}
		if !strings.Contains(err.Error(), "110.0%") || !strings.Contains(err.Error(), "100%") {
			t.Errorf("unexpected error message: %v", err)
		}
	})
}

func TestAttributeAntigravity_25sLagAlignment(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	reset := base.Add(5 * time.Hour)

	edges := []*quota.EdgeRecord{
		{Plan: "antigravity", EdgeID: "e1", StartTime: base, EndTime: base.Add(1 * time.Minute), DeltaPercent: 2, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset},
		{Plan: "antigravity", EdgeID: "e2", StartTime: base.Add(1 * time.Minute), EndTime: base.Add(2 * time.Minute), DeltaPercent: 5, HeadlineWindowLabel: "Gemini", WindowMinutes: 300, ResetsAt: &reset},
	}
	segments := []local.AntigravitySegment{
		// Ran 12:00:40..12:00:50: unshifted it falls inside e1, but with +25s
		// settlement lag (12:01:05..12:01:15) it aligns to e2.
		{Session: "s-lagged", Model: "Gemini 4 Hydrogen", ReasoningLevel: "Medium", First: base.Add(40 * time.Second), Last: base.Add(50 * time.Second), Input: p64(1000), CacheRead: p64(4000), Output: p64(500)},
	}

	rep, err := AttributeAntigravityByWindow(edges, segments)
	if err != nil {
		t.Fatalf("AttributeAntigravityByWindow: %v", err)
	}
	if len(rep.Windows) != 1 {
		t.Fatalf("windows = %d, want 1", len(rep.Windows))
	}
	w := rep.Windows[0]
	if w.UnattributedEdges != 1 {
		t.Fatalf("UnattributedEdges = %d, want 1 (e1 should have no matched segment after +25s lag shift)", w.UnattributedEdges)
	}
	if len(w.Models) != 1 || w.Models[0].Edges != 1 || w.Models[0].DeltaPercent != 5 || w.Models[0].Total != 5500 {
		t.Fatalf("models = %+v, want 1 model matched to e2 (delta=5, total=5500)", w.Models)
	}
}
