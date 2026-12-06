package spend

import (
	"context"
	"database/sql"
)

// While a missing/removed producer suspends replacement, existing masks still
// protect its original publication. Healthy requests remain visible, including
// their delta in any masked minute shared with that publication.
// A single replacement owns the publication masks. Do not turn another rewrite
// into non-atomic ingestion while that job is suspended. Appends/new sources can
// progress; rewritten generations remain pending and keep their useful old facts.
func deferSuspendedRewrites(ctx context.Context, tx sqlRunner, d *discovery, prior map[string]source) error {
	filter := func(sources []source, metadata bool) ([]source, error) {
		kept := make([]source, 0, len(sources))
		for _, s := range sources {
			old, ok := prior[s.Path]
			if metadata {
				var raw string
				err := tx.QueryRowContext(ctx, "SELECT state FROM claude_metadata_sources WHERE path=?", s.Path).Scan(&raw)
				if err != nil && err != sql.ErrNoRows {
					return nil, err
				}
				ok = err == nil
				if ok {
					if err = decode(raw, &old); err != nil {
						return nil, err
					}
				}
			}
			if ok && needsReplacement(ctx, s, old) {
				d.Warnings = append(d.Warnings, Diagnostic{Code: "discovery-incomplete"})
				continue
			}
			kept = append(kept, s)
		}
		return kept, nil
	}
	var err error
	d.Sources, err = filter(d.Sources, false)
	if err != nil {
		return err
	}
	d.MetadataSources, err = filter(d.MetadataSources, true)
	return err
}

func suspendedBinDelta(ctx context.Context, tx sqlRunner, id string, stamp int64, project, agent, model string, contribution Summary, sign int64) error {
	var suspended int
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM replacement_job WHERE json_extract(state,'$.Suspended')=1) AND NOT EXISTS(SELECT 1 FROM replacement_frozen_requests WHERE id=?)`, id).Scan(&suspended); err != nil {
		return err
	}
	if suspended == 0 {
		return nil
	}
	var raw sql.NullString
	minute := minuteOf(stamp)
	err := tx.QueryRowContext(ctx, "SELECT summary FROM replacement_frozen_bins WHERE minute=? AND project=? AND agent=? AND model=?", minute, project, agent, model).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	summary := emptySummary()
	if raw.Valid {
		summary, err = parseSummary(raw.String)
		if err != nil {
			return err
		}
	}
	if err = mergeSummary(&summary, contribution, sign); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE replacement_frozen_bins SET summary=? WHERE minute=? AND project=? AND agent=? AND model=?", summaryJSON(summary), minute, project, agent, model)
	return err
}
