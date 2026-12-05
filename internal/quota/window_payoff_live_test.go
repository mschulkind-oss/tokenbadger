package quota

// Live payoff measurement for the per-window series layer. Reads the
// append-only logs read-only; skips unless TOKENBADGER_LIVE_TELEMETRY names
// the telemetry file (companion quota_edges.jsonl is resolved beside it).
// The committed docs/qa note transcribes one run's output.
import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"
)

func livePayoffPaths(t *testing.T) (telemetry, edges string) {
	t.Helper()
	telemetry = os.Getenv("TOKENBADGER_LIVE_TELEMETRY")
	if telemetry == "" {
		t.Skip("no live telemetry path configured")
	}
	if st, err := os.Stat(telemetry); err != nil || st.IsDir() {
		t.Skip("live telemetry not readable")
	}
	edges = os.Getenv("TOKENBADGER_LIVE_EDGES")
	if edges == "" {
		t.Skip("no live edges path configured")
	}
	return telemetry, edges
}

func readLiveEdges(t *testing.T, path string) []*EdgeRecord {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []*EdgeRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var e EdgeRecord
		if err := json.Unmarshal(sc.Bytes(), &e); err == nil {
			out = append(out, &e)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLivePerWindowPayoff(t *testing.T) {
	telemetryPath, edgesPath := livePayoffPaths(t)
	plans, err := readTelemetryPlanRows(telemetryPath)
	if err != nil {
		t.Fatal(err)
	}
	edges := readLiveEdges(t, edgesPath)
	since := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
	// Full resolution: display decimation (stride + newest) would collapse
	// rapid successive steps into one long-span pseudo-step.
	const fullResolution = 1 << 30

	for _, plan := range []string{"muse-code", "metamuse-coder", "antigravity", "openrouter"} {
		all := windowSeriesFromPlans(plans, plan, since, fullResolution)
		fmt.Printf("== plan %s: %d series\n", plan, len(all))
		for _, s := range all {
			steps := WindowStepsFromPoints(plan, s.Label, s.WindowMinutes, s.Points)
			up2, down2, ups := 0, 0, 0
			var maxUp float64
			var upHours []int
			for _, st := range steps {
				if st.IsReset {
					continue
				}
				if st.DeltaPercent > 0 {
					ups++
					if st.DeltaPercent > maxUp {
						maxUp = st.DeltaPercent
					}
				}
				if st.DeltaPercent > 2 {
					up2++
					upHours = append(upHours, st.StartTime.Hour())
				}
				if st.DeltaPercent < -2 {
					down2++
				}
			}
			resets := 0
			for _, st := range steps {
				if st.IsReset {
					resets++
				}
			}
			ra := ""
			if s.ResetsAt != nil {
				ra = s.ResetsAt.UTC().Format(time.RFC3339)
			}
			findings := CheckWindowSeriesContinuity(plan, s.Label, s.WindowMinutes, steps)
			nFail, nWarn := 0, 0
			for _, f := range findings {
				if f.Class == ContinuityFailure {
					nFail++
				} else {
					nWarn++
				}
			}
			points := len(s.Points)
			rng := ""
			if points > 0 {
				rng = s.Points[0].Timestamp + " .. " + s.Points[points-1].Timestamp
			}
			fmt.Printf("  window %q %dm resets=%s points=%d range=%s steps=%d nonreset=%d up=%d maxup=%.0f up>2=%d hours=%v down<-2=%d resets=%d findings FAIL=%d WARN=%d\n",
				s.Label, s.WindowMinutes, ra, points, rng, len(steps), ups+down2, ups, maxUp, up2, upHours, down2, resets, nFail, nWarn)
		}
		// Regression comparison: Session-300 vs Weekly-10080 over the same interval.
		type regWin struct {
			label   string
			minutes int
		}
		for _, w := range []regWin{{"Session quota", 300}, {"Weekly quota", 10080}, {"Claude & GPT OSS", 300}, {"Claude & GPT OSS", 10080}, {"Gemini", 10080}, {"Credit balance", 0}} {
			sel := SelectWindowSeries(all, w.label, w.minutes)
			var steps []WindowStep
			for _, s := range sel {
				steps = append(steps, WindowStepsFromPoints(plan, s.Label, s.WindowMinutes, s.Points)...)
			}
			if len(steps) == 0 {
				continue
			}
			sort.Slice(steps, func(i, j int) bool { return steps[i].StartTime.Before(steps[j].StartTime) })
			rep := RunRegressionAnalysisOnWindow(plan, w.label, w.minutes, steps)
			var tot, burn float64
			var burnN, resetN int
			var spanH float64
			if len(steps) > 0 {
				spanH = steps[len(steps)-1].EndTime.Sub(steps[0].StartTime).Hours()
			}
			for _, st := range steps {
				tot += st.DeltaPercent
				if st.IsReset {
					resetN++
					continue
				}
				if st.DeltaPercent > 0 {
					burn += st.DeltaPercent
					burnN++
				}
			}
			rate := 0.0
			if spanH > 0 {
				rate = burn / spanH
			}
			fmt.Printf("  REG %q %dm: steps=%d burnsteps=%d resets=%d sumDelta=%.0f burnDelta=%.0f spanH=%.1f burnPctPerH=%.3f regStatus=%s active=%d totalDelta=%.0f\n",
				w.label, w.minutes, len(steps), burnN, resetN, tot, burn, spanH, rate, rep.Status, rep.ActiveEdges, rep.TotalDeltaPercent)
		}
	}

	// Scalar audit for the same plans, for the jump comparison.
	var scalar []*EdgeRecord
	for _, e := range edges {
		if NormalizePlanID(e.Plan) == "metamuse-coder" || NormalizePlanID(e.Plan) == "antigravity" {
			scalar = append(scalar, e)
		}
	}
	for _, f := range CheckEdgesContinuity(scalar) {
		fmt.Printf("  SCALAR %s %s %s delta=%+.0f dur=%.0fs\n", f.Plan, f.Class, f.EdgeID, f.DeltaPercent, f.DurationSecs)
	}
}
