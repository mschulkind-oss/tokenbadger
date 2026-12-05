// Canonical scope resolution for the windowed web routes. One grammar
// (internal/uistate) and one window rule, shared by the Explore,
// Performance and cost handlers, so a preset or a tag means the same thing
// on every surface (design §2.2 rule 6, plan §8.1).
package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

// scopeWindow resolves a parsed scope to the concrete [since, as_of] window
// a handler filters on. A lower bound the caller pinned wins: a drilled
// period or a CLI-style since means exactly what it says. A named range is
// the window's width wherever the caller put the bounds, so `range=8h` with
// only as_of pinned is eight hours, not all history under a preset name
// (PA-12). An unnamed range with no lower bound keeps the pre-R0 open window,
// so a legacy Explore or Performance call does not silently narrow to the
// grammar's client-side 24h default. as_of defaults to the snapshot the
// handler read, and an open window still reports that instant, never the
// zero time (plan §7.1).
func scopeWindow(scope uistate.Scope, q url.Values, defaultAsOf time.Time) (time.Time, time.Time, error) {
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
		since = asOf.Add(-rangeWindow(scope.Range))
	}
	if !since.Before(asOf) {
		return time.Time{}, time.Time{}, fmt.Errorf("since_not_before_as_of")
	}
	return since, asOf, nil
}

// reportScopeOf is the scope a derivation envelope reports: the window the
// handler actually priced, not the token the query parsed to. A lower bound
// the caller pinned, or a tag window that narrowed a preset, is a custom
// window -- the spelling the CLI emits -- so the scope, the reproducing URL
// and the explain's inputs all describe the same window. A preset whose own
// width the handler applied keeps its name, because `range=8h` plus `as_of`
// already names that window.
func reportScopeOf(scope uistate.Scope, since, asOf time.Time) uistate.Scope {
	out := scope
	if since.IsZero() {
		// An open start is the pre-R0 legacy window (PA-12); the preset name
		// is the only width the caller named.
		out.AsOf = asOf
		return out
	}
	if scope.Range != uistate.RangeCustom && since.Equal(asOf.Add(-rangeWindow(scope.Range))) {
		out.AsOf = asOf
		return out
	}
	out.Range = uistate.RangeCustom
	out.Since, out.AsOf = since, asOf
	return out
}

// rangeWindow is a preset's width. last-seen never reaches the server
// (uistate rejects it), so it has no width here.
func rangeWindow(token string) time.Duration {
	switch token {
	case uistate.Range8h:
		return 8 * time.Hour
	case uistate.Range7d:
		return 7 * 24 * time.Hour
	case uistate.Range30d:
		return 30 * 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}
