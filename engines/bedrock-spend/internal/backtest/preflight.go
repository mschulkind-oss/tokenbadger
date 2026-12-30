package backtest

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
	"os"
	"path/filepath"
	"strings"
)

// preflightQuery mirrors spend.usageRowsQuery's decoder candidates, including its
// publication views and independent-operation ranks. This intentional read-only
// copy must track that seam; no estimator or selection implementation is added.
func preflightQuery(ctx context.Context, db *sql.DB) (string, error) {
	query := `SELECT s.event,p.price,b.state, 'selected-response' AS role,p.stamp AS stamp,0 AS stale,0 AS correlated,0 AS alternative FROM priced_requests p JOIN selected_requests s ON s.id=p.id LEFT JOIN claude_billing_metadata b ON b.request=s.id`
	published := preflightPublished(ctx, db)
	independentTable := "independent_observations"
	if published {
		query = "SELECT event,price,billing AS state,'selected-response' AS role,stamp,0 AS stale,0 AS correlated,0 AS alternative FROM published_usage"
		independentTable = "published_independent"
	}
	var hasIndependent int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='independent_observations'").Scan(&hasIndependent); err != nil {
		return "", err
	}
	// Extract exact correlation keys once. A per-observation JSON predicate
	// over the published view otherwise scans selected history thousands of times.
	requestKeys := `SELECT session_id AS session,request_id AS correlation_key,0 AS kind FROM claude_request_keys`
	entryKeys := `SELECT CASE WHEN json_valid(event) THEN json_extract(event,'$.session_id') END AS session,CASE WHEN json_valid(event) THEN json_extract(event,'$.entry_id') END AS correlation_key,1 AS kind FROM selected_requests`
	if published {
		requestKeys = `SELECT json_extract(event,'$.session_id') AS session,json_extract(event,'$.request_id') AS correlation_key,0 AS kind FROM published_usage WHERE json_extract(event,'$.agent')='claude'`
		entryKeys = `SELECT json_extract(event,'$.session_id') AS session,json_extract(event,'$.entry_id') AS correlation_key,1 AS kind FROM published_usage WHERE json_extract(event,'$.agent')='claude'`
	}
	correlationExpr := `(EXISTS(SELECT 1 FROM correlation_keys k WHERE k.session=json_extract(i.event,'$.session_id') AND k.kind=0 AND k.correlation_key=json_extract(i.event,'$.request_id')) OR EXISTS(SELECT 1 FROM correlation_keys k WHERE k.session=json_extract(i.event,'$.session_id') AND k.kind=1 AND k.correlation_key=json_extract(i.event,'$.entry_id')))`
	if hasIndependent > 0 {
		// Owned physical attribution follows ReadPath/Aliases even when semantic
		// events stay untouched. Empty Workspace clears retired authority; only
		// absent legacy attribution falls back to the engine-authored event field.
		query = `WITH correlation_keys AS MATERIALIZED (` + requestKeys + ` UNION ALL ` + entryKeys + `), copies AS (
	 SELECT i.*,ROW_NUMBER() OVER(PARTITION BY observation_id ORDER BY path,offset) AS copy_rank,
	 FIRST_VALUE(json_remove(event,'$.source_path','$.offset','$.source_workspace','$.provenance','$.project')) OVER(PARTITION BY observation_id ORDER BY path,offset) AS first_semantic,
	 json_group_array(json_object('path',coalesce(json_extract((SELECT state FROM claude_metadata_sources src WHERE src.path=i.path),'$.ReadPath'),path),'aliases',json_extract((SELECT state FROM claude_metadata_sources src WHERE src.path=i.path),'$.Aliases'),'physical_agent','claude','source_workspace',nullif(coalesce(json_extract((SELECT state FROM claude_metadata_sources src WHERE src.path=i.path),'$.Workspace'),json_extract(event,'$.source_workspace')),''))) OVER(PARTITION BY observation_id) AS copy_provenance FROM ` + independentTable + ` i
	 ), operations AS (
	 SELECT c.*,ROW_NUMBER() OVER(PARTITION BY operation_id,session,agent ORDER BY
	 CASE WHEN phase='result' THEN 0 WHEN complete_usage=1 AND phase='stop' THEN 1 WHEN complete_usage=1 THEN 2 ELSE 3 END,complete_usage DESC,stamp DESC,observation_id DESC) AS operation_rank,
	 MAX(phase='result') OVER(PARTITION BY operation_id,session,agent) AS final_observed FROM copies c WHERE copy_rank=1
	 ), evidence AS (` + query + ` UNION ALL
	 SELECT json_set(i.event,'$.source_path',coalesce(json_extract(src.state,'$.ReadPath'),i.path),'$.source_workspace',nullif(coalesce(json_extract(src.state,'$.Workspace'),json_extract(i.event,'$.source_workspace')),''),'$.provenance',json(copy_provenance),'$.accounting_evidence.final_observed',json(CASE WHEN final_observed THEN 'true' ELSE 'false' END)),'{"status":"excluded","cost_usd":null,"known_cost_usd":"0","reasons":["independent-non-additive"],"currency":"USD"}',NULL,CASE WHEN operation_rank=1 THEN i.role ELSE 'diagnostic' END,i.stamp,json_extract(src.state,'$.Stale'),
	 ` + correlationExpr + `,operation_rank<>1
	 FROM operations i JOIN claude_metadata_sources src ON src.path=i.path
	 UNION ALL SELECT json_set(i.event,'$.source_path',coalesce(json_extract(src.state,'$.ReadPath'),i.path),'$.source_workspace',nullif(coalesce(json_extract(src.state,'$.Workspace'),json_extract(i.event,'$.source_workspace')),''),'$.provenance',json(copy_provenance)),'{"status":"excluded","cost_usd":null,"known_cost_usd":"0","reasons":["independent-non-additive"],"currency":"USD"}',NULL,'diagnostic',i.stamp,json_extract(src.state,'$.Stale'),0,1
	 FROM copies i JOIN claude_metadata_sources src ON src.path=i.path WHERE copy_rank>1 AND json_remove(event,'$.source_path','$.offset','$.source_workspace','$.provenance','$.project')<>first_semantic)
	 SELECT event,price,state,role,stamp,stale,correlated,alternative FROM evidence WHERE 1=1`
	} else {
		query = `SELECT event,price,state,role,stamp,stale,correlated,alternative FROM (` + query + `) WHERE 1=1`
	}
	return query, nil
}

func preflightPublished(ctx context.Context, db *sql.DB) bool {
	var n int
	return db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='view' AND name='published_usage'").Scan(&n) == nil && n == 1
}
func preflightUsage(r *inputs, db *sql.DB, s scope) error {
	var n int64
	if err := db.QueryRowContext(r.ctx, "SELECT COALESCE(MAX(length(CAST(value AS BLOB))),0) FROM settings WHERE key='update_state'").Scan(&n); err != nil {
		return fail("invalid-schema")
	}
	if n > maxRecord {
		return fail("bound-exceeded")
	}
	query, err := preflightQuery(r.ctx, db)
	if err != nil {
		return fail("invalid-schema")
	}
	// Count byte lengths, not SQL characters. Event is decoded even when its saved
	// scope is rejected. Price/billing are conservatively admitted for each candidate.
	rows, err := db.QueryContext(r.ctx, "SELECT CASE WHEN length(CAST(event AS BLOB))<=1048576 THEN event ELSE NULL END, COALESCE(length(CAST(event AS BLOB)),0), COALESCE(length(CAST(price AS BLOB)),0), COALESCE(length(CAST(state AS BLOB)),0) FROM ("+query+") LIMIT 100001")
	if err != nil {
		return fail("invalid-schema")
	}
	defer rows.Close()
	for rows.Next() {
		if err := r.row(); err != nil {
			return err
		}
		var raw sql.NullString
		var pn, bn int64
		if err := rows.Scan(&raw, &n, &pn, &bn); err != nil {
			return fail("invalid-schema")
		}
		if n > maxRecord {
			return fail("bound-exceeded")
		}
		var ev spend.Event
		if !raw.Valid || json.Unmarshal([]byte(raw.String), &ev) != nil {
			return fail("invalid-schema")
		}
		if preflightScopeMatches(ev, s) && (pn > maxRecord || bn > maxRecord || n+pn+bn > maxRecord) {
			return fail("bound-exceeded")
		}

	}
	if rows.Err() != nil {
		return fail("invalid-schema")
	}
	return nil
}

// Mirrors spend.usageScopeMatches's purely lexical saved-source authorization.
func preflightScopeMatches(ev spend.Event, s scope) bool {
	expand := func(p string) string {
		if p == "~" {
			home, _ := os.UserHomeDir()
			p = home
		} else if strings.HasPrefix(p, "~/") {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, strings.TrimPrefix(p, "~/"))
		}
		p, _ = filepath.Abs(p)
		return filepath.Clean(p)
	}
	within := func(p string, roots []string) bool {
		for _, root := range roots {
			if root != "" {
				root = expand(root)
				if p == root || strings.HasPrefix(p, strings.TrimRight(root, "/")+"/") {
					return true
				}
			}
		}
		return false
	}
	if stringValue(ev.SourceWorkspace) != "" && within(stringValue(ev.SourceWorkspace), s.LocalScope.WorkspaceRoots) {
		return true
	}
	if len(ev.Provenance) == 0 && within(ev.SourcePath, s.LocalScope.NativeRoots[ev.Agent]) {
		return true
	}
	for _, p := range ev.Provenance {
		agent := p.PhysicalAgent
		if agent == "" {
			agent = ev.Agent
		}
		if stringValue(p.SourceWorkspace) != "" && within(stringValue(p.SourceWorkspace), s.LocalScope.WorkspaceRoots) {
			return true
		}
		if within(p.Path, s.LocalScope.NativeRoots[agent]) {
			return true
		}
		for _, alias := range p.Aliases {
			if within(alias, s.LocalScope.NativeRoots[agent]) {
				return true
			}
		}
	}
	return false
}
