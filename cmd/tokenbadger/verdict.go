package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/config"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

func runVerdict(args []string, in io.Reader, out, diag io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(diag, "usage: tokenbadger verdict record|list")
		return 1
	}
	switch args[0] {
	case "record":
		return runVerdictRecord(args[1:], in, out, diag)
	case "list":
		return runVerdictList(args[1:], out, diag)
	default:
		fmt.Fprintln(diag, "usage: tokenbadger verdict record|list")
		return 1
	}
}

func resolveVerdictStateDir(stateDir, profileSpec string) (string, error) {
	if s := strings.TrimSpace(stateDir); s != "" {
		return s, nil
	}
	p, err := config.Load(profileSpec)
	if err != nil {
		return "", fmt.Errorf("load profile %q: %w", profileSpec, err)
	}
	return p.StateDir, nil
}

type verdictTagFlag map[string]string

func (f *verdictTagFlag) String() string {
	if f == nil || len(*f) == 0 {
		return ""
	}
	return formatVerdictTags(*f)
}

func (f *verdictTagFlag) Set(raw string) error {
	k, v, ok := strings.Cut(raw, "=")
	if !ok {
		return fmt.Errorf("invalid tag %q: expected key=value", raw)
	}
	k = strings.TrimSpace(k)
	v = strings.TrimSpace(v)
	if k == "" || v == "" {
		return fmt.Errorf("invalid tag %q: key and value must be non-empty", raw)
	}
	if *f == nil {
		*f = make(map[string]string)
	}
	(*f)[k] = v
	return nil
}

func formatVerdictTags(tags map[string]string) string {
	if len(tags) == 0 {
		return "-"
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+tags[k])
	}
	return strings.Join(parts, ",")
}

func runVerdictRecord(args []string, in io.Reader, out, diag io.Writer) int {
	fs := flag.NewFlagSet("verdict record", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sessionID := fs.String("session", "", "session ID")
	runID := fs.String("run", "", "run ID")
	value := fs.String("value", "", "verdict value: keep, redo, or discard")
	note := fs.String("note", "", "optional human note")
	scaleVersion := fs.String("scale-version", ledger.DefaultVerdictScale, "verdict scale version")
	recordedAtRaw := fs.String("recorded-at", "", "RFC3339 timestamp (default now UTC)")
	var tagsFlag verdictTagFlag
	fs.Var(&tagsFlag, "tag", "optional structured metadata tag (key=value, repeatable)")
	stdinFlag := fs.Bool("stdin", false, "read batch JSONL verdicts from stdin")
	profileSpec := fs.String("profile", "", "profile name or path")
	stateDirFlag := fs.String("state-dir", "", "ledger state directory override")
	jsonFlag := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}

	if *stdinFlag {
		var conflict string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "session", "run", "value", "note", "scale-version", "recorded-at", "tag":
				if conflict == "" {
					conflict = f.Name
				}
			}
		})
		if conflict != "" {
			fmt.Fprintf(diag, "verdict record: cannot combine --stdin with --%s\n", conflict)
			return 1
		}
		if in == nil {
			fmt.Fprintln(diag, "verdict record: stdin is unavailable")
			return 1
		}
		verdicts, err := ledger.ParseVerdictsJSONL(in)
		if err != nil {
			fmt.Fprintf(diag, "verdict record: parse stdin jsonl: %v\n", err)
			return 1
		}
		stateDir, err := resolveVerdictStateDir(*stateDirFlag, *profileSpec)
		if err != nil {
			fmt.Fprintf(diag, "verdict record: %v\n", err)
			return 1
		}
		cat, err := price.Load(nil)
		if err != nil {
			fmt.Fprintf(diag, "verdict record: load price catalog: %v\n", err)
			return 1
		}
		ctx := context.Background()
		store, err := ledger.Open(ctx, stateDir, cat)
		if err != nil {
			fmt.Fprintf(diag, "verdict record: open ledger: %v\n", err)
			return 1
		}
		defer store.Close()

		recs, err := store.RecordVerdicts(ctx, verdicts)
		if err != nil {
			fmt.Fprintf(diag, "verdict record: %v\n", err)
			return 1
		}
		if *jsonFlag {
			payload := struct {
				Verdicts []ledger.Verdict `json:"verdicts"`
			}{Verdicts: recs}
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(payload); err != nil {
				fmt.Fprintf(diag, "verdict record: %v\n", err)
				return 1
			}
			return 0
		}
		if len(recs) == 1 {
			fmt.Fprintln(out, "recorded 1 verdict")
		} else {
			fmt.Fprintf(out, "recorded %d verdicts\n", len(recs))
		}
		return 0
	}

	var recordedAt time.Time
	if strings.TrimSpace(*recordedAtRaw) != "" {
		var err error
		recordedAt, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(*recordedAtRaw))
		if err != nil {
			fmt.Fprintf(diag, "verdict record: invalid --recorded-at: %v\n", err)
			return 1
		}
	}

	stateDir, err := resolveVerdictStateDir(*stateDirFlag, *profileSpec)
	if err != nil {
		fmt.Fprintf(diag, "verdict record: %v\n", err)
		return 1
	}
	cat, err := price.Load(nil)
	if err != nil {
		fmt.Fprintf(diag, "verdict record: load price catalog: %v\n", err)
		return 1
	}

	ctx := context.Background()
	store, err := ledger.Open(ctx, stateDir, cat)
	if err != nil {
		fmt.Fprintf(diag, "verdict record: open ledger: %v\n", err)
		return 1
	}
	defer store.Close()

	rec, err := store.RecordVerdict(ctx, ledger.Verdict{
		SessionID:    *sessionID,
		RunID:        *runID,
		Value:        ledger.VerdictValue(strings.TrimSpace(*value)),
		Source:       ledger.VerdictSourceHuman,
		RecordedAt:   recordedAt,
		ScaleVersion: *scaleVersion,
		Note:         *note,
		Tags:         tagsFlag,
	})
	if err != nil {
		fmt.Fprintf(diag, "verdict record: %v\n", err)
		return 1
	}

	if *jsonFlag {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rec); err != nil {
			fmt.Fprintf(diag, "verdict record: %v\n", err)
			return 1
		}
		return 0
	}

	target := rec.SessionID
	if target == "" {
		target = rec.RunID
	}
	fmt.Fprintf(out, "recorded verdict %s (%s) for %s at %s\n",
		rec.VerdictID, rec.Value, target, rec.RecordedAt.Format(time.RFC3339))
	return 0
}

func runVerdictList(args []string, out, diag io.Writer) int {
	fs := flag.NewFlagSet("verdict list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sessionID := fs.String("session", "", "filter by session ID")
	runID := fs.String("run", "", "filter by run ID")
	value := fs.String("value", "", "filter by value (keep|redo|discard)")
	var tagsFlag verdictTagFlag
	fs.Var(&tagsFlag, "tag", "filter by structured metadata tag (key=value, repeatable)")
	limit := fs.Int("limit", 0, "maximum number of verdicts to return")
	profileSpec := fs.String("profile", "", "profile name or path")
	stateDirFlag := fs.String("state-dir", "", "ledger state directory override")
	jsonFlag := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *limit < 0 {
		fmt.Fprintln(diag, "invalid flags")
		return 1
	}

	stateDir, err := resolveVerdictStateDir(*stateDirFlag, *profileSpec)
	if err != nil {
		fmt.Fprintf(diag, "verdict list: %v\n", err)
		return 1
	}
	cat, err := price.Load(nil)
	if err != nil {
		fmt.Fprintf(diag, "verdict list: load price catalog: %v\n", err)
		return 1
	}

	ctx := context.Background()
	verdicts := []ledger.Verdict{}
	r, err := ledger.OpenReadOnly(ctx, stateDir, cat)
	if err != nil {
		if !errors.Is(err, ledger.ErrMissing) {
			fmt.Fprintf(diag, "verdict list: open ledger: %v\n", err)
			return 1
		}
	} else {
		defer r.Close()
		verdicts, err = r.ListVerdicts(ctx, ledger.VerdictFilter{
			SessionID: *sessionID,
			RunID:     *runID,
			Value:     ledger.VerdictValue(strings.TrimSpace(*value)),
			Tags:      tagsFlag,
			Limit:     *limit,
		})
		if err != nil {
			fmt.Fprintf(diag, "verdict list: %v\n", err)
			return 1
		}
	}

	if *jsonFlag {
		payload := struct {
			Verdicts []ledger.Verdict `json:"verdicts"`
		}{Verdicts: verdicts}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(payload); err != nil {
			fmt.Fprintf(diag, "verdict list: %v\n", err)
			return 1
		}
		return 0
	}

	if len(verdicts) == 0 {
		fmt.Fprintln(out, "no verdicts recorded")
		return 0
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tVALUE\tSOURCE\tSESSION\tRUN\tRECORDED_AT\tTAGS\tNOTE")
	for _, v := range verdicts {
		sess := v.SessionID
		if sess == "" {
			sess = "-"
		}
		runStr := v.RunID
		if runStr == "" {
			runStr = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			v.VerdictID, v.Value, v.Source, sess, runStr, v.RecordedAt.Format(time.RFC3339), formatVerdictTags(v.Tags), v.Note)
	}
	_ = tw.Flush()
	return 0
}
