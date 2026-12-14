package quota

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// QuotaWindow is a single quota window (e.g. "Session"/"Weekly") from a
// multi-window plan report. Every field is extracted from one source object so
// a window's percent can never be combined with another window's reset or
// window length.
type QuotaWindow struct {
	Label         string     `json:"label,omitempty"`
	Group         string     `json:"group,omitempty"`
	UsedPercent   float64    `json:"used_percent"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	ResetsIn      string     `json:"resets_in,omitempty"`
	// NoPercent records that this window was parsed from an object that
	// carried no percent field, so its UsedPercent zero value is not a
	// measurement. The sense is negative so rows written before the flag
	// existed decode with the zero value (false) and keep their reading
	// classification; omitempty keeps the telemetry shape byte-identical
	// for every window that does report a percent.
	NoPercent bool `json:"no_percent,omitempty"`
	// Disabled marks a limit the plan has that does not currently apply
	// (for example a 5-hour limit while the weekly limit is exhausted). It is
	// kept as a window so the set of bars never shifts with the cycle; it
	// always also sets NoPercent, because it has no meaningful 0 or 100.
	Disabled bool `json:"disabled,omitempty"`
}

// windowReportsPercent reports whether a window carries a percent
// measurement. The test is field PRESENCE, never the value, so a genuine 0%
// stays a reading while a window parsed from a percent-less object does not
// count.
func windowReportsPercent(w QuotaWindow) bool { return !w.NoPercent }

// anyWindowReportsPercent reports whether at least one window carries a
// percent measurement.
func anyWindowReportsPercent(windows []QuotaWindow) bool {
	for _, w := range windows {
		if windowReportsPercent(w) {
			return true
		}
	}
	return false
}

// QuotaSnapshot records a zero-token point-in-time quota reading for a plan.
type QuotaSnapshot struct {
	Plan          string     `json:"plan"`
	Timestamp     time.Time  `json:"timestamp"`
	UsedPercent   float64    `json:"used_percent"`
	WindowMinutes int        `json:"window_minutes,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
	ResetsIn      string     `json:"resets_in,omitempty"`
	PlanType      string     `json:"plan_type,omitempty"`
	ResetCredit   string     `json:"reset_credit,omitempty"`
	Source        string     `json:"source"`
	DurationSecs  float64    `json:"duration_secs"`

	// Windows retains every window reported for the plan (e.g. Session +
	// Weekly). The headline fields above mirror the selected window; this list
	// is additive so existing JSON consumers and edge detection keep reading
	// used_percent/window_minutes/resets_at unchanged.
	Windows []QuotaWindow `json:"windows,omitempty"`

	// HeadlineWindowRule names the rule that selected the headline window:
	// "configured" (exact match to the plan's effective window), "nearest"
	// (effective window not reported), "shortest" (no effective window),
	// "first" (no window reports a length), or "pinned" (the tracker kept the
	// previously selected window). Recording the rule keeps the choice
	// auditable from the telemetry row alone.
	HeadlineWindowRule string `json:"headline_window_rule,omitempty"`

	// HeadlineWindowLabel names the reported window (e.g. "Session quota") the
	// headline percent was read from. Together with WindowMinutes it is the
	// window identity the tracker pins across polls, so the series keeps
	// measuring one window instead of re-selecting from scratch each poll.
	HeadlineWindowLabel string `json:"headline_window_label,omitempty"`
	// HeadlineWindowGroup names the pool the headline window belongs to when
	// the source groups windows (antigravity's "Gemini Models" and "Claude &
	// GPT Models" both report a "Weekly" 10080-minute window). Empty for
	// sources without groups and for rows written before it was retained.
	HeadlineWindowGroup string `json:"headline_window_group,omitempty"`

	// BindingWindow records the window that is actually gating the user
	// (highest UsedPercent among percent-carrying windows, breaking ties by
	// longest WindowMinutes then latest ResetsAt). Kept separate from
	// UsedPercent / HeadlineWindowRule so edge-tracker series continuity is
	// preserved.
	BindingWindow *QuotaWindow `json:"binding_window,omitempty"`

	// Monetary & Account Balance Metrics:
	BalanceUSD *float64 `json:"balance_usd,omitempty"`
	UsedUSD    *float64 `json:"cost_usd,omitempty"`
	LimitUSD   *float64 `json:"limit_usd,omitempty"`
	Currency   string   `json:"currency,omitempty"`
	// RawText/RawTooltip capture the human-facing single-vendor text, while
	// RawPayload retains the probe response that produced this snapshot, capped
	// at maxRawPayloadBytes so a wrong number can be explained from the
	// telemetry row alone. BuildVersion names the binary that took the reading.
	RawText        string `json:"raw_text,omitempty"`
	RawTooltip     string `json:"raw_tooltip,omitempty"`
	RawPayload     string `json:"raw_payload,omitempty"`
	rawPayloadFull string
	BuildVersion   string `json:"build_version,omitempty"`
}

// Prober provides an abstraction for zero-token quota querying.
type Prober interface {
	Probe(ctx context.Context, plan *Plan) (*QuotaSnapshot, error)
}

// AllProber provides an abstraction for bulk zero-token querying across all configured sources.
type AllProber interface {
	ProbeAll(ctx context.Context) ([]*QuotaSnapshot, error)
}

// CompositeProber routes probing across available backends.
type CompositeProber struct {
	probers []Prober
}

// NewDefaultProber returns a CompositeProber backed solely by NativeProber.
// resolveWindow supplies each plan's effective configured window in minutes for
// headline selection (typically Registry.WindowMinutes); nil falls back to the
// built-in DefaultPlans windows.
func NewDefaultProber(resolveWindow WindowResolver) *CompositeProber {
	return &CompositeProber{
		probers: []Prober{
			NewNativeProber(resolveWindow),
		},
	}
}

// NewDefaultProberForRegistry returns a CompositeProber backed solely by a
// Registry-bound NativeProber so ProbeAll probes only Registry.EnabledPlans().
func NewDefaultProberForRegistry(reg *Registry) *CompositeProber {
	return &CompositeProber{
		probers: []Prober{
			NewNativeProberWithRegistry(reg),
		},
	}
}

// Probe attempts probing across registered backends in order.
func (c *CompositeProber) Probe(ctx context.Context, plan *Plan) (*QuotaSnapshot, error) {
	var errs []error
	for _, p := range c.probers {
		snap, err := p.Probe(ctx, plan)
		if err == nil && snap != nil {
			return snap, nil
		}
		if err != nil && !errors.Is(err, ErrUnsupportedPlan) && !errors.Is(err, ErrToolNotFound) {
			errs = append(errs, err)
		}
	}
	if len(errs) == 1 {
		return nil, errs[0]
	}
	if len(errs) > 1 {
		return nil, errors.Join(errs...)
	}
	return nil, fmt.Errorf("no suitable probe found for plan %s", plan.ID)
}

// ProbeAllWithDebug attempts bulk probing across registered backends,
// delegating to the first backend that supports raw-attempt reporting and
// wrapping plain AllProbers with measured timing otherwise.
func (c *CompositeProber) ProbeAllWithDebug(ctx context.Context) ([]*QuotaSnapshot, *BulkProbeDebug, error) {
	var errs []string
	var lastDbg *BulkProbeDebug
	for _, p := range c.probers {
		if dp, ok := p.(DetailedAllProber); ok {
			snaps, dbg, err := dp.ProbeAllWithDebug(ctx)
			if err == nil && len(snaps) > 0 {
				return snaps, dbg, nil
			}
			lastDbg = dbg
			if err != nil && !errors.Is(err, ErrUnsupportedPlan) && !errors.Is(err, ErrToolNotFound) {
				errs = append(errs, err.Error())
			}
			continue
		}
		if ap, ok := p.(AllProber); ok {
			start := time.Now()
			snaps, err := ap.ProbeAll(ctx)
			dbg := &BulkProbeDebug{Command: "bulk ProbeAll", DurationSecs: time.Since(start).Seconds()}
			if err == nil && len(snaps) > 0 {
				dbg.Success = true
				for _, s := range snaps {
					dbg.PlansFound = append(dbg.PlansFound, s.Plan)
				}
				return snaps, dbg, nil
			}
			if err != nil && !errors.Is(err, ErrUnsupportedPlan) && !errors.Is(err, ErrToolNotFound) {
				errs = append(errs, err.Error())
			}
		}
	}
	if len(errs) > 0 {
		if lastDbg != nil {
			return nil, lastDbg, errors.New(lastDbg.Error)
		}
		return nil, &BulkProbeDebug{Success: false, Error: strings.Join(errs, "; ")}, fmt.Errorf("probe all failed: %s", strings.Join(errs, "; "))
	}
	return nil, &BulkProbeDebug{Success: false, Error: "no suitable prober supports ProbeAll"}, errors.New("no suitable prober supports ProbeAll")
}

// ProbeWithDebug routes a per-plan probe with raw-attempt reporting,
// wrapping plain Probers with measured timing otherwise.
func (c *CompositeProber) ProbeWithDebug(ctx context.Context, plan *Plan) (*QuotaSnapshot, *FallbackProbeDebug, error) {
	var errs []string
	for _, p := range c.probers {
		if dp, ok := p.(DetailedProber); ok {
			return dp.ProbeWithDebug(ctx, plan)
		}
		start := time.Now()
		snap, err := p.Probe(ctx, plan)
		fdbg := &FallbackProbeDebug{PlanID: plan.ID, DurationSecs: time.Since(start).Seconds()}
		if err == nil && snap != nil {
			fdbg.Success = true
			return snap, fdbg, nil
		}
		if err != nil && !errors.Is(err, ErrUnsupportedPlan) && !errors.Is(err, ErrToolNotFound) {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return nil, &FallbackProbeDebug{PlanID: plan.ID, Success: false, Error: strings.Join(errs, "; ")}, fmt.Errorf("probe failed: %s", strings.Join(errs, "; "))
	}
	return nil, &FallbackProbeDebug{PlanID: plan.ID, Success: false, Error: fmt.Sprintf("no suitable probe found for plan %s", plan.ID)}, fmt.Errorf("no suitable probe found for plan %s", plan.ID)
}

// ProbeAll attempts bulk probing across registered backends supporting AllProber.
func (c *CompositeProber) ProbeAll(ctx context.Context) ([]*QuotaSnapshot, error) {
	var errs []string
	for _, p := range c.probers {
		if ap, ok := p.(AllProber); ok {
			snaps, err := ap.ProbeAll(ctx)
			if err == nil && len(snaps) > 0 {
				return snaps, nil
			}
			if err != nil && !errors.Is(err, ErrUnsupportedPlan) && !errors.Is(err, ErrToolNotFound) {
				errs = append(errs, err.Error())
			}
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("probe all failed: %s", strings.Join(errs, "; "))
	}
	return nil, errors.New("no suitable prober supports ProbeAll")
}

var (
	ErrUnsupportedPlan = errors.New("unsupported plan")
	ErrToolNotFound    = errors.New("underlying tool not found")
)

// Headline-window selection rules. Each is recorded on QuotaSnapshot
// (headline_window_rule) so a non-obvious choice is auditable from the
// telemetry row alone.
const (
	headlineRuleConfigured = "configured" // exact match to the plan's effective window
	headlineRuleNearest    = "nearest"    // effective window not reported; closest reported window
	headlineRuleShortest   = "shortest"   // no effective window; shortest reported window
	headlineRuleFirst      = "first"      // no window reports a length; first window
	headlineRulePinned     = "pinned"     // tracker kept the previously selected window
)

// WindowResolver returns the effective configured quota window in minutes for a
// plan ID (the plan registry / user override), or 0 when the plan has no
// configured window (dynamic/unknown plans).
type WindowResolver func(planID string) int

// chooseHeadlineWindow returns the index of the window that drives the
// snapshot's headline fields and the rule that selected it. Rule: prefer the
// plan's effective window (configuredMinutes > 0) when the document reports it;
// otherwise the reported window nearest to it, and with no effective window the
// shortest reported window. When no window reports a length, the first window
// is used. Returns (-1, "") only when windows is empty.
func chooseHeadlineWindow(windows []QuotaWindow, configuredMinutes int) (int, string) {
	if len(windows) == 0 {
		return -1, ""
	}
	if configuredMinutes > 0 {
		for i, w := range windows {
			if w.WindowMinutes == configuredMinutes {
				return i, headlineRuleConfigured
			}
		}
		best, bestDist := -1, 0
		for i, w := range windows {
			if w.WindowMinutes <= 0 {
				continue
			}
			dist := w.WindowMinutes - configuredMinutes
			if dist < 0 {
				dist = -dist
			}
			if best < 0 || dist < bestDist || (dist == bestDist && w.WindowMinutes < windows[best].WindowMinutes) {
				best, bestDist = i, dist
			}
		}
		if best >= 0 {
			return best, headlineRuleNearest
		}
	}
	best := -1
	for i, w := range windows {
		if w.WindowMinutes <= 0 {
			continue
		}
		if best < 0 || w.WindowMinutes < windows[best].WindowMinutes {
			best = i
		}
	}
	if best < 0 {
		return 0, headlineRuleFirst
	}
	return best, headlineRuleShortest
}

// builtinWindowMinutes returns the built-in DefaultPlans window for planID, or 0
// for unknown/dynamic plans (which fall back to the shortest window). The id is
// normalized first so an alias the registry spells differently (muse-code) still
// resolves its configured window instead of silently falling through to 0.
func builtinWindowMinutes(planID string) int {
	if p, ok := DefaultPlans()[NormalizePlanID(planID)]; ok {
		return p.WindowMinutes
	}
	return 0
}

// headlineWindowIdentity is the (label, window_minutes) pair naming which
// reported window a percent was measured against. It is the key the tracker
// pins on: a change means the series moved to a different window, which a
// duration- or resets_at-only guard cannot see (antigravity reports two pools
// at the same 300 minutes).
type headlineWindowIdentity struct {
	Group         string
	Label         string
	WindowMinutes int
}

func windowIdentity(w QuotaWindow) headlineWindowIdentity {
	return headlineWindowIdentity{Group: w.Group, Label: w.Label, WindowMinutes: w.WindowMinutes}
}

func (s *QuotaSnapshot) headlineIdentity() headlineWindowIdentity {
	return headlineWindowIdentity{Group: s.HeadlineWindowGroup, Label: s.HeadlineWindowLabel, WindowMinutes: s.WindowMinutes}
}

// present reports whether the identity carries any signal; an all-zero
// identity (an old row or a plan with no reported windows) cannot be pinned.
func (id headlineWindowIdentity) present() bool {
	return id.Label != "" || id.WindowMinutes != 0
}

// same reports whether two identities name the same window. Minutes must
// match; labels match when equal or when either side is missing, so a state
// row written before the label was retained still matches by length alone.
func (id headlineWindowIdentity) same(other headlineWindowIdentity) bool {
	if id.WindowMinutes != other.WindowMinutes {
		return false
	}
	if id.Group != "" && other.Group != "" && id.Group != other.Group {
		return false
	}
	return id.Label == other.Label || id.Label == "" || other.Label == ""
}

// pinHeadlineWindow re-points curr's headline fields at the window matching
// prev's headline identity when that window is still reported, so the percent
// series keeps measuring the same window across polls instead of re-selecting
// from scratch. It returns true when the previously selected window has
// vanished (a genuine window switch): the caller records the switch and must
// not read the percent change as burn. The pin's memory is the tracker's
// persisted LastSnapshots, so it survives a daemon restart.
//
// A pinned identity that carries no label (a state row written before the label
// was retained) can only match by window length. That is safe only when the
// report names exactly one pool of that length: antigravity reports both
// "Gemini" and "Claude & GPT OSS" at 300 minutes, so a wildcard match there
// would silently adopt whichever pool the report lists first. With more than
// one distinct label the pinned pool is unknowable, so the pin declines to
// re-point (the report's own labelled selection stands) and reports a switch,
// keeping the move out of the burn series. Repeated entries of ONE label are
// one candidate, not an ambiguity: ai-usagebar lists each pool in both
// "metrics" and "sections", so every reported window arrives twice.
//
// Consequence -- the latch (open decision, §12 of
// docs/reference/host-layout-and-quota-pipeline.md): because a still-reported
// pinned identity always wins, a shorter window that vanished and later
// reappears does not retake the headline. The series stays on the previously
// selected window and the row is labelled "pinned"; only a pinned identity
// that vanishes moves the headline, and that move is reported as a switch.
// Whether the headline may instead follow the configured/shortest window when
// it reappears (option B) or must keep the latch (option A) is undecided.
func pinHeadlineWindow(prev, curr *QuotaSnapshot) (switched bool) {
	if prev == nil || curr == nil {
		return false
	}
	id := prev.headlineIdentity()
	if !id.present() {
		return false
	}
	match := -1
	for i, w := range curr.Windows {
		if !windowIdentity(w).same(id) {
			continue
		}
		if id.Label != "" {
			match = i
			break
		}
		// An unlabelled pin matches by length alone. A repeat of the label
		// already matched is the same candidate (the report lists each pool in
		// both metrics and sections); only a different label is ambiguous.
		if match < 0 {
			match = i
		} else if curr.Windows[match].Label != w.Label {
			return true
		}
	}
	if match < 0 {
		return true
	}
	w := curr.Windows[match]
	curr.UsedPercent = w.UsedPercent
	curr.WindowMinutes = w.WindowMinutes
	curr.ResetsAt = w.ResetsAt
	curr.ResetsIn = w.ResetsIn
	curr.HeadlineWindowLabel = w.Label
	curr.HeadlineWindowGroup = w.Group
	curr.HeadlineWindowRule = headlineRulePinned
	return false
}

// maxRawPayloadBytes caps the probe response copied into each telemetry row. A
// few KB keeps a wrong reading explainable from the log alone without letting a
// large report bloat quota_telemetry.jsonl.
const maxRawPayloadBytes = 4096

// truncateRawPayload returns payload unchanged when it fits the cap, otherwise
// the leading cap followed by an explicit marker naming the dropped bytes, so a
// truncated payload is never mistaken for the complete response.
func truncateRawPayload(payload string) string {
	if len(payload) <= maxRawPayloadBytes {
		return payload
	}
	dropped := len(payload) - maxRawPayloadBytes
	return payload[:maxRawPayloadBytes] + fmt.Sprintf("…[raw payload truncated: %d bytes omitted]", dropped)
}

// MockProber supports deterministic testing and simulated edge transitions.
type MockProber struct {
	Snapshots map[string]*QuotaSnapshot
}

func (mp *MockProber) Probe(ctx context.Context, plan *Plan) (*QuotaSnapshot, error) {
	if s, ok := mp.Snapshots[plan.ID]; ok {
		cp := *s
		cp.Timestamp = time.Now().UTC()
		return &cp, nil
	}
	return nil, fmt.Errorf("no mock snapshot for plan %s", plan.ID)
}
