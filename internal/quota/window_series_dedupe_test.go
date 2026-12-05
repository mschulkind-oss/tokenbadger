package quota

import (
	"strconv"
	"testing"
	"time"
)

func ftoa(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// A reset instant that only slides with wall-clock time (antigravity's
// rolling windows advance ~elapsed per poll) is drift, not a new window
// instance: the pool keeps one series and its steps are not resets.
func TestWindowSeriesKeepsSlidingResetsInOneInstance(t *testing.T) {
	base := time.Date(2026, 10, 16, 5, 34, 58, 0, time.UTC)
	row := func(i int, pct float64) string {
		ts := base.Add(time.Duration(i) * 30 * time.Second)
		rs := ts.Add(5 * time.Hour).Format(time.RFC3339Nano)
		return `{"plan":"antigravity","timestamp":"` + ts.Format(time.RFC3339Nano) + `"` +
			`,"used_percent":0,"window_minutes":300,"source":"t","windows":[` +
			`{"label":"Claude & GPT OSS","used_percent":` + ftoa(pct) + `,"window_minutes":300,"resets_at":"` + rs + `"},` +
			`{"label":"Claude & GPT OSS","used_percent":` + ftoa(pct) + `,"window_minutes":300,"resets_at":"` + rs + `"}` +
			`]}`
	}
	path := writeTelemetryFile(t, []string{row(0, 0), row(1, 6), row(2, 11)})
	series, err := WindowSeriesForPlan(path, "antigravity", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(series) != 1 {
		t.Fatalf("got %d series, want 1 (sliding drift is not a re-base): %+v", len(series), series)
	}
	if len(series[0].Points) != 3 {
		t.Fatalf("got %d points, want 3 deduplicated: %+v", len(series[0].Points), series[0].Points)
	}
	steps := WindowStepsFromPoints("antigravity", series[0].Label, 300, series[0].Points)
	if len(steps) != 2 {
		t.Fatalf("got %d steps, want 2: %+v", len(steps), steps)
	}
	for _, s := range steps {
		if s.IsReset {
			t.Errorf("step %+v marked reset on sliding drift", s)
		}
	}
}

// Two pool identities sharing one (label, window_minutes) key must not read
// as one spending series: alternating resets_at splits the pool into one
// series per window instance (antigravity Gemini 10080).
func TestWindowSeriesSplitsPoolAlternationByResetsAt(t *testing.T) {
	base := time.Date(2026, 10, 20, 1, 35, 42, 0, time.UTC)
	resetA := time.Date(2026, 10, 22, 3, 12, 6, 0, time.UTC)
	resetB := time.Date(2026, 10, 24, 3, 47, 44, 0, time.UTC)
	row := func(ts, reset time.Time, pct float64) string {
		rs := reset.Format(time.RFC3339Nano)
		return `{"plan":"antigravity","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","used_percent":20,"window_minutes":300,"source":"t","windows":[` +
			`{"label":"Gemini","used_percent":` + ftoa(pct) + `,"window_minutes":10080,"resets_at":"` + rs + `"},` +
			`{"label":"Gemini","used_percent":` + ftoa(pct) + `,"window_minutes":10080,"resets_at":"` + rs + `"}` +
			`]}`
	}
	path := writeTelemetryFile(t, []string{
		row(base, resetA, 20),
		row(base.Add(time.Minute), resetB, 3),
		row(base.Add(2*time.Minute), resetA, 20),
	})
	series, err := WindowSeriesForPlan(path, "antigravity", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var gemini []PlanWindowSeries
	for _, s := range series {
		if s.WindowMinutes == 10080 {
			gemini = append(gemini, s)
		}
	}
	if len(gemini) != 2 {
		t.Fatalf("got %d Gemini 10080 series, want 2 (one per resets_at instance): %+v", len(gemini), series)
	}
	for _, s := range gemini {
		if s.ResetsAt == nil {
			t.Errorf("instance series %q carries no resets_at identity", s.Label)
		}
		for i := 1; i < len(s.Points); i++ {
			if s.Points[i].UsedPercent != s.Points[i-1].UsedPercent {
				t.Errorf("instance series at %v steps %+v: pool alternation leaks into an instance",
					s.ResetsAt, s.Points)
			}
		}
	}
}

// A telemetry row carries each windows[] entry twice (live measurement:
// 33,514/33,514 windowed rows duplicate every entry exactly). The series
// builder must count each entry once per row, not once per copy.
func TestWindowSeriesDedupesDoubledWindowEntries(t *testing.T) {
	base := time.Date(2026, 10, 17, 5, 21, 51, 0, time.UTC)
	reset := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	row := func(ts time.Time, session, weekly float64) string {
		return `{"plan":"muse-code","timestamp":"` + ts.Format(time.RFC3339Nano) +
			`","used_percent":47,"window_minutes":300,"resets_at":"` + reset.Format(time.RFC3339Nano) +
			`","source":"t","windows":[` +
			`{"label":"Session quota","used_percent":` + ftoa(session) + `,"window_minutes":300,"resets_at":"` + reset.Format(time.RFC3339Nano) + `"},` +
			`{"label":"Session quota","used_percent":` + ftoa(session) + `,"window_minutes":300,"resets_at":"` + reset.Format(time.RFC3339Nano) + `"},` +
			`{"label":"Weekly quota","used_percent":` + ftoa(weekly) + `,"window_minutes":10080,"resets_at":"` + reset.Format(time.RFC3339Nano) + `"},` +
			`{"label":"Weekly quota","used_percent":` + ftoa(weekly) + `,"window_minutes":10080,"resets_at":"` + reset.Format(time.RFC3339Nano) + `"}` +
			`]}`
	}
	path := writeTelemetryFile(t, []string{
		row(base, 47, 96),
		row(base.Add(time.Minute), 48, 96),
	})
	series, err := WindowSeriesForPlan(path, "muse-code", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range series {
		if len(s.Points) != 2 {
			t.Errorf("window %q: got %d points, want 2 (one per row; doubled entries must not double-count)", s.Label, len(s.Points))
		}
	}
}
