package quota

import "testing"

// ai-usagebar lists each pool in both "metrics" and "sections", so a live
// antigravity or muse-code report carries every window twice. Those repeats are
// the same candidate; only a second label at the same length is the genuine
// ambiguity the pin must refuse. Before item 73 the pin counted entries, so an
// ordinary percent change next to a duplicate report was marked window_switch.

// An unlabelled previous identity of one length must pin to the one label the
// report names, even when that label is listed twice.
func TestPinHeadlineWindow_DuplicateEntriesOfOneLabelAreNotAmbiguity(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300, // pre-label state row: minutes only
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 4, WindowMinutes: 300,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Gemini", 300, 4, "2026-10-17T08:47:44Z"),
			liveWindow(t, "Gemini", 300, 4, "2026-10-17T08:47:44Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); switched {
		t.Fatal("two entries of one label are one candidate: the pin must not report a switch")
	}
	if curr.HeadlineWindowLabel != "Gemini" || curr.HeadlineWindowRule != headlineRulePinned || curr.UsedPercent != 4 {
		t.Fatalf("the pin must re-point at the single distinct label: %+v", curr)
	}
}

// The genuine ambiguity: two same-length candidates with different labels make
// the pool the unlabelled previous identity measured unknowable, so the pin
// must still report a switch and leave the stateless selection alone.
func TestPinHeadlineWindow_DistinctSameLengthLabelsAreAmbiguity(t *testing.T) {
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300, // pre-label state row: minutes only
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 31, WindowMinutes: 300,
		HeadlineWindowLabel: "Claude & GPT OSS", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Claude & GPT OSS", 300, 31, "2026-10-17T09:17:05Z"),
			liveWindow(t, "Gemini", 300, 2, "2026-10-17T08:47:44Z"),
		},
	}
	if switched := pinHeadlineWindow(prev, curr); !switched {
		t.Fatal("two distinct labels at the pinned length must report a switch")
	}
	if curr.HeadlineWindowRule == headlineRulePinned {
		t.Fatalf("an ambiguous pin must not adopt a pool: %+v", curr)
	}
}

// The invariant: a spurious pin switch must not relabel an ordinary percent
// change as window_switch. The pin keeps the duplicated pool, so the +2 move is
// recorded as the consumption it is.
func TestCreateEdge_SpuriousPinSwitchDoesNotMarkOrdinaryBurn(t *testing.T) {
	plan := DefaultPlans()["antigravity"]
	prev := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:23:50Z"),
		UsedPercent: 2, WindowMinutes: 300, // pre-label state row: minutes only
	}
	curr := &QuotaSnapshot{
		Plan: "antigravity", Timestamp: mustParseTime(t, "2026-10-17T04:24:20Z"),
		UsedPercent: 4, WindowMinutes: 300,
		HeadlineWindowLabel: "Gemini", HeadlineWindowRule: headlineRuleConfigured,
		Windows: []QuotaWindow{
			liveWindow(t, "Gemini", 300, 4, "2026-10-17T08:47:44Z"),
			liveWindow(t, "Gemini", 300, 4, "2026-10-17T08:47:44Z"),
		},
	}
	pinSwitched := pinHeadlineWindow(prev, curr)
	tr := &Tracker{}
	if !tr.isEdgeTransition(prev, curr) {
		t.Fatal("the +2 percent change must still be an edge")
	}
	edge := tr.createEdge(plan, prev, curr, pinSwitched)
	if edge.WindowSwitch {
		t.Fatalf("a duplicate-entry pin verdict must not mark an ordinary burn window_switch: %+v", edge)
	}
	if edge.DeltaPercent != 2 {
		t.Errorf("delta = %v, want 2", edge.DeltaPercent)
	}
	if !EdgeCountsAsConsumption(edge) {
		t.Error("a same-identity +2 percent rise is genuine consumption")
	}
}
