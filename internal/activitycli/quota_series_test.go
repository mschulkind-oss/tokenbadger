package activitycli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

func TestQuotaSeriesCommandReadsTheJournal(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(state, "quota")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 16, 15, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	reset := now.Add(3 * time.Hour)
	id := "five_hour"
	var journal bytes.Buffer
	for i, percent := range []float64{10, 25} {
		at := now.Add(time.Duration(i*15-60) * time.Minute)
		o := quota.Observation{SchemaVersion: 1, ID: string(rune('a' + i)), RunID: "r", Provider: "claude", AccountKey: "k", AccountLabel: "Account one",
			Identity: "unverified", StartedAt: at, ObservedAt: at, NextAttemptAt: at, Status: "ok", Edges: []quota.Edge{},
			Windows: []quota.Window{{ID: id, Label: "5-hour", UtilizationPercent: f(percent), ResetsAt: &reset}}}
		if i == 1 {
			o.Edges = []quota.Edge{{WindowID: &id, Kind: "usage_changed", UtilizationDelta: f(15)}}
		}
		b, _ := json.Marshal(o)
		journal.Write(b)
		journal.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "observations-2026-11-16.jsonl"), journal.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := func(string) (config.Profile, error) {
		return config.Profile{StateDir: state, Timezone: "America/New_York", QuotaLabels: map[string]string{"five_hour": "Session"}}, nil
	}
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runQuota(args, &out, &errOut, func() time.Time { return now }, profile)
		return out.String(), err
	}

	out, err := run("series", "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got quota.Series
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Accounts) != 1 {
		t.Fatalf("%v %s", err, out)
	}
	w := got.Accounts[0].Windows[0]
	if len(got.Accounts[0].At) != 2 || w.Label != "Session" || *w.Percent[1] != 25 || len(w.Resets) != 1 || !w.Resets[0].ResetsAt.Equal(reset) ||
		len(w.Edges) != 1 || w.Edges[0].Index != 1 || *w.Edges[0].UtilizationDelta != 15 {
		t.Fatalf("%+v", got.Accounts[0])
	}
	// The table prints times in the profile's zone, one row per reading and window.
	out, err = run("series", "--from", "2026-11-16T14:10:00Z")
	if err != nil || !strings.Contains(out, "2026-11-16 09:15:00  Account one  five_hour  25       2026-11-16 13:00:00  usage_changed") ||
		strings.Contains(out, "09:00:00  Account one") {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err = run("series", "--format", "json", "--window", "seven_day"); err != nil || !strings.Contains(out, `"windows":[]`) {
		t.Fatalf("%v %s", err, out)
	}
	for _, bad := range [][]string{{}, {"history"}, {"series", "--format", "csv"}, {"series", "--from", "today"},
		{"series", "--from", "2026-11-16T15:00:00Z", "--to", "2026-11-16T14:00:00Z"}, {"series", "extra"}, {"series", "--nope"}} {
		_, err := run(bad...)
		var ee exitError
		if e, ok := err.(exitError); ok {
			ee = e
		}
		if ee.Code != exitUsage {
			t.Errorf("%v: %v", bad, err)
		}
	}
}
