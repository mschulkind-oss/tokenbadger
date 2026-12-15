package local

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const seatbenchPath = ".seatbench/runs/demo/one/a/attempts/id/receipt.json"
const seatbenchJSON = `{"version":1,"sweep_id":"demo","task_id":"one","candidate_id":"a","run_id":"id","attempt":2,"harness":"pi","model":"demo","started_at":"2026-12-01T01:02:03Z","finished_at":"2026-12-01T01:02:05Z","input_convention":"includes_cache","output_includes_reasoning":false,"output_tokens":12}`

func seatbenchFixture(t *testing.T, name, data string) string {
	t.Helper()
	root := t.TempDir()
	put(t, root, name, data)
	return filepath.Join(root, name)
}

func TestSeatbenchWindowAndRunIdentity(t *testing.T) {
	start := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
	later := start.Add(time.Second)
	a := seatbenchFixture(t, seatbenchPath, seatbenchJSON)
	b := seatbenchFixture(t, ".seatbench/sweeps/demo/grading-attempts/id/receipt.json", seatbenchJSON)
	grade := strings.Replace(seatbenchJSON, `"task_id":"one","candidate_id":"a",`, "", 1)
	grade = strings.Replace(grade, "01:02:03", "01:02:04", 1)
	grade = strings.Replace(grade, `"sweep_id":"demo"`, `"sweep_id":"other"`, 1)
	c := seatbenchFixture(t, ".seatbench/sweeps/other/grading-attempts/id/receipt.json", grade)
	paths := []string{a, b, c, a}
	e, w := ReadSeatbenchReceipts(paths, start, later, 0)
	if len(w) != 0 || e.Matched != 2 || e.Limited || len(e.Invocations) != 2 || e.Invocations[0].RunKey == e.Invocations[1].RunKey {
		t.Fatal(e, w)
	}
	e, w = ReadSeatbenchReceipts(paths, start, later, 1)
	if len(w) != 0 || e.Matched != 2 || !e.Limited || len(e.Invocations) != 1 || !e.Invocations[0].StartedAt.Equal(later) {
		t.Fatal(e, w)
	}
	e, w = ReadSeatbenchReceipts(paths, start, start, 0)
	if len(w) != 0 || e.Matched != 1 {
		t.Fatal(e, w)
	}
	x := e.Invocations[0]
	if x.RunKey == "" || x.InputConvention != "includes_cache" || x.OutputIncludesReasoning == nil || *x.OutputIncludesReasoning {
		t.Fatal(x)
	}
	for _, change := range [][2]string{{"01:02:03", "01:02:04"}, {"one", "two"}, {"12}", "13}"}} {
		conflict := seatbenchFixture(t, ".seatbench/sweeps/demo/grading-attempts/id/receipt.json", strings.Replace(seatbenchJSON, change[0], change[1], 1))
		e, w = ReadSeatbenchReceipts([]string{a, conflict, b}, start, start, 0)
		if e.Matched != 0 || len(w) != 1 || w[0].Code != "seatbench_conflict" || w[0].Count != 1 {
			t.Fatal(e, w)
		}
	}
}

func TestSeatbenchRejectsInvalidSources(t *testing.T) {
	valid := seatbenchFixture(t, seatbenchPath, seatbenchJSON)
	public := seatbenchFixture(t, seatbenchPath, seatbenchJSON)
	if err := os.Chmod(public, 0644); err != nil {
		t.Fatal(err)
	}
	paths := []string{public, seatbenchPath, strings.Replace(valid, "/runs/", "/./runs/", 1)}
	for _, name := range []string{
		"receipt.json",
		strings.Replace(seatbenchPath, "attempts", "transport-attempts", 1),
		strings.Replace(seatbenchPath, "receipt.json", "runs.jsonl", 1),
		strings.Replace(seatbenchPath, "demo", "other", 1),
		strings.Replace(seatbenchPath, "/a/", "/b/", 1),
		strings.Replace(seatbenchPath, "/one/", "/two/", 1),
		strings.Replace(seatbenchPath, "/id/", "/other/", 1),
	} {
		paths = append(paths, seatbenchFixture(t, name, seatbenchJSON))
	}
	for _, bad := range []string{
		"{", seatbenchJSON + "{}", seatbenchJSON + strings.Repeat(" ", 65536),
		strings.Replace(seatbenchJSON, `"version":1`, `"version":2`, 1),
		strings.Replace(seatbenchJSON, "01:02:05", "01:02:01", 1),
		strings.Replace(seatbenchJSON, "2026-12-01T01:02:05Z", "9999-12-31T23:59:59-01:00", 1),
		strings.Replace(seatbenchJSON, "12}", "-1}", 1),
	} {
		paths = append(paths, seatbenchFixture(t, seatbenchPath, bad))
	}
	for _, suffix := range []string{"", "/id/receipt.json"} {
		path := filepath.Join(t.TempDir(), seatbenchPath)
		link := strings.TrimSuffix(path, suffix)
		if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(strings.TrimSuffix(valid, suffix), link); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	dir := filepath.Join(t.TempDir(), seatbenchPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	paths = append(paths, dir)
	e, w := ReadSeatbenchReceipts(paths, time.Time{}, time.Time{}, 0)
	if e.Matched != 0 || len(w) != 1 || w[0].Count != len(paths) || w[0].Source != "seatbench" {
		t.Fatal(e, w)
	}
}

func TestSeatbenchRedactsUnsafeLabels(t *testing.T) {
	data := strings.NewReplacer(`"pi"`, `"private text"`, `"model":"demo"`, `"model":"/private/path"`, `"includes_cache"`, `"private://value"`).Replace(seatbenchJSON)
	path := seatbenchFixture(t, seatbenchPath, data)
	e, w := ReadSeatbenchReceipts([]string{path}, time.Time{}, time.Time{}, 0)
	if len(w) != 0 || len(e.Invocations) != 1 {
		t.Fatal(e, w)
	}
	x := e.Invocations[0]
	if x.Harness != "unknown" || x.Model != "unknown" || x.InputConvention != "unknown" {
		t.Fatal(x)
	}
}
