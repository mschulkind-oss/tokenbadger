package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/discovery"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

const pricingUsage = `tokenbadger pricing — unified cross-channel pricing index

Usage:
  tokenbadger pricing index [--json] [--profile <name|path>] [--shape workhorse|corpus] [--as-of RFC3339]
`

type pricingSubscriptionRow struct {
	ID                   string                   `json:"id"`
	Model                string                   `json:"model"`
	DisplayName          string                   `json:"display_name,omitempty"`
	SeatPriceUSDPerMonth float64                  `json:"seat_price_usd_per_month"`
	WeeklySeatUSD        float64                  `json:"weekly_seat_usd"`
	FiveHour             *pricing.QuotaBarMetrics `json:"five_hour,omitempty"`
	Weekly               *pricing.QuotaBarMetrics `json:"weekly,omitempty"`
}

type pricingIndexOutput struct {
	ShapeSource        string                         `json:"shape_source"`
	Profile            string                         `json:"profile,omitempty"`
	AsOf               time.Time                      `json:"as_of"`
	Shape              pricing.WorkloadShape          `json:"shape"`
	Anchor             pricing.MPIAnchor              `json:"anchor"`
	Comparisons        []pricing.NormalizedComparison `json:"comparisons"`
	SubscriptionQuotas []pricingSubscriptionRow       `json:"subscription_quotas,omitempty"`
}

func runPricing(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(diag, pricingUsage)
		return 1
	}
	switch args[0] {
	case "index":
		return runPricingIndex(args[1:], out, diag)
	case "help", "--help", "-h":
		fmt.Fprint(out, pricingUsage)
		return 0
	default:
		fmt.Fprintf(diag, "unknown pricing subcommand %q. Run 'tokenbadger pricing help' for usage.\n", args[0])
		return 1
	}
}

func runPricingIndex(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("pricing index", flag.ContinueOnError)
	fs.SetOutput(diag)
	jsonFlag := fs.Bool("json", false, "output JSON")
	profileFlag := fs.String("profile", "", "compare against a profile's observed ledger mix")
	shapeFlag := fs.String("shape", "", "baseline workload shape: workhorse or corpus (default workhorse)")
	asOfFlag := fs.String("as-of", "", "RFC3339 timestamp for active rate lookup (default now)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing index: unexpected positional arguments")
		return 1
	}
	shapeExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "shape" {
			shapeExplicit = true
		}
	})
	if *profileFlag != "" && shapeExplicit {
		fmt.Fprintln(diag, "pricing index: cannot combine --profile and --shape")
		return 1
	}
	if *shapeFlag != "" && *shapeFlag != "workhorse" && *shapeFlag != "corpus" {
		fmt.Fprintf(diag, "pricing index: invalid --shape %q (must be workhorse or corpus)\n", *shapeFlag)
		return 1
	}

	at := time.Now().UTC()
	if *asOfFlag != "" {
		parsed, err := parsePricingAsOf(*asOfFlag)
		if err != nil {
			fmt.Fprintf(diag, "pricing index: invalid --as-of %q: %v\n", *asOfFlag, err)
			return 1
		}
		at = parsed
	}

	var (
		shape       pricing.WorkloadShape
		shapeSource string
		err         error
	)
	if *profileFlag != "" {
		shape, err = loadProfileWorkloadShape(context.Background(), *profileFlag)
		if err != nil {
			fmt.Fprintf(diag, "pricing index: %v\n", err)
			return 1
		}
		shapeSource = "profile"
	} else if *shapeFlag == "corpus" {
		shape = pricing.DefaultCorpusShape()
		shapeSource = "corpus"
	} else {
		shape = pricing.DefaultWorkhorseShape()
		shapeSource = "workhorse"
	}

	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		fmt.Fprintf(diag, "pricing index: %v\n", err)
		return 1
	}
	anchor := pricing.DefaultMPIAnchor()
	cmps, err := cat.CompareAll(shape, anchor, &at)
	if err != nil {
		fmt.Fprintf(diag, "pricing index: %v\n", err)
		return 1
	}

	subRates := cat.Lookup(pricing.SourceClaudeSubscription, "", "", "", &at)
	subRows := make([]pricingSubscriptionRow, 0, len(subRates))
	for _, r := range subRates {
		if r.Subscription == nil {
			continue
		}
		subRows = append(subRows, pricingSubscriptionRow{
			ID:                   r.ID,
			Model:                r.Model,
			DisplayName:          r.DisplayName,
			SeatPriceUSDPerMonth: r.Subscription.SeatPriceUSDPerMonth,
			WeeklySeatUSD:        r.Subscription.WeeklySeatUSD,
			FiveHour:             r.Subscription.FiveHour,
			Weekly:               r.Subscription.Weekly,
		})
	}

	payload := pricingIndexOutput{
		ShapeSource:        shapeSource,
		Profile:            *profileFlag,
		AsOf:               at,
		Shape:              shape,
		Anchor:             anchor,
		Comparisons:        cmps,
		SubscriptionQuotas: subRows,
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintf(diag, "pricing index: %v\n", err)
			return 1
		}
		return 0
	}

	renderPricingIndexTable(out, payload)
	return 0
}

func parsePricingAsOf(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("expected RFC3339 or YYYY-MM-DD")
}

func loadProfileWorkloadShape(ctx context.Context, profileSpec string) (pricing.WorkloadShape, error) {
	p, err := discovery.Load(profileSpec)
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("load profile %q: %w", profileSpec, err)
	}
	cat, err := price.Load(nil)
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("load price catalog: %w", err)
	}
	r, err := ledger.OpenReadOnly(ctx, p.StateDir, cat)
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("open profile %q ledger: %w", profileSpec, err)
	}
	defer r.Close()

	// Cover all UTC minutes from epoch without overflowing int64 (minute * 60000).
	const maxMinute = int64(1) << 40
	rows, err := r.UsageRows(ctx, []int64{0, maxMinute})
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("read profile %q ledger usage: %w", profileSpec, err)
	}

	var shape pricing.WorkloadShape
	for _, cell := range rows.Cells {
		shape.Input += float64(cell.Input + cell.Subscription.Input)
		shape.Output += float64(cell.Output + cell.Subscription.Output)
		shape.CacheRead += float64(cell.CacheRead + cell.Subscription.CacheRead)
		shape.CacheWrite += float64(
			cell.CacheWrite5m + cell.CacheWrite1h + cell.CacheWriteUnsplit +
				cell.Subscription.CacheWrite5m + cell.Subscription.CacheWrite1h + cell.Subscription.CacheWriteUnsplit,
		)
	}
	if shape.TotalTokens() <= 0 {
		return pricing.WorkloadShape{}, fmt.Errorf("profile %q has no observed token mix in ledger", profileSpec)
	}
	return shape, nil
}

func renderPricingIndexTable(out io.Writer, payload pricingIndexOutput) {
	shapeLabel := payload.ShapeSource
	if payload.Profile != "" {
		shapeLabel = fmt.Sprintf("profile:%s", payload.Profile)
	}
	fmt.Fprintf(out, "Pricing Index (shape=%s, as_of=%s, anchor=%s@%.2f)\n",
		shapeLabel, payload.AsOf.Format(time.RFC3339), payload.Anchor.ModelKey, payload.Anchor.ReferenceIndex)
	fmt.Fprintf(out, "Workload Mix: input=%.0f output=%.0f cache_read=%.0f cache_write=%.0f total=%.0f\n\n",
		payload.Shape.Input, payload.Shape.Output, payload.Shape.CacheRead, payload.Shape.CacheWrite, payload.Shape.TotalTokens())

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tPROVIDER\tMODEL\tROUTE\tTIER\tREGIME\tMPI\tVS ANCHOR\tEFF $/M\tLIST $/M\tDISC")
	for _, c := range payload.Comparisons {
		route := c.Route
		if route == "" {
			route = "-"
		}
		tier := c.Tier
		if tier == "" {
			tier = "-"
		}
		disc := "-"
		if c.DiscountFactor != nil {
			disc = fmt.Sprintf("%.2fx", *c.DiscountFactor)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%.4f\t%.3fx\t$%.4f\t$%.4f\t%s\n",
			c.Source, c.Provider, c.Model, route, tier, c.Regime,
			c.MPI, c.VsAnchorRatio, c.EffectivePerMUSD, c.ListPerMUSD, disc)
	}
	_ = tw.Flush()

	if len(payload.SubscriptionQuotas) > 0 {
		fmt.Fprintln(out, "\nClaude Subscription List-Equivalent Quota:")
		stw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(stw, "MODEL\tSEAT $/MO\tWEEKLY $/WK\t5H $/1%\t5H $/100%\tWK $/1%\tWK $/100%\tSUB FACTOR")
		for _, s := range payload.SubscriptionQuotas {
			fmt.Fprintf(stw, "%s\t$%.2f\t$%.2f\t%s\t%s\t%s\t%s\t%s\n",
				s.Model,
				s.SeatPriceUSDPerMonth,
				s.WeeklySeatUSD,
				formatOptUSD(metricField(s.FiveHour, func(m *pricing.QuotaBarMetrics) *float64 { return m.ListUSDPer1PctBar })),
				formatOptUSD(metricField(s.FiveHour, func(m *pricing.QuotaBarMetrics) *float64 { return m.ListUSDPerFullBar })),
				formatOptUSD(metricField(s.Weekly, func(m *pricing.QuotaBarMetrics) *float64 { return m.ListUSDPer1PctBar })),
				formatOptUSD(metricField(s.Weekly, func(m *pricing.QuotaBarMetrics) *float64 { return m.ListUSDPerFullBar })),
				formatOptFactor(metricField(s.Weekly, func(m *pricing.QuotaBarMetrics) *float64 { return m.SubscriptionFactor })),
			)
		}
		_ = stw.Flush()
	}
}

func metricField(m *pricing.QuotaBarMetrics, fn func(*pricing.QuotaBarMetrics) *float64) *float64 {
	if m == nil {
		return nil
	}
	return fn(m)
}

func formatOptUSD(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("$%.4f", *v)
}

func formatOptFactor(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.4f", *v)
}
