package spend

import "context"

// Only disposable calculations are cleared on rebase. Original publication masks,
// frozen facts/bins and affected keys survive until a complete replacement commits.
var rebaseScratch = []string{"replacement_rows", "replacement_facts", "replacement_groups", "replacement_reducers"}

func rebaseReplacement(ctx context.Context, tx sqlRunner, j *replacementJob, n int) error {
	for j.Cleanup < len(rebaseScratch)+3 {
		var affected int64
		if j.Cleanup < len(rebaseScratch) {
			table := rebaseScratch[j.Cleanup]
			result, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE rowid IN (SELECT rowid FROM "+table+" LIMIT ?)", n)
			if err != nil {
				return err
			}
			affected, _ = result.RowsAffected()
		} else {
			var query string
			args := []any{n}
			switch j.Cleanup - len(rebaseScratch) {
			case 0:
				query = "UPDATE replacement_queue SET done=0,cursor_path='',cursor_offset=-1 WHERE rowid IN (SELECT rowid FROM replacement_queue WHERE done<>0 OR cursor_path<>'' OR cursor_offset<>-1 LIMIT ?)"
			case 1:
				query = "UPDATE replacement_requests SET done=0 WHERE rowid IN (SELECT rowid FROM replacement_requests WHERE done<>0 LIMIT ?)"
			case 2:
				raw := encode(pairReduction{CursorOffset: -1})
				query = "UPDATE replacement_pairs SET done=0,state=? WHERE rowid IN (SELECT rowid FROM replacement_pairs WHERE done<>0 OR state<>? LIMIT ?)"
				args = []any{raw, raw, n}
			}
			result, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return err
			}
			affected, _ = result.RowsAffected()
		}
		if affected > 0 {
			return nil
		}
		j.Cleanup++
	}
	j.Phase = "reparse"
	if j.Source.Agent == "cloud-usage-v2" && !j.Frozen {
		j.Phase = "parse"
	}
	if j.ReconcileOnly {
		j.Phase = "capture"
	}
	j.Rebasing = false
	j.CursorPath, j.CursorRequest = "", ""
	j.CursorOffset = -1
	return nil
}

func beginReplacementRebase(j *replacementJob, current source) {
	j.Source = current
	j.Cleanup = 0
	j.Rebasing = true
	j.Phase = "rebase"
	// Before the first capture finishes, independent working rows still are
	// the published input. Keep that view visible while clearing scratch work.
	if j.Source.Agent == "cloud-usage-v2" && !j.Frozen {
		j.Phase = "parse"
	}
}

// Both ordinary ingestion and replacement publication require the same evidence
// generation, cursor and metadata checks. A replay needing newer evidence is pending.
func sourceComplete(prior, observed source) bool {
	return !prior.Stale && sourceReadPath(prior) == sourceReadPath(observed) && prior.Agent == observed.Agent && prior.Workspace == observed.Workspace && encode(prior.Aliases) == encode(observed.Aliases) && prior.Meta == observed.Meta && (observed.Agent != "pi" || prior.EvidenceVersion >= 1) && (prior.Cursor >= observed.Meta.Size || prior.IncompleteTail)
}
