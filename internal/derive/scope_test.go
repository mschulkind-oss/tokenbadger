package derive

import (
	"net/url"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/uistate"
)

func TestScopeWindow(t *testing.T) {
	defaultAsOf := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	t.Run("unnamed range keeps open start", func(t *testing.T) {
		q := url.Values{}
		scope, err := uistate.ParseQuery(q)
		if err != nil {
			t.Fatal(err)
		}
		since, asOf, err := ScopeWindow(scope, q, defaultAsOf)
		if err != nil {
			t.Fatal(err)
		}
		if !since.IsZero() || !asOf.Equal(defaultAsOf) {
			t.Fatalf("got (%v, %v), want (zero, %v)", since, asOf, defaultAsOf)
		}
	})

	t.Run("named range uses preset width", func(t *testing.T) {
		q := url.Values{"range": {"8h"}}
		scope, err := uistate.ParseQuery(q)
		if err != nil {
			t.Fatal(err)
		}
		since, asOf, err := ScopeWindow(scope, q, defaultAsOf)
		if err != nil {
			t.Fatal(err)
		}
		wantSince := defaultAsOf.Add(-8 * time.Hour)
		if !since.Equal(wantSince) || !asOf.Equal(defaultAsOf) {
			t.Fatalf("got (%v, %v), want (%v, %v)", since, asOf, wantSince, defaultAsOf)
		}
	})

	t.Run("explicit since overrides range", func(t *testing.T) {
		q := url.Values{"since": {"2026-12-07T00:00:00Z"}, "as_of": {"2026-12-07T06:00:00Z"}}
		scope, err := uistate.ParseQuery(q)
		if err != nil {
			t.Fatal(err)
		}
		since, asOf, err := ScopeWindow(scope, q, defaultAsOf)
		if err != nil {
			t.Fatal(err)
		}
		if since.Hour() != 0 || asOf.Hour() != 6 {
			t.Fatalf("unexpected bounds: %v .. %v", since, asOf)
		}
	})

	t.Run("rejects invalid since and inverted bounds", func(t *testing.T) {
		if _, _, err := ScopeWindow(uistate.Scope{}, url.Values{"since": {"nope"}}, defaultAsOf); err == nil {
			t.Fatal("expected timestamp_invalid")
		}
		q := url.Values{"since": {"2026-12-08T00:00:00Z"}}
		if _, _, err := ScopeWindow(uistate.Scope{}, q, defaultAsOf); err == nil {
			t.Fatal("expected since_not_before_as_of")
		}
	})
}

func TestReportScopeOf(t *testing.T) {
	asOf := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	preset := uistate.Scope{Range: uistate.Range8h}
	got := ReportScopeOf(preset, asOf.Add(-8*time.Hour), asOf)
	if got.Range != uistate.Range8h || !got.AsOf.Equal(asOf) {
		t.Fatalf("preset should stay 8h: %+v", got)
	}
	narrowed := ReportScopeOf(preset, asOf.Add(-2*time.Hour), asOf)
	if narrowed.Range != uistate.RangeCustom || narrowed.Since.IsZero() {
		t.Fatalf("narrowed preset should become custom: %+v", narrowed)
	}
}

func TestScopeWindowTodayAnchorsToMidnight(t *testing.T) {
	loc := time.FixedZone("EST", -5*3600)
	defaultAsOf := time.Date(2026, 12, 7, 15, 30, 0, 0, loc)
	q := url.Values{"range": {uistate.RangeToday}}
	scope, err := uistate.ParseQuery(q)
	if err != nil {
		t.Fatal(err)
	}
	since, asOf, err := ScopeWindow(scope, q, defaultAsOf)
	if err != nil {
		t.Fatal(err)
	}
	wantSince := time.Date(2026, 12, 7, 0, 0, 0, 0, loc)
	if !since.Equal(wantSince) || !asOf.Equal(defaultAsOf) {
		t.Fatalf("ScopeWindow(today) = (%v, %v), want (%v, %v)", since, asOf, wantSince, defaultAsOf)
	}
	rep := ReportScopeOf(scope, since, asOf)
	if rep.Range != uistate.RangeToday {
		t.Fatalf("ReportScopeOf(today) = %q, want %q", rep.Range, uistate.RangeToday)
	}
}
