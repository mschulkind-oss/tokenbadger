package activityquota

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestRelabeledOverridesByID(t *testing.T) {
	in := []Window{{ID: "limits.weekly_scoped", Label: "Weekly (scoped)"}, {ID: "five_hour", Label: "5-hour"}}
	got := relabeled(in, map[string]string{"limits.weekly_scoped": " Weekly (Fable) ", "absent": "Nope"})
	if got[0].Label != "Weekly (Fable)" || got[0].ID != "limits.weekly_scoped" || got[1].Label != "5-hour" {
		t.Fatalf("%#v", got)
	}
	if in[0].Label != "Weekly (scoped)" {
		t.Fatal("input mutated")
	}
	if got := relabeled(in, nil); got[0].Label != "Weekly (scoped)" {
		t.Fatalf("%#v", got)
	}
	if got := relabeled(in, map[string]string{"absent": "Nope"}); got[0].Label != "Weekly (scoped)" || got[1].Label != "5-hour" {
		t.Fatalf("%#v", got)
	}
}

func TestLimitsWeeklyScopedLabelOverride(t *testing.T) {
	r, err := parseClaude([]byte(`{"limits":[{"kind":"weekly_scoped","percent":46}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.windows) != 1 || r.windows[0].ID != "limits.weekly_scoped" || r.windows[0].Label != "Weekly (scoped)" {
		t.Fatalf("%#v", r.windows)
	}
	got := relabeled(r.windows, map[string]string{"limits.weekly_scoped": "Weekly (Fable)"})
	if got[0].ID != "limits.weekly_scoped" || got[0].Label != "Weekly (Fable)" {
		t.Fatalf("%#v", got)
	}
}

func TestServiceAppliesLabelOverride(t *testing.T) {
	home, config, state := fixture(t)
	call := func(context.Context, string, time.Time, time.Duration) (providerResponse, error) {
		r, err := parseClaude([]byte(`{"limits":[{"kind":"weekly_scoped","percent":46}]}`))
		return providerResponse{status: 200, result: r}, err
	}
	for labels, want := range map[string]string{"limits.weekly_scoped": "Weekly (Fable)", "other": "Weekly (scoped)"} {
		s := start(context.Background(), Options{HomeDir: home, ClaudeConfigDir: config, StateDir: filepath.Join(state, labels), Interval: time.Hour, Labels: map[string]string{labels: "Weekly (Fable)"}}, call, filepath.Join(t.TempDir(), "lock"), "")
		waitSnapshot(t, s, func(v Snapshot) bool { return len(okWindows(v)) > 0 })
		var got Snapshot
		if err := json.Unmarshal(s.JSON(), &got); err != nil {
			t.Fatal(err)
		}
		w := okWindows(got)
		if len(w) != 1 || w[0].ID != "limits.weekly_scoped" || w[0].Label != want {
			t.Fatalf("%s: %#v", labels, w)
		}
		s.Close()
	}
}

func okWindows(v Snapshot) []Window {
	for _, a := range v.Accounts {
		if a.Provider == "claude" && a.Latest != nil && a.Latest.Status == "ok" {
			return a.Latest.Windows
		}
	}
	return nil
}
