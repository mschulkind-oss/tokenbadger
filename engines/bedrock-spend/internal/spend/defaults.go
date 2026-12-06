package spend

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"time"
)

type AdvanceOptions struct {
	MaxBytes int64
	MaxLines int
	OnTrace  func(TraceEvent)
}
type UpdateState struct {
	Phase                                        string
	Complete                                     bool
	StartedAt, UpdatedAt, LastSuccessAt          *time.Time
	FilesCompleted, FilesPending, BytesCommitted int64
	Diagnostics                                  []Diagnostic
}
type UsageQuery struct {
	NativeRoots     map[string][]string
	ScopeRestricted bool
	From, To        *time.Time
	WorkspaceRoots  []string
}
type UsageRow struct {
	Event         Event
	Price         Price
	EvidenceRole  string
	ClientCostUSD *string
}

func OpenReadOnly(ctx context.Context, database string) (*Engine, error) {
	if database == "" || database == ":memory:" {
		return nil, fmt.Errorf("persisted database required")
	}
	name := (&url.URL{Scheme: "file", Path: expand(database), RawQuery: "mode=ro&_pragma=busy_timeout(30000)"}).String()
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	fail := func(err error) (*Engine, error) { db.Close(); return nil, err }
	var id, version int
	if err = db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id); err != nil {
		return fail(err)
	}
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if id != applicationID || version != schemaVersion {
		return fail(fmt.Errorf("unsupported accounting database"))
	}
	return &Engine{db: db, workers: 1, database: database}, nil
}
func (e *Engine) Advance(ctx context.Context, cfg SourceConfig, opts AdvanceOptions) (UpdateState, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 8 << 20
	}
	if opts.MaxLines <= 0 {
		opts.MaxLines = 10000
	}
	begin := time.Now()
	trace(opts, TraceEvent{Event: "batch.started"})
	stats, err := e.update(ctx, cfg, false, opts)
	state, stateErr := e.CacheState(context.WithoutCancel(ctx))
	traceErr := err
	if traceErr == nil {
		traceErr = stateErr
	}
	trace(opts, TraceEvent{Event: "batch.finished", DurationMS: time.Since(begin).Milliseconds(), Stats: &stats, State: &state, Err: traceErr})
	if err != nil {
		if ctx.Err() == nil && stateErr == nil {
			now := time.Now().UTC()
			state.Phase = "failed"
			state.Complete = false
			state.UpdatedAt = &now
			state.Diagnostics = safeDiagnostics(append(state.Diagnostics, Diagnostic{Code: "update-failed"}))
			saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = e.transaction(saveCtx, func(tx sqlRunner) error { return setting(saveCtx, tx, "update_state", state) })
		}
		return state, err
	}
	return state, stateErr
}
func (e *Engine) CacheState(ctx context.Context) (UpdateState, error) {
	state := UpdateState{Phase: "uninitialized", Diagnostics: []Diagnostic{}}
	var raw string
	err := e.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='update_state'").Scan(&raw)
	if err == sql.ErrNoRows {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	err = decode(raw, &state)
	return state, err
}
func usageRowsQuery(ctx context.Context, db sqlRunner) (string, error) {
	query := `SELECT s.event,p.price,b.state, 'selected-response' AS role,p.stamp AS stamp,0 AS stale,0 AS correlated,0 AS alternative FROM priced_requests p JOIN selected_requests s ON s.id=p.id LEFT JOIN claude_billing_metadata b ON b.request=s.id`
	published := publishedTables(ctx, db)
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

func (e *Engine) VisitUsage(ctx context.Context, q UsageQuery, visit func(UsageRow) error) error {
	if visit == nil {
		return fmt.Errorf("visitor required")
	}
	if q.ScopeRestricted && !hasUsageScope(q) {
		return ctx.Err()
	}
	query, err := usageRowsQuery(ctx, e.db)
	if err != nil {
		return err
	}
	args := []any{}
	if q.From != nil {
		query += " AND stamp>=?"
		args = append(args, q.From.UnixMicro())
	}
	if q.To != nil {
		query += " AND stamp<?"
		args = append(args, q.To.UnixMicro())
	}
	// Scope matching happens on engine-owned saved provenance below. In particular,
	// cached queries never resolve symlinks or stat producer paths.
	query += " ORDER BY stamp,json_extract(event,'$.event_id')"
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = ctx.Err(); err != nil {
			return err
		}
		var event, price string
		var billing sql.NullString
		var role string
		var stamp sql.NullInt64
		var stale, correlated, alternative int
		if err = rows.Scan(&event, &price, &billing, &role, &stamp, &stale, &correlated, &alternative); err != nil {
			return err
		}
		row := UsageRow{EvidenceRole: role}
		if err = decode(event, &row.Event); err != nil {
			return err
		}
		if !usageScopeMatches(row.Event, q) {
			continue
		}
		if err = decode(price, &row.Price); err != nil {
			return err
		}
		if billing.Valid {
			if err = decode(billing.String, &row.Event.BillingMetadata); err != nil {
				return err
			}
		}
		row.ClientCostUSD = row.Event.ClientCostUSD
		if row.Event.Agent == "pi" && row.Event.Kind != "message" && row.EvidenceRole == "selected-response" {
			row.EvidenceRole = "independent-operation"
		}
		if stale != 0 {
			row.Event.Warnings = append(row.Event.Warnings, "stale-source")
		}
		if correlated != 0 {
			if row.EvidenceRole == "independent-operation" {
				row.EvidenceRole = "summary"
			}
			row.Event.Warnings = append(row.Event.Warnings, "exact-provider-session-correlation")
			if row.Event.AccountingEvidence != nil {
				row.Event.AccountingEvidence["exact_correlated"] = true
			}
		}
		if alternative != 0 {
			row.Event.Warnings = append(row.Event.Warnings, "non-selected-observation")
		}
		if row.Event.AccountingEvidence != nil {
			row.Event.AccountingEvidence["selected_operation"] = alternative == 0
			if row.Event.AccountingEvidence["phase"] == "stop" && alternative != 0 && row.Event.AccountingEvidence["final_observed"] == true {
				row.Event.Warnings = append(row.Event.Warnings, "overlapping-stop-fallback")
				row.Event.AccountingEvidence["overlapping_fallback"] = true
			}
			if row.Event.AccountingEvidence["phase"] == "stop" && alternative == 0 && row.Event.AccountingEvidence["final_observed"] != true {
				row.Event.Warnings = append(row.Event.Warnings, "stop-only-partial-coverage")
			}
		}
		if err = visit(row); err != nil {
			return err
		}
	}
	return rows.Err()
}
