package spend

import "context"

// A bounded recursive SQL probe prevents the compatibility selector from
// accumulating an unexpectedly large fingerprint-connected component in Go.
func boundedReselectFits(ctx context.Context, tx sqlRunner, keys, fps map[string]bool, opts AdvanceOptions) (bool, error) {
	if len(keys)+len(fps) == 0 {
		return true, nil
	}
	if _, err := tx.ExecContext(ctx, "CREATE TEMP TABLE IF NOT EXISTS component_probe(kind TEXT,value TEXT,PRIMARY KEY(kind,value)); DELETE FROM component_probe;"); err != nil {
		return false, err
	}
	for _, set := range []struct {
		kind   string
		values map[string]bool
	}{{"primary_key", keys}, {"fingerprint", fps}} {
		for value := range set.values {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO component_probe VALUES(?,?)", set.kind, value); err != nil {
				return false, err
			}
		}
	}
	var count, bytes int64
	err := tx.QueryRowContext(ctx, `WITH RECURSIVE linked(path,offset,k,fp) AS (
 SELECT o.path,o.offset,o.primary_key,o.fingerprint FROM observations o JOIN component_probe p ON (p.kind='primary_key' AND p.value=o.primary_key) OR (p.kind='fingerprint' AND p.value=o.fingerprint)
 UNION SELECT o.path,o.offset,o.primary_key,o.fingerprint FROM observations o JOIN linked l ON o.primary_key=l.k OR (l.fp<>'' AND o.fingerprint=l.fp) LIMIT ?)
 SELECT count(*),coalesce(sum(length(o.fact)),0) FROM linked l JOIN observations o ON o.path=l.path AND o.offset=l.offset`, opts.MaxLines+1).Scan(&count, &bytes)
	return count <= int64(opts.MaxLines) && bytes <= opts.MaxBytes, err
}
