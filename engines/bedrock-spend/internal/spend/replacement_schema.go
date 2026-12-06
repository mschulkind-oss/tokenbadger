package spend

import (
	"context"
	"database/sql"
)

func initializeReplacements(ctx context.Context, tx sqlRunner) error {
	_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS replacement_pending_paths(path TEXT PRIMARY KEY,state TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS replacement_job(id INTEGER PRIMARY KEY CHECK(id=1),state TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS replacement_publication(id INTEGER PRIMARY KEY CHECK(id=1),active INTEGER NOT NULL);
 INSERT OR IGNORE INTO replacement_publication VALUES(1,0);
 CREATE TABLE IF NOT EXISTS replacement_rows(offset INTEGER PRIMARY KEY,kind TEXT NOT NULL,fact TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS replacement_queue(kind TEXT NOT NULL,value TEXT NOT NULL,cursor_path TEXT NOT NULL DEFAULT '',cursor_offset INTEGER NOT NULL DEFAULT -1,done INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(kind,value));
 CREATE TABLE IF NOT EXISTS replacement_facts(path TEXT NOT NULL,offset INTEGER NOT NULL,key TEXT NOT NULL,fp TEXT NOT NULL,event TEXT,stamp TEXT NOT NULL DEFAULT '',PRIMARY KEY(path,offset));
 CREATE INDEX IF NOT EXISTS replacement_fact_key ON replacement_facts(key,path,offset);
 CREATE INDEX IF NOT EXISTS replacement_fact_fp ON replacement_facts(fp,path,offset);
 CREATE TABLE IF NOT EXISTS replacement_groups(key TEXT PRIMARY KEY,label TEXT NOT NULL,missing INTEGER NOT NULL,first_path TEXT NOT NULL,first_offset INTEGER NOT NULL,done INTEGER NOT NULL DEFAULT 0,copy INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS replacement_reducers(label TEXT PRIMARY KEY,state TEXT NOT NULL,done INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS replacement_requests(id TEXT PRIMARY KEY,done INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS replacement_pairs(session TEXT NOT NULL,request TEXT NOT NULL,state TEXT NOT NULL,done INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(session,request));
 CREATE TABLE IF NOT EXISTS replacement_frozen_requests(id TEXT PRIMARY KEY,event TEXT,price TEXT,billing TEXT,stamp INTEGER,project TEXT,agent TEXT,model TEXT,contribution TEXT);
 CREATE TABLE IF NOT EXISTS replacement_frozen_bins(minute INTEGER NOT NULL,project TEXT NOT NULL,agent TEXT NOT NULL,model TEXT NOT NULL,summary TEXT,PRIMARY KEY(minute,project,agent,model));
 CREATE TABLE IF NOT EXISTS replacement_frozen_independent(path TEXT NOT NULL,offset INTEGER NOT NULL,observation_id TEXT NOT NULL,operation_id TEXT NOT NULL,session TEXT NOT NULL,agent TEXT NOT NULL,source TEXT NOT NULL,phase TEXT NOT NULL,role TEXT NOT NULL,complete_usage INTEGER NOT NULL,stamp INTEGER NOT NULL,event TEXT NOT NULL,PRIMARY KEY(path,offset));
 CREATE VIEW IF NOT EXISTS published_usage AS
 SELECT s.id,s.event,p.price,b.state AS billing,p.stamp,p.project,p.agent,p.model,p.contribution FROM selected_requests s JOIN priced_requests p ON p.id=s.id LEFT JOIN claude_billing_metadata b ON b.request=s.id WHERE NOT EXISTS(SELECT 1 FROM replacement_frozen_requests f JOIN replacement_publication g ON g.active=1 WHERE f.id=s.id)
 UNION ALL SELECT f.id,f.event,f.price,f.billing,f.stamp,f.project,f.agent,f.model,f.contribution FROM replacement_frozen_requests f JOIN replacement_publication g ON g.active=1 WHERE f.event IS NOT NULL AND f.price IS NOT NULL;
 CREATE VIEW IF NOT EXISTS published_priced_requests AS SELECT id,stamp,project,agent,model,price,contribution FROM published_usage;
 CREATE VIEW IF NOT EXISTS published_minute_bins AS SELECT b.* FROM minute_bins b WHERE NOT EXISTS(SELECT 1 FROM replacement_frozen_bins f JOIN replacement_publication g ON g.active=1 WHERE f.minute=b.minute AND f.project=b.project AND f.agent=b.agent AND f.model=b.model)
 UNION ALL SELECT f.minute,f.project,f.agent,f.model,f.summary FROM replacement_frozen_bins f JOIN replacement_publication g ON g.active=1 WHERE f.summary IS NOT NULL;
 CREATE VIEW IF NOT EXISTS published_independent AS SELECT i.* FROM independent_observations i WHERE NOT EXISTS(SELECT 1 FROM replacement_frozen_independent f JOIN replacement_publication g ON g.active=1 WHERE f.path=i.path AND f.offset=i.offset) AND NOT EXISTS(SELECT 1 FROM replacement_job j JOIN replacement_publication g ON g.active=1 WHERE json_extract(j.state,'$.Source.Path')=i.path AND json_extract(j.state,'$.Phase') NOT IN ('parse','capture'))
 UNION ALL SELECT f.* FROM replacement_frozen_independent f JOIN replacement_publication g ON g.active=1;`)
	return err
}
func replacementActive(ctx context.Context, tx sqlRunner) bool {
	var active int
	err := tx.QueryRowContext(ctx, "SELECT active FROM replacement_publication WHERE id=1 AND NOT EXISTS(SELECT 1 FROM replacement_job WHERE json_extract(state,'$.Suspended')=1)").Scan(&active)
	return err == nil && active == 1
}
func freezeRequest(ctx context.Context, tx sqlRunner, id string) error {
	if !replacementActive(ctx, tx) {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO replacement_frozen_requests(id,event,price,billing,stamp,project,agent,model,contribution) SELECT ?,s.event,p.price,b.state,p.stamp,p.project,p.agent,p.model,p.contribution FROM (SELECT 1) LEFT JOIN selected_requests s ON s.id=? LEFT JOIN priced_requests p ON p.id=s.id LEFT JOIN claude_billing_metadata b ON b.request=s.id`, id, id)
	return err
}
func hideReplacementRequest(ctx context.Context, tx sqlRunner, id string) error {
	if !replacementActive(ctx, tx) {
		return nil
	}
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO replacement_frozen_requests(id) VALUES(?)", id)
	return err
}
func freezeBin(ctx context.Context, tx sqlRunner, minute int64, project, agent, model string) error {
	if !replacementActive(ctx, tx) {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO replacement_frozen_bins VALUES(?,?,?,?,(SELECT summary FROM minute_bins WHERE minute=? AND project=? AND agent=? AND model=?))`, minute, project, agent, model, minute, project, agent, model)
	return err
}
func publishedTables(ctx context.Context, tx sqlRunner) bool {
	var n int
	return tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='view' AND name='published_usage'").Scan(&n) == nil && n == 1
}
func loadReplacement(ctx context.Context, tx sqlRunner) (replacementJob, bool, error) {
	var j replacementJob
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT state FROM replacement_job WHERE id=1").Scan(&raw)
	if err == sql.ErrNoRows {
		return j, false, nil
	}
	if err != nil {
		return j, false, err
	}
	err = decode(raw, &j)
	return j, true, err
}
