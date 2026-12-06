package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/activity"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/event"
	"github.com/mschulkind-oss/tokenbadger/internal/ledger/wire"
)

type fakeLedger struct {
	err      error
	status   wire.Status
	coord    wire.Coordinators
	session  wire.Session
	series   wire.Series
	coverage wire.CoverageAnswer

	calls    []string
	deadline time.Time
	hasDL    bool
	coordQ   wire.CoordinatorsQuery
	sessionQ wire.SessionQuery
	seriesQ  wire.SeriesQuery
	coverQ   wire.CoverageQuery
}

func (f *fakeLedger) note(ctx context.Context, name string) {
	f.calls = append(f.calls, name)
	f.deadline, f.hasDL = ctx.Deadline()
}
func (f *fakeLedger) Status(ctx context.Context) (wire.Status, error) {
	f.note(ctx, "status")
	return f.status, f.err
}
func (f *fakeLedger) Coordinators(ctx context.Context, q wire.CoordinatorsQuery) (wire.Coordinators, error) {
	f.note(ctx, "coordinators")
	f.coordQ = q
	return f.coord, f.err
}
func (f *fakeLedger) Session(ctx context.Context, q wire.SessionQuery) (wire.Session, error) {
	f.note(ctx, "session")
	f.sessionQ = q
	return f.session, f.err
}
func (f *fakeLedger) Series(ctx context.Context, q wire.SeriesQuery) (wire.Series, error) {
	f.note(ctx, "series")
	f.seriesQ = q
	return f.series, f.err
}
func (f *fakeLedger) Coverage(ctx context.Context, q wire.CoverageQuery) (wire.CoverageAnswer, error) {
	f.note(ctx, "coverage")
	f.coverQ = q
	return f.coverage, f.err
}

func ledgerHandler(l wire.Reader) http.Handler {
	hosts, origins := LocalAuthorities("8310", nil)
	return Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, Ledger: l})
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	return request(h, "GET", "http://localhost:8310"+target, "localhost:8310", "")
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body) != 1 {
		t.Fatalf("not an error body: %q", w.Body.String())
	}
	return body["error"]
}

func TestLedgerStatusRows(t *testing.T) {
	tests := []struct {
		name   string
		ledger wire.Reader
		target string
		status int
		code   string
	}{
		{"unknown parameter", &fakeLedger{}, "/api/ledger/status?x=1", 400, "unknown-parameter"},
		{"unknown parameter on series", &fakeLedger{}, "/api/ledger/series?sinceModel=m", 400, "unknown-parameter"},
		{"repeated parameter", &fakeLedger{}, "/api/ledger/coverage?workspace=a&workspace=b", 400, "repeated-parameter"},
		{"invalid time", &fakeLedger{}, "/api/ledger/coordinators?from=today", 400, "invalid-time"},
		{"invalid range", &fakeLedger{}, "/api/ledger/coverage?from=2026-11-16T00:00:00Z&to=2026-11-15T00:00:00Z", 400, "invalid-range"},
		{"invalid bucket", &fakeLedger{}, "/api/ledger/series?bucket=week", 400, "invalid-bucket"},
		{"invalid group", &fakeLedger{}, "/api/ledger/series?groupBy=color", 400, "invalid-group"},
		{"invalid timezone", &fakeLedger{}, "/api/ledger/series?timezone=Nowhere/Land", 400, "invalid-timezone"},
		{"invalid harness", &fakeLedger{}, "/api/ledger/sessions/abc?harness=codex", 400, "invalid-harness"},
		{"too many buckets", &fakeLedger{}, "/api/ledger/series?timezone=UTC&from=2026-11-01T00:00:00Z&to=2026-11-17T17:00:00Z", 400, "too-many-buckets"},
		{"invalid session id", &fakeLedger{}, "/api/ledger/sessions/a$b", 400, "invalid-session-id"},
		{"unknown path", &fakeLedger{}, "/api/ledger/nope", 404, "not-found"},
		{"bare prefix", &fakeLedger{}, "/api/ledger/", 404, "not-found"},
		{"empty session id", &fakeLedger{}, "/api/ledger/sessions/", 404, "not-found"},
		{"nested session path", &fakeLedger{}, "/api/ledger/sessions/a/b", 404, "not-found"},
		{"status subpath", &fakeLedger{}, "/api/ledger/status/x", 404, "not-found"},
		{"nil ledger", nil, "/api/ledger/status", 503, "ledger-unavailable"},
		{"nil ledger session", nil, "/api/ledger/sessions/abc", 503, "ledger-unavailable"},
		{"nil ledger unknown path", nil, "/api/ledger/nope", 404, "not-found"},
		{"reader 400 harness-required", &fakeLedger{err: &wire.Error{Status: 400, Code: "harness-required"}}, "/api/ledger/sessions/abc", 400, "harness-required"},
		{"reader 400 since-model", &fakeLedger{err: &wire.Error{Status: 400, Code: "since-model-not-observed"}}, "/api/ledger/sessions/abc?sinceModel=m", 400, "since-model-not-observed"},
		{"reader 400 reprice", &fakeLedger{err: &wire.Error{Status: 400, Code: "reprice-model-not-in-catalog"}}, "/api/ledger/sessions/abc?repriceAs=m", 400, "reprice-model-not-in-catalog"},
		{"reader 404", &fakeLedger{err: &wire.Error{Status: 404, Code: "session-not-found"}}, "/api/ledger/sessions/abc", 404, "session-not-found"},
		{"reader 503", &fakeLedger{err: &wire.Error{Status: 503, Code: "ledger-schema-newer"}}, "/api/ledger/status", 503, "ledger-schema-newer"},
		{"wrapped refusal", &fakeLedger{err: fmt.Errorf("x: %w", &wire.Error{Status: 503, Code: "ledger-foreign-file"})}, "/api/ledger/coverage", 503, "ledger-foreign-file"},
		{"missing-class error", &fakeLedger{err: errors.New("ledger-not-created")}, "/api/ledger/status", 503, "ledger-not-created"},
		{"unknown reader error", &fakeLedger{err: errors.New("sqlite: disk I/O at /home/u/secret.db")}, "/api/ledger/series", 500, "ledger-read-failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := get(ledgerHandler(tt.ledger), tt.target)
			if w.Code != tt.status || errorCode(t, w) != tt.code {
				t.Fatalf("got %d %s", w.Code, w.Body.String())
			}
			if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Header())
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Fatal("error text leaked")
			}
		})
	}
}

func TestLedgerNilReaderAnswers503(t *testing.T) {
	w := get(ledgerHandler(nil), "/api/ledger/coordinators")
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestLedgerGuardsApply(t *testing.T) {
	f := &fakeLedger{}
	h := ledgerHandler(f)
	for _, host := range []string{"evil.test:8310", "localhost", ""} {
		if w := request(h, "GET", "http://localhost:8310/api/ledger/status", host, ""); w.Code != 403 || errorCode(t, w) != "host-denied" {
			t.Fatal(host, w.Code)
		}
	}
	if w := request(h, "GET", "http://localhost:8310/api/ledger/status", "localhost:8310", "http://evil.test"); w.Code != 403 || errorCode(t, w) != "origin-denied" {
		t.Fatal(w.Code)
	}
	for _, target := range []string{"/api/ledger/status", "/api/ledger/sessions/abc", "/api/ledger/series", "/api/ledger/nope"} {
		for _, method := range []string{"HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
			w := request(h, method, "http://localhost:8310"+target, "localhost:8310", "")
			if w.Code != 405 || w.Header().Get("Allow") != "GET" {
				t.Fatal(method, target, w.Code)
			}
		}
	}
	if w := request(h, "GET", "http://localhost:8310/api/ledger/status", "localhost:8310", "http://localhost:8311"); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if len(f.calls) != 1 {
		t.Fatalf("reader reached by a refused request: %v", f.calls)
	}
}

func TestLedgerRoutesAndQueries(t *testing.T) {
	f := &fakeLedger{}
	h := ledgerHandler(f)
	fixed := time.Date(2026, 11, 16, 15, 4, 5, 0, time.UTC)
	ledgerNow = func() time.Time { return fixed }
	t.Cleanup(func() { ledgerNow = time.Now })

	for _, target := range []string{"/api/ledger/status", "/api/ledger/coordinators", "/api/ledger/sessions/abc", "/api/ledger/series", "/api/ledger/coverage"} {
		if w := get(h, target); w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
			t.Fatal(target, w.Code, w.Body.String())
		}
	}
	if want := []string{"status", "coordinators", "session", "series", "coverage"}; !reflect.DeepEqual(f.calls, want) {
		t.Fatal(f.calls)
	}
	if f.coordQ.Source != "default" || !f.coordQ.To.Equal(fixed) || !f.coordQ.From.Equal(fixed.Add(-24*time.Hour)) {
		t.Fatal(f.coordQ)
	}
	if f.seriesQ.Bucket != "hour" || f.seriesQ.GroupBy != "model" || f.seriesQ.ZoneName != "America/New_York" {
		t.Fatal(f.seriesQ)
	}
	if f.coverQ.From != nil || f.coverQ.To != nil {
		t.Fatal(f.coverQ)
	}

	get(h, "/api/ledger/sessions/0f3c-9a?harness=pi&sinceModel=m1&repriceAs=m2&to=2026-11-16T00:00:00Z")
	q := f.sessionQ
	if q.Session != "0f3c-9a" || q.Harness != event.Pi || q.SinceModel != "m1" || q.RepriceAs != "m2" || q.From != nil || q.To == nil {
		t.Fatal(q)
	}
	get(h, "/api/ledger/coordinators?workspace=%2Fhome%2Fu%2Fa&from=2026-11-15T00:00:00Z")
	if f.coordQ.Workspace != "/home/u/a" || f.coordQ.Source != "explicit" {
		t.Fatal(f.coordQ)
	}
	// 400 buckets pass, 401 do not.
	if w := get(h, "/api/ledger/series?timezone=UTC&from=2026-11-01T00:00:00Z&to=2026-11-17T16:00:00Z"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLedgerCapabilitiesNeedsNoLedger(t *testing.T) {
	for _, h := range []http.Handler{ledgerHandler(&fakeLedger{}), ledgerHandler(nil)} {
		w := get(h, "/api/ledger/capabilities")
		var got wire.Capabilities
		if err := json.Unmarshal(w.Body.Bytes(), &got); w.Code != 200 || err != nil || !reflect.DeepEqual(got, wire.Describe()) {
			t.Fatal(w.Code, err, w.Body.String())
		}
		if w := get(h, "/api/ledger/capabilities?x=1"); w.Code != 400 || errorCode(t, w) != "unknown-parameter" {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestLedgerSeriesDefaultsToProfileZone(t *testing.T) {
	f := &fakeLedger{}
	hosts, origins := LocalAuthorities("8310", nil)
	h := Handler(NewHub(activity.Empty(time.Now())), Config{Hosts: hosts, Origins: origins, Ledger: f, LedgerZone: "Europe/Berlin"})
	if w := get(h, "/api/ledger/series"); w.Code != 200 || f.seriesQ.ZoneName != "Europe/Berlin" {
		t.Fatal(w.Code, f.seriesQ.ZoneName)
	}
	if w := get(h, "/api/ledger/series?timezone=UTC"); w.Code != 200 || f.seriesQ.ZoneName != "UTC" {
		t.Fatal(w.Code, f.seriesQ.ZoneName)
	}
	if w := get(h, "/api/ledger/series?timezone="); w.Code != 400 || errorCode(t, w) != "invalid-timezone" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLedgerRequestRunsUnderFiveSecondContext(t *testing.T) {
	f := &fakeLedger{}
	start := time.Now()
	get(ledgerHandler(f), "/api/ledger/status")
	if !f.hasDL {
		t.Fatal("no deadline")
	}
	if d := f.deadline.Sub(start); d < 4*time.Second || d > 5*time.Second+time.Second/2 {
		t.Fatal(d)
	}
}

func TestLedgerTimeoutIsNotLeaked(t *testing.T) {
	f := &fakeLedger{err: context.DeadlineExceeded}
	w := get(ledgerHandler(f), "/api/ledger/status")
	if w.Code != 500 || errorCode(t, w) != "ledger-read-failed" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestLedgerEncodingMatchesGolden(t *testing.T) {
	load := func(name string, into any) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(into); err != nil {
			t.Fatalf("%s does not decode into the wire types: %v", name, err)
		}
		return data
	}
	f := &fakeLedger{}
	tests := []struct {
		file, target string
		into         any
	}{
		{"ledger-status.json", "/api/ledger/status", &f.status},
		{"ledger-coordinators.json", "/api/ledger/coordinators", &f.coord},
		{"ledger-session.json", "/api/ledger/sessions/abc", &f.session},
		{"ledger-series.json", "/api/ledger/series", &f.series},
		{"ledger-coverage.json", "/api/ledger/coverage", &f.coverage},
	}
	h := ledgerHandler(f)
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			golden := load(tt.file, tt.into)
			w := get(h, tt.target)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var got, want any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(golden, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				g, _ := json.MarshalIndent(got, "", " ")
				e, _ := json.MarshalIndent(want, "", " ")
				t.Fatalf("encoded answer differs from golden\n got: %s\nwant: %s", g, e)
			}
		})
	}
	t.Run("error", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "testdata", "ledger-error.json"))
		if err != nil {
			t.Fatal(err)
		}
		w := get(ledgerHandler(&fakeLedger{}), "/api/ledger/series?timezone=UTC&from=2026-01-01T00:00:00Z&to=2026-12-01T00:00:00Z")
		var got, want any
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || json.Unmarshal(data, &want) != nil || !reflect.DeepEqual(got, want) || w.Code != 400 {
			t.Fatal(w.Code, w.Body.String(), string(data))
		}
	})
}
