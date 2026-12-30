package activitycli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

type ledgerCacheRetentionReader interface {
	CacheRetention(ctx context.Context, opts ledger.CacheRetentionOptions) (ledger.CacheRetentionReport, error)
}

func runLedgerCacheRetention(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	var (
		cf         commonFlags
		dbPath     string
		days       = 14
		minCtx     = ledger.DefaultCacheRetentionMinCtxTokens
		minSamples = ledger.DefaultCacheRetentionMinSamples
		jsonFlag   bool
	)
	f := flag.NewFlagSet("tokenbadger ledger cache-retention", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.StringVar(&dbPath, "db", "", "Optional explicit path to ledger.sqlite (read-only)")
	f.IntVar(&days, "days", 14, "Lookback window in days (0 = all-time)")
	f.Int64Var(&minCtx, "min-ctx", ledger.DefaultCacheRetentionMinCtxTokens, "Minimum prior-turn context tokens")
	f.IntVar(&minSamples, "min-samples", ledger.DefaultCacheRetentionMinSamples, "Minimum continuations per (model, provider)")
	f.BoolVar(&jsonFlag, "json", false, "Emit JSON output")
	f.StringVar(&cf.format, "format", "table", "table or json")
	f.DurationVar(&cf.timeout, "timeout", 30*time.Second, "Command deadline; 0 means none")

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
	if minCtx <= 0 {
		return usageError("min-ctx must be positive")
	}
	if minSamples <= 0 {
		return usageError("min-samples must be positive")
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

	if cf.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cf.timeout)
		defer cancel()
	}

	var sinceMS int64
	if days > 0 {
		sinceMS = env.now().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	}
	opts := ledger.CacheRetentionOptions{
		SinceMS:      sinceMS,
		MinCtxTokens: minCtx,
		MinSamples:   minSamples,
	}

	p, err := loadLedgerProfile(env, cf.profile)
	if err != nil {
		return runtimeError("cache-retention", err)
	}
	if trimmedDB := strings.TrimSpace(dbPath); trimmedDB != "" {
		cleaned := filepath.Clean(trimmedDB)
		if filepath.Base(cleaned) != "ledger.sqlite" {
			return usageError(fmt.Sprintf("cache-retention: --db must point to a ledger.sqlite file (got %q)", dbPath))
		}
		p.StateDir = filepath.Dir(cleaned)
	}
	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		if errors.Is(err, ledger.ErrMissing) {
			empty := emptyCacheRetentionReport(opts)
			return finish("cache-retention", emit(stdout, cf.format, empty, nil, func() error {
				return renderCacheRetentionTable(stdout, empty, days)
			}))
		}
		return runtimeError("cache-retention", err)
	}
	defer func() { _ = closeReader() }()

	cr, ok := r.(ledgerCacheRetentionReader)
	if !ok {
		return runtimeError("cache-retention", errors.New("ledger reader does not support cache-retention"))
	}

	report, err := cr.CacheRetention(ctx, opts)
	if err != nil {
		return runtimeError("cache-retention", err)
	}
	return finish("cache-retention", emit(stdout, cf.format, report, nil, func() error {
		return renderCacheRetentionTable(stdout, report, days)
	}))
}

func emptyCacheRetentionReport(opts ledger.CacheRetentionOptions) ledger.CacheRetentionReport {
	return ledger.CacheRetentionReport{
		SinceMS:      opts.SinceMS,
		UntilMS:      opts.UntilMS,
		MinCtxTokens: opts.MinCtxTokens,
		MinSamples:   opts.MinSamples,
		Models:       []ledger.CacheRetentionModel{},
	}
}

func renderCacheRetentionTable(w io.Writer, rep ledger.CacheRetentionReport, days int) error {
	windowLabel := "all-time"
	if days > 0 {
		windowLabel = fmt.Sprintf("last %dd", days)
	}
	if _, err := fmt.Fprintf(
		w,
		"=== CACHE RETENTION (%s, min_ctx >= %d, genuine assistant continuations) ===\n",
		windowLabel,
		rep.MinCtxTokens,
	); err != nil {
		return err
	}
	if len(rep.Models) == 0 {
		_, err := fmt.Fprintln(w, "  no qualifying continuations in window")
		return err
	}
	for _, m := range rep.Models {
		if _, err := fmt.Fprintf(w, "\n[%s]\n", m.Model); err != nil {
			return err
		}
		for _, p := range m.Providers {
			if _, err := fmt.Fprintf(
				w,
				"  %-16s (total n=%6d, evicted=%5d [%4.1f%%], lost=%6.1fM tok):\n",
				p.Provider,
				p.TotalN,
				p.TotalEvicted,
				p.EvictionPct,
				p.EvictedMTok,
			); err != nil {
				return err
			}
			for _, b := range p.Buckets {
				if _, err := fmt.Fprintf(
					w,
					"    %-7s: evict=%5.1f%% [95%% CI %4.1f–%4.1f%%] (evict=%4d/n=%6d, zero=%4d, lost=%5.1fM)\n",
					b.Bucket,
					b.EvictionPct,
					b.EvictionCI95Pct[0],
					b.EvictionCI95Pct[1],
					b.Evicted,
					b.N,
					b.Zero,
					b.EvictedMTok,
				); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
