package ledger

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// MergeOptions configures merging a portable JSONL bundle into a Store.
type MergeOptions struct {
	DryRun      bool
	OnExtraLine func(kind string, raw []byte) error // called for non-ledger lines (e.g. "quota")
}

// MergeStats summarizes what MergeBundle did (or would do in DryRun).
type MergeStats struct {
	RunsInserted     int64 `json:"runsInserted"`
	RunsUpdated      int64 `json:"runsUpdated"`
	RunsSkipped      int64 `json:"runsSkipped"`
	FactsInserted    int64 `json:"factsInserted"`
	FactsUpdated     int64 `json:"factsUpdated"`
	FactsSkipped     int64 `json:"factsSkipped"`
	RequestsMerged   int64 `json:"requestsMerged"`
	GenerationBefore int64 `json:"generationBefore"`
	GenerationAfter  int64 `json:"generationAfter"`
}

func (m MergeStats) changed() bool {
	return m.RunsInserted > 0 || m.RunsUpdated > 0 ||
		m.FactsInserted > 0 || m.FactsUpdated > 0 ||
		m.RequestsMerged > 0
}

// MergeBundle idempotently merges a portable JSONL bundle into the ledger.
// Overlapping runs, facts, claims, and requests are deduplicated by their natural keys.
func (s *Store) MergeBundle(ctx context.Context, r io.Reader, opts MergeOptions) (MergeStats, error) {
	var stats MergeStats
	if r == nil {
		return stats, errors.New("ledger merge: nil reader")
	}

	var (
		runs     []BundleRun
		facts    []BundleFact
		requests []BundleRequest
	)

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var env struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
		}
		switch env.Kind {
		case "header":
			var h BundleHeader
			if err := json.Unmarshal([]byte(line), &h); err != nil {
				return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
			}
			if h.BundleVersion <= 0 || h.BundleVersion > BundleVersion {
				return stats, fmt.Errorf("ledger merge: unsupported bundle version %d", h.BundleVersion)
			}
		case "run":
			var br BundleRun
			if err := json.Unmarshal([]byte(line), &br); err != nil {
				return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
			}
			runs = append(runs, br)
		case "fact":
			var bf BundleFact
			if err := json.Unmarshal([]byte(line), &bf); err != nil {
				return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
			}
			facts = append(facts, bf)
		case "request":
			var bq BundleRequest
			if err := json.Unmarshal([]byte(line), &bq); err != nil {
				return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
			}
			requests = append(requests, bq)
		case "quota":
			if opts.OnExtraLine != nil {
				if err := opts.OnExtraLine(env.Kind, []byte(line)); err != nil {
					return stats, fmt.Errorf("ledger merge: line %d: %w", lineNum, err)
				}
			}
		default:
			return stats, fmt.Errorf("ledger merge: line %d: unknown record kind %q", lineNum, env.Kind)
		}
	}
	if err := sc.Err(); err != nil {
		return stats, fmt.Errorf("ledger merge: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, writeErr(err)
	}
	defer tx.Rollback()

	if err := tx.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&stats.GenerationBefore); err != nil {
		return stats, writeErr(err)
	}
	stats.GenerationAfter = stats.GenerationBefore

	runIDByKey := map[RunKey]int64{}
	runModified := map[int64]bool{}

	for _, br := range runs {
		key := RunKey{Harness: br.Harness, SessionID: br.SessionID, AgentID: br.AgentID}
		var (
			id              int64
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
		)
		err := tx.QueryRowContext(ctx, `SELECT id, parent_run_id, link_evidence, parent_ref, launch_tool_use_id,
		  requested_alias, agent_type, requested_effort, resolved_model, depth, has_request
		  FROM runs WHERE harness = ? AND session_id = ? AND agent_id = ?`,
			br.Harness, br.SessionID, br.AgentID).Scan(&id, &parentRunID, &linkEvidence, &parentRef,
			&launchToolUseID, &requestedAlias, &agentType, &requestedEffort, &resolvedModel, &depth, &hasRequest)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `INSERT INTO runs (harness, session_id, agent_id, role, workspace,
			  link_evidence, parent_ref, launch_tool_use_id, requested_alias, agent_type, requested_effort,
			  resolved_model, depth, has_request) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
				br.Harness, br.SessionID, br.AgentID, br.Role, br.Workspace,
				strPtrArg(br.LinkEvidence), strPtrArg(br.ParentRef), strPtrArg(br.LaunchToolUseID),
				strPtrArg(br.RequestedAlias), strPtrArg(br.AgentType), strPtrArg(br.RequestedEffort),
				strPtrArg(br.ResolvedModel), intPtrArg(br.Depth), b2i(br.HasRequest)).Scan(&id)
			if err != nil {
				return stats, writeErr(err)
			}
			runIDByKey[key] = id
			runModified[id] = true
			stats.RunsInserted++
			continue
		}
		if err != nil {
			return stats, writeErr(err)
		}
		runIDByKey[key] = id

		updated := false
		if !linkEvidence.Valid && br.LinkEvidence != nil {
			linkEvidence = sql.NullString{String: *br.LinkEvidence, Valid: true}
			updated = true
		}
		if !parentRef.Valid && br.ParentRef != nil {
			parentRef = sql.NullString{String: *br.ParentRef, Valid: true}
			updated = true
		}
		if !launchToolUseID.Valid && br.LaunchToolUseID != nil {
			launchToolUseID = sql.NullString{String: *br.LaunchToolUseID, Valid: true}
			updated = true
		}
		if !requestedAlias.Valid && br.RequestedAlias != nil {
			requestedAlias = sql.NullString{String: *br.RequestedAlias, Valid: true}
			updated = true
		}
		if !agentType.Valid && br.AgentType != nil {
			agentType = sql.NullString{String: *br.AgentType, Valid: true}
			updated = true
		}
		if !requestedEffort.Valid && br.RequestedEffort != nil {
			requestedEffort = sql.NullString{String: *br.RequestedEffort, Valid: true}
			updated = true
		}
		if !resolvedModel.Valid && br.ResolvedModel != nil {
			resolvedModel = sql.NullString{String: *br.ResolvedModel, Valid: true}
			updated = true
		}
		if !depth.Valid && br.Depth != nil {
			depth = sql.NullInt64{Int64: *br.Depth, Valid: true}
			updated = true
		}
		if !hasRequest && br.HasRequest {
			hasRequest = true
			updated = true
		}
		if updated {
			if _, err := tx.ExecContext(ctx, `UPDATE runs SET link_evidence = ?, parent_ref = ?, launch_tool_use_id = ?,
			  requested_alias = ?, agent_type = ?, requested_effort = ?, resolved_model = ?, depth = ?, has_request = ?
			  WHERE id = ?`,
				linkEvidence, parentRef, launchToolUseID, requestedAlias, agentType, requestedEffort,
				resolvedModel, depth, b2i(hasRequest), id); err != nil {
				return stats, writeErr(err)
			}
			runModified[id] = true
			stats.RunsUpdated++
		} else {
			stats.RunsSkipped++
		}
	}

	// Second pass: resolve parent_run_id where missing.
	for _, br := range runs {
		if br.ParentRunKey == nil {
			continue
		}
		key := RunKey{Harness: br.Harness, SessionID: br.SessionID, AgentID: br.AgentID}
		id := runIDByKey[key]
		parentID, ok := runIDByKey[*br.ParentRunKey]
		if !ok {
			var pid int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE harness = ? AND session_id = ? AND agent_id = ?`,
				br.ParentRunKey.Harness, br.ParentRunKey.SessionID, br.ParentRunKey.AgentID).Scan(&pid)
			if err == nil {
				parentID = pid
				runIDByKey[*br.ParentRunKey] = pid
				ok = true
			} else if !errors.Is(err, sql.ErrNoRows) {
				return stats, writeErr(err)
			}
		}
		if !ok {
			continue
		}
		res, err := tx.ExecContext(ctx, `UPDATE runs SET parent_run_id = ? WHERE id = ? AND parent_run_id IS NULL`, parentID, id)
		if err != nil {
			return stats, writeErr(err)
		}
		if n, _ := res.RowsAffected(); n > 0 && !runModified[id] {
			runModified[id] = true
			stats.RunsUpdated++
			if stats.RunsSkipped > 0 {
				stats.RunsSkipped--
			}
		}
	}

	a := newApplier(ctx, tx, s.cat, nil)
	defer a.close()

	ensureRun := func(key RunKey, workspace, role string) (int64, error) {
		if id, ok := runIDByKey[key]; ok {
			return id, nil
		}
		var id int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE harness = ? AND session_id = ? AND agent_id = ?`,
			key.Harness, key.SessionID, key.AgentID).Scan(&id)
		if err == nil {
			runIDByKey[key] = id
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		if role != "main" && role != "subagent" {
			if key.AgentID != "" {
				role = "subagent"
			} else {
				role = "main"
			}
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO runs (harness, session_id, agent_id, role, workspace)
		  VALUES (?, ?, ?, ?, ?) RETURNING id`,
			key.Harness, key.SessionID, key.AgentID, role, workspace).Scan(&id)
		if err != nil {
			return 0, err
		}
		runIDByKey[key] = id
		return id, nil
	}

	skipBackgroundFacts := map[FactKey]bool{}
	for _, bq := range requests {
		if bq.Twin || bq.FactKey == nil || !strings.HasPrefix(bq.FactKey.ResponseID, BackgroundPrefix) {
			continue
		}
		var twinned int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM requests WHERE harness = ? AND request_id = ? AND twin = 1 AND fact_id IS NOT NULL`,
			bq.Harness, bq.RequestID).Scan(&twinned)
		if err == nil {
			skipBackgroundFacts[*bq.FactKey] = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return stats, writeErr(err)
		}
	}

	for _, bf := range facts {
		if _, err := ensureRun(bf.RunKey, bf.Workspace, bf.Role); err != nil {
			return stats, writeErr(err)
		}
		incomingClaims := bf.ResponseClaims
		if len(incomingClaims) == 0 {
			incomingClaims = []BundleClaim{{
				RunKey:  bf.RunKey,
				FirstMs: bf.AtMs,
				Session: bf.RunKey.SessionID,
			}}
		}
		inClaimIDs := make([]int64, 0, len(incomingClaims))
		inClaimFirst := map[int64]nint{}
		for _, c := range incomingClaims {
			cid, err := ensureRun(c.RunKey, bf.Workspace, bf.Role)
			if err != nil {
				return stats, writeErr(err)
			}
			next := fromPtr(c.FirstMs)
			if prev, ok := inClaimFirst[cid]; ok {
				next = minN(prev, next)
			} else {
				inClaimIDs = append(inClaimIDs, cid)
			}
			inClaimFirst[cid] = next
		}

		var old fact
		var oldReqNamed bool
		var at, mat sql.NullInt64
		var tok [nTok]sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT `+factCols+`, request_named FROM facts WHERE harness = ? AND response_id = ?`,
			bf.Harness, bf.ResponseID).Scan(
			&old.id, &old.harness, &old.responseID, &old.runID, &old.workspace, &old.role, &at, &old.sel.model, &old.sel.wire,
			&old.sel.tier, &old.sel.terminal, &mat, &old.bedrock, &old.terminal, &tok[tIn], &tok[tOut], &tok[tCR], &tok[tW5],
			&tok[tW1], &tok[tUn], &old.priced, &old.cost, &old.reason, &old.rateID, &old.revision, &old.route, &old.routeAssumed,
			&old.inferred, &old.longContext, &old.unknown, &old.claims, &old.channel, &old.otherProvider, &old.sel.inferred,
			&old.responseKind, &oldReqNamed)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return stats, writeErr(err)
		}
		if !exists && skipBackgroundFacts[FactKey{Harness: bf.Harness, ResponseID: bf.ResponseID}] {
			stats.FactsSkipped++
			continue
		}
		if exists {
			old.at, old.sel.at = fromNull(at), fromNull(mat)
			for i := range tok {
				old.tok[i] = fromNull(tok[i])
			}
		}

		claims := map[int64]nint{}
		if exists {
			rs, err := tx.QueryContext(ctx, `SELECT run_id, first_ms FROM response_claims WHERE fact_id = ?`, old.id)
			if err != nil {
				return stats, writeErr(err)
			}
			for rs.Next() {
				var cid int64
				var first sql.NullInt64
				if err := rs.Scan(&cid, &first); err != nil {
					rs.Close()
					return stats, writeErr(err)
				}
				claims[cid] = fromNull(first)
			}
			rs.Close()
			if err := rs.Err(); err != nil {
				return stats, writeErr(err)
			}
		}
		var changedClaims []int64
		for _, cid := range inClaimIDs {
			prev, had := claims[cid]
			next := inClaimFirst[cid]
			if had {
				next = minN(prev, next)
			}
			if !had || next != prev {
				claims[cid] = next
				changedClaims = append(changedClaims, cid)
			}
		}

		var owner *runInfo
		var ownerFirst nint
		for cid, first := range claims {
			ri, err := a.runByID(cid)
			if err != nil {
				return stats, writeErr(err)
			}
			if owner == nil || first.lessNullLast(ownerFirst) ||
				(first == ownerFirst && (ri.session < owner.session || (ri.session == owner.session && ri.agent < owner.agent))) {
				owner, ownerFirst = ri, first
			}
		}

		inSel := modelSel{
			terminal: bf.ModelTerminal,
			at:       fromPtr(bf.ModelAtMs),
			model:    bf.Model,
			wire:     bf.WireModel,
			tier:     bf.Tier,
			inferred: bf.ModelInferred,
		}
		inTok := [nTok]nint{
			fromPtr(bf.Input),
			fromPtr(bf.Output),
			fromPtr(bf.CacheRead),
			fromPtr(bf.CW5m),
			fromPtr(bf.CW1h),
			fromPtr(bf.CWUnsplit),
		}
		inAt := fromPtr(bf.AtMs)
		inProvider := boundProvider(bf.OtherProvider)

		nf := old
		if !exists {
			nf = fact{
				harness:       bf.Harness,
				responseID:    bf.ResponseID,
				at:            inAt,
				sel:           inSel,
				tok:           inTok,
				terminal:      bf.Terminal,
				bedrock:       bf.Bedrock,
				otherProvider: inProvider,
				responseKind:  bf.ResponseKind,
			}
		} else {
			for i := range nf.tok {
				nf.tok[i] = maxN(nf.tok[i], inTok[i])
			}
			nf.terminal = nf.terminal || bf.Terminal
			var pv provider
			nf.sel, pv = pick(nf.sel, provider{nf.bedrock, nf.otherProvider}, inSel, provider{bf.Bedrock, inProvider})
			nf.bedrock, nf.otherProvider = pv.bedrock, pv.other
			nf.at = minN(nf.at, inAt)
			if nf.responseKind == "" {
				nf.responseKind = bf.ResponseKind
			}
		}
		nf.runID, nf.workspace, nf.role = owner.id, owner.workspace, owner.role
		nf.claims = int64(len(claims))

		prevFacts := a.facts
		if err := a.writeFact(&old, exists, &nf); err != nil {
			return stats, writeErr(err)
		}
		reqNamedChanged := bf.RequestNamed && (!exists || !oldReqNamed)
		if reqNamedChanged {
			if _, err := a.exec(`UPDATE facts SET request_named = 1 WHERE id = ? AND request_named = 0`, nf.id); err != nil {
				return stats, writeErr(err)
			}
		}
		if err := a.writeClaims(nf.id, changedClaims, claims); err != nil {
			return stats, writeErr(err)
		}
		if !exists {
			stats.FactsInserted++
		} else if a.facts > prevFacts || len(changedClaims) > 0 || reqNamedChanged {
			stats.FactsUpdated++
		} else {
			stats.FactsSkipped++
		}
	}

	// Merge requests.
	dirtyFacts := map[int64]struct{}{}
	for _, bq := range requests {
		var resolvedFactID sql.NullInt64
		if bq.FactKey != nil {
			var fid int64
			err := tx.QueryRowContext(ctx, `SELECT id FROM facts WHERE harness = ? AND response_id = ?`,
				bq.FactKey.Harness, bq.FactKey.ResponseID).Scan(&fid)
			if err == nil {
				resolvedFactID = sql.NullInt64{Int64: fid, Valid: true}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return stats, writeErr(err)
			}
		}

		var (
			oldFactID                                      sql.NullInt64
			oldTwin, oldRecorded, oldBedrock               bool
			oldQuerySource, oldSession, oldModel, oldWire  string
			oldAtMs, oldRIn, oldROut, oldRCR, oldRCW       sql.NullInt64
			oldTIn, oldTOut, oldTCR, oldTW5, oldTW1, oldTU sql.NullInt64
			oldTTerm, oldTokMis, oldChanMis, oldByTok      bool
			oldHeld, oldAmbig, oldIDConf                   bool
		)
		err := tx.QueryRowContext(ctx, `SELECT fact_id, twin, recorded, query_source, session, at_ms, model,
		  wire_model, bedrock, r_input, r_output, r_cache_read, r_cache_write, t_input, t_output, t_cache_read,
		  t_cw5m, t_cw1h, t_cw_unsplit, t_terminal, token_mismatch, channel_mismatch, by_tokens, held,
		  ambiguous, id_conflict FROM requests WHERE harness = ? AND request_id = ?`,
			bq.Harness, bq.RequestID).Scan(
			&oldFactID, &oldTwin, &oldRecorded, &oldQuerySource, &oldSession, &oldAtMs, &oldModel,
			&oldWire, &oldBedrock, &oldRIn, &oldROut, &oldRCR, &oldRCW, &oldTIn, &oldTOut, &oldTCR,
			&oldTW5, &oldTW1, &oldTU, &oldTTerm, &oldTokMis, &oldChanMis, &oldByTok, &oldHeld,
			&oldAmbig, &oldIDConf)
		if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.ExecContext(ctx, `INSERT INTO requests (harness, request_id, fact_id, twin, recorded,
			  query_source, session, at_ms, model, wire_model, bedrock, r_input, r_output, r_cache_read, r_cache_write,
			  t_input, t_output, t_cache_read, t_cw5m, t_cw1h, t_cw_unsplit, t_terminal, token_mismatch,
			  channel_mismatch, by_tokens, held, ambiguous, id_conflict)
			  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				bq.Harness, bq.RequestID, resolvedFactID, b2i(bq.Twin), b2i(bq.Recorded),
				bq.QuerySource, bq.Session, intPtrArg(bq.AtMs), bq.Model, bq.WireModel, b2i(bq.Bedrock),
				intPtrArg(bq.RInput), intPtrArg(bq.ROutput), intPtrArg(bq.RCacheRead), intPtrArg(bq.RCacheWrite),
				intPtrArg(bq.TInput), intPtrArg(bq.TOutput), intPtrArg(bq.TCacheRead), intPtrArg(bq.TCW5m),
				intPtrArg(bq.TCW1h), intPtrArg(bq.TCWUnsplit), b2i(bq.TTerminal), b2i(bq.TokenMismatch),
				b2i(bq.ChannelMismatch), b2i(bq.ByTokens), b2i(bq.Held), b2i(bq.Ambiguous), b2i(bq.IDConflict)); err != nil {
				return stats, writeErr(err)
			}
			stats.RequestsMerged++
			if resolvedFactID.Valid && resolvedFactID.Int64 > 0 {
				dirtyFacts[resolvedFactID.Int64] = struct{}{}
			}
			continue
		}
		if err != nil {
			return stats, writeErr(err)
		}

		newTwin := oldTwin || bq.Twin
		newRecorded := oldRecorded || bq.Recorded
		newByTokens := oldByTok
		if bq.Twin && !bq.ByTokens {
			newByTokens = false
		} else if !oldTwin && bq.Twin {
			newByTokens = bq.ByTokens
		}
		newHeld := (oldHeld || bq.Held) && !newTwin
		newAmbig := (oldAmbig || bq.Ambiguous) && !newTwin
		newIDConf := oldIDConf || bq.IDConflict
		newTTerm := oldTTerm || bq.TTerminal
		newTokMis := oldTokMis || bq.TokenMismatch
		newChanMis := oldChanMis || bq.ChannelMismatch
		newBedrock := oldBedrock || bq.Bedrock
		newQuerySource := oldQuerySource
		if newQuerySource == "" {
			newQuerySource = bq.QuerySource
		}
		newSession := oldSession
		if newSession == "" {
			newSession = bq.Session
		}
		newModel := oldModel
		if newModel == "" {
			newModel = bq.Model
		}
		newWire := oldWire
		if newWire == "" {
			newWire = bq.WireModel
		}
		newAtMs := minN(fromNull(oldAtMs), fromPtr(bq.AtMs))
		newRIn := maxN(fromNull(oldRIn), fromPtr(bq.RInput))
		newROut := maxN(fromNull(oldROut), fromPtr(bq.ROutput))
		newRCR := maxN(fromNull(oldRCR), fromPtr(bq.RCacheRead))
		newRCW := maxN(fromNull(oldRCW), fromPtr(bq.RCacheWrite))
		newTIn := maxN(fromNull(oldTIn), fromPtr(bq.TInput))
		newTOut := maxN(fromNull(oldTOut), fromPtr(bq.TOutput))
		newTCR := maxN(fromNull(oldTCR), fromPtr(bq.TCacheRead))
		newTW5 := maxN(fromNull(oldTW5), fromPtr(bq.TCW5m))
		newTW1 := maxN(fromNull(oldTW1), fromPtr(bq.TCW1h))
		newTU := maxN(fromNull(oldTU), fromPtr(bq.TCWUnsplit))

		newFactID := oldFactID
		if resolvedFactID.Valid && (bq.Twin || !oldFactID.Valid) {
			newFactID = resolvedFactID
		}

		changed := newFactID != oldFactID || newTwin != oldTwin || newRecorded != oldRecorded ||
			newQuerySource != oldQuerySource || newSession != oldSession ||
			newAtMs != fromNull(oldAtMs) || newModel != oldModel || newWire != oldWire ||
			newBedrock != oldBedrock || newRIn != fromNull(oldRIn) || newROut != fromNull(oldROut) ||
			newRCR != fromNull(oldRCR) || newRCW != fromNull(oldRCW) ||
			newTIn != fromNull(oldTIn) || newTOut != fromNull(oldTOut) ||
			newTCR != fromNull(oldTCR) || newTW5 != fromNull(oldTW5) ||
			newTW1 != fromNull(oldTW1) || newTU != fromNull(oldTU) ||
			newTTerm != oldTTerm || newTokMis != oldTokMis || newChanMis != oldChanMis ||
			newByTokens != oldByTok || newHeld != oldHeld || newAmbig != oldAmbig || newIDConf != oldIDConf

		if changed {
			if _, err := tx.ExecContext(ctx, `UPDATE requests SET fact_id = ?, twin = ?, recorded = ?, query_source = ?,
			  session = ?, at_ms = ?, model = ?, wire_model = ?, bedrock = ?, r_input = ?, r_output = ?, r_cache_read = ?,
			  r_cache_write = ?, t_input = ?, t_output = ?, t_cache_read = ?, t_cw5m = ?, t_cw1h = ?, t_cw_unsplit = ?,
			  t_terminal = ?, token_mismatch = ?, channel_mismatch = ?, by_tokens = ?, held = ?, ambiguous = ?, id_conflict = ?
			  WHERE harness = ? AND request_id = ?`,
				newFactID, b2i(newTwin), b2i(newRecorded), newQuerySource, newSession, newAtMs.arg(),
				newModel, newWire, b2i(newBedrock), newRIn.arg(), newROut.arg(), newRCR.arg(), newRCW.arg(),
				newTIn.arg(), newTOut.arg(), newTCR.arg(), newTW5.arg(), newTW1.arg(), newTU.arg(),
				b2i(newTTerm), b2i(newTokMis), b2i(newChanMis), b2i(newByTokens), b2i(newHeld), b2i(newAmbig),
				b2i(newIDConf), bq.Harness, bq.RequestID); err != nil {
				return stats, writeErr(err)
			}
			stats.RequestsMerged++
			if newFactID.Valid && newFactID.Int64 > 0 && newFactID != oldFactID {
				dirtyFacts[newFactID.Int64] = struct{}{}
			}
		}

		// Absorb background fact after updating requests.fact_id so the FK constraint is satisfied.
		if !oldTwin && bq.Twin && oldFactID.Valid && resolvedFactID.Valid && oldFactID.Int64 != resolvedFactID.Int64 {
			if err := a.dropFact(oldFactID.Int64); err != nil {
				return stats, writeErr(err)
			}
		}
		// Drop any orphan background fact if an already-twinned request received an untwinned background bundle.
		if oldTwin && !bq.Twin && resolvedFactID.Valid && oldFactID.Valid && resolvedFactID.Int64 != oldFactID.Int64 {
			if err := a.dropFact(resolvedFactID.Int64); err != nil {
				return stats, writeErr(err)
			}
		}
	}

	if len(dirtyFacts) > 0 {
		if err := recordWireReconcileDirtyFactsTx(ctx, tx, dirtyFacts); err != nil {
			return stats, writeErr(err)
		}
	}
	if err := a.flush(); err != nil {
		return stats, writeErr(err)
	}

	if opts.DryRun || !stats.changed() {
		return stats, nil
	}

	g, err := bumpGeneration(ctx, tx)
	if err != nil {
		return stats, writeErr(err)
	}
	if err := tx.Commit(); err != nil {
		return stats, writeErr(err)
	}
	stats.GenerationAfter = g
	return stats, nil
}

func strPtrArg(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func intPtrArg(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}
