package ledger

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
)

// nint is a nullable integer; v is 0 whenever ok is false, so values compare with ==.
type nint struct {
	v  int64
	ok bool
}

func some(v int64) nint { return nint{v, true} }

func fromPtr(p *int64) nint {
	if p == nil {
		return nint{}
	}
	return some(*p)
}

func fromNull(n sql.NullInt64) nint {
	if !n.Valid {
		return nint{}
	}
	return some(n.Int64)
}

func (n nint) arg() any {
	if !n.ok {
		return nil
	}
	return n.v
}

func (n nint) ptr() *int64 {
	if !n.ok {
		return nil
	}
	v := n.v
	return &v
}

func maxN(a, b nint) nint {
	if !a.ok || (b.ok && b.v > a.v) {
		return b
	}
	return a
}

// minN keeps the smaller known value; unknown never wins over known.
func minN(a, b nint) nint {
	if !a.ok || (b.ok && b.v < a.v) {
		return b
	}
	return a
}

// less orders unknown last.
func (n nint) lessNullLast(o nint) bool {
	if n.ok != o.ok {
		return n.ok
	}
	return n.v < o.v
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && a < 0 {
		q--
	}
	return q
}

// Counter positions in a fact's token array.
const (
	tIn = iota
	tOut
	tCR
	tW5
	tW1
	tUn
	nTok
)

// modelSel is the line the model fields come from. Lines rank first by class: a model observed on the line beats
// one carried from the session (inferred), which beats no model (blank counts as none); within a class, by
// (terminal, at, model, wire, tier), unknown time lowest. Ranking by class first keeps the order total, so the
// winner does not depend on the order lines arrive in.
type modelSel struct {
	terminal          bool
	at                nint
	model, wire, tier string
	inferred          bool // model is the pi session's carried model, not one the line recorded
}

// class is 2 for a model observed on the line, 1 for a carried one, 0 for none.
func (a modelSel) class() int {
	switch {
	case strings.TrimSpace(a.model) == "":
		return 0
	case a.inferred:
		return 1
	}
	return 2
}

func (a modelSel) less(b modelSel) bool {
	if ca, cb := a.class(), b.class(); ca != cb {
		return ca < cb
	}
	if a.terminal != b.terminal {
		return !a.terminal
	}
	if a.at != b.at {
		return !a.at.ok || (b.at.ok && a.at.v < b.at.v)
	}
	if a.model != b.model {
		return a.model < b.model
	}
	if a.wire != b.wire {
		return a.wire < b.wire
	}
	if a.tier != b.tier {
		return a.tier < b.tier
	}
	return !a.inferred && b.inferred
}

// provider is the provider evidence of a line, or of the lines folded so far.
type provider struct {
	bedrock bool
	other   string // a provider other than Bedrock, as fact.otherProvider; "" none
}

func (p provider) less(q provider) bool {
	if p.bedrock != q.bedrock {
		return !p.bedrock
	}
	return p.other < q.other
}

// pick folds one more line, selection b with provider evidence q, into selection a with evidence p. Recorded
// evidence accumulates: Bedrock from any line, the first other provider. A carried model brings its own
// provider, so when an inferred selection wins the provider is that line's alone, and an inferred line that
// loses adds nothing; two inferences that tie on every model field are ordered by their provider.
func pick(a modelSel, p provider, b modelSel, q provider) (modelSel, provider) {
	w, wp := a, p
	if a.less(b) || (a == b && a.inferred && p.less(q)) {
		w, wp = b, q
	}
	if a.inferred || b.inferred {
		return w, wp
	}
	or := provider{p.bedrock || q.bedrock, p.other}
	if or.other == "" {
		or.other = q.other
	}
	return w, or
}

// fact mirrors one facts row; it is comparable with ==.
type fact struct {
	id                     int64
	harness, responseID    string
	runID                  int64
	workspace, role        string
	at                     nint
	sel                    modelSel
	bedrock, terminal      bool
	tok                    [nTok]nint
	priced                 bool
	cost                   int64
	reason, rateID         string
	revision, route        string
	routeAssumed, inferred bool
	longContext, unknown   bool
	claims                 int64
	channel                string
	otherProvider          string // a provider other than Bedrock the harness recorded; "" none
	responseKind           string // assistant | compaction | compaction_failed | ...
}

// Billing channels: how a response is paid for, as far as the history shows.
const (
	chanMetered      = "metered"      // priced per token at Bedrock list
	chanSubscription = "subscription" // counted in tokens; priced only for a per-token provider, apart from metered cost
)

// channelOf decides a response's billing channel: a response without Bedrock evidence is subscription when it
// is Claude Code's or the harness recorded another provider for it. Bedrock evidence always wins.
// Changing it, inferredTier or unsplitDuration changes prices with no catalog change: bump advanceRules.
func channelOf(harness string, bedrock bool, otherProvider string) string {
	if !bedrock && (harness == string(event.Claude) || otherProvider != "") {
		return chanSubscription
	}
	return chanMetered
}

// perTokenProviders maps each provider other than Bedrock that bills per token at published per-model rates
// to the catalog route holding those rates (the catalog's provider_entries). A subscription response sent to
// one of them is priced at that route: its cost is a list-price estimate summed beside subscription tokens,
// never into metered cost, which is reconciled against the AWS bill. Changing it changes prices with no
// catalog change: bump advanceRules.
var perTokenProviders = map[string]string{"github-copilot": "copilot"}

// providerUnnamed stores a recorded non-Bedrock provider that is not a valid identifier.
const providerUnnamed = "?"

var providerID = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// boundProvider keeps an extractor's provider identifier only when it is one; any other non-empty value is
// stored as providerUnnamed, so no free text reaches the ledger and the response is still not Bedrock's.
func boundProvider(p string) string {
	if p == "" || p == providerUnnamed || providerID.MatchString(p) {
		return p
	}
	return providerUnnamed
}

// unsplitDuration is the cache write duration an unsplit count is priced at, when the rate offers it.
// Pi lines before pi recorded usage.cacheWrite1h carry only a total; this owner runs pi with
// PI_CACHE_RETENTION=long, which writes one-hour cache entries, and the Bedrock bill prices every pi
// Claude cache write at the one-hour rate. Claude Code without a split keeps the shortest duration.
func unsplitDuration(harness string) string {
	if harness == string(event.Pi) {
		return "1h"
	}
	return ""
}

// flexOnly lists the pi models the owner's bedrock-flex pi extension sends at the flex service tier,
// and when the extension began to; pi records no tier, and the bill shows these models billed as flex.
var flexOnly = []struct {
	model *regexp.Regexp
	since time.Time
}{
	{regexp.MustCompile(`(^|[.:/])moonshotai\.kimi-k3$`), time.Date(2026, 10, 5, 21, 37, 54, 0, time.UTC)},
	{regexp.MustCompile(`(^|[.:/])moonshotai\.kimi-k3\.1$`), time.Date(2026, 11, 10, 22, 9, 40, 0, time.UTC)},
}

// inferredTier is the recorded tier, else flex for a pi request the bedrock-flex extension sent as flex.
func inferredTier(harness, model, tier string, at time.Time, hasTime bool) string {
	if tier != "" || harness != string(event.Pi) || !hasTime {
		return tier
	}
	for _, f := range flexOnly {
		if f.model.MatchString(model) && !at.Before(f.since) {
			return "flex"
		}
	}
	return tier
}

// effectiveUnsplit is the unsplit count when both split counts are unknown, else unknown.
func (f *fact) effectiveUnsplit() nint {
	if f.tok[tW5].ok || f.tok[tW1].ok {
		return nint{}
	}
	return f.tok[tUn]
}

func (f *fact) unknownCounter() bool {
	t := f.tok
	return !t[tIn].ok || !t[tOut].ok || !t[tCR].ok || t[tW5].ok != t[tW1].ok ||
		(!t[tW5].ok && !t[tW1].ok && !t[tUn].ok)
}

func (f *fact) reprice(cat *price.Catalog) {
	f.channel = channelOf(f.harness, f.bedrock, f.otherProvider)
	f.revision = cat.Revision()
	if f.responseKind == event.ResponseKindCompactionFailed {
		// A failed compaction's recorded usage is not proof of billing; keep its tokens but never invent a price.
		f.priced, f.cost, f.reason, f.rateID, f.route = false, 0, "", "", ""
		if f.channel == chanMetered {
			f.reason = "failed-attempt"
		}
		f.routeAssumed, f.inferred, f.longContext = false, false, false
		return
	}
	route, perToken := perTokenProviders[f.otherProvider]
	if f.channel == chanSubscription && !perToken {
		f.priced, f.cost, f.reason, f.rateID, f.route = false, 0, "", "", ""
		f.routeAssumed, f.inferred, f.longContext = false, false, false
		return
	}
	req := price.Request{Model: f.sel.model, WireModel: f.sel.wire, Tier: f.sel.tier, HasTime: f.at.ok, Tokens: price.Tokens{
		Input: f.tok[tIn].ptr(), Output: f.tok[tOut].ptr(), CacheRead: f.tok[tCR].ptr(),
		CacheWrite5m: f.tok[tW5].ptr(), CacheWrite1h: f.tok[tW1].ptr(), CacheWriteUnsplit: f.effectiveUnsplit().ptr(),
	}, UnsplitDuration: unsplitDuration(f.harness)}
	if f.at.ok {
		req.At = time.UnixMilli(f.at.v).UTC()
	}
	var r price.Result
	if f.channel == chanSubscription {
		// A per-token provider's own published rates, by the exact model id the harness recorded.
		r = cat.PriceRoute(route, req)
	} else {
		req.Tier = inferredTier(f.harness, f.sel.model, req.Tier, req.At, f.at.ok)
		r = cat.Price(req)
	}
	f.priced, f.cost, f.reason, f.rateID = r.Priced, 0, r.Reason, r.RateID
	if r.Priced {
		f.cost = r.CostPico
	}
	f.route = r.Route
	f.routeAssumed, f.inferred, f.longContext = r.RouteAssumed, r.DurationInferred, r.LongContext
}

// pricedSubscription reports whether a subscription fact belongs to a per-token provider, so it carries a price
// or an unpriced reason like a metered fact.
func (f *fact) pricedSubscription() bool {
	_, ok := perTokenProviders[f.otherProvider]
	return f.channel == chanSubscription && ok
}

const factCols = `id, harness, response_id, run_id, workspace, role, at_ms, model, wire_model, tier, model_terminal,
 model_at_ms, bedrock, terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit, priced, cost_pico,
 coalesce(reason, ''), coalesce(rate_id, ''), catalog_revision, route, route_assumed, duration_inferred,
 long_context, unknown_counter, claims, channel, other_provider, model_inferred, response_kind`

func scanFact(r scanner) (fact, error) {
	var f fact
	var at, mat sql.NullInt64
	var tok [nTok]sql.NullInt64
	err := r.Scan(&f.id, &f.harness, &f.responseID, &f.runID, &f.workspace, &f.role, &at, &f.sel.model, &f.sel.wire,
		&f.sel.tier, &f.sel.terminal, &mat, &f.bedrock, &f.terminal, &tok[tIn], &tok[tOut], &tok[tCR], &tok[tW5],
		&tok[tW1], &tok[tUn], &f.priced, &f.cost, &f.reason, &f.rateID, &f.revision, &f.route, &f.routeAssumed,
		&f.inferred, &f.longContext, &f.unknown, &f.claims, &f.channel, &f.otherProvider, &f.sel.inferred, &f.responseKind)
	f.at, f.sel.at = fromNull(at), fromNull(mat)
	for i := range tok {
		f.tok[i] = fromNull(tok[i])
	}
	return f, err
}

func (f *fact) args() []any {
	return []any{f.harness, f.responseID, f.runID, f.workspace, f.role, f.at.arg(), f.sel.model, f.sel.wire, f.sel.tier,
		b2i(f.sel.terminal), f.sel.at.arg(), b2i(f.bedrock), b2i(f.terminal), f.tok[tIn].arg(), f.tok[tOut].arg(),
		f.tok[tCR].arg(), f.tok[tW5].arg(), f.tok[tW1].arg(), f.tok[tUn].arg(), b2i(f.priced), f.cost,
		nullStr(f.reason), nullStr(f.rateID), f.revision, f.route, b2i(f.routeAssumed), b2i(f.inferred),
		b2i(f.longContext), b2i(f.unknown), f.claims, f.channel, f.otherProvider, b2i(f.sel.inferred), f.responseKind}
}

const factValueCols = `harness, response_id, run_id, workspace, role, at_ms, model, wire_model, tier, model_terminal,
 model_at_ms, bedrock, terminal, input, output, cache_read, cw5m, cw1h, cw_unsplit, priced, cost_pico, reason,
 rate_id, catalog_revision, route, route_assumed, duration_inferred, long_context, unknown_counter, claims, channel,
 other_provider, model_inferred, response_kind`

var (
	insertFactQ = `INSERT INTO facts (` + factValueCols + `) VALUES (` + strings.TrimSuffix(strings.Repeat("?, ", 34), ", ") + `) RETURNING id`
	updateFactQ = `UPDATE facts SET (` + factValueCols + `) = (` + strings.TrimSuffix(strings.Repeat("?, ", 34), ", ") + `) WHERE id = ?`
)

const upsertPriceHistoryQ = `INSERT INTO fact_price_history (
  fact_id, catalog_revision, priced, cost_pico, reason, rate_id,
  route, route_assumed, duration_inferred, long_context, recorded_at_ms
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (fact_id, catalog_revision) DO UPDATE SET
  priced = excluded.priced,
  cost_pico = excluded.cost_pico,
  reason = excluded.reason,
  rate_id = excluded.rate_id,
  route = excluded.route,
  route_assumed = excluded.route_assumed,
  duration_inferred = excluded.duration_inferred,
  long_context = excluded.long_context,
  recorded_at_ms = excluded.recorded_at_ms`

func (a *applier) recordPriceHistory(f *fact) error {
	_, err := a.exec(upsertPriceHistoryQ,
		f.id, f.revision, b2i(f.priced), f.cost, nullStr(f.reason), nullStr(f.rateID),
		f.route, b2i(f.routeAssumed), b2i(f.inferred), b2i(f.longContext), time.Now().UnixMilli())
	return err
}

// Contribution value positions, in rollupCols order; responses counts both channels, the next
// thirteen metered responses only, the sub ones subscription responses only, and model-inferred both channels.
// The sub cost, priced and unpriced positions count only the subscription facts of a per-token provider.
const (
	cResponses = iota
	cIn
	cOut
	cCR
	cW5
	cW1
	cUn
	cCost
	cUnpriced
	cNonTerminal
	cUnknown
	cRouteAssumed
	cInferred
	cProviderUnknown
	cSubResponses
	cSubIn
	cSubOut
	cSubCR
	cSubW5
	cSubW1
	cSubUn
	cSubNonTerminal
	cSubUnknown
	cModelInferred
	cSubCost
	cSubPriced
	cSubUnpriced
	nContrib
)

const subRollupCols = `sub_responses, sub_input, sub_output, sub_cache_read, sub_cw5m, sub_cw1h, sub_cw_unsplit,
 sub_non_terminal, sub_unknown_counter`

// rollupColsV4 are the rollup columns through schema 4; schema 5 added model_inferred.
const rollupColsV4 = `responses, input, output, cache_read, cw5m, cw1h, cw_unsplit, cost_pico, unpriced, non_terminal,
 unknown_counter, route_assumed, duration_inferred, provider_unknown, ` + subRollupCols

// rollupColsV5 are the rollup columns through schema 5; schema 6 added the subscription price columns.
const rollupColsV5 = rollupColsV4 + `, model_inferred`

const subPriceCols = `sub_cost_pico, sub_priced, sub_unpriced`

const rollupCols = rollupColsV5 + `, ` + subPriceCols

var rollupNames = strings.Fields(strings.ReplaceAll(rollupCols, ",", ""))

type minuteKey struct {
	minute                          int64
	workspace, harness, model, role string
}

// contrib is what one fact adds to its minute row and its run row.
type contrib struct {
	runID int64
	dated bool
	key   minuteKey
	v     [nContrib]int64
}

func contribOf(f *fact) contrib {
	c := contrib{runID: f.runID, dated: f.at.ok}
	if c.dated {
		c.key = minuteKey{floorDiv(f.at.v, 60000), f.workspace, f.harness, f.sel.model, f.role}
	}
	c.v[cResponses] = 1
	c.v[cModelInferred] = b2i(f.sel.inferred)
	if f.channel == chanSubscription {
		c.v[cSubResponses] = 1
		c.v[cSubIn], c.v[cSubOut], c.v[cSubCR] = f.tok[tIn].v, f.tok[tOut].v, f.tok[tCR].v
		c.v[cSubW5], c.v[cSubW1], c.v[cSubUn] = f.tok[tW5].v, f.tok[tW1].v, f.effectiveUnsplit().v
		c.v[cSubNonTerminal] = b2i(!f.terminal)
		c.v[cSubUnknown] = b2i(f.unknown)
		if f.pricedSubscription() {
			c.v[cSubCost] = f.cost
			c.v[cSubPriced] = b2i(f.priced)
			c.v[cSubUnpriced] = b2i(!f.priced)
		}
		return c
	}
	c.v[cIn], c.v[cOut], c.v[cCR] = f.tok[tIn].v, f.tok[tOut].v, f.tok[tCR].v
	c.v[cW5], c.v[cW1], c.v[cUn] = f.tok[tW5].v, f.tok[tW1].v, f.effectiveUnsplit().v
	c.v[cCost] = f.cost
	c.v[cUnpriced] = b2i(!f.priced)
	c.v[cNonTerminal] = b2i(!f.terminal)
	c.v[cUnknown] = b2i(f.unknown)
	c.v[cRouteAssumed] = b2i(f.routeAssumed)
	c.v[cInferred] = b2i(f.inferred)
	c.v[cProviderUnknown] = b2i(!f.bedrock)
	return c
}

type runDelta struct {
	v       [nContrib]int64
	undated int64
}

type runInfo struct {
	id              int64
	session, agent  string
	workspace, role string
	created         bool
}

// obs folds the lines of one batch that mention one response.
type obs struct {
	harness         event.Harness
	id              string
	tok             [nTok]nint
	terminal        bool
	bedrock         bool
	otherProvider   string // first provider other than Bedrock a line recorded; "" none
	at              nint
	sel             modelSel
	claims          map[int64]nint // run id -> earliest timestamp from that run
	runOrder        []int64
	requestID       string   // first provider request id a line named; "" none
	extraRequestIDs []string // additional distinct provider request ids for multi-request aggregated facts
	responseKind    string   // first non-empty response kind a line recorded; "" none
}

// applier holds one transaction's state: run cache, pending rollup deltas, runs to relink.
type applier struct {
	ctx        context.Context
	tx         *sql.Tx
	cat        *price.Catalog
	baseStmts  map[string]*sql.Stmt
	stmts      map[string]*sql.Stmt
	runs       map[event.RunKey]*runInfo
	byID       map[int64]*runInfo
	minutes    map[minuteKey]*[nContrib]int64
	totals     map[int64]*runDelta
	bounds     map[int64]bool
	relink     map[int64]bool
	stored     map[[2]string]request // requests rows as last loaded or saved
	settle     map[string]settling   // Claude sessions to settle
	dirtyFacts map[int64]struct{}
	facts      int
}

func newApplier(ctx context.Context, tx *sql.Tx, cat *price.Catalog, baseStmts map[string]*sql.Stmt) *applier {
	return &applier{ctx: ctx, tx: tx, cat: cat, baseStmts: baseStmts, stmts: map[string]*sql.Stmt{}, runs: map[event.RunKey]*runInfo{},
		byID: map[int64]*runInfo{}, minutes: map[minuteKey]*[nContrib]int64{}, totals: map[int64]*runDelta{},
		bounds: map[int64]bool{}, relink: map[int64]bool{}, stored: map[[2]string]request{}, settle: map[string]settling{},
		dirtyFacts: map[int64]struct{}{}}
}

func (a *applier) markDirtyFact(id int64) {
	if id > 0 {
		a.dirtyFacts[id] = struct{}{}
	}
}

func (a *applier) close() {
	for _, s := range a.stmts {
		s.Close()
	}
}

func (a *applier) stmt(q string) (*sql.Stmt, error) {
	if s, ok := a.stmts[q]; ok {
		return s, nil
	}
	if base, ok := a.baseStmts[q]; ok {
		s := a.tx.StmtContext(a.ctx, base)
		a.stmts[q] = s
		return s, nil
	}
	s, err := a.tx.PrepareContext(a.ctx, q)
	if err != nil {
		return nil, err
	}
	a.stmts[q] = s
	return s, nil
}

func (a *applier) exec(q string, args ...any) (sql.Result, error) {
	s, err := a.stmt(q)
	if err != nil {
		return nil, err
	}
	return s.ExecContext(a.ctx, args...)
}

func (a *applier) queryRow(q string, args ...any) (*sql.Row, error) {
	s, err := a.stmt(q)
	if err != nil {
		return nil, err
	}
	return s.QueryRowContext(a.ctx, args...), nil
}

func (a *applier) query(q string, args ...any) (*sql.Rows, error) {
	s, err := a.stmt(q)
	if err != nil {
		return nil, err
	}
	return s.QueryContext(a.ctx, args...)
}

// run returns the run for a key, creating it with a structural role (Trap 9) and the file's workspace.
func (a *applier) run(k event.RunKey, subagent bool, workspace string) (*runInfo, error) {
	if r, ok := a.runs[k]; ok {
		return r, nil
	}
	role := "main"
	if subagent {
		role = "subagent"
	}
	r := &runInfo{session: k.Session, agent: k.Agent}
	row, err := a.queryRow(insertRunQ,
		string(k.Harness), k.Session, k.Agent, role, workspace)
	if err != nil {
		return nil, err
	}
	err = row.Scan(&r.id, &r.workspace, &r.role)
	if errors.Is(err, sql.ErrNoRows) {
		if row, err = a.queryRow(selectRunByKeyQ,
			string(k.Harness), k.Session, k.Agent); err != nil {
			return nil, err
		}
		err = row.Scan(&r.id, &r.workspace, &r.role)
	} else if err == nil {
		r.created = true
	}
	if err != nil {
		return nil, err
	}
	a.runs[k], a.byID[r.id] = r, r
	a.relink[r.id] = true
	if k.Harness == event.Claude && r.workspace == "" && workspace != "" {
		if err := a.adopt(k.Session, workspace); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// runByID loads a run's identity for owner ordering and the fact's copied fields.
func (a *applier) runByID(id int64) (*runInfo, error) {
	if r, ok := a.byID[id]; ok {
		return r, nil
	}
	r := &runInfo{id: id}
	row, err := a.queryRow(selectRunByIDQ, id)
	if err != nil {
		return nil, err
	}
	if err := row.Scan(&r.session, &r.agent, &r.workspace, &r.role); err != nil {
		return nil, err
	}
	a.byID[id] = r
	return r, nil
}

func (a *applier) addContrib(c contrib, sign int64) {
	if c.dated {
		m := a.minutes[c.key]
		if m == nil {
			m = new([nContrib]int64)
			a.minutes[c.key] = m
		}
		for i, v := range c.v {
			m[i] += sign * v
		}
	}
	d := a.totals[c.runID]
	if d == nil {
		d = new(runDelta)
		a.totals[c.runID] = d
	}
	for i, v := range c.v {
		d.v[i] += sign * v
	}
	if !c.dated {
		d.undated += sign
	}
}

// mergeObs folds one response's observations into its stored fact.
func (a *applier) mergeObs(o *obs) error {
	row, err := a.queryRow(selectFactByKeyQ, string(o.harness), o.id)
	if err != nil {
		return err
	}
	old, err := scanFact(row)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	nf := old
	if !exists {
		if dup, err := a.hasPiRecapTwin(o); err != nil {
			return err
		} else if dup {
			return nil
		}
		nf = fact{harness: string(o.harness), responseID: o.id, at: o.at, sel: o.sel, tok: o.tok, terminal: o.terminal, bedrock: o.bedrock,
			otherProvider: o.otherProvider, responseKind: o.responseKind}
	} else {
		for i := range nf.tok {
			nf.tok[i] = maxN(nf.tok[i], o.tok[i])
		}
		nf.terminal = nf.terminal || o.terminal
		var pv provider
		nf.sel, pv = pick(nf.sel, provider{nf.bedrock, nf.otherProvider}, o.sel, provider{o.bedrock, o.otherProvider})
		nf.bedrock, nf.otherProvider = pv.bedrock, pv.other
		nf.at = minN(nf.at, o.at)
		if nf.responseKind == "" {
			nf.responseKind = o.responseKind
		}
	}

	// Claims: stored ones merged with this batch's, then the owner chosen among them.
	claims := map[int64]nint{}
	if exists {
		rs, err := a.query(selectClaimsByFactQ, old.id)
		if err != nil {
			return err
		}
		for rs.Next() {
			var id int64
			var first sql.NullInt64
			if err := rs.Scan(&id, &first); err != nil {
				rs.Close()
				return err
			}
			claims[id] = fromNull(first)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return err
		}
	}
	var changedClaims []int64
	for _, id := range o.runOrder {
		prev, had := claims[id]
		next := o.claims[id]
		if had {
			next = minN(prev, next)
		}
		if !had || next != prev {
			claims[id] = next
			changedClaims = append(changedClaims, id)
		}
	}
	var owner *runInfo
	var ownerFirst nint
	for id, first := range claims {
		r, err := a.runByID(id)
		if err != nil {
			return err
		}
		if owner == nil || first.lessNullLast(ownerFirst) ||
			(first == ownerFirst && (r.session < owner.session || (r.session == owner.session && r.agent < owner.agent))) {
			owner, ownerFirst = r, first
		}
	}
	nf.runID, nf.workspace, nf.role = owner.id, owner.workspace, owner.role
	nf.claims = int64(len(claims))
	q, err := a.requestFor(o, &old, exists)
	if err != nil {
		return err
	}
	if q != nil {
		if o.requestID != "" && (!q.twin || q.byTokens) && exists {
			a.unsettled(owner.session, owner.workspace, old.at)
		}
		foldRecord(&nf, q)
	} else if o.harness == event.Claude && !exists {
		a.unsettled(owner.session, owner.workspace, nf.at)
	}
	if err := a.writeFact(&old, exists, &nf); err != nil {
		return err
	}
	if q != nil {
		if err := a.twin(q, &nf, q.byTokens && o.requestID == ""); err != nil {
			return err
		}
	} else if o.harness == event.Pi {
		if o.requestID != "" {
			if _, err := a.exec(insertPiRequestQ, o.requestID, nf.id); err != nil {
				return err
			}
			if exists {
				a.markDirtyFact(nf.id)
			}
		}
		for _, rid := range o.extraRequestIDs {
			if rid == "" || rid == o.requestID {
				continue
			}
			if _, err := a.exec(insertPiRequestQ, rid, nf.id); err != nil {
				return err
			}
			if exists {
				a.markDirtyFact(nf.id)
			}
		}
	}
	return a.writeClaims(nf.id, changedClaims, claims)
}

// hasPiRecapTwin reports whether an incoming Pi recap fact already has its
// twin in facts. Newer Pi writes recap usage both to <session>.jsonl
// (response_kind='recap') and to <session>.jsonl.recap-usage.jsonl
// (response_id containing ':recap:'). Deduplicating across the pair preserves
// backwards compatibility with older sessions that only wrote the sidecar and
// future sessions that only write the inline usage row.
func (a *applier) hasPiRecapTwin(o *obs) (bool, error) {
	if o.harness != event.Pi || !o.at.ok || len(o.runOrder) == 0 {
		return false, nil
	}
	isSidecar := strings.Contains(o.id, ":recap:")
	isInline := o.responseKind == "recap"
	if !isSidecar && !isInline {
		return false, nil
	}
	const qSidecar = `SELECT 1 FROM facts WHERE harness = 'pi' AND run_id = ? AND response_kind = 'recap' AND abs(at_ms - ?) <= 5000 AND model = ? AND coalesce(input, 0) = ? AND coalesce(output, 0) = ? LIMIT 1`
	const qInline = `SELECT 1 FROM facts WHERE harness = 'pi' AND run_id = ? AND response_id LIKE '%:recap:%' AND abs(at_ms - ?) <= 5000 AND model = ? AND coalesce(input, 0) = ? AND coalesce(output, 0) = ? LIMIT 1`
	q := qInline
	if isSidecar {
		q = qSidecar
	}
	var one int
	err := a.tx.QueryRowContext(a.ctx, q, o.runOrder[0], o.at.v, o.sel.model, o.tok[tIn].v, o.tok[tOut].v).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (a *applier) writeClaims(factID int64, ids []int64, claims map[int64]nint) error {
	for _, id := range ids {
		r, err := a.runByID(id)
		if err != nil {
			return err
		}
		if _, err := a.exec(upsertClaimQ,
			factID, id, claims[id].arg(), r.session); err != nil {
			return err
		}
	}
	return nil
}

const (
	insertRunQ = `INSERT INTO runs (harness, session_id, agent_id, role, workspace) VALUES (?, ?, ?, ?, ?)
	  ON CONFLICT (harness, session_id, agent_id) DO NOTHING RETURNING id, workspace, role`
	selectRunByKeyQ     = `SELECT id, workspace, role FROM runs WHERE harness = ? AND session_id = ? AND agent_id = ?`
	selectRunByIDQ      = `SELECT session_id, agent_id, workspace, role FROM runs WHERE id = ?`
	selectClaimsByFactQ = `SELECT run_id, first_ms FROM response_claims WHERE fact_id = ?`
	insertPiRequestQ    = `INSERT INTO requests (harness, request_id, fact_id, twin, recorded) VALUES ('pi', ?, ?, 1, 0)
		  ON CONFLICT (harness, request_id) DO NOTHING`
	upsertClaimQ = `INSERT INTO response_claims (fact_id, run_id, first_ms, session) VALUES (?, ?, ?, ?)
		  ON CONFLICT (fact_id, run_id) DO UPDATE SET first_ms = excluded.first_ms`
	deleteEmptyMinuteQ = `DELETE FROM minute_usage WHERE minute = ? AND workspace = ? AND harness = ? AND model = ?
			  AND role = ? AND responses = 0`
	deleteEmptyRunTotalsQ = `DELETE FROM run_totals WHERE run_id = ? AND responses = 0`
	updateRunBoundsQ      = `UPDATE run_totals SET first_ms = (SELECT min(at_ms) FROM facts WHERE run_id = ?1),
		  last_ms = (SELECT max(at_ms) FROM facts WHERE run_id = ?1) WHERE run_id = ?1`
)

var (
	selectFactByKeyQ   = `SELECT ` + factCols + ` FROM facts WHERE harness = ? AND response_id = ?`
	minuteUpsertSQL    = buildMinuteUpsertSQL()
	runTotalsUpsertSQL = buildRunTotalsUpsertSQL()
	hotApplySQL        = []string{
		insertRunQ,
		selectRunByKeyQ,
		selectRunByIDQ,
		selectFactByKeyQ,
		insertFactQ,
		updateFactQ,
		upsertPriceHistoryQ,
		selectClaimsByFactQ,
		insertPiRequestQ,
		upsertClaimQ,
		minuteUpsertSQL,
		runTotalsUpsertSQL,
		deleteEmptyMinuteQ,
		deleteEmptyRunTotalsQ,
		updateRunBoundsQ,
	}
)

func buildRollupUpdateSet() (string, string) {
	set := make([]string, len(rollupNames))
	for i, n := range rollupNames {
		set[i] = n + " = " + n + " + excluded." + n
	}
	places := strings.TrimSuffix(strings.Repeat("?, ", nContrib), ", ")
	return strings.Join(set, ", "), places
}

func buildMinuteUpsertSQL() string {
	setClause, places := buildRollupUpdateSet()
	return `INSERT INTO minute_usage (minute, workspace, harness, model, role, ` + rollupCols + `)
	  VALUES (?, ?, ?, ?, ?, ` + places + `) ON CONFLICT (minute, workspace, harness, model, role) DO UPDATE SET ` + setClause
}

func buildRunTotalsUpsertSQL() string {
	setClause, places := buildRollupUpdateSet()
	return `INSERT INTO run_totals (run_id, ` + rollupCols + `, undated) VALUES (?, ` + places + `, ?)
	  ON CONFLICT (run_id) DO UPDATE SET ` + setClause + `, undated = undated + excluded.undated`
}

// flush writes pending rollup deltas, deletes rows at zero responses (Trap 8) and recomputes run bounds (Trap 7).
func (a *applier) flush() error {
	for k, d := range a.minutes {
		if *d == ([nContrib]int64{}) {
			continue
		}
		args := make([]any, 0, 5+nContrib)
		args = append(args, k.minute, k.workspace, k.harness, k.model, k.role)
		for _, v := range d {
			args = append(args, v)
		}
		if _, err := a.exec(minuteUpsertSQL, args...); err != nil {
			return err
		}
		if d[cResponses] < 0 {
			if _, err := a.exec(deleteEmptyMinuteQ, k.minute, k.workspace, k.harness, k.model, k.role); err != nil {
				return err
			}
		}
	}
	for id, d := range a.totals {
		if *d == (runDelta{}) {
			continue
		}
		args := make([]any, 0, 2+nContrib)
		args = append(args, id)
		for _, v := range d.v {
			args = append(args, v)
		}
		args = append(args, d.undated)
		if _, err := a.exec(runTotalsUpsertSQL, args...); err != nil {
			return err
		}
		if d.v[cResponses] < 0 {
			if _, err := a.exec(deleteEmptyRunTotalsQ, id); err != nil {
				return err
			}
		}
	}
	for id := range a.bounds {
		if _, err := a.exec(updateRunBoundsQ, id); err != nil {
			return err
		}
	}
	if len(a.dirtyFacts) > 0 {
		if err := recordWireReconcileDirtyFactsTx(a.ctx, a.tx, a.dirtyFacts); err != nil {
			return err
		}
	}
	a.minutes, a.totals, a.bounds, a.dirtyFacts = map[minuteKey]*[nContrib]int64{}, map[int64]*runDelta{}, map[int64]bool{}, map[int64]struct{}{}
	return nil
}

// apply runs Apply's steps inside the caller's transaction and returns the facts changed.
func (a *applier) apply(b Batch) (int, error) {
	cur, found, err := loadCursor(a.ctx, a.tx, Cursor{ID: b.Cursor.ID})
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, coded(ErrWriteFailed, errCursorUnknown)
	}
	workspace := cur.Workspace
	if workspace == "" || reclassified(cur, b.Cursor) {
		workspace = b.Cursor.Workspace
	}

	// pi role comes from the header naming a parent, here or on an earlier batch of the file.
	piParent := map[string]bool{}
	if b.Cursor.Subagent && b.Cursor.Session != "" {
		piParent[b.Cursor.Session] = true
	}
	for _, l := range b.Lines {
		if l.Header != nil && l.Header.ParentSession != "" {
			piParent[l.Header.Session] = true
		}
	}
	subagent := func(k event.RunKey) bool {
		if k.Harness == event.Pi {
			return piParent[k.Session]
		}
		return k.Agent != ""
	}

	var skips Skips
	pending := map[[2]string]*obs{}
	var order []*obs
	var tools []launchRef
	var records []event.Record
	piTouched := false
	for _, l := range b.Lines {
		switch l.Skip {
		case event.SkipSynthetic:
			skips.Synthetic++
		case event.SkipAPIError:
			skips.APIError++
		case event.SkipMalformed:
			skips.Malformed++
		case event.SkipOversize:
			skips.Oversize++
		case event.SkipIncomplete:
			skips.Incomplete++
		case event.SkipOther:
			skips.Other++
		}
		records = append(records, l.Records...)
		if h := l.Header; h != nil && h.Session != "" {
			k := event.RunKey{Harness: event.Pi, Session: h.Session}
			r, err := a.run(k, subagent(k), workspace)
			if err != nil {
				return 0, err
			}
			piTouched = true
			if h.ParentSession != "" {
				if _, err := a.exec(`UPDATE runs SET parent_ref = ? WHERE id = ? AND parent_ref IS NOT ?`, h.ParentSession, r.id, h.ParentSession); err != nil {
					return 0, err
				}
			}
		}
		for _, resp := range l.Responses {
			if resp.ID == "" {
				continue
			}
			r, err := a.run(resp.Run, subagent(resp.Run), workspace)
			if err != nil {
				return 0, err
			}
			if r.created && resp.Run.Harness == event.Pi {
				piTouched = true
			}
			key := [2]string{string(resp.Run.Harness), resp.ID}
			o := pending[key]
			var at nint
			if resp.HasTime {
				at = some(resp.At.UnixMilli())
			}
			tok := [nTok]nint{fromPtr(resp.Tokens.Input), fromPtr(resp.Tokens.Output), fromPtr(resp.Tokens.CacheRead),
				fromPtr(resp.Tokens.CacheWrite5m), fromPtr(resp.Tokens.CacheWrite1h), fromPtr(resp.Tokens.CacheWriteUnsplit)}
			sel := modelSel{resp.Terminal, at, resp.Model, resp.WireModel, resp.Tier, resp.ModelInferred}
			if o == nil {
				o = &obs{harness: resp.Run.Harness, id: resp.ID, tok: tok, terminal: resp.Terminal, bedrock: resp.Bedrock,
					at: at, sel: sel, claims: map[int64]nint{r.id: at}, runOrder: []int64{r.id}, requestID: resp.RequestID,
					extraRequestIDs: append([]string(nil), resp.ExtraRequestIDs...),
					responseKind:    resp.Kind}
				o.otherProvider = boundProvider(resp.OtherProvider)
				pending[key] = o
				order = append(order, o)
				continue
			}
			for i := range o.tok {
				o.tok[i] = maxN(o.tok[i], tok[i])
			}
			o.terminal = o.terminal || resp.Terminal
			var pv provider
			o.sel, pv = pick(o.sel, provider{o.bedrock, o.otherProvider}, sel, provider{resp.Bedrock, boundProvider(resp.OtherProvider)})
			o.bedrock, o.otherProvider = pv.bedrock, pv.other
			o.at = minN(o.at, at)
			if o.requestID == "" {
				o.requestID = resp.RequestID
			} else if resp.RequestID != "" && resp.RequestID != o.requestID {
				o.extraRequestIDs = appendUniqueReqID(o.extraRequestIDs, o.requestID, resp.RequestID)
			}
			for _, rid := range resp.ExtraRequestIDs {
				o.extraRequestIDs = appendUniqueReqID(o.extraRequestIDs, o.requestID, rid)
			}
			if o.responseKind == "" {
				o.responseKind = resp.Kind
			}
			if prev, ok := o.claims[r.id]; ok {
				o.claims[r.id] = minN(prev, at)
			} else {
				o.claims[r.id] = at
				o.runOrder = append(o.runOrder, r.id)
			}
		}
		for _, ln := range l.Launches {
			if ln.ToolUseID == "" {
				continue
			}
			r, err := a.run(ln.Parent, subagent(ln.Parent), workspace)
			if err != nil {
				return 0, err
			}
			var at nint
			if ln.HasTime {
				at = some(ln.At.UnixMilli())
			}
			if err := a.upsertLaunch(string(ln.Parent.Harness), ln.ToolUseID, r.id, ln.Alias, ln.AgentType, ln.Effort, at, "", ""); err != nil {
				return 0, err
			}
			tools = append(tools, launchRef{string(ln.Parent.Harness), ln.ToolUseID})
		}
		for _, res := range l.Results {
			if res.ToolUseID == "" {
				continue
			}
			r, err := a.run(res.Parent, subagent(res.Parent), workspace)
			if err != nil {
				return 0, err
			}
			if err := a.upsertLaunch(string(res.Parent.Harness), res.ToolUseID, r.id, "", "", "", nint{}, res.ChildAgent, res.ResolvedModel); err != nil {
				return 0, err
			}
			tools = append(tools, launchRef{string(res.Parent.Harness), res.ToolUseID})
		}
	}

	for _, o := range order {
		if err := a.mergeObs(o); err != nil {
			return 0, err
		}
	}
	for _, rec := range records {
		if err := a.mergeRecord(rec, workspace); err != nil {
			return 0, err
		}
	}
	sessions := make([]string, 0, len(a.settle))
	for session := range a.settle {
		sessions = append(sessions, session)
	}
	sort.Strings(sessions)
	for _, session := range sessions {
		if err := a.settleSession(session, a.settle[session]); err != nil {
			return 0, err
		}
	}
	clear(a.settle)
	if err := a.flush(); err != nil {
		return 0, err
	}
	if b.Sidecar != nil {
		if err := a.putSidecar(cur.ID, b.Sidecar); err != nil {
			return 0, err
		}
	}
	next := b.Cursor
	next.Workspace = workspace
	if !b.Reset {
		next.Skips = cur.Skips
	} else {
		next.Skips = Skips{}
	}
	next.Skips.Synthetic += skips.Synthetic
	next.Skips.APIError += skips.APIError
	next.Skips.Malformed += skips.Malformed
	next.Skips.Oversize += skips.Oversize
	next.Skips.Incomplete += skips.Incomplete
	next.Skips.Other += skips.Other
	// the stored session id must be visible to piLink during the relink
	if err := advanceCursor(a.ctx, a.tx, cur, next); err != nil {
		return 0, err
	}
	if err := a.collectRelinks(tools, piTouched && b.Cursor.Harness == event.Pi && b.Cursor.Kind == Transcript, b.Cursor.Path); err != nil {
		return 0, err
	}
	if err := a.relinkAll(); err != nil {
		return 0, err
	}

	return a.facts, nil
}

func appendUniqueReqID(dst []string, primary, cand string) []string {
	if cand == "" || cand == primary {
		return dst
	}
	for _, existing := range dst {
		if existing == cand {
			return dst
		}
	}
	return append(dst, cand)
}
