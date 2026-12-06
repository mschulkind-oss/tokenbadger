package wire

import (
	"context"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
)

// Reader is ledger v1; *ledger.Reader implements it and HTTP and CLI consume it.
type Reader interface {
	Status(ctx context.Context) (Status, error)
	Coordinators(ctx context.Context, q CoordinatorsQuery) (Coordinators, error)
	Session(ctx context.Context, q SessionQuery) (Session, error)
	Series(ctx context.Context, q SeriesQuery) (Series, error)
	Coverage(ctx context.Context, q CoverageQuery) (CoverageAnswer, error)
}

// Error is a refusal with an HTTP status and a code; its text is the code.
type Error struct {
	Status int
	Code   string
}

// Error returns the code.
func (e *Error) Error() string { return e.Code }

// CoordinatorsQuery selects the coordinator list.
type CoordinatorsQuery struct {
	From, To  time.Time
	Source    string // explicit | default
	Workspace string // "" all
}

// SessionQuery selects one session's detail.
type SessionQuery struct {
	Harness    event.Harness // "" either
	Session    string
	From, To   *time.Time
	SinceModel string
	RepriceAs  string
}

// SeriesQuery selects a time series.
type SeriesQuery struct {
	From, To  time.Time // aligned to bucket starts in Zone
	Bucket    string
	Zone      *time.Location
	ZoneName  string
	GroupBy   string // one to MaxGroupDims of GroupDims, comma-separated, or GroupNone
	Workspace string
	// Exact-value filters; empty is no filter. Model "(unknown)" selects responses with no recorded model, and
	// Channel takes the channel dimension's keys.
	Model, Harness, Role, Channel string
	// Columns limits the columns layout to these ColumnNames; nil keeps them all.
	Columns []string
	// RequestedFrom and RequestedTo are the instants the query named, before alignment; nil when left out.
	RequestedFrom, RequestedTo *time.Time
	// Asked marks a parsed query, whose answer echoes the requested instants.
	Asked  bool
	Layout string // objects | columns; empty means objects
}

// CoverageQuery selects a coverage answer.
type CoverageQuery struct {
	From, To  *time.Time
	Workspace string
}
