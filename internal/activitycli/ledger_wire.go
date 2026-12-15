package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
)

const wireUsageFileName = "wire-usage.jsonl"

type ledgerWireStore interface {
	IngestWireJSONL(ctx context.Context, path string) (ledger.IngestResult, error)
	ReconcileWireEvents(ctx context.Context) (ledger.ReconcileWireResult, error)
}

type ledgerWireResetter interface {
	ResetWireIngest(ctx context.Context) error
}

type ledgerWireReader interface {
	WireCoverageSummary(ctx context.Context, sinceMS, untilMS int64) (ledger.WireCoverageSummary, error)
}

type wireIngestReport struct {
	File             string `json:"file"`
	Missing          bool   `json:"missing"`
	Ingested         int    `json:"ingested"`
	Duplicates       int    `json:"duplicates"`
	SkippedMalformed int    `json:"skipped_malformed"`
	SkippedForbidden int    `json:"skipped_forbidden"`
	SkippedOversize  int    `json:"skipped_oversize"`
	MatchedRequestID int    `json:"matched_request_id"`
	MatchedHeuristic int    `json:"matched_heuristic"`
	UnloggedTotal    int    `json:"unlogged_total"`
}

func runLedgerWire(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError("wire requires ingest or status")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ingest":
		return runLedgerWireIngest(ctx, env, rest, stdout, stderr)
	case "status":
		return runLedgerWireStatus(ctx, env, rest, stdout, stderr)
	default:
		return usageError("unknown ledger wire subcommand")
	}
}

func runLedgerWireIngest(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	var (
		cf        commonFlags
		filePath  string
		jsonFlag  bool
		resetFlag bool
	)
	f := flag.NewFlagSet("tokenbadger ledger wire ingest", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.StringVar(&filePath, "file", "", "Wire usage JSONL path (default: <state_dir>/wire-usage.jsonl)")
	f.BoolVar(&jsonFlag, "json", false, "Emit JSON output")
	f.BoolVar(&resetFlag, "reset", false, "Clear existing wire_events and cursors before re-ingesting from byte 0")
	f.StringVar(&cf.format, "format", "table", "table or json")
	f.DurationVar(&cf.timeout, "timeout", 0, "Command deadline; 0 means none")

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
		return runtimeError("wire ingest", err)
	}
	if cf.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cf.timeout)
		defer cancel()
	}

	explicitFile := strings.TrimSpace(filePath) != ""
	targetFile := strings.TrimSpace(filePath)
	if !explicitFile {
		targetFile = filepath.Join(p.StateDir, wireUsageFileName)
	}

	release, err := env.hold(p.StateDir)
	if err != nil {
		if errors.Is(err, config.ErrWriterBusy) {
			return exitError{exitBusy, ledgerBusyMessage}
		}
		return runtimeError("wire ingest", err)
	}
	defer release()

	store, err := env.openStore(ctx, p)
	if err != nil {
		return runtimeError("wire ingest", err)
	}
	defer store.Close()

	ws, ok := store.(ledgerWireStore)
	if !ok {
		return runtimeError("wire ingest", errors.New("ledger store does not support wire ingest"))
	}

	if resetFlag {
		rst, ok := store.(ledgerWireResetter)
		if !ok {
			return runtimeError("wire ingest", errors.New("ledger store does not support wire reset"))
		}
		if err := checkWireResetSource(filepath.Clean(targetFile)); err != nil {
			if !os.IsNotExist(err) {
				return runtimeError("wire ingest", err)
			}
			if explicitFile {
				return runtimeError("wire ingest", fmt.Errorf("file not found: %s", targetFile))
			}
			return finishWireIngest(stdout, cf.format, wireIngestReport{File: targetFile, Missing: true})
		}
		if err := rst.ResetWireIngest(ctx); err != nil {
			return runtimeError("wire ingest reset", err)
		}
	}

	ingestRes, err := ws.IngestWireJSONL(ctx, targetFile)
	if err != nil {
		return runtimeError("wire ingest", err)
	}
	if explicitFile && ingestRes.Missing {
		return runtimeError("wire ingest", fmt.Errorf("file not found: %s", targetFile))
	}

	var recRes ledger.ReconcileWireResult
	if !ingestRes.Missing {
		recRes, err = ws.ReconcileWireEvents(ctx)
		if err != nil {
			return runtimeError("wire ingest", err)
		}
	}

	rep := wireIngestReport{
		File:             ingestRes.File,
		Missing:          ingestRes.Missing,
		Ingested:         ingestRes.Ingested,
		Duplicates:       ingestRes.Duplicates,
		SkippedMalformed: ingestRes.SkippedMalformed,
		SkippedForbidden: ingestRes.SkippedForbidden,
		SkippedOversize:  ingestRes.SkippedOversize,
		MatchedRequestID: recRes.MatchedRequestID,
		MatchedHeuristic: recRes.MatchedHeuristic,
		UnloggedTotal:    recRes.UnloggedTotal,
	}
	return finishWireIngest(stdout, cf.format, rep)
}

func checkWireResetSource(path string) error {
	// Match IngestWireJSONL's no-follow open, but don't block on a FIFO before Stat.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("wire file %s is not a regular file", path)
	}
	return nil
}

func finishWireIngest(stdout io.Writer, format string, rep wireIngestReport) error {
	if format == "json" {
		if err := json.NewEncoder(stdout).Encode(rep); err != nil {
			return runtimeError("wire ingest", err)
		}
		return nil
	}
	if err := renderWireIngest(stdout, rep); err != nil {
		return runtimeError("wire ingest", err)
	}
	return nil
}

func runLedgerWireStatus(ctx context.Context, env ledgerEnv, args []string, stdout, stderr io.Writer) error {
	var (
		cf       commonFlags
		days     = 7
		jsonFlag bool
	)
	f := flag.NewFlagSet("tokenbadger ledger wire status", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&cf.profile, "profile", "", "Durable profile name or path")
	f.IntVar(&days, "days", 7, "Lookback window in days (0 = all-time)")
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
		return runtimeError("wire status", err)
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
	untilMS := int64(0)

	r, closeReader, err := env.openReader(ctx, p)
	if err != nil {
		if errors.Is(err, ledger.ErrMissing) {
			empty := ledger.WireCoverageSummary{
				SinceMS:           sinceMS,
				UntilMS:           untilMS,
				ByAgent:           []ledger.WireBreakdown{},
				ByProvider:        []ledger.WireBreakdown{},
				ByModel:           []ledger.WireBreakdown{},
				MissedByHarness:   []ledger.TranscriptWireBreakdown{},
				MissedByProvider:  []ledger.TranscriptWireBreakdown{},
				MissedByModel:     []ledger.TranscriptWireBreakdown{},
				TokenDriftSamples: []ledger.WireTokenDriftSample{},
			}
			return finish("wire status", emit(stdout, cf.format, empty, nil, func() error { return renderWireStatus(stdout, empty, days) }))
		}
		return runtimeError("wire status", err)
	}
	defer closeReader()

	wr, ok := r.(ledgerWireReader)
	if !ok {
		return runtimeError("wire status", errors.New("ledger reader does not support wire status"))
	}
	summary, err := wr.WireCoverageSummary(ctx, sinceMS, untilMS)
	if err != nil {
		return runtimeError("wire status", err)
	}
	return finish("wire status", emit(stdout, cf.format, summary, nil, func() error { return renderWireStatus(stdout, summary, days) }))
}

func loadLedgerProfile(env ledgerEnv, profile string) (config.Profile, error) {
	profilePath := profile
	if profilePath == "" {
		d, err := config.DefaultPath()
		if err != nil {
			return config.Profile{}, err
		}
		profilePath = d
	}
	return env.loadProfile(profilePath)
}

func renderWireIngest(w io.Writer, rep wireIngestReport) error {
	if rep.Missing {
		_, err := fmt.Fprintf(w, "wire-usage.jsonl not found (%s); nothing to ingest\n", rep.File)
		return err
	}
	_, err := fmt.Fprintf(
		w,
		"file %s  ingested %d  duplicates %d  skipped(malformed=%d, forbidden=%d, oversize=%d)  matched(request_id=%d, heuristic=%d)  unlogged %d\n",
		rep.File,
		rep.Ingested,
		rep.Duplicates,
		rep.SkippedMalformed,
		rep.SkippedForbidden,
		rep.SkippedOversize,
		rep.MatchedRequestID,
		rep.MatchedHeuristic,
		rep.UnloggedTotal,
	)
	return err
}

func renderWireStatus(w io.Writer, s ledger.WireCoverageSummary, days int) error {
	windowLabel := "all-time"
	if days > 0 {
		windowLabel = fmt.Sprintf("last %d days", days)
	}
	if _, err := fmt.Fprintf(w, "Wire coverage (%s):\n", windowLabel); err != nil {
		return err
	}
	if s.Total == 0 {
		if _, err := fmt.Fprintln(w, "  no wire events observed in window"); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(
			w,
			"  total %d  matched %d (request_id=%d, heuristic=%d)  unlogged %d  coverage %.1f%%  unlogged_usd $%.4f",
			s.Total,
			s.Matched,
			s.MatchedRequestID,
			s.MatchedHeuristic,
			s.Unlogged,
			s.CoveragePct,
			s.UnloggedUSD,
		); err != nil {
			return err
		}
		if s.UnpricedUnlogged > 0 {
			if _, err := fmt.Fprintf(w, "  (unpriced_unlogged=%d)", s.UnpricedUnlogged); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		if err := renderWireBreakdowns(w, "By agent", s.ByAgent); err != nil {
			return err
		}
		if err := renderWireBreakdowns(w, "By provider", s.ByProvider); err != nil {
			return err
		}
		if err := renderWireBreakdowns(w, "By model", s.ByModel); err != nil {
			return err
		}
	}

	if s.TranscriptTotal > 0 {
		if _, err := fmt.Fprintf(w, "Transcript -> wire capture (%s):\n", windowLabel); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(
			w,
			"  total %d  captured %d  missed %d  wire_capture %.1f%%  missed_usd $%.4f\n",
			s.TranscriptTotal,
			s.TranscriptCaptured,
			s.TranscriptMissed,
			s.WireCapturePct,
			s.TranscriptMissedUSD,
		); err != nil {
			return err
		}
		if err := renderTranscriptWireBreakdowns(w, "By harness", s.MissedByHarness); err != nil {
			return err
		}
		if err := renderTranscriptWireBreakdowns(w, "By provider", s.MissedByProvider); err != nil {
			return err
		}
		if err := renderTranscriptWireBreakdowns(w, "By model", s.MissedByModel); err != nil {
			return err
		}
	}

	if s.Matched > 0 {
		if _, err := fmt.Fprintf(
			w,
			"Matched-pair token drift (%s):\n  matched %d  drifted %d  max_delta %d\n",
			windowLabel,
			s.Matched,
			s.TokenDriftCount,
			s.TokenDriftMaxDelta,
		); err != nil {
			return err
		}
		limit := len(s.TokenDriftSamples)
		if limit > 5 {
			limit = 5
		}
		for _, d := range s.TokenDriftSamples[:limit] {
			model := d.Model
			if model == "" {
				model = "(unknown)"
			}
			if _, err := fmt.Fprintf(
				w,
				"    %-28s harness=%-8s method=%-10s in_delta=%d out_delta=%d max_drift=%.1f%%\n",
				model, d.Harness, d.MatchMethod, d.InputDelta, d.OutputDelta, d.MaxRelDriftPct,
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func renderTranscriptWireBreakdowns(w io.Writer, title string, rows []ledger.TranscriptWireBreakdown) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(w, "  %s:\n", title); err != nil {
		return err
	}
	limit := len(rows)
	if limit > 10 {
		limit = 10
	}
	for _, r := range rows[:limit] {
		key := r.Key
		if key == "" {
			key = "(unknown)"
		}
		if _, err := fmt.Fprintf(
			w,
			"    %-28s total=%d captured=%d missed=%d missed_usd=$%.4f\n",
			key, r.Total, r.Captured, r.Missed, r.MissedUSD,
		); err != nil {
			return err
		}
	}
	return nil
}

func renderWireBreakdowns(w io.Writer, title string, rows []ledger.WireBreakdown) error {
	if len(rows) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(w, "  %s:\n", title); err != nil {
		return err
	}
	limit := len(rows)
	if limit > 10 {
		limit = 10
	}
	for _, r := range rows[:limit] {
		key := r.Key
		if key == "" {
			key = "(unknown)"
		}
		if _, err := fmt.Fprintf(
			w,
			"    %-28s total=%d matched=%d unlogged=%d unlogged_usd=$%.4f\n",
			key, r.Total, r.Matched, r.Unlogged, r.UnloggedUSD,
		); err != nil {
			return err
		}
	}
	return nil
}
