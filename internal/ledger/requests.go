package ledger

import (
	"database/sql"
	"errors"
	"sort"
	"strings"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// BackgroundPrefix starts the response id of a fact made from a cloud-usage record with no transcript twin.
const BackgroundPrefix = "request:"

// UnlinkedWorkerAgent is the agent id of the run that owns a session's worker calls known only from records.
const UnlinkedWorkerAgent = "request:unlinked-worker"

// Record counter positions.
const (
	rIn = iota
	rOut
	rCR
	rCW
	nRec
)

// request mirrors one requests row.
type request struct {
	harness, id     string
	factID          int64
	twin, recorded  bool
	querySource     string
	session         string
	at              nint
	model, wire     string
	bedrock         bool
	r               [nRec]nint
	t               [nTok]nint
	tTerminal       bool
	tokenMismatch   bool
	channelMismatch bool
	byTokens, held  bool
	ambiguous       bool
	idConflict      bool
}

const requestCols = `harness, request_id, fact_id, twin, recorded, query_source, session, at_ms, model, wire_model, bedrock,
 r_input, r_output, r_cache_read, r_cache_write, t_input, t_output, t_cache_read, t_cw5m, t_cw1h, t_cw_unsplit,
 t_terminal, token_mismatch, channel_mismatch, by_tokens, held, ambiguous, id_conflict`

func (a *applier) loadRequest(where string, args ...any) (*request, error) {
	row, err := a.queryRow(`SELECT `+requestCols+` FROM requests WHERE `+where+` LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	var q request
	var at, factID sql.NullInt64
	var r [nRec]sql.NullInt64
	var t [nTok]sql.NullInt64
	err = row.Scan(&q.harness, &q.id, &factID, &q.twin, &q.recorded, &q.querySource, &q.session, &at, &q.model, &q.wire,
		&q.bedrock, &r[rIn], &r[rOut], &r[rCR], &r[rCW], &t[tIn], &t[tOut], &t[tCR], &t[tW5], &t[tW1], &t[tUn],
		&q.tTerminal, &q.tokenMismatch, &q.channelMismatch, &q.byTokens, &q.held, &q.ambiguous, &q.idConflict)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	q.at, q.factID = fromNull(at), factID.Int64
	for i := range r {
		q.r[i] = fromNull(r[i])
	}
	for i := range t {
		q.t[i] = fromNull(t[i])
	}
	a.stored[[2]string{q.harness, q.id}] = q
	return &q, nil
}

func (a *applier) saveRequest(q *request) error {
	key := [2]string{q.harness, q.id}
	if prev, ok := a.stored[key]; ok && prev == *q {
		return nil
	}
	a.stored[key] = *q
	var factID any
	if q.factID != 0 {
		factID = q.factID
	}
	args := []any{q.harness, q.id, factID, b2i(q.twin), b2i(q.recorded), q.querySource, q.session, q.at.arg(), q.model,
		q.wire, b2i(q.bedrock)}
	for _, v := range q.r {
		args = append(args, v.arg())
	}
	for _, v := range q.t {
		args = append(args, v.arg())
	}
	args = append(args, b2i(q.tTerminal), b2i(q.tokenMismatch), b2i(q.channelMismatch), b2i(q.byTokens), b2i(q.held),
		b2i(q.ambiguous), b2i(q.idConflict))
	_, err := a.exec(`INSERT OR REPLACE INTO requests (`+requestCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
	  ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	if err == nil && q.factID != 0 && q.id != "" {
		a.markDirtyFact(q.factID)
	}
	return err
}

func (a *applier) loadFactByID(id int64) (fact, error) {
	row, err := a.queryRow(`SELECT `+factCols+` FROM facts WHERE id = ?`, id)
	if err != nil {
		return fact{}, err
	}
	return scanFact(row)
}

// cwTotal is a counter set's cache writes, split or not.
func cwTotal(t [nTok]nint) nint {
	if t[tW5].ok || t[tW1].ok {
		return some(t[tW5].v + t[tW1].v)
	}
	return t[tUn]
}

func differ(a, b nint) bool { return a.ok && b.ok && a.v != b.v }

func (q *request) recordTokens() [nTok]nint {
	return [nTok]nint{tIn: q.r[rIn], tOut: q.r[rOut], tCR: q.r[rCR], tUn: q.r[rCW]}
}

// foldRecord sets a twinned fact's counters: the transcript's own when its response is terminal,
// else the record's, keeping the transcript's cache-write split when the totals agree.
func foldRecord(nf *fact, q *request) {
	nf.tok, nf.terminal = q.t, q.tTerminal
	if !q.recorded {
		return
	}
	own := q.t
	q.tokenMismatch = differ(own[tIn], q.r[rIn]) || differ(own[tOut], q.r[rOut]) || differ(own[tCR], q.r[rCR]) ||
		differ(cwTotal(own), q.r[rCW])
	q.channelMismatch = q.bedrock != nf.bedrock
	if q.tTerminal {
		return
	}
	for _, p := range [][2]int{{tIn, rIn}, {tOut, rOut}, {tCR, rCR}} {
		if q.r[p[1]].ok {
			nf.tok[p[0]] = q.r[p[1]]
		}
	}
	if cw := q.r[rCW]; cw.ok && cwTotal(own) != cw {
		nf.tok[tW5], nf.tok[tW1], nf.tok[tUn] = nint{}, nint{}, cw
	}
	nf.terminal = true
}

// writeFact reprices a changed fact, stores it and moves its rollup contribution.
func (a *applier) writeFact(old *fact, exists bool, nf *fact) error {
	nf.unknown = nf.unknownCounter()
	repriced := !exists || nf.sel.model != old.sel.model || nf.sel.wire != old.sel.wire || nf.sel.tier != old.sel.tier ||
		nf.tok != old.tok || nf.at != old.at || channelOf(nf.harness, nf.bedrock, nf.otherProvider) != old.channel ||
		nf.otherProvider != old.otherProvider || nf.responseKind != old.responseKind
	if repriced {
		nf.reprice(a.cat)
	}
	if exists && *nf == *old {
		return nil
	}
	a.facts++
	if exists {
		a.markDirtyFact(old.id)
		if _, err := a.exec(updateFactQ, append(nf.args(), old.id)...); err != nil {
			return err
		}
	} else {
		row, err := a.queryRow(insertFactQ, nf.args()...)
		if err != nil {
			return err
		}
		if err := row.Scan(&nf.id); err != nil {
			return err
		}
	}
	if repriced {
		if err := a.recordPriceHistory(nf); err != nil {
			return err
		}
	}
	oc, nc := contribOf(old), contribOf(nf)
	if !exists || oc != nc {
		if exists {
			a.addContrib(oc, -1)
		}
		a.addContrib(nc, 1)
	}
	if !exists || nf.at != old.at || nf.runID != old.runID {
		a.bounds[nf.runID] = true
		if exists {
			a.bounds[old.runID] = true
		}
	}
	return nil
}

// dropFact deletes a background fact its transcript twin has absorbed.
func (a *applier) dropFact(id int64) error {
	f, err := a.loadFactByID(id)
	if err != nil {
		return err
	}
	a.addContrib(contribOf(&f), -1)
	a.bounds[f.runID] = true
	a.facts++
	if _, err := a.exec(`DELETE FROM response_claims WHERE fact_id = ?`, id); err != nil {
		return err
	}
	if _, err := a.exec(`DELETE FROM fact_price_history WHERE fact_id = ?`, id); err != nil {
		return err
	}
	_, err = a.exec(`DELETE FROM facts WHERE id = ?`, id)
	return err
}

// requestFor finds the request a Claude response names, or the one already twinned with its fact,
// and folds the response's counters into the transcript's own. A request already twinned with another
// response is not folded into this one; the conflict is counted.
func (a *applier) requestFor(o *obs, old *fact, exists bool) (*request, error) {
	if o.harness != event.Claude {
		return nil, nil
	}
	var q *request
	var err error
	switch {
	case o.requestID != "":
		if q, err = a.loadRequest(`harness = ? AND request_id = ?`, string(o.harness), o.requestID); err != nil {
			return nil, err
		}
		if q == nil {
			q = &request{harness: string(o.harness), id: o.requestID}
		}
		if q.twin && (!exists || q.factID != old.id) {
			q.idConflict = true
			return nil, a.saveRequest(q)
		}
	case exists:
		if q, err = a.loadRequest(`fact_id = ? AND twin = 1`, old.id); err != nil || q == nil {
			return nil, err
		}
	default:
		return nil, nil
	}
	var own [nTok]nint
	ownTerm := false
	switch {
	case exists && q.twin && q.factID == old.id:
		own, ownTerm = q.t, q.tTerminal
	case exists:
		own, ownTerm = old.tok, old.terminal
	}
	for i := range own {
		own[i] = maxN(own[i], o.tok[i])
	}
	q.t, q.tTerminal = own, ownTerm || o.terminal
	return q, nil
}

// twin points a request at its transcript fact and drops the background fact it replaces.
func (a *applier) twin(q *request, nf *fact, byTokens bool) error {
	background := int64(0)
	if !q.twin && q.factID != 0 && q.factID != nf.id {
		background = q.factID
	}
	q.twin, q.factID, q.byTokens, q.held, q.ambiguous = true, nf.id, byTokens, false, false
	if err := a.saveRequest(q); err != nil {
		return err
	}
	if !byTokens {
		if _, err := a.exec(`UPDATE facts SET request_named = 1 WHERE id = ? AND request_named = 0`, nf.id); err != nil {
			return err
		}
		other, err := a.loadRequest(`fact_id = ? AND twin = 1 AND by_tokens = 1 AND request_id != ?`, nf.id, q.id)
		if err != nil {
			return err
		}
		if other != nil {
			other.twin, other.byTokens, other.factID, other.held = false, false, 0, true
			if err := a.saveRequest(other); err != nil {
				return err
			}
			a.unsettled(other.session, nf.workspace, other.at)
		}
	}
	if background != 0 {
		return a.dropFact(background)
	}
	return nil
}

// mergeRecord folds one cloud-usage record into its request: into the transcript's fact when one
// names it, else the request waits for its session to be settled.
func (a *applier) mergeRecord(rec event.Record, workspace string) error {
	h := string(event.Claude)
	q, err := a.loadRequest(`harness = ? AND request_id = ?`, h, rec.RequestID)
	if err != nil {
		return err
	}
	var at nint
	if rec.HasTime {
		at = some(rec.At.UnixMilli())
	}
	nr := request{harness: h, id: rec.RequestID, recorded: true, querySource: rec.QuerySource, session: rec.Session,
		at: at, model: rec.Model, wire: rec.WireModel, bedrock: rec.Bedrock,
		r: [nRec]nint{fromPtr(rec.Tokens.Input), fromPtr(rec.Tokens.Output), fromPtr(rec.Tokens.CacheRead),
			fromPtr(rec.Tokens.CacheWriteUnsplit)}}
	if q == nil {
		nr.held = true
		a.unsettled(rec.Session, workspace, at)
		return a.saveRequest(&nr)
	}
	if q.recorded && q.querySource == nr.querySource && q.session == nr.session && q.at == nr.at &&
		q.model == nr.model && q.wire == nr.wire && q.bedrock == nr.bedrock && q.r == nr.r {
		return nil
	}
	q.recorded, q.querySource, q.session, q.at = true, nr.querySource, nr.session, nr.at
	q.model, q.wire, q.bedrock, q.r = nr.model, nr.wire, nr.bedrock, nr.r
	if q.factID == 0 {
		a.unsettled(rec.Session, workspace, at)
		return a.saveRequest(q)
	}
	old, err := a.loadFactByID(q.factID)
	if err != nil {
		return err
	}
	nf := old
	if q.twin {
		foldRecord(&nf, q)
	} else {
		nf.tok, nf.at, nf.bedrock = q.recordTokens(), at, rec.Bedrock
		nf.sel = modelSel{true, at, rec.Model, rec.WireModel, "", false}
	}
	if err := a.writeFact(&old, true, &nf); err != nil {
		return err
	}
	return a.saveRequest(q)
}

// settling is what changed in a Claude session: the times of its records and legacy responses that were
// added or changed, or whole when one of them has no time.
type settling struct {
	workspace string
	whole     bool
	times     []int64
}

// unsettled marks a Claude session for settle, with the workspace to label a run it creates.
func (a *applier) unsettled(session, workspace string, at nint) {
	if session == "" {
		return
	}
	st := a.settle[session]
	if st.workspace == "" {
		st.workspace = workspace
	}
	if at.ok {
		st.times = append(st.times, at.v)
	} else {
		st.whole = true
	}
	a.settle[session] = st
}

// spans merges the intervals [t-pad, t+pad] around sorted times.
func spans(times []int64, pad int64) [][2]int64 {
	var out [][2]int64
	for _, t := range times {
		if n := len(out); n > 0 && t-pad <= out[n-1][1] {
			out[n-1][1] = t + pad
			continue
		}
		out = append(out, [2]int64{t - pad, t + pad})
	}
	return out
}

// legacyWhere selects a session's legacy responses, by the facts_legacy index.
const legacyWhere = ` FROM facts INDEXED BY facts_legacy WHERE run_id IN (SELECT id FROM runs WHERE harness = 'claude' AND session_id = ?)
  AND harness = 'claude' AND request_named = 0 AND substr(response_id, 1, 8) != 'request:'`

type matchKey struct {
	model           string
	in, out, cr, cw nint
}

// matchWindow bounds how long after a transcript response's timestamp its record may be written.
const matchWindow = 10 * 60 * 1000

// tokenMatch is the legacy match rule: same model, all four counters present and equal (cache writes as
// a total), and the record written no earlier than the response and within matchWindow of it.
func tokenMatch(q *request, f *fact) bool {
	if f.sel.model != q.model || !q.at.ok || !f.at.ok || q.at.v < f.at.v || q.at.v-f.at.v > matchWindow {
		return false
	}
	for _, p := range [][2]int{{tIn, rIn}, {tOut, rOut}, {tCR, rCR}} {
		if !q.r[p[1]].ok || f.tok[p[0]] != q.r[p[1]] {
			return false
		}
	}
	return q.r[rCW].ok && cwTotal(f.tok) == q.r[rCW]
}

// settleSession resolves a session's records that no transcript names. A legacy response is a Claude
// transcript response of the session that never named a request id. A record that fits exactly one
// untaken legacy response, which fits no other record, is twinned with it. A record written within
// matchWindow after an untaken legacy response of its model, or with no time to compare, is otherwise
// held: counted, with no fact, since it may repeat that response. Any other record is a background fact. A change at time t can
// only alter the records written within matchWindow of t, which are decided from the responses and
// records within twice matchWindow of it.
func (a *applier) settleSession(session string, st settling) error {
	row, err := a.queryRow(`SELECT EXISTS (SELECT 1 FROM requests WHERE harness = 'claude' AND session = ? AND twin = 0)`, session)
	if err != nil {
		return err
	}
	var unresolved bool
	if err := row.Scan(&unresolved); err != nil || !unresolved {
		return err
	}
	sort.Slice(st.times, func(i, j int) bool { return st.times[i] < st.times[j] })
	core, reach := spans(st.times, matchWindow), spans(st.times, 2*matchWindow)
	inCore := func(t int64) bool {
		i := sort.Search(len(core), func(i int) bool { return core[i][1] >= t })
		return i < len(core) && core[i][0] <= t
	}
	ranged := func(base string) [][]any {
		if st.whole {
			return [][]any{{base, session}}
		}
		out := [][]any{{base + ` AND at_ms IS NULL`, session}}
		for _, r := range reach {
			out = append(out, []any{base + ` AND at_ms BETWEEN ? AND ?`, session, r[0], r[1]})
		}
		return out
	}
	var free []fact
	for _, qa := range ranged(`SELECT ` + factCols + legacyWhere + ` AND NOT EXISTS (SELECT 1 FROM requests q
	  WHERE q.fact_id = facts.id AND q.twin = 1)`) {
		if err := a.each(qa[0].(string), qa[1:], func(rs *sql.Rows) error {
			f, err := scanFact(rs)
			free = append(free, f)
			return err
		}); err != nil {
			return err
		}
	}
	undated := map[string]bool{}
	times := map[string][]int64{}
	for j := range free {
		if m := free[j].sel.model; free[j].at.ok {
			times[m] = append(times[m], free[j].at.v)
		} else {
			undated[m] = true
		}
	}
	if len(undated) > 0 && !st.whole {
		st.whole = true
		return a.settleSession(session, st)
	}
	var recs []*request
	for _, qa := range ranged(`SELECT ` + requestCols + ` FROM requests INDEXED BY requests_unresolved
	  WHERE harness = 'claude' AND session = ? AND twin = 0 AND held IN (0, 1) AND recorded = 1`) {
		if err := a.each(qa[0].(string), qa[1:], func(rs *sql.Rows) error {
			q, err := scanRequest(rs)
			recs = append(recs, q)
			return err
		}); err != nil {
			return err
		}
	}
	if len(recs) == 0 {
		return nil
	}
	anyFree := len(free) > 0
	if !anyFree && !st.whole {
		row, err := a.queryRow(`SELECT EXISTS (SELECT 1`+legacyWhere+` AND NOT EXISTS (SELECT 1 FROM requests q
		  WHERE q.fact_id = facts.id AND q.twin = 1))`, session)
		if err != nil {
			return err
		}
		if err := row.Scan(&anyFree); err != nil {
			return err
		}
	}
	for _, ts := range times {
		sort.Slice(ts, func(i, j int) bool { return ts[i] < ts[j] })
	}
	near := func(q *request) bool {
		if undated[q.model] || !q.at.ok {
			return undated[q.model] || anyFree
		}
		ts := times[q.model]
		i := sort.Search(len(ts), func(i int) bool { return ts[i] >= q.at.v-matchWindow })
		return i < len(ts) && ts[i] <= q.at.v
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].id < recs[j].id })
	for _, q := range recs {
		a.stored[[2]string{q.harness, q.id}] = *q
	}
	byKey := map[matchKey][]int{}
	for j := range free {
		f := &free[j]
		k := matchKey{f.sel.model, f.tok[tIn], f.tok[tOut], f.tok[tCR], cwTotal(f.tok)}
		byKey[k] = append(byKey[k], j)
	}
	fits := make([][]int, len(recs))
	back := make([]int, len(free))
	for i, q := range recs {
		for _, j := range byKey[matchKey{q.model, q.r[rIn], q.r[rOut], q.r[rCR], q.r[rCW]}] {
			if tokenMatch(q, &free[j]) {
				fits[i] = append(fits[i], j)
				back[j]++
			}
		}
	}
	for i, q := range recs {
		if !st.whole && q.at.ok && !inCore(q.at.v) {
			continue
		}
		switch {
		case len(fits[i]) == 1 && back[fits[i][0]] == 1:
			f := free[fits[i][0]]
			q.t, q.tTerminal = f.tok, f.terminal
			nf := f
			foldRecord(&nf, q)
			if err := a.writeFact(&f, true, &nf); err != nil {
				return err
			}
			err = a.twin(q, &nf, true)
		case near(q):
			err = a.hold(q, len(fits[i]) > 0)
		case q.factID == 0:
			err = a.background(q, st.workspace)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func scanRequest(rs *sql.Rows) (*request, error) {
	var q request
	var at, factID sql.NullInt64
	var r [nRec]sql.NullInt64
	var t [nTok]sql.NullInt64
	err := rs.Scan(&q.harness, &q.id, &factID, &q.twin, &q.recorded, &q.querySource, &q.session, &at, &q.model, &q.wire,
		&q.bedrock, &r[rIn], &r[rOut], &r[rCR], &r[rCW], &t[tIn], &t[tOut], &t[tCR], &t[tW5], &t[tW1], &t[tUn],
		&q.tTerminal, &q.tokenMismatch, &q.channelMismatch, &q.byTokens, &q.held, &q.ambiguous, &q.idConflict)
	q.at, q.factID = fromNull(at), factID.Int64
	for i := range r {
		q.r[i] = fromNull(r[i])
	}
	for i := range t {
		q.t[i] = fromNull(t[i])
	}
	return &q, err
}

// hold keeps a record without a fact, dropping its background fact if it had one.
func (a *applier) hold(q *request, ambiguous bool) error {
	background := q.factID
	q.factID, q.held, q.ambiguous = 0, true, ambiguous
	if err := a.saveRequest(q); err != nil {
		return err
	}
	if background != 0 {
		return a.dropFact(background)
	}
	return nil
}

// background gives a record its own fact: a worker's call goes to the session's unlinked worker run,
// any other to the session's main run.
func (a *applier) background(q *request, workspace string) error {
	k := event.RunKey{Harness: event.Claude, Session: q.session}
	if strings.HasPrefix(q.querySource, "agent:") {
		k.Agent = UnlinkedWorkerAgent
	}
	ws, err := a.sessionWorkspace(q.session)
	if err != nil {
		return err
	}
	if ws == "" {
		ws = workspace
	}
	r, err := a.run(k, k.Agent != "", ws)
	if err != nil {
		return err
	}
	nf := fact{harness: q.harness, responseID: BackgroundPrefix + q.id, runID: r.id, workspace: r.workspace,
		role: r.role, at: q.at, sel: modelSel{true, q.at, q.model, q.wire, "", false}, bedrock: q.bedrock,
		terminal: true, tok: q.recordTokens(), claims: 1}
	if err := a.writeFact(&fact{}, false, &nf); err != nil {
		return err
	}
	if err := a.writeClaims(nf.id, []int64{r.id}, map[int64]nint{r.id: q.at}); err != nil {
		return err
	}
	q.factID, q.held, q.ambiguous = nf.id, false, false
	return a.saveRequest(q)
}

// sessionWorkspace is the label of a Claude session's main run, "" when none is known.
func (a *applier) sessionWorkspace(session string) (string, error) {
	if r, ok := a.runs[event.RunKey{Harness: event.Claude, Session: session}]; ok {
		return r.workspace, nil
	}
	row, err := a.queryRow(`SELECT workspace FROM runs WHERE harness = 'claude' AND session_id = ? AND agent_id = ''`, session)
	if err != nil {
		return "", err
	}
	var ws string
	if err := row.Scan(&ws); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return ws, nil
}

// adopt gives a Claude session's unlabeled runs, and their facts, the label a transcript brings.
func (a *applier) adopt(session, workspace string) error {
	var ids []int64
	if err := a.each(`SELECT id FROM runs WHERE harness = 'claude' AND session_id = ? AND workspace = ''`, []any{session},
		func(rs *sql.Rows) error {
			var id int64
			ids = append(ids, id)
			return rs.Scan(&ids[len(ids)-1])
		}); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := a.exec(`UPDATE runs SET workspace = ? WHERE id = ?`, workspace, id); err != nil {
			return err
		}
		if r, ok := a.byID[id]; ok {
			r.workspace = workspace
		}
		var facts []fact
		if err := a.each(`SELECT `+factCols+` FROM facts WHERE run_id = ?`, []any{id}, func(rs *sql.Rows) error {
			f, err := scanFact(rs)
			facts = append(facts, f)
			return err
		}); err != nil {
			return err
		}
		for i := range facts {
			nf := facts[i]
			nf.workspace = workspace
			if err := a.writeFact(&facts[i], true, &nf); err != nil {
				return err
			}
		}
	}
	for k, r := range a.runs {
		if k.Harness == event.Claude && k.Session == session && r.workspace == "" {
			r.workspace = workspace
		}
	}
	return nil
}

// each runs a query in the transaction and calls fn per row.
func (a *applier) each(q string, args []any, fn func(*sql.Rows) error) error {
	rs, err := a.tx.QueryContext(a.ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		if err := fn(rs); err != nil {
			return err
		}
	}
	return rs.Err()
}
