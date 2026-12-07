package derive

import (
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
