// Architecture and invariants: docs/reference/usage-ledger.md
package ledger

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const BundleVersion = 1

// ExportOptions configures a portable ledger bundle export.
type ExportOptions struct {
	Since time.Time        // zero exports all history; non-zero exports facts/requests at or after Since
	Now   func() time.Time // optional clock for exportedAt; defaults to time.Now
}

// ExportStats summarizes what was written to an exported bundle.
type ExportStats struct {
	Runs     int64 `json:"runs"`
	Facts    int64 `json:"facts"`
	Requests int64 `json:"requests"`
}

// RunKey is the stable natural key of a run across machines.
type RunKey struct {
	Harness   string `json:"harness"`
	SessionID string `json:"sessionId"`
	AgentID   string `json:"agentId"`
}

// FactKey is the stable natural key of a fact across machines.
type FactKey struct {
	Harness    string `json:"harness"`
	ResponseID string `json:"responseId"`
}

// BundleHeader is the first line of an exported JSONL bundle.
type BundleHeader struct {
	Kind          string     `json:"kind"`
	BundleVersion int        `json:"bundleVersion"`
	LedgerSchema  int        `json:"ledgerSchema"`
	ExportedAt    time.Time  `json:"exportedAt"`
	Since         *time.Time `json:"since,omitempty"`
}

// BundleRun is a portable, metadata-only representation of a runs row.
type BundleRun struct {
	Kind            string  `json:"kind"`
	Harness         string  `json:"harness"`
	SessionID       string  `json:"sessionId"`
	AgentID         string  `json:"agentId"`
	Role            string  `json:"role"`
	Workspace       string  `json:"workspace"`
	ParentRunKey    *RunKey `json:"parentRunKey,omitempty"`
	LinkEvidence    *string `json:"linkEvidence,omitempty"`
	ParentRef       *string `json:"parentRef,omitempty"`
	LaunchToolUseID *string `json:"launchToolUseId,omitempty"`
	RequestedAlias  *string `json:"requestedAlias,omitempty"`
	AgentType       *string `json:"agentType,omitempty"`
	RequestedEffort *string `json:"requestedEffort,omitempty"`
	ResolvedModel   *string `json:"resolvedModel,omitempty"`
	Depth           *int64  `json:"depth,omitempty"`
	HasRequest      bool    `json:"hasRequest,omitempty"`
}

// BundleClaim is a portable representation of a response_claims row.
type BundleClaim struct {
	RunKey  RunKey `json:"runKey"`
	FirstMs *int64 `json:"firstMs,omitempty"`
	Session string `json:"session"`
}

// BundleFact is a portable, metadata-only representation of a facts row and its claims.
type BundleFact struct {
	Kind             string        `json:"kind"`
	Harness          string        `json:"harness"`
	ResponseID       string        `json:"responseId"`
	RunKey           RunKey        `json:"runKey"`
	Workspace        string        `json:"workspace"`
	Role             string        `json:"role"`
	AtMs             *int64        `json:"atMs,omitempty"`
	Model            string        `json:"model"`
	WireModel        string        `json:"wireModel,omitempty"`
	Tier             string        `json:"tier,omitempty"`
	ModelTerminal    bool          `json:"modelTerminal,omitempty"`
	ModelAtMs        *int64        `json:"modelAtMs,omitempty"`
	Bedrock          bool          `json:"bedrock,omitempty"`
	Terminal         bool          `json:"terminal,omitempty"`
	Input            *int64        `json:"input,omitempty"`
	Output           *int64        `json:"output,omitempty"`
	CacheRead        *int64        `json:"cacheRead,omitempty"`
	CW5m             *int64        `json:"cw5m,omitempty"`
	CW1h             *int64        `json:"cw1h,omitempty"`
	CWUnsplit        *int64        `json:"cwUnsplit,omitempty"`
	Priced           bool          `json:"priced"`
	CostPico         int64         `json:"costPico"`
	Reason           *string       `json:"reason,omitempty"`
	RateID           *string       `json:"rateId,omitempty"`
	CatalogRevision  string        `json:"catalogRevision"`
	Route            string        `json:"route,omitempty"`
	RouteAssumed     bool          `json:"routeAssumed,omitempty"`
	DurationInferred bool          `json:"durationInferred,omitempty"`
	LongContext      bool          `json:"longContext,omitempty"`
	UnknownCounter   bool          `json:"unknownCounter,omitempty"`
	Claims           int64         `json:"claims"`
	Channel          string        `json:"channel"`
	RequestNamed     bool          `json:"requestNamed,omitempty"`
	OtherProvider    string        `json:"otherProvider,omitempty"`
	ModelInferred    bool          `json:"modelInferred,omitempty"`
	ResponseKind     string        `json:"responseKind,omitempty"`
	ResponseClaims   []BundleClaim `json:"responseClaims,omitempty"`
}

// BundleRequest is a portable, metadata-only representation of a requests row.
type BundleRequest struct {
	Kind            string   `json:"kind"`
	Harness         string   `json:"harness"`
	RequestID       string   `json:"requestId"`
	FactKey         *FactKey `json:"factKey,omitempty"`
	Twin            bool     `json:"twin,omitempty"`
	Recorded        bool     `json:"recorded,omitempty"`
	QuerySource     string   `json:"querySource,omitempty"`
	Session         string   `json:"session,omitempty"`
	AtMs            *int64   `json:"atMs,omitempty"`
	Model           string   `json:"model,omitempty"`
	WireModel       string   `json:"wireModel,omitempty"`
	Bedrock         bool     `json:"bedrock,omitempty"`
	RInput          *int64   `json:"rInput,omitempty"`
	ROutput         *int64   `json:"rOutput,omitempty"`
	RCacheRead      *int64   `json:"rCacheRead,omitempty"`
	RCacheWrite     *int64   `json:"rCacheWrite,omitempty"`
	TInput          *int64   `json:"tInput,omitempty"`
	TOutput         *int64   `json:"tOutput,omitempty"`
	TCacheRead      *int64   `json:"tCacheRead,omitempty"`
	TCW5m           *int64   `json:"tCw5m,omitempty"`
	TCW1h           *int64   `json:"tCw1h,omitempty"`
	TCWUnsplit      *int64   `json:"tCwUnsplit,omitempty"`
	TTerminal       bool     `json:"tTerminal,omitempty"`
	TokenMismatch   bool     `json:"tokenMismatch,omitempty"`
	ChannelMismatch bool     `json:"channelMismatch,omitempty"`
	ByTokens        bool     `json:"byTokens,omitempty"`
	Held            bool     `json:"held,omitempty"`
	Ambiguous       bool     `json:"ambiguous,omitempty"`
	IDConflict      bool     `json:"idConflict,omitempty"`
}

// Export writes a portable metadata-only JSONL bundle of runs, facts, claims, and requests.
func (r *Reader) Export(ctx context.Context, w io.Writer, opts ExportOptions) (ExportStats, error) {
	return exportDB(ctx, r.db, w, opts)
}

// Export writes a portable metadata-only JSONL bundle of runs, facts, claims, and requests.
func (s *Store) Export(ctx context.Context, w io.Writer, opts ExportOptions) (ExportStats, error) {
	return exportDB(ctx, s.db, w, opts)
}

type exportedRunRow struct {
	id              int64
	key             RunKey
	role            string
	workspace       string
	parentRunID     sql.NullInt64
	linkEvidence    sql.NullString
	parentRef       sql.NullString
	launchToolUseID sql.NullString
	requestedAlias  sql.NullString
	agentType       sql.NullString
	requestedEffort sql.NullString
	resolvedModel   sql.NullString
	depth           sql.NullInt64
	hasRequest      bool
}

func nullStrPtr(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	v := s.String
	return &v
}

func nullIntPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func exportDB(ctx context.Context, db *sql.DB, w io.Writer, opts ExportOptions) (ExportStats, error) {
	var stats ExportStats
	if w == nil {
		return stats, errors.New("ledger export: nil writer")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()

	bw := bufio.NewWriter(w)
	writeLine := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := bw.Write(b); err != nil {
			return err
		}
		return bw.WriteByte('\n')
	}

	var sincePtr *time.Time
	hasSince := !opts.Since.IsZero()
	var sinceMs int64
	if hasSince {
		t := opts.Since.UTC()
		sincePtr = &t
		sinceMs = t.UnixMilli()
	}

	if err := writeLine(BundleHeader{
		Kind:          "header",
		BundleVersion: BundleVersion,
		LedgerSchema:  SchemaVersion,
		ExportedAt:    now().UTC(),
		Since:         sincePtr,
	}); err != nil {
		return stats, err
	}

	// Load all runs keyed by id so we can resolve parentRunKey and owning runKey.
	runRows := map[int64]exportedRunRow{}
	var runOrder []int64
	rs, err := tx.QueryContext(ctx, `SELECT id, harness, session_id, agent_id, role, workspace, parent_run_id,
	  link_evidence, parent_ref, launch_tool_use_id, requested_alias, agent_type, requested_effort,
	  resolved_model, depth, has_request FROM runs ORDER BY id`)
	if err != nil {
		return stats, err
	}
	for rs.Next() {
		var r exportedRunRow
		if err := rs.Scan(&r.id, &r.key.Harness, &r.key.SessionID, &r.key.AgentID, &r.role, &r.workspace,
			&r.parentRunID, &r.linkEvidence, &r.parentRef, &r.launchToolUseID, &r.requestedAlias,
			&r.agentType, &r.requestedEffort, &r.resolvedModel, &r.depth, &r.hasRequest); err != nil {
			rs.Close()
			return stats, err
		}
		runRows[r.id] = r
		runOrder = append(runOrder, r.id)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return stats, err
	}

	// Query facts (filtered by sinceMs if set). A schema 13 ledger has no response_kind column and is
	// still readable; export its facts with an empty kind, matching what its stored rows mean.
	hasResponseKind, err := tableHasColumn(ctx, tx, "facts", "response_kind")
	if err != nil {
		return stats, err
	}
	responseKindCol := "''"
	if hasResponseKind {
		responseKindCol = "response_kind"
	}
	factQuery := `SELECT id, harness, response_id, run_id, workspace, role, at_ms, model, wire_model, tier,
	  model_terminal, model_at_ms, bedrock, terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit,
	  priced, cost_pico, reason, rate_id, catalog_revision, route, route_assumed, duration_inferred,
	  long_context, unknown_counter, claims, channel, request_named, other_provider, model_inferred, ` + responseKindCol + `
	  FROM facts`
	var factArgs []any
	if hasSince {
		factQuery += ` WHERE at_ms IS NOT NULL AND at_ms >= ?`
		factArgs = append(factArgs, sinceMs)
	}
	factQuery += ` ORDER BY id`

	frs, err := tx.QueryContext(ctx, factQuery, factArgs...)
	if err != nil {
		return stats, err
	}
	type exportedFact struct {
		id int64
		bf BundleFact
	}
	var facts []exportedFact
	factKeyByID := map[int64]FactKey{}
	neededRuns := map[int64]bool{}
	for frs.Next() {
		var (
			id, runID                   int64
			atMs, matMs                 sql.NullInt64
			in, out, cr, cw5, cw1, cwUn sql.NullInt64
			reason, rateID              sql.NullString
			bf                          BundleFact
		)
		bf.Kind = "fact"
		if err := frs.Scan(&id, &bf.Harness, &bf.ResponseID, &runID, &bf.Workspace, &bf.Role, &atMs,
			&bf.Model, &bf.WireModel, &bf.Tier, &bf.ModelTerminal, &matMs, &bf.Bedrock, &bf.Terminal,
			&in, &out, &cr, &cw5, &cw1, &cwUn, &bf.Priced, &bf.CostPico, &reason, &rateID,
			&bf.CatalogRevision, &bf.Route, &bf.RouteAssumed, &bf.DurationInferred, &bf.LongContext,
			&bf.UnknownCounter, &bf.Claims, &bf.Channel, &bf.RequestNamed, &bf.OtherProvider,
			&bf.ModelInferred, &bf.ResponseKind); err != nil {
			frs.Close()
			return stats, err
		}
		bf.RunKey = runRows[runID].key
		bf.AtMs = nullIntPtr(atMs)
		bf.ModelAtMs = nullIntPtr(matMs)
		bf.Input = nullIntPtr(in)
		bf.Output = nullIntPtr(out)
		bf.CacheRead = nullIntPtr(cr)
		bf.CW5m = nullIntPtr(cw5)
		bf.CW1h = nullIntPtr(cw1)
		bf.CWUnsplit = nullIntPtr(cwUn)
		bf.Reason = nullStrPtr(reason)
		bf.RateID = nullStrPtr(rateID)
		facts = append(facts, exportedFact{id: id, bf: bf})
		factKeyByID[id] = FactKey{Harness: bf.Harness, ResponseID: bf.ResponseID}
		neededRuns[runID] = true
	}
	frs.Close()
	if err := frs.Err(); err != nil {
		return stats, err
	}

	// Load response_claims for exported facts.
	claimsByFact := map[int64][]BundleClaim{}
	if len(facts) > 0 {
		crs, err := tx.QueryContext(ctx, `SELECT fact_id, run_id, first_ms, session FROM response_claims ORDER BY fact_id, run_id`)
		if err != nil {
			return stats, err
		}
		for crs.Next() {
			var factID, runID int64
			var firstMs sql.NullInt64
			var session string
			if err := crs.Scan(&factID, &runID, &firstMs, &session); err != nil {
				crs.Close()
				return stats, err
			}
			if _, ok := factKeyByID[factID]; !ok {
				continue
			}
			neededRuns[runID] = true
			claimsByFact[factID] = append(claimsByFact[factID], BundleClaim{
				RunKey:  runRows[runID].key,
				FirstMs: nullIntPtr(firstMs),
				Session: session,
			})
		}
		crs.Close()
		if err := crs.Err(); err != nil {
			return stats, err
		}
	}

	// Determine runs to emit: all runs if !hasSince, or neededRuns + ancestors if hasSince.
	emitRun := map[int64]bool{}
	if !hasSince {
		for _, id := range runOrder {
			emitRun[id] = true
		}
	} else {
		for id := range neededRuns {
			cur := id
			for cur != 0 && !emitRun[cur] {
				emitRun[cur] = true
				r, ok := runRows[cur]
				if !ok || !r.parentRunID.Valid {
					break
				}
				cur = r.parentRunID.Int64
			}
		}
	}

	// Emit runs.
	for _, id := range runOrder {
		if !emitRun[id] {
			continue
		}
		r := runRows[id]
		var parentKey *RunKey
		if r.parentRunID.Valid {
			if pr, ok := runRows[r.parentRunID.Int64]; ok {
				pk := pr.key
				parentKey = &pk
			}
		}
		if err := writeLine(BundleRun{
			Kind:            "run",
			Harness:         r.key.Harness,
			SessionID:       r.key.SessionID,
			AgentID:         r.key.AgentID,
			Role:            r.role,
			Workspace:       r.workspace,
			ParentRunKey:    parentKey,
			LinkEvidence:    nullStrPtr(r.linkEvidence),
			ParentRef:       nullStrPtr(r.parentRef),
			LaunchToolUseID: nullStrPtr(r.launchToolUseID),
			RequestedAlias:  nullStrPtr(r.requestedAlias),
			AgentType:       nullStrPtr(r.agentType),
			RequestedEffort: nullStrPtr(r.requestedEffort),
			ResolvedModel:   nullStrPtr(r.resolvedModel),
			Depth:           nullIntPtr(r.depth),
			HasRequest:      r.hasRequest,
		}); err != nil {
			return stats, err
		}
		stats.Runs++
	}

	// Emit facts.
	for i := range facts {
		facts[i].bf.ResponseClaims = claimsByFact[facts[i].id]
		if err := writeLine(facts[i].bf); err != nil {
			return stats, err
		}
		stats.Facts++
	}

	// Emit requests.
	qrs, err := tx.QueryContext(ctx, `SELECT harness, request_id, fact_id, twin, recorded, query_source, session,
	  at_ms, model, wire_model, bedrock, r_input, r_output, r_cache_read, r_cache_write, t_input, t_output,
	  t_cache_read, t_cw5m, t_cw1h, t_cw_unsplit, t_terminal, token_mismatch, channel_mismatch, by_tokens,
	  held, ambiguous, id_conflict FROM requests ORDER BY harness, request_id`)
	if err != nil {
		return stats, err
	}
	for qrs.Next() {
		var (
			factID                                                   sql.NullInt64
			atMs, rIn, rOut, rCR, rCW, tIn, tOut, tCR, tW5, tW1, tUn sql.NullInt64
			br                                                       BundleRequest
		)
		br.Kind = "request"
		if err := qrs.Scan(&br.Harness, &br.RequestID, &factID, &br.Twin, &br.Recorded, &br.QuerySource,
			&br.Session, &atMs, &br.Model, &br.WireModel, &br.Bedrock, &rIn, &rOut, &rCR, &rCW,
			&tIn, &tOut, &tCR, &tW5, &tW1, &tUn, &br.TTerminal, &br.TokenMismatch, &br.ChannelMismatch,
			&br.ByTokens, &br.Held, &br.Ambiguous, &br.IDConflict); err != nil {
			qrs.Close()
			return stats, err
		}
		if factID.Valid {
			fk, ok := factKeyByID[factID.Int64]
			if !ok {
				// Fact was filtered out by --since.
				continue
			}
			br.FactKey = &fk
		} else if hasSince && (!atMs.Valid || atMs.Int64 < sinceMs) {
			continue
		}
		br.AtMs = nullIntPtr(atMs)
		br.RInput = nullIntPtr(rIn)
		br.ROutput = nullIntPtr(rOut)
		br.RCacheRead = nullIntPtr(rCR)
		br.RCacheWrite = nullIntPtr(rCW)
		br.TInput = nullIntPtr(tIn)
		br.TOutput = nullIntPtr(tOut)
		br.TCacheRead = nullIntPtr(tCR)
		br.TCW5m = nullIntPtr(tW5)
		br.TCW1h = nullIntPtr(tW1)
		br.TCWUnsplit = nullIntPtr(tUn)
		if err := writeLine(br); err != nil {
			qrs.Close()
			return stats, err
		}
		stats.Requests++
	}
	qrs.Close()
	if err := qrs.Err(); err != nil {
		return stats, err
	}

	if err := bw.Flush(); err != nil {
		return stats, err
	}
	return stats, nil
}
