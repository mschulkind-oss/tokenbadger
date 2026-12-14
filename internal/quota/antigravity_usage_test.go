package quota

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"
)

var agyFixtureNow = time.Date(2026, 12, 13, 21, 50, 0, 0, time.UTC)

// agyUsageJSON mirrors real `agy usage --json` output (agy 1.5.30): Gemini
// weekly exhausted with its 5-hour bucket disabled, Claude/GPT partly used.
func agyUsageJSON(now time.Time) string {
	rt := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	return fmt.Sprintf(`{"conversation_id":"","status":"SUCCESS","response":"x","command":{"name":"usage","data":{"groups":[
{"name":"Gemini Models","buckets":[
 {"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0,"reset_time":%q},
 {"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","disabled":true,"remaining_fraction":1}]},
{"name":"Claude and GPT models","buckets":[
 {"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.8358328342437744,"reset_time":%q},
 {"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9865471720695496,"reset_time":%q}]}]}}}`,
		rt(55*time.Hour), rt(96*time.Hour), rt(4*time.Hour))
}

func TestParseAgyUsageJSON_GroupsWindowsAndDisabled(t *testing.T) {
	snap, err := parseAgyUsageJSON("antigravity", agyFixtureNow, []byte(agyUsageJSON(agyFixtureNow)))
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Timestamp.Equal(agyFixtureNow) {
		t.Errorf("Timestamp = %v, want observation time", snap.Timestamp)
	}
	got := map[string]float64{}
	var disabled []QuotaWindow
	for _, w := range snap.Windows {
		got[fmt.Sprintf("%s/%d", w.Group, w.WindowMinutes)] = w.UsedPercent
		if w.Disabled {
			disabled = append(disabled, w)
		}
	}
	// The bar count never shifts: a disabled 5h limit is still a window,
	// flagged Disabled and carrying no percent.
	if len(got) != 4 {
		t.Fatalf("windows = %+v, want 4 (disabled gemini-5h kept as a disabled window)", snap.Windows)
	}
	if len(disabled) != 1 || disabled[0].Group != "Gemini Models" || disabled[0].WindowMinutes != 300 || !disabled[0].NoPercent {
		t.Fatalf("disabled windows = %+v, want only Gemini 5h with NoPercent", disabled)
	}
	if v := got["Gemini Models/10080"]; v != 100 {
		t.Errorf("gemini weekly used = %v, want 100", v)
	}
	if v := got["Claude & GPT Models/10080"]; v < 16.4 || v > 16.5 {
		t.Errorf("3p weekly used = %v, want ~16.42", v)
	}
}

func TestParseAgyUsageJSON_Failures(t *testing.T) {
	for name, body := range map[string]string{
		"not json":       `nope`,
		"bad status":     `{"status":"ERROR","command":{"data":{"groups":[]}}}`,
		"no buckets":     `{"status":"SUCCESS","command":{"data":{"groups":[]}}}`,
		"only disabled":  `{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[{"id":"gemini-5h","window":"5h","disabled":true,"remaining_fraction":1}]}]}}}`,
		"bad reset_time": `{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.5,"reset_time":"soon"}]}]}}}`,
	} {
		if _, err := parseAgyUsageJSON("antigravity", agyFixtureNow, []byte(body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}

// A stale or missing source must fail visibly, never serve an old reading.
func TestProbeAntigravity_FailsVisiblyWithoutFallback(t *testing.T) {
	t.Run("agy missing is unavailable", func(t *testing.T) {
		np := NewNativeProber(nil)
		np.agyUsage = func(context.Context) ([]byte, error) {
			return nil, &exec.Error{Name: "agy", Err: exec.ErrNotFound}
		}
		_, err := np.probeAntigravity(context.Background(), "antigravity", agyFixtureNow)
		var ue *UnavailableError
		if !errors.As(err, &ue) {
			t.Fatalf("err = %v, want UnavailableError", err)
		}
	})
	t.Run("agy failure is an error", func(t *testing.T) {
		np := NewNativeProber(nil)
		np.agyUsage = func(context.Context) ([]byte, error) { return nil, errors.New("timeout") }
		snap, err := np.probeAntigravity(context.Background(), "antigravity", agyFixtureNow)
		if err == nil || snap != nil || !strings.Contains(err.Error(), "timeout") {
			t.Fatalf("snap=%v err=%v, want visible timeout error", snap, err)
		}
	})
}
