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

type ledgerColdCacheReader interface {
	ColdCacheAttribution(ctx context.Context, opts ledger.ColdCacheOptions) (ledger.ColdCacheReport, error)
}

func runLedgerColdCache(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	var (
		cf       commonFlags
		days     = 7
		ttl      = 4*time.Minute + 30*time.Second
		top      = 10
		jsonFlag bool
	)
	f := flag.NewFlagSet("tokenbadger ledger cold-cache", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.IntVar(&days, "days", 7, "Lookback window in days (0 = all-time)")
	f.DurationVar(&ttl, "ttl", 4*time.Minute+30*time.Second, "Cache TTL threshold for root-cause classification")
	f.IntVar(&top, "top", 10, "Maximum top offending sessions and workspaces to show")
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
	if ttl <= 0 {
		return usageError("ttl must be positive")
	}
	if top <= 0 {
		return usageError("top must be positive")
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
		return runtimeError("cold-cache", err)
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
	opts := ledger.ColdCacheOptions{
		SinceMS: sinceMS,
		TTLMS:   ttl.Milliseconds(),
		Top:     top,
	}

	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		if errors.Is(err, ledger.ErrMissing) {
			empty := ledger.ColdCacheReport{
				SinceMS:       opts.SinceMS,
				UntilMS:       opts.UntilMS,
				TTLMS:         opts.TTLMS,
				MinWarmTokens: ledger.DefaultColdCacheMinWarmTokens,
				ByCause:       []ledger.ColdCacheCauseSummary{},
				TopSessions:   []ledger.ColdCacheSessionSummary{},
				TopWorkspaces: []ledger.ColdCacheWorkspaceSummary{},
			}
			return finish("cold-cache", emit(stdout, cf.format, empty, nil, func() error {
				return renderColdCacheTable(stdout, empty, days)
			}))
		}
		return runtimeError("cold-cache", err)
	}
	defer closeReader()

	cr, ok := r.(ledgerColdCacheReader)
	if !ok {
		return runtimeError("cold-cache", errors.New("ledger reader does not support cold-cache"))
	}
	report, err := cr.ColdCacheAttribution(ctx, opts)
	if err != nil {
		return runtimeError("cold-cache", err)
	}
	return finish("cold-cache", emit(stdout, cf.format, report, nil, func() error {
		return renderColdCacheTable(stdout, report, days)
	}))
}

func renderColdCacheTable(w io.Writer, rep ledger.ColdCacheReport, days int) error {
	windowLabel := "all-time"
	if days > 0 {
		windowLabel = fmt.Sprintf("last %d days", days)
	}
	if _, err := fmt.Fprintf(w, "Cold-cache root-cause attribution (%s):\n", windowLabel); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(
		w,
		"  events=%d  rebuild_cost=$%.4f  ttl=%s",
		rep.Events,
		rep.RebuildCostUSD,
		formatDurationMS(rep.TTLMS),
	); err != nil {
		return err
	}
	if rep.UnpricedEvents > 0 {
		if _, err := fmt.Fprintf(w, "  unpriced_events=%d", rep.UnpricedEvents); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if rep.Events == 0 {
		_, err := fmt.Fprintln(w, "  no cold-cache events detected in window")
		return err
	}

	if _, err := fmt.Fprintln(w, "  By cause:"); err != nil {
		return err
	}
	for _, c := range rep.ByCause {
		if _, err := fmt.Fprintf(
			w,
			"    - %-22s events=%-4d share=%5.1f%%  rebuild=$%.4f",
			c.Cause,
			c.Events,
			c.SharePct,
			c.RebuildCostUSD,
		); err != nil {
			return err
		}
		if c.UnpricedEvents > 0 {
			if _, err := fmt.Fprintf(w, " (unpriced=%d)", c.UnpricedEvents); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}

	if len(rep.TopSessions) > 0 {
		if _, err := fmt.Fprintln(w, "  Top sessions:"); err != nil {
			return err
		}
		for _, s := range rep.TopSessions {
			if _, err := fmt.Fprintf(
				w,
				"    - %s (%s, %s): events=%d  rebuild=$%.4f  top_cause=%s\n",
				s.SessionID,
				s.Harness,
				s.Workspace,
				s.Events,
				s.RebuildCostUSD,
				s.TopCause,
			); err != nil {
				return err
			}
		}
	}

	if len(rep.TopWorkspaces) > 0 {
		if _, err := fmt.Fprintln(w, "  Top workspaces:"); err != nil {
			return err
		}
		for _, ws := range rep.TopWorkspaces {
			if _, err := fmt.Fprintf(
				w,
				"    - %s: events=%d  rebuild=$%.4f  top_cause=%s\n",
				ws.Workspace,
				ws.Events,
				ws.RebuildCostUSD,
				ws.TopCause,
			); err != nil {
				return err
			}
		}
	}
	return nil
}
