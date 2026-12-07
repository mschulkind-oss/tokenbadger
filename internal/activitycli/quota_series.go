package activitycli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	config "github.com/mschulkind-oss/tokenbadger/internal/discovery"
	quota "github.com/mschulkind-oss/tokenbadger/internal/quota/activity"
)

// quotaCommand answers "tokenbadger activity quota series": the retained quota readings as arrays for charting.
// It reads the journal only; it holds no lock, reads no credential and asks no provider.
func quotaCommand(_ context.Context, args []string, stdout, stderr io.Writer) error {
	return runQuota(args, stdout, stderr, time.Now, func(path string) (config.Profile, error) { return config.Load(path) })
}

func runQuota(args []string, stdout, stderr io.Writer, now func() time.Time, loadProfile func(string) (config.Profile, error)) error {
	usage := func(msg string) error { return exitError{exitUsage, "quota: " + msg} }
	if len(args) == 0 || args[0] != "series" {
		return usage("requires series")
	}
	var profilePath, format, from, to, window string
	f := flag.NewFlagSet("tokenbadger activity quota series", flag.ContinueOnError)
	f.SetOutput(stderr)
	f.StringVar(&profilePath, "profile", "", "Durable profile name or path")
	f.StringVar(&format, "format", "table", "table or json")
	f.StringVar(&from, "from", "", "Inclusive RFC3339 instant")
	f.StringVar(&to, "to", "", "Exclusive RFC3339 instant")
	f.StringVar(&window, "window", "", "Limit to one window id, such as five_hour or seven_day")
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usage(err.Error())
	}
	if f.NArg() != 0 {
		return usage("unexpected arguments")
	}
	if format != "table" && format != "json" {
		return usage("format must be table or json")
	}
	instant := func(name, v string) (*time.Time, error) {
		if v == "" {
			return nil, nil
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return nil, usage(name + " must be an RFC3339 instant")
		}
		t = t.UTC()
		return &t, nil
	}
	start, err := instant("from", from)
	if err != nil {
		return err
	}
	end, err := instant("to", to)
	if err != nil {
		return err
	}
	if start != nil && end != nil && !start.Before(*end) {
		return usage("from must be before to")
	}
	p, err := loadProfile(profilePath)
	if err != nil {
		return exitError{exitFailure, "quota series: " + err.Error()}
	}
	s := quota.ReadSeries(filepath.Join(p.StateDir, "quota"), now(), start, end, window, p.QuotaLabels)
	if format == "json" {
		return json.NewEncoder(stdout).Encode(s)
	}
	loc, err := config.Zone(p.Timezone)
	if err != nil {
		return exitError{exitFailure, "quota series: " + err.Error()}
	}
	t := newTable(stdout)
	row(t, "AT", "ACCOUNT", "WINDOW", "PERCENT", "RESETS_AT", "EDGES")
	const layout = "2006-01-02 15:04:05"
	for _, a := range s.Accounts {
		for i, at := range a.At {
			for _, w := range a.Windows {
				if w.Percent[i] == nil {
					continue
				}
				reset := "-"
				for _, r := range w.Resets {
					if r.Index > i {
						break
					}
					reset = "-"
					if r.ResetsAt != nil {
						reset = r.ResetsAt.In(loc).Format(layout)
					}
				}
				edges := ""
				for _, e := range w.Edges {
					if e.Index == i {
						if edges != "" {
							edges += ","
						}
						edges += e.Kind
					}
				}
				row(t, at.In(loc).Format(layout), a.AccountLabel, w.ID, fmt.Sprintf("%g", *w.Percent[i]), reset, orDash(edges))
			}
		}
	}
	if err := t.Flush(); err != nil {
		return err
	}
	if s.Truncated {
		fmt.Fprintln(stdout, "truncated: the journal holds more than was read")
	}
	_, err = fmt.Fprintf(stdout, "Readings a provider reported, kept %d days. No usage is derived from them.\n", s.RetentionDays)
	return err
}
