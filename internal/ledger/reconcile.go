// Architecture and invariants: docs/reference/usage-ledger.md
package ledger

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/reconcile"
)

// PriceHistoryEntry is one retained pricing derivation for a fact under a catalog revision.
type PriceHistoryEntry struct {
	FactID           int64  `json:"fact_id"`
	CatalogRevision  string `json:"catalog_revision"`
	Priced           bool   `json:"priced"`
	CostPico         int64  `json:"cost_pico"`
	Reason           string `json:"reason,omitempty"`
	RateID           string `json:"rate_id,omitempty"`
	Route            string `json:"route,omitempty"`
	RouteAssumed     bool   `json:"route_assumed,omitempty"`
	DurationInferred bool   `json:"duration_inferred,omitempty"`
	LongContext      bool   `json:"long_context,omitempty"`
	RecordedAtMs     int64  `json:"recorded_at_ms"`
}

// FactPriceHistory returns all retained pricing derivation rows for factID in chronological order.
func (s *Store) FactPriceHistory(ctx context.Context, factID int64) ([]PriceHistoryEntry, error) {
	return factPriceHistoryDB(ctx, s.db, factID)
}

// FactPriceHistory returns all retained pricing derivation rows for factID in chronological order.
func (r *Reader) FactPriceHistory(ctx context.Context, factID int64) ([]PriceHistoryEntry, error) {
	return factPriceHistoryDB(ctx, r.db, factID)
}

func factPriceHistoryDB(ctx context.Context, db *sql.DB, factID int64) ([]PriceHistoryEntry, error) {
	rows, err := db.QueryContext(ctx, `SELECT fact_id, catalog_revision, priced, cost_pico,
		coalesce(reason, ''), coalesce(rate_id, ''), route, route_assumed,
		duration_inferred, long_context, recorded_at_ms
		FROM fact_price_history
		WHERE fact_id = ?
		ORDER BY recorded_at_ms ASC, id ASC`, factID)
	if err != nil {
		return nil, readErr(err)
	}
	defer rows.Close()

	out := make([]PriceHistoryEntry, 0)
	for rows.Next() {
		var e PriceHistoryEntry
		if err := rows.Scan(
			&e.FactID, &e.CatalogRevision, &e.Priced, &e.CostPico,
			&e.Reason, &e.RateID, &e.Route, &e.RouteAssumed,
			&e.DurationInferred, &e.LongContext, &e.RecordedAtMs,
		); err != nil {
			return nil, readErr(err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, readErr(err)
	}
	return out, nil
}

const insertFindingQ = `INSERT INTO reconciliation_findings (
  provider, day, model, reason_class,
  observed_tokens, billed_tokens, token_drift,
  observed_shadow_usd, billed_cost_usd, cost_drift_usd, drift_ratio,
  detail, recorded_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

const upsertNoProviderAPIFindingQ = `INSERT INTO reconciliation_findings (
  provider, day, model, reason_class,
  observed_tokens, billed_tokens, token_drift,
  observed_shadow_usd, billed_cost_usd, cost_drift_usd, drift_ratio,
  detail, recorded_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (provider) WHERE reason_class = 'no_provider_api' DO UPDATE SET
  detail = excluded.detail,
  recorded_at_ms = excluded.recorded_at_ms`

// RecordReconciliationFindings writes reconciliation findings atomically in one transaction.
// Findings with reason_class = 'no_provider_api' are deduplicated to one row per provider.
func (s *Store) RecordReconciliationFindings(ctx context.Context, findings []reconcile.Finding) error {
	if len(findings) == 0 {
		return nil
	}
	nowMS := time.Now().UnixMilli()
	return s.write(ctx, func(tx *sql.Tx) (bool, error) {
		insertStmt, err := tx.PrepareContext(ctx, insertFindingQ)
		if err != nil {
			return false, err
		}
		defer insertStmt.Close()

		upsertNoAPIStmt, err := tx.PrepareContext(ctx, upsertNoProviderAPIFindingQ)
		if err != nil {
			return false, err
		}
		defer upsertNoAPIStmt.Close()

		for _, f := range findings {
			stmt := insertStmt
			if f.ReasonClass == reconcile.ReasonNoProviderAPI {
				stmt = upsertNoAPIStmt
			}
			if _, err := stmt.ExecContext(ctx,
				f.Provider, f.Day, f.Model, string(f.ReasonClass),
				nullInt64Arg(f.ObservedTokens), nullInt64Arg(f.BilledTokens), nullInt64Arg(f.TokenDrift),
				nullFloat64Arg(f.ObservedShadowUSD), nullFloat64Arg(f.BilledCostUSD), nullFloat64Arg(f.CostDriftUSD), nullFloat64Arg(f.DriftRatio),
				f.Detail, nowMS,
			); err != nil {
				return false, err
			}
		}
		_, err = bumpGeneration(ctx, tx)
		return true, err
	})
}

// ReconciliationFindings queries persisted reconciliation findings read-only.
func (s *Store) ReconciliationFindings(ctx context.Context) ([]reconcile.Finding, error) {
	return reconciliationFindingsDB(ctx, s.db)
}

// ReconciliationFindings queries persisted reconciliation findings read-only.
func (r *Reader) ReconciliationFindings(ctx context.Context) ([]reconcile.Finding, error) {
	return reconciliationFindingsDB(ctx, r.db)
}

func reconciliationFindingsDB(ctx context.Context, db *sql.DB) ([]reconcile.Finding, error) {
	rows, err := db.QueryContext(ctx, `SELECT
		provider, day, model, reason_class,
		observed_tokens, billed_tokens, token_drift,
		observed_shadow_usd, billed_cost_usd, cost_drift_usd, drift_ratio,
		detail
		FROM reconciliation_findings
		ORDER BY provider ASC, day ASC, model ASC, reason_class ASC, id ASC`)
	if err != nil {
		return nil, readErr(err)
	}
	defer rows.Close()

	out := make([]reconcile.Finding, 0)
	for rows.Next() {
		var f reconcile.Finding
		var reason string
		var obsTok, billTok, tokDrift sql.NullInt64
		var obsCost, billCost, costDrift, driftRatio sql.NullFloat64
		if err := rows.Scan(
			&f.Provider, &f.Day, &f.Model, &reason,
			&obsTok, &billTok, &tokDrift,
			&obsCost, &billCost, &costDrift, &driftRatio,
			&f.Detail,
		); err != nil {
			return nil, readErr(err)
		}
		f.ReasonClass = reconcile.ReasonClass(reason)
		f.ObservedTokens = scanNullInt64(obsTok)
		f.BilledTokens = scanNullInt64(billTok)
		f.TokenDrift = scanNullInt64(tokDrift)
		f.ObservedShadowUSD = scanNullFloat64(obsCost)
		f.BilledCostUSD = scanNullFloat64(billCost)
		f.CostDriftUSD = scanNullFloat64(costDrift)
		f.DriftRatio = scanNullFloat64(driftRatio)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, readErr(err)
	}
	return out, nil
}

func nullInt64Arg(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func nullFloat64Arg(v *float64) sql.NullFloat64 {
	if v == nil {
		return sql.NullFloat64{}
	}
	return sql.NullFloat64{Float64: *v, Valid: true}
}

func scanNullInt64(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	x := v.Int64
	return &x
}

func scanNullFloat64(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	x := v.Float64
	return &x
}

// ObservedBuckets aggregates dated facts by (provider, UTC day, model) for reconciliation.
func (s *Store) ObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error) {
	return observedBucketsDB(ctx, s.db)
}

// ObservedBuckets aggregates dated facts by (provider, UTC day, model) for reconciliation.
func (r *Reader) ObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error) {
	return observedBucketsDB(ctx, r.db)
}

func observedBucketsDB(ctx context.Context, db *sql.DB) ([]reconcile.ObservedBucket, error) {
	rows, err := db.QueryContext(ctx, `SELECT
		CASE
			WHEN bedrock = 1 THEN 'bedrock'
			WHEN other_provider NOT IN ('', '?') THEN lower(other_provider)
			ELSE harness
		END AS provider,
		strftime('%Y-%m-%d', at_ms / 1000, 'unixepoch') AS day,
		model,
		sum(coalesce(input, 0) + coalesce(output, 0) + coalesce(cache_read, 0) + coalesce(cw5m, 0) + coalesce(cw1h, 0) + CASE WHEN cw5m IS NULL AND cw1h IS NULL THEN coalesce(cw_unsplit, 0) ELSE 0 END) AS tokens,
		count(CASE WHEN input IS NOT NULL OR output IS NOT NULL OR cache_read IS NOT NULL OR cw5m IS NOT NULL OR cw1h IS NOT NULL OR cw_unsplit IS NOT NULL THEN 1 END) AS token_rows,
		sum(CASE WHEN priced = 1 THEN cost_pico ELSE 0 END) AS cost_pico,
		sum(CASE WHEN priced = 1 THEN 1 ELSE 0 END) AS priced_rows,
		sum(CASE WHEN priced = 0 THEN 1 ELSE 0 END) AS unpriced_rows
		FROM facts
		WHERE at_ms IS NOT NULL
		GROUP BY provider, day, model
		ORDER BY provider ASC, day ASC, model ASC`)
	if err != nil {
		return nil, readErr(err)
	}
	defer rows.Close()

	out := make([]reconcile.ObservedBucket, 0)
	for rows.Next() {
		var prov, day, model string
		var tokens, tokenRows, costPico, pricedRows, unpricedRows int64
		if err := rows.Scan(&prov, &day, &model, &tokens, &tokenRows, &costPico, &pricedRows, &unpricedRows); err != nil {
			return nil, readErr(err)
		}
		prov = strings.TrimSpace(prov)
		if prov == "" {
			continue
		}
		b := reconcile.ObservedBucket{
			Provider: prov,
			Day:      day,
			Model:    model,
		}
		if tokenRows > 0 {
			t := tokens
			b.Tokens = &t
		}
		if pricedRows > 0 && unpricedRows == 0 {
			usd := float64(costPico) / 1e12
			b.ShadowCostUSD = &usd
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, readErr(err)
	}
	return out, nil
}

// WireObservedBuckets aggregates host eBPF wire_events by (provider, UTC day, model)
// for 3-stream reconciliation alongside ObservedBuckets (session history) and provider billing.
func (s *Store) WireObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error) {
	return wireObservedBucketsDB(ctx, s.db)
}

// WireObservedBuckets aggregates host eBPF wire_events by (provider, UTC day, model).
func (r *Reader) WireObservedBuckets(ctx context.Context) ([]reconcile.ObservedBucket, error) {
	return wireObservedBucketsDB(ctx, r.db)
}

func wireObservedBucketsDB(ctx context.Context, db *sql.DB) ([]reconcile.ObservedBucket, error) {
	// OpenAI/Gemini/MAI wire payloads report prompt_tokens inclusive of cached_tokens;
	// Anthropic/Claude and Bedrock Converse report non-cached input tokens separately.
	rows, err := db.QueryContext(ctx, `SELECT
		lower(provider) AS provider,
		strftime('%Y-%m-%d', at_ms / 1000, 'unixepoch') AS day,
		model,
		sum(
			CASE
				WHEN lower(model) LIKE '%claude%' OR lower(provider) IN ('anthropic', 'bedrock')
					THEN coalesce(input_tokens, 0) + coalesce(cache_read_tokens, 0)
				ELSE max(coalesce(input_tokens, 0), coalesce(cache_read_tokens, 0))
			END
			+ coalesce(output_tokens, 0)
			+ coalesce(cache_write_tokens, 0)
		) AS tokens,
		count(*) AS rows,
		sum(CASE WHEN priced = 1 THEN cost_pico ELSE 0 END) AS cost_pico,
		sum(CASE WHEN priced = 1 THEN 1 ELSE 0 END) AS priced_rows,
		sum(CASE WHEN priced = 0 THEN 1 ELSE 0 END) AS unpriced_rows
		FROM wire_events
		WHERE at_ms > 0 AND (http_status IS NULL OR http_status < 400)
		GROUP BY lower(provider), day, model
		ORDER BY lower(provider) ASC, day ASC, model ASC`)
	if err != nil {
		return nil, readErr(err)
	}
	defer rows.Close()

	out := make([]reconcile.ObservedBucket, 0)
	for rows.Next() {
		var prov, day, model string
		var tokens, count, costPico, pricedRows, unpricedRows int64
		if err := rows.Scan(&prov, &day, &model, &tokens, &count, &costPico, &pricedRows, &unpricedRows); err != nil {
			return nil, readErr(err)
		}
		prov = strings.TrimSpace(prov)
		if prov == "" {
			continue
		}
		b := reconcile.ObservedBucket{
			Provider: prov,
			Day:      day,
			Model:    model,
		}
		if count > 0 {
			t := tokens
			b.Tokens = &t
		}
		if pricedRows > 0 && unpricedRows == 0 {
			usd := float64(costPico) / 1e12
			b.ShadowCostUSD = &usd
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, readErr(err)
	}
	return out, nil
}
