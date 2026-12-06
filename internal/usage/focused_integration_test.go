package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFocusedIntegratedDescendantMultiDayAndGeneration(t *testing.T) {
	parent, roots := workspace(t)
	child := filepath.Join(parent, "repo")
	if err := os.MkdirAll(filepath.Join(child, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	yesterday := claude("yesterday", "req-yesterday", 3)
	yesterday["timestamp"] = "2026-10-08T12:00:00Z"
	today := claude("today", "req-today", 5)
	today["timestamp"] = "2026-10-09T12:00:00Z"
	writeRows(t, filepath.Join(child, ".yolo/home/claude/projects/multi.jsonl"), yesterday, today)
	now := time.Date(2026, 10, 9, 15, 0, 0, 0, time.UTC)
	o := Options{Database: filepath.Join(parent, ".yolo/durable/state/usage.sqlite"), Timezone: "UTC", Now: func() time.Time { return now }}
	if _, err := Refresh(context.Background(), roots, o); err != nil {
		t.Fatal(err)
	}
	check := func() {
		s, state, err := ReadReport(context.Background(), roots, o)
		if err != nil {
			t.Fatal(err)
		}
		if !state.Complete || s.Windows == nil || s.Windows.AllTime.Observed.Events != 2 || s.Windows.Today.Observed.Events != 1 || s.Windows.MonthToDate.Observed.Events != 2 {
			t.Fatal("descendant or multi-day projection lost", state, s.Windows)
		}
	}
	check()
	if _, err := Rebuild(context.Background(), roots, o); err != nil {
		t.Fatal(err)
	}
	check()
	from := time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)
	o.From = &from
	o.To = &now
	s, _, err := ReadReport(context.Background(), roots, o)
	if err != nil {
		t.Fatal(err)
	}
	if !s.RangeOnly || s.Windows != nil || len(s.Daily) != 0 || s.Range.Observed.Events != 1 {
		t.Fatal("range advertises other windows", s)
	}
	o.From = nil
	o.To = nil
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil {
		t.Fatal(err)
	}
	if s.Windows.AllTime.Observed.Events != 0 {
		t.Fatal("removed inventory leaked descendant")
	}
}

func TestRegisteredNonGitWorkspaceReport(t *testing.T) {
	root, roots := workspace(t)
	if err := os.Remove(filepath.Join(root, ".git")); err != nil {
		t.Fatal(err)
	}
	writeRows(t, filepath.Join(root, ".yolo/home/claude/projects/a.jsonl"), claude("nongit", "request-nongit", 5))
	o := Options{Database: filepath.Join(t.TempDir(), "state", "usage.sqlite")}
	if _, err := Refresh(context.Background(), roots, o); err != nil {
		t.Fatal(err)
	}
	s, state, err := ReadReport(context.Background(), roots, o)
	if err != nil || !state.Complete || s.Windows == nil || s.Windows.AllTime.Observed.Events != 1 {
		t.Fatal("registered non-Git history missing", err, state, s.Windows)
	}
	s, _, err = ReadReport(context.Background(), nil, o)
	if err != nil || s.Windows.AllTime.Observed.Events != 0 {
		t.Fatal("removed non-Git registration leaked", err, s.Windows)
	}
}
