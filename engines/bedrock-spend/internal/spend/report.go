package spend

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
	_ "time/tzdata"

	catalogSource "github.com/mschulkind-oss/bedrock-spend"
)

const semanticVersion = selectionVersion + "-pricing2-bins2"

func generationKey(q ReportQuery) string {
	// Nil and empty both mean no assumptions; preserve nonempty list ordering.
	if len(q.Assumptions) == 0 {
		q.Assumptions = nil
	}
	b := q.Catalog
	if len(b) == 0 {
		b = catalogSource.Catalog
	}
	return digest(struct {
		Catalog     string
		Mode        string
		Assumptions []Assumption
		Version     string
	}{string(b), q.Mode, q.Assumptions, semanticVersion})
}

func replacementPublicationActive(ctx context.Context, tx sqlRunner) (bool, error) {
	var active int
	err := tx.QueryRowContext(ctx, "SELECT active FROM replacement_publication WHERE id=1").Scan(&active)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return active != 0, err
}

func ensureGeneration(ctx context.Context, tx sqlRunner, q ReportQuery, c Catalog) error {
	// Nil and empty both mean no assumptions; preserve nonempty list ordering.
	if len(q.Assumptions) == 0 {
		q.Assumptions = nil
	}
	key := generationKey(q)
	var previous string
	_ = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='generation'").Scan(&previous)
	if previous == encode(key) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM priced_requests; DELETE FROM minute_bins;"); err != nil {
		return err
	}
	type binKey struct {
		Minute                int64
		Project, Agent, Model string
	}
	bins := map[binKey]Summary{}
	last := ""
	for {
		rows, err := tx.QueryContext(ctx, "SELECT id,event FROM selected_requests WHERE id>? ORDER BY id LIMIT 400", last)
		if err != nil {
			return err
		}
		events := []Event{}
		for rows.Next() {
			var id, raw string
			if err = rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			var e Event
			if err = decode(raw, &e); err != nil {
				rows.Close()
				return err
			}
			events = append(events, e)
			last = id
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(events) == 0 {
			break
		}
		for _, ev := range events {
			if err = cachedBillingMetadata(ctx, tx, &ev); err != nil {
				return err
			}
			p := PriceEvent(ev, c, q)
			s, err := contribution(ev, p)
			if err != nil {
				return err
			}
			project, agent, model := storedDimension(ev.Project), ev.Agent, storedDimension(ev.Model)
			var stamp any
			if ev.Timestamp != nil {
				t, err := parseTime(*ev.Timestamp)
				if err != nil {
					return err
				}
				stamp = t.UnixMicro()
				k := binKey{minuteOf(t.UnixMicro()), project, agent, model}
				bin, ok := bins[k]
				if !ok {
					bin = emptySummary()
				}
				if err = mergeSummary(&bin, s, 1); err != nil {
					return err
				}
				bins[k] = bin
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO priced_requests VALUES(?,?,?,?,?,?,?)", ev.EventID, stamp, project, agent, model, encode(p), summaryJSON(s)); err != nil {
				return err
			}
		}
	}
	for k, s := range bins {
		if _, err := tx.ExecContext(ctx, "INSERT INTO minute_bins VALUES(?,?,?,?,?)", k.Minute, k.Project, k.Agent, k.Model, summaryJSON(s)); err != nil {
			return err
		}
	}
	if err := setting(ctx, tx, "generation", key); err != nil {
		return err
	}
	// Keep only recognized catalog fields for subsequent delta pricing. The key
	// still hashes the actual supplied bytes, including unchanged revision edits.
	// Arbitrary extension payloads in an override must not enter durable state.
	return setting(ctx, tx, "pricing_query", ReportQuery{Catalog: []byte(encode(c)), Mode: q.Mode, Assumptions: q.Assumptions})
}
func filterSQL(q ReportQuery) (string, []any) {
	where := ""
	args := []any{}
	for _, d := range []struct {
		k      string
		values []string
	}{{"project", q.Projects}, {"agent", q.Agents}, {"model", q.Models}} {
		if len(d.values) > 0 {
			where += " AND " + d.k + " IN (" + placeholders(len(d.values)) + ")"
			for _, v := range d.values {
				if d.k == "project" || d.k == "model" {
					args = append(args, encode(&v))
				} else {
					args = append(args, v)
				}
			}
		}
	}
	return where, args
}

type reportWindow struct {
	Window
	start, end              int64
	firstMinute, lastMinute int64
}

func newReportWindow(start, end time.Time) reportWindow {
	a, b := start.UnixMicro(), end.UnixMicro()
	first := minuteOf(a)
	if a%60000000 != 0 {
		first++
	}
	last := minuteOf(b)
	return reportWindow{Window: Window{Summary: emptySummary(), Start: isoFormat(start), End: isoFormat(end), ByProject: map[string]Summary{}, ByAgent: map[string]Summary{}, ByModel: map[string]Summary{}}, start: a, end: b, firstMinute: first, lastMinute: last}
}
func (w *reportWindow) add(s Summary, project, agent, model string) error {
	if err := mergeSummary(&w.Summary, s, 1); err != nil {
		return err
	}
	for _, d := range []struct {
		groups map[string]Summary
		name   string
	}{{w.ByProject, project}, {w.ByAgent, agent}, {w.ByModel, model}} {
		g, ok := d.groups[d.name]
		if !ok {
			g = emptySummary()
		}
		if err := mergeSummary(&g, s, 1); err != nil {
			return err
		}
		d.groups[d.name] = g
	}
	return nil
}
func (w *reportWindow) finish(coverage bool, undated int64) error {
	var err error
	w.Summary, err = finishSummary(w.Summary, coverage, undated)
	if err != nil {
		return err
	}
	for _, gs := range []map[string]Summary{w.ByProject, w.ByAgent, w.ByModel} {
		for k, g := range gs {
			gs[k], err = finishSummary(g, coverage, undated)
			if err != nil {
				return err
			}
		}
	}
	return nil
}
func (e *Engine) Report(ctx context.Context, q ReportQuery) (Report, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := Report{}
	if q.Now.IsZero() {
		q.Now = time.Now()
	}
	if q.Timezone == "" {
		q.Timezone = "UTC"
	}
	if q.Mode == "" {
		q.Mode = "best_available"
	}
	if err := validateQuery(q); err != nil {
		return out, err
	}
	c, err := loadCatalog(q.Catalog)
	if err != nil {
		return out, err
	}
	zone, err := time.LoadLocation(q.Timezone)
	if err != nil {
		return out, fmt.Errorf("unknown timezone")
	}
	now := q.Now
	local := now.In(zone)
	date := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	midnight := localMidnight(date, zone)
	month := localMidnight(time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, time.UTC), zone)
	windows := []reportWindow{newReportWindow(midnight, now), newReportWindow(now.Add(-time.Hour), now)}
	for i := 6; i >= 0; i-- {
		calendarDate := date.AddDate(0, 0, -i)
		begin := localMidnight(calendarDate, zone)
		end := localMidnight(calendarDate.AddDate(0, 0, 1), zone)
		if end.After(now) {
			end = now
		}
		w := newReportWindow(begin, end)
		w.Date = calendarDate.Format("2006-01-02")
		windows = append(windows, w)
	}
	windows = append(windows, newReportWindow(month, now))
	if q.FromDate != "" || q.ToDate != "" {
		if q.FromDate == "" || q.ToDate == "" {
			return out, fmt.Errorf("from and to dates must be supplied together")
		}
		from, err := time.Parse("2006-01-02", q.FromDate)
		if err != nil {
			return out, fmt.Errorf("invalid from date")
		}
		to, err := time.Parse("2006-01-02", q.ToDate)
		if err != nil || to.Before(from) {
			return out, fmt.Errorf("invalid or reversed date range")
		}
		windows = append(windows, newReportWindow(localMidnight(from, zone), localMidnight(to.AddDate(0, 0, 1), zone)))
	}
	err = e.transaction(ctx, func(tx sqlRunner) error {
		if err := ensureSelectionVersion(ctx, tx); err != nil {
			return err
		}
		var previousGen string
		_ = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='generation'").Scan(&previousGen)
		pubActive, err := replacementPublicationActive(ctx, tx)
		if err != nil {
			return err
		}
		onTheFly := pubActive && previousGen != encode(generationKey(q))
		if !onTheFly {
			if err := ensureGeneration(ctx, tx, q, c); err != nil {
				return err
			}
		}
		coverage := []Diagnostic{}
		var raw string
		if err = tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='coverage'").Scan(&raw); err == nil {
			if err = decode(raw, &coverage); err != nil {
				return err
			}
		} else if err == sql.ErrNoRows {
			coverage = append(coverage, Diagnostic{Code: "not-yet-scanned"})
		} else {
			return err
		}
		filter, args := filterSQL(q)
		var undated int64
		if onTheFly {
			rows, err := tx.QueryContext(ctx, "SELECT event,billing FROM published_usage WHERE 1=1"+filter, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var rawEvent string
				var rawBilling sql.NullString
				if err = rows.Scan(&rawEvent, &rawBilling); err != nil {
					rows.Close()
					return err
				}
				var ev Event
				if err = decode(rawEvent, &ev); err != nil {
					rows.Close()
					return err
				}
				if rawBilling.Valid && rawBilling.String != "" {
					if err = decode(rawBilling.String, &ev.BillingMetadata); err != nil {
						rows.Close()
						return err
					}
				} else {
					ev.BillingMetadata = nil
				}
				p := PriceEvent(ev, c, q)
				s, err := contribution(ev, p)
				if err != nil {
					rows.Close()
					return err
				}
				if ev.Timestamp == nil {
					if p.Status != "excluded" && p.Status != "zero-usage" {
						undated++
					}
					continue
				}
				t, err := parseTime(*ev.Timestamp)
				if err != nil {
					rows.Close()
					return err
				}
				stamp := t.UnixMicro()
				project, agent, model := displayDimension(storedDimension(ev.Project)), ev.Agent, displayDimension(storedDimension(ev.Model))
				for i := range windows {
					w := &windows[i]
					if stamp >= w.start && stamp < w.end {
						if err = w.add(s, project, agent, model); err != nil {
							rows.Close()
							return err
						}
					}
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		} else {
			if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM published_priced_requests WHERE stamp IS NULL AND json_extract(price,'$.status') NOT IN ('excluded','zero-usage')"+filter, args...).Scan(&undated); err != nil {
				return err
			}
			low, high := windows[0].firstMinute, windows[0].lastMinute
			edges := map[int64]bool{}
			for _, w := range windows {
				low = min(low, w.firstMinute)
				high = max(high, w.lastMinute)
				if w.start%60000000 != 0 {
					edges[minuteOf(w.start)] = true
				}
				if w.end%60000000 != 0 {
					edges[minuteOf(w.end)] = true
				}
			}
			queryArgs := append([]any{low, high}, args...)
			rows, err := tx.QueryContext(ctx, "SELECT minute,project,agent,model,summary FROM published_minute_bins WHERE minute>=? AND minute<?"+filter, queryArgs...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var minute int64
				var project, agent, model, raw string
				if err = rows.Scan(&minute, &project, &agent, &model, &raw); err != nil {
					rows.Close()
					return err
				}
				s, err := parseSummary(raw)
				if err != nil {
					rows.Close()
					return err
				}
				project, model = displayDimension(project), displayDimension(model)
				for i := range windows {
					w := &windows[i]
					if minute >= w.firstMinute && minute < w.lastMinute {
						if err = w.add(s, project, agent, model); err != nil {
							rows.Close()
							return err
						}
					}
				}
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			minutes := []int64{}
			for minute := range edges {
				minutes = append(minutes, minute)
			}
			sort.Slice(minutes, func(i, j int) bool { return minutes[i] < minutes[j] })
			for _, minute := range minutes {
				queryArgs = append([]any{minute * 60000000, (minute + 1) * 60000000}, args...)
				rows, err = tx.QueryContext(ctx, "SELECT stamp,project,agent,model,contribution FROM published_priced_requests WHERE stamp>=? AND stamp<?"+filter, queryArgs...)
				if err != nil {
					return err
				}
				for rows.Next() {
					var stamp int64
					var project, agent, model, raw string
					if err = rows.Scan(&stamp, &project, &agent, &model, &raw); err != nil {
						rows.Close()
						return err
					}
					s, err := parseSummary(raw)
					if err != nil {
						rows.Close()
						return err
					}
					project, model = displayDimension(project), displayDimension(model)
					for i := range windows {
						w := &windows[i]
						if stamp >= w.start && stamp < w.end && (minute < w.firstMinute || minute >= w.lastMinute) {
							if err = w.add(s, project, agent, model); err != nil {
								rows.Close()
								return err
							}
						}
					}
				}
				err = rows.Err()
				rows.Close()
				if err != nil {
					return err
				}
			}
		}
		for i := range windows {
			if err = windows[i].finish(len(coverage) > 0, undated); err != nil {
				return err
			}
		}
		out = Report{SchemaVersion: 1, GeneratedAt: isoFormat(now), Timezone: q.Timezone, Currency: "USD", ListEstimate: true, PricingMode: q.Mode, CatalogRevision: c.Revision, CoverageComplete: false, CoverageNote: "Observed local usage only; absent histories/unrecorded retries/other clients are not invoice coverage.", CoverageWarnings: coverage, UndatedEvents: undated, Today: windows[0].Window, LastHour: windows[1].Window, Daily: []Window{}, MonthToDate: windows[9].Window}
		for _, w := range windows[2:9] {
			out.Daily = append(out.Daily, w.Window)
		}
		metadata, err := metadataSummary(ctx, tx)
		if err != nil {
			return err
		}
		var metadataSources int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM claude_metadata_sources").Scan(&metadataSources); err != nil {
			return err
		}
		if metadataSources > 0 || metadata.Records > 0 || len(metadata.Diagnostics) > 0 {
			out.ClaudeMetadata = &metadata
		}
		if len(windows) > 10 {
			out.DateRange = &windows[10].Window
		}
		return nil
	})
	return out, err
}

// Prices is an explicit inspection helper for differential fixtures.
func (e *Engine) Prices(ctx context.Context) (map[string]Price, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	table := "priced_requests"
	if publishedTables(ctx, e.db) {
		table = "published_priced_requests"
	}
	rows, err := e.db.QueryContext(ctx, "SELECT id,price FROM "+table+" ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Price{}
	for rows.Next() {
		var id, raw string
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var p Price
		if err = decode(raw, &p); err != nil {
			return nil, err
		}
		out[id] = p
	}
	return out, rows.Err()
}
