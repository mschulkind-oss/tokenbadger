package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// QuotaWindow is a single quota window (e.g. "Session"/"Weekly") from a
// multi-window plan report. Every field is extracted from one source object so
// a window's percent can never be combined with another window's reset or
// window length.
type QuotaWindow struct {
	Label         string     `json:"label,omitempty"`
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

	// BindingWindow records the window that is actually gating the user
	// (highest UsedPercent among percent-carrying windows, breaking ties by
	// longest WindowMinutes then latest ResetsAt). Kept separate from
	// UsedPercent / HeadlineWindowRule so edge-tracker series continuity is
	// preserved.
	BindingWindow *QuotaWindow `json:"binding_window,omitempty"`

	// Monetary & Account Balance Metrics from ai-usagebar:
	BalanceUSD *float64 `json:"balance_usd,omitempty"`
	UsedUSD    *float64 `json:"cost_usd,omitempty"`
	LimitUSD   *float64 `json:"limit_usd,omitempty"`
	Currency   string   `json:"currency,omitempty"`
	// RawText/RawTooltip capture the human-facing single-vendor text, while
	// RawPayload retains the probe response that produced this snapshot (the
	// ai-usagebar JSON document), capped at maxRawPayloadBytes so a wrong number
	// can be explained from the telemetry row alone. BuildVersion names the
	// binary that took the reading.
	RawText      string `json:"raw_text,omitempty"`
	RawTooltip   string `json:"raw_tooltip,omitempty"`
	RawPayload   string `json:"raw_payload,omitempty"`
	BuildVersion string `json:"build_version,omitempty"`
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

// NewDefaultProber returns a CompositeProber backed by NativeProber (primary)
// and AIUsageBarProber (fallback until Slice 2). resolveWindow supplies each
// plan's effective configured window in minutes for headline selection
// (typically Registry.WindowMinutes); nil falls back to the built-in
// DefaultPlans windows.
func NewDefaultProber(resolveWindow WindowResolver) *CompositeProber {
	return &CompositeProber{
		probers: []Prober{
			NewNativeProber(resolveWindow),
			&AIUsageBarProber{resolveWindow: resolveWindow},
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

// AIUsageBarProber queries the native ai-usagebar host binary for all providers and balances.
type AIUsageBarProber struct {
	// resolveWindow supplies each plan's effective configured window in minutes
	// for headline selection. Nil falls back to the built-in DefaultPlans
	// windows (see builtinWindowMinutes).
	resolveWindow WindowResolver
}

func findAIUsageBarBinary() string {
	candidates := []string{
		"ai-usagebar",
		"/usr/bin/ai-usagebar",
		"/usr/local/bin/ai-usagebar",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", "ai-usagebar"),
			filepath.Join(home, ".cargo", "bin", "ai-usagebar"),
		)
	}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// ProbeAll queries all sources that AI Usage Bar has access to in one bulk pass.
func (a *AIUsageBarProber) ProbeAll(ctx context.Context) ([]*QuotaSnapshot, error) {
	snaps, _, err := a.ProbeAllWithDebug(ctx)
	return snaps, err
}

// ProbeAllWithDebug runs the bulk probe and additionally returns the raw
// attempt capture (full unredacted payload, real per-probe timing, parse
// outcomes) for the verbose debug log. The snapshots it returns are
// unchanged: telemetry still receives the capped raw_payload.
func (a *AIUsageBarProber) ProbeAllWithDebug(ctx context.Context) ([]*QuotaSnapshot, *BulkProbeDebug, error) {
	bin := findAIUsageBarBinary()
	if bin == "" {
		return nil, &BulkProbeDebug{Success: false, Error: ErrToolNotFound.Error()}, ErrToolNotFound
	}

	start := time.Now()
	dbg := &BulkProbeDebug{Command: bin + " usage --json"}

	// 1. Primary: Run `ai-usagebar usage --json`
	cmd := exec.CommandContext(ctx, bin, "usage", "--json")
	out, err := cmd.Output()
	// Capture stdout even when the tool fails: a failing probe that still
	// prints must land in payload_full, not vanish behind the exit status.
	if len(out) > 0 {
		dbg.RawPayload = string(out)
		dbg.StdoutBytes = len(out)
	}
	if err != nil {
		dbg.Error = err.Error()
		dbg.ExitCode = exitCodeOf(err)
		dbg.Stderr = stderrTextOf(err)
	}
	if err == nil && len(out) > 0 {
		snaps, parseErr := parseAIUsageBarReport(out, a.resolveWindow)
		if parseErr == nil && len(snaps) > 0 {
			dur := time.Since(start).Seconds()
			dbg.DurationSecs = dur
			dbg.Success = true
			raw := truncateRawPayload(string(out))
			for _, s := range snaps {
				s.DurationSecs = dur
				s.Source = fmt.Sprintf("ai-usagebar (%s)", filepath.Base(bin))
				s.RawPayload = raw
				dbg.PlansFound = append(dbg.PlansFound, s.Plan)
			}
			return snaps, dbg, nil
		}
		if parseErr != nil {
			dbg.Error = parseErr.Error()
		}
	}

	// 2. Fallback: Probe known vendors individually if usage --json is absent/older version
	knownVendors := []struct {
		PlanID string
		Vendor string
	}{
		{"openai-codex", "openai"},
		{"antigravity", "antigravity"},
		{"openrouter", "openrouter"},
		{"deepseek", "deepseek"},
		{"anthropic-claude", "anthropic"},
	}

	var allSnaps []*QuotaSnapshot
	for _, kv := range knownVendors {
		snap, fdbg, probeErr := a.probeVendorWithDebug(ctx, bin, kv.PlanID, kv.Vendor)
		dbg.Fallbacks = append(dbg.Fallbacks, *fdbg)
		if probeErr == nil && snap != nil {
			allSnaps = append(allSnaps, snap)
			dbg.PlansFound = append(dbg.PlansFound, snap.Plan)
		} else {
			dbg.PlansMissing = append(dbg.PlansMissing, kv.PlanID)
		}
	}
	dbg.DurationSecs = time.Since(start).Seconds()
	if len(allSnaps) > 0 {
		dbg.Success = true
		return allSnaps, dbg, nil
	}

	if dbg.Error == "" {
		dbg.Error = "ai-usagebar returned no usable quota for any provider"
	}
	return nil, dbg, errors.New(dbg.Error)
}

// Probe queries quota or balance for a specific plan via ai-usagebar.
func (a *AIUsageBarProber) Probe(ctx context.Context, plan *Plan) (*QuotaSnapshot, error) {
	snap, _, err := a.ProbeWithDebug(ctx, plan)
	return snap, err
}

// ProbeWithDebug runs the per-plan probe and additionally returns the raw
// attempt capture for the verbose debug log.
func (a *AIUsageBarProber) ProbeWithDebug(ctx context.Context, plan *Plan) (*QuotaSnapshot, *FallbackProbeDebug, error) {
	bin := findAIUsageBarBinary()
	if bin == "" {
		return nil, &FallbackProbeDebug{PlanID: plan.ID, Success: false, Error: ErrToolNotFound.Error()}, ErrToolNotFound
	}

	start := time.Now()
	// Request the vendor key ai-usagebar accepts (upstream wants `muse-code`
	// for Meta Muse Coder); MapPlanToAIUsageBarVendor is the single place
	// that decides it, so no other path can drift back to a rejected name.
	vendor := MapPlanToAIUsageBarVendor(plan.ID, plan.Vendor)
	if vendor == "" {
		vendor = plan.ID
	}

	snap, fdbg, err := a.probeVendorWithDebug(ctx, bin, plan.ID, vendor)
	if err == nil && snap != nil {
		snap.DurationSecs = time.Since(start).Seconds()
		snap.Source = fmt.Sprintf("ai-usagebar (%s)", filepath.Base(bin))
		return snap, fdbg, nil
	}
	return nil, fdbg, err
}

// probeVendorWithDebug tries the three known ai-usagebar shapes in order and
// captures the raw attempt: the full output of the winning shape (or the
// last non-empty output on failure), the commands tried, and the first
// error detail. Telemetry payloads stay capped; only the debug capture is
// uncapped (redaction happens at write time).
func (a *AIUsageBarProber) probeVendorWithDebug(ctx context.Context, bin, planID, vendor string) (*QuotaSnapshot, *FallbackProbeDebug, error) {
	fdbg := &FallbackProbeDebug{PlanID: planID}
	start := time.Now()
	shapes := [][]string{
		{bin, "usage", "--json"},
		{bin, "--vendor", vendor, "--json"},
		{bin, "--json"},
	}
	var cmds []string
	for _, shape := range shapes {
		cmds = append(cmds, strings.Join(shape, " "))
		cmd := exec.CommandContext(ctx, shape[0], shape[1:]...)
		out, err := cmd.Output()
		// Keep stdout from every attempt, including failures: a failing probe
		// that still prints must reach payload_full.
		if len(out) > 0 {
			fdbg.RawPayload = string(out)
			fdbg.StdoutBytes = len(out)
		}
		if err != nil {
			if fdbg.Error == "" {
				fdbg.Error = err.Error()
			}
			// Record the first failure's exit status and stderr (the primary
			// `usage --json` shape); later shapes repeat the same cause here.
			if fdbg.ExitCode == 0 {
				fdbg.ExitCode = exitCodeOf(err)
			}
			if fdbg.Stderr == "" {
				fdbg.Stderr = stderrTextOf(err)
			}
			continue
		}
		if len(out) == 0 {
			continue
		}
		if snap, err := parseAIUsageBarOutput(out, planID, vendor, a.resolveWindow); err == nil && snap != nil {
			snap.RawPayload = truncateRawPayload(string(out))
			fdbg.Command = strings.Join(cmds, " ; ")
			fdbg.DurationSecs = time.Since(start).Seconds()
			fdbg.Success = true
			return snap, fdbg, nil
		}
	}
	fdbg.Command = strings.Join(cmds, " ; ")
	fdbg.DurationSecs = time.Since(start).Seconds()
	fdbg.Success = false
	if fdbg.Error == "" {
		fdbg.Error = fmt.Sprintf("ai-usagebar returned no usable quota for plan %s (vendor %s)", planID, vendor)
	}
	return nil, fdbg, errors.New(fdbg.Error)
}

// exitCodeOf returns the process exit code for an exec failure, or 0 when the
// error is not an ExitError (start/IO failure).
func exitCodeOf(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return 0
}

// stderrTextOf extracts the child stderr captured by cmd.Output, bounded to
// maxStderrDebugBytes with an explicit omission marker. This is the FULL
// bounded stderr (not a summary) so the actionable line — e.g. "unknown field
// `muse`" — survives in the debug log. Non-exit errors contribute no stderr.
// Redaction happens once, at write time, in probe_debug.go.
func stderrTextOf(err error) string {
	ee, ok := err.(*exec.ExitError)
	if !ok || len(ee.Stderr) == 0 {
		return ""
	}
	return boundStderr(string(ee.Stderr))
}

// parseAIUsageBarReport parses the full multi-provider report document emitted by `ai-usagebar usage --json`.
func parseAIUsageBarReport(data []byte, resolveWindow WindowResolver) ([]*QuotaSnapshot, error) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}

	entries, ok := obj["entries"].([]any)
	if !ok || len(entries) == 0 {
		return nil, errors.New("no entries found in ai-usagebar report")
	}

	var snaps []*QuotaSnapshot
	for _, e := range entries {
		em, ok := e.(map[string]any)
		if !ok {
			continue
		}
		id, _ := em["id"].(string)
		if id == "" {
			id, _ = em["name"].(string)
		}
		if id == "" {
			continue
		}

		planID := NormalizePlanID(id)
		snap := parseEntryToSnapshot(em, planID, resolveWindow)
		snaps = append(snaps, snap)
	}

	if len(snaps) == 0 {
		return nil, errors.New("failed to parse any snapshots from ai-usagebar report")
	}

	return snaps, nil
}

// parseEntryToSnapshot extracts quota percentages, resets, and monetary balances from an entry map.
// resolveWindow supplies planID's effective configured window for headline
// selection; nil falls back to the built-in DefaultPlans windows.
func parseEntryToSnapshot(em map[string]any, planID string, resolveWindow WindowResolver) *QuotaSnapshot {
	if resolveWindow == nil {
		resolveWindow = builtinWindowMinutes
	}
	now := time.Now().UTC()
	snap := &QuotaSnapshot{
		Plan:      planID,
		Timestamp: now,
	}

	if planStr, ok := em["plan"].(string); ok && planStr != "" {
		snap.PlanType = planStr
	}

	// 1. Collect every reported window. A plan may advertise several windows
	// (e.g. "Session" 5h and "Weekly" 7d); each window's fields are read from a
	// single source object so percent, window length, reset time and detail are
	// never combined across windows.
	windows := parseQuotaWindows(em)

	// 2. Parse sections. Metric sections already became windows above; text
	// sections still contribute monetary values and balance percentages.
	if sections, ok := em["sections"].([]any); ok {
		for _, s := range sections {
			sm, ok := s.(map[string]any)
			if !ok {
				continue
			}
			secType, _ := sm["type"].(string)
			label, _ := sm["label"].(string)
			valStr, _ := sm["value"].(string)

			switch secType {
			case "metric":
				if strings.Contains(valStr, "$") || strings.Contains(valStr, "¥") || strings.Contains(valStr, "CNY") {
					extractDollarAmounts(valStr, label, snap)
				}

			case "text":
				if usedCents, ok := sm["used_cents"].(float64); ok {
					u := usedCents / 100.0
					snap.UsedUSD = &u
				}
				if limitCents, ok := sm["limit_cents"].(float64); ok {
					l := limitCents / 100.0
					snap.LimitUSD = &l
				}
				if pct, ok := sm["percent"].(float64); ok && snap.UsedPercent == 0 {
					snap.UsedPercent = pct
				}
				if snap.UsedUSD != nil && snap.LimitUSD != nil && snap.BalanceUSD == nil {
					bal := *snap.LimitUSD - *snap.UsedUSD
					snap.BalanceUSD = &bal
				}
				extractDollarAmounts(valStr, label, snap)
			}
		}
	}

	// 3. Select the headline window deterministically and copy only its fields
	// onto the snapshot's top-level fields. Rule: prefer the plan's effective
	// configured window (resolveWindow); otherwise the nearest reported window,
	// else the shortest. The chosen rule is recorded so the choice is auditable.
	// The entry-level fields are used only when the document reports no windows
	// at all.
	snap.Windows = windows
	if len(windows) > 0 {
		if idx, rule := chooseHeadlineWindow(windows, resolveWindow(planID)); idx >= 0 {
			w := windows[idx]
			snap.UsedPercent = w.UsedPercent
			snap.WindowMinutes = w.WindowMinutes
			snap.ResetsAt = w.ResetsAt
			snap.ResetsIn = w.ResetsIn
			snap.HeadlineWindowRule = rule
			snap.HeadlineWindowLabel = w.Label
		}
		if bw, ok := SelectBindingWindow(windows); ok {
			snap.BindingWindow = bw
		}
	} else {
		if pctVal, ok := em["percent"].(float64); ok {
			snap.UsedPercent = pctVal
		}
		if win, ok := em["window_secs"].(float64); ok && win > 0 {
			snap.WindowMinutes = int(win / 60)
		}
		if rAt, ok := em["reset_at"].(string); ok && rAt != "" {
			if t, err := time.Parse(time.RFC3339, rAt); err == nil {
				snap.ResetsAt = &t
			}
		}
		if det, ok := em["detail"].(string); ok && det != "" {
			snap.ResetsIn = det
		}
	}

	// 4. Reset credits
	if rc, ok := em["reset_credits"].(map[string]any); ok {
		if credits, ok := rc["credits"].([]any); ok {
			var titles []string
			for _, c := range credits {
				if cm, ok := c.(map[string]any); ok {
					title, _ := cm["title"].(string)
					desc, _ := cm["description"].(string)
					if title != "" {
						if desc != "" {
							titles = append(titles, fmt.Sprintf("%s · %s", title, desc))
						} else {
							titles = append(titles, title)
						}
					}
				}
			}
			if len(titles) > 0 {
				snap.ResetCredit = strings.Join(titles, "; ")
			}
		}
	}

	// 5. A failed or no-reading entry is not a zero-percent reading. The
	// multi-entry report has no text field, so the warning glyph is the only
	// marker IsProbeFailureSnapshot recognizes; set it here (and the entry's own
	// error as the tooltip) so the one predicate covers this path too.
	if entryReportsNoReading(em, snap) {
		snap.RawText = probeWarningGlyph
		if errText, ok := em["error"].(string); ok && strings.TrimSpace(errText) != "" {
			snap.RawTooltip = errText
		}
	}

	return snap
}

// entryReportsNoReading reports whether an ai-usagebar entry carries no quota
// reading: it names a probe error (which wins even when the entry still echoes
// last-known metrics), or it reports no percent-carrying window, percent,
// window length, reset instant, or monetary balance. A window parsed from a
// percent-less object (QuotaWindow.NoPercent) does not count: its
// UsedPercent zero value is absent data, not a measurement. The test is
// field PRESENCE, never
// value, so a plan that genuinely reports 0% stays a reading: 0 is a
// measurement, an absent field is not. This is the same reported-vs-absent
// distinction the cache and prompt-token counts use.
func entryReportsNoReading(em map[string]any, snap *QuotaSnapshot) bool {
	if errText, ok := em["error"].(string); ok && strings.TrimSpace(errText) != "" {
		return true
	}
	if anyWindowReportsPercent(snap.Windows) || snap.BalanceUSD != nil || snap.UsedUSD != nil || snap.LimitUSD != nil {
		return false
	}
	if entryReportsPercent(em) {
		return false
	}
	if win, ok := em["window_secs"].(float64); ok && win > 0 {
		return false
	}
	if rAt, ok := em["reset_at"].(string); ok && strings.TrimSpace(rAt) != "" {
		return false
	}
	return true
}

// entryReportsPercent reports whether the entry itself, one of its metrics, or
// one of its sections carries a percent field, whatever its value. Metrics and
// metric sections already became windows, so this adds the entry-level and
// text-section spellings a report can use.
func entryReportsPercent(em map[string]any) bool {
	if _, ok := em["percent"].(float64); ok {
		return true
	}
	for _, key := range []string{"metrics", "sections"} {
		list, ok := em[key].([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if _, ok := m["percent"].(float64); ok {
				return true
			}
		}
	}
	return false
}

// parseQuotaWindows extracts every quota window from an entry's "metrics" array
// and its type-"metric" sections, preserving report order. Each returned window
// carries only values read from its own source object.
func parseQuotaWindows(em map[string]any) []QuotaWindow {
	var windows []QuotaWindow
	if metrics, ok := em["metrics"].([]any); ok {
		for _, m := range metrics {
			if mm, ok := m.(map[string]any); ok {
				if w, ok := quotaWindowFromMetric(mm); ok {
					windows = append(windows, w)
				}
			}
		}
	}
	if sections, ok := em["sections"].([]any); ok {
		for _, s := range sections {
			sm, ok := s.(map[string]any)
			if !ok {
				continue
			}
			if secType, _ := sm["type"].(string); secType != "metric" {
				continue
			}
			if w, ok := quotaWindowFromMetric(sm); ok {
				windows = append(windows, w)
			}
		}
	}
	return windows
}

// quotaWindowFromMetric builds one QuotaWindow from a single metric/section
// object, reading percent, window_secs, reset_at and detail from that object
// alone. It reports false when the object carries no quota signal.
func quotaWindowFromMetric(m map[string]any) (QuotaWindow, bool) {
	var w QuotaWindow
	if label, ok := m["label"].(string); ok {
		w.Label = label
	}
	pct, hasPct := m["percent"].(float64)
	if hasPct {
		w.UsedPercent = pct
	}
	w.NoPercent = !hasPct
	win, hasWin := m["window_secs"].(float64)
	if hasWin && win > 0 {
		w.WindowMinutes = int(win / 60)
	}
	if rAt, ok := m["reset_at"].(string); ok && rAt != "" {
		if t, err := time.Parse(time.RFC3339, rAt); err == nil {
			w.ResetsAt = &t
		}
	}
	if det, ok := m["detail"].(string); ok {
		w.ResetsIn = det
	}
	if !hasPct && !hasWin && w.ResetsAt == nil && w.ResetsIn == "" {
		return w, false
	}
	return w, true
}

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
	Label         string
	WindowMinutes int
}

func windowIdentity(w QuotaWindow) headlineWindowIdentity {
	return headlineWindowIdentity{Label: w.Label, WindowMinutes: w.WindowMinutes}
}

func (s *QuotaSnapshot) headlineIdentity() headlineWindowIdentity {
	return headlineWindowIdentity{Label: s.HeadlineWindowLabel, WindowMinutes: s.WindowMinutes}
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
	curr.HeadlineWindowRule = headlineRulePinned
	return false
}

var (
	reDollar = regexp.MustCompile(`\$([0-9]+(?:\.[0-9]+)?)`)
	reCNY    = regexp.MustCompile(`(?:¥|CNY)\s*([0-9]+(?:\.[0-9]+)?)`)
)

func extractDollarAmounts(text, label string, snap *QuotaSnapshot) {
	if text == "" {
		return
	}
	if strings.Contains(text, "$") && snap.Currency == "" {
		snap.Currency = "USD"
	} else if (strings.Contains(text, "¥") || strings.Contains(text, "CNY")) && snap.Currency == "" {
		snap.Currency = "CNY"
	}

	lines := strings.Split(text, "\n")
	if len(lines) > 1 {
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, ":", 2)
			lineLabel := label
			lineVal := line
			if len(parts) == 2 {
				lineLabel = strings.TrimSpace(parts[0])
				lineVal = strings.TrimSpace(parts[1])
			}
			extractDollarAmounts(lineVal, lineLabel, snap)
		}
		return
	}

	// Single line: check for "used of limit" pattern (e.g. "$1.23 of $14.00")
	if strings.Contains(text, " of ") {
		all := reDollar.FindAllStringSubmatch(text, -1)
		if len(all) >= 2 {
			u, err1 := strconv.ParseFloat(all[0][1], 64)
			l, err2 := strconv.ParseFloat(all[1][1], 64)
			if err1 == nil && err2 == nil {
				if snap.UsedUSD == nil {
					snap.UsedUSD = &u
				}
				if snap.LimitUSD == nil {
					snap.LimitUSD = &l
				}
				if snap.BalanceUSD == nil {
					b := l - u
					snap.BalanceUSD = &b
				}
			}
			return
		}
	}

	m := reDollar.FindStringSubmatch(text)
	if len(m) < 2 {
		m = reCNY.FindStringSubmatch(text)
	}
	if len(m) >= 2 {
		val, err := strconv.ParseFloat(m[1], 64)
		if err == nil {
			lowerLabel := strings.ToLower(label)
			if strings.Contains(lowerLabel, "used") || strings.Contains(lowerLabel, "spent") || strings.Contains(lowerLabel, "cost") {
				if snap.UsedUSD == nil {
					snap.UsedUSD = &val
				}
			} else if strings.Contains(lowerLabel, "limit") || strings.Contains(lowerLabel, "cap") || strings.Contains(lowerLabel, "total") {
				if snap.LimitUSD == nil {
					snap.LimitUSD = &val
				}
			} else {
				if snap.BalanceUSD == nil {
					snap.BalanceUSD = &val
				}
			}
		}
	}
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

func parseAIUsageBarOutput(data []byte, planID, vendor string, resolveWindow WindowResolver) (*QuotaSnapshot, error) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}

	// 1. If this is a multi-entry report:
	if entries, ok := obj["entries"].([]any); ok {
		for _, e := range entries {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			id, _ := em["id"].(string)
			shortName, _ := em["short_name"].(string)
			if strings.EqualFold(id, vendor) || strings.EqualFold(id, planID) ||
				strings.EqualFold(NormalizePlanID(id), planID) ||
				strings.EqualFold(shortName, vendor) {
				return parseEntryToSnapshot(em, planID, resolveWindow), nil
			}
		}
		return nil, fmt.Errorf("no matching entry for vendor %q / plan %q in ai-usagebar report", vendor, planID)
	}

	// 2. Single-vendor text/tooltip format
	text, _ := obj["text"].(string)
	tooltip, _ := obj["tooltip"].(string)

	lowerTooltip := strings.ToLower(tooltip)
	lowerText := strings.ToLower(text)
	lowerVendor := strings.ToLower(vendor)
	lowerPlan := strings.ToLower(planID)

	// Validate vendor scoping: reject if tooltip specifically indicates another conflicting vendor
	if (strings.Contains(lowerTooltip, "chatgpt") || strings.Contains(lowerText, "cdx")) &&
		!strings.Contains(lowerVendor, "openai") && !strings.Contains(lowerPlan, "codex") {
		return nil, fmt.Errorf("ai-usagebar single-vendor text format does not match vendor %q / plan %q", vendor, planID)
	}
	if (strings.Contains(lowerTooltip, "claude") || strings.Contains(lowerText, "cld")) &&
		!strings.Contains(lowerVendor, "anthropic") && !strings.Contains(lowerPlan, "claude") {
		return nil, fmt.Errorf("ai-usagebar single-vendor text format does not match vendor %q / plan %q", vendor, planID)
	}

	now := time.Now().UTC()
	snap := &QuotaSnapshot{
		Plan:       planID,
		Timestamp:  now,
		RawText:    text,
		RawTooltip: tooltip,
	}

	foundPct := false
	if pctVal, ok := obj["percentage"].(float64); ok {
		snap.UsedPercent = pctVal
		foundPct = true
	}

	rePct := regexp.MustCompile(`(\d+(?:\.\d+)?)%`)
	if !foundPct {
		if m := rePct.FindStringSubmatch(text); len(m) >= 2 {
			if pct, err := strconv.ParseFloat(m[1], 64); err == nil {
				snap.UsedPercent = pct
				foundPct = true
			}
		} else if m := rePct.FindStringSubmatch(tooltip); len(m) >= 2 {
			if pct, err := strconv.ParseFloat(m[1], 64); err == nil {
				snap.UsedPercent = pct
				foundPct = true
			}
		}
	}

	// Dollar / Currency extraction
	extractDollarAmounts(text, "Balance", snap)
	extractDollarAmounts(tooltip, "", snap)

	rePlan := regexp.MustCompile(`(?:ChatGPT|Claude|Plan|Tier)\s+([A-Za-z0-9_-]+)`)
	if pm := rePlan.FindStringSubmatch(tooltip); len(pm) >= 2 {
		snap.PlanType = pm[1]
	}

	reReset := regexp.MustCompile(`(?i)Resets? in\s+([^\n<]+)`)
	if rm := reReset.FindStringSubmatch(tooltip); len(rm) >= 2 {
		snap.ResetsIn = strings.TrimSpace(rm[1])
	} else if rm := reReset.FindStringSubmatch(text); len(rm) >= 2 {
		snap.ResetsIn = strings.TrimSpace(rm[1])
	}

	reCredit := regexp.MustCompile(`(?i)Reset credits?.*?([A-Za-z0-9\s·]+expires[^\n<]+)`)
	if cm := reCredit.FindStringSubmatch(tooltip); len(cm) >= 2 {
		snap.ResetCredit = strings.TrimSpace(cm[1])
	}

	// A text carrying no percent and no monetary reading is a no-reading, not a
	// 0% reading: mark it with the one sentinel glyph, keeping the tooltip.
	if !foundPct && snap.BalanceUSD == nil && snap.UsedUSD == nil && snap.LimitUSD == nil {
		snap.RawText = probeWarningGlyph
	}

	return snap, nil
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
