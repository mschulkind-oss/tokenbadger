package activitycli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

type ledgerEfficiencyReader interface {
	SessionTimeBreakdown(ctx context.Context, opts ledger.SessionTimeBreakdownOptions) (ledger.SessionTimeBreakdownReport, error)
}

func runLedgerEfficiency(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	var (
		cf            commonFlags
		days          = 7
		agent         string
		provider      string
		sessionID     string
		idleThreshold = 15 * time.Minute
		jsonFlag      bool
	)
	f := flag.NewFlagSet("tokenbadger ledger efficiency", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.IntVar(&days, "days", 7, "Lookback window in days (0 = all-time)")
	f.StringVar(&agent, "agent", "", "Filter by agent/harness")
	f.StringVar(&provider, "provider", "", "Filter by provider")
	f.StringVar(&sessionID, "session", "", "Filter by session id")
	f.DurationVar(&idleThreshold, "idle-threshold", 15*time.Minute, "Inter-event gap threshold classified as idle")
	f.BoolVar(&jsonFlag, "json", false, "Emit JSON output")
	f.StringVar(&cf.format, "format", "table", "table or json")
	f.DurationVar(&cf.timeout, "timeout", 10*time.Second, "Command deadline; 0 means none")

	positional, err := parseInterspersed(f, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(err.Error())
	}
	if len(positional) != 0 {
		return usageError("unexpected arguments")
	}
	if days < 0 {
		return usageError("days must not be negative")
	}
	if idleThreshold <= 0 {
		return usageError("idle-threshold must be positive")
	}
	if jsonFlag {
		cf.format = "json"
	}
	if cf.format != "table" && cf.format != "json" {
		return usageError("format must be table or json")
	}
	if cf.timeout < 0 {
		return usageError("timeout must not be negative")
	}

	p, err := loadLedgerProfile(env, cf.profile)
	if err != nil {
		return runtimeError("efficiency", err)
	}
	if cf.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cf.timeout)
		defer cancel()
	}

	var sinceMS int64
	if days > 0 {
		sinceMS = env.now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	}
	opts := ledger.SessionTimeBreakdownOptions{
		SinceMS:         sinceMS,
		Agent:           agent,
		Provider:        provider,
		SessionID:       sessionID,
		IdleThresholdMS: idleThreshold.Milliseconds(),
	}

	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		if errors.Is(err, ledger.ErrMissing) {
			empty := ledger.SessionTimeBreakdownReport{
				SinceMS:           opts.SinceMS,
				UntilMS:           opts.UntilMS,
				IdleThresholdMS:   opts.IdleThresholdMS,
				RetryBackoffMaxMS: ledger.DefaultRetryBackoffMaxMS,
				TimingSource:      "facts_only",
				BySession:         []ledger.SessionBreakdown{},
			}
			return finish("efficiency", emit(stdout, cf.format, empty, nil, func() error {
				return renderEfficiencyTable(stdout, empty, days)
			}))
		}
		return runtimeError("efficiency", err)
	}
	defer closeReader()

	er, ok := r.(ledgerEfficiencyReader)
	if !ok {
		return runtimeError("efficiency", errors.New("ledger reader does not support efficiency"))
	}
	report, err := er.SessionTimeBreakdown(ctx, opts)
	if err != nil {
		return runtimeError("efficiency", err)
	}
	return finish("efficiency", emit(stdout, cf.format, report, nil, func() error {
		return renderEfficiencyTable(stdout, report, days)
	}))
}

func renderEfficiencyTable(w io.Writer, rep ledger.SessionTimeBreakdownReport, days int) error {
	windowLabel := "all-time"
	if days > 0 {
		windowLabel = fmt.Sprintf("last %d days", days)
	}
	if _, err := fmt.Fprintf(w, "Session wall-clock breakdown (%s):\n", windowLabel); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		w,
		"  timing_source=%s  wire_coverage=%s  resource_coverage=%t  sessions=%d  events=%d",
		rep.TimingSource,
		formatEffPct(rep.MeasuredWireCoveragePct()),
		rep.ResourceCoverage,
		rep.Sessions,
		rep.Events,
	); err != nil {
		return err
	}
	if rep.UndatedExcluded > 0 {
		if _, err := fmt.Fprintf(w, "  undated_excluded=%d", rep.UndatedExcluded); err != nil {
			return err
		}
	}
	if rep.MissingTTFTCount > 0 {
		if _, err := fmt.Fprintf(w, "  missing_ttft=%d", rep.MissingTTFTCount); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if rep.Sessions == 0 {
		_, err := fmt.Fprintln(w, "  no sessions observed in window (percentages: —)")
		return err
	}

	if _, err := fmt.Fprintf(
		w,
		"  active=%s (%d ms)  idle=%s (%d ms)\n",
		formatDurationMS(rep.ActiveMS), rep.ActiveMS,
		formatDurationMS(rep.IdleMS), rep.IdleMS,
	); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		w,
		"  ttft=%s (%s)  streaming=%s (%s)  retry=%s (%s)  local_exec=%s (%s)\n",
		formatDurationMS(rep.TTFTMS), formatEffPct(rep.TTFTPct),
		formatDurationMS(rep.StreamingMS), formatEffPct(rep.StreamingPct),
		formatDurationMS(rep.RetryMS), formatEffPct(rep.RetryPct),
		formatDurationMS(rep.LocalExecMS), formatEffPct(rep.LocalExecPct),
	); err != nil {
		return err
	}
	if rep.ResourceCoverage && rep.LocalComputeMS != nil && rep.LocalWaitMS != nil {
		if _, err := fmt.Fprintf(
			w,
			"  local_compute=%s (%s)  local_wait=%s (%s)\n",
			formatDurationMS(*rep.LocalComputeMS), formatEffPct(rep.LocalComputePct),
			formatDurationMS(*rep.LocalWaitMS), formatEffPct(rep.LocalWaitPct),
		); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(w, "  local_compute=—  local_wait=— (no resource_samples in window)"); err != nil {
			return err
		}
	}

	limit := len(rep.BySession)
	if limit > 20 {
		limit = 20
	}
	if limit > 0 {
		if _, err := fmt.Fprintln(w, "  Sessions:"); err != nil {
			return err
		}
		for _, s := range rep.BySession[:limit] {
			tag := ""
			if s.Synthetic {
				tag = " [wire-only]"
			}
			if _, err := fmt.Fprintf(
				w,
				"    - %s (%s%s): active=%s idle=%s ttft=%s stream=%s retry=%s local=%s\n",
				s.SessionID,
				s.Agent,
				tag,
				formatDurationMS(s.ActiveMS),
				formatDurationMS(s.IdleMS),
				formatEffPct(s.TTFTPct),
				formatEffPct(s.StreamingPct),
				formatEffPct(s.RetryPct),
				formatEffPct(s.LocalExecPct),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func formatEffPct(v *float64) string {
	if v == nil {
		return "—"
	}
	return fmt.Sprintf("%.1f%%", *v)
}

func formatDurationMS(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).String()
}
