package derive

import (
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Coordination is catalog entry 10 for one window: the one payload the
// Coordination surface, GET /api/v1/coordination/* and `tokenbadger
// coordination` all render. It groups workflow_agents runs, joins paired
// sdk_observations for retries/outcomes, and prices each run and lane.
//
// One evidence base per number, never a sum across bases: run and lane tokens
// come from workflow_agents, the role split, retries and outcomes from paired
// sdk_observations, and the cross-check column carries the SDK total beside
// the transcript total instead of adding it in.
func Coordination(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) CoordinationPayload {
	paired := sdkPaired(res, f)
	pop := coordinationRuns(res, f, card, subs, paired)
	out := CoordinationPayload{
		Window:   windowOf(f),
		Runs:     pop.runs,
		Empty:    len(pop.runs) == 0,
		Projects: coordinationShares(pop.runs, paired),
		matched:  pop.lanes,
		grain:    "workflow_agent",
	}
	out.Rollups = coordinationRollups(res, f, pop, paired)
	return out
}

// RunLaneIntervalSource names the peak-concurrency interval family this
// derivation sweeps. It is deliberately not R2's SessionIntervalSource: the
// two surfaces count different units and their peaks are never compared
// across versions unlabeled (PA-R5-6).
const RunLaneIntervalSource = "run_lane_intervals_v2"

// RoleSource names where the coordinator-vs-worker split comes from. The tree
// holds no transcript ancestry (local models Pi's parentSession fields as
// fork_ancestry_unresolved), so v1 splits on the SDK frame identity that does
// exist (PA-R5-2). When transcript ancestry lands the cell switches base and
// this string changes with it.
const RoleSource = "sdk_root_vs_child_frame"

// OutcomeBasis states what "ok" means: closed without error, nothing more.
// There is no success/quality verdict in the payload and none is derivable
// from current evidence (PA/Q3).
const OutcomeBasis = "closed_without_error"

// The four denominators the strip prints beside its numbers, each naming the
// population it divides.
const (
	DenominatorRuns    = "runs_in_window"
	DenominatorSplit   = "sdk_frame_ancestry"
	DenominatorRetry   = "paired_distinct_invocations"
	DenominatorOutcome = "paired_observations"
)

// BlendedNullUnknownCost is the fallback reason a dollar is null when the
// pricer recorded no more specific one.
const BlendedNullUnknownCost = "unknown_cost"

// The three frame roles the split distinguishes (PA-R5-2). A row whose frame
// ancestry the evidence does not resolve is unknown, never a worker.
const (
	RoleCoordinator = "coordinator"
	RoleWorker      = "worker"
	RoleUnknown     = "unknown"
)

// The lane/lane-less outcomes the mix distinguishes. "abandoned" is the
// producer's "aborted" (PA-R5-4).
const (
	OutcomeOK        = "ok"
	OutcomeError     = "error"
	OutcomeAbandoned = "abandoned"
	OutcomeUnknown   = "unknown"
)

// TokenSums is one run's or lane's per-type token total. The six names are
// local.Tokens' own, so a consumer reads one spelling on both sides of the
// contract. A type is null when a contributing lane did not report it: a
// partial sum is never presented as complete.
type TokenSums struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cache_read"`
	CacheWrite *int64 `json:"cache_write"`
	Reasoning  *int64 `json:"reasoning"`
	Total      *int64 `json:"total"`
}

// Blended is one row's dollar: the blended total with its two disjoint
// components, the null reason when it has none, and the explain block a
// consumer attaches without repricing.
type Blended struct {
	Blended    *float64         `json:"blended_usd"`
	Actual     *float64         `json:"actual_usd"`
	Shadow     *float64         `json:"shadow_usd"`
	NullReason string           `json:"null_reason,omitempty"`
	Explain    *pricing.Explain `json:"explain,omitempty"`
}

// CoordinationPayload is the whole surface: the strip's rollups, the
// per-project share table, and the per-run rows with their lanes.
type CoordinationPayload struct {
	Window   Window              `json:"window"`
	Rollups  Rollups             `json:"rollups"`
	Projects []CoordinationShare `json:"projects"`
	Runs     []Run               `json:"runs"`
	Empty    bool                `json:"empty"`

	// matched and grain are the evidence facts the envelope reports; they are
	// not part of the surface payload.
	matched int
	grain   string
}

// MatchedRows is the number of included lanes the payload summed.
func (p CoordinationPayload) MatchedRows() int { return p.matched }

// EvidenceGrain is the grain those rows carry.
func (p CoordinationPayload) EvidenceGrain() string { return p.grain }

// Rollups is the strip. Every percentage is computed here and printed
// straight from its field: no renderer divides.
type Rollups struct {
	Runs              int      `json:"runs"`
	AgentsMedian      *float64 `json:"agents_median"`
	AgentsP90         *float64 `json:"agents_p90"`
	AgentsN           int      `json:"agents_n"`
	Peak              int      `json:"peak"`
	PeakAt            string   `json:"peak_at,omitempty"`
	PeakSource        string   `json:"peak_source"`
	CoordinatorPct    *float64 `json:"coordinator_pct"`
	WorkerPct         *float64 `json:"worker_pct"`
	SplitTokens       *int64   `json:"split_tokens"`
	RoleUnknownTokens *int64   `json:"role_unknown_tokens"`
	RoleUnknownRuns   int      `json:"role_unknown_runs"`
	RoleSource        string   `json:"role_source"`

	RetryRatePct      *float64 `json:"retry_rate_pct"`
	Retries           int      `json:"retries"`
	RetryUnknown      int      `json:"retry_unknown"`
	EligibleCalls     int      `json:"eligible_calls"`
	ExcludedConflicts int      `json:"excluded_conflicts"`
	ExcludedReplays   int      `json:"excluded_replays"`

	OutcomeOK           int      `json:"outcome_ok"`
	OutcomeError        int      `json:"outcome_error"`
	OutcomeAbandoned    int      `json:"outcome_abandoned"`
	OutcomeUnknown      int      `json:"outcome_unknown"`
	OutcomeOpen         int      `json:"outcome_open"`
	OutcomeCloseOnly    int      `json:"outcome_close_only"`
	OutcomeDenominator  int      `json:"outcome_denominator"`
	OutcomeOKPct        *float64 `json:"outcome_ok_pct"`
	OutcomeErrorPct     *float64 `json:"outcome_error_pct"`
	OutcomeAbandonedPct *float64 `json:"outcome_abandoned_pct"`
	OutcomeUnknownPct   *float64 `json:"outcome_unknown_pct"`
	OutcomeBasis        string   `json:"outcome_basis"`

	DenominatorSplit   string `json:"denominator_split"`
	DenominatorRetry   string `json:"denominator_retry"`
	DenominatorOutcome string `json:"denominator_outcome"`
	DenominatorRuns    string `json:"denominator_runs"`
}

// CoordinationShare is one project's coordination share: its runs, their
// lane tokens, the blended dollars the card could price, and its own retry
// rate. SharePct divides the row's own cost by the known total, so a project
// the card cannot price carries a nil share with a reason instead of a zero.
type CoordinationShare struct {
	Project      string   `json:"project"`
	Runs         int      `json:"runs"`
	Tokens       *int64   `json:"tokens"`
	BlendedCost  *float64 `json:"blended_cost"`
	SharePct     *float64 `json:"share_pct"`
	RetryRatePct *float64 `json:"retry_rate_pct"`
	NullReason   string   `json:"null_reason,omitempty"`
}

// Run is one workflow run: its included lanes' totals, its own dollar, and
// the lane rows the table expands to in place.
type Run struct {
	RunKey       string    `json:"run_key"`
	Project      string    `json:"project"`
	Started      string    `json:"started,omitempty"`
	Agents       int       `json:"agents"`
	Tokens       TokenSums `json:"tokens"`
	Cost         Blended   `json:"cost"`
	Retries      int       `json:"retries"`
	Outcome      string    `json:"outcome"`
	Lanes        []Lane    `json:"lanes"`
	Unattributed int       `json:"unattributed_lanes"`
	Partial      bool      `json:"partial"`
}

// Lane is one workflow agent under a run. SDKTokens is the cross-check
// column: the paired SDK total for the lane's session, printed beside the
// transcript total and never added into it.
type Lane struct {
	AgentKey   string    `json:"agent_key"`
	AgentIndex int       `json:"agent_index"`
	SessionKey string    `json:"session_key,omitempty"`
	Model      string    `json:"model"`
	Tokens     TokenSums `json:"tokens"`
	Cost       Blended   `json:"cost"`
	Retries    int       `json:"retries"`
	Outcome    string    `json:"outcome"`
	SDKTokens  *int64    `json:"sdk_crosscheck_tokens"`
}

// coordinationPopulation is the run pass's result: the rows plus the
// evidence facts the strip needs, so the assembler sweeps the intervals once.
type coordinationPopulation struct {
	runs      []Run
	intervals []sessionInterval
	lanes     int
	roleKnown map[string]bool // run key -> has frame-keyed SDK evidence
}

// coordinationRuns groups workflow_agents by run identity, keeps the runs
// whose project matches the scope and whose interval intersects the window,
// and prices each run and lane. A run's interval is [min(StartedAt),
// max(EndedAt or StartedAt)] over its lanes: an open lane is zero-length, not
// infinite.
func coordinationRuns(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription, paired []local.SDKObservation) coordinationPopulation {
	type group struct {
		key     string
		project string
		lo, hi  time.Time
		first   bool
		lanes   []local.WorkflowAgent
	}
	groups := map[string]*group{}
	order := []string{}
	for _, a := range res.WorkflowAgents {
		g, ok := groups[a.RunKey]
		if !ok {
			g = &group{key: a.RunKey, first: true}
			groups[a.RunKey] = g
			order = append(order, a.RunKey)
		}
		if g.project == "" && a.Repo != "" {
			g.project = a.Repo
		}
		start, end := a.StartedAt, a.EndedAt
		if end.IsZero() {
			end = start
		}
		if g.first || start.Before(g.lo) {
			g.lo = start
		}
		if g.first || end.After(g.hi) {
			g.hi = end
		}
		g.first = false
		g.lanes = append(g.lanes, a)
	}

	sessions := sdkBySession(paired)
	frameEvidence := sdkSessionsWithFrames(paired)

	pop := coordinationPopulation{roleKnown: map[string]bool{}}
	// The run rows are sorted by key so two consumers serialize one order.
	sort.Strings(order)
	for _, key := range order {
		g := groups[key]
		if !f.projectMatch(g.project) {
			continue
		}
		if !f.intervalInWindow(g.lo, g.hi) {
			continue
		}
		run := Run{RunKey: g.key, Project: g.project, Outcome: OutcomeUnknown}
		if !g.lo.IsZero() {
			run.Started = g.lo.UTC().Format(time.RFC3339)
		}
		var mixes []pricing.Mix
		laneSessions := map[string]bool{}
		for _, a := range g.lanes {
			if a.Disposition != "included" {
				// A non-included lane is counted, never summed: its tokens are
				// not the run's tokens and its session is not the run's session.
				run.Unattributed++
				continue
			}
			mix := laneMix(a)
			mixes = append(mixes, mix)
			iv := sessionInterval{start: a.StartedAt, end: a.EndedAt}
			if iv.end.IsZero() {
				iv.end = iv.start
			}
			pop.intervals = append(pop.intervals, iv)
			if a.SessionKey != "" {
				laneSessions[a.SessionKey] = true
			}
			run.Agents++
			pop.lanes++
			lane := Lane{
				AgentKey:   a.AgentKey,
				AgentIndex: a.Index,
				SessionKey: a.SessionKey,
				Model:      a.Model,
				Tokens:     laneTokenSums([]local.WorkflowAgent{a}),
				Cost:       blendedOf(pricing.Rollup([]pricing.Mix{mix}, card, subs)),
				Outcome:    sessionOutcome(sessions[a.SessionKey]),
				Retries:    retryCount(sessions[a.SessionKey]).retries,
			}
			if a.SessionKey != "" {
				lane.SDKTokens, _ = sdkTokenSum(sessions[a.SessionKey])
			}
			run.Lanes = append(run.Lanes, lane)
		}
		run.Partial = run.Unattributed > 0
		run.Tokens = laneTokenSums(includedLanes(g.lanes))
		run.Cost = blendedOf(pricing.Rollup(mixes, card, subs))
		runSessions := make([]local.SDKObservation, 0)
		for _, a := range g.lanes {
			if a.SessionKey == "" || !laneSessions[a.SessionKey] {
				continue
			}
			runSessions = append(runSessions, sessions[a.SessionKey]...)
		}
		run.Retries = retryCount(runSessions).retries
		run.Outcome = runOutcome(run.Lanes)
		if len(run.Lanes) == 0 {
			run.Lanes = []Lane{}
		}
		for session := range laneSessions {
			if frameEvidence[session] {
				pop.roleKnown[g.key] = true
			}
		}
		pop.runs = append(pop.runs, run)
	}
	if pop.runs == nil {
		pop.runs = []Run{}
	}
	return pop
}

// intervalInWindow is the one interval rule: inclusive on both ends, so a run
// or lane that touches the window's edge is in it. A zero bound is open.
func (f Filter) intervalInWindow(start, end time.Time) bool {
	if !f.Since.IsZero() && end.Before(f.Since) {
		return false
	}
	if !f.AsOf.IsZero() && start.After(f.AsOf) {
		return false
	}
	if !f.TagSince.IsZero() && end.Before(f.TagSince) {
		return false
	}
	if !f.TagUntil.IsZero() && start.After(f.TagUntil) {
		return false
	}
	return true
}

// projectMatch is the scope's project rule for a run, which is selected by an
// interval and carries no single model or provider (a fan-out has many). It
// reads the same list Filter.matches reads; a row-level model or provider
// filter stays the instant predicate's business.
func (f Filter) projectMatch(repo string) bool {
	return len(f.Projects) == 0 || contains(f.Projects, repo)
}

func includedLanes(lanes []local.WorkflowAgent) []local.WorkflowAgent {
	out := make([]local.WorkflowAgent, 0, len(lanes))
	for _, a := range lanes {
		if a.Disposition == "included" {
			out = append(out, a)
		}
	}
	return out
}

// laneMix turns one workflow agent into its pricing input. The producer
// records no provider for a lane ("unknown"), so the model string is what
// classifies the regime, and a recorded cost is the actual component.
func laneMix(a local.WorkflowAgent) pricing.Mix {
	return pricing.Mix{
		Regime:      pricing.RegimeOf(a.Provider, a.Model),
		Route:       a.Provider,
		Model:       a.Model,
		Input:       a.Tokens.Input.Value,
		Output:      a.Tokens.Output.Value,
		CacheRead:   a.Tokens.CacheRead.Value,
		ReportedUSD: a.RecordedUSD,
	}
}

// laneTokenSums sums one lane set's token types. A type is null when any
// contributing lane did not report it (addToken), so a run total is never a
// partial sum presented as complete.
func laneTokenSums(lanes []local.WorkflowAgent) TokenSums {
	sum := func(get func(local.WorkflowAgent) *int64) *int64 {
		var total *int64
		missing := false
		for _, a := range lanes {
			total, missing = addToken(total, get(a), missing)
		}
		if missing {
			return nil
		}
		return total
	}
	return TokenSums{
		Input:      sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.Input.Value }),
		Output:     sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.Output.Value }),
		CacheRead:  sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.CacheRead.Value }),
		CacheWrite: sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.CacheWrite.Value }),
		Reasoning:  sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.Reasoning.Value }),
		Total:      sum(func(a local.WorkflowAgent) *int64 { return a.Tokens.Total.Value }),
	}
}

// blendedOf reads the pricer's components into the payload's dollar, naming
// the first null reason when there is no blended number.
func blendedOf(t pricing.Totals) Blended {
	out := Blended{Blended: t.Blended, Actual: t.Actual, Shadow: t.Shadow}
	if out.Blended == nil {
		for _, reason := range t.Unknown {
			out.NullReason = reason
			break
		}
		if out.NullReason == "" {
			out.NullReason = BlendedNullUnknownCost
		}
	}
	return out
}

// sdkPaired is the paired, non-conflicted SDK evidence in scope, sorted by
// instant then key so every fold below is deterministic. Pairing and the
// conflict disposition are local's own facts (reconcileSDK); this pass never
// re-pairs.
func sdkPaired(res local.Result, f Filter) []local.SDKObservation {
	matched := make([]local.SDKObservation, 0, len(res.SDKObservations))
	grainCounts := map[string]int{}
	for _, x := range res.SDKObservations {
		if x.Pairing != "paired" || x.Disposition == "excluded_conflict" {
			continue
		}
		if !f.matches(local.Observation{Agent: "pi", Repo: x.Repo, Model: x.Model, Provider: x.Provider, Time: x.Time}) {
			continue
		}
		matched = append(matched, x)
		if x.Grain != "" {
			grainCounts[x.Grain]++
		}
	}
	out := matched
	if len(grainCounts) > 1 {
		pops := make([]GrainPopulation, 0, len(grainCounts))
		for g, n := range grainCounts {
			pops = append(pops, GrainPopulation{Grain: g, N: n})
		}
		picked, _ := PickGrain(pops)
		if picked != "" {
			filtered := make([]local.SDKObservation, 0, len(matched))
			for _, x := range matched {
				if x.Grain == picked {
					filtered = append(filtered, x)
				}
			}
			out = filtered
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Time.Equal(out[j].Time) {
			return out[i].Key < out[j].Key
		}
		return out[i].Time.Before(out[j].Time)
	})
	return out
}

// sdkBySession groups paired evidence by session key: the only join the lane
// tree uses (PA-R5-3). The two CallKey spellings differ between producer
// records, so a call-key join would silently match nothing.
func sdkBySession(paired []local.SDKObservation) map[string][]local.SDKObservation {
	out := map[string][]local.SDKObservation{}
	for _, x := range paired {
		if x.SessionKey == "" {
			continue
		}
		out[x.SessionKey] = append(out[x.SessionKey], x)
	}
	return out
}

// sdkSessionsWithFrames is the set of sessions carrying a resolvable frame
// identity, the evidence a run needs to have a role at all. Both keys are
// required because roleOf reads the two against each other.
func sdkSessionsWithFrames(paired []local.SDKObservation) map[string]bool {
	out := map[string]bool{}
	for _, x := range paired {
		if x.SessionKey == "" {
			continue
		}
		if roleOf(x) != RoleUnknown {
			out[x.SessionKey] = true
		}
	}
	return out
}

// sdkTokenSum is one session's SDK total: the cross-check column, never a
// lane or run token.
func sdkTokenSum(rows []local.SDKObservation) (*int64, bool) {
	var total *int64
	missing := false
	for _, x := range rows {
		total, missing = addToken(total, x.Tokens.Total.Value, missing)
	}
	if missing {
		return nil, true
	}
	return total, false
}

// retryTally is one population's retry evidence: retries over eligible
// distinct invocations, with the invocations whose relation the producer
// observed but left unidentified counted beside them.
type retryTally struct {
	retries  int
	unknown  int
	eligible int
}

// retryCount counts retries per distinct invocation identity: two rows of one
// invocation are one call, and a replay is not a call (replays never reach
// this population: they are non-request provenance). A retry is an eligible
// row whose relation is observed and whose producer recorded a retry/child
// attempt identity; a relation of "unknown" is never a retry and stays in the
// denominator only.
func retryCount(rows []local.SDKObservation) retryTally {
	type invocation struct {
		retry   bool
		unknown bool
	}
	groups := map[string]*invocation{}
	order := []string{}
	for _, x := range rows {
		k := x.InvocationKey
		if k == "" {
			k = x.Key
		}
		g, ok := groups[k]
		if !ok {
			g = &invocation{}
			groups[k] = g
			order = append(order, k)
		}
		if isRetry(x) {
			g.retry = true
		}
		if isRetryUnknown(x) {
			g.unknown = true
		}
	}
	out := retryTally{eligible: len(order)}
	for _, k := range order {
		if groups[k].retry {
			out.retries++
		}
		if groups[k].unknown {
			out.unknown++
		}
	}
	return out
}

// isRetry is the one retry predicate: the producer observed the relation and
// named the observation it retried. The child-attempt ordinal is not a
// substitute for that name -- the producer writes ordinal 1 on every row, so
// an ordinal above 1 proves an attempt, not a retry.
func isRetry(x local.SDKObservation) bool {
	return x.RetryRelation == "observed" && x.RetryKey != ""
}

// isRetryUnknown is the evidence the predicate refuses to count: the producer
// observed a retry relation but recorded no target, so the invocation's retry
// status is unknown -- neither a retry nor a confirmed non-retry.
func isRetryUnknown(x local.SDKObservation) bool {
	return x.RetryRelation == "observed" && x.RetryKey == ""
}

// retryRate is the one division: retries over eligible invocations. When no
// retry is counted and some invocation's relation is unknown, the rate is
// unknown rather than a 0% that claims the retries did not happen.
func retryRate(t retryTally) *float64 {
	if t.retries == 0 && t.unknown > 0 {
		return nil
	}
	return pctOf(int64Ptr(t.retries), int64Ptr(t.eligible))
}

// outcomeTally is the outcome mix over paired observations, counted by
// observation ID so append order cannot change it.
type outcomeTally struct {
	ok, err, abandoned, unknown int
}

func (t outcomeTally) denominator() int { return t.ok + t.err + t.abandoned + t.unknown }

// outcomeMix counts one population by distinct observation ID: a duplicated
// close is one observation, never two outcomes.
func outcomeMix(rows []local.SDKObservation) outcomeTally {
	seen := map[string]bool{}
	var t outcomeTally
	for _, x := range rows {
		id := x.Key
		if id == "" {
			id = x.InvocationKey
		}
		if id != "" {
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		switch x.Outcome {
		case "success":
			t.ok++
		case "error":
			t.err++
		case "aborted":
			t.abandoned++
		default:
			t.unknown++
		}
	}
	return t
}

// sessionOutcome folds one session's paired observations into a single
// outcome: the shared one when they agree, "unknown" when they do not (a mix
// of ok and error is not an ok) or when there is no paired evidence.
func sessionOutcome(rows []local.SDKObservation) string {
	t := outcomeMix(rows)
	if t.denominator() == 0 {
		return OutcomeUnknown
	}
	if t.unknown > 0 {
		return OutcomeUnknown
	}
	switch {
	case t.ok > 0 && t.err == 0 && t.abandoned == 0:
		return OutcomeOK
	case t.err > 0 && t.ok == 0 && t.abandoned == 0:
		return OutcomeError
	case t.abandoned > 0 && t.ok == 0 && t.err == 0:
		return OutcomeAbandoned
	}
	return OutcomeUnknown
}

// runOutcome folds a run's lane outcomes: the outcome every lane shares, or
// unknown when the lanes disagree or no lane has evidence.
func runOutcome(lanes []Lane) string {
	if len(lanes) == 0 {
		return OutcomeUnknown
	}
	shared := lanes[0].Outcome
	if shared == OutcomeUnknown {
		return OutcomeUnknown
	}
	for _, l := range lanes[1:] {
		if l.Outcome != shared {
			return OutcomeUnknown
		}
	}
	return shared
}

// coordinationRollups is the strip: run counts, fan-out quantiles, peak
// concurrency, the role split, retry rate and the outcome mix.
func coordinationRollups(res local.Result, f Filter, pop coordinationPopulation, paired []local.SDKObservation) Rollups {
	out := Rollups{
		Runs:               len(pop.runs),
		PeakSource:         RunLaneIntervalSource,
		RoleSource:         RoleSource,
		OutcomeBasis:       OutcomeBasis,
		DenominatorSplit:   DenominatorSplit,
		DenominatorRetry:   DenominatorRetry,
		DenominatorOutcome: DenominatorOutcome,
		DenominatorRuns:    DenominatorRuns,
		// The exclusions share the numerator's population: conflicts are
		// counted in the window, from the same paired evidence the retry
		// denominator divides. Replays are non-request provenance dropped
		// before the window filter (they carry no instant), so theirs is the
		// corpus count and the cell names it all-time.
		ExcludedConflicts: excludedConflicts(res, f),
		ExcludedReplays:   res.Evidence.Replays,
	}

	agents := make([]float64, 0, len(pop.runs))
	for _, r := range pop.runs {
		agents = append(agents, float64(r.Agents))
	}
	out.AgentsMedian = median(agents)
	out.AgentsP90 = quantile(agents, 0.9)
	out.AgentsN = pop.lanes

	peak, at := peakRunLanes(pop.intervals)
	out.Peak = peak
	if !at.IsZero() {
		out.PeakAt = at.UTC().Format(time.RFC3339)
	}

	split := roleSplit(paired)
	out.CoordinatorPct = pctOf(split.coordinator, split.split)
	out.WorkerPct = pctOf(split.worker, split.split)
	out.SplitTokens = split.split
	out.RoleUnknownTokens = roleUnknownTokens(res, f, split.unknown, split.unknownMissing)
	for _, r := range pop.runs {
		if !pop.roleKnown[r.RunKey] {
			out.RoleUnknownRuns++
		}
	}

	retries := retryCount(paired)
	out.Retries = retries.retries
	out.RetryUnknown = retries.unknown
	out.EligibleCalls = retries.eligible
	out.RetryRatePct = retryRate(retries)

	mix := outcomeMix(paired)
	out.OutcomeOK, out.OutcomeError = mix.ok, mix.err
	out.OutcomeAbandoned, out.OutcomeUnknown = mix.abandoned, mix.unknown
	out.OutcomeDenominator = mix.denominator()
	denom := int64Ptr(out.OutcomeDenominator)
	out.OutcomeOKPct = pctOf(int64Ptr(mix.ok), denom)
	out.OutcomeErrorPct = pctOf(int64Ptr(mix.err), denom)
	out.OutcomeAbandonedPct = pctOf(int64Ptr(mix.abandoned), denom)
	out.OutcomeUnknownPct = pctOf(int64Ptr(mix.unknown), denom)
	// The unpaired views are counted, never mixed: an open call has no
	// outcome, so it can be neither ok nor error.
	for _, x := range res.SDKObservations {
		if !f.matches(local.Observation{Agent: "pi", Repo: x.Repo, Model: x.Model, Provider: x.Provider, Time: x.Time}) {
			continue
		}
		switch x.Pairing {
		case "open":
			out.OutcomeOpen++
		case "close_only":
			out.OutcomeCloseOnly++
		}
	}
	return out
}

// roleSplitTally is the coordinator-vs-worker split over paired SDK evidence,
// with the rows whose ancestry resolves no role counted beside it.
type roleSplitTally struct {
	coordinator, worker, unknown, split *int64
	unknownMissing                      bool
}

// roleSplit divides the paired observations' own tokens by frame ancestry:
// the root frame's requests are the coordinator, a child frame's are a worker.
// Transcript rows have no frame key and are not in this population at all; a
// paired row whose frame ancestry is incomplete is counted in `unknown` and
// enters neither segment (PA-R5-2).
func roleSplit(paired []local.SDKObservation) roleSplitTally {
	var coord, work, unknown *int64
	coordMissing, workMissing, unknownMissing := false, false, false
	classified := 0
	for _, x := range paired {
		switch roleOf(x) {
		case RoleCoordinator:
			classified++
			coord, coordMissing = addToken(coord, x.Tokens.Total.Value, coordMissing)
		case RoleWorker:
			classified++
			work, workMissing = addToken(work, x.Tokens.Total.Value, workMissing)
		default:
			unknown, unknownMissing = addToken(unknown, x.Tokens.Total.Value, unknownMissing)
		}
	}
	out := roleSplitTally{}
	// A segment with no row is a known zero once the ancestry classified at
	// least one row: the sweep found no request on that side of the frame
	// tree, which is a fact about this population and not a gap in it. A
	// segment holding a row whose tokens are unknown stays nil instead.
	if !coordMissing && (coord != nil || classified > 0) {
		out.coordinator = segmentOrZero(coord)
	}
	if !workMissing && (work != nil || classified > 0) {
		out.worker = segmentOrZero(work)
	}
	if !unknownMissing && unknown != nil {
		out.unknown = unknown
	}
	out.unknownMissing = unknownMissing
	if out.coordinator != nil && out.worker != nil {
		sum := *out.coordinator + *out.worker
		out.split = &sum
	}
	return out
}

// segmentOrZero reads a segment total that may have no rows: an empty segment's
// sum is zero, never nil, because the zero was measured.
func segmentOrZero(v *int64) *int64 {
	if v != nil {
		return v
	}
	return int64Ptr(0)
}

// roleOf names one observation's frame role from the ancestry it carries.
// The child attempt key is not a role: the producer writes one on every
// observation, so it identifies an attempt (a retry signal), never a frame.
// A frame below the root is a worker, the root frame itself is the
// coordinator, and a row missing either frame key has no ancestry to read --
// unknown, never a worker by default.
func roleOf(x local.SDKObservation) string {
	if x.RootRunKey == "" || x.FrameRunKey == "" {
		return RoleUnknown
	}
	if x.FrameRunKey == x.RootRunKey {
		return RoleCoordinator
	}
	return RoleWorker
}

// roleUnknownTokens reports tokens whose ancestry resolves no role without
// pooling across evidence bases: when frameless/orphan SDK observations are
// present, only the SDK unknown count is returned; otherwise transcript
// additive rows are summed.
func roleUnknownTokens(res local.Result, f Filter, sdkUnknown *int64, sdkMissing bool) *int64 {
	if sdkMissing {
		return nil
	}
	if sdkUnknown != nil {
		return sdkUnknown
	}
	var total *int64
	missing := false
	for _, o := range additiveRows(res, f) {
		total, missing = addToken(total, o.Tokens.Total.Value, missing)
	}
	if missing {
		return nil
	}
	return total
}

// excludedConflicts counts the conflicted identities in the window: the same
// predicate the retry denominator divides, so an exclusion and the rows it
// explains describe one population.
func excludedConflicts(res local.Result, f Filter) int {
	n := 0
	for _, x := range res.SDKObservations {
		if x.Pairing != "conflict" && x.Disposition != "excluded_conflict" {
			continue
		}
		if !f.matches(local.Observation{Agent: "pi", Repo: x.Repo, Model: x.Model, Provider: x.Provider, Time: x.Time}) {
			continue
		}
		n++
	}
	return n
}

// peakRunLanes sweeps the in-scope lanes' intervals and returns the largest
// overlap and the earliest instant it occurs (R2's tie rule, PA-5). The
// counted unit is the lane: a run's interval is the envelope of its own
// lanes, so counting both would double-count one piece of work.
func peakRunLanes(intervals []sessionInterval) (int, time.Time) {
	peak, at := 0, time.Time{}
	consider := func(t time.Time) {
		n := countAt(intervals, t)
		if n > peak || (n == peak && n > 0 && (at.IsZero() || t.Before(at))) {
			peak, at = n, t
		}
	}
	for _, iv := range intervals {
		consider(iv.start)
		consider(iv.end)
	}
	return peak, at
}

// pctOf is part ÷ whole × 100 as a percentage, nil when the denominator is
// unknown or zero: a rate with no population is unknown, never 0%.
func pctOf(part, whole *int64) *float64 {
	if part == nil || whole == nil || *whole == 0 {
		return nil
	}
	v := float64(*part) / float64(*whole) * 100
	return &v
}

func int64Ptr(v int) *int64 {
	n := int64(v)
	return &n
}

// coordinationShares is the per-project table over the same in-scope runs:
// runs, lane tokens, blended dollars, the row's share of the known total and
// its own retry rate. A project whose dollars are unknown sorts last with a
// nil share and a reason, and never divides.
func coordinationShares(runs []Run, paired []local.SDKObservation) []CoordinationShare {
	type group struct {
		row       CoordinationShare
		tokens    *int64
		tokensNil bool
		cost      float64
		priced    bool
		reason    string
	}
	groups := map[string]*group{}
	order := []string{}
	for _, r := range runs {
		g, ok := groups[r.Project]
		if !ok {
			g = &group{row: CoordinationShare{Project: r.Project}}
			groups[r.Project] = g
			order = append(order, r.Project)
		}
		g.row.Runs++
		g.tokens, g.tokensNil = addToken(g.tokens, r.Tokens.Total, g.tokensNil)
		if r.Cost.Blended == nil {
			// One unpriceable run makes the project's dollars unknown, never
			// a partial sum presented as the whole.
			if g.reason == "" {
				g.reason = r.Cost.NullReason
				if g.reason == "" {
					g.reason = BlendedNullUnknownCost
				}
			}
			g.priced = false
			continue
		}
		if g.reason != "" {
			continue
		}
		g.cost += *r.Cost.Blended
		g.priced = true
	}
	// Retry rates are each project's own division over its own paired rows,
	// never the window rate and never a mean of rates.
	byProject := map[string][]local.SDKObservation{}
	for _, x := range paired {
		if _, ok := groups[x.Repo]; ok {
			byProject[x.Repo] = append(byProject[x.Repo], x)
		}
	}
	retries := map[string]retryTally{}
	for project, rows := range byProject {
		retries[project] = retryCount(rows)
	}

	out := make([]CoordinationShare, 0, len(order))
	known := 0.0
	for _, project := range order {
		g := groups[project]
		row := g.row
		if !g.tokensNil {
			row.Tokens = g.tokens
		}
		if g.priced {
			cost := g.cost
			row.BlendedCost = &cost
			known += cost
		} else {
			row.NullReason = g.reason
			if row.NullReason == "" {
				row.NullReason = BlendedNullUnknownCost
			}
		}
		if t, ok := retries[project]; ok {
			row.RetryRatePct = retryRate(t)
		}
		out = append(out, row)
	}
	for i := range out {
		if out[i].BlendedCost != nil && known != 0 {
			share := *out[i].BlendedCost / known * 100
			out[i].SharePct = &share
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.SharePct == nil) != (b.SharePct == nil) {
			return a.SharePct != nil
		}
		if a.SharePct != nil && *a.SharePct != *b.SharePct {
			return *a.SharePct > *b.SharePct
		}
		return a.Project < b.Project
	})
	return out
}
