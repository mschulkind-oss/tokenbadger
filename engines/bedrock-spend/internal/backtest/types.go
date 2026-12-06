// Package backtest implements private, bounded offline comparisons, never AWS acquisition.
package backtest

import "time"

const (
	maxBytes  int64 = 64 << 20
	maxRecord       = 1 << 20
	maxRows         = 100000
	maxKeys         = 10000
	assertion       = "operator-unverified-assertion"
)

var meterNames = []string{"input", "output", "cacheRead", "cacheWrite"}

type document struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
}
type interval struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

func (v interval) times() (time.Time, time.Time, error) {
	a, e := time.Parse(time.RFC3339Nano, v.Start)
	if e != nil {
		return a, a, fail("invalid-schema")
	}
	b, e := time.Parse(time.RFC3339Nano, v.End)
	if e != nil || !a.Before(b) || a.Location() != time.UTC || b.Location() != time.UTC || a.Hour() != 0 || a.Minute() != 0 || a.Second() != 0 || a.Nanosecond() != 0 || b.Hour() != 0 || b.Minute() != 0 || b.Second() != 0 || b.Nanosecond() != 0 {
		return a, b, fail("invalid-schema")
	}
	last := b.Add(-time.Nanosecond)
	if a.Format("2006-01") != last.Format("2006-01") {
		return a, b, fail("invalid-schema")
	}
	return a, b, nil
}

type provenance struct {
	DeclaredAt   string `json:"declaredAt"`
	Reference    string `json:"reference"`
	Verification string `json:"verification"`
}
type dimensions struct {
	Model             string `json:"model"`
	Route             string `json:"route"`
	Tier              string `json:"tier"`
	BillingRegion     string `json:"billingRegion"`
	Operation         string `json:"operation,omitempty"`
	Allocation        string `json:"allocation,omitempty"`
	CallerRegion      string `json:"callerRegion,omitempty"`
	DestinationRegion string `json:"destinationRegion,omitempty"`
}
type localSelector struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Route    string `json:"route"`
	Tier     string `json:"tier"`
}
type sourceSelector struct {
	ProductCode string `json:"productCode"`
	UsageType   string `json:"usageType"`
	Operation   string `json:"operation"`
	SKU         string `json:"sku"`
	Unit        string `json:"unit"`
}
type binding struct {
	Label        string        `json:"label"`
	UsageAccount string        `json:"usageAccount"`
	Local        localSelector `json:"local"`
	Dimensions   dimensions    `json:"dimensions"`
	Provenance   provenance    `json:"provenance"`
}
type meterMapping struct {
	Source          sourceSelector `json:"source"`
	Dimensions      dimensions     `json:"dimensions"`
	Meter           string         `json:"meter"`
	TokenMultiplier string         `json:"tokenMultiplier"`
	CacheWriteTTL   *string        `json:"cacheWriteTTL"`
	UnitProvenance  provenance     `json:"unitProvenance"`
	Provenance      provenance     `json:"provenance"`
}
type scope struct {
	document
	Interval   interval `json:"interval"`
	LocalScope struct {
		WorkspaceRoots []string            `json:"workspaceRoots"`
		NativeRoots    map[string][]string `json:"nativeRoots"`
	} `json:"localScope"`
	Bindings   []binding      `json:"bindings"`
	Meters     []meterMapping `json:"meters"`
	Provenance provenance     `json:"provenance"`
}
type key struct {
	Day   string `json:"day"`
	Scope string `json:"scope"`
	dimensions
	Currency string `json:"currency"`
}
type priceProvenance struct {
	CatalogRevision   string            `json:"catalogRevision"`
	Mode              string            `json:"mode"`
	RateID            string            `json:"rateId"`
	RateSource        string            `json:"rateSource"`
	Assumptions       map[string]int64  `json:"assumptions"`
	TokenMismatch     int64             `json:"tokenMismatch"`
	Observations      int64             `json:"observations"`
	PriceTokens       map[string]*int64 `json:"priceTokens"`
	PriceTokenMissing map[string]int64  `json:"priceTokenMissing"`
}
type pricing struct {
	KnownUSD       string            `json:"knownUSD"`
	CompleteUSD    *string           `json:"completeUSD"`
	Partial        bool              `json:"partial"`
	Priced         int64             `json:"priced"`
	Unpriced       int64             `json:"unpriced"`
	Excluded       int64             `json:"excluded"`
	ZeroUsage      int64             `json:"zeroUsage"`
	UnpricedTokens int64             `json:"unpricedTokens"`
	Reasons        map[string]int64  `json:"reasons"`
	Provenance     []priceProvenance `json:"provenance"`
}
type estimateCohort struct {
	Key     key               `json:"key"`
	Tokens  map[string]*int64 `json:"tokens"`
	Missing map[string]int64  `json:"missing"`
	Pricing pricing           `json:"pricing"`
}
type estimateSource struct {
	DatabaseHash       string `json:"databaseHash"`
	ScopeHash          string `json:"scopeHash"`
	ClosedAcknowledged bool   `json:"closedAcknowledged"`
	Integrity          string `json:"integrity"`
}
type cacheReceipt struct {
	Phase       string           `json:"phase"`
	Complete    bool             `json:"complete"`
	Diagnostics map[string]int64 `json:"diagnostics"`
}
type nonadditive struct {
	RoleCounts     map[string]int64 `json:"roleCounts"`
	ClientKnownUSD string           `json:"clientKnownUSD"`
	ClientMissing  int64            `json:"clientMissing"`
}
type unmatchedLocal struct {
	Reason       string            `json:"reason"`
	Currency     string            `json:"currency"`
	KnownUSD     string            `json:"knownUSD"`
	Rows         int64             `json:"rows"`
	MissingPrice int64             `json:"missingPrice"`
	Tokens       map[string]*int64 `json:"tokens"`
	Missing      map[string]int64  `json:"missing"`
}
type estimate struct {
	UnmatchedSelected []unmatchedLocal `json:"unmatchedSelected"`
	document
	Interval         interval         `json:"interval"`
	Cutoff           string           `json:"cutoff"`
	Source           estimateSource   `json:"source"`
	CoverageComplete bool             `json:"coverageComplete"`
	Cache            cacheReceipt     `json:"cache"`
	UndatedRows      int64            `json:"undatedRows"`
	OutsideRows      int64            `json:"outsideRows"`
	Cohorts          []estimateCohort `json:"cohorts"`
	Nonadditive      nonadditive      `json:"nonadditive"`
	Diagnostics      map[string]int64 `json:"diagnostics"`
}
type manifest struct {
	Path               string `json:"path"`
	SHA256             string `json:"sha256"`
	ColumnsPointer     string `json:"columnsPointer"`
	FilesPointer       string `json:"filesPointer"`
	PeriodStartPointer string `json:"periodStartPointer"`
	PeriodEndPointer   string `json:"periodEndPointer"`
}
type deliveryFile struct {
	ObjectKey string `json:"objectKey"`
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Bytes     int64  `json:"bytes"`
}
type delivery struct {
	document
	Partition     string            `json:"partition"`
	Manifest      manifest          `json:"manifest"`
	Files         []deliveryFile    `json:"files"`
	Columns       map[string]string `json:"columns"`
	Configuration struct {
		Table       string `json:"table"`
		Granularity string `json:"granularity"`
	} `json:"configuration"`
	Execution  *string    `json:"execution"`
	AcquiredAt string     `json:"acquiredAt"`
	Maturity   string     `json:"maturity"`
	Provenance provenance `json:"provenance"`
}
type amountChannel struct {
	EstimateKnown    string  `json:"estimateKnown"`
	EstimateComplete *string `json:"estimateComplete"`
	BilledKnown      string  `json:"billedKnown"`
	BilledComplete   *string `json:"billedComplete"`
	KnownDelta       *string `json:"knownDelta"`
	CompleteDelta    *string `json:"completeDelta"`
	RelativeDelta    *string `json:"relativeDelta"`
	Rows             int64   `json:"rows"`
	Missing          int64   `json:"missing"`
}
type resultCohort struct {
	Key               key                      `json:"key"`
	Meter             map[string]amountChannel `json:"meter"`
	Unblended         amountChannel            `json:"unblended"`
	Public            amountChannel            `json:"public"`
	Net               amountChannel            `json:"net"`
	Flags             []string                 `json:"flags"`
	PricingProvenance []priceProvenance        `json:"pricingProvenance"`
}
type residual struct {
	Reason   string `json:"reason"`
	Currency string `json:"currency"`
	Known    string `json:"known"`
	Missing  int64  `json:"missing"`
	Rows     int64  `json:"rows"`
}
type residuals struct {
	ByLineType        map[string]map[string]string `json:"byLineType"`
	UnmatchedBilling  []residual                   `json:"unmatchedBilling"`
	UnmatchedEstimate []estimateCohort             `json:"unmatchedEstimate"`
	OutsideRows       int64                        `json:"outsideRows"`
	AdjustmentRows    map[string]map[string]int64  `json:"adjustmentRows"`
	AdjustmentMissing map[string]int64             `json:"adjustmentMissing"`
}
type revisionChange struct {
	PriorReceiptHash    string             `json:"priorReceiptHash"`
	PriorRevisionHash   string             `json:"priorRevisionHash"`
	CurrentRevisionHash string             `json:"currentRevisionHash"`
	DeltaChanges        map[string]*string `json:"deltaChanges"`
}
type comparison struct {
	UnmatchedSelected []unmatchedLocal `json:"unmatchedSelected"`
	document
	Interval                interval         `json:"interval"`
	SourcePrecision         string           `json:"sourcePrecision"`
	CostBasis               string           `json:"costBasis"`
	CoverageComplete        bool             `json:"coverageComplete"`
	InvoiceCoverageComplete bool             `json:"invoiceCoverageComplete"`
	EstimateHash            string           `json:"estimateHash"`
	ScopeHash               string           `json:"scopeHash"`
	RevisionHash            string           `json:"revisionHash"`
	Partition               string           `json:"partition"`
	Provenance              provenance       `json:"provenance"`
	MappingProvenance       []provenance     `json:"mappingProvenance"`
	BillingState            string           `json:"billingState"`
	Flags                   []string         `json:"flags"`
	Cohorts                 []resultCohort   `json:"cohorts"`
	Residuals               residuals        `json:"residuals"`
	Diagnostics             map[string]int64 `json:"diagnostics"`
	RevisionChange          *revisionChange  `json:"revisionChange"`
	Cache                   cacheReceipt     `json:"cache"`
	Nonadditive             nonadditive      `json:"nonadditive"`
}
