package quota

// The ingest funnel decides whether a row is a quota reading with
// IsQuotaReading (not a probe-failure glyph AND carrying a window identity).
// These tests pin that every read-side consumer of the telemetry scan cache
// applies the same rule: the derived telemetryRow must carry enough of the
// row's identity for last-success, the window series, and plan health to
// agree with ingest. The negative controls are the two live shapes of a
// genuine 0% reading (antigravity's windows and deepseek's balance).

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// identitylessFixture writes one windowed reading followed by the 2026-10-13
// muse shape: a bare percent with no window, reset, label, or monetary
// reading. The bare row is newer, so any read side that judges by the glyph
// alone picks it.
func identitylessFixture(t *testing.T) (base, shellAt time.Time, path, cacheDir string) {
	t.Helper()
	base = time.Date(2026, 10, 13, 20, 17, 26, 0, time.UTC)
	shellAt = base.Add(30 * time.Second)
	_, path, cacheDir = telemetryCacheTmp(t)
	writeTelemetryAt(t, path, []string{
		`{"plan":"metamuse-coder","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":40,"window_minutes":300,"source":"ai-usagebar"}`,
		`{"plan":"metamuse-coder","timestamp":"` + shellAt.Format(time.RFC3339Nano) + `","used_percent":0,"source":"ai-usagebar (ai-usagebar)"}`,
	})
	return base, shellAt, path, cacheDir
}

// A non-glyph row with a bare percent is a no-reading on ingest, so no
// read-side consumer may treat it as a real reading. Before the cache kept
// the identity fields, the newest such row won last-success, invented an
// "unknown window" 0% series point, and became LastSuccessfulAt.
func TestIdentitylessNonGlyphRowIsNotAReadingOnTheReadSide(t *testing.T) {
	t.Run("last_success", func(t *testing.T) {
		base, _, path, cacheDir := identitylessFixture(t)
		success, err := NewTelemetryScanCache(cacheDir).LastSuccessfulReadings(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := success["metamuse-coder"]; !got.Equal(base) {
			t.Fatalf("last success = %v, want the windowed reading %v (the identity-less row is not a reading)", got, base)
		}
	})

	t.Run("window_series", func(t *testing.T) {
		_, _, path, cacheDir := identitylessFixture(t)
		series, err := NewTelemetryScanCache(cacheDir).WindowSeriesForPlan(path, "metamuse-coder", time.Time{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(series) != 1 || len(series[0].Points) != 1 || series[0].Points[0].UsedPercent != 40 {
			t.Fatalf("window series = %+v, want one 40%% point (the identity-less row contributes no point)", series)
		}
	})

	t.Run("plan_health", func(t *testing.T) {
		base, shellAt, path, cacheDir := identitylessFixture(t)
		c := NewTelemetryScanCache(cacheDir)
		success, err := c.LastSuccessfulReadings(path)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := c.LatestRows(path)
		if err != nil {
			t.Fatal(err)
		}
		now := base.Add(10 * time.Minute)
		h := healthByPlan(ComputePlanHealth(now, []string{"metamuse-coder"}, latest, success, nil, nil))["metamuse-coder"]
		if h.LastSuccessfulAt == nil || !h.LastSuccessfulAt.Equal(base) {
			t.Fatalf("last_success_at = %v, want the windowed reading %v", h.LastSuccessfulAt, base)
		}
		if h.LastTelemetryAt == nil || !h.LastTelemetryAt.Equal(shellAt) {
			t.Fatalf("last_telemetry_at = %v, want the newest (identity-less) row %v: recency still counts it", h.LastTelemetryAt, shellAt)
		}
	})
}

// A plan that genuinely reports 0% keeps its window (antigravity's windows,
// deepseek's balance), so it is a reading on every read side. The test is
// field presence, never the value.
func TestGenuineZeroWithIdentityIsStillAReadingOnTheReadSide(t *testing.T) {
	base := time.Date(2026, 10, 18, 12, 27, 57, 0, time.UTC)
	reset := base.Add(5 * time.Hour)
	cases := []struct {
		name string
		row  string
	}{
		{
			name: "windows",
			row:  `{"plan":"antigravity","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"window_minutes":300,"resets_at":"` + reset.Format(time.RFC3339Nano) + `","headline_window_label":"Gemini","source":"ai-usagebar","windows":[{"label":"Gemini","used_percent":0,"window_minutes":300,"resets_at":"` + reset.Format(time.RFC3339Nano) + `"}]}`,
		},
		{
			name: "balance",
			row:  `{"plan":"deepseek","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"balance_usd":12.34,"source":"ai-usagebar"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, path, cacheDir := telemetryCacheTmp(t)
			writeTelemetryAt(t, path, []string{tc.row})
			c := NewTelemetryScanCache(cacheDir)

			success, err := c.LastSuccessfulReadings(path)
			if err != nil {
				t.Fatal(err)
			}
			plan := ""
			for p := range success {
				plan = p
			}
			if plan == "" || !success[plan].Equal(base) {
				t.Fatalf("last success = %v, want the genuine 0%% reading at %v", success, base)
			}

			series, err := c.WindowSeriesForPlan(path, plan, time.Time{}, 0)
			if err != nil {
				t.Fatal(err)
			}
			points := 0
			for _, s := range series {
				points += len(s.Points)
			}
			if points != 1 {
				t.Fatalf("window series = %+v, want the genuine 0%% point", series)
			}

			now := base.Add(time.Minute)
			latest, err := c.LatestRows(path)
			if err != nil {
				t.Fatal(err)
			}
			h := healthByPlan(ComputePlanHealth(now, []string{plan}, latest, success, nil, nil))[plan]
			if h.LastSuccessfulAt == nil || !h.LastSuccessfulAt.Equal(base) {
				t.Fatalf("last_success_at = %v, want the genuine 0%% reading at %v", h.LastSuccessfulAt, base)
			}
		})
	}
}

// A snapshot written under the previous schema version does not carry the
// identity fields, so honoring it would silently reclassify every row that
// identifies its window only by resets_at or a monetary reading. The loader
// must reject the old version and rescan the source instead.
func TestTelemetryScanCacheIgnoresPreviousVersionWithoutIdentityFields(t *testing.T) {
	base := time.Date(2026, 10, 17, 10, 0, 0, 0, time.UTC)
	_, path, cacheDir := telemetryCacheTmp(t)
	writeTelemetryAt(t, path, []string{
		`{"plan":"deepseek","timestamp":"` + base.Format(time.RFC3339Nano) + `","used_percent":0,"balance_usd":12.34,"source":"t"}`,
	})
	c := NewTelemetryScanCache(cacheDir)
	dev, ino, size, mtime, ok := telemetryFileIdentity(path)
	if !ok {
		t.Fatal("identity unavailable")
	}
	// Version 2 is the schema that persisted no identity fields. Its row shape
	// is reproduced literally: honoring it would hide the balance reading.
	old, err := json.Marshal(telemetrySummaryDisk{
		Version: 2,
		Path:    path,
		Dev:     dev,
		Ino:     ino,
		Mtime:   mtime,
		Offset:  size,
		Plans: map[string][]telemetryRow{
			"deepseek": {{Plan: "deepseek", Timestamp: base, UsedPercent: 0}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.snapshotPath(path), old, 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := NewTelemetryScanCache(cacheDir)
	got, err := fresh.LastSuccessfulReadings(path)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.scanCount != 1 {
		t.Fatalf("a previous-version snapshot was honored (%d scans); the source must be rescanned", fresh.scanCount)
	}
	if !got["deepseek"].Equal(base) {
		t.Fatalf("rescanned source lost the balance reading: got %v, want %v", got["deepseek"], base)
	}
}
