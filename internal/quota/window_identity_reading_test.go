package quota

// A row that reports a bare percent with no window identity at all -- no
// reported window, no reset instant, no monetary reading -- is not a quota
// reading. These tests pin the producer fix on the exact live shapes: the
// 2026-10-13 "Muse Code Power Usage" zero run (226 rows, 0% with no identity)
// and the 2026-10-13T03:46:49Z openai-codex burst (30/31/35 within 1.6ms, no
// identity). They also pin the other half of the distinction: a plan that
// genuinely REPORTS 0% with its window (antigravity's 8 windows, deepseek's
// balance) is a reading and must still seed the base and edge.

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// shellReading builds a bare percent with no window identity: the shape of the
// 2026-10-13 muse rows and the codex burst, which carry only plan, timestamp,
// used_percent, source and duration.
func shellReading(plan string, ts time.Time, pct float64) *QuotaSnapshot {
	return &QuotaSnapshot{Plan: plan, Timestamp: ts, UsedPercent: pct, Source: "ai-usagebar (ai-usagebar)"}
}

// reportedZeroReading builds a genuine 0% reading: percent 0 carried with the
// windows the source reported (antigravity's live 0% with 8 windows).
func reportedZeroReading(plan string, ts time.Time, windows []QuotaWindow) *QuotaSnapshot {
	snap := &QuotaSnapshot{
		Plan:               plan,
		Timestamp:          ts,
		UsedPercent:        0,
		Windows:            windows,
		Source:             "ai-usagebar (ai-usagebar)",
		HeadlineWindowRule: headlineRuleConfigured,
	}
	if len(windows) > 0 {
		w := windows[0]
		snap.WindowMinutes = w.WindowMinutes
		snap.ResetsAt = w.ResetsAt
		snap.HeadlineWindowLabel = w.Label
	}
	return snap
}

// antigravityWindows is the live antigravity report: two 5h pools, each listed
// in both metrics and a section, plus a weekly pool. The percents are 0.
func antigravityWindows(reset time.Time) []QuotaWindow {
	return []QuotaWindow{
		{Label: "Gemini", WindowMinutes: 300, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Claude & GPT OSS", WindowMinutes: 300, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Gemini", WindowMinutes: 300, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Claude & GPT OSS", WindowMinutes: 300, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Gemini weekly", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Claude & GPT OSS weekly", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Gemini weekly", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: &reset},
		{Label: "Claude & GPT OSS weekly", WindowMinutes: 10080, UsedPercent: 0, ResetsAt: &reset},
	}
}

// (a) A zero-percent row with no window identity is not a reading: it must not
// become the comparison base and must create no edge, so the next real reading
// is measured against the last real reading.
func TestZeroWithoutWindowIdentitySeedsNoBaseAndRecordsNoEdge(t *testing.T) {
	base := time.Date(2026, 10, 13, 20, 17, 26, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("muse", base, 40, 300))

	// The live 2026-10-13 muse shape: 0% with nothing else.
	if edges := tickSnaps(t, tr, prober, shellReading("muse", base.Add(30*time.Second), 0)); len(edges) != 0 {
		t.Fatalf("a 0%% row with no window identity recorded an edge: %+v", edges)
	}
	// muse is an alias: the registry keys the plan as metamuse-coder.
	if got := tr.CurrentSnapshots()["metamuse-coder"]; got == nil || got.UsedPercent != 40 || !got.Timestamp.Equal(base) {
		t.Fatalf("last snapshot after the no-identity row = %+v, want the real 40%% reading at %v", got, base)
	}

	// The tick summary must not count the no-identity row as a success, and the
	// per-plan outcome must name it as a no-reading.
	row := lastTickSummaryRow(t, tr)
	named := false
	outcomes, _ := row["plan_outcomes"].([]any)
	for _, o := range outcomes {
		if om, ok := o.(map[string]any); ok && om["plan"] == "metamuse-coder" && om["decision"] == EdgeDecisionProbeMiss {
			named = true
		}
	}
	if !named {
		t.Errorf("the no-identity row must be named per plan as %s: %v", EdgeDecisionProbeMiss, outcomes)
	}
	if got := jsonInt(row, "plans_succeeded"); got != 0 {
		t.Errorf("plans_succeeded = %d, want 0: a no-identity row carries no reading", got)
	}

	// The recovery must be measured against 40, not against a fabricated 0.
	edges := tickSnaps(t, tr, prober, realReading("muse", base.Add(60*time.Second), 41, 300))
	if len(edges) != 1 {
		t.Fatalf("40 -> no-identity 0 -> 41 must record exactly one edge, got %d: %+v", len(edges), edges)
	}
	e := edges[0]
	if e.FromPercent != 40 || e.ToPercent != 41 || e.DeltaPercent != 1 {
		t.Fatalf("edge = %.0f->%.0f (delta %.0f), want the real 40->41 (delta +1)", e.FromPercent, e.ToPercent, e.DeltaPercent)
	}
	if !e.StartTime.Equal(base) {
		t.Errorf("edge starts at %v, want the last real reading %v", e.StartTime, base)
	}

}

// (b) A genuine 0% reading carries its window, so it IS the base and the next
// move is a real 0->1 step. Both live spellings: a reported window list and a
// monetary reading with no percentage.
func TestGenuineZeroWithIdentitySeedsBaseAndEdges(t *testing.T) {
	t.Run("windows", func(t *testing.T) {
		base := time.Date(2026, 10, 18, 12, 27, 57, 0, time.UTC)
		reset := base.Add(5 * time.Hour)
		prober := &scriptProber{}
		tr := newGapTestTracker(t, prober)
		tr.SetPollInterval(30 * time.Second)

		if edges := tickSnaps(t, tr, prober, reportedZeroReading("antigravity", base, antigravityWindows(reset))); len(edges) != 0 {
			t.Fatalf("the first reading must not record an edge, got %+v", edges)
		}
		if got := tr.CurrentSnapshots()["antigravity"]; got == nil || got.UsedPercent != 0 || len(got.Windows) != 8 {
			t.Fatalf("a reported 0%% with 8 windows must become the base, got %+v", got)
		}

		next := antigravityWindows(reset)
		next[0].UsedPercent = 1
		next[1].UsedPercent = 1
		snap := reportedZeroReading("antigravity", base.Add(30*time.Second), next)
		snap.UsedPercent = 1
		edges := tickSnaps(t, tr, prober, snap)
		// The headline edge plus one window-series edge for the second
		// 300-minute pool, which also moved 0 -> 1: every reported window is
		// its own series, so a non-headline pool's burn is logged too.
		var headline, series []*EdgeRecord
		for _, e := range edges {
			if e.WindowSeries {
				series = append(series, e)
			} else {
				headline = append(headline, e)
			}
		}
		if len(headline) != 1 || len(series) != 1 {
			t.Fatalf("a reported 0%% -> 1%% must record one headline edge and one window-series edge, got %d/%d: %+v", len(headline), len(series), edges)
		}
		if e := headline[0]; e.FromPercent != 0 || e.ToPercent != 1 || e.DeltaPercent != 1 {
			t.Fatalf("edge = %.0f->%.0f (delta %.0f), want 0->1 (delta +1)", e.FromPercent, e.ToPercent, e.DeltaPercent)
		}
		if e := series[0]; e.HeadlineWindowLabel != "Claude & GPT OSS" || e.WindowMinutes != 300 || e.DeltaPercent != 1 {
			t.Fatalf("window-series edge = %+v, want the Claude & GPT OSS 300-minute pool 0->1", e)
		}
	})

	t.Run("balance", func(t *testing.T) {
		// The live deepseek shape: used_percent 0 on every row, the reading
		// carried entirely by balance_usd.
		base := time.Date(2026, 10, 17, 22, 58, 9, 0, time.UTC)
		bal := 17.46
		prober := &scriptProber{}
		tr := newGapTestTracker(t, prober)
		tr.SetPollInterval(30 * time.Second)

		zero := &QuotaSnapshot{Plan: "deepseek", Timestamp: base, UsedPercent: 0, BalanceUSD: &bal, Source: "ai-usagebar (ai-usagebar)"}
		if edges := tickSnaps(t, tr, prober, zero); len(edges) != 0 {
			t.Fatalf("the first reading must not record an edge, got %+v", edges)
		}
		if got := tr.CurrentSnapshots()["deepseek"]; got == nil || got.BalanceUSD == nil || *got.BalanceUSD != 17.46 {
			t.Fatalf("a 0%% reading with a balance must become the base, got %+v", got)
		}

		spent := 17.40
		next := &QuotaSnapshot{Plan: "deepseek", Timestamp: base.Add(30 * time.Second), UsedPercent: 0, BalanceUSD: &spent, Source: "ai-usagebar (ai-usagebar)"}
		edges := tickSnaps(t, tr, prober, next)
		if len(edges) != 1 {
			t.Fatalf("a balance move on a genuine 0%% must record one edge, got %d: %+v", len(edges), edges)
		}
		if e := edges[0]; e.FromPercent != 0 || e.ToPercent != 0 || e.DeltaUSD == nil || *e.DeltaUSD >= 0 {
			t.Fatalf("edge = %.0f->%.0f with delta_usd %v, want the 0%% balance drop", e.FromPercent, e.ToPercent, e.DeltaUSD)
		}
	})
}

// (c) Alternating good and no-identity rows must record exactly the edges the
// good readings justify: no phantom 0->X jump and no X->0 drop.
func TestAlternatingGoodAndNoIdentityRowsRecordOnlyRealEdges(t *testing.T) {
	base := time.Date(2026, 10, 16, 0, 30, 0, 0, time.UTC)
	prober := &scriptProber{}
	tr := newGapTestTracker(t, prober)
	tr.SetPollInterval(30 * time.Second)

	tickSnaps(t, tr, prober, realReading("metamuse-coder", base, 40, 300))
	tickSnaps(t, tr, prober, shellReading("metamuse-coder", base.Add(30*time.Second), 0))
	tickSnaps(t, tr, prober, realReading("metamuse-coder", base.Add(60*time.Second), 41, 300))
	tickSnaps(t, tr, prober, shellReading("metamuse-coder", base.Add(90*time.Second), 0))
	tickSnaps(t, tr, prober, realReading("metamuse-coder", base.Add(120*time.Second), 42, 300))

	rows, err := tr.ReadEdges(0, "metamuse-coder")
	if err != nil {
		t.Fatalf("ReadEdges: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("good/no-identity alternation must record 2 edges, got %d: %+v", len(rows), rows)
	}
	// ReadEdges returns newest first.
	want := [][3]float64{{41, 42, 1}, {40, 41, 1}}
	for i, w := range want {
		e := rows[i]
		if e.FromPercent != w[0] || e.ToPercent != w[1] || e.DeltaPercent != w[2] {
			t.Errorf("edge %d = %.0f->%.0f (delta %.0f), want %.0f->%.0f (delta +%.0f)",
				i, e.FromPercent, e.ToPercent, e.DeltaPercent, w[0], w[1], w[2])
		}
	}
	for _, e := range rows {
		if e.FromPercent == 0 || e.ToPercent == 0 {
			t.Errorf("a no-identity row leaked into the edge series: %.0f->%.0f at %v", e.FromPercent, e.ToPercent, e.EndTime)
		}
	}
}

// The live persisted shape: a Muse Code "Power Usage" base is a bare 0% with no
// window identity (the 2026-10-13T20:55:56Z muse row, which the registry aliases
// onto metamuse-coder). Seeding it would fabricate a 0->X edge on the first real
// reading after deploy.
func TestPersistedZeroWithoutWindowIdentitySeedsNoBase(t *testing.T) {
	base := time.Date(2026, 10, 13, 20, 55, 56, 0, time.UTC)
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	state := `{"last_snapshots":{` +
		`"metamuse-coder":{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"plan_type":"Muse Code Power Usage","source":"ai-usagebar (ai-usagebar)","duration_secs":0.32}` +
		`},"last_edge_times":{},"updated":"` + base.Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(dbDir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	prober := &scriptProber{}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetPollInterval(30 * time.Second)

	if edges := tickSnaps(t, tr, prober, realReading("metamuse-coder", base.Add(time.Minute), 55, 300)); len(edges) != 0 {
		t.Fatalf("a persisted no-identity base must not seed the comparison base, got %d edge(s): %.0f->%.0f", len(edges), edges[0].FromPercent, edges[0].ToPercent)
	}
	mustNoEdges(t, tr, "metamuse-coder", "a first real reading after a persisted no-identity row")
}

// The control: a persisted REAL 0% reading still seeds the base, so the guard
// cannot silently discard legitimate zero-percent state.
func TestPersistedReportedZeroStillSeedsComparisonBase(t *testing.T) {
	base := time.Date(2026, 10, 18, 12, 27, 57, 0, time.UTC)
	dbDir := t.TempDir()
	t.Setenv("TOKENBADGER_DB_DIR", dbDir)
	state := `{"last_snapshots":{` +
		`"antigravity":{"plan":"antigravity","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"window_minutes":300,"resets_at":"` + base.Add(5*time.Hour).Format(time.RFC3339) + `","source":"ai-usagebar (ai-usagebar)"}` +
		`},"last_edge_times":{},"updated":"` + base.Format(time.RFC3339Nano) + `"}`
	if err := os.WriteFile(filepath.Join(dbDir, "quota_state.json"), []byte(state), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}
	reg, err := NewRegistry(filepath.Join(t.TempDir(), "quota_config.json"))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	prober := &scriptProber{}
	tr, err := NewTracker(reg, prober, nil)
	if err != nil {
		t.Fatalf("NewTracker: %v", err)
	}
	tr.SetPollInterval(30 * time.Second)

	edges := tickSnaps(t, tr, prober, realReading("antigravity", base.Add(time.Minute), 1, 300))
	if len(edges) != 1 {
		t.Fatalf("a persisted reported 0%% must seed the base, got %d edge(s): %+v", len(edges), edges)
	}
	if e := edges[0]; e.FromPercent != 0 || e.ToPercent != 1 {
		t.Errorf("edge = %.0f->%.0f, want the seeded 0->1", e.FromPercent, e.ToPercent)
	}
}
