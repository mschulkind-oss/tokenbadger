// Package usage projects selected local accounting evidence into a private-field-free API.
package usage

import "time"

const maxSafeInteger int64 = 1<<53 - 1
const CoverageNote = "Observed local usage only; never complete invoice or agent coverage. History is not liveness."
const PricingScope = "Bedrock list estimates only; other providers' tokens remain visible but are excluded from this price estimate."

type Diagnostic struct {
	Code  string `json:"code"`
	Count int64  `json:"count"`
}
type Tokens struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cacheRead"`
	CacheWrite *int64 `json:"cacheWrite"`
}
type Missing struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}
type Observed struct {
	Events  int64            `json:"events"`
	Tokens  Tokens           `json:"tokens"`
	Missing Missing          `json:"missing"`
	Writes  map[string]int64 `json:"writes"`
}

// Subscription is Observed for subscription responses, with the list-price estimate of those sent to a provider
// that bills per token at published rates (GitHub Copilot) at that provider's rates. It is never part of Pricing.
// A plain subscription response is neither priced nor unpriced.
type Subscription struct {
	Observed
	KnownCostUSD   string  `json:"knownCostUSD"`
	CostUSD        *string `json:"costUSD"`
	PricedEvents   int64   `json:"pricedEvents"`
	UnpricedEvents int64   `json:"unpricedEvents"`
}
type Pricing struct {
	Currency        string           `json:"currency"`
	ListEstimate    bool             `json:"listEstimate"`
	KnownCostUSD    string           `json:"knownCostUSD"`
	CostUSD         *string          `json:"costUSD"`
	Partial         bool             `json:"partial"`
	PricedEvents    int64            `json:"pricedEvents"`
	UnpricedEvents  int64            `json:"unpricedEvents"`
	ExcludedEvents  int64            `json:"excludedEvents"`
	ZeroUsageEvents int64            `json:"zeroUsageEvents"`
	Reasons         map[string]int64 `json:"reasons"`
}
type ClientCost struct {
	KnownUSD    string `json:"knownUSD"`
	Records     int64  `json:"records"`
	Missing     int64  `json:"missing"`
	NonAdditive bool   `json:"nonAdditive"`
}
type IndependentEvidence struct {
	ReadableCounters        map[string]CounterEvidence `json:"readableCounters,omitempty"`
	SummaryReadableCounters map[string]CounterEvidence `json:"summaryReadableCounters,omitempty"`
	SummaryClientCost       *ClientCost                `json:"summaryClientCost,omitempty"`
	NonAdditive             bool                       `json:"nonAdditive"`
	Operations              int64                      `json:"operations"`
	Tokens                  Tokens                     `json:"tokens"`
	Missing                 Missing                    `json:"missing"`
	SummaryRecords          int64                      `json:"summaryRecords"`
	DiagnosticRecords       int64                      `json:"diagnosticRecords"`
	SummaryObserved         *Observed                  `json:"summaryObserved,omitempty"`
}
type CounterEvidence struct {
	KnownSum    *int64 `json:"knownSum"`
	Missing     int64  `json:"missing"`
	NonAdditive bool   `json:"nonAdditive"`
}
type Cache struct {
	Phase          string       `json:"phase"`
	Complete       bool         `json:"complete"`
	Stale          bool         `json:"stale"`
	LastSuccessAt  *time.Time   `json:"lastSuccessAt"`
	UpdatedAt      *time.Time   `json:"updatedAt"`
	FilesCompleted int64        `json:"filesCompleted"`
	FilesPending   int64        `json:"filesPending"`
	BytesCommitted int64        `json:"bytesCommitted"`
	Diagnostics    []Diagnostic `json:"diagnostics"`
}
type Group struct {
	ClientCost *ClientCost `json:"clientCost,omitempty"`
	Key        string      `json:"key"`
	Name       string      `json:"name"`
	Observed   Observed    `json:"observed"`
	Pricing    Pricing     `json:"pricing"`
	// Subscription counts subscription-channel responses; nil where the source does not classify them.
	Subscription *Subscription `json:"subscription,omitempty"`
}
type Window struct {
	ClientCost          *ClientCost          `json:"clientCost,omitempty"`
	IndependentEvidence *IndependentEvidence `json:"independentEvidence,omitempty"`
	Start               string               `json:"start"`
	End                 string               `json:"end"`
	Date                string               `json:"date,omitempty"`
	Observed            Observed             `json:"observed"`
	Pricing             Pricing              `json:"pricing"`
	Subscription        *Subscription        `json:"subscription,omitempty"`
	ByModel             []Group              `json:"byModel"`
	ByAgent             []Group              `json:"byAgent"`
	ByWorkspace         []Group              `json:"byWorkspace"`
}
type Windows struct {
	Today       Window `json:"today"`
	LastHour    Window `json:"lastHour"`
	MonthToDate Window `json:"monthToDate"`
	AllTime     Window `json:"allTime"`
}
type Snapshot struct {
	Cache            *Cache       `json:"cache,omitempty"`
	RangeOnly        bool         `json:"rangeOnly,omitempty"`
	Version          int          `json:"version"`
	Mode             string       `json:"mode"`
	Status           string       `json:"status"`
	GeneratedAt      *time.Time   `json:"generatedAt"`
	Timezone         string       `json:"timezone"`
	CoverageComplete bool         `json:"coverageComplete"`
	CoverageNote     string       `json:"coverageNote"`
	PricingScope     string       `json:"pricingScope"`
	UndatedEvents    int64        `json:"undatedEvents"`
	Diagnostics      []Diagnostic `json:"diagnostics"`
	Windows          *Windows     `json:"windows"`
	Daily            []Window     `json:"daily"`
	Range            *Window      `json:"range,omitempty"`
}

func Initial(mode, status string) Snapshot {
	return Snapshot{Version: 1, Mode: mode, Status: status, Timezone: "UTC", CoverageNote: CoverageNote, PricingScope: PricingScope, Diagnostics: []Diagnostic{}, Daily: []Window{}}
}
