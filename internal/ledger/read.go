package ledger

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/price"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

// ErrReadFailed is any read error that is not a refusal.
var ErrReadFailed = errors.New("ledger-read-failed")

const (
	maxSessions = 1000 // coordinator list cap
	maxDepth    = 8    // tree depth limit
)

// Flag codes, in sorted order.
const (
	flagOlder     = "older-than-catalog"
	flagNoRequest = "request-not-recorded"
	flagDiffers   = "resolved-differs-from-observed"
	flagSeveral   = "several-observed-models"
)

var allFlags = []string{flagOlder, flagNoRequest, flagDiffers, flagSeveral}

func readErr(err error) error {
	var we *wire.Error
	var ce *codedError
	if err == nil || errors.As(err, &we) || errors.As(err, &ce) {
		return err
	}
	return coded(ErrReadFailed, err)
}

func refusal(status int, code string) error { return &wire.Error{Status: status, Code: code} }

// sums are counters in contribution order (cResponses ... cModelInferred).
type sums [nContrib]int64

func (s *sums) add(o sums) {
	for i := range s {
		s[i] += o[i]
	}
}

// usage is the metered block with its subscription sibling.
func (s sums) usage() wire.Usage {
	known := price.FormatUSD(s[cCost])
	u := wire.Usage{
		Responses: s[cResponses] - s[cSubResponses],
		Tokens: wire.Tokens{Input: s[cIn], Output: s[cOut], CacheRead: s[cCR], CacheWrite5m: s[cW5],
			CacheWrite1h: s[cW1], CacheWriteUnsplit: s[cUn]},
		KnownCostUSD: known, Unpriced: s[cUnpriced], NonTerminal: s[cNonTerminal], UnknownCounter: s[cUnknown],
		RouteAssumed: s[cRouteAssumed], DurationInferred: s[cInferred], ProviderUnknown: s[cProviderUnknown],
		Subscription: wire.Subscription{Responses: s[cSubResponses],
			Tokens: wire.Tokens{Input: s[cSubIn], Output: s[cSubOut], CacheRead: s[cSubCR], CacheWrite5m: s[cSubW5],
				CacheWrite1h: s[cSubW1], CacheWriteUnsplit: s[cSubUn]},
			NonTerminal: s[cSubNonTerminal], UnknownCounter: s[cSubUnknown],
			KnownCostUSD: price.FormatUSD(s[cSubCost]), Priced: s[cSubPriced], Unpriced: s[cSubUnpriced]},
	}
	if s[cUnpriced] == 0 {
		u.CostUSD = &known
	}
	if s[cSubUnpriced] == 0 {
		sub := u.Subscription.KnownCostUSD
		u.Subscription.CostUSD = &sub
	}
	return u
}

func (s *sums) ptrs() []any {
	out := make([]any, nContrib)
	for i := range s {
		out[i] = &s[i]
	}
	return out
}

// factSums folds facts exactly as their contributions do; factSumsV4 is the fold of the schema 4 columns.
var factSums = factSumsV4 + `, coalesce(sum(model_inferred = 1), 0), ` + subPriceSums

// subPriceSums folds the schema 6 subscription price columns: the cost, priced and unpriced counts of the
// subscription facts of a per-token provider.
var subPriceSums = strings.Join(subPriceExprs[:], ", ")

// subPriceExprs are subPriceSums' three sums, in subPriceCols order.
var subPriceExprs = [3]string{`coalesce(sum(CASE WHEN ` + perTokenSQL + ` THEN cost_pico END), 0)`,
	`coalesce(sum(` + perTokenSQL + ` AND priced = 1), 0)`, `coalesce(sum(` + perTokenSQL + ` AND priced = 0), 0)`}

// perTokenSQL is pricedSubscription on facts columns.
var perTokenSQL = func() string {
	ids := make([]string, 0, len(perTokenProviders))
	for p := range perTokenProviders {
		ids = append(ids, "'"+p+"'")
	}
	sort.Strings(ids)
	return `(channel = 'subscription' AND other_provider IN (` + strings.Join(ids, ", ") + `))`
}()

const factSumsV4 = `count(*), coalesce(sum(CASE WHEN channel = 'metered' THEN input END), 0),
 coalesce(sum(CASE WHEN channel = 'metered' THEN output END), 0), coalesce(sum(CASE WHEN channel = 'metered' THEN cache_read END), 0),
 coalesce(sum(CASE WHEN channel = 'metered' THEN cw5m END), 0), coalesce(sum(CASE WHEN channel = 'metered' THEN cw1h END), 0),
 coalesce(sum(CASE WHEN channel = 'metered' AND cw5m IS NULL AND cw1h IS NULL THEN cw_unsplit END), 0),
 coalesce(sum(CASE WHEN channel = 'metered' AND priced = 1 THEN cost_pico END), 0),
 coalesce(sum(channel = 'metered' AND priced = 0), 0), coalesce(sum(channel = 'metered' AND terminal = 0), 0),
 coalesce(sum(channel = 'metered' AND unknown_counter = 1), 0), coalesce(sum(channel = 'metered' AND route_assumed = 1), 0),
 coalesce(sum(channel = 'metered' AND duration_inferred = 1), 0), coalesce(sum(channel = 'metered' AND bedrock = 0), 0),
 coalesce(sum(channel = 'subscription'), 0), coalesce(sum(CASE WHEN channel = 'subscription' THEN input END), 0),
 coalesce(sum(CASE WHEN channel = 'subscription' THEN output END), 0),
 coalesce(sum(CASE WHEN channel = 'subscription' THEN cache_read END), 0),
 coalesce(sum(CASE WHEN channel = 'subscription' THEN cw5m END), 0), coalesce(sum(CASE WHEN channel = 'subscription' THEN cw1h END), 0),
 coalesce(sum(CASE WHEN channel = 'subscription' AND cw5m IS NULL AND cw1h IS NULL THEN cw_unsplit END), 0),
 coalesce(sum(channel = 'subscription' AND terminal = 0), 0), coalesce(sum(channel = 'subscription' AND unknown_counter = 1), 0)`

func rollupSums(prefix string) string {
	parts := make([]string, len(rollupNames))
	for i, n := range rollupNames {
		parts[i] = "coalesce(sum(" + prefix + n + "), 0)"
	}
	return strings.Join(parts, ", ")
}

// span is a half-open range in Unix milliseconds; an unknown end is open.
type span struct{ from, to nint }

func (s span) lo() int64 {
	if s.from.ok {
		return s.from.v
	}
	return math.MinInt64
}

func (s span) hi() int64 {
	if s.to.ok {
		return s.to.v
	}
	return math.MaxInt64
}

func (s span) open() bool { return !s.from.ok && !s.to.ok }

func msOf(t *time.Time) nint {
	if t == nil {
		return nint{}
	}
	return some(t.UnixMilli())
}

func instantOf(n nint) *wire.Instant { return wire.FromMS(n.ptr()) }

func rangeOf(s span, source string) wire.Range {
	return wire.Range{From: instantOf(s.from), To: instantOf(s.to), Source: source}
}

var bedrockVersion = regexp.MustCompile(`-v\d+:\d+$`)

// normModel applies Trap 18, plus the Bedrock version suffix the plan's own example resolves to.
func normModel(m string) string {
	m = strings.TrimSuffix(m, "[1m]")
	for again := true; again; {
		again = false
		for _, p := range []string{"global.", "us.", "in.", "eu.", "apac.", "anthropic."} {
			if strings.HasPrefix(m, p) {
				m, again = strings.TrimPrefix(m, p), true
			}
		}
	}
	return bedrockVersion.ReplaceAllString(m, "")
}

// answer is one read transaction: every number in one answer comes from its snapshot.
type answer struct {
	ctx   context.Context
	tx    *sql.Tx
	cat   *price.Catalog
	gen   int64
	now   time.Time
	stmts map[string]*sql.Stmt
}

func (r *Reader) begin(ctx context.Context) (*answer, error) {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, readErr(err)
	}
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	a := &answer{ctx: ctx, tx: tx, cat: r.cat, now: now().UTC(), stmts: map[string]*sql.Stmt{}}
	if err := tx.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'generation'`).Scan(&a.gen); err != nil {
		a.close()
		return nil, readErr(err)
	}
	return a, nil
}

func (a *answer) close() {
	for _, s := range a.stmts {
		s.Close()
	}
	a.tx.Rollback()
}

func (a *answer) stmt(q string) (*sql.Stmt, error) {
	if s, ok := a.stmts[q]; ok {
		return s, nil
	}
	s, err := a.tx.PrepareContext(a.ctx, q)
	if err != nil {
		return nil, err
	}
	a.stmts[q] = s
	return s, nil
}

func (a *answer) row(q string, args ...any) *sql.Row {
	s, err := a.stmt(q)
	if err != nil {
		return a.tx.QueryRowContext(a.ctx, q, args...)
	}
	return s.QueryRowContext(a.ctx, args...)
}

func (a *answer) query(q string, args ...any) (*sql.Rows, error) {
	s, err := a.stmt(q)
	if err != nil {
		return nil, err
	}
	return s.QueryContext(a.ctx, args...)
}

// each runs q and calls fn per row.
func (a *answer) each(q string, args []any, fn func(*sql.Rows) error) error {
	rs, err := a.query(q, args...)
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

func (a *answer) header(rg wire.Range, cov wire.Coverage) wire.Header {
	return wire.Header{Version: wire.Version, Generation: a.gen, GeneratedAt: wire.Instant(a.now), ListEstimate: true,
		Range: rg, Coverage: cov}
}

func inList(n int) string { return strings.TrimSuffix(strings.Repeat("?, ", n), ", ") }

func strArgs(xs []string, extra ...any) []any {
	out := make([]any, 0, len(xs)+len(extra))
	for _, x := range xs {
		out = append(out, x)
	}
	return append(out, extra...)
}

// allWorkspaces lists every workspace label in files or runs.
func (a *answer) allWorkspaces() ([]string, error) {
	var out []string
	err := a.each(`SELECT workspace FROM runs UNION SELECT workspace FROM files ORDER BY 1`, nil, func(rs *sql.Rows) error {
		var w string
		err := rs.Scan(&w)
		out = append(out, w)
		return err
	})
	return out, err
}

func sortedUnique(xs []string) []string {
	out := slices.Clone(xs)
	sort.Strings(out)
	return slices.Compact(out)
}

// workspaceSums sums dated facts of the workspaces in a range: whole minutes from minute_usage, edges from facts.
func (a *answer) workspaceSums(ws []string, s span) (sums, error) {
	var total sums
	if len(ws) == 0 {
		return total, nil
	}
	in := inList(len(ws))
	factQ := `SELECT ` + factSums + ` FROM facts WHERE workspace IN (` + in + `) AND at_ms >= ? AND at_ms < ?`
	addFacts := func(lo, hi int64) error {
		if lo >= hi {
			return nil
		}
		var x sums
		if err := a.row(factQ, strArgs(ws, lo, hi)...).Scan(x.ptrs()...); err != nil {
			return err
		}
		total.add(x)
		return nil
	}
	loMin, hiMin := int64(math.MinInt64), int64(math.MaxInt64)
	if s.from.ok {
		loMin = -floorDiv(-s.from.v, 60000)
	}
	if s.to.ok {
		hiMin = floorDiv(s.to.v, 60000)
	}
	if loMin >= hiMin {
		return total, addFacts(s.lo(), s.hi())
	}
	var m sums
	if err := a.row(`SELECT `+rollupSums("")+` FROM minute_usage WHERE minute >= ? AND minute < ? AND workspace IN (`+in+`)`,
		append([]any{loMin, hiMin}, strArgs(ws)...)...).Scan(m.ptrs()...); err != nil {
		return total, err
	}
	total.add(m)
	if s.from.ok {
		if err := addFacts(s.from.v, loMin*60000); err != nil {
			return total, err
		}
	}
	if s.to.ok {
		if err := addFacts(hiMin*60000, s.to.v); err != nil {
			return total, err
		}
	}
	return total, nil
}

// coverage is design §6.4's block for the given workspaces and range.
func (a *answer) coverage(ws []string, s span) (wire.Coverage, error) {
	ws = sortedUnique(ws)
	c := wire.Coverage{Workspaces: ws, UnpricedReasons: map[string]int64{}, Statement: wire.CoverageStatement}
	if c.Workspaces == nil {
		c.Workspaces = []string{}
	}
	if len(ws) == 0 {
		return c, nil
	}
	in := inList(len(ws))
	var oldest nint
	err := a.each(`SELECT state, count(*), coalesce(sum(max(size - consumed, 0)), 0), min(mtime_ns) FROM files
	  WHERE workspace IN (`+in+`) GROUP BY state`, strArgs(ws), func(rs *sql.Rows) error {
		var state string
		var n, bytes int64
		var mt sql.NullInt64
		if err := rs.Scan(&state, &n, &bytes, &mt); err != nil {
			return err
		}
		switch FileState(state) {
		case Behind:
			c.FilesBehind, c.BytesBehind = n, bytes
			if mt.Valid {
				oldest = some(floorDiv(mt.Int64, 1e6))
			}
		case Errored:
			c.FilesError = n
		case Gone:
			c.FilesGone = n
		}
		return nil
	})
	if err != nil {
		return c, err
	}
	c.OldestUnreadModifiedAt = instantOf(oldest)
	x, err := a.workspaceSums(ws, s)
	if err != nil {
		return c, err
	}
	c.Responses = wire.CoverageCounts{NonTerminal: x[cNonTerminal] + x[cSubNonTerminal], UnknownCounter: x[cUnknown] + x[cSubUnknown],
		Unpriced: x[cUnpriced], RouteAssumed: x[cRouteAssumed], DurationInferred: x[cInferred],
		ProviderUnknown: x[cProviderUnknown], Subscription: x[cSubResponses], ModelInferred: x[cModelInferred]}
	if err := a.row(`SELECT coalesce(sum(t.undated), 0) FROM runs r JOIN run_totals t ON t.run_id = r.id
	  WHERE r.workspace IN (`+in+`)`, strArgs(ws)...).Scan(&c.Responses.Undated); err != nil {
		return c, err
	}
	err = a.each(`SELECT coalesce(reason, ''), count(*) FROM facts WHERE priced = 0 AND channel = 'metered' AND workspace IN (`+in+`)
	  AND at_ms >= ? AND at_ms < ? GROUP BY 1`, strArgs(ws, s.lo(), s.hi()), func(rs *sql.Rows) error {
		var reason string
		var n int64
		err := rs.Scan(&reason, &n)
		c.UnpricedReasons[reason] = n
		return err
	})
	return c, err
}

// SetCollector supplies the live collector block for Status; nil means not observable.
func (r *Reader) SetCollector(f func() wire.Collector) {
	if f == nil {
		r.collector.Store(nil)
		return
	}
	r.collector.Store(&f)
}

// Status answers ledger v1 status.
func (r *Reader) Status(ctx context.Context) (wire.Status, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return wire.Status{}, err
	}
	defer a.close()
	st, err := a.status()
	if err != nil {
		return wire.Status{}, readErr(err)
	}
	if f := r.collector.Load(); f != nil {
		st.Collector = (*f)()
	} else {
		reason := "not-observable"
		st.Collector = wire.Collector{Reason: &reason}
	}
	return st, nil
}

// lastCommit is when the collector last wrote to the ledger, unknown for a ledger never written.
func (a *answer) lastCommit() (nint, error) {
	var last sql.NullString
	if err := a.row(`SELECT value FROM meta WHERE key = 'last_commit_ms'`).Scan(&last); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nint{}, err
	}
	if !last.Valid {
		return nint{}, nil
	}
	ms, err := strconv.ParseInt(last.String, 10, 64)
	return some(ms), err
}

func (a *answer) status() (wire.Status, error) {
	var st wire.Status
	lastMS, err := a.lastCommit()
	if err != nil {
		return st, err
	}
	st.LastCommitAt = instantOf(lastMS)
	err = a.each(`SELECT state, count(*), coalesce(sum(max(size - consumed, 0)), 0) FROM files GROUP BY state`, nil,
		func(rs *sql.Rows) error {
			var state string
			var n, bytes int64
			if err := rs.Scan(&state, &n, &bytes); err != nil {
				return err
			}
			switch FileState(state) {
			case Behind:
				st.Files.Behind, st.BytesBehind = n, bytes
			case Current:
				st.Files.Current = n
			case Errored:
				st.Files.Error = n
			case Gone:
				st.Files.Gone = n
			}
			return nil
		})
	if err != nil {
		return st, err
	}
	if err := a.row(`SELECT coalesce(sum(skip_synthetic), 0), coalesce(sum(skip_api_error), 0), coalesce(sum(skip_malformed), 0),
	  coalesce(sum(skip_oversize), 0), coalesce(sum(skip_incomplete), 0), coalesce(sum(skip_other), 0) FROM files`).Scan(
		&st.Skips.Synthetic, &st.Skips.APIError, &st.Skips.Malformed, &st.Skips.Oversize, &st.Skips.Incomplete,
		&st.Skips.Other); err != nil {
		return st, err
	}
	if err := a.row(`SELECT coalesce(sum(recorded), 0), coalesce(sum(recorded AND twin), 0),
	  coalesce(sum(recorded AND NOT twin AND NOT held), 0), coalesce(sum(token_mismatch), 0), coalesce(sum(channel_mismatch), 0),
	  coalesce(sum(held), 0), coalesce(sum(held AND ambiguous), 0), coalesce(sum(id_conflict), 0),
	  (SELECT count(*) FROM facts f JOIN runs r ON r.id = f.run_id WHERE r.agent_id = ?)
	  FROM requests
	  WHERE recorded != 0 OR token_mismatch != 0 OR channel_mismatch != 0 OR held != 0 OR id_conflict != 0`, UnlinkedWorkerAgent).Scan(
		&st.Requests.Recorded, &st.Requests.Twinned, &st.Requests.Background, &st.Requests.TokenMismatch,
		&st.Requests.ChannelMismatch, &st.Requests.Unmatched, &st.Requests.Ambiguous, &st.Requests.IDConflict,
		&st.Requests.UnlinkedWorker); err != nil {
		return st, err
	}
	if err := a.row(`SELECT coalesce((SELECT CAST(value AS INTEGER) FROM meta WHERE key = 'dirs_capped'), 0)`).Scan(&st.DirsCapped); err != nil {
		return st, err
	}
	if err := a.row(`SELECT count(*) FROM facts WHERE claims > 1`).Scan(&st.CrossRunDuplicates); err != nil {
		return st, err
	}
	if err := a.row(`SELECT value FROM meta WHERE key = 'catalog_revision'`).Scan(&st.Catalog.Revision); err != nil {
		return st, err
	}
	if err := a.row(`SELECT (SELECT count(*) FROM facts) - (SELECT count(*) FROM facts WHERE catalog_revision = ?)`,
		st.Catalog.Revision).Scan(&st.Catalog.RepriceRemaining); err != nil {
		return st, err
	}
	st.Catalog.MixedPrices = st.Catalog.RepriceRemaining > 0
	ws, err := a.allWorkspaces()
	if err != nil {
		return st, err
	}
	cov, err := a.coverage(ws, span{})
	if err != nil {
		return st, err
	}
	st.Header = a.header(rangeOf(span{}, "none"), cov)
	return st, nil
}

// Coverage answers the coverage block for a workspace and range.
func (r *Reader) Coverage(ctx context.Context, q wire.CoverageQuery) (wire.CoverageAnswer, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return wire.CoverageAnswer{}, err
	}
	defer a.close()
	out, err := a.coverageAnswer(q)
	return out, readErr(err)
}

func (a *answer) coverageAnswer(q wire.CoverageQuery) (wire.CoverageAnswer, error) {
	s := span{msOf(q.From), msOf(q.To)}
	source := "explicit"
	if s.open() {
		source = "none"
	}
	ws := []string{q.Workspace}
	if q.Workspace == "" {
		var err error
		if ws, err = a.allWorkspaces(); err != nil {
			return wire.CoverageAnswer{}, err
		}
	}
	all, err := a.coverage(ws, s)
	if err != nil {
		return wire.CoverageAnswer{}, err
	}
	out := wire.CoverageAnswer{Header: a.header(rangeOf(s, source), all), ByWorkspace: []wire.WorkspaceCoverage{}}
	for _, w := range all.Workspaces {
		c, err := a.coverage([]string{w}, s)
		if err != nil {
			return wire.CoverageAnswer{}, err
		}
		out.ByWorkspace = append(out.ByWorkspace, wire.WorkspaceCoverage{Workspace: w, Coverage: c})
	}
	return out, nil
}

// runRow is one run with its whole-run totals.
type runRow struct {
	id                                 int64
	harness, session, agent, role, ws  string
	parent                             nint
	evidence, alias, agentType, effort string
	resolved, launchTool               string
	depth                              nint
	hasRequest, hasTotals              bool
	tot                                sums
	undated                            int64
	first, last                        nint
	models                             []string // whole run, distinct non-empty, sorted
	modelsLoaded                       bool
}

var runSel = `r.id, r.harness, r.session_id, r.agent_id, r.role, r.workspace, r.parent_run_id, coalesce(r.link_evidence, ''),
 coalesce(r.requested_alias, ''), coalesce(r.agent_type, ''), coalesce(r.requested_effort, ''), coalesce(r.resolved_model, ''),
 coalesce(r.launch_tool_use_id, ''), r.depth, r.has_request, t.run_id IS NOT NULL, ` + totalsSel() + `, coalesce(t.undated, 0),
 t.first_ms, t.last_ms`

func totalsSel() string {
	parts := make([]string, len(rollupNames))
	for i, n := range rollupNames {
		parts[i] = "coalesce(t." + n + ", 0)"
	}
	return strings.Join(parts, ", ")
}

func scanRun(rs scanner, lead ...any) (*runRow, error) {
	r := &runRow{}
	var parent, depth, first, last sql.NullInt64
	dst := append(lead, &r.id, &r.harness, &r.session, &r.agent, &r.role, &r.ws, &parent, &r.evidence, &r.alias,
		&r.agentType, &r.effort, &r.resolved, &r.launchTool, &depth, &r.hasRequest, &r.hasTotals)
	dst = append(dst, r.tot.ptrs()...)
	dst = append(dst, &r.undated, &first, &last)
	if err := rs.Scan(dst...); err != nil {
		return nil, err
	}
	r.parent, r.depth, r.first, r.last = fromNull(parent), fromNull(depth), fromNull(first), fromNull(last)
	return r, nil
}

// wholeModels loads the run's distinct non-empty observed models.
func (a *answer) wholeModels(r *runRow) ([]string, error) {
	if r.modelsLoaded {
		return r.models, nil
	}
	r.models = []string{}
	err := a.each(`SELECT DISTINCT model FROM facts WHERE run_id = ?`, []any{r.id}, func(rs *sql.Rows) error {
		var m string
		err := rs.Scan(&m)
		if m != "" {
			r.models = append(r.models, m)
		}
		return err
	})
	sort.Strings(r.models)
	r.modelsLoaded = true
	return r.models, err
}

// flags computes a run's flags over the whole run.
func (a *answer) flags(r *runRow, worker bool) ([]string, error) {
	models, err := a.wholeModels(r)
	if err != nil {
		return nil, err
	}
	out := []string{}
	norm := map[string]bool{}
	older, differs := false, false
	res := normModel(r.resolved)
	for _, m := range models {
		n := normModel(m)
		norm[n] = true
		if _, ok := a.cat.NewerInFamily(m); ok {
			older = true
		}
		if r.resolved != "" && n != res {
			differs = true
		}
	}
	if older {
		out = append(out, flagOlder)
	}
	if worker && !r.hasRequest {
		out = append(out, flagNoRequest)
	}
	if differs {
		out = append(out, flagDiffers)
	}
	if len(norm) > 1 {
		out = append(out, flagSeveral)
	}
	return out, nil
}

// inRange sums a run's facts in a range; a fully open range is the whole run, undated included.
type rangeSums struct {
	s           sums
	first, last nint
	whole       bool // equals the whole run, so whole-run models apply
}

func (a *answer) runIn(r *runRow, s span) (rangeSums, error) {
	var out rangeSums
	if !r.hasTotals {
		return out, nil
	}
	if s.open() {
		return rangeSums{r.tot, r.first, r.last, true}, nil
	}
	if !r.first.ok || r.last.v < s.lo() || r.first.v >= s.hi() {
		return out, nil
	}
	if r.undated == 0 && r.first.v >= s.lo() && r.last.v < s.hi() {
		return rangeSums{r.tot, r.first, r.last, true}, nil
	}
	var first, last sql.NullInt64
	dst := append(out.s.ptrs(), &first, &last)
	if err := a.row(`SELECT `+factSums+`, min(at_ms), max(at_ms) FROM facts WHERE run_id = ? AND at_ms >= ? AND at_ms < ?`,
		r.id, s.lo(), s.hi()).Scan(dst...); err != nil {
		return out, err
	}
	out.first, out.last = fromNull(first), fromNull(last)
	return out, nil
}

// rangeModels lists the distinct non-empty models of a run's facts in a range.
func (a *answer) rangeModels(r *runRow, s span, in rangeSums) ([]string, error) {
	if in.s[cResponses] == 0 {
		return nil, nil
	}
	if in.whole {
		return a.wholeModels(r)
	}
	var out []string
	err := a.each(`SELECT DISTINCT model FROM facts WHERE run_id = ? AND at_ms >= ? AND at_ms < ?`, []any{r.id, s.lo(), s.hi()},
		func(rs *sql.Rows) error {
			var m string
			err := rs.Scan(&m)
			if m != "" {
				out = append(out, m)
			}
			return err
		})
	return out, err
}

// Coordinators answers the coordinator list.
func (r *Reader) Coordinators(ctx context.Context, q wire.CoordinatorsQuery) (wire.Coordinators, error) {
	a, err := r.begin(ctx)
	if err != nil {
		return wire.Coordinators{}, err
	}
	defer a.close()
	out, err := a.coordinators(q)
	return out, readErr(err)
}

func (a *answer) coordinators(q wire.CoordinatorsQuery) (wire.Coordinators, error) {
	s := span{some(q.From.UnixMilli()), some(q.To.UnixMilli())}
	type tree struct {
		root *runRow
		runs []*runRow
	}
	trees, order, err := a.candidateTrees(q.Workspace, s)
	if err != nil {
		return wire.Coordinators{}, err
	}
	var ids []int64
	for _, root := range order {
		ids = append(ids, trees[root]...)
	}
	loaded, err := a.loadRuns(ids)
	if err != nil {
		return wire.Coordinators{}, err
	}
	sessions := []wire.CoordinatorSession{}
	type keyed struct {
		row  wire.CoordinatorSession
		last int64
	}
	var rows []keyed
	for _, id := range order {
		tr := tree{root: loaded[id]}
		for _, rid := range trees[id][1:] {
			tr.runs = append(tr.runs, loaded[rid])
		}
		row := wire.CoordinatorSession{SessionID: tr.root.session, Harness: tr.root.harness, Workspace: tr.root.ws,
			Flags: map[string]int64{}}
		for _, f := range allFlags {
			row.Flags[f] = 0
		}
		var first, last nint
		var coord, workers sums
		var coordModels, workerModels []string
		for i, run := range append([]*runRow{tr.root}, tr.runs...) {
			in, err := a.runIn(run, s)
			if err != nil {
				return wire.Coordinators{}, err
			}
			models, err := a.rangeModels(run, s, in)
			if err != nil {
				return wire.Coordinators{}, err
			}
			if in.s[cResponses] > 0 {
				first, last = minN(first, in.first), maxN(last, in.last)
			}
			if i == 0 {
				coord, coordModels = in.s, models
			} else if in.s[cResponses] > 0 {
				workers.add(in.s)
				workerModels = append(workerModels, models...)
				row.WorkerCount++
			}
			fl, err := a.flags(run, i > 0)
			if err != nil {
				return wire.Coordinators{}, err
			}
			for _, f := range fl {
				row.Flags[f]++
			}
		}
		if coord[cResponses]+workers[cResponses] == 0 {
			continue
		}
		if row.UnlinkedWorkerCalls, err = a.unlinkedWorkerCalls(tr.root, s); err != nil {
			return wire.Coordinators{}, err
		}
		row.FirstResponseAt, row.LastResponseAt = instantOf(first), instantOf(last)
		row.Coordinator = wire.SideUsage{Usage: coord.usage(), Models: nonNil(sortedUnique(coordModels))}
		row.Workers = wire.SideUsage{Usage: workers.usage(), Models: nonNil(sortedUnique(workerModels))}
		rows = append(rows, keyed{row, last.v})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].last != rows[j].last {
			return rows[i].last > rows[j].last
		}
		if rows[i].row.SessionID != rows[j].row.SessionID {
			return rows[i].row.SessionID < rows[j].row.SessionID
		}
		return rows[i].row.Harness < rows[j].row.Harness
	})
	out := wire.Coordinators{}
	if len(rows) > maxSessions {
		rows, out.Truncated = rows[:maxSessions], true
	}
	for _, k := range rows {
		sessions = append(sessions, k.row)
	}
	out.Sessions = sessions
	ws := []string{q.Workspace}
	if q.Workspace == "" {
		if ws, err = a.allWorkspaces(); err != nil {
			return wire.Coordinators{}, err
		}
	} else {
		w := q.Workspace
		out.Workspace = &w
	}
	cov, err := a.coverage(ws, s)
	if err != nil {
		return wire.Coordinators{}, err
	}
	source := q.Source
	if source == "" {
		source = "explicit"
	}
	out.Header = a.header(rangeOf(s, source), cov)
	return out, nil
}

// candidateTrees finds main runs with children whose tree bounds overlap the range; each tree lists its root first.
func (a *answer) candidateTrees(workspace string, s span) (map[int64][]int64, []int64, error) {
	type node struct {
		parent      nint
		root        bool
		first, last nint
	}
	nodes := map[int64]*node{}
	children := map[int64][]int64{}
	var roots []int64
	err := a.each(`SELECT r.id, r.parent_run_id, r.role = 'main' AND (?1 = '' OR r.workspace = ?1), t.first_ms, t.last_ms
	  FROM runs r LEFT JOIN run_totals t ON t.run_id = r.id ORDER BY r.id`, []any{workspace}, func(rs *sql.Rows) error {
		var id int64
		var parent, first, last sql.NullInt64
		n := &node{}
		if err := rs.Scan(&id, &parent, &n.root, &first, &last); err != nil {
			return err
		}
		n.parent, n.first, n.last = fromNull(parent), fromNull(first), fromNull(last)
		nodes[id] = n
		if n.parent.ok {
			children[n.parent.v] = append(children[n.parent.v], id)
		}
		if n.root {
			roots = append(roots, id)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	trees := map[int64][]int64{}
	var order []int64
	for _, root := range roots {
		if len(children[root]) == 0 {
			continue
		}
		members := []int64{root}
		seen := map[int64]bool{root: true}
		level := []int64{root}
		for depth := 0; depth < maxDepth && len(level) > 0; depth++ {
			var next []int64
			for _, id := range level {
				for _, c := range children[id] {
					if !seen[c] {
						seen[c] = true
						next = append(next, c)
					}
				}
			}
			members = append(members, next...)
			level = next
		}
		var lo, hi nint
		for _, id := range members {
			lo, hi = minN(lo, nodes[id].first), maxN(hi, nodes[id].last)
		}
		if !lo.ok || hi.v < s.lo() || lo.v >= s.hi() {
			continue
		}
		trees[root] = members
		order = append(order, root)
	}
	return trees, order, nil
}

const idChunk = 500

// loadRuns reads full rows for the given runs.
func (a *answer) loadRuns(ids []int64) (map[int64]*runRow, error) {
	out := map[int64]*runRow{}
	for len(ids) > 0 {
		chunk := ids[:min(idChunk, len(ids))]
		ids = ids[len(chunk):]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		in := inList(len(chunk))
		err := a.each(`SELECT `+runSel+` FROM runs r LEFT JOIN run_totals t ON t.run_id = r.id WHERE r.id IN (`+in+`)`, args,
			func(rs *sql.Rows) error {
				run, err := scanRun(rs)
				if err == nil {
					out[run.id] = run
				}
				return err
			})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func nonNil(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// UnpricedCatalogModel summarizes recent facts that failed pricing due to a missing catalog rate card.
type UnpricedCatalogModel struct {
	Provider string
	Model    string
	Count    int64
}

// UnpricedCatalogModels returns recent (at_ms >= sinceMS) facts whose pricing failed
// with reason='model-not-in-catalog' on Bedrock or a named provider (e.g. github-copilot).
func (r *Reader) UnpricedCatalogModels(ctx context.Context, sinceMS int64) ([]UnpricedCatalogModel, error) {
	rows, err := r.db.QueryContext(ctx, `
		SELECT CASE WHEN bedrock = 1 THEN 'bedrock' ELSE other_provider END AS prov,
		       model,
		       COUNT(*) AS n
		FROM facts
		WHERE at_ms >= ?
		  AND priced = 0
		  AND reason = 'model-not-in-catalog'
		  AND (bedrock = 1 OR other_provider != '')
		GROUP BY prov, model
		ORDER BY n DESC, prov ASC, model ASC
		LIMIT 20`, sinceMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnpricedCatalogModel
	for rows.Next() {
		var u UnpricedCatalogModel
		if err := rows.Scan(&u.Provider, &u.Model, &u.Count); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}
