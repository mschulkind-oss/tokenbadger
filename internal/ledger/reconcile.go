package ledger

import (
	"context"
	"database/sql"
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
