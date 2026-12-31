package derive

import (
	"errors"
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// ErrUnknownSession is the one unknown-key answer: a key the evidence does not
// hold is an error, never an empty payload that reads as "no cost". The
// handler maps it to 404 {"error":"unknown_session"} and the CLI to exit 1
// with the same code.
var ErrUnknownSession = errors.New("unknown_session")

// UnattributedLabel is the literal a lane group carries when the run did not
// attribute the lane: the drill shows the group by this name instead of
// folding it into the run's totals.
const UnattributedLabel = "unattributed"

// SessionNullNoAdditiveRows names why a session known only from workflow
// evidence has no dollar: there are no additive request rows to price.
const SessionNullNoAdditiveRows = "no_additive_rows"

// TimingNAGrain is the reason a request row prints `timing n/a (grain)`: the
// row carries no timing field on its own grain, and grains are never pooled.
const TimingNAGrain = "grain"

// Sessions is the drill's middle step: additive sessions in scope, ranked by
// blended cost desc (unknown last, ties by key). at != "" keeps only the
// sessions active at that instant, which is what the peak-concurrency click
// writes.
func Sessions(res local.Result, f Filter, at time.Time, card *pricing.Card, subs []pricing.Subscription) SessionsPayload {
	out := SessionsPayload{Window: windowOf(f)}
	if !at.IsZero() {
		out.At = at.UTC().Format(time.RFC3339)
	}
	rows := additiveRows(res, f)
	paired := sdkPaired(res, f)
	sessions := sdkBySession(paired)

	type group struct {
		key      string
		project  string
		start    time.Time
		end      time.Time
		rows     []local.Observation
		mixes    []pricing.Mix
		total    *int64
		totalNil bool
	}
	groups := map[string]*group{}
	order := []string{}
	for _, o := range rows {
		if o.Session == "" {
			out.RowsWithoutSession++
			continue
		}
		key := SessionKey(o.Session)
		g, ok := groups[key]
		if !ok {
			g = &group{key: key, project: o.Repo}
			groups[key] = g
			order = append(order, key)
		}
		if g.project == "" && o.Repo != "" {
			g.project = o.Repo
		}
		if g.start.IsZero() || o.Time.Before(g.start) {
			g.start = o.Time
		}
		if o.Time.After(g.end) {
			g.end = o.Time
		}
		g.rows = append(g.rows, o)
		g.mixes = append(g.mixes, MixOf(o))
		g.total, g.totalNil = addToken(g.total, o.Tokens.Total.Value, g.totalNil)
	}
	out.matched = len(rows)
	out.grain = grainOf(rows)

	for _, key := range order {
		g := groups[key]
		if !at.IsZero() {
			if g.start.Equal(g.end) {
				if !at.Equal(g.start) {
					continue
				}
			} else if at.Before(g.start) || !at.Before(g.end) {
				continue
			}
		}
		mixed := rowsHaveMixedGrains(g.rows)
		roll := rollupObservations(g.rows, card, subs)
		row := SessionRow{
			Key:     g.key,
			Project: g.project,
			Models:  orderedModels(g.mixes, card, subs),
			Cost:    blendedOf(roll),
			Outcome: sessionOutcome(sessions[g.key]),
		}
		if !g.start.IsZero() {
			row.Started = g.start.UTC().Format(time.RFC3339)
		}
		if !mixed && !g.totalNil {
			row.Tokens = g.total
		}
		out.Rows = append(out.Rows, row)
	}
	out.Empty = len(out.Rows) == 0
	if out.Rows == nil {
		out.Rows = []SessionRow{}
	}
	// Cost desc, unknown last, then the key: one order both consumers print.
	sort.SliceStable(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if (a.Cost.Blended == nil) != (b.Cost.Blended == nil) {
			return a.Cost.Blended != nil
		}
		if a.Cost.Blended != nil && *a.Cost.Blended != *b.Cost.Blended {
			return *a.Cost.Blended > *b.Cost.Blended
		}
		return a.Key < b.Key
	})
	return out
}

// MatchedRows is the number of additive rows the list read.
func (p SessionsPayload) MatchedRows() int { return p.matched }

// EvidenceGrain is the grain most of those rows carry.
func (p SessionsPayload) EvidenceGrain() string { return p.grain }

// SessionsPayload is the list: one row per additive session in scope.
type SessionsPayload struct {
	Window             Window       `json:"window"`
	At                 string       `json:"at,omitempty"`
	Rows               []SessionRow `json:"rows"`
	RowsWithoutSession int          `json:"rows_without_session"`
	Empty              bool         `json:"empty"`

	matched int
	grain   string
}

// SessionRow is one session's vitals: what it cost, which models it used,
// when it ran and how its paired evidence closed.
type SessionRow struct {
	Key     string   `json:"session_key"`
	Project string   `json:"project"`
	Models  []string `json:"models"`
	Started string   `json:"started,omitempty"`
	Tokens  *int64   `json:"tokens"`
	Cost    Blended  `json:"cost"`
	Outcome string   `json:"outcome"`
}

// SessionDetail is S7's target: one session's vitals, vitals only. grain
// names the request grain the header reports; a non-empty grain also limits
// the request rows to that grain, because two grains are two timing
// boundaries and never one merged list.
func SessionDetail(res local.Result, f Filter, key, grain string, card *pricing.Card, subs []pricing.Subscription) (SessionPayload, error) {
	if key == "" {
		return SessionPayload{}, ErrUnknownSession
	}
	rows := make([]local.Observation, 0)
	for _, o := range additiveRows(res, f) {
		if o.Session != "" && SessionKey(o.Session) == key {
			rows = append(rows, o)
		}
	}
	paired := sdkPaired(res, f)
	sessionSDK := sdkBySession(paired)[key]
	lanes, unattributed := sessionLanes(res, f, key, card, subs, sessionSDK)
	if len(rows) == 0 && len(lanes) == 0 && len(unattributed) == 0 && len(sessionSDK) == 0 {
		return SessionPayload{}, ErrUnknownSession
	}

	header := SessionHeader{
		SessionKey: key,
		Models:     orderedModels(mixesOf(rows), card, subs),
		Tokens:     sessionTokenSums(rows),
		Cache:      cacheSumsOf(rows).rate(),
		Cost:       blendedOf(rollupObservations(rows, card, subs)),
		Rows:       len(rows),
	}
	if len(rows) == 0 {
		// Workflow evidence without additive request rows: the session is real
		// and its dollar is unknown for a stated reason.
		header.Cost.NullReason = SessionNullNoAdditiveRows
	}
	var start, end time.Time
	for _, o := range rows {
		if header.Project == "" && o.Repo != "" {
			header.Project = o.Repo
		}
		if start.IsZero() || o.Time.Before(start) {
			start = o.Time
		}
		if o.Time.After(end) {
			end = o.Time
		}
	}
	if !start.IsZero() {
		header.Started = start.UTC().Format(time.RFC3339)
		header.Ended = end.UTC().Format(time.RFC3339)
	}
	header.Grain = grain
	if header.Grain == "" {
		header.Grain = grainOf(rows)
	}

	breaks, byIndex := detectSessionCompactionBreaks(rows, header.Grain, f, nil)
	out := SessionPayload{
		Header:                 header,
		Requests:               requestRows(rows, header.Grain, byIndex),
		CompactionPrefixBreaks: breaks,
		Lanes:                  lanes,
		UnattributedLanes:      unattributed,
		WorkflowRuns:           sessionRuns(res, f, key, card, subs),
	}
	for _, r := range out.Requests {
		if r.QueueStall {
			out.QueueStalls++
		}
	}
	out.matched = len(rows)
	return out, nil
}

// MatchedRows is the number of additive rows the detail read.
func (p SessionPayload) MatchedRows() int { return p.matched }

// EvidenceGrain is the grain the header reports.
func (p SessionPayload) EvidenceGrain() string { return p.Header.Grain }

// SessionPayload is one session's vitals: header, per-request rows, the lane
// tree when the session hosts workflow agents, and the runs those lanes
// belong to. No prompt, response, transcript or path field is read or
// carried.
type SessionPayload struct {
	Header                 SessionHeader                `json:"header"`
	Requests               []RequestRow                 `json:"requests"`
	CompactionPrefixBreaks []CompactionPrefixBreakEvent `json:"compaction_prefix_breaks"`
	Lanes                  []SessionLane                `json:"lanes"`
	UnattributedLanes      []SessionLane                `json:"unattributed_lanes"`
	WorkflowRuns           []SessionRun                 `json:"workflow_runs"`
	QueueStalls            int                          `json:"queue_stalls,omitempty"`

	matched int
}

// SessionHeader is the detail's vitals line: window, models, tokens by type,
// the one cache split, the blended dollar and the grain the timeline names.
type SessionHeader struct {
	SessionKey string       `json:"session_key"`
	Project    string       `json:"project"`
	Models     []string     `json:"models"`
	Started    string       `json:"started,omitempty"`
	Ended      string       `json:"ended,omitempty"`
	Tokens     TokenSums    `json:"tokens"`
	Cache      CacheHitRate `json:"cache"`
	Cost       Blended      `json:"cost"`
	Grain      string       `json:"grain"`
	Rows       int          `json:"rows"`
}

// RequestRow is one additive observation's vitals on its own grain. A row
// without a timing field for that grain carries TimingNAReason and prints
// `timing n/a (grain)`.
type RequestRow struct {
	Time                     string   `json:"time"`
	Model                    string   `json:"model"`
	Provider                 string   `json:"provider"`
	Tokens                   *int64   `json:"tokens"`
	PromptTokens             *int64   `json:"prompt_tokens,omitempty"`
	CacheRead                *int64   `json:"cache_read"`
	CompletedMS              *float64 `json:"completed_ms"`
	TTFTMS                   *float64 `json:"ttft_ms,omitempty"`
	DecodeMS                 *float64 `json:"decode_ms,omitempty"`
	DecodeRateTokS           *float64 `json:"decode_rate_tok_s,omitempty"`
	QueueStall               bool     `json:"queue_stall,omitempty"`
	Grain                    string   `json:"grain"`
	TimingNAReason           string   `json:"timing_na_reason,omitempty"`
	CompactionPrefixBreak    bool     `json:"compaction_prefix_break,omitempty"`
	CompactionClassification string   `json:"compaction_classification,omitempty"`
	ColdPrefillTokens        *int64   `json:"cold_prefill_tokens,omitempty"`
	CompactionLatencyCostMS  *float64 `json:"compaction_latency_cost_ms,omitempty"`
}

// SessionLane is one workflow agent under the session. Attributed is the
// run's own inclusion rule; an unattributed lane carries the group's literal
// label and is never summed into the run's tokens.
type SessionLane struct {
	AgentKey   string    `json:"agent_key"`
	AgentIndex int       `json:"agent_index"`
	RunKey     string    `json:"run_key"`
	Model      string    `json:"model"`
	Tokens     TokenSums `json:"tokens"`
	Cost       Blended   `json:"cost"`
	Outcome    string    `json:"outcome"`
	Attributed bool      `json:"attributed"`
	Label      string    `json:"label,omitempty"`
}

// SessionRun is the workflow run a session's lanes belong to.
type SessionRun struct {
	RunKey  string    `json:"run_key"`
	Project string    `json:"project"`
	Agents  int       `json:"agents"`
	Tokens  TokenSums `json:"tokens"`
	Cost    Blended   `json:"cost"`
}

// sessionLanes is the lane tree for one session, joined by session key only
// (PA-R5-3): the two CallKey spellings differ between producer records, so a
// call-key join would silently match nothing.
func sessionLanes(res local.Result, f Filter, key string, card *pricing.Card, subs []pricing.Subscription, sessionSDK []local.SDKObservation) ([]SessionLane, []SessionLane) {
	included := []SessionLane{}
	unattributed := []SessionLane{}
	outcome := sessionOutcome(sessionSDK)
	for _, a := range res.WorkflowAgents {
		if a.SessionKey == "" || a.SessionKey != key {
			continue
		}
		if !laneInWindow(f, a) {
			continue
		}
		lane := SessionLane{
			AgentKey:   a.AgentKey,
			AgentIndex: a.Index,
			RunKey:     a.RunKey,
			Model:      a.Model,
			Tokens:     laneTokenSums([]local.WorkflowAgent{a}),
			Cost:       blendedOf(pricing.Rollup([]pricing.Mix{laneMix(a)}, card, subs)),
			Outcome:    outcome,
		}
		if a.Disposition == "included" {
			lane.Attributed = true
			included = append(included, lane)
			continue
		}
		lane.Label = UnattributedLabel
		unattributed = append(unattributed, lane)
	}
	return included, unattributed
}

// laneInWindow is the run interval rule applied to one lane: a lane that
// touches the window's edge is in it, so a drill from a windowed payload never
// resurrects a run the payload excluded.
func laneInWindow(f Filter, a local.WorkflowAgent) bool {
	end := a.EndedAt
	if end.IsZero() {
		end = a.StartedAt
	}
	return f.intervalInWindow(a.StartedAt, end)
}

// sessionRuns groups the session's lanes by run and prices each run over its
// included lanes only.
func sessionRuns(res local.Result, f Filter, key string, card *pricing.Card, subs []pricing.Subscription) []SessionRun {
	type group struct {
		run   SessionRun
		lanes []local.WorkflowAgent
	}
	groups := map[string]*group{}
	order := []string{}
	for _, a := range res.WorkflowAgents {
		if a.SessionKey == "" || a.SessionKey != key || !laneInWindow(f, a) {
			continue
		}
		g, ok := groups[a.RunKey]
		if !ok {
			g = &group{run: SessionRun{RunKey: a.RunKey, Project: a.Repo}}
			groups[a.RunKey] = g
			order = append(order, a.RunKey)
		}
		g.lanes = append(g.lanes, a)
	}
	out := make([]SessionRun, 0, len(order))
	for _, runKey := range order {
		g := groups[runKey]
		included := includedLanes(g.lanes)
		mixes := make([]pricing.Mix, 0, len(included))
		for _, a := range included {
			mixes = append(mixes, laneMix(a))
		}
		g.run.Agents = len(included)
		g.run.Tokens = laneTokenSums(included)
		g.run.Cost = blendedOf(pricing.Rollup(mixes, card, subs))
		out = append(out, g.run)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].RunKey < out[j].RunKey })
	return out
}

// requestRows is the per-request timeline: one row per additive observation,
// labelled with its own grain. A non-empty grain keeps only that grain's
// rows; the others are a different timing boundary, not a longer list.
func requestRows(rows []local.Observation, grain string, breaksByIndex map[int]CompactionPrefixBreakEvent) []RequestRow {
	ordered := filterAndSortSessionRows(rows, grain)
	out := make([]RequestRow, 0, len(ordered))
	for i, o := range ordered {
		row := RequestRow{
			Time:         o.Time.UTC().Format(time.RFC3339),
			Model:        o.Model,
			Provider:     o.Provider,
			Tokens:       o.Tokens.Total.Value,
			PromptTokens: requestPromptTokens(o.Tokens),
			CacheRead:    o.Tokens.CacheRead.Value,
			CompletedMS:  requestCompletedMS(o),
			Grain:        o.Grain,
		}
		ttft, decode := obsTTFTAndDecode(o)
		row.TTFTMS = ttft
		if decode != nil {
			row.DecodeMS = decode
		} else if row.CompletedMS != nil && ttft != nil && *row.CompletedMS >= *ttft {
			d := *row.CompletedMS - *ttft
			row.DecodeMS = &d
		}
		if row.DecodeMS != nil && *row.DecodeMS > 0 && o.Tokens.Output.Value != nil && *o.Tokens.Output.Value > 0 {
			rate := float64(*o.Tokens.Output.Value) / (*row.DecodeMS / 1000.0)
			row.DecodeRateTokS = &rate
		}
		if row.TTFTMS != nil && *row.TTFTMS > QueueStallTTFTMS {
			row.QueueStall = true
		}
		if row.CompletedMS == nil {
			row.TimingNAReason = TimingNAGrain
		}
		if b, ok := breaksByIndex[i]; ok {
			cold := b.ColdPrefillTokens
			row.CompactionPrefixBreak = true
			row.CompactionClassification = b.Classification
			row.ColdPrefillTokens = &cold
			row.CompactionLatencyCostMS = b.LatencyCostMS
		}
		out = append(out, row)
	}
	return out
}

// requestCompletedMS is the row's own completion time on its grain:
// E2EMS then DurationMS for tokstats, TurnMS then EndedAt-TurnStartedAt for
// legacy_tokrate, and TurnMS for SDK grains. Grains without a defined
// completion boundary return nil.
func requestCompletedMS(o local.Observation) *float64 {
	switch o.Grain {
	case "tokstats":
		if o.TokStats != nil {
			if o.TokStats.E2EMS != nil && *o.TokStats.E2EMS > 0 {
				v := float64(*o.TokStats.E2EMS)
				return &v
			}
			if o.TokStats.DurationMS != nil && *o.TokStats.DurationMS > 0 {
				v := float64(*o.TokStats.DurationMS)
				return &v
			}
		}
		return nil
	case "legacy_tokrate":
		if o.Performance != nil {
			if o.Performance.TurnMS != nil && *o.Performance.TurnMS > 0 {
				v := *o.Performance.TurnMS
				return &v
			}
			if o.Performance.AnchoredBy == "turn_start" && o.Performance.TurnStartedAt != nil && o.Performance.EndedAt != nil && *o.Performance.EndedAt > *o.Performance.TurnStartedAt {
				v := float64(*o.Performance.EndedAt - *o.Performance.TurnStartedAt)
				return &v
			}
		}
		return nil
	case "sdk", "sdk_stream_invocation", "sdk_assistant_message":
		if o.Performance != nil && o.Performance.TurnMS != nil && *o.Performance.TurnMS > 0 {
			v := *o.Performance.TurnMS
			return &v
		}
		return nil
	default:
		return nil
	}
}

func requestPromptTokens(t local.Tokens) *int64 {
	if t.Input.Value != nil && t.CacheRead.Value != nil && t.CacheWrite.Value != nil {
		p := *t.Input.Value + *t.CacheRead.Value + *t.CacheWrite.Value
		return &p
	}
	if t.Total.Value != nil && t.Output.Value != nil && *t.Total.Value >= *t.Output.Value {
		p := *t.Total.Value - *t.Output.Value
		return &p
	}
	return nil
}

// sessionTokenSums is one session's per-type total. A type is null when a
// contributing row did not report it, or when rows span multiple grains.
func sessionTokenSums(rows []local.Observation) TokenSums {
	if rowsHaveMixedGrains(rows) {
		return TokenSums{}
	}
	sum := func(get func(local.Observation) *int64) *int64 {
		var total *int64
		missing := false
		for _, o := range rows {
			total, missing = addToken(total, get(o), missing)
		}
		if missing {
			return nil
		}
		return total
	}
	return TokenSums{
		Input:      sum(func(o local.Observation) *int64 { return o.Tokens.Input.Value }),
		Output:     sum(func(o local.Observation) *int64 { return o.Tokens.Output.Value }),
		CacheRead:  sum(func(o local.Observation) *int64 { return o.Tokens.CacheRead.Value }),
		CacheWrite: sum(func(o local.Observation) *int64 { return o.Tokens.CacheWrite.Value }),
		Reasoning:  sum(func(o local.Observation) *int64 { return o.Tokens.Reasoning.Value }),
		Total:      sum(func(o local.Observation) *int64 { return o.Tokens.Total.Value }),
	}
}

// mixesOf is the pricing input for a row set, through the one MixOf.
func mixesOf(rows []local.Observation) []pricing.Mix {
	out := make([]pricing.Mix, 0, len(rows))
	for _, o := range rows {
		out = append(out, MixOf(o))
	}
	return out
}

// orderedModels lists a row set's distinct models by their own blended cost
// desc, ties by name: the model a session spent most on comes first.
func orderedModels(mixes []pricing.Mix, card *pricing.Card, subs []pricing.Subscription) []string {
	byModel := map[string][]pricing.Mix{}
	order := []string{}
	for _, m := range mixes {
		if _, ok := byModel[m.Model]; !ok {
			order = append(order, m.Model)
		}
		byModel[m.Model] = append(byModel[m.Model], m)
	}
	costs := map[string]*float64{}
	for model, ms := range byModel {
		roll := pricing.Rollup(ms, card, subs)
		costs[model] = roll.Blended
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := costs[order[i]], costs[order[j]]
		if (a == nil) != (b == nil) {
			return a != nil
		}
		if a != nil && *a != *b {
			return *a > *b
		}
		return order[i] < order[j]
	})
	if order == nil {
		return []string{}
	}
	return order
}

// grainOf is the one grain picker over a row set, reused so a payload names
// the grain the same way every other surface does.
func grainOf(rows []local.Observation) string {
	counts := map[string]int{}
	for _, o := range rows {
		if o.Grain != "" {
			counts[o.Grain]++
		}
	}
	candidates := make([]GrainPopulation, 0, len(counts))
	for grain, n := range counts {
		candidates = append(candidates, GrainPopulation{Grain: grain, N: n})
	}
	grain, _ := PickGrain(candidates)
	return grain
}
