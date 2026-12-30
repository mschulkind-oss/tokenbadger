package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

const pricingUsage = `tokenbadger pricing — unified cross-channel pricing index

Usage:
  tokenbadger pricing index [--json] [--profile <name|path>] [--since RFC3339] [--until RFC3339] [--role <role>] [--model <model>] [--harness <harness>] [--workspace <path>] [--shape-file <path>] [--anchor <model>] [--as-of RFC3339]
  tokenbadger pricing shape [--profile <name|path>] [--since RFC3339] [--until RFC3339] [--role <role>] [--model <model>] [--harness <harness>] [--workspace <path>]
  tokenbadger pricing export [--json]
  tokenbadger pricing work-import --file <path> [--format auto|json|csv] [--provider <name>] [--json]
  tokenbadger pricing experiment --account <id> --dry-run [--max-requests 36] [--max-windows 1] [--model <model>] [--endpoint <endpoint>] [--prompt-sizes 4000,16000,32000] [--output-sizes 64,512] [--json]  (dry-run only; live probe runner is not wired in this CLI build)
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

type pricingSliceFilters struct {
	Profile   string `json:"profile,omitempty"`
	Since     string `json:"since,omitempty"`
	Until     string `json:"until,omitempty"`
	Role      string `json:"role,omitempty"`
	Model     string `json:"model,omitempty"`
	Harness   string `json:"harness,omitempty"`
	Workspace string `json:"workspace,omitempty"`
}

type pricingIndexOutput struct {
	ShapeSource        string                         `json:"shape_source"`
	Filters            *pricingSliceFilters           `json:"filters,omitempty"`
	AsOf               time.Time                      `json:"as_of"`
	Shape              pricing.WorkloadShape          `json:"ppi_shape"`
	Anchor             pricing.PPIAnchor              `json:"ppi_anchor"`
	Comparisons        []pricing.NormalizedComparison `json:"comparisons"`
	SubscriptionQuotas []pricingSubscriptionRow       `json:"subscription_quotas,omitempty"`
}

type pricingExportOutput struct {
	Currency  string                   `json:"currency"`
	PerTokens int64                    `json:"per_tokens"`
	Count     int                      `json:"count"`
	Rates     []pricing.NormalizedRate `json:"rates"`
}

func runPricing(args []string, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(diag, pricingUsage)
		return 1
	}
	switch args[0] {
	case "index":
		return runPricingIndex(args[1:], out, diag)
	case "shape":
		return runPricingShape(args[1:], out, diag)
	case "export":
		return runPricingExport(args[1:], out, diag)
	case "work-import":
		return runPricingWorkImport(args[1:], out, diag)
	case "experiment":
		return runPricingExperiment(args[1:], out, diag)
	case "help", "--help", "-h":
		fmt.Fprint(out, pricingUsage)
		return 0
	default:
		fmt.Fprintf(diag, "unknown pricing subcommand %q. Run 'tokenbadger pricing help' for usage.\n", args[0])
		return 1
	}
}

type pricingLedgerFlags struct {
	profile   *string
	since     *string
	until     *string
	role      *string
	model     *string
	harness   *string
	workspace *string
}

func registerPricingLedgerFlags(fs *flag.FlagSet) pricingLedgerFlags {
	return pricingLedgerFlags{
		profile:   fs.String("profile", "", "profile name or path (defaults to active profile)"),
		since:     fs.String("since", "", "include ledger facts at or after RFC3339 or YYYY-MM-DD"),
		until:     fs.String("until", "", "include ledger facts strictly before RFC3339 or YYYY-MM-DD"),
		role:      fs.String("role", "", "filter ledger facts by role or agent_type"),
		model:     fs.String("model", "", "filter ledger facts by model"),
		harness:   fs.String("harness", "", "filter ledger facts by harness"),
		workspace: fs.String("workspace", "", "filter ledger facts by workspace"),
	}
}

func (f pricingLedgerFlags) toQuery() (ledger.WorkloadShapeQuery, *pricingSliceFilters, error) {
	q := ledger.WorkloadShapeQuery{
		Role:      strings.TrimSpace(*f.role),
		Model:     strings.TrimSpace(*f.model),
		Harness:   strings.TrimSpace(*f.harness),
		Workspace: strings.TrimSpace(*f.workspace),
	}
	if strings.TrimSpace(*f.since) != "" {
		t, err := parsePricingAsOf(*f.since)
		if err != nil {
			return q, nil, fmt.Errorf("invalid --since %q: %w", *f.since, err)
		}
		q.Since = &t
	}
	if strings.TrimSpace(*f.until) != "" {
		t, err := parsePricingAsOf(*f.until)
		if err != nil {
			return q, nil, fmt.Errorf("invalid --until %q: %w", *f.until, err)
		}
		q.Until = &t
	}
	filters := &pricingSliceFilters{
		Profile:   strings.TrimSpace(*f.profile),
		Since:     strings.TrimSpace(*f.since),
		Until:     strings.TrimSpace(*f.until),
		Role:      q.Role,
		Model:     q.Model,
		Harness:   q.Harness,
		Workspace: q.Workspace,
	}
	return q, filters, nil
}

func runPricingShape(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("pricing shape", flag.ContinueOnError)
	fs.SetOutput(diag)
	lf := registerPricingLedgerFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing shape: unexpected positional arguments")
		return 1
	}
	q, _, err := lf.toQuery()
	if err != nil {
		fmt.Fprintf(diag, "pricing shape: %v\n", err)
		return 1
	}
	shape, err := loadProfileWorkloadShape(context.Background(), *lf.profile, q)
	if err != nil {
		fmt.Fprintf(diag, "pricing shape: %v\n", err)
		return 1
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(shape); err != nil {
		fmt.Fprintf(diag, "pricing shape: %v\n", err)
		return 1
	}
	return 0
}

func runPricingIndex(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("pricing index", flag.ContinueOnError)
	fs.SetOutput(diag)
	jsonFlag := fs.Bool("json", false, "output JSON")
	lf := registerPricingLedgerFlags(fs)
	shapeFileFlag := fs.String("shape-file", "", "path to JSON WorkloadShape file (mutually exclusive with ledger filters)")
	anchorFlag := fs.String("anchor", "", "catalog model key for PPI anchor (default unit-1x-5x-0.05x-1.25x)")
	asOfFlag := fs.String("as-of", "", "RFC3339 timestamp for active rate lookup (default now)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing index: unexpected positional arguments")
		return 1
	}

	hasLedgerFlag := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "profile", "since", "until", "role", "model", "harness", "workspace":
			hasLedgerFlag = true
		}
	})
	if strings.TrimSpace(*shapeFileFlag) != "" && hasLedgerFlag {
		fmt.Fprintln(diag, "pricing index: --shape-file is mutually exclusive with ledger filter flags (--profile, --since, --until, --role, --model, --harness, --workspace)")
		return 2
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
		filters     *pricingSliceFilters
		err         error
	)
	if strings.TrimSpace(*shapeFileFlag) != "" {
		raw, readErr := os.ReadFile(*shapeFileFlag)
		if readErr != nil {
			fmt.Fprintf(diag, "pricing index: read --shape-file %q: %v\n", *shapeFileFlag, readErr)
			return 2
		}
		if err := json.Unmarshal(raw, &shape); err != nil {
			fmt.Fprintf(diag, "pricing index: invalid --shape-file JSON %q: %v\n", *shapeFileFlag, err)
			return 2
		}
		if err := shape.Validate(); err != nil {
			fmt.Fprintf(diag, "pricing index: invalid --shape-file %q: %v\n", *shapeFileFlag, err)
			return 2
		}
		shapeSource = "shape_file"
	} else {
		var q ledger.WorkloadShapeQuery
		q, filters, err = lf.toQuery()
		if err != nil {
			fmt.Fprintf(diag, "pricing index: %v\n", err)
			return 1
		}
		shape, err = loadProfileWorkloadShape(context.Background(), *lf.profile, q)
		if err != nil {
			fmt.Fprintf(diag, "pricing index: %v\n", err)
			return 1
		}
		shapeSource = "ledger"
	}

	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		fmt.Fprintf(diag, "pricing index: %v\n", err)
		return 1
	}
	anchor := pricing.UnitPPIAnchor()
	if strings.TrimSpace(*anchorFlag) != "" {
		anchor, err = cat.ResolveAnchor(strings.TrimSpace(*anchorFlag), &at)
		if err != nil {
			fmt.Fprintf(diag, "pricing index: %v\n", err)
			return 1
		}
	}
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
		Filters:            filters,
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

func runPricingExport(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("pricing export", flag.ContinueOnError)
	fs.SetOutput(diag)
	jsonFlag := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing export: unexpected positional arguments")
		return 1
	}
	cat, err := pricing.DefaultUnifiedCatalog()
	if err != nil {
		fmt.Fprintf(diag, "pricing export: %v\n", err)
		return 1
	}
	rates := cat.Rates()
	payload := pricingExportOutput{
		Currency:  "USD",
		PerTokens: 1_000_000,
		Count:     len(rates),
		Rates:     rates,
	}
	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintf(diag, "pricing export: %v\n", err)
			return 1
		}
		return 0
	}
	renderPricingExportTable(out, rates)
	return 0
}

func renderPricingExportTable(out io.Writer, rates []pricing.NormalizedRate) {
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSOURCE\tPROVIDER\tMODEL\tROUTE\tTIER\tREGIME\tINPUT\tOUTPUT\tCACHE_READ")
	for _, r := range rates {
		route := r.Route
		if route == "" {
			route = "-"
		}
		tier := r.Tier
		if tier == "" {
			tier = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%.4f\t%.4f\t%.4f\n",
			r.ID, r.Source, r.Provider, r.Model, route, tier, r.Regime,
			r.ListRates.InputPerM, r.ListRates.OutputPerM, r.ListRates.CacheReadPerM)
	}
	tw.Flush()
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

func loadProfileWorkloadShape(ctx context.Context, profileSpec string, q ledger.WorkloadShapeQuery) (pricing.WorkloadShape, error) {
	p, err := config.Load(profileSpec)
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

	counts, err := r.WorkloadShape(ctx, q)
	if err != nil {
		return pricing.WorkloadShape{}, fmt.Errorf("read profile %q ledger workload shape: %w", profileSpec, err)
	}

	shape := pricing.WorkloadShape{
		Input:      float64(counts.Input),
		Output:     float64(counts.Output),
		CacheRead:  float64(counts.CacheRead),
		CacheWrite: float64(counts.CacheWrite),
	}
	if counts.MatchedFacts == 0 || shape.TotalTokens() <= 0 {
		return pricing.WorkloadShape{}, fmt.Errorf("no ledger facts match the requested slice (profile=%q, role=%q, model=%q, harness=%q, workspace=%q)",
			profileSpec, q.Role, q.Model, q.Harness, q.Workspace)
	}
	return shape, nil
}

func renderPricingIndexTable(out io.Writer, payload pricingIndexOutput) {
	shapeLabel := payload.ShapeSource
	if payload.Filters != nil && payload.Filters.Profile != "" {
		shapeLabel = fmt.Sprintf("profile:%s", payload.Filters.Profile)
	}
	fmt.Fprintf(out, "Pricing Index (shape=%s, as_of=%s, anchor=%s@%.2f)\n",
		shapeLabel, payload.AsOf.Format(time.RFC3339), payload.Anchor.ModelKey, payload.Anchor.ReferenceIndex)
	fmt.Fprintf(out, "Workload Mix: input=%.0f output=%.0f cache_read=%.0f cache_write=%.0f total=%.0f\n\n",
		payload.Shape.Input, payload.Shape.Output, payload.Shape.CacheRead, payload.Shape.CacheWrite, payload.Shape.TotalTokens())

	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SOURCE\tPROVIDER\tMODEL\tROUTE\tTIER\tREGIME\tPPI\tVS ANCHOR\tEFF $/M\tLIST $/M\tDISC")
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
			c.PPI, c.VsAnchorRatio, c.EffectivePerMUSD, c.ListPerMUSD, disc)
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

func runPricingWorkImport(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("pricing work-import", flag.ContinueOnError)
	fs.SetOutput(diag)
	fileFlag := fs.String("file", "", "path to metadata-only Admin API JSON or CSV/manual aggregate file")
	formatFlag := fs.String("format", "auto", "input format: auto, json, or csv")
	providerFlag := fs.String("provider", "", "default provider name when omitted by payload")
	jsonFlag := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing work-import: unexpected positional arguments")
		return 1
	}
	if strings.TrimSpace(*fileFlag) == "" {
		fmt.Fprintln(diag, "pricing work-import: --file is required")
		return 1
	}
	format := strings.ToLower(strings.TrimSpace(*formatFlag))
	if format != "auto" && format != "json" && format != "csv" {
		fmt.Fprintf(diag, "pricing work-import: invalid --format %q (must be auto, json, or csv)\n", *formatFlag)
		return 1
	}

	raw, err := os.ReadFile(*fileFlag)
	if err != nil {
		fmt.Fprintf(diag, "pricing work-import: read %q: %v\n", *fileFlag, err)
		return 1
	}

	if format == "auto" {
		ext := strings.ToLower(filepath.Ext(*fileFlag))
		trimmed := bytes.TrimSpace(raw)
		if ext == ".csv" || (len(trimmed) > 0 && trimmed[0] != '{' && trimmed[0] != '[') {
			format = "csv"
		} else {
			format = "json"
		}
	}

	var recs []pricing.WorkAggregateRecord
	switch format {
	case "json":
		recs, err = pricing.ParseWorkMetadataJSON(raw, *providerFlag)
	case "csv":
		recs, err = pricing.ParseWorkMetadataCSV(bytes.NewReader(raw), *providerFlag)
	}
	if err != nil {
		fmt.Fprintf(diag, "pricing work-import: %v\n", err)
		return 1
	}

	summary, err := pricing.SummarizeWorkMetadata(recs, nil)
	if err != nil {
		fmt.Fprintf(diag, "pricing work-import: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(summary); err != nil {
			fmt.Fprintf(diag, "pricing work-import: %v\n", err)
			return 1
		}
		return 0
	}

	renderWorkImportTable(out, summary)
	return 0
}

func renderWorkImportTable(out io.Writer, s pricing.WorkSummary) {
	totalStr := "null"
	if s.TotalActualUSD != nil {
		totalStr = fmt.Sprintf("$%.4f", *s.TotalActualUSD)
	}
	fmt.Fprintf(out, "Work Metadata Import (records=%d, total_actual_usd=%s)\n", len(s.Records), totalStr)
	fmt.Fprintf(out, "Token Coverage: %s\n", formatCoverageDim(s.Coverage.TokenCoverage))
	fmt.Fprintf(out, "Attribution Coverage: %s\n", formatCoverageDim(s.Coverage.AttributionCoverage))
	if len(s.Findings) > 0 {
		fmt.Fprintln(out, "Findings:")
		for _, f := range s.Findings {
			fmt.Fprintf(out, "  - [%s] %s: %s\n", f.Code, f.Provider, f.Message)
		}
	}
}

func formatCoverageDim(c pricing.CoverageDimension) string {
	if c.Ratio == nil {
		return fmt.Sprintf("%d/%d (null)", c.Covered, c.Total)
	}
	grain := c.Grain
	if grain == "" {
		grain = "-"
	}
	return fmt.Sprintf("%d/%d (%.1f%%, grain=%s)", c.Covered, c.Total, *c.Ratio*100, grain)
}

func runPricingExperiment(args []string, out, diag io.Writer) int {
	return runPricingExperimentWithDeps(args, out, diag, nil, nil)
}

func runPricingExperimentWithDeps(
	args []string,
	out, diag io.Writer,
	reader quota.WindowStateReader,
	runner quota.ProbeRunner,
) int {
	fs := flag.NewFlagSet("pricing experiment", flag.ContinueOnError)
	fs.SetOutput(diag)
	accountFlag := fs.String("account", "", "isolated target account ID (required)")
	maxRequestsFlag := fs.Int("max-requests", quota.DefaultExperimentMaxRequests, "maximum matched probe requests (default 36)")
	maxWindowsFlag := fs.Int("max-windows", quota.HardCeilingExperimentMaxWindows, "maximum quota windows (hard ceiling 1)")
	modelFlag := fs.String("model", "", "constant model ID to hold across arms")
	endpointFlag := fs.String("endpoint", "", "pinned endpoint to hold across arms")
	promptSizesFlag := fs.String("prompt-sizes", "", "comma-separated prompt token sizes (default 4000,16000,32000)")
	outputSizesFlag := fs.String("output-sizes", "", "comma-separated output token sizes for Arm C (default 64,512)")
	contamFlag := fs.Float64("contamination-threshold", quota.DefaultContaminationThreshold, "outside-traffic drift threshold before abort")
	jumpFlag := fs.Float64("unexpected-jump-threshold", quota.DefaultUnexpectedJumpThreshold, "single-request delta threshold before abort")
	dryRunFlag := fs.Bool("dry-run", false, "validate spend bounds and print planned protocol without executing probes (required; live probe runner is not wired in this CLI build)")
	jsonFlag := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(diag, "pricing experiment: unexpected positional arguments")
		return 1
	}

	promptSizes, err := parseInt64CSV(*promptSizesFlag)
	if err != nil {
		fmt.Fprintf(diag, "pricing experiment: invalid --prompt-sizes: %v\n", err)
		return 1
	}
	outputSizes, err := parseInt64CSV(*outputSizesFlag)
	if err != nil {
		fmt.Fprintf(diag, "pricing experiment: invalid --output-sizes: %v\n", err)
		return 1
	}

	cfg := quota.ExperimentConfig{
		AccountID:               *accountFlag,
		Model:                   *modelFlag,
		Endpoint:                *endpointFlag,
		PromptSizes:             promptSizes,
		OutputSizes:             outputSizes,
		MaxRequests:             *maxRequestsFlag,
		MaxWindows:              *maxWindowsFlag,
		ContaminationThreshold:  *contamFlag,
		UnexpectedJumpThreshold: *jumpFlag,
		DryRun:                  *dryRunFlag,
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(diag, "pricing experiment: %v\n", err)
		return 1
	}
	if !cfg.DryRun && (reader == nil || runner == nil) {
		fmt.Fprintln(diag, "pricing experiment: live execution requires a configured window-state reader and probe runner (pass --dry-run to preview)")
		return 1
	}

	res, err := quota.RunCacheQuotaExperiment(context.Background(), cfg, reader, runner)
	if err != nil {
		fmt.Fprintf(diag, "pricing experiment: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(diag, "pricing experiment: %v\n", err)
			return 1
		}
	} else {
		renderPricingExperimentReport(out, res)
	}

	if res.Status == quota.ExperimentStatusAborted || res.Status == quota.ExperimentStatusFailed {
		return 1
	}
	return 0
}

func parseInt64CSV(raw string) ([]int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		v, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", p, err)
		}
		out = append(out, v)
	}
	return out, nil
}

func renderPricingExperimentReport(out io.Writer, res quota.ExperimentResult) {
	fmt.Fprintf(out, "Cache-Quota Experiment (account=%s, status=%s, requests=%d/%d, max_windows=%d)\n",
		res.AccountID, res.Status, res.RequestsExecuted, res.MaxRequests, res.MaxWindows)
	if res.AbortReason != "" {
		fmt.Fprintf(out, "Abort Reason: %s\n", res.AbortReason)
	}
	fmt.Fprintf(out, "Fit State: %s (branch=%s)\n", res.Fit.State, res.Fit.Branch)
	if res.Fit.UnmeasuredReason != "" {
		fmt.Fprintf(out, "Unmeasured Reason: %s\n", res.Fit.UnmeasuredReason)
	}
	if res.Fit.State == "measured" {
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "PARAMETER\tWEIGHT\tSTD_ERROR")
		printRow := func(name string, est *quota.WeightEstimate) {
			if est == nil {
				return
			}
			fmt.Fprintf(tw, "%s\t%.6g\t%.6g\n", name, est.Weight, est.StandardError)
		}
		printRow("a[input]", res.Fit.Input)
		printRow("a[output]", res.Fit.Output)
		printRow("a[cache_read]", res.Fit.CacheRead)
		printRow("a[cache_write]", res.Fit.CacheWrite)
		_ = tw.Flush()
		fmt.Fprintf(out, "Fit Quality: rmse=%.6g r2=%.4f df=%d\n", res.Fit.RMSE, res.Fit.R2, res.Fit.DegreesOfFreedom)
	}
}
