package ledger

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// Session answers one session's detail; *wire.Error 404 when absent.
func (r *Reader) Session(ctx context.Context, q wire.SessionQuery) (wire.Session, error) {
	if q.RepriceAs != "" {
		zero := int64(0)
		z := price.Tokens{Input: &zero, Output: &zero, CacheRead: &zero, CacheWrite5m: &zero, CacheWrite1h: &zero}
		if r.cat.Scenario(q.RepriceAs, time.Now(), z).Reason == "model-not-in-catalog" {
			return wire.Session{}, refusal(400, "reprice-model-not-in-catalog")
		}
	}
	a, err := r.begin(ctx)
	if err != nil {
		return wire.Session{}, err
	}
	defer a.close()
	out, err := a.session(q)
	return out, readErr(err)
}

func (a *answer) findRoot(q wire.SessionQuery) (int64, error) {
	var ids []int64
	err := a.each(`SELECT id FROM runs WHERE session_id = ?1 AND agent_id = '' AND (?2 = '' OR harness = ?2) ORDER BY harness`,
		[]any{q.Session, string(q.Harness)}, func(rs *sql.Rows) error {
			var id int64
			err := rs.Scan(&id)
			ids = append(ids, id)
			return err
		})
	switch {
	case err != nil:
		return 0, err
	case len(ids) == 0:
		return 0, refusal(404, "session-not-found")
	case len(ids) > 1:
		return 0, refusal(400, "harness-required")
	}
	return ids[0], nil
}

// treeRuns loads the root and every run reachable from it, depth at most maxDepth, root first.
func (a *answer) treeRuns(root int64) ([]*runRow, error) {
	var runs []*runRow
	seen := map[int64]bool{}
	err := a.each(`WITH RECURSIVE tree(id, lvl) AS (SELECT ?, 0
	    UNION SELECT c.id, t.lvl + 1 FROM tree t JOIN runs c ON c.parent_run_id = t.id WHERE t.lvl < `+strconv.Itoa(maxDepth)+`)
	  SELECT `+runSel+` FROM (SELECT DISTINCT id FROM tree) x JOIN runs r ON r.id = x.id
	  LEFT JOIN run_totals t ON t.run_id = r.id ORDER BY r.id = ? DESC, r.id`, []any{root, root}, func(rs *sql.Rows) error {
		run, err := scanRun(rs)
		if err == nil && !seen[run.id] {
			seen[run.id] = true
			runs = append(runs, run)
		}
		return err
	})
	return runs, err
}

type segAcc struct {
	model       string
	start, end  int64
	n, cost     int64
	sub         int64
	unpriced    bool
	initialized bool
}

func (s segAcc) wire() wire.Segment {
	known := price.FormatUSD(s.cost)
	seg := wire.Segment{Model: s.model, Start: wire.Instant(time.UnixMilli(s.start).UTC()),
		End: wire.Instant(time.UnixMilli(s.end).UTC()), Responses: s.n, KnownCostUSD: known, Subscription: s.sub}
	if !s.unpriced {
		seg.CostUSD = &known
	}
	return seg
}

// segments are maximal stretches of the main run's dated facts on one model, ordered by time then id (Trap 14).
func (a *answer) segments(main int64) ([]wire.Segment, error) {
	out := []wire.Segment{}
	var cur segAcc
	err := a.each(`SELECT at_ms, model, priced, cost_pico, channel FROM facts WHERE run_id = ? AND at_ms IS NOT NULL
	  ORDER BY at_ms, response_id`, []any{main}, func(rs *sql.Rows) error {
		var at, cost int64
		var model, channel string
		var priced bool
		if err := rs.Scan(&at, &model, &priced, &cost, &channel); err != nil {
			return err
		}
		if !cur.initialized || model != cur.model {
			if cur.initialized {
				out = append(out, cur.wire())
			}
			cur = segAcc{model: model, start: at, initialized: true}
		}
		cur.end = at
		cur.n++
		switch {
		case channel == chanSubscription:
			cur.sub++
		case priced:
			cur.cost += cost
		default:
			cur.unpriced = true
		}
		return nil
	})
	if cur.initialized {
		out = append(out, cur.wire())
	}
	return out, err
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (a *answer) session(q wire.SessionQuery) (wire.Session, error) {
	rootID, err := a.findRoot(q)
	if err != nil {
		return wire.Session{}, err
	}
	runs, err := a.treeRuns(rootID)
	if err != nil {
		return wire.Session{}, err
	}
	root := runs[0]
	out := wire.Session{SessionID: root.session, Harness: root.harness, Workspace: root.ws,
		LaunchesNoUsage: []wire.PendingLaunch{}, ConcurrentUnlinked: []wire.UnlinkedSession{}}
	if out.Segments, err = a.segments(root.id); err != nil {
		return wire.Session{}, err
	}

	s := span{msOf(q.From), msOf(q.To)}
	source := "session"
	if q.SinceModel != "" {
		since := q.SinceModel
		out.SinceModel = &since
		var at nint
		for _, seg := range out.Segments {
			if normModel(seg.Model) == normModel(since) {
				at = minN(at, some(time.Time(seg.Start).UnixMilli()))
			}
		}
		if !at.ok {
			return wire.Session{}, refusal(400, "since-model-not-observed")
		}
		if !s.from.ok {
			s.from, source = at, "sinceModel"
		}
	}
	if q.From != nil || (q.To != nil && source == "session") {
		source = "explicit"
	}
	if s.from.ok && s.to.ok && s.from.v >= s.to.v {
		return wire.Session{}, refusal(400, "invalid-range")
	}

	byID := map[int64]*runRow{}
	for _, run := range runs {
		byID[run.id] = run
	}
	var totals [3]sums // coordinator, new, continuing
	var lastIn nint
	var counted []*runRow
	usedTools := map[string]bool{}
	usedAgents := map[[2]string]bool{}
	var treeFirst, treeLast nint
	ws := []string{}
	for i, run := range runs {
		ws = append(ws, run.ws)
		treeFirst, treeLast = minN(treeFirst, run.first), maxN(treeLast, run.last)
		if run.tot[cResponses] > 0 {
			if run.launchTool != "" {
				usedTools[run.harness+"|"+run.launchTool] = true
			}
			usedAgents[[2]string{run.session, run.agent}] = true
		}
		in, err := a.runIn(run, s)
		if err != nil {
			return wire.Session{}, err
		}
		var before rangeSums
		if s.from.ok {
			if before, err = a.runIn(run, span{to: s.from}); err != nil {
				return wire.Session{}, err
			}
		}
		models, err := a.wholeModels(run)
		if err != nil {
			return wire.Session{}, err
		}
		flags, err := a.flags(run, i > 0)
		if err != nil {
			return wire.Session{}, err
		}
		w := wire.Run{Role: "worker", SessionID: run.session, AgentID: optStr(run.agent), AgentType: optStr(run.agentType),
			Depth: run.depth.ptr(), LinkEvidence: optStr(run.evidence), RequestedAlias: optStr(run.alias),
			RequestedEffort: optStr(run.effort), ResolvedModel: optStr(run.resolved), ObservedModels: models,
			FirstResponseAt: instantOf(run.first), LastResponseAt: instantOf(run.last),
			InRange: in.s.usage(), BeforeRange: before.s.usage(), Flags: flags}
		if p, ok := byID[run.parent.v]; ok && run.parent.ok {
			w.ParentAgentID = optStr(p.agent)
		}
		has := in.s[cResponses] > 0
		switch {
		case i == 0:
			w.Role, w.Scope, w.LinkEvidence = "coordinator", "coordinator", nil
			totals[0] = in.s
		case !has:
			w.Scope = "outside"
		case !s.from.ok || (run.first.ok && run.first.v >= s.from.v):
			w.Scope = "new"
			totals[1].add(in.s)
		default:
			w.Scope = "continuing"
			totals[2].add(in.s)
		}
		if w.Scope != "outside" && has {
			counted = append(counted, run)
			lastIn = maxN(lastIn, in.last)
		}
		out.Runs = append(out.Runs, w)
	}
	workers := out.Runs[1:]
	sort.SliceStable(workers, func(i, j int) bool {
		fi, fj := workers[i].FirstResponseAt, workers[j].FirstResponseAt
		if (fi == nil) != (fj == nil) {
			return fj == nil
		}
		if fi != nil && !time.Time(*fi).Equal(time.Time(*fj)) {
			return time.Time(*fi).Before(time.Time(*fj))
		}
		if workers[i].SessionID != workers[j].SessionID {
			return workers[i].SessionID < workers[j].SessionID
		}
		return deref(workers[i].AgentID) < deref(workers[j].AgentID)
	})
	var sum sums
	for _, t := range totals {
		sum.add(t)
	}
	out.Totals = wire.Totals{Coordinator: totals[0].usage(), NewWorkers: totals[1].usage(),
		ContinuingWorkers: totals[2].usage(), Sum: sum.usage()}

	if out.LaunchesNoUsage, err = a.pendingLaunches(runs, usedTools, usedAgents); err != nil {
		return wire.Session{}, err
	}
	if q.RepriceAs != "" {
		at := a.now
		switch {
		case s.to.ok:
			at = time.UnixMilli(s.to.v).UTC()
		case lastIn.ok:
			at = time.UnixMilli(lastIn.v).UTC()
		case treeLast.ok:
			at = time.UnixMilli(treeLast.v).UTC()
		}
		if out.Scenario, err = a.scenario(q.RepriceAs, at, counted, s); err != nil {
			return wire.Session{}, err
		}
	}
	window := s
	if !window.from.ok {
		window.from = treeFirst
	}
	if !window.to.ok && treeLast.ok {
		window.to = some(treeLast.v + 1)
	}
	if window.from.ok && window.to.ok {
		if out.ConcurrentUnlinked, err = a.unlinked(root, byID, window); err != nil {
			return wire.Session{}, err
		}
	}
	if out.UnlinkedWorkerCalls, err = a.unlinkedWorkerCalls(root, s); err != nil {
		return wire.Session{}, err
	}
	cov, err := a.coverage(ws, s)
	if err != nil {
		return wire.Session{}, err
	}
	out.Header = a.header(rangeOf(s, source), cov)
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// pendingLaunches lists the tree's launches whose child run has no responses.
func (a *answer) pendingLaunches(runs []*runRow, usedTools map[string]bool, usedAgents map[[2]string]bool) ([]wire.PendingLaunch, error) {
	out := []wire.PendingLaunch{}
	ids := make([]any, len(runs))
	for i, run := range runs {
		ids[i] = run.id
	}
	err := a.each(`SELECT l.harness, l.tool_use_id, l.at_ms, coalesce(l.alias, ''), coalesce(l.agent_type, ''),
	  coalesce(l.child_agent_id, ''), p.session_id FROM launches l JOIN runs p ON p.id = l.parent_run_id
	  WHERE l.parent_run_id IN (`+inList(len(ids))+`) ORDER BY l.at_ms IS NULL, l.at_ms, l.tool_use_id`, ids,
		func(rs *sql.Rows) error {
			var h, tool, alias, agentType, child, session string
			var at sql.NullInt64
			if err := rs.Scan(&h, &tool, &at, &alias, &agentType, &child, &session); err != nil {
				return err
			}
			if usedTools[h+"|"+tool] || (child != "" && usedAgents[[2]string{session, child}]) {
				return nil
			}
			out = append(out, wire.PendingLaunch{At: instantOf(fromNull(at)), RequestedAlias: optStr(alias), AgentType: optStr(agentType)})
			return nil
		})
	return out, err
}

// scenario prices each counted in-range metered fact at another model's rates as of at.
func (a *answer) scenario(model string, at time.Time, runs []*runRow, s span) (*wire.Scenario, error) {
	sc := &wire.Scenario{Label: wire.ScenarioLabel, Model: model, At: wire.Instant(at), UnpricedReasons: map[string]int64{}}
	var cost int64
	q := `SELECT channel, harness, response_kind, input, output, cache_read, cw5m, cw1h, cw_unsplit FROM facts WHERE run_id = ?`
	for _, run := range runs {
		args := []any{run.id}
		if !s.open() {
			args = append(args, s.lo(), s.hi())
		}
		rq := q
		if !s.open() {
			rq += ` AND at_ms >= ? AND at_ms < ?`
		}
		err := a.each(rq, args, func(rs *sql.Rows) error {
			var channel, harness, responseKind string
			var t [nTok]sql.NullInt64
			if err := rs.Scan(&channel, &harness, &responseKind, &t[tIn], &t[tOut], &t[tCR], &t[tW5], &t[tW1], &t[tUn]); err != nil {
				return err
			}
			if channel == chanSubscription {
				sc.Excluded++
				return nil
			}
			if responseKind == event.ResponseKindCompactionFailed {
				sc.Unpriced++
				sc.UnpricedReasons["failed-attempt"]++
				return nil
			}
			f := fact{}
			for i := range t {
				f.tok[i] = fromNull(t[i])
			}
			res := a.cat.ScenarioWith(model, at, price.Tokens{Input: f.tok[tIn].ptr(), Output: f.tok[tOut].ptr(),
				CacheRead: f.tok[tCR].ptr(), CacheWrite5m: f.tok[tW5].ptr(), CacheWrite1h: f.tok[tW1].ptr(),
				CacheWriteUnsplit: f.effectiveUnsplit().ptr()}, unsplitDuration(harness))
			if res.Priced {
				cost += res.CostPico
			} else {
				sc.Unpriced++
				sc.UnpricedReasons[res.Reason]++
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sc.KnownCostUSD = price.FormatUSD(cost)
	if sc.Unpriced == 0 {
		k := sc.KnownCostUSD
		sc.CostUSD = &k
	}
	return sc, nil
}

// unlinkedWorkerCalls is a Claude session's in-range usage of worker calls known only from cloud-usage
// records, which no run links to its coordinator.
func (a *answer) unlinkedWorkerCalls(root *runRow, s span) (wire.Usage, error) {
	var id int64
	err := a.row(`SELECT id FROM runs WHERE harness = 'claude' AND session_id = ? AND agent_id = ?`, root.session,
		UnlinkedWorkerAgent).Scan(&id)
	if root.harness != "claude" || errors.Is(err, sql.ErrNoRows) {
		return sums{}.usage(), nil
	}
	if err != nil {
		return wire.Usage{}, err
	}
	runs, err := a.loadRuns([]int64{id})
	if err != nil {
		return wire.Usage{}, err
	}
	in, err := a.runIn(runs[id], s)
	if err != nil {
		return wire.Usage{}, err
	}
	return in.s.usage(), nil
}

// unlinked lists main threads in the root's workspace, outside the tree, with responses in the window.
func (a *answer) unlinked(root *runRow, tree map[int64]*runRow, w span) ([]wire.UnlinkedSession, error) {
	var cands []*runRow
	err := a.each(`SELECT `+runSel+` FROM runs r JOIN run_totals t ON t.run_id = r.id WHERE r.workspace = ? AND r.agent_id = ''
	  AND r.parent_run_id IS NULL AND t.first_ms < ? AND t.last_ms >= ?`, []any{root.ws, w.hi(), w.lo()},
		func(rs *sql.Rows) error {
			run, err := scanRun(rs)
			if err == nil && tree[run.id] == nil {
				cands = append(cands, run)
			}
			return err
		})
	if err != nil {
		return nil, err
	}
	out := []wire.UnlinkedSession{}
	for _, run := range cands {
		in, err := a.runIn(run, w)
		if err != nil {
			return nil, err
		}
		if in.s[cResponses] == 0 {
			continue
		}
		out = append(out, wire.UnlinkedSession{SessionID: run.session, Harness: run.harness,
			FirstResponseAt: instantOf(run.first), LastResponseAt: instantOf(run.last), InRange: in.s.usage()})
	}
	sort.Slice(out, func(i, j int) bool {
		fi, fj := time.Time(*out[i].FirstResponseAt), time.Time(*out[j].FirstResponseAt)
		if !fi.Equal(fj) {
			return fi.Before(fj)
		}
		if out[i].SessionID != out[j].SessionID {
			return out[i].SessionID < out[j].SessionID
		}
		return out[i].Harness < out[j].Harness
	})
	return out, nil
}
