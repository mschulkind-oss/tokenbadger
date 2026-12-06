package activityquota

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func writeJournal(t *testing.T, dir string, obs ...Observation) {
	t.Helper()
	var b bytes.Buffer
	for i := range obs {
		line, err := json.Marshal(obs[i])
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	path := filepath.Join(dir, "observations-"+obs[0].ObservedAt.Format("2006-01-02")+".jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestReadSeriesAlignsWindowsAndMarksResets(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	at := func(min int) time.Time { return now.Add(time.Duration(min-60) * time.Minute) }
	f := func(v float64) *float64 { return &v }
	str := func(v string) *string { return &v }
	five1, five2, week := at(120), at(420), at(5000)
	reading := func(id, account string, min int, status string, edges []Edge, windows ...Window) Observation {
		return Observation{SchemaVersion: 1, ID: id, RunID: "r", Provider: "claude", AccountKey: account, AccountLabel: "Account " + account,
			Identity: "unverified", StartedAt: at(min), ObservedAt: at(min), NextAttemptAt: at(min + 15), Status: status, Edges: edges, Windows: windows}
	}
	win := func(id string, percent *float64, reset *time.Time) Window {
		return Window{ID: id, Label: "label " + id, UtilizationPercent: percent, ResetsAt: reset}
	}
	writeJournal(t, dir,
		reading("1", "a", 0, "ok", []Edge{}, win("five_hour", f(10), &five1), win("seven_day", f(1), &week)),
		reading("2", "a", 15, "http_error", []Edge{}),
		reading("3", "a", 30, "ok", []Edge{{WindowID: str("five_hour"), Kind: "usage_changed", UtilizationDelta: f(20)}},
			win("five_hour", f(30), &five1), win("seven_day", f(1), &week), win("spend", nil, nil)),
		// The five-hour window rolled over, and a window appears that earlier readings did not report.
		reading("4", "a", 45, "ok", []Edge{{WindowID: str("five_hour"), Kind: "reset_changed"}, {WindowID: str("five_hour"), Kind: "usage_changed"}, {Kind: "account"}},
			win("five_hour", f(2), &five2), win("limits.weekly_scoped", f(7), &week)),
		reading("5", "b", 45, "credentials_missing", []Edge{}),
		reading("6", "c", 50, "ok", []Edge{}, win("seven_day", f(60), nil)),
	)

	got := ReadSeries(dir, now, nil, nil, "", map[string]string{"limits.weekly_scoped": "Fable"})
	if got.SchemaVersion != 1 || got.RetentionDays != RetentionDays || got.Truncated || len(got.Accounts) != 2 {
		t.Fatalf("%+v", got)
	}
	a := got.Accounts[0]
	if a.AccountKey != "a" || a.AccountLabel != "Account a" || a.Provider != "claude" ||
		!reflect.DeepEqual(a.At, []time.Time{at(0), at(30), at(45)}) || len(a.Windows) != 3 {
		t.Fatalf("account a %+v", a)
	}
	five, seven, scoped := a.Windows[0], a.Windows[1], a.Windows[2]
	percents := func(w SeriesWindow) []any {
		out := []any{}
		for _, p := range w.Percent {
			if p == nil {
				out = append(out, nil)
			} else {
				out = append(out, *p)
			}
		}
		return out
	}
	if five.ID != "five_hour" || !reflect.DeepEqual(percents(five), []any{10.0, 30.0, 2.0}) ||
		!reflect.DeepEqual(five.Resets, []SeriesReset{{0, &five1}, {2, &five2}}) ||
		!reflect.DeepEqual(five.Edges, []SeriesEdge{{1, "usage_changed", f(20)}, {2, "reset_changed", nil}, {2, "usage_changed", nil}}) {
		t.Errorf("five-hour %+v %v", five, percents(five))
	}
	// A window missing from a reading is null there, at the front and at the back.
	if seven.ID != "seven_day" || !reflect.DeepEqual(percents(seven), []any{1.0, 1.0, nil}) || len(seven.Resets) != 1 || len(seven.Edges) != 0 {
		t.Errorf("weekly %+v %v", seven, percents(seven))
	}
	if scoped.Label != "Fable" || !reflect.DeepEqual(percents(scoped), []any{nil, nil, 7.0}) || !reflect.DeepEqual(scoped.Resets, []SeriesReset{{2, &week}}) {
		t.Errorf("scoped %+v %v", scoped, percents(scoped))
	}
	if c := got.Accounts[1]; c.AccountKey != "c" || len(c.At) != 1 || c.Windows[0].Resets[0].ResetsAt != nil {
		t.Errorf("account c %+v", c)
	}

	// A range and a window filter narrow the answer; an account with no reading in range is left out.
	from, to := at(20), at(50)
	got = ReadSeries(dir, now, &from, &to, "five_hour", nil)
	if len(got.Accounts) != 1 || len(got.Accounts[0].At) != 2 || len(got.Accounts[0].Windows) != 1 ||
		!reflect.DeepEqual(percents(got.Accounts[0].Windows[0]), []any{30.0, 2.0}) || got.Accounts[0].Windows[0].Resets[1].Index != 1 ||
		!got.Range.From.Equal(from) || !got.Range.To.Equal(to) {
		t.Errorf("filtered %+v", got)
	}
	// Arrays are never null in JSON, and a missing directory is an empty answer.
	b, _ := json.Marshal(ReadSeries(filepath.Join(dir, "missing"), now, nil, nil, "", nil))
	if !bytes.Contains(b, []byte(`"accounts":[]`)) {
		t.Errorf("%s", b)
	}
}
