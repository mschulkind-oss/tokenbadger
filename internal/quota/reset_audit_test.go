package quota

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The audit's rules are calibrated on three live artifact shapes, so the tests
// encode each shape as its own case: a sliding window at 0%, two pools under
// one label alternating their instants, and a pool flip that raises the
// percent. A detector that passes only the happy-path early reset would report
// dozens of false positives on the live log.

func writeResetAuditLog(t *testing.T, rows []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quota_telemetry.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write telemetry: %v", err)
	}
	return path
}

// windowRow renders one telemetry row carrying a single windows[] entry.
func windowRow(ts, plan, label string, minutes int, pct float64, resetsAt string) string {
	return fmt.Sprintf(
		`{"plan":%q,"timestamp":%q,"used_percent":0,"windows":[{"label":%q,"window_minutes":%d,"used_percent":%g,"resets_at":%q}]}`,
		plan, ts, label, minutes, pct, resetsAt)
}

// windowRowDoubled renders one telemetry row whose windows[] repeats the entry,
// as every live windows[] row does.
func windowRowDoubled(ts, plan, label string, minutes int, pct float64, resetsAt string) string {
	w := fmt.Sprintf(`{"label":%q,"window_minutes":%d,"used_percent":%g,"resets_at":%q}`, label, minutes, pct, resetsAt)
	return fmt.Sprintf(`{"plan":%q,"timestamp":%q,"used_percent":0,"windows":[%s,%s]}`, plan, ts, w, w)
}

// pinnedPolls renders n polls at interval starting at start, all reporting the
// same window reading.
func pinnedPolls(start time.Time, n int, interval time.Duration, plan, label string, minutes int, pct float64, resetsAt string) []string {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		ts := start.Add(time.Duration(i) * interval).UTC().Format(time.RFC3339)
		out = append(out, windowRow(ts, plan, label, minutes, pct, resetsAt))
	}
	return out
}

func TestCheckEarlyResetsReportsWeeklyResetAheadOfItsAnnouncement(t *testing.T) {
	// The live 2026-10-23T13:22:16Z shape: antigravity's weekly window announced
	// 10-24T03:47:44Z, pinned for 12 minutes at 21%, then re-based to
	// 10-30T13:22:05Z at 0%.
	start := time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC)
	rows := pinnedPolls(start, 25, 30*time.Second, "antigravity", "Gemini", 10080, 21, "2026-10-24T03:47:44Z")
	rows = append(rows, windowRow("2026-10-23T13:22:16Z", "antigravity", "Gemini", 10080, 0, "2026-10-30T13:22:05Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %+v", len(got), got)
	}
	e := got[0]
	if e.Plan != "antigravity" || e.Label != "Gemini" || e.WindowMinutes != 10080 {
		t.Errorf("identity = %s/%s/%d, want antigravity/Gemini/10080", e.Plan, e.Label, e.WindowMinutes)
	}
	if want := time.Date(2026, 10, 24, 3, 47, 44, 0, time.UTC); !e.AnnouncedAt.Equal(want) {
		t.Errorf("announced = %s, want %s", e.AnnouncedAt, want)
	}
	if want := time.Date(2026, 10, 23, 13, 22, 16, 0, time.UTC); !e.ObservedAt.Equal(want) {
		t.Errorf("observed = %s, want %s", e.ObservedAt, want)
	}
	if want := (14*time.Hour + 25*time.Minute + 28*time.Second).Seconds(); e.EarlySecs != want {
		t.Errorf("early = %.0fs, want %.0fs", e.EarlySecs, want)
	}
	if want := (12 * time.Minute).Seconds(); e.PinnedSecs != want {
		t.Errorf("pinned = %.0fs, want %.0fs", e.PinnedSecs, want)
	}
	if !e.PercentKnown || e.FromPercent != 21 || e.ToPercent != 0 {
		t.Errorf("percent = %v %.1f->%.1f, want known 21->0", e.PercentKnown, e.FromPercent, e.ToPercent)
	}
}

func TestCheckEarlyResetsReportsPinnedZeroPercentRebase(t *testing.T) {
	// The live 2026-10-17T10:00:50Z shape: a 5h window sat at 0% but its instant
	// was fixed (a window carrying no usage yet), then re-based 4h16m early.
	// Nothing was lost, but the window did restart ahead of its announcement.
	start := time.Date(2026, 10, 17, 9, 50, 0, 0, time.UTC)
	rows := pinnedPolls(start, 21, 30*time.Second, "antigravity", "Claude & GPT OSS", 300, 0, "2026-10-17T14:17:05Z")
	rows = append(rows, windowRow("2026-10-17T10:00:50Z", "antigravity", "Claude & GPT OSS", 300, 0, "2026-10-17T15:00:45Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %+v", len(got), got)
	}
	if got[0].EarlySecs <= 0 {
		t.Errorf("early = %.0fs, want positive", got[0].EarlySecs)
	}
}

func TestCheckEarlyResetsIgnoresSlidingWindowAtZeroPercent(t *testing.T) {
	// A window at 0% slides its instant one minute per poll, so an instant
	// repeats across at most two 30s polls and never pins for four minutes.
	start := time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)
	rows := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		ts := start.Add(time.Duration(i) * 30 * time.Second)
		// Instant = now + 5h, truncated to the minute, as the live probe reports.
		ra := ts.Add(5 * time.Hour).Truncate(time.Minute).UTC().Format(time.RFC3339)
		rows = append(rows, windowRow(ts.UTC().Format(time.RFC3339), "antigravity", "Gemini", 300, 0, ra))
	}

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("sliding window produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresAlternatingPoolInstants(t *testing.T) {
	// Two weekly pools under one label alternate their instants (antigravity
	// Gemini 10080m): consecutive polls disagree, so neither instant ever pins.
	start := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	instants := []string{"2026-10-22T03:12:00Z", "2026-10-24T03:47:44Z"}
	rows := make([]string, 0, 40)
	for i := 0; i < 40; i++ {
		ts := start.Add(time.Duration(i) * 30 * time.Second).UTC().Format(time.RFC3339)
		pct := 3.0
		if i%2 == 1 {
			pct = 20
		}
		rows = append(rows, windowRow(ts, "antigravity", "Gemini", 10080, pct, instants[i%2]))
	}

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("pool alternation produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresForwardRebaseWithRisingPercent(t *testing.T) {
	// A pool flip to a fresher window moves the instant forward while the
	// percent rises; a reset never raises the percent.
	start := time.Date(2026, 10, 20, 1, 20, 0, 0, time.UTC)
	rows := pinnedPolls(start, 21, 30*time.Second, "antigravity", "Gemini", 10080, 3, "2026-10-22T03:12:00Z")
	rows = append(rows, windowRow("2026-10-20T01:35:42Z", "antigravity", "Gemini", 10080, 20, "2026-10-24T03:47:44Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("rising percent produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresOnTimeRebase(t *testing.T) {
	announced := time.Date(2026, 10, 20, 22, 53, 19, 0, time.UTC)
	start := announced.Add(-10 * time.Minute)
	rows := pinnedPolls(start, 21, 30*time.Second, "antigravity", "Gemini", 300, 1, announced.Format(time.RFC3339))
	// The window restarts at its own announced instant, announcing the next one.
	rows = append(rows, windowRow(announced.Format(time.RFC3339), "antigravity", "Gemini", 300, 0,
		announced.Add(300*time.Minute).Format(time.RFC3339)))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("on-time rebase produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresBackwardInstantMove(t *testing.T) {
	// The instant moving earlier shortens the window rather than restarting it
	// early; only a forward re-base is an early reset.
	start := time.Date(2026, 10, 20, 1, 0, 0, 0, time.UTC)
	rows := pinnedPolls(start, 21, 30*time.Second, "metamuse-coder", "Weekly quota", 10080, 90, "2026-10-26T00:00:00Z")
	rows = append(rows, windowRow("2026-10-20T01:10:30Z", "metamuse-coder", "Weekly quota", 10080, 90, "2026-10-25T00:00:00Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("backward move produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresHeadlineOnlyRows(t *testing.T) {
	// openai-codex, anthropic-claude and deepseek never report windows[], and a
	// headline-only row cannot tell a re-base from a headline flip: the live
	// 2026-10-15T21:11Z 13%->0% antigravity rows (which reverse minutes later)
	// and the 2026-10-14T01:53:44Z 100%->100% row both look exactly like this.
	// The audit therefore reports nothing for a plan with no window structure
	// rather than guessing.
	headlineRow := func(ts string, pct float64, resetsAt string) string {
		return fmt.Sprintf(
			`{"plan":"openai-codex","timestamp":%q,"used_percent":%g,"window_minutes":10080,"resets_at":%q,"headline_window_label":"Weekly quota"}`,
			ts, pct, resetsAt)
	}
	start := time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)
	rows := make([]string, 0, 22)
	for i := 0; i < 21; i++ {
		rows = append(rows, headlineRow(start.Add(time.Duration(i)*30*time.Second).UTC().Format(time.RFC3339), 88, "2026-10-24T00:00:00Z"))
	}
	rows = append(rows, headlineRow("2026-10-21T09:10:30Z", 0, "2026-10-31T00:00:00Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("headline-only rows produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsIgnoresSecondScaleJitter(t *testing.T) {
	// The live 2026-10-14T11:30:45Z openai-codex shape: a pinned instant jitters
	// 19:25:08Z -> 19:25:09Z. A one-second move is jitter, not a re-base.
	start := time.Date(2026, 10, 14, 11, 20, 0, 0, time.UTC)
	rows := pinnedPolls(start, 25, 30*time.Second, "antigravity", "Gemini", 10080, 100, "2026-10-20T19:25:08Z")
	rows = append(rows, windowRow("2026-10-14T11:32:45Z", "antigravity", "Gemini", 10080, 100, "2026-10-20T19:25:09Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("jitter produced %d findings, want 0: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsCollapsesDoubledWindowEntries(t *testing.T) {
	start := time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC)
	rows := make([]string, 0, 22)
	for i := 0; i < 21; i++ {
		ts := start.Add(time.Duration(i) * 30 * time.Second).UTC().Format(time.RFC3339)
		rows = append(rows, windowRowDoubled(ts, "antigravity", "Gemini", 10080, 21, "2026-10-24T03:47:44Z"))
	}
	rows = append(rows, windowRowDoubled("2026-10-23T13:10:30Z", "antigravity", "Gemini", 10080, 0, "2026-10-30T13:22:05Z"))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("doubled entries produced %d findings, want 1: %+v", len(got), got)
	}
}

func TestCheckEarlyResetsSinceFiltersFindingsNotHistory(t *testing.T) {
	// A window announced before since is still judged against its announcement:
	// since filters the reported instant, never the pinning history.
	start := time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC)
	rows := pinnedPolls(start, 25, 30*time.Second, "antigravity", "Gemini", 10080, 21, "2026-10-24T03:47:44Z")
	rows = append(rows, windowRow("2026-10-23T13:22:16Z", "antigravity", "Gemini", 10080, 0, "2026-10-30T13:22:05Z"))
	path := writeResetAuditLog(t, rows)

	before := time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC)
	got, err := CheckEarlyResets(path, before)
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("since before the reset: got %d findings, want 1", len(got))
	}

	after := time.Date(2026, 10, 23, 14, 0, 0, 0, time.UTC)
	got, err = CheckEarlyResets(path, after)
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("since after the reset: got %d findings, want 0", len(got))
	}
}

func TestCheckEarlyResetsMissingLogIsNotAnError(t *testing.T) {
	got, err := CheckEarlyResets(filepath.Join(t.TempDir(), "absent.jsonl"), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("got %d findings, want 0", len(got))
	}
}

func TestCheckEarlyResetsSeparatesGroupsAndAllowsJitter(t *testing.T) {
	start := time.Date(2026, 10, 23, 13, 0, 0, 0, time.UTC)
	gemReset := "2026-10-24T03:47:44Z"
	claudeReset := "2026-10-24T04:00:00Z"
	rows := make([]string, 0, 22)
	for i := 0; i < 21; i++ {
		ts := start.Add(time.Duration(i) * 30 * time.Second).UTC().Format(time.RFC3339)
		// Wobble Gemini reset by 1s on odd polls (within ResetAuditTolerance).
		gRes := gemReset
		if i%2 == 1 {
			gRes = "2026-10-24T03:47:45Z"
		}
		rows = append(rows, fmt.Sprintf(
			`{"plan":"antigravity","timestamp":%q,"used_percent":0,"windows":[`+
				`{"group":"Gemini Models","label":"Weekly","window_minutes":10080,"used_percent":21,"resets_at":%q},`+
				`{"group":"Claude & GPT Models","label":"Weekly","window_minutes":10080,"used_percent":10,"resets_at":%q}]}`,
			ts, gRes, claudeReset,
		))
	}
	// Early reset in Gemini Models only; Claude & GPT Models stays pinned.
	rows = append(rows, fmt.Sprintf(
		`{"plan":"antigravity","timestamp":"2026-10-23T13:22:16Z","used_percent":0,"windows":[`+
			`{"group":"Gemini Models","label":"Weekly","window_minutes":10080,"used_percent":0,"resets_at":"2026-10-30T13:22:05Z"},`+
			`{"group":"Claude & GPT Models","label":"Weekly","window_minutes":10080,"used_percent":10,"resets_at":%q}]}`,
		claudeReset,
	))

	got, err := CheckEarlyResets(writeResetAuditLog(t, rows), time.Time{})
	if err != nil {
		t.Fatalf("CheckEarlyResets: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d findings, want 1: %+v", len(got), got)
	}
	if got[0].PinnedSecs < ResetAuditPinSpan.Seconds() {
		t.Errorf("PinnedSecs = %v, want >= %v", got[0].PinnedSecs, ResetAuditPinSpan.Seconds())
	}
}
