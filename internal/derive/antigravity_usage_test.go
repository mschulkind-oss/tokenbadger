package derive

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestComputeAntigravityUsageAdditiveConservationAndNullSchema(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		// Pre-reset edge must be excluded by automatic active window.
		{EdgeID: "old", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(-2 * time.Hour), EndTime: base.Add(-90 * time.Minute), DeltaPercent: 50},
		{EdgeID: "rst", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(-30 * time.Minute), EndTime: base, DeltaPercent: -50, IsReset: true},
		// Active window consumption edges: 10% shared (3:1 tokens) + 4% unmatched = 14% observed.
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(1 * time.Minute), EndTime: base.Add(10 * time.Minute), DeltaPercent: 10},
		{EdgeID: "e2", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(20 * time.Minute), EndTime: base.Add(25 * time.Minute), DeltaPercent: 4},
		// Weekly edge must be excluded when --window current.
		{EdgeID: "w1", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base.Add(1 * time.Minute), EndTime: base.Add(10 * time.Minute), DeltaPercent: 2},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(2 * time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(300), CacheRead: p64(0), Output: p64(0)},
		{Session: "s2", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 3.8 Flash", ReasoningLevel: "Low", First: base.Add(3 * time.Minute), Last: base.Add(6 * time.Minute), Metered: 1, Input: p64(100), CacheRead: p64(0), Output: p64(0)},
	}
	rep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "workspace"})
	if err != nil {
		t.Fatalf("ComputeAntigravityUsage: %v", err)
	}
	if rep.SchemaVersion != 1 || rep.ObservedDeltaPercent != 14 || rep.UnattributedDeltaPercent != 4 || rep.UnattributedEdges != 1 {
		t.Fatalf("unexpected header: %+v", rep)
	}
	sum := rep.UnattributedDeltaPercent
	for _, r := range rep.Rows {
		sum += r.DeltaPercent
	}
	if math.Abs(sum-rep.ObservedDeltaPercent) > 1e-9 {
		t.Fatalf("conservation violated: sum=%.9f observed=%.9f", sum, rep.ObservedDeltaPercent)
	}
	if len(rep.Rows) != 1 || rep.Rows[0].Model != nil || rep.Rows[0].Session != nil {
		t.Fatalf("multi-model/session workspace row must emit nil model & session, got %+v", rep.Rows)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rows := doc["rows"].([]any)
	row0 := rows[0].(map[string]any)
	for _, k := range []string{"model", "reasoning_level", "session"} {
		v, ok := row0[k]
		if !ok || v != nil {
			t.Fatalf("expected explicit JSON null for %q, present=%v val=%v", k, ok, v)
		}
	}
}

func TestComputeAntigravityUsageByModelSessionProjectAndRanking(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 12},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(1 * time.Minute), Last: base.Add(3 * time.Minute), Metered: 1, Input: p64(300), CacheRead: p64(0), Output: p64(0)},
		{Session: "s2", Workspace: "/home/u/code/alpha/wt1", Repo: "code/alpha", Model: "Gemini 3.8 Flash", ReasoningLevel: "Low", First: base.Add(4 * time.Minute), Last: base.Add(6 * time.Minute), Metered: 1, Input: p64(100), CacheRead: p64(0), Output: p64(0)},
	}

	// --by model: 3:1 split -> 9.0% and 3.0%
	mRep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "model"})
	if err != nil {
		t.Fatalf("by model: %v", err)
	}
	if len(mRep.Rows) != 2 {
		t.Fatalf("by model rows = %d, want 2", len(mRep.Rows))
	}
	if mRep.Rows[0].Rank != 1 || *mRep.Rows[0].Key != "Gemini 4 Argon" || math.Abs(mRep.Rows[0].DeltaPercent-9.0) > 1e-9 {
		t.Fatalf("row 0 = %+v", mRep.Rows[0])
	}
	if mRep.Rows[0].Project == nil || *mRep.Rows[0].Project != "code/alpha" {
		t.Fatalf("row 0 project = %v, want code/alpha", mRep.Rows[0].Project)
	}
	if mRep.Rows[1].Rank != 2 || *mRep.Rows[1].Key != "Gemini 3.8 Flash" || math.Abs(mRep.Rows[1].DeltaPercent-3.0) > 1e-9 {
		t.Fatalf("row 1 = %+v", mRep.Rows[1])
	}

	// --by session: 2 rows, each with single workspace/project/model/level
	sRep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "session"})
	if err != nil {
		t.Fatalf("by session: %v", err)
	}
	if len(sRep.Rows) != 2 || *sRep.Rows[0].Session != "s1" || *sRep.Rows[0].Workspace != "/home/u/code/alpha" {
		t.Fatalf("by session unexpected: %+v", sRep.Rows)
	}

	// --by project: both worktrees collapse into code/alpha, workspace becomes null
	pRep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "project"})
	if err != nil {
		t.Fatalf("by project: %v", err)
	}
	if len(pRep.Rows) != 1 || *pRep.Rows[0].Key != "code/alpha" || pRep.Rows[0].Workspace != nil || math.Abs(pRep.Rows[0].DeltaPercent-12.0) > 1e-9 {
		t.Fatalf("by project unexpected: %+v", pRep.Rows)
	}
}

func TestComputeAntigravityUsageUnmeteredAndMixedEdges(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		// e1: unmetered-only (equal split 5% / 2 = 2.5% each)
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 5},
		// e2: mixed metered + unmetered (metered gets 100% of 6%, unmetered gets 0%)
		{EdgeID: "e2", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(20 * time.Minute), EndTime: base.Add(30 * time.Minute), DeltaPercent: 6},
	}
	segs := []local.AntigravitySegment{
		{Session: "u1", Workspace: "/home/u/code/u1", Repo: "code/u1", Model: "Gemini 4 Argon", First: base.Add(1 * time.Minute), Last: base.Add(2 * time.Minute), Metered: 0},
		{Session: "u2", Workspace: "/home/u/code/u2", Repo: "code/u2", Model: "Gemini 4 Argon", First: base.Add(3 * time.Minute), Last: base.Add(4 * time.Minute), Metered: 0},
		{Session: "m1", Workspace: "/home/u/code/m1", Repo: "code/m1", Model: "Gemini 4 Argon", First: base.Add(21 * time.Minute), Last: base.Add(23 * time.Minute), Metered: 1, Input: p64(500), CacheRead: p64(0), Output: p64(100)},
		{Session: "u3", Workspace: "/home/u/code/u3", Repo: "code/u3", Model: "Gemini 4 Argon", First: base.Add(24 * time.Minute), Last: base.Add(25 * time.Minute), Metered: 0},
	}

	rep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "session"})
	if err != nil {
		t.Fatalf("ComputeAntigravityUsage: %v", err)
	}
	if math.Abs(rep.AttributedDeltaPercent-11.0) > 1e-9 || rep.UnattributedDeltaPercent != 0 {
		t.Fatalf("attributed=%.9f unattributed=%.9f", rep.AttributedDeltaPercent, rep.UnattributedDeltaPercent)
	}
	byKey := map[string]AntigravityUsageRow{}
	for _, r := range rep.Rows {
		byKey[*r.Key] = r
	}
	if r := byKey["m1"]; r.DeltaPercent != 6.0 || r.EvidenceGrain != "agy-brain-transcript" || *r.Tokens.Total != 600 {
		t.Fatalf("m1 row = %+v", r)
	}
	if r := byKey["u1"]; r.DeltaPercent != 2.5 || r.EvidenceGrain != "agy-brain-transcript-unmetered" || r.Tokens.Total != nil {
		t.Fatalf("u1 row = %+v", r)
	}
	if r := byKey["u3"]; r.DeltaPercent != 0.0 || r.EvidenceGrain != "agy-brain-transcript-unmetered" || r.Tokens.Total != nil {
		t.Fatalf("u3 row = %+v", r)
	}
}

func TestComputeAntigravityUsageWeeklyGapRecoveryAndExplicitBounds(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "w-rst", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base.Add(-48 * time.Hour), EndTime: base.Add(-47 * time.Hour), DeltaPercent: -100, IsReset: true},
		{EdgeID: "w1", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base.Add(-10 * time.Hour), EndTime: base.Add(-9 * time.Hour), DeltaPercent: 3},
		// GapRecovery must NOT act as an automatic active-window boundary.
		{EdgeID: "w-gap", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base.Add(-5 * time.Hour), EndTime: base.Add(-4 * time.Hour), DeltaPercent: 1, GapRecovery: true},
		{EdgeID: "w2", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 2},
		// Current window edge must be excluded by --window weekly.
		{EdgeID: "c1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 5},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 4 Argon", First: base.Add(-10 * time.Hour), Last: base.Add(-9 * time.Hour), Metered: 1, Input: p64(100), CacheRead: p64(0), Output: p64(0)},
		{Session: "s2", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 4 Argon", First: base.Add(1 * time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(100), CacheRead: p64(0), Output: p64(0)},
	}

	rep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "weekly", By: "workspace"})
	if err != nil {
		t.Fatalf("weekly: %v", err)
	}
	if rep.WindowMinutes == nil || *rep.WindowMinutes != 10080 {
		t.Fatalf("window_minutes = %v, want 10080", rep.WindowMinutes)
	}
	// Both w1 (3%) and w2 (2%) are after w-rst and not truncated by w-gap.
	if math.Abs(rep.ObservedDeltaPercent-5.0) > 1e-9 || rep.ConsumptionEdges != 2 {
		t.Fatalf("observed=%.9f edges=%d, want 5.0 and 2", rep.ObservedDeltaPercent, rep.ConsumptionEdges)
	}

	// Explicit [since, until) bounds exclude w1 and include only w2.
	rep2, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{
		Window: "weekly",
		By:     "workspace",
		Since:  base.Add(-1 * time.Hour),
		Until:  base.Add(1 * time.Hour),
	})
	if err != nil {
		t.Fatalf("explicit bounds: %v", err)
	}
	if math.Abs(rep2.ObservedDeltaPercent-2.0) > 1e-9 || rep2.ConsumptionEdges != 1 {
		t.Fatalf("explicit observed=%.9f edges=%d, want 2.0 and 1", rep2.ObservedDeltaPercent, rep2.ConsumptionEdges)
	}
}

func TestComputeAntigravityUsageDegenerateAndErrors(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)

	// Zero consumption edges
	rep, err := ComputeAntigravityUsage(nil, nil, AntigravityUsageOptions{Window: "current", By: "workspace"})
	if err != nil {
		t.Fatalf("zero edges: %v", err)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal zero edges: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc["rows"] == nil || doc["notes"] == nil {
		t.Fatalf("rows and notes must be non-nil JSON arrays, got rows=%v notes=%v", doc["rows"], doc["notes"])
	}
	for _, k := range []string{"window_minutes", "since", "until", "unattributed_share_of_consumed_percent", "evidence_grain"} {
		if v, ok := doc[k]; !ok || v != nil {
			t.Fatalf("expected explicit JSON null for %q, present=%v val=%v", k, ok, v)
		}
	}

	// Edges with zero matching segments
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 7},
	}
	rep2, err := ComputeAntigravityUsage(edges, nil, AntigravityUsageOptions{Window: "current", By: "workspace"})
	if err != nil {
		t.Fatalf("unmatched edges: %v", err)
	}
	if rep2.ObservedDeltaPercent != 7 || rep2.UnattributedDeltaPercent != 7 || rep2.UnattributedEdges != 1 || rep2.EvidenceGrain != nil || len(rep2.Rows) != 0 {
		t.Fatalf("unexpected unmatched report: %+v", rep2)
	}

	// Render text
	var buf bytes.Buffer
	RenderAntigravityUsageText(&buf, rep2)
	if !strings.Contains(buf.String(), "antigravity") || !strings.Contains(buf.String(), "7.0%") {
		t.Fatalf("unexpected rendered text:\n%s", buf.String())
	}

	// Error: until <= since
	if _, err := ComputeAntigravityUsage(edges, nil, AntigravityUsageOptions{
		Window: "current",
		By:     "workspace",
		Since:  base,
		Until:  base,
	}); err == nil {
		t.Fatalf("expected error for until <= since")
	}
}

func TestDedupeAntigravitySegmentsPreservesWorkspaceOnTie(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	segs := []local.AntigravitySegment{
		{Session: "s1", Repo: "code/alpha", Workspace: "", Model: "Gemini 4 Argon", First: base, Last: base.Add(time.Minute), Steps: 1},
		{Session: "s1", Repo: "code/alpha", Workspace: "/home/u/code/alpha", Model: "Gemini 4 Argon", First: base, Last: base.Add(time.Minute), Steps: 1},
	}
	out := dedupeAntigravitySegments(segs)
	if len(out) != 1 || out[0].Workspace != "/home/u/code/alpha" {
		t.Fatalf("expected Workspace preserved on rankRepo tie, got %+v", out)
	}
}

func TestSelectAntigravityWindowSeries_SeparatesSameMinutePools(t *testing.T) {
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "g1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", WindowGroup: "gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 60},
		{EdgeID: "c1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Claude & GPT OSS", WindowGroup: "claude", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 60},
	}
	rep, err := ComputeAntigravityUsage(edges, nil, AntigravityUsageOptions{Window: "current", By: "workspace"})
	if err != nil {
		t.Fatalf("ComputeAntigravityUsage: %v", err)
	}
	if rep.ObservedDeltaPercent != 60 {
		t.Fatalf("ObservedDeltaPercent = %v, want 60 (pools must not be summed to 120%%)", rep.ObservedDeltaPercent)
	}
}
