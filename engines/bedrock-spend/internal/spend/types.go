package spend

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

type Options struct{ Workers int }
type SourceConfig struct {
	// DiscoveryIncomplete retains prior facts while the supplied inventory is partial.
	DiscoveryIncomplete bool
	WorkspaceRoots      []string
	NativeRoots         map[string][]string
	NativeDefaults      bool
	PathMaps            map[string]string
}
type Assumption struct {
	Match  map[string]string `json:"match"`
	Values map[string]string `json:"values"`
	From   string            `json:"from,omitempty"`
	Before string            `json:"before,omitempty"`
}
type ReportQuery struct {
	Now                      time.Time
	Timezone, Mode           string
	Catalog                  []byte
	Assumptions              []Assumption
	Projects, Agents, Models []string
	FromDate, ToDate         string
}
type Diagnostic struct {
	Code   string `json:"code"`
	Count  int64  `json:"count,omitempty"`
	Path   string `json:"path,omitempty"`
	Offset int64  `json:"offset,omitempty"`
}

// MarshalJSON preserves the oracle distinction between source diagnostics and
// line diagnostics at offset zero.
func (d Diagnostic) MarshalJSON() ([]byte, error) {
	m := map[string]any{"code": d.Code}
	if d.Count > 0 {
		m["count"] = d.Count
	}
	if d.Path != "" {
		m["path"] = d.Path
	}
	if strings.HasPrefix(d.Code, "claude-metadata-") {
		m["offset"] = d.Offset
	}
	switch d.Code {
	case "token-count-out-of-range", "token-schema-unknown", "responses-write-semantics-unverified", "incomplete-tail", "malformed-line", "unsupported-session-version", "invalid-token-count", "missing-token-count", "cache-write-split-invalid", "timestamp-unknown", "missing-session-header", "dedupe-unverified", "failed-or-aborted-response":
		m["offset"] = d.Offset
	}
	return json.Marshal(m)
}

type ScanStats struct {
	committedBytes       int64
	bounded              bool
	ClaudeMetadataScan   *ClaudeMetadataScan `json:"claude_metadata_scan,omitempty"`
	metadataPairs        map[joinKey]bool
	metadataRequests     map[string]bool
	FilesScanned         int                `json:"files_scanned"`
	FilesStatted         int                `json:"files_statted"`
	FilesOpened          int                `json:"files_opened"`
	FilesHashed          int                `json:"files_hashed"`
	CheckpointBytes      int64              `json:"checkpoint_bytes"`
	BytesRead            int64              `json:"bytes_read"`
	LinesRead            int                `json:"lines_read"`
	NewLines             int                `json:"new_lines"`
	RequestsReselected   int                `json:"requests_reselected"`
	RequestsRepriced     int                `json:"requests_repriced"`
	ObservationsDecoded  int                `json:"observations_decoded"`
	DiscoveryDirsChecked int                `json:"discovery_dirs_checked"`
	DiscoveryDirsRead    int                `json:"discovery_dirs_read"`
	PhaseDurations       map[string]float64 `json:"phase_durations_ms"`
	Warnings             []Diagnostic       `json:"warnings"`
}
type Tokens struct {
	Input        *int64            `json:"input"`
	Output       *int64            `json:"output"`
	CacheRead    *int64            `json:"cache_read"`
	CacheWrite   *int64            `json:"cache_write"`
	Writes       map[string]*int64 `json:"writes"`
	ContextInput *int64            `json:"context_input"`
}
type Provenance struct {
	// PhysicalAgent names the parser/source namespace, never a payload identity.
	PhysicalAgent   string   `json:"physical_agent,omitempty"`
	SourceWorkspace *string  `json:"source_workspace,omitempty"`
	Path            string   `json:"path"`
	Offset          int64    `json:"offset"`
	Aliases         []string `json:"aliases"`
	Project         *string  `json:"project"`
	Cwd             *string  `json:"cwd"`
	MappedCwd       *string  `json:"mapped_cwd"`
	Stale           bool     `json:"stale"`
}
type Variant struct {
	RawUsage  map[string]any `json:"raw_usage"`
	Tokens    Tokens         `json:"tokens"`
	Timestamp *string        `json:"timestamp"`
	Model     *string        `json:"model"`
	Provider  *string        `json:"provider"`
}
type Event struct {
	AccountingEvidence map[string]any   `json:"accounting_evidence,omitempty"`
	ClientCostUSD      *string          `json:"client_cost_usd,omitempty"`
	BillingMetadata    *BillingMetadata `json:"billing_metadata,omitempty"`
	Agent              string           `json:"agent"`
	Kind               string           `json:"kind"`
	SessionID          *string          `json:"session_id"`
	EntryID            *string          `json:"entry_id"`
	ResponseID         *string          `json:"response_id"`
	RequestID          *string          `json:"request_id"`
	Provider           *string          `json:"provider"`
	Model              *string          `json:"model"`
	API                *string          `json:"api"`
	Route              *string          `json:"route"`
	Tier               *string          `json:"tier"`
	TierResolved       *string          `json:"tier_resolved"`
	TierRequested      *string          `json:"tier_requested"`
	TierObserved       *string          `json:"tier_observed"`
	Cwd                *string          `json:"cwd"`
	Timestamp          *string          `json:"timestamp"`
	PersistedTimestamp *string          `json:"persisted_timestamp"`
	StopReason         *string          `json:"stop_reason"`
	Schema             string           `json:"schema"`
	RawUsage           map[string]any   `json:"raw_usage"`
	Tokens             Tokens           `json:"tokens"`
	Warnings           []string         `json:"warnings"`
	ParentSession      *string          `json:"parent_session"`
	EventID            string           `json:"event_id,omitempty"`
	Project            *string          `json:"project"`
	MappedCwd          *string          `json:"mapped_cwd"`
	SourceWorkspace    *string          `json:"source_workspace"`
	SourcePath         string           `json:"source_path,omitempty"`
	Offset             int64            `json:"offset"`
	LineageRoot        *string          `json:"lineage_root,omitempty"`
	LineageMissing     bool             `json:"lineage_missing,omitempty"`
	Provenance         []Provenance     `json:"provenance,omitempty"`
	SnapshotCount      int              `json:"snapshot_count,omitempty"`
	Variants           []Variant        `json:"variants,omitempty"`
}
type Price struct {
	BillingMetadata *BillingMetadata `json:"billing_metadata,omitempty"`
	Status          string           `json:"status"`
	CostUSD         *string          `json:"cost_usd"`
	KnownCostUSD    string           `json:"known_cost_usd"`
	Reasons         []string         `json:"reasons"`
	Notes           []string         `json:"notes"`
	CatalogRevision string           `json:"catalog_revision"`
	Mode            string           `json:"mode"`
	Currency        string           `json:"currency"`
	ListEstimate    bool             `json:"list_estimate"`
	RateID          *string          `json:"rate_id"`
	RateSource      *string          `json:"rate_source"`
	UnpricedTokens  int64            `json:"unpriced_tokens"`
	Tokens          *Tokens          `json:"tokens,omitempty"`
	Selection       map[string]any   `json:"selection,omitempty"`
}
type Summary struct {
	BillingEvidence map[string]int64 `json:"billing_evidence,omitempty"`
	Events          int64            `json:"events"`
	PricedEvents    int64            `json:"priced_events"`
	UnpricedEvents  int64            `json:"unpriced_events"`
	ExcludedEvents  int64            `json:"excluded_events"`
	ZeroUsageEvents int64            `json:"zero_usage_events"`
	Tokens          map[string]int64 `json:"tokens"`
	UnpricedTokens  int64            `json:"unpriced_tokens"`
	KnownCostUSD    string           `json:"known_cost_usd"`
	CostUSD         *string          `json:"cost_usd"`
	Partial         bool             `json:"partial"`
	UnpricedReasons map[string]int64 `json:"unpriced_reasons"`
	Notes           []string         `json:"notes"`
	// Persist reference counts so subtraction removes the last occurrence exactly.
	NoteCounts map[string]int64 `json:"-"`
}
type Window struct {
	Summary
	Start     string             `json:"start"`
	End       string             `json:"end"`
	Date      string             `json:"date,omitempty"`
	ByProject map[string]Summary `json:"by_project"`
	ByAgent   map[string]Summary `json:"by_agent"`
	ByModel   map[string]Summary `json:"by_model"`
}
type Report struct {
	ClaudeMetadata   *ClaudeMetadataSummary `json:"claude_metadata,omitempty"`
	SchemaVersion    int                    `json:"schema_version"`
	GeneratedAt      string                 `json:"generated_at"`
	Timezone         string                 `json:"timezone"`
	Currency         string                 `json:"currency"`
	ListEstimate     bool                   `json:"list_estimate"`
	PricingMode      string                 `json:"pricing_mode"`
	CatalogRevision  string                 `json:"catalog_revision"`
	CoverageComplete bool                   `json:"coverage_complete"`
	CoverageNote     string                 `json:"coverage_note"`
	CoverageWarnings []Diagnostic           `json:"coverage_warnings"`
	UndatedEvents    int64                  `json:"undated_events"`
	Today            Window                 `json:"today"`
	LastHour         Window                 `json:"last_hour"`
	Daily            []Window               `json:"daily"`
	MonthToDate      Window                 `json:"month_to_date"`
	DateRange        *Window                `json:"date_range,omitempty"`
}
type Engine struct {
	db                 *sql.DB
	database           string
	mu                 sync.Mutex
	workers            int
	repositoryScope    string
	repositoryUntil    time.Time
	repositories       []string
	repositoryWarnings []Diagnostic
}
type sqlRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
func ptr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
func integer(n int64) *int64 { return &n }
