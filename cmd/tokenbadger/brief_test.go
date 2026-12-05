package main

// Brief CLI contract tests: the verb emits the same envelope as the
// endpoint for one pinned window (acceptance check 4), and text mode renders
// `unknown` for a null cost instead of inventing a zero.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// pinBriefFixture drives both consumers from one scan and one pair of store
// paths, so the parity comparison has nothing else to differ on.
func pinBriefFixture(t *testing.T, res local.Result) (tagsPath, generationsPath string) {
	t.Helper()
	tagsPath = writeTagFixture(t)
	generationsPath = ""
	oldScan, oldPaths, oldSubs := briefScan, briefPaths, briefSubscriptions
	briefScan = func(local.Options) local.Result { return res }
	briefPaths = func() (string, string) { return tagsPath, generationsPath }
	briefSubscriptions = func() []pricing.Subscription { return []pricing.Subscription{localfixture.Subscription()} }
	t.Cleanup(func() { briefScan, briefPaths, briefSubscriptions = oldScan, oldPaths, oldSubs })
	return tagsPath, generationsPath
}

// envelopeData is the raw data block plus the envelope facts parity must
// agree on.
type envelopeData struct {
	Data     json.RawMessage `json:"data"`
	Matched  int             `json:"matched"`
	N        int             `json:"n"`
	NUnit    string          `json:"n_unit"`
	Grain    string          `json:"grain"`
	Partial  bool            `json:"partial"`
	Stale    json.RawMessage `json:"stale"`
	Scope    json.RawMessage `json:"scope"`
	Warnings json.RawMessage `json:"warnings"`
}

// TestBriefEndpointMatchesCLI: one pinned window, two consumers, one payload.
// Both query shapes an agent can copy are covered: the explicit custom range,
// and the bare pinned bounds the live-corpus gate uses (no `range` token).
func TestBriefEndpointMatchesCLI(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	tagsPath, generationsPath := pinBriefFixture(t, res)
	mux := briefMux(t, res, tagsPath, generationsPath, subs)

	for _, query := range []string{
		"range=custom&since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z",
		"since=2026-10-12T00:00:00Z&as_of=2026-10-12T08:00:00Z",
	} {
		briefParity(t, mux, query)
	}
}

// TestBriefTaggedScopeReportsThePricedWindow: a tag window narrows the bounds
// the brief prices (`tags.Window` in buildBrief), so the CLI must report the
// narrowed window the endpoint reports, not the wider bounds its flags parsed
// -- the divergence 3010d50 fixed for the endpoint alone. The tag's own start
// (2026-10-07T18:12:00Z) is later than the requested since, so the two spell
// different windows.
func TestBriefTaggedScopeReportsThePricedWindow(t *testing.T) {
	res, subs := briefFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	tagsPath, generationsPath := pinBriefFixture(t, res)
	mux := briefMux(t, res, tagsPath, generationsPath, subs)

	cli := briefParityArgs(t, mux,
		"/api/v1/brief?since=2026-10-01T00:00:00Z&as_of=2026-10-12T08:00:00Z&tag=streamlake-pinned",
		[]string{
			"--format", "json", "--since", "2026-10-01T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z",
			"--tag", "streamlake-pinned", "--no-default-homes",
		})
	var scope scopeScope
	if err := json.Unmarshal(cli.Scope, &scope); err != nil {
		t.Fatalf("decode cli scope: %v\n%s", err, cli.Scope)
	}
	if scope.Range != "custom" || scope.Since != "2026-10-07T18:12:00Z" || scope.AsOf != "2026-10-12T08:00:00Z" {
		t.Fatalf("cli scope = %+v, want the tag-narrowed window", scope)
	}
	if cli.Matched == 0 {
		t.Fatalf("the tag-narrowed window priced no rows, so the scope is untested")
	}
}

func briefParity(t *testing.T, mux *http.ServeMux, query string) {
	t.Helper()
	briefParityArgs(t, mux, query, []string{
		"--format", "json", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z",
		"--no-default-homes",
	})
}

// briefParityArgs compares the two consumers for one query and the CLI flags
// that ask for it: the data block byte-for-byte, the counts, and the scope.
func briefParityArgs(t *testing.T, mux *http.ServeMux, query string, cliArgs []string) envelopeData {
	t.Helper()
	rec, _ := getBrief(t, mux, "/api/v1/brief?"+query)
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var served envelopeData
	if err := json.Unmarshal(rec.Body.Bytes(), &served); err != nil {
		t.Fatal(err)
	}

	var out, diag bytes.Buffer
	code := runBrief(cliArgs, &out, &diag)
	if code != 0 {
		t.Fatalf("runBrief = %d: %s", code, diag.String())
	}
	var cli envelopeData
	if err := json.Unmarshal(out.Bytes(), &cli); err != nil {
		t.Fatalf("decode cli: %v\n%s", err, out.String())
	}

	// Byte-for-byte over the data block: the CLI pretty-prints its envelope,
	// so compact both before comparing the bytes.
	servedData, cliData := compactJSON(t, served.Data), compactJSON(t, cli.Data)
	if !bytes.Equal(servedData, cliData) {
		t.Fatalf("data differs between endpoint and CLI:\nendpoint %s\ncli      %s", servedData, cliData)
	}
	if served.Matched != cli.Matched || served.N != cli.N || served.Grain != cli.Grain ||
		served.NUnit != cli.NUnit || served.Partial != cli.Partial {
		t.Fatalf("envelope differs: endpoint %+v cli %+v", served, cli)
	}
	if !bytes.Equal(compactJSON(t, served.Scope), compactJSON(t, cli.Scope)) ||
		!bytes.Equal(compactJSON(t, served.Stale), compactJSON(t, cli.Stale)) {
		t.Fatalf("scope/stale differ for %q:\nendpoint %s %s\ncli %s %s",
			query, served.Scope, served.Stale, cli.Scope, cli.Stale)
	}
	return cli
}

func TestBriefTextRendersUnknown(t *testing.T) {
	// A single unpriceable row: the window total is unknown, never zero.
	res := local.Result{Observations: []local.Observation{{
		IdentityKey: "id-mystery", Disposition: "included", Repo: "alpha",
		Session: "s1", Model: "mystery-model", Provider: "",
		Time: briefAtForTest("2026-10-12T01:00:00Z"),
		Tokens: local.Tokens{
			Input:     local.Token{Value: int64Ptr(10)},
			Output:    local.Token{Value: int64Ptr(5)},
			CacheRead: local.Token{Value: int64Ptr(0)},
		},
	}}}
	pinBriefFixture(t, res)
	var out, diag bytes.Buffer
	code := runBrief([]string{
		"--format", "text", "--since", "2026-10-12T00:00:00Z", "--as-of", "2026-10-12T08:00:00Z",
		"--no-default-homes",
	}, &out, &diag)
	if code != 0 {
		t.Fatalf("runBrief = %d: %s", code, diag.String())
	}
	text := out.String()
	if !strings.Contains(text, "blended unknown") {
		t.Fatalf("text does not render unknown:\n%s", text)
	}
	if strings.Contains(text, "$0.00") {
		t.Fatalf("text renders an unknown cost as $0.00:\n%s", text)
	}
	if !strings.Contains(text, "share of known cost") {
		t.Fatalf("text does not label the share denominator:\n%s", text)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func compactJSON(t *testing.T, raw json.RawMessage) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatalf("compact: %v", err)
	}
	return buf.Bytes()
}

func briefAtForTest(ts string) time.Time {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}
