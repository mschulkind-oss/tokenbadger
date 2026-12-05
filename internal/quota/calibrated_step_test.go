package quota

import "testing"

// ITEM35: one shared predicate decides whether an edge is a calibrated ~1.0%
// step. It must compose the same non-consumption notion as the wire rollup and
// the frontend (item 32): a reset, a window roll, or a window switch re-bases
// or re-measures the window and never counts, while a genuine same-identity
// ~1.0% burn edge still does. The tolerance bounds are the calibrated
// tolerance used everywhere else in the codebase (+/-0.05).
func TestEdgeIsCalibratedStep(t *testing.T) {
	cases := []struct {
		name string
		edge *EdgeRecord
		want bool
	}{
		{"genuine one percent burn", &EdgeRecord{FromPercent: 40, ToPercent: 41, DeltaPercent: 1.0}, true},
		{"genuine inside lower tolerance", &EdgeRecord{FromPercent: 40, ToPercent: 41, DeltaPercent: 0.96}, true},
		{"genuine inside upper tolerance", &EdgeRecord{FromPercent: 40, ToPercent: 41, DeltaPercent: 1.04}, true},
		{"below tolerance is not one percent", &EdgeRecord{DeltaPercent: 0.94}, false},
		{"above tolerance is not one percent", &EdgeRecord{DeltaPercent: 1.06}, false},
		{"one percent window switch", &EdgeRecord{DeltaPercent: 1.0, WindowSwitch: true}, false},
		{"one percent window roll", &EdgeRecord{DeltaPercent: 1.0, WindowRoll: true}, false},
		{"reset", &EdgeRecord{DeltaPercent: 1.0, IsReset: true}, false},
		{"negative delta", &EdgeRecord{DeltaPercent: -1.0}, false},
		{"multi step", &EdgeRecord{DeltaPercent: 29.0}, false},
		{"nil edge", nil, false},
	}
	for _, tc := range cases {
		if got := EdgeIsCalibratedStep(tc.edge); got != tc.want {
			t.Errorf("%s: EdgeIsCalibratedStep = %v, want %v", tc.name, got, tc.want)
		}
	}
}
