package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

const (
	quotaExportSchemaVersion = 1
	defaultQuotaExportWebURL = "http://127.0.0.1:8099/#quota"
	defaultQuotaExportMaxAge = 10 * time.Minute
	liveExportTimeout        = 15 * time.Second
)

// QuotaExportEnvelope is the top-level JSON v1 contract emitted by
// `tokenbadger quota export --json` (see docs/reference/native-quota-source.md).
type QuotaExportEnvelope struct {
	SchemaVersion int               `json:"schema_version"`
	GeneratedAt   string            `json:"generated_at"`
	WebURL        string            `json:"web_url"`
	Plans         []QuotaExportPlan `json:"plans"`
}

// QuotaExportPlan is a single plan entry in QuotaExportEnvelope.
type QuotaExportPlan struct {
	ID          string               `json:"id"`
	Vendor      string               `json:"vendor"`
	DisplayName string               `json:"display_name"`
	Plan        string               `json:"plan"`
	Enabled     bool                 `json:"enabled"`
	Status      string               `json:"status"`
	Error       string               `json:"error,omitempty"`
	Stale       bool                 `json:"stale"`
	FetchedAt   string               `json:"fetched_at,omitempty"`
	Binding     *QuotaExportBinding  `json:"binding,omitempty"`
	Metrics     []QuotaExportMetric  `json:"metrics"`
	Balances    []QuotaExportBalance `json:"balances"`
}

// QuotaExportBinding summarizes the binding (highest-utilization) window
// selected by quota.SelectBindingWindow.
type QuotaExportBinding struct {
	Label      string  `json:"label"`
	Group      string  `json:"group,omitempty"`
	Percent    float64 `json:"percent"`
	ResetAt    string  `json:"reset_at,omitempty"`
	WindowSecs int     `json:"window_secs"`
}

// QuotaExportMetric represents a single quota window measurement.
type QuotaExportMetric struct {
	Label   string   `json:"label"`
	Group   string   `json:"group,omitempty"`
	Percent *float64 `json:"percent,omitempty"`
	// State is empty for a normal reading and "disabled" for a limit the
	// plan has that does not currently apply (no percent, Value "disabled").
	State      string `json:"state,omitempty"`
	Value      string `json:"value"`
	ResetAt    string `json:"reset_at,omitempty"`
	WindowSecs int    `json:"window_secs"`
}

// QuotaExportBalance represents a structured monetary balance for balance
// providers (e.g. OpenRouter, DeepSeek) without prose scraping.
type QuotaExportBalance struct {
	Label     string  `json:"label"`
	Amount    float64 `json:"amount"`
	Currency  string  `json:"currency"`
	Formatted string  `json:"formatted"`
}

func runQuotaExport(args []string, out, diag io.Writer, reg *quota.Registry, prober quota.Prober) int {
	return runQuotaExportWithNow(args, out, diag, reg, prober, time.Now)
}

func runQuotaExportWithNow(args []string, out, diag io.Writer, reg *quota.Registry, prober quota.Prober, nowFn func() time.Time) int {
	fs := flag.NewFlagSet("quota export", flag.ContinueOnError)
	fs.SetOutput(diag)
	jsonFlag := fs.Bool("json", true, "output JSON v1 format")
	liveFlag := fs.Bool("live", false, "probe live quota sources instead of reading watcher quota_state.json")
	maxAgeFlag := fs.Duration("max-age", defaultQuotaExportMaxAge, "maximum age before a cached reading is marked stale")
	webURLFlag := fs.String("web-url", defaultQuotaExportWebURL, "web dashboard URL for quota view")
	includeDisabledFlag := fs.Bool("include-disabled", false, "include disabled plans in export")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if reg == nil {
		fmt.Fprintln(diag, "error: quota registry is nil")
		return 1
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	var targetPlans []*quota.Plan
	if *includeDisabledFlag {
		targetPlans = reg.List()
	} else {
		targetPlans = reg.EnabledPlans()
	}

	var cachedSnaps map[string]*quota.QuotaSnapshot
	stateMissing := false
	if !*liveFlag {
		state, err := quota.LoadTrackerState(reg.DurableDir())
		if err != nil {
			if os.IsNotExist(err) {
				stateMissing = true
			} else {
				fmt.Fprintf(diag, "error reading quota_state.json: %v\n", err)
				return 1
			}
		} else if state != nil {
			cachedSnaps = quota.CanonicalSnapshotMap(state.LastSnapshots)
		}
	}

	plans := make([]QuotaExportPlan, 0, len(targetPlans))
	if *liveFlag {
		if prober == nil {
			prober = quota.NewDefaultProberForRegistry(reg)
		}
		plans = probePlansForExport(targetPlans, prober, now)
	} else {
		for _, p := range targetPlans {
			id := canonicalExportPlanID(p)
			var snap *quota.QuotaSnapshot
			if cachedSnaps != nil {
				snap = cachedSnaps[id]
			}
			plans = append(plans, buildExportPlanFromState(p, id, snap, stateMissing, *maxAgeFlag, now))
		}
	}

	sort.Slice(plans, func(i, j int) bool {
		return plans[i].ID < plans[j].ID
	})

	env := QuotaExportEnvelope{
		SchemaVersion: quotaExportSchemaVersion,
		GeneratedAt:   now.Format(time.RFC3339),
		WebURL:        *webURLFlag,
		Plans:         plans,
	}

	if !*jsonFlag {
		for _, pl := range env.Plans {
			bindingStr := "-"
			if pl.Binding != nil {
				bindingStr = fmt.Sprintf("%s %.1f%%", pl.Binding.Label, pl.Binding.Percent)
			} else if len(pl.Balances) > 0 {
				bindingStr = pl.Balances[0].Formatted
			}
			fmt.Fprintf(out, "%-18s | %-11s | stale=%-5v | %s\n", pl.ID, pl.Status, pl.Stale, bindingStr)
		}
		return 0
	}

	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		fmt.Fprintf(diag, "error encoding quota export JSON: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, string(b))
	return 0
}

func canonicalExportPlanID(p *quota.Plan) string {
	if p == nil {
		return ""
	}
	if norm := quota.NormalizePlanID(p.ID); norm != "" {
		return norm
	}
	return p.ID
}

func probePlansForExport(targetPlans []*quota.Plan, prober quota.Prober, now time.Time) []QuotaExportPlan {
	plans := make([]QuotaExportPlan, len(targetPlans))
	if prober == nil {
		for i, p := range targetPlans {
			plans[i] = newUnavailableExportPlan(p, canonicalExportPlanID(p), "no prober configured")
		}
		return plans
	}

	ctx, cancel := context.WithTimeout(context.Background(), liveExportTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for i, p := range targetPlans {
		wg.Add(1)
		go func(idx int, plan *quota.Plan) {
			defer wg.Done()
			id := canonicalExportPlanID(plan)
			snap, err := prober.Probe(ctx, plan)
			if err != nil {
				status := "error"
				if errors.Is(err, quota.ErrUnavailable) || errors.Is(err, quota.ErrToolNotFound) {
					status = "unavailable"
				}
				entry := newUnavailableExportPlan(plan, id, err.Error())
				entry.Status = status
				plans[idx] = entry
				return
			}
			if snap == nil {
				plans[idx] = newUnavailableExportPlan(plan, id, "empty probe snapshot")
				return
			}
			if quota.IsProbeFailureSnapshot(snap) {
				msg := strings.TrimSpace(snap.RawText)
				if msg == "" {
					msg = "probe failure"
				}
				entry := newUnavailableExportPlan(plan, id, msg)
				entry.Status = "error"
				plans[idx] = entry
				return
			}
			if !quota.IsQuotaReading(snap) {
				plans[idx] = newUnavailableExportPlan(plan, id, "no quota reading")
				return
			}
			fetchedAt := snap.Timestamp
			if fetchedAt.IsZero() {
				fetchedAt = now
			}
			plans[idx] = buildOKExportPlan(plan, id, snap, false, fetchedAt)
		}(i, p)
	}
	wg.Wait()
	return plans
}

func buildExportPlanFromState(p *quota.Plan, id string, snap *quota.QuotaSnapshot, stateMissing bool, maxAge time.Duration, now time.Time) QuotaExportPlan {
	if snap == nil {
		reason := "no cached reading"
		if stateMissing {
			reason = "quota_state.json not found"
		} else if p != nil && !p.Enabled {
			reason = "plan disabled"
		}
		return newUnavailableExportPlan(p, id, reason)
	}
	if quota.IsProbeFailureSnapshot(snap) {
		msg := strings.TrimSpace(snap.RawText)
		if msg == "" {
			msg = "probe failure"
		}
		entry := newUnavailableExportPlan(p, id, msg)
		entry.Status = "error"
		if !snap.Timestamp.IsZero() {
			entry.FetchedAt = snap.Timestamp.UTC().Format(time.RFC3339)
		}
		return entry
	}
	if !quota.IsQuotaReading(snap) {
		return newUnavailableExportPlan(p, id, "no quota reading")
	}
	windows, anyExpired := normalizeExpiredWindows(exportWindowsForSnapshot(snap), snap.Timestamp, now)
	stale := anyExpired || snap.Timestamp.IsZero() || (maxAge > 0 && now.Sub(snap.Timestamp) > maxAge)
	return buildOKExportPlanWithWindows(p, id, snap, windows, stale, snap.Timestamp)
}

// normalizeExpiredWindows zeroes any cached window that was sampled before its
// ResetsAt and is now past ResetsAt, so stale pre-reset utilization (e.g. 100%)
// is never displayed as current after the quota window has reset. It returns
// the normalized slice and true if at least one window expired.
func normalizeExpiredWindows(windows []quota.QuotaWindow, fetchedAt, now time.Time) ([]quota.QuotaWindow, bool) {
	if len(windows) == 0 {
		return nil, false
	}
	out := make([]quota.QuotaWindow, len(windows))
	anyExpired := false
	for i, w := range windows {
		if w.ResetsAt != nil && !w.ResetsAt.IsZero() && now.After(*w.ResetsAt) && (fetchedAt.IsZero() || !fetchedAt.After(*w.ResetsAt)) {
			w.UsedPercent = 0
			w.ResetsAt = nil
			w.ResetsIn = ""
			anyExpired = true
		}
		out[i] = w
	}
	return out, anyExpired
}

func newUnavailableExportPlan(p *quota.Plan, id, reason string) QuotaExportPlan {
	return QuotaExportPlan{
		ID:          id,
		Vendor:      p.Vendor,
		DisplayName: p.Name,
		Plan:        p.PlanType,
		Enabled:     p.Enabled,
		Status:      "unavailable",
		Error:       reason,
		Stale:       true,
		Metrics:     []QuotaExportMetric{},
		Balances:    []QuotaExportBalance{},
	}
}

func buildOKExportPlan(p *quota.Plan, id string, snap *quota.QuotaSnapshot, stale bool, fetchedAt time.Time) QuotaExportPlan {
	return buildOKExportPlanWithWindows(p, id, snap, exportWindowsForSnapshot(snap), stale, fetchedAt)
}

func buildOKExportPlanWithWindows(p *quota.Plan, id string, snap *quota.QuotaSnapshot, windows []quota.QuotaWindow, stale bool, fetchedAt time.Time) QuotaExportPlan {
	planTier := p.PlanType
	if snap.PlanType != "" {
		planTier = snap.PlanType
	}
	fetchedStr := ""
	if !fetchedAt.IsZero() {
		fetchedStr = fetchedAt.UTC().Format(time.RFC3339)
	}

	var binding *QuotaExportBinding
	if bw, ok := quota.SelectBindingWindow(windows); ok && bw != nil {
		b := &QuotaExportBinding{
			Label:      formatExportWindowLabel(*bw),
			Group:      bw.Group,
			Percent:    bw.UsedPercent,
			WindowSecs: bw.WindowMinutes * 60,
		}
		if bw.ResetsAt != nil {
			b.ResetAt = bw.ResetsAt.UTC().Format(time.RFC3339)
		}
		binding = b
	}

	metrics := make([]QuotaExportMetric, 0, len(windows))
	for _, w := range windows {
		if w.Disabled {
			metrics = append(metrics, QuotaExportMetric{
				Label:      formatExportWindowLabel(w),
				Group:      w.Group,
				State:      "disabled",
				Value:      "disabled",
				WindowSecs: w.WindowMinutes * 60,
			})
			continue
		}
		if w.NoPercent {
			continue
		}
		pct := w.UsedPercent
		m := QuotaExportMetric{
			Label:      formatExportWindowLabel(w),
			Group:      w.Group,
			Percent:    &pct,
			Value:      fmt.Sprintf("%.1f%%", pct),
			WindowSecs: w.WindowMinutes * 60,
		}
		if w.ResetsAt != nil {
			m.ResetAt = w.ResetsAt.UTC().Format(time.RFC3339)
		}
		metrics = append(metrics, m)
	}

	balances := buildExportBalances(snap)

	return QuotaExportPlan{
		ID:          id,
		Vendor:      p.Vendor,
		DisplayName: p.Name,
		Plan:        planTier,
		Enabled:     p.Enabled,
		Status:      "ok",
		Stale:       stale,
		FetchedAt:   fetchedStr,
		Binding:     binding,
		Metrics:     metrics,
		Balances:    balances,
	}
}

func exportWindowsForSnapshot(snap *quota.QuotaSnapshot) []quota.QuotaWindow {
	if snap == nil {
		return nil
	}
	if len(snap.Windows) > 0 {
		return snap.Windows
	}
	if snap.BalanceUSD == nil && snap.UsedUSD == nil && snap.LimitUSD == nil &&
		(snap.WindowMinutes > 0 || snap.HeadlineWindowLabel != "" || snap.ResetsAt != nil) {
		return []quota.QuotaWindow{
			{
				Label:         snap.HeadlineWindowLabel,
				UsedPercent:   snap.UsedPercent,
				WindowMinutes: snap.WindowMinutes,
				ResetsAt:      snap.ResetsAt,
				ResetsIn:      snap.ResetsIn,
			},
		}
	}
	return nil
}

func formatExportWindowLabel(w quota.QuotaWindow) string {
	label := strings.TrimSpace(w.Label)
	winMin := w.WindowMinutes
	if label == "" {
		switch winMin {
		case 300:
			return "Session (5h)"
		case 10080:
			return "Weekly (7d)"
		case 1440:
			return "Daily (24h)"
		default:
			if winMin > 0 {
				return fmt.Sprintf("Window (%s)", formatWindowDurationQualifier(winMin))
			}
			return "Quota"
		}
	}
	if winMin > 0 && !strings.Contains(label, "(") {
		return fmt.Sprintf("%s (%s)", label, formatWindowDurationQualifier(winMin))
	}
	return label
}

func formatWindowDurationQualifier(winMin int) string {
	if winMin%1440 == 0 {
		return fmt.Sprintf("%dd", winMin/1440)
	}
	if winMin%60 == 0 {
		return fmt.Sprintf("%dh", winMin/60)
	}
	return fmt.Sprintf("%dm", winMin)
}

func buildExportBalances(snap *quota.QuotaSnapshot) []QuotaExportBalance {
	balances := []QuotaExportBalance{}
	if snap == nil {
		return balances
	}
	currency := strings.TrimSpace(snap.Currency)
	if currency == "" {
		currency = "USD"
	}
	if snap.BalanceUSD != nil {
		balances = append(balances, QuotaExportBalance{
			Label:     "Balance",
			Amount:    *snap.BalanceUSD,
			Currency:  currency,
			Formatted: formatExportCurrency(*snap.BalanceUSD, currency),
		})
	}
	if snap.UsedUSD != nil {
		balances = append(balances, QuotaExportBalance{
			Label:     "Used",
			Amount:    *snap.UsedUSD,
			Currency:  currency,
			Formatted: formatExportCurrency(*snap.UsedUSD, currency),
		})
	}
	if snap.LimitUSD != nil {
		balances = append(balances, QuotaExportBalance{
			Label:     "Limit",
			Amount:    *snap.LimitUSD,
			Currency:  currency,
			Formatted: formatExportCurrency(*snap.LimitUSD, currency),
		})
	}
	return balances
}

func formatExportCurrency(amount float64, currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "", "USD":
		return fmt.Sprintf("$%.2f", amount)
	case "EUR":
		return fmt.Sprintf("€%.2f", amount)
	case "GBP":
		return fmt.Sprintf("£%.2f", amount)
	case "CNY":
		return fmt.Sprintf("¥%.2f", amount)
	default:
		return fmt.Sprintf("%.2f %s", amount, strings.ToUpper(strings.TrimSpace(currency)))
	}
}
