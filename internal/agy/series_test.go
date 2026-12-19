package agy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTranscript(t *testing.T, dir, rel string, lines []string, modTime time.Time) string {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if !modTime.IsZero() {
		if err := os.Chtimes(p, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestBuildSeriesDedupWindowFallbackAndLargeLines(t *testing.T) {
	tmp := t.TempDir()
	realRoot := filepath.Join(tmp, "real")
	linkRoot := filepath.Join(tmp, "links")
	if err := os.MkdirAll(linkRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	wsAlpha := filepath.Join(realRoot, "alpha")
	brainAlpha := filepath.Join(wsAlpha, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")
	// Symlink in linkRoot pointing to the exact same wsAlpha workspace.
	if err := os.Symlink(wsAlpha, filepath.Join(linkRoot, "alpha")); err != nil {
		t.Fatal(err)
	}

	wsBeta := filepath.Join(realRoot, "beta")
	brainBeta := filepath.Join(wsBeta, ".yolo", "home", "gemini", "antigravity-cli", "brain")

	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 6, 5, 0, 0, 0, time.UTC) // 2026-12-06 00:00 EST
	to := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)   // 2026-12-08 00:00 EST
	now := time.Date(2026, 12, 7, 22, 0, 0, 0, loc)

	// Huge line (> 64 KiB) to verify Reader handles arbitrary line lengths.
	pad := strings.Repeat("x", 80*1024)
	// Alpha conv1 has BOTH transcript_full.jsonl and transcript.jsonl: only transcript_full.jsonl must be read.
	writeTranscript(t, brainAlpha, filepath.Join("conv1", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-06T04:59:59Z","input_tokens":999000,"output_tokens":999000}`, // before window
		`{"created_at":"2026-12-06T12:00:00Z","input_tokens":1500000,"cache_read_tokens":2000000,"output_tokens":500000,"blob":"` + pad + `"}`,
		`{"created_at":"2026-12-07T15:00:00Z","input_tokens":3000000,"cache_read_tokens":1000000,"output_tokens":1000000}`,
		`{"created_at":"2026-12-08T05:00:00Z","input_tokens":888000,"output_tokens":888000}`, // at exclusive end
	}, to)
	writeTranscript(t, brainAlpha, filepath.Join("conv1", ".system_generated", "logs", "transcript.jsonl"), []string{
		`{"created_at":"2026-12-07T15:00:00Z","input_tokens":7770000,"output_tokens":7770000}`,
	}, to)

	// Alpha conv2 has old mtime before `from`: fast-skipped even if line says inside window.
	writeTranscript(t, brainAlpha, filepath.Join("conv2-old", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T15:00:00Z","input_tokens":5550000,"output_tokens":5550000}`,
	}, from.Add(-time.Hour))

	// Beta conv1 has only transcript.jsonl fallback.
	writeTranscript(t, brainBeta, filepath.Join("conv1", ".system_generated", "logs", "transcript.jsonl"), []string{
		`{"created_at":"2026-12-07T18:00:00Z","input_tokens":1000000,"cache_read_tokens":500000,"output_tokens":250000}`,
	}, to)

	profPath := filepath.Join(tmp, "profile.json")
	profBody, _ := json.Marshal(map[string]any{
		"version":         1,
		"timezone":        "America/New_York",
		"collectionPaths": []string{realRoot, linkRoot},
		"ignoreNames":     []string{".tillr"},
	})
	if err := os.WriteFile(profPath, profBody, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))

	payload, err := BuildSeries(SeriesOptions{
		From:        from,
		To:          to,
		Location:    loc,
		Timezone:    "America/New_York",
		Now:         now,
		ProfilePath: profPath,
	})
	if err != nil {
		t.Fatalf("BuildSeries failed: %v", err)
	}

	if payload.Version != ChartVersion {
		t.Fatalf("version = %q, want %q", payload.Version, ChartVersion)
	}
	if len(payload.Intervals) != 2 {
		t.Fatalf("intervals = %d, want 2: %+v", len(payload.Intervals), payload.Intervals)
	}
	if len(payload.Series) != 2 {
		t.Fatalf("series = %d, want 2: %+v", len(payload.Series), payload.Series)
	}

	// Sorted descending by total uncached: alpha (6.0M) then beta (1.25M).
	if payload.Series[0].Dimensions["project"] != "alpha" {
		t.Fatalf("first series = %q, want alpha", payload.Series[0].Dimensions["project"])
	}
	gotAlphaUncached := payload.Series[0].Metrics[metricUncachedMtok].Values
	if gotAlphaUncached[0] != "2.000" || gotAlphaUncached[1] != "4.000" {
		t.Fatalf("alpha uncached values = %v, want [2.000 4.000]", gotAlphaUncached)
	}
	gotAlphaAll := payload.Series[0].Metrics[metricAllMtok].Values
	if gotAlphaAll[0] != "4.000" || gotAlphaAll[1] != "5.000" {
		t.Fatalf("alpha all values = %v, want [4.000 5.000]", gotAlphaAll)
	}
	gotAlphaOut := payload.Series[0].Metrics[metricOutputMtok].Values
	if gotAlphaOut[0] != "0.500" || gotAlphaOut[1] != "1.000" {
		t.Fatalf("alpha output values = %v, want [0.500 1.000]", gotAlphaOut)
	}

	if payload.Series[1].Dimensions["project"] != "beta" {
		t.Fatalf("second series = %q, want beta", payload.Series[1].Dimensions["project"])
	}
	gotBetaUncached := payload.Series[1].Metrics[metricUncachedMtok].Values
	if gotBetaUncached[0] != "0.000" || gotBetaUncached[1] != "1.250" {
		t.Fatalf("beta uncached values = %v, want [0.000 1.250]", gotBetaUncached)
	}
}

func TestBuildSeriesDisambiguatesCollidingBasenamesAndEmptyWindow(t *testing.T) {
	tmp := t.TempDir()
	ws1 := filepath.Join(tmp, "org1", "app")
	ws2 := filepath.Join(tmp, "org2", "app")
	b1 := filepath.Join(ws1, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")
	b2 := filepath.Join(ws2, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")

	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	writeTranscript(t, b1, filepath.Join("c1", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T14:00:00Z","input_tokens":1000000,"output_tokens":0}`,
	}, now)
	writeTranscript(t, b2, filepath.Join("c1", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T14:00:00Z","input_tokens":500000,"output_tokens":0}`,
	}, now)

	profPath := filepath.Join(tmp, "profile.json")
	profBody, _ := json.Marshal(map[string]any{
		"version":    1,
		"workspaces": []string{ws1, ws2},
	})
	if err := os.WriteFile(profPath, profBody, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))

	payload, err := BuildSeries(SeriesOptions{
		From:        time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		To:          time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC),
		Location:    time.UTC,
		Timezone:    "UTC",
		Now:         now,
		ProfilePath: profPath,
	})
	if err != nil {
		t.Fatalf("BuildSeries failed: %v", err)
	}
	if len(payload.Series) != 2 {
		t.Fatalf("series = %d, want 2", len(payload.Series))
	}
	l0 := payload.Series[0].Dimensions["project"]
	l1 := payload.Series[1].Dimensions["project"]
	if l0 == l1 || l0 != "org1/app" || l1 != "org2/app" {
		t.Fatalf("disambiguated labels = (%q, %q), want (org1/app, org2/app)", l0, l1)
	}
	if payload.Series[0].ID == payload.Series[1].ID {
		t.Fatalf("series IDs must be distinct, got %q", payload.Series[0].ID)
	}

	// Empty window (zero usage in range) returns valid empty series with non-empty intervals.
	emptyPayload, err := BuildSeries(SeriesOptions{
		From:        time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		To:          time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		Location:    time.UTC,
		Timezone:    "UTC",
		Now:         now,
		ProfilePath: profPath,
	})
	if err != nil {
		t.Fatalf("empty BuildSeries failed: %v", err)
	}
	if len(emptyPayload.Intervals) != 1 || len(emptyPayload.Series) != 0 {
		t.Fatalf("empty payload unexpected: intervals=%d series=%d", len(emptyPayload.Intervals), len(emptyPayload.Series))
	}
}

func TestBuildSeriesClampsPartialDayIntervalToWindowEnd(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "proj")
	brain := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")

	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	to := time.Date(2026, 12, 7, 17, 30, 0, 0, loc)

	writeTranscript(t, brain, filepath.Join("c1", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T15:00:00Z","input_tokens":1000000,"output_tokens":500000}`,
		`{"created_at":"2026-12-07T23:00:00Z","input_tokens":9000000,"output_tokens":0}`, // after `to`
	}, to)

	profPath := filepath.Join(tmp, "profile.json")
	profBody, _ := json.Marshal(map[string]any{
		"version":    1,
		"workspaces": []string{ws},
	})
	if err := os.WriteFile(profPath, profBody, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))

	payload, err := BuildSeries(SeriesOptions{
		From:        from,
		To:          to,
		Location:    loc,
		Timezone:    "America/New_York",
		Now:         to,
		ProfilePath: profPath,
	})
	if err != nil {
		t.Fatalf("BuildSeries failed: %v", err)
	}
	if len(payload.Intervals) != 1 {
		t.Fatalf("intervals = %d, want 1: %+v", len(payload.Intervals), payload.Intervals)
	}
	wantEnd := to.UTC().Format(time.RFC3339)
	if payload.Intervals[0].End != wantEnd {
		t.Fatalf("interval end = %q, want %q", payload.Intervals[0].End, wantEnd)
	}
	if payload.Range.End != wantEnd {
		t.Fatalf("range end = %q, want %q", payload.Range.End, wantEnd)
	}
	if len(payload.Series) != 1 {
		t.Fatalf("series = %d, want 1", len(payload.Series))
	}
	m := payload.Series[0].Metrics[metricUncachedMtok]
	if len(m.Quality) != 1 || m.Quality[0] != "complete" {
		t.Fatalf("quality = %v, want [complete]", m.Quality)
	}
	if len(m.Values) != 1 || m.Values[0] != "1.500" {
		t.Fatalf("values = %v, want [1.500]", m.Values)
	}
}

func TestBuildSeriesExtraSubHomesAndResolverDedup(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "code", "tokenbadger")
	unifiedBrain := filepath.Join(ws, ".yolo", "unified-home", ".gemini", "antigravity-cli", "brain")
	resolvedHost := filepath.Join(tmp, "resolved-agy-cli")
	resolvedBrain := filepath.Join(resolvedHost, "brain")

	loc := time.UTC
	from := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	// Same conversation_id in both unified-home and resolved sub-home must be counted once.
	writeTranscript(t, unifiedBrain, filepath.Join("conv-shared", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T10:00:00Z","input_tokens":1000000,"cache_read_tokens":0,"output_tokens":500000}`,
	}, to)
	writeTranscript(t, resolvedBrain, filepath.Join("conv-shared", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T10:00:00Z","input_tokens":1000000,"cache_read_tokens":0,"output_tokens":500000}`,
	}, to)
	// A conversation only in resolved sub-home must also be included.
	writeTranscript(t, resolvedBrain, filepath.Join("conv-tillr", ".system_generated", "logs", "transcript_full.jsonl"), []string{
		`{"created_at":"2026-12-07T12:00:00Z","input_tokens":500000,"cache_read_tokens":0,"output_tokens":250000}`,
	}, to)

	profPath := filepath.Join(tmp, "profile.json")
	profBody, _ := json.Marshal(map[string]any{
		"version":         1,
		"collectionPaths": []string{filepath.Join(tmp, "code")},
	})
	if err := os.WriteFile(profPath, profBody, 0o600); err != nil {
		t.Fatal(err)
	}

	sub := ".local/state/tillr/agy-home/.gemini/antigravity-cli"
	script := filepath.Join(tmp, "resolver.sh")
	body := `#!/bin/sh
cat <<EOF
{"schema_version":1,"paths":[{"workspace":"` + ws + `","home_rel":"` + sub + `","host_path":"` + resolvedHost + `"}]}
EOF
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "config.json")
	cfgBody, _ := json.Marshal(map[string]any{
		"collector": map[string]any{
			"home_path_resolvers": []string{script},
			"extra_sub_homes":     []string{sub},
		},
	})
	if err := os.WriteFile(cfgPath, cfgBody, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOKENBADGER_CONFIG", cfgPath)
	t.Setenv("HOME", filepath.Join(tmp, "empty-home"))

	payload, err := BuildSeries(SeriesOptions{
		From:        from,
		To:          to,
		Location:    loc,
		Timezone:    "UTC",
		Now:         to,
		ProfilePath: profPath,
	})
	if err != nil {
		t.Fatalf("BuildSeries failed: %v", err)
	}
	if len(payload.Series) != 1 {
		t.Fatalf("series = %d, want 1", len(payload.Series))
	}
	// Total uncached = (1.0M + 0.5M) + (0.5M + 0.25M) = 2.250 Mtok (not 3.750).
	got := payload.Series[0].Metrics[metricUncachedMtok].Values
	if len(got) != 1 || got[0] != "2.250" {
		t.Fatalf("uncached values = %v, want [2.250]", got)
	}
}
