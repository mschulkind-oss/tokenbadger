package spend

import "context"

func deferReplacementPath(ctx context.Context, tx sqlRunner, prior source) error {
	if prior.Path == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_pending_paths VALUES(?,?)", prior.Path, encode(prior))
	return err
}
func pendingReplacementPaths(ctx context.Context, tx sqlRunner) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM replacement_pending_paths)").Scan(&n)
	return n != 0, err
}
func deferReplacementSession(ctx context.Context, tx sqlRunner, agent, session string, baseline map[string]source) error {
	rows, err := tx.QueryContext(ctx, "SELECT DISTINCT path FROM observations WHERE agent=? AND session=?", agent, session)
	if err != nil {
		return err
	}
	paths := []string{}
	for rows.Next() {
		var path string
		if err = rows.Scan(&path); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, path)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, path := range paths {
		if prior, ok := baseline[path]; ok {
			if err = deferReplacementPath(ctx, tx, prior); err != nil {
				return err
			}
		}
	}
	return nil
}
func deferNewParsedPaths(ctx context.Context, tx sqlRunner, results []parseResult, baseline map[string]source) error {
	for _, r := range results {
		if r.Err != nil {
			continue
		}
		prior, ok := baseline[r.Source.Path]
		if !ok {
			prior = r.Source
		}
		if err := deferReplacementPath(ctx, tx, prior); err != nil {
			return err
		}
	}
	return nil
}
