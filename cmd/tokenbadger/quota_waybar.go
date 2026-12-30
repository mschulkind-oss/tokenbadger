package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

const (
	defaultWaybarMaxAge        = 10 * time.Minute
	defaultWaybarColorLow      = "#a6e3a1"
	defaultWaybarColorMid      = "#f9e2af"
	defaultWaybarColorHigh     = "#fab387"
	defaultWaybarColorCritical = "#f38ba8"
)

type waybarOutput struct {
	Text    string `json:"text"`
	Tooltip string `json:"tooltip"`
	Class   string `json:"class"`
}

func runQuotaWaybar(args []string, out, diag io.Writer, reg *quota.Registry) int {
	return runQuotaWaybarWithNow(args, out, diag, reg, time.Now)
}

func runQuotaWaybarWithNow(args []string, out, diag io.Writer, reg *quota.Registry, nowFn func() time.Time) int {
	fs := flag.NewFlagSet("quota waybar", flag.ContinueOnError)
	fs.SetOutput(diag)
	planFlag := fs.String("plan", "", "plan ID or vendor slug")
	formatFlag := fs.String("format", "", "output format template")
	colorLowFlag := fs.String("color-low", defaultWaybarColorLow, "Pango color for low utilization (< 50%)")
	colorMidFlag := fs.String("color-mid", defaultWaybarColorMid, "Pango color for mid utilization (50-74%)")
	colorHighFlag := fs.String("color-high", defaultWaybarColorHigh, "Pango color for high utilization (75-89%)")
	colorCriticalFlag := fs.String("color-critical", defaultWaybarColorCritical, "Pango color for critical utilization (>= 90%)")
	maxAgeFlag := fs.Duration("max-age", defaultWaybarMaxAge, "maximum age before a cached reading is marked stale")
	execIfFlag := fs.Bool("exec-if", false, "exit 1 when no usable quota reading is available")
	webURLFlag := fs.String("web-url", defaultQuotaExportWebURL, "web dashboard URL for quota view")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if reg == nil {
		return emitEmptyWaybar(out, *execIfFlag)
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	state, err := quota.LoadTrackerState(reg.DurableDir())
	if err != nil || state == nil {
		return emitEmptyWaybar(out, *execIfFlag)
	}
	cachedSnaps := quota.CanonicalSnapshotMap(state.LastSnapshots)

	plan, snap := selectWaybarPlanAndSnapshot(reg, cachedSnaps, strings.TrimSpace(*planFlag), now)
	if plan == nil || snap == nil {
		return emitEmptyWaybar(out, *execIfFlag)
	}

	windows, anyExpired := normalizeExpiredWindows(exportWindowsForSnapshot(snap), snap.Timestamp, now)
	bw, hasBinding := quota.SelectBindingWindow(windows)
	hasBalance := snap.BalanceUSD != nil || snap.UsedUSD != nil || snap.LimitUSD != nil
	if !hasBinding && !hasBalance {
		return emitEmptyWaybar(out, *execIfFlag)
	}

	severity := "low"
	color := *colorLowFlag
	if hasBinding {
		switch {
		case bw.UsedPercent >= 90:
			severity = "critical"
			color = *colorCriticalFlag
		case bw.UsedPercent >= 75:
			severity = "high"
			color = *colorHighFlag
		case bw.UsedPercent >= 50:
			severity = "mid"
			color = *colorMidFlag
		default:
			severity = "low"
			color = *colorLowFlag
		}
	}

	stale := anyExpired || snap.Timestamp.IsZero() || (*maxAgeFlag > 0 && now.Sub(snap.Timestamp) > *maxAgeFlag)
	class := severity
	if stale {
		class += " stale"
	}

	currency := strings.TrimSpace(snap.Currency)
	if currency == "" {
		currency = "USD"
	}

	bindingPct := ""
	bindingReset := ""
	bindingLabel := ""
	if hasBinding {
		bindingPct = formatWaybarPercent(bw.UsedPercent)
		bindingReset = formatWaybarReset(bw.ResetsAt, now)
		bindingLabel = formatExportWindowLabel(*bw)
	}

	balanceStr := ""
	if snap.BalanceUSD != nil {
		balanceStr = formatExportCurrency(*snap.BalanceUSD, currency)
	}
	usedUSDStr := ""
	if snap.UsedUSD != nil {
		usedUSDStr = formatExportCurrency(*snap.UsedUSD, currency)
	}

	planID := canonicalExportPlanID(plan)
	tmpl := *formatFlag
	if tmpl == "" {
		if hasBinding {
			tmpl = "{vendor}: {binding_pct}"
		} else {
			tmpl = "{vendor}: {balance}"
		}
	}

	replacer := strings.NewReplacer(
		"{binding_pct}", bindingPct,
		"{binding_reset}", bindingReset,
		"{binding_label}", bindingLabel,
		"{plan}", planID,
		"{vendor}", plan.Vendor,
		"{balance}", balanceStr,
		"{used_usd}", usedUSDStr,
	)
	rendered := replacer.Replace(tmpl)

	pangoText := fmt.Sprintf(`<span color="%s">%s</span>`, html.EscapeString(color), html.EscapeString(rendered))
	tooltip := buildWaybarTooltip(plan, planID, snap, windows, bw, hasBinding, currency, stale, now, *webURLFlag)

	payload := waybarOutput{
		Text:    pangoText,
		Tooltip: tooltip,
		Class:   class,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return emitEmptyWaybar(out, *execIfFlag)
	}
	fmt.Fprintln(out, string(b))
	return 0
}

func emitEmptyWaybar(out io.Writer, execIf bool) int {
	fmt.Fprintln(out, "{}")
	if execIf {
		return 1
	}
	return 0
}

func selectWaybarPlanAndSnapshot(reg *quota.Registry, cachedSnaps map[string]*quota.QuotaSnapshot, target string, now time.Time) (*quota.Plan, *quota.QuotaSnapshot) {
	if target != "" {
		p, ok := reg.Get(target)
		if !ok {
			if norm := quota.NormalizePlanID(target); norm != "" {
				p, ok = reg.Get(norm)
			}
		}
		if !ok {
			p, ok = reg.FindByVendor(target)
		}
		if !ok || p == nil || !p.Enabled {
			return nil, nil
		}
		snap := cachedSnaps[canonicalExportPlanID(p)]
		if !isUsableWaybarSnapshot(snap) {
			return nil, nil
		}
		return p, snap
	}

	enabled := reg.EnabledPlans()
	var bestPlan *quota.Plan
	var bestSnap *quota.QuotaSnapshot
	bestHasBinding := false
	bestPct := -1.0

	for _, p := range enabled {
		snap := cachedSnaps[canonicalExportPlanID(p)]
		if !isUsableWaybarSnapshot(snap) {
			continue
		}
		windows, _ := normalizeExpiredWindows(exportWindowsForSnapshot(snap), snap.Timestamp, now)
		bw, hasBinding := quota.SelectBindingWindow(windows)
		if bestPlan == nil {
			bestPlan = p
			bestSnap = snap
			bestHasBinding = hasBinding
			if hasBinding {
				bestPct = bw.UsedPercent
			}
			continue
		}
		if hasBinding && (!bestHasBinding || bw.UsedPercent > bestPct) {
			bestPlan = p
			bestSnap = snap
			bestHasBinding = true
			bestPct = bw.UsedPercent
		}
	}
	return bestPlan, bestSnap
}

func isUsableWaybarSnapshot(snap *quota.QuotaSnapshot) bool {
	if snap == nil || quota.IsProbeFailureSnapshot(snap) || !quota.IsQuotaReading(snap) {
		return false
	}
	windows := exportWindowsForSnapshot(snap)
	if _, ok := quota.SelectBindingWindow(windows); ok {
		return true
	}
	return snap.BalanceUSD != nil || snap.UsedUSD != nil || snap.LimitUSD != nil
}

func formatWaybarPercent(pct float64) string {
	s := fmt.Sprintf("%.1f", pct)
	s = strings.TrimSuffix(s, ".0")
	return s + "%"
}

func formatWaybarReset(resetsAt *time.Time, now time.Time) string {
	if resetsAt == nil || resetsAt.IsZero() {
		return ""
	}
	d := resetsAt.Sub(now)
	if d <= 0 {
		return "0m"
	}
	if d >= 24*time.Hour {
		days := int(d / (24 * time.Hour))
		hours := int((d % (24 * time.Hour)) / time.Hour)
		if hours > 0 {
			return fmt.Sprintf("%dd %dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if d >= time.Hour {
		hours := int(d / time.Hour)
		mins := int((d % time.Hour) / time.Minute)
		if mins > 0 {
			return fmt.Sprintf("%dh %dm", hours, mins)
		}
		return fmt.Sprintf("%dh", hours)
	}
	if d >= time.Minute {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	secs := int(d / time.Second)
	if secs < 1 {
		secs = 1
	}
	return fmt.Sprintf("%ds", secs)
}

func buildWaybarTooltip(
	p *quota.Plan,
	planID string,
	snap *quota.QuotaSnapshot,
	windows []quota.QuotaWindow,
	bw *quota.QuotaWindow,
	hasBinding bool,
	currency string,
	stale bool,
	now time.Time,
	webURL string,
) string {
	var lines []string
	tier := p.PlanType
	if snap.PlanType != "" {
		tier = snap.PlanType
	}
	header := p.Name
	if header == "" {
		header = planID
	}
	if tier != "" {
		header = fmt.Sprintf("%s (%s)", header, tier)
	}
	lines = append(lines, header)

	if hasBinding && bw != nil {
		resetStr := formatWaybarReset(bw.ResetsAt, now)
		if resetStr != "" {
			lines = append(lines, fmt.Sprintf("Binding: %s %s (resets in %s)", formatExportWindowLabel(*bw), formatWaybarPercent(bw.UsedPercent), resetStr))
		} else {
			lines = append(lines, fmt.Sprintf("Binding: %s %s", formatExportWindowLabel(*bw), formatWaybarPercent(bw.UsedPercent)))
		}
	}

	for _, w := range windows {
		if w.Disabled {
			lines = append(lines, fmt.Sprintf("%s: disabled", formatExportWindowLabel(w)))
			continue
		}
		if w.NoPercent {
			continue
		}
		label := formatExportWindowLabel(w)
		if hasBinding && bw != nil && label == formatExportWindowLabel(*bw) && w.Group == bw.Group && w.WindowMinutes == bw.WindowMinutes {
			continue
		}
		resetStr := formatWaybarReset(w.ResetsAt, now)
		if resetStr != "" {
			lines = append(lines, fmt.Sprintf("%s: %s (resets in %s)", label, formatWaybarPercent(w.UsedPercent), resetStr))
		} else {
			lines = append(lines, fmt.Sprintf("%s: %s", label, formatWaybarPercent(w.UsedPercent)))
		}
	}

	if snap.BalanceUSD != nil {
		lines = append(lines, fmt.Sprintf("Balance: %s", formatExportCurrency(*snap.BalanceUSD, currency)))
	}
	if snap.UsedUSD != nil {
		lines = append(lines, fmt.Sprintf("Used: %s", formatExportCurrency(*snap.UsedUSD, currency)))
	}
	if snap.LimitUSD != nil {
		lines = append(lines, fmt.Sprintf("Limit: %s", formatExportCurrency(*snap.LimitUSD, currency)))
	}

	if !snap.Timestamp.IsZero() {
		age := now.Sub(snap.Timestamp)
		if age < 0 {
			age = 0
		}
		ageLine := fmt.Sprintf("Updated: %s ago", formatReadingAge(age))
		if stale {
			ageLine += " [stale]"
		}
		lines = append(lines, ageLine)
	} else if stale {
		lines = append(lines, "Updated: unknown [stale]")
	}

	if strings.TrimSpace(webURL) != "" {
		lines = append(lines, fmt.Sprintf("Dashboard: %s", strings.TrimSpace(webURL)))
	}

	return strings.Join(lines, "\n")
}
