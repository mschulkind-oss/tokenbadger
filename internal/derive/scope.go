// Canonical scope resolution for the windowed web and CLI routes. One grammar
// (internal/uistate) and one window rule, shared by every surface handler so a
// preset or a tag means the same thing on every surface.
package derive

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// ScopeWindow resolves a parsed scope to the concrete [since, as_of] window
// a handler filters on. A lower bound the caller pinned wins: a drilled
// period or a CLI-style since means exactly what it says. A named range is
// the window's width wherever the caller put the bounds, so `range=8h` with
// only as_of pinned is eight hours, not all history under a preset name
// (PA-12). An unnamed range with no lower bound keeps an open window. as_of
// defaults to the snapshot the handler read, and an open window still reports
// that instant, never the zero time.
func ScopeWindow(scope uistate.Scope, q url.Values, defaultAsOf time.Time) (time.Time, time.Time, error) {
	asOf := scope.AsOf
	if asOf.IsZero() {
		asOf = defaultAsOf
	}
	since := scope.Since
	if explicitSince := strings.TrimSpace(q.Get("since")); explicitSince != "" {
		parsed, err := time.Parse(time.RFC3339Nano, explicitSince)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("timestamp_invalid")
		}
		since = parsed.UTC()
	}
	if since.IsZero() {
		if q.Get("range") == "" {
			return time.Time{}, asOf, nil
		}
		since = asOf.Add(-uistate.RangeWindow(scope.Range))
	}
	if !since.Before(asOf) {
		return time.Time{}, time.Time{}, fmt.Errorf("since_not_before_as_of")
	}
	return since, asOf, nil
}

// ReportScopeOf is the scope a derivation envelope reports: the window the
// handler actually priced, not the token the query parsed to. A lower bound
// the caller pinned, or a tag window that narrowed a preset, is a custom
// window -- the spelling the CLI emits -- so the scope, the reproducing URL
// and the explain's inputs all describe the same window. A preset whose own
// width the handler applied keeps its name, because `range=8h` plus `as_of`
// already names that window.
func ReportScopeOf(scope uistate.Scope, since, asOf time.Time) uistate.Scope {
	out := scope
	if since.IsZero() {
		out.AsOf = asOf
		return out
	}
	if scope.Range != uistate.RangeCustom && since.Equal(asOf.Add(-uistate.RangeWindow(scope.Range))) {
		out.AsOf = asOf
		return out
	}
	out.Range = uistate.RangeCustom
	out.Since, out.AsOf = since, asOf
	return out
}

// RangeWindow returns a preset's duration.
func RangeWindow(token string) time.Duration {
	return uistate.RangeWindow(token)
}
