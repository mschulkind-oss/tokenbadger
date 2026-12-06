// Package wire holds ledger v1: the JSON shapes and query contract shared by HTTP and CLI.
package wire

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

const (
	Version           = "ledger-v1"                // "version" in every answer
	TimeLayout        = "2006-01-02T15:04:05.000Z" // every instant, UTC
	CoverageStatement = "Headless and other-client usage may be absent. No answer claims complete coverage."
	ScenarioLabel     = "Scenario: the recorded in-range metered tokens priced at this model's list rates as of the range end; subscription responses are excluded. Arithmetic on recorded tokens, not a prediction of what this model would have consumed."
)

// Instant marshals as TimeLayout in UTC.
type Instant time.Time

// MarshalJSON writes the instant as a TimeLayout string.
func (t Instant) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(t).UTC().Format(TimeLayout))
}

// UnmarshalJSON reads a TimeLayout string (used by tests and the CLI).
func (t *Instant) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	p, err := time.Parse(TimeLayout, s)
	if err != nil {
		return err
	}
	*t = Instant(p)
	return nil
}

// FromMS converts Unix milliseconds to an Instant pointer; nil for nil.
func FromMS(ms *int64) *Instant {
	if ms == nil {
		return nil
	}
	i := Instant(time.UnixMilli(*ms).UTC())
	return &i
}

// Header is embedded in every answer.
type Header struct {
	Version      string   `json:"version"`
	Generation   int64    `json:"generation"`
	GeneratedAt  Instant  `json:"generatedAt"`
	ListEstimate bool     `json:"listEstimate"` // always true
	Range        Range    `json:"range"`
	Coverage     Coverage `json:"coverage"`
}

// Range is the time range an answer used; nil ends are open.
type Range struct {
	From   *Instant `json:"from"`
	To     *Instant `json:"to"`
	Source string   `json:"source"` // explicit | default | sinceModel | session | none
	// Requested is the series query's range before it was widened to whole buckets; absent elsewhere.
	Requested *Requested `json:"requested,omitempty"`
}

// Requested holds the instants a series query named; an end the query left out is null.
type Requested struct {
	From *Instant `json:"from"`
	To   *Instant `json:"to"`
}

// Tokens are summed known counters.
type Tokens struct {
	Input             int64 `json:"input"`
	Output            int64 `json:"output"`
	CacheRead         int64 `json:"cacheRead"`
	CacheWrite5m      int64 `json:"cacheWrite5m"`
	CacheWrite1h      int64 `json:"cacheWrite1h"`
	CacheWriteUnsplit int64 `json:"cacheWriteUnsplit"`
}

// Usage is one sum of facts: metered responses, with subscription responses beside them.
type Usage struct {
	Responses        int64        `json:"responses"`
	Tokens           Tokens       `json:"tokens"`
	KnownCostUSD     string       `json:"knownCostUSD"` // price.FormatUSD of priced facts
	CostUSD          *string      `json:"costUSD"`      // equals knownCostUSD when unpriced == 0, else null
	Unpriced         int64        `json:"unpriced"`
	NonTerminal      int64        `json:"nonTerminal"`
	UnknownCounter   int64        `json:"unknownCounter"`
	RouteAssumed     int64        `json:"routeAssumed"`
	DurationInferred int64        `json:"durationInferred"`
	ProviderUnknown  int64        `json:"providerUnknown"`
	Subscription     Subscription `json:"subscription"`
}

// Subscription sums subscription-channel responses: known token counts, and for a provider that bills per
// token at published rates (GitHub Copilot) a list-price estimate at that provider's rates, never part of the
// metered cost. A plain subscription response is neither priced nor unpriced.
type Subscription struct {
	Responses      int64   `json:"responses"`
	Tokens         Tokens  `json:"tokens"`
	NonTerminal    int64   `json:"nonTerminal"`
	UnknownCounter int64   `json:"unknownCounter"`
	KnownCostUSD   string  `json:"knownCostUSD"` // price.FormatUSD of the priced subscription responses
	CostUSD        *string `json:"costUSD"`      // equals knownCostUSD when unpriced == 0, else null
	Priced         int64   `json:"priced"`       // responses that carry a price
	Unpriced       int64   `json:"unpriced"`     // responses of a per-token provider that could not be priced
}

// Coverage is design §6.4's block.
type Coverage struct {
	Workspaces             []string         `json:"workspaces"`
	FilesBehind            int64            `json:"filesBehind"`
	BytesBehind            int64            `json:"bytesBehind"`
	FilesError             int64            `json:"filesError"`
	FilesGone              int64            `json:"filesGone"`
	OldestUnreadModifiedAt *Instant         `json:"oldestUnreadModifiedAt"`
	Responses              CoverageCounts   `json:"responses"`
	UnpricedReasons        map[string]int64 `json:"unpricedReasons"`
	Statement              string           `json:"statement"` // CoverageStatement
}

// CoverageCounts are response counts by coverage concern.
type CoverageCounts struct {
	NonTerminal      int64 `json:"nonTerminal"`
	Undated          int64 `json:"undated"` // not range-bound; see the plan's designer item 13
	UnknownCounter   int64 `json:"unknownCounter"`
	Unpriced         int64 `json:"unpriced"`
	RouteAssumed     int64 `json:"routeAssumed"`
	DurationInferred int64 `json:"durationInferred"`
	ProviderUnknown  int64 `json:"providerUnknown"`
	Subscription     int64 `json:"subscription"`  // counted in tokens, never priced
	ModelInferred    int64 `json:"modelInferred"` // both channels: model taken from the pi session's carried model
}

// Collector is the live collector block; filled by serve, absent from the CLI.
type Collector struct {
	Present   bool    `json:"present"`
	Reason    *string `json:"reason"`    // collector-elsewhere | not-observable; null when present
	Phase     *string `json:"phase"`     // reading | idle | repricing | error; null when absent
	Watch     *string `json:"watch"`     // on | off; null when absent
	ErrorCode *string `json:"errorCode"` // set when phase is error
}

// Status is design §6.1.
type Status struct {
	Header
	Collector          Collector     `json:"collector"`
	LastCommitAt       *Instant      `json:"lastCommitAt"`
	Files              FileStates    `json:"files"`
	BytesBehind        int64         `json:"bytesBehind"`
	Catalog            CatalogState  `json:"catalog"`
	Skips              SkipCounts    `json:"skips"`
	CrossRunDuplicates int64         `json:"crossRunDuplicates"`
	Requests           RequestCounts `json:"requests"`
	DirsCapped         int64         `json:"dirsCapped"` // directories the last scan listed in part (over the entry cap)
}

// RequestCounts describes the Claude provider requests the ledger has seen, by evidence.
type RequestCounts struct {
	Recorded        int64 `json:"recorded"`        // cloud-usage records read
	Twinned         int64 `json:"twinned"`         // records whose transcript response was also read
	Background      int64 `json:"background"`      // records with no transcript response: their own facts
	TokenMismatch   int64 `json:"tokenMismatch"`   // twinned requests whose record and transcript counters differ
	ChannelMismatch int64 `json:"channelMismatch"` // twinned requests whose record and transcript Bedrock evidence differ
	Unmatched       int64 `json:"unmatched"`       // records held back: their session has responses that never named a request
	Ambiguous       int64 `json:"ambiguous"`       // of unmatched, records that fit more than one such response
	IDConflict      int64 `json:"idConflict"`      // requests named by a second transcript response, not folded into it
	UnlinkedWorker  int64 `json:"unlinkedWorker"`  // background records a worker made, with no worker transcript or link
}

// FileStates counts cursors by state.
type FileStates struct {
	Behind  int64 `json:"behind"`
	Current int64 `json:"current"`
	Error   int64 `json:"error"`
	Gone    int64 `json:"gone"`
}

// CatalogState reports the catalog revision and repricing progress.
type CatalogState struct {
	Revision         string `json:"revision"`
	RepriceRemaining int64  `json:"repriceRemaining"`
	MixedPrices      bool   `json:"mixedPrices"` // true while repriceRemaining > 0
}

// SkipCounts sums per-file skips.
type SkipCounts struct {
	Synthetic  int64 `json:"synthetic"`
	APIError   int64 `json:"apiError"`
	Malformed  int64 `json:"malformed"`
	Oversize   int64 `json:"oversize"`
	Incomplete int64 `json:"incomplete"`  // usage records lacking a field the merge needs
	Other      int64 `json:"otherRecord"` // usage-log record types the reader ignores
}

// Coordinators is design §6.2.
type Coordinators struct {
	Header
	Workspace *string              `json:"workspace"`
	Truncated bool                 `json:"truncated"` // more than 1000 sessions
	Sessions  []CoordinatorSession `json:"sessions"`  // newest lastResponseAt first
}

// CoordinatorSession is one row of the coordinator list.
type CoordinatorSession struct {
	SessionID       string    `json:"sessionId"` // OQ-L1
	Harness         string    `json:"harness"`
	Workspace       string    `json:"workspace"`
	FirstResponseAt *Instant  `json:"firstResponseAt"`
	LastResponseAt  *Instant  `json:"lastResponseAt"`
	Coordinator     SideUsage `json:"coordinator"`
	Workers         SideUsage `json:"workers"`
	WorkerCount     int64     `json:"workerCount"`
	// UnlinkedWorkerCalls is in-range usage of worker calls known only from cloud-usage records; not in workers.
	UnlinkedWorkerCalls Usage            `json:"unlinkedWorkerCalls"`
	Flags               map[string]int64 `json:"flags"` // runs carrying each flag; all four keys present
}

// SideUsage is in-range usage plus the observed models on one side.
type SideUsage struct {
	Usage
	Models []string `json:"models"` // sorted
}

// Session is design §6.3.
type Session struct {
	Header
	SessionID          string            `json:"sessionId"` // OQ-L1
	Harness            string            `json:"harness"`
	Workspace          string            `json:"workspace"`
	SinceModel         *string           `json:"sinceModel"`
	Segments           []Segment         `json:"segments"`
	Runs               []Run             `json:"runs"` // coordinator first, then workers by firstResponseAt
	Totals             Totals            `json:"totals"`
	LaunchesNoUsage    []PendingLaunch   `json:"launchesWithoutUsage"`
	Scenario           *Scenario         `json:"scenario"`
	ConcurrentUnlinked []UnlinkedSession `json:"concurrentUnlinked"`
	// UnlinkedWorkerCalls is in-range usage of worker calls known only from cloud-usage records; in no total.
	UnlinkedWorkerCalls Usage `json:"unlinkedWorkerCalls"`
}

// Segment is a maximal stretch of main-run responses on one observed model.
type Segment struct {
	Model        string  `json:"model"`
	Start        Instant `json:"start"`
	End          Instant `json:"end"`
	Responses    int64   `json:"responses"` // both channels
	KnownCostUSD string  `json:"knownCostUSD"`
	CostUSD      *string `json:"costUSD"`
	Subscription int64   `json:"subscriptionResponses"` // of responses, never priced
}

// Run is one run's row in a session detail.
type Run struct {
	Role            string   `json:"role"`      // coordinator | worker
	SessionID       string   `json:"sessionId"` // OQ-L1; differs from the session's for pi workers
	AgentID         *string  `json:"agentId"`   // OQ-L1; null for main threads
	ParentAgentID   *string  `json:"parentAgentId"`
	AgentType       *string  `json:"agentType"`
	Depth           *int64   `json:"depth"`
	LinkEvidence    *string  `json:"linkEvidence"` // launch-record | path | session-header; null for the coordinator
	RequestedAlias  *string  `json:"requestedAlias"`
	RequestedEffort *string  `json:"requestedEffort"`
	ResolvedModel   *string  `json:"resolvedModel"`
	ObservedModels  []string `json:"observedModels"`
	FirstResponseAt *Instant `json:"firstResponseAt"` // whole run
	LastResponseAt  *Instant `json:"lastResponseAt"`
	Scope           string   `json:"scope"` // coordinator | new | continuing | outside
	InRange         Usage    `json:"inRange"`
	BeforeRange     Usage    `json:"beforeRange"`
	Flags           []string `json:"flags"` // sorted subset of the four flag codes
}

// Totals are design §6.3's totals.
type Totals struct {
	Coordinator       Usage `json:"coordinator"`
	NewWorkers        Usage `json:"newWorkers"`
	ContinuingWorkers Usage `json:"continuingWorkers"`
	Sum               Usage `json:"sum"`
}

// PendingLaunch is a launch with no observed child usage.
type PendingLaunch struct {
	At             *Instant `json:"at"`
	RequestedAlias *string  `json:"requestedAlias"`
	AgentType      *string  `json:"agentType"`
}

// Scenario is the repriceAs figure.
type Scenario struct {
	Label           string           `json:"label"` // ScenarioLabel
	Model           string           `json:"model"`
	At              Instant          `json:"at"`
	KnownCostUSD    string           `json:"knownCostUSD"`
	CostUSD         *string          `json:"costUSD"`
	Unpriced        int64            `json:"unpriced"`
	UnpricedReasons map[string]int64 `json:"unpricedReasons"`
	Excluded        int64            `json:"subscriptionExcluded"` // subscription responses left out
}

// UnlinkedSession is a concurrent main run outside the tree.
type UnlinkedSession struct {
	SessionID       string   `json:"sessionId"` // OQ-L1
	Harness         string   `json:"harness"`
	FirstResponseAt *Instant `json:"firstResponseAt"`
	LastResponseAt  *Instant `json:"lastResponseAt"`
	InRange         Usage    `json:"inRange"`
}

// Series is design §6.5.
type Series struct {
	Header
	Bucket   string `json:"bucket"` // one of Buckets
	Timezone string `json:"timezone"`
	GroupBy  string `json:"groupBy"` // one to MaxGroupDims of GroupDims, comma-separated, or none
	Layout   string `json:"layout"`  // objects | columns
	// LastCommitAt is when the collector last wrote to the ledger; null for a ledger never written. It moves
	// only when the collector finds something new, so it bounds how stale the answer can be without proving
	// that every response before it was read.
	LastCommitAt *Instant `json:"lastCommitAt"`
	// Filters are the exact-value filters the answer applied, by dimension; absent when there were none.
	Filters map[string]string `json:"filters,omitempty"`
	// QuotaWeights are the weights behind the estimated quota columns; present in the columns layout.
	QuotaWeights *QuotaWeights `json:"quotaWeights,omitempty"`
	Buckets      []BucketBound `json:"buckets"`
	Groups       []SeriesGroup `json:"groups"` // sorted by keys
}

// BucketBound is one bucket's half-open interval.
type BucketBound struct {
	Start Instant `json:"start"`
	End   Instant `json:"end"`
	// State is "open" for a bucket that ends after the answer was generated, and absent otherwise. Absent
	// does not mean final: a response read late changes an old bucket.
	State string `json:"state,omitempty"`
}

// SeriesGroup is one group's values, aligned with Buckets: Values in the objects layout, Columns in the
// columns layout.
type SeriesGroup struct {
	Key     string         `json:"key"`  // Keys joined by " | "; "" model becomes "(unknown)"; "" for groupBy none
	Keys    []string       `json:"keys"` // one value per groupBy dimension, in groupBy order; empty for none
	Values  []Usage        `json:"values,omitempty"`
	Columns *SeriesColumns `json:"columns,omitempty"`
}

// SeriesColumns is one group's counters as arrays aligned with Buckets. A counter that is zero in every
// bucket is left out. Costs are decimal USD strings like every other money value. The first seven count
// metered responses and the rest subscription responses, as Usage and Subscription do.
type SeriesColumns struct {
	Responses    []int64  `json:"responses,omitempty"`
	Input        []int64  `json:"input,omitempty"`
	Output       []int64  `json:"output,omitempty"`
	CacheRead    []int64  `json:"cacheRead,omitempty"`
	CacheWrite   []int64  `json:"cacheWrite,omitempty"` // the three cache-write counters added together
	KnownCostUSD []string `json:"knownCostUSD,omitempty"`
	Unpriced     []int64  `json:"unpriced,omitempty"`

	SubscriptionResponses    []int64  `json:"subscriptionResponses,omitempty"`
	SubscriptionInput        []int64  `json:"subscriptionInput,omitempty"`
	SubscriptionOutput       []int64  `json:"subscriptionOutput,omitempty"`
	SubscriptionCacheRead    []int64  `json:"subscriptionCacheRead,omitempty"`
	SubscriptionCacheWrite   []int64  `json:"subscriptionCacheWrite,omitempty"`
	SubscriptionKnownCostUSD []string `json:"subscriptionKnownCostUSD,omitempty"`
	SubscriptionUnpriced     []int64  `json:"subscriptionUnpriced,omitempty"`

	// The estimated percent of the Claude plan's five-hour and weekly quota bars that the bucket's Claude Code
	// subscription responses consumed, from fitted weights (QuotaWeights), with the count of those responses
	// whose model has no weight and so adds nothing to the estimate.
	SubscriptionFiveHourPercent    []float64 `json:"subscriptionFiveHourPercent,omitempty"`
	SubscriptionFiveHourUnweighted []int64   `json:"subscriptionFiveHourUnweighted,omitempty"`
	SubscriptionWeeklyPercent      []float64 `json:"subscriptionWeeklyPercent,omitempty"`
	SubscriptionWeeklyUnweighted   []int64   `json:"subscriptionWeeklyUnweighted,omitempty"`

	// SubscriptionPlanListUSD is the bucket's Claude Code subscription responses priced at their model's list
	// API rates, as the quota estimate prices them: what the same tokens would have cost metered. It is a
	// replacement-cost estimate, not a charge; the plan bills nothing per response. SubscriptionPlanUnpriced
	// counts the plan responses it leaves out because their model has no list rates.
	SubscriptionPlanListUSD  []string `json:"subscriptionPlanListUSD,omitempty"`
	SubscriptionPlanUnpriced []int64  `json:"subscriptionPlanUnpriced,omitempty"`

	// BilledCostUSD is what the bucket was charged at list rates across both channels: the metered cost plus the
	// cost of subscription responses to a provider that bills by token (GitHub Copilot). A Claude plan response
	// adds nothing. BilledUnpriced counts the responses of either kind that it leaves out for lack of a price.
	BilledCostUSD  []string `json:"billedCostUSD,omitempty"`
	BilledUnpriced []int64  `json:"billedUnpriced,omitempty"`
}

// QuotaWeights says which fitted weights an answer's estimated quota columns used.
type QuotaWeights struct {
	Generated     string  `json:"generated"`     // when the fit was run
	FittedFrom    *string `json:"fittedFrom"`    // first and last quota reading the fit used
	FittedThrough *string `json:"fittedThrough"` //
	// SeatPriceUSDPerMonth is the plan the readings came from: the percentages are of that plan's bars.
	SeatPriceUSDPerMonth float64 `json:"seatPriceUSDPerMonth"`
	// PercentPerUSD is, by model, the percent of each bar one API-equivalent dollar consumes; null where the
	// fit identified no weight.
	PercentPerUSD map[string]QuotaWeight `json:"percentPerUSD"`
}

// QuotaWeight is one model's two weights.
type QuotaWeight struct {
	FiveHour *float64 `json:"fiveHour"`
	Weekly   *float64 `json:"weekly"`
}

// CoverageAnswer is the coverage endpoint's body.
type CoverageAnswer struct {
	Header
	ByWorkspace []WorkspaceCoverage `json:"byWorkspace"`
}

// WorkspaceCoverage is one workspace's coverage.
type WorkspaceCoverage struct {
	Workspace string   `json:"workspace"`
	Coverage  Coverage `json:"coverage"`
}

// ColumnNames are the columns layout's counters, in SeriesColumns order.
var ColumnNames = []string{"responses", "input", "output", "cacheRead", "cacheWrite", "knownCostUSD", "unpriced",
	"subscriptionResponses", "subscriptionInput", "subscriptionOutput", "subscriptionCacheRead", "subscriptionCacheWrite",
	"subscriptionKnownCostUSD", "subscriptionUnpriced", "subscriptionFiveHourPercent", "subscriptionFiveHourUnweighted",
	"subscriptionWeeklyPercent", "subscriptionWeeklyUnweighted", "subscriptionPlanListUSD", "subscriptionPlanUnpriced",
	"billedCostUSD", "billedUnpriced"}

// Keep clears every column not named in names.
func (c *SeriesColumns) Keep(names []string) {
	ints := map[string]*[]int64{"responses": &c.Responses, "input": &c.Input, "output": &c.Output, "cacheRead": &c.CacheRead,
		"cacheWrite": &c.CacheWrite, "unpriced": &c.Unpriced, "subscriptionResponses": &c.SubscriptionResponses,
		"subscriptionInput": &c.SubscriptionInput, "subscriptionOutput": &c.SubscriptionOutput,
		"subscriptionCacheRead": &c.SubscriptionCacheRead, "subscriptionCacheWrite": &c.SubscriptionCacheWrite,
		"subscriptionUnpriced": &c.SubscriptionUnpriced, "subscriptionFiveHourUnweighted": &c.SubscriptionFiveHourUnweighted,
		"subscriptionWeeklyUnweighted": &c.SubscriptionWeeklyUnweighted, "subscriptionPlanUnpriced": &c.SubscriptionPlanUnpriced,
		"billedUnpriced": &c.BilledUnpriced}
	percent := map[string]*[]float64{"subscriptionFiveHourPercent": &c.SubscriptionFiveHourPercent,
		"subscriptionWeeklyPercent": &c.SubscriptionWeeklyPercent}
	for name, col := range percent {
		if !slices.Contains(names, name) {
			*col = nil
		}
	}
	usd := map[string]*[]string{"knownCostUSD": &c.KnownCostUSD, "subscriptionKnownCostUSD": &c.SubscriptionKnownCostUSD,
		"billedCostUSD": &c.BilledCostUSD, "subscriptionPlanListUSD": &c.SubscriptionPlanListUSD}
	for name, col := range ints {
		if !slices.Contains(names, name) {
			*col = nil
		}
	}
	for name, col := range usd {
		if !slices.Contains(names, name) {
			*col = nil
		}
	}
}

// Capabilities describes what the series endpoint accepts and what its columns mean, so a reader can check
// compatibility without reading prose. It describes the contract, never the data.
type Capabilities struct {
	Version string             `json:"version"`
	Series  SeriesCapabilities `json:"series"`
}

// SeriesCapabilities is the series half of Capabilities.
type SeriesCapabilities struct {
	Layouts            []string                `json:"layouts"`
	Buckets            []string                `json:"buckets"`
	Dimensions         []string                `json:"dimensions"`
	GroupNone          string                  `json:"groupNone"` // the groupBy value for one total
	Filters            []string                `json:"filters"`
	Limits             SeriesLimits            `json:"limits"`
	ColumnsOmitAllZero bool                    `json:"columnsOmitAllZero"`
	Decimal            DecimalFormat           `json:"decimal"`
	Columns            map[string]ColumnMetric `json:"columns"`
}

// SeriesLimits are the refusal limits.
type SeriesLimits struct {
	Buckets         int `json:"buckets"`
	Values          int `json:"values"`
	GroupDimensions int `json:"groupDimensions"`
}

// DecimalFormat describes money strings: plain decimals, at most this many fraction digits.
type DecimalFormat struct {
	Format            string `json:"format"`
	MaxFractionDigits int    `json:"maxFractionDigits"`
}

// ColumnMetric describes one column of the columns layout.
type ColumnMetric struct {
	Unit     string `json:"unit"`     // count | tokens | USD | percent
	Quantity string `json:"quantity"` // interval_total: accrued within the bucket, summed across buckets
	Channel  string `json:"channel"`  // metered | subscription | billed (metered plus per-token subscription)
	// Estimate is true for a cost (metered costs are list-price estimates and subscription costs are at the
	// provider's published rates) and for an estimated quota percentage.
	Estimate bool `json:"estimate"`
	// CompletenessColumn names the counter of responses an estimate leaves out; empty for any other column.
	CompletenessColumn string `json:"completenessColumn,omitempty"`
}

// Describe returns the capabilities of this build.
func Describe() Capabilities {
	cols := map[string]ColumnMetric{}
	for _, name := range ColumnNames {
		m := ColumnMetric{Unit: "tokens", Quantity: "interval_total", Channel: "metered"}
		if strings.HasPrefix(name, "subscription") {
			m.Channel = "subscription"
		}
		if strings.HasPrefix(name, "billed") {
			m.Channel = "billed"
		}
		switch {
		case strings.HasSuffix(name, "esponses"), strings.HasSuffix(name, "npriced"), strings.HasSuffix(name, "Unweighted"):
			m.Unit = "count"
		case strings.HasSuffix(name, "CostUSD"):
			m.Unit, m.Estimate = "USD", true
			m.CompletenessColumn = map[string]string{"metered": "unpriced", "subscription": "subscriptionUnpriced",
				"billed": "billedUnpriced"}[m.Channel]
		case strings.HasSuffix(name, "ListUSD"):
			m.Unit, m.Estimate = "USD", true
			m.CompletenessColumn = strings.TrimSuffix(name, "ListUSD") + "Unpriced"
		case strings.HasSuffix(name, "Percent"):
			m.Unit, m.Estimate = "percent", true
			m.CompletenessColumn = strings.TrimSuffix(name, "Percent") + "Unweighted"
		}
		cols[name] = m
	}
	return Capabilities{Version: Version, Series: SeriesCapabilities{
		Layouts: Layouts, Buckets: Buckets, Dimensions: GroupDims, GroupNone: GroupNone,
		Filters:            []string{"workspace", "model", "harness", "role", "channel"},
		Limits:             SeriesLimits{Buckets: MaxBuckets, Values: MaxCells, GroupDimensions: MaxGroupDims},
		ColumnsOmitAllZero: true, Decimal: DecimalFormat{Format: "plain", MaxFractionDigits: 12}, Columns: cols}}
}
