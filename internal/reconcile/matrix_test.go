package reconcile

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSourceCatalogAndProviderProfiles(t *testing.T) {
	t.Parallel()

	sources := SourceCatalog()
	if len(sources) != 5 {
		t.Fatalf("len(SourceCatalog()) = %d, want 5", len(sources))
	}
	wantCodes := []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceWire, SourceQuota}
	for i, want := range wantCodes {
		if sources[i].Code != want {
			t.Fatalf("sources[%d].Code = %q, want %q", i, sources[i].Code, want)
		}
		if sources[i].Label == "" || sources[i].Description == "" {
			t.Fatalf("sources[%d] missing label or description: %+v", i, sources[i])
		}
	}

	profiles := DefaultProviderProfiles()
	wantProviders := []string{"openrouter", "antigravity", "openai-codex", "claude", "bedrock", "github-copilot"}
	if len(profiles) != len(wantProviders) {
		t.Fatalf("len(DefaultProviderProfiles()) = %d, want %d", len(profiles), len(wantProviders))
	}
	for i, name := range wantProviders {
		if profiles[i].Provider != name {
			t.Fatalf("profiles[%d].Provider = %q, want %q", i, profiles[i].Provider, name)
		}
		if len(profiles[i].Sources) == 0 {
			t.Fatalf("profiles[%d] (%s) has no configured sources", i, name)
		}
	}

	orProfile, ok := LookupProviderProfile("openrouter")
	if !ok {
		t.Fatal("LookupProviderProfile(openrouter) = false, want true")
	}
	if !slices.Equal(orProfile.Sources, []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceWire}) {
		t.Fatalf("openrouter sources = %v, want [P S T W]", orProfile.Sources)
	}

	agyProfile, ok := LookupProviderProfile("antigravity")
	if !ok {
		t.Fatal("LookupProviderProfile(antigravity) = false, want true")
	}
	if !slices.Equal(agyProfile.Sources, []SourceCode{SourceSession, SourceTracker, SourceWire, SourceQuota}) {
		t.Fatalf("antigravity sources = %v, want [S T W Q]", agyProfile.Sources)
	}

	codexProfile, ok := LookupProviderProfile("openai-codex")
	if !ok {
		t.Fatal("LookupProviderProfile(openai-codex) = false, want true")
	}
	if !slices.Equal(codexProfile.Sources, []SourceCode{SourceSession, SourceTracker, SourceWire, SourceQuota}) {
		t.Fatalf("openai-codex sources = %v, want [S T W Q]", codexProfile.Sources)
	}
}

func TestBuildProviderMatrixAsymmetricAndWindows(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 16, 18, 20, 0, 0, time.UTC)
	t4 := time.Date(2026, 12, 16, 18, 25, 0, 0, time.UTC)

	input := ProviderMatrixInput{
		Provider: "openrouter",
		Sources: []SourceDataset{
			{
				Code:      SourceProvider,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-old", Timestamp: t1},
					{ID: "req-1", Timestamp: t2},
					{ID: "req-2", Timestamp: t3},
					{ID: "req-3", Timestamp: t4},
				},
			},
			{
				Code:      SourceSession,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-old", Timestamp: t1},
					{ID: "req-1", Timestamp: t2},
					{ID: "req-only-s", Timestamp: t3},
				},
			},
			{
				Code:      SourceTracker,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-1", Timestamp: t2},
					{ID: "req-2", Timestamp: t3},
					{ID: "req-3", Timestamp: t4},
				},
			},
			{
				Code:      SourceWire,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-1", Timestamp: t2},
					{ID: "req-2", Timestamp: t3},
				},
			},
		},
	}

	m := BuildProviderMatrix(input)

	// AllTime checks: asymmetric denominators and unmatched counts.
	if m.AllTime.RowTotal[SourceProvider] != 4 {
		t.Fatalf("AllTime RowTotal[P] = %d, want 4", m.AllTime.RowTotal[SourceProvider])
	}
	if m.AllTime.RowTotal[SourceWire] != 2 {
		t.Fatalf("AllTime RowTotal[W] = %d, want 2", m.AllTime.RowTotal[SourceWire])
	}

	// Diagonal must be empty / marked diagonal.
	for _, code := range []SourceCode{SourceProvider, SourceSession, SourceTracker, SourceWire} {
		cell := m.AllTime.Cell(code, code)
		if !cell.Diagonal {
			t.Fatalf("AllTime cell (%s,%s).Diagonal = false, want true", code, code)
		}
	}

	// Asymmetric check: P->W vs W->P
	pw := m.AllTime.Cell(SourceProvider, SourceWire)
	wp := m.AllTime.Cell(SourceWire, SourceProvider)
	if pw.RowTotal != 4 || pw.Matched != 2 || pw.Unmatched != 2 || pw.ErrorPct != 50 {
		t.Fatalf("AllTime P->W = %+v, want RowTotal=4 Matched=2 Unmatched=2 ErrorPct=50", pw)
	}
	if wp.RowTotal != 2 || wp.Matched != 2 || wp.Unmatched != 0 || wp.ErrorPct != 0 {
		t.Fatalf("AllTime W->P = %+v, want RowTotal=2 Matched=2 Unmatched=0 ErrorPct=0", wp)
	}

	// Overlap / GoodPeriod window is bounded by [max(min_ts), min(max_ts)] across available sources:
	// W starts at t2 and ends at t3, so P's t1 (before W) and t4 (after W) are excluded.
	if !m.OverlapStart.Equal(t2) || !m.OverlapEnd.Equal(t3) {
		t.Fatalf("Overlap window = [%s, %s], want [%s, %s]", m.OverlapStart, m.OverlapEnd, t2, t3)
	}
	if !m.GoodPeriod.Start.Equal(t2) || !m.GoodPeriod.End.Equal(t3) {
		t.Fatalf("GoodPeriod = [%s, %s], want [%s, %s]", m.GoodPeriod.Start, m.GoodPeriod.End, t2, t3)
	}
	if m.GoodPeriod.StartReason == "" || m.GoodPeriod.EndReason == "" {
		t.Fatalf("GoodPeriod missing start/end reason: %+v", m.GoodPeriod)
	}
	if m.GoodPeriod.ExcludedCount[SourceProvider] != 2 {
		t.Fatalf("GoodPeriod.ExcludedCount[P] = %d, want 2", m.GoodPeriod.ExcludedCount[SourceProvider])
	}

	// In GoodPeriod [t2, t3], P has 2 rows (req-1, req-2), S has 2 (req-1, req-only-s), T has 2, W has 2.
	ovPS := m.Overlap.Cell(SourceProvider, SourceSession)
	if ovPS.RowTotal != 2 || ovPS.Matched != 1 || ovPS.Unmatched != 1 {
		t.Fatalf("Overlap P->S = %+v, want RowTotal=2 Matched=1 Unmatched=1", ovPS)
	}
	ovPW := m.Overlap.Cell(SourceProvider, SourceWire)
	if ovPW.RowTotal != 2 || ovPW.Matched != 2 || ovPW.Unmatched != 0 {
		t.Fatalf("Overlap P->W = %+v, want RowTotal=2 Matched=2 Unmatched=0", ovPW)
	}
	ovSP := m.Overlap.Cell(SourceSession, SourceProvider)
	if ovSP.RowTotal != 2 || ovSP.Matched != 1 || ovSP.Unmatched != 1 || ovSP.ErrorPct != 50 {
		t.Fatalf("Overlap S->P = %+v, want RowTotal=2 Matched=1 Unmatched=1 ErrorPct=50", ovSP)
	}
}

func TestBuildProviderMatrixExplicitGoodPeriod(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 16, 18, 15, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 16, 18, 25, 0, 0, time.UTC)
	since := time.Date(2026, 12, 16, 18, 12, 0, 0, time.UTC)
	until := time.Date(2026, 12, 16, 18, 20, 0, 0, time.UTC)

	m := BuildProviderMatrix(ProviderMatrixInput{
		Provider:   "openrouter",
		GoodSince:  &since,
		GoodUntil:  &until,
		GoodReason: "post-deploy collector fix",
		Sources: []SourceDataset{
			{
				Code:      SourceProvider,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-1", Timestamp: t1},
					{ID: "req-2", Timestamp: t2},
					{ID: "req-3", Timestamp: t3},
				},
			},
			{
				Code:      SourceWire,
				Available: true,
				JoinKey:   "request_id",
				Records: []MatrixRecord{
					{ID: "req-1", Timestamp: t1},
					{ID: "req-2", Timestamp: t2},
					{ID: "req-3", Timestamp: t3},
				},
			},
		},
	})

	if !m.GoodPeriod.Start.Equal(since) || !m.GoodPeriod.End.Equal(until) {
		t.Fatalf("GoodPeriod = [%s, %s], want [%s, %s]", m.GoodPeriod.Start, m.GoodPeriod.End, since, until)
	}
	if !strings.Contains(m.GoodPeriod.StartReason, "post-deploy collector fix") {
		t.Fatalf("StartReason = %q, want mention of post-deploy collector fix", m.GoodPeriod.StartReason)
	}
	if m.GoodPeriod.ExcludedCount[SourceProvider] != 2 {
		t.Fatalf("ExcludedCount[P] = %d, want 2", m.GoodPeriod.ExcludedCount[SourceProvider])
	}
	pw := m.Overlap.Cell(SourceProvider, SourceWire)
	if pw.RowTotal != 1 || pw.Matched != 1 || pw.Unmatched != 0 {
		t.Fatalf("Overlap P->W = %+v, want RowTotal=1 Matched=1 Unmatched=0", pw)
	}

	table := RenderMatrixTable(m, MatrixWindowOverlap)
	for _, want := range []string{"Good Period:", "Why:", "post-deploy collector fix", "excluded=2"} {
		if !strings.Contains(table, want) {
			t.Fatalf("RenderMatrixTable missing %q in:\n%s", want, table)
		}
	}
}

func TestBuildProviderMatrixUnavailableAndDigestDeterminism(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)

	a := BuildProviderMatrix(ProviderMatrixInput{
		Provider: "openai-codex",
		Sources: []SourceDataset{
			{
				Code:      SourceSession,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-1", Timestamp: t1},
					{ID: "s-2", Timestamp: t2},
				},
			},
			{
				Code:      SourceTracker,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-1", Timestamp: t1},
				},
			},
			{
				Code:        SourceWire,
				Available:   false,
				Unavailable: "wire-usage.jsonl not configured",
			},
			{
				Code:      SourceQuota,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-1", Timestamp: t1},
					{ID: "s-2", Timestamp: t2},
				},
			},
		},
	})

	// Same data in shuffled order should yield identical DigestSHA256.
	b := BuildProviderMatrix(ProviderMatrixInput{
		Provider: "openai-codex",
		Sources: []SourceDataset{
			{
				Code:      SourceQuota,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-2", Timestamp: t2},
					{ID: "s-1", Timestamp: t1},
				},
			},
			{
				Code:        SourceWire,
				Available:   false,
				Unavailable: "wire-usage.jsonl not configured",
			},
			{
				Code:      SourceTracker,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-1", Timestamp: t1},
				},
			},
			{
				Code:      SourceSession,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "s-2", Timestamp: t2},
					{ID: "s-1", Timestamp: t1},
				},
			},
		},
	})

	if a.DigestSHA256 == "" {
		t.Fatal("DigestSHA256 is empty")
	}
	if a.DigestSHA256 != b.DigestSHA256 {
		t.Fatalf("DigestSHA256 mismatch across shuffled input: %s vs %s", a.DigestSHA256, b.DigestSHA256)
	}

	sw := a.Overlap.Cell(SourceSession, SourceWire)
	if sw.Available {
		t.Fatalf("S->W Available = true, want false when W is unavailable")
	}
	ws := a.Overlap.Cell(SourceWire, SourceSession)
	if ws.Available {
		t.Fatalf("W->S Available = true, want false when W is unavailable")
	}

	table := RenderMatrixTable(a, MatrixWindowOverlap)
	for _, want := range []string{"openai-codex", "overlap", "—", "n/a", "Key:", "P =", "S =", "T =", "W =", "Q ="} {
		if !strings.Contains(table, want) {
			t.Fatalf("RenderMatrixTable missing %q in:\n%s", want, table)
		}
	}
}

func TestBuildProviderMatrixPartialDayOverlap(t *testing.T) {
	tEarly := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	tWStart := time.Date(2026, 12, 17, 5, 30, 0, 0, time.UTC)
	tSInWindow := time.Date(2026, 12, 17, 6, 0, 0, 0, time.UTC)
	tWEnd := time.Date(2026, 12, 17, 6, 30, 0, 0, time.UTC)

	m := BuildProviderMatrix(ProviderMatrixInput{
		Provider: "antigravity",
		Sources: []SourceDataset{
			{
				Code:      SourceSession,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "2026-12-17", Timestamp: tEarly},
					{ID: "2026-12-17", Timestamp: tSInWindow},
				},
			},
			{
				Code:      SourceWire,
				Available: true,
				JoinKey:   "session_day",
				Records: []MatrixRecord{
					{ID: "2026-12-17", Timestamp: tWStart},
					{ID: "2026-12-17", Timestamp: tWEnd},
				},
			},
		},
	})

	cell := m.Overlap.Cell(SourceSession, SourceWire)
	if cell.RowTotal != 1 || cell.Matched != 1 || cell.Unmatched != 0 {
		t.Fatalf("partial-day overlap S->W = %+v, want RowTotal=1 Matched=1 Unmatched=0", cell)
	}
}
