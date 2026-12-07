package pricing

import (
	"testing"
	"time"
)

func TestDeepSeekPeakWindowsUTC(t *testing.T) {
	rule := DeepSeekDirectScheduleRule()
	if rule.WeeklyPeakHours != 35 || rule.PeakMultiplier != 2.0 {
		t.Fatalf("unexpected rule metadata: %+v", rule)
	}

	edt := time.FixedZone("EDT", -4*3600)
	cases := []struct {
		name string
		at   time.Time
		peak bool
	}{
		{"mon 00:59Z off-peak", time.Date(2026, 10, 5, 0, 59, 59, 0, time.UTC), false},
		{"mon 01:00Z peak1 start", time.Date(2026, 10, 5, 1, 0, 0, 0, time.UTC), true},
		{"mon 03:59Z peak1 end-1s", time.Date(2026, 10, 5, 3, 59, 59, 0, time.UTC), true},
		{"mon 04:00Z gap", time.Date(2026, 10, 5, 4, 0, 0, 0, time.UTC), false},
		{"mon 05:59Z gap end", time.Date(2026, 10, 5, 5, 59, 59, 0, time.UTC), false},
		{"mon 06:00Z peak2 start", time.Date(2026, 10, 5, 6, 0, 0, 0, time.UTC), true},
		{"mon 09:59Z peak2 end-1s", time.Date(2026, 10, 5, 9, 59, 59, 0, time.UTC), true},
		{"mon 10:00Z off-peak", time.Date(2026, 10, 5, 10, 0, 0, 0, time.UTC), false},
		{"sat 02:00Z weekend off-peak", time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC), false},
		{"sun 07:00Z weekend off-peak", time.Date(2026, 10, 11, 7, 0, 0, 0, time.UTC), false},
		{"sun 21:00 EDT == mon 01:00Z peak", time.Date(2026, 10, 4, 21, 0, 0, 0, edt), true},
		{"zero time", time.Time{}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := rule.IsPeakAt(tc.at); got != tc.peak {
				t.Fatalf("IsPeakAt(%s) = %v, want %v", tc.at, got, tc.peak)
			}
			wantMult := 1.0
			if tc.peak {
				wantMult = 2.0
			}
			if got := rule.MultiplierAt(tc.at); got != wantMult {
				t.Fatalf("MultiplierAt(%s) = %v, want %v", tc.at, got, wantMult)
			}
		})
	}
}

func TestEvaluatePeakScheduleWindowedVsFlat(t *testing.T) {
	ts := []time.Time{
		time.Date(2026, 10, 5, 2, 0, 0, 0, time.UTC),  // Mon peak
		time.Date(2026, 10, 5, 7, 30, 0, 0, time.UTC), // Mon peak
		time.Date(2026, 10, 5, 14, 0, 0, 0, time.UTC), // Mon off-peak
		time.Date(2026, 10, 10, 2, 0, 0, 0, time.UTC), // Sat off-peak
	}

	ds := EvaluatePeakSchedule("deepseek", ts)
	if !ds.HasWindowedSchedule || !ds.Exposed {
		t.Fatalf("expected deepseek to be windowed and exposed: %+v", ds)
	}
	if ds.PeakCount != 2 || ds.OffPeakCount != 2 || ds.TotalTimestamps != 4 {
		t.Fatalf("unexpected counts: %+v", ds)
	}
	if ds.PeakSharePct == nil || *ds.PeakSharePct != 50.0 {
		t.Fatalf("PeakSharePct = %v, want 50.0", ds.PeakSharePct)
	}
	if ds.LatestPeakTime != "2026-10-05T07:30:00Z" {
		t.Fatalf("LatestPeakTime = %q, want 2026-10-05T07:30:00Z", ds.LatestPeakTime)
	}

	// Flat 24/7 promo / marketplace tiers never expose peak surcharge.
	for _, flat := range []string{"deepinfra", "gmicloud", "kilo", "streamlake"} {
		exp := EvaluatePeakSchedule(flat, ts)
		if exp.HasWindowedSchedule || exp.Exposed || exp.PeakCount != 0 {
			t.Fatalf("%s should be flat 24/7: %+v", flat, exp)
		}
		if exp.PeakSharePct == nil || *exp.PeakSharePct != 0.0 {
			t.Fatalf("%s PeakSharePct = %v, want 0.0", flat, exp.PeakSharePct)
		}
	}

	// Empty timestamps: PeakSharePct must be nil, not 0.
	empty := EvaluatePeakSchedule("deepseek", nil)
	if empty.PeakSharePct != nil || empty.Exposed {
		t.Fatalf("empty timestamps should have nil PeakSharePct: %+v", empty)
	}
}
