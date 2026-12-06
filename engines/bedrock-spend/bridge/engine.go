// Package bridge exposes the existing accounting engine to the unified agent
// application without copying its pricing or reconciliation implementation.
package bridge

import (
	"context"

	bedrockspend "github.com/mschulkind-oss/bedrock-spend"
	"github.com/mschulkind-oss/bedrock-spend/internal/spend"
)

type AdvanceOptions = spend.AdvanceOptions
type TraceEvent = spend.TraceEvent
type UpdateState = spend.UpdateState
type UsageQuery = spend.UsageQuery
type UsageRow = spend.UsageRow

func OpenReadOnly(ctx context.Context, database string) (*Engine, error) {
	return spend.OpenReadOnly(ctx, database)
}

type Engine = spend.Engine
type Options = spend.Options
type SourceConfig = spend.SourceConfig
type ReportQuery = spend.ReportQuery
type Report = spend.Report
type ScanStats = spend.ScanStats
type Event = spend.Event
type Tokens = spend.Tokens
type Summary = spend.Summary
type Window = spend.Window
type Price = spend.Price
type Diagnostic = spend.Diagnostic

// SummarizeSelected delegates all arithmetic and uncertainty to existing engine helpers.
func SummarizeSelected(ctx context.Context, events []Event, prices map[string]Price, coverage bool, undated int64) (Summary, error) {
	return spend.SummarizeSelected(ctx, events, prices, coverage, undated)
}

func Open(ctx context.Context, database string, options Options) (*Engine, error) {
	return spend.Open(ctx, database, options)
}

// DefaultClaudeProjectsRoot resolves the supported host Claude history directory.
func DefaultClaudeProjectsRoot() (string, error) {
	return spend.DefaultClaudeProjectsRoot()
}

// Catalog returns an independent copy of the single embedded list-price catalog.
func Catalog() []byte {
	return append([]byte(nil), bedrockspend.Catalog...)
}
