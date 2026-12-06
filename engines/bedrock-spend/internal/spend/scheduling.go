package spend

import (
	"context"
	"database/sql"
	"sort"
)

func fairJob(ctx context.Context, tx sqlRunner, key string, jobs []parseJob) ([]parseJob, error) {
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Source.Path < jobs[j].Source.Path })
	var last string
	err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&last)
	if err != nil && err != sql.ErrNoRows {
		return nil, err
	}
	index := 0
	for i, j := range jobs {
		if j.Source.Path > last {
			index = i
			break
		}
	}
	chosen := jobs[index]
	_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, chosen.Source.Path)
	return []parseJob{chosen}, err
}
