package spend

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourceAgentReassignmentReparsesUnchangedAndAppendedHistory(t *testing.T) {
	for _, from := range []string{"claude", "pi"} {
		for _, appendBefore := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/append=%t", from, appendBefore), func(t *testing.T) {
				e, _, repo, db := testEngine(t, 2)
				native := filepath.Join(repo, "native")
				path := filepath.Join(native, "mixed.jsonl")
				writeRows(t, path, testHeader("native-session", repo, ""), testPi("pi-old", 3), testClaude("msg_bdrk_old", 7))
				cfg := SourceConfig{NativeRoots: map[string][]string{from: {native}}}
				mustUpdate(t, e, cfg)
				to := "pi"
				if from == to {
					to = "claude"
				}
				if appendBefore {
					appendRow(t, path, testPi("pi-new", 5))
					appendRow(t, path, testClaude("msg_bdrk_new", 11))
				}
				if err := e.Close(); err != nil {
					t.Fatal(err)
				}
				var err error
				e, err = Open(testContext, db, Options{2})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				cfg.NativeRoots = map[string][]string{to: {native}}
				scan := mustUpdate(t, e, cfg)
				if scan.FilesOpened != 1 {
					t.Fatalf("agent change did not reparse: %+v", scan)
				}
				fresh, err := Open(testContext, filepath.Join(t.TempDir(), "fresh.sqlite"), Options{2})
				if err != nil {
					t.Fatal(err)
				}
				defer fresh.Close()
				mustUpdate(t, fresh, cfg)
				if got, want := mustEvents(t, e), mustEvents(t, fresh); !reflect.DeepEqual(got, want) {
					t.Fatalf("reassigned observations differ from clean import:\ngot %s\nwant %s", encode(got), encode(want))
				}
				if got, want := mustReport(t, e, ReportQuery{}), mustReport(t, fresh, ReportQuery{}); !reflect.DeepEqual(got, want) {
					t.Fatal("reassigned contributions/diagnostics differ from clean import")
				}
				assertNoop(t, mustUpdate(t, e, cfg))
			})
		}
	}
}

func TestJSONLRequiresOneCompleteObject(t *testing.T) {
	for _, suffix := range []string{"{}", " true", " garbage", "  \t\r\n"} {
		t.Run(fmt.Sprintf("suffix=%q", suffix), func(t *testing.T) {
			_, err := parseRow([]byte(encode(testClaude("msg_bdrk_suffix", 3)) + suffix))
			valid := suffix == "  \t\r\n"
			if (err == nil) != valid {
				t.Fatalf("suffix acceptance: valid=%t err=%v", valid, err)
			}
		})
	}
}

func TestExtremePiEpochRetainsUndatedUsageOnColdAppendAndReopen(t *testing.T) {
	e, cfg, repo, db := testEngine(t, 2)
	path := filepath.Join(repo, ".yolo/home/pi/agent/sessions/epochs.jsonl")
	row := func(id, epoch string) map[string]any {
		r := testPi(id, 3)
		r["message"].(map[string]any)["timestamp"] = json.Number(epoch)
		return r
	}
	writeRows(t, path, testHeader("epoch-session", repo, ""), testPi("valid", 5), row("too-late", "9223372036854775807"))
	mustUpdate(t, e, cfg)
	appendRow(t, path, row("too-early", "-9223372036854775808"))
	mustUpdate(t, e, cfg)
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	e, err = Open(testContext, db, Options{2})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	assertNoop(t, mustUpdate(t, e, cfg))
	report := mustReport(t, e, ReportQuery{})
	if report.Today.Events != 1 || report.UndatedEvents != 2 {
		t.Fatalf("lost valid or undated usage: %+v", report)
	}
	for _, ev := range mustEvents(t, e) {
		if str(ev.EntryID) != "valid" && ev.Timestamp != nil {
			t.Fatalf("extreme epoch was dated: %+v", ev)
		}
	}
}

func TestEmptyAndNilAssumptionsReuseDefaultGeneration(t *testing.T) {
	e, cfg, repo, _ := testEngine(t, 1)
	writeRows(t, filepath.Join(repo, ".yolo/home/pi/agent/sessions/a.jsonl"), testHeader("s", repo, ""), testPi("a", 2))
	mustUpdate(t, e, cfg)
	if _, err := e.db.Exec("UPDATE selected_requests SET event='must not decode for empty assumptions'"); err != nil {
		t.Fatal(err)
	}
	mustReport(t, e, ReportQuery{Assumptions: []Assumption{}})
}

func TestInvalidCalendarStringsBecomeUndated(t *testing.T) {
	for _, stamp := range []string{"0000-01-01T00:00:00Z", "9999-12-31T23:59:59-01:00"} {
		if got := iso(stamp); got != nil {
			t.Errorf("out-of-range UTC calendar date accepted: %s => %s", stamp, *got)
		}
	}
}
