package quota

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Legacy ai-usagebar report/text parsers retained solely for unit tests that
// verify historical read-side compatibility, percent presence, and sentinel
// handling.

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

	windows := parseQuotaWindows(em)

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

	if entryReportsNoReading(em, snap) {
		snap.RawText = probeWarningGlyph
		if errText, ok := em["error"].(string); ok && strings.TrimSpace(errText) != "" {
			snap.RawTooltip = errText
		}
	}

	return snap
}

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

func parseAIUsageBarOutput(data []byte, planID, vendor string, resolveWindow WindowResolver) (*QuotaSnapshot, error) {
	var obj map[string]any
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, err
	}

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

	text, _ := obj["text"].(string)
	tooltip, _ := obj["tooltip"].(string)

	lowerTooltip := strings.ToLower(tooltip)
	lowerText := strings.ToLower(text)
	lowerVendor := strings.ToLower(vendor)
	lowerPlan := strings.ToLower(planID)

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

	if !foundPct && snap.BalanceUSD == nil && snap.UsedUSD == nil && snap.LimitUSD == nil {
		snap.RawText = probeWarningGlyph
	}

	return snap, nil
}
