package main

// Cache CLI contract tests: the verb emits the same data block as the
// endpoint for one pinned window (acceptance check 4), and text mode renders
// `unknown`/`n/a` with a reason instead of inventing a zero.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// pinCacheFixture drives both consumers from one scan and one pair of store
// paths, so the parity comparison has nothing else to differ on.
func pinCacheFixture(t *testing.T, res local.Result) (tagsPath, generationsPath string) {
	t.Helper()
	tagsPath = writeTagFixture(t)
	generationsPath = cacheFixtureGenerations(t)
	oldScan, oldPaths, oldSubs := cacheScan, cachePaths, cacheSubscriptions
	cacheScan = func(local.Options) local.Result { return res }
	cachePaths = func() (string, string) { return tagsPath, generationsPath }
	cacheSubscriptions = func() []pricing.Subscription { return []pricing.Subscription{localfixture.Subscription()} }
	t.Cleanup(func() { cacheScan, cachePaths, cacheSubscriptions = oldScan, oldPaths, oldSubs })
	return tagsPath, generationsPath
}

// cacheEnvelopeData is envelopeData plus the four facts plan §1.2 row 5 names
// beyond the brief's parity set: the freshness list, the tag scope, the card
// version and the agent link. A zero on both sides would compare equal, so the
// test also asserts each is carried.
type cacheEnvelopeData struct {
	envelopeData
	TagScope        []string        `json:"tag_scope"`
	RateCardVersion string          `json:"rate_card_version"`
	AgentLink       json.RawMessage `json:"agent_link"`
}

// TestCacheEndpointMatchesCLI: one pinned window, two consumers, one payload.
func TestCacheEndpointMatchesCLI(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	tagsPath, generationsPath := pinCacheFixture(t, res)
	mux := cacheMux(t, res, tagsPath, generationsPath, subs)

	for _, tc := range []struct {
		name            string
		query           string
		cliArgs         []string
		wantTagScope    []string
		wantCardVersion string
	}{
		{
			name:  "custom range",
			query: "range=custom&since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z",
			cliArgs: []string{
				"--format", "json", "--since", "2026-10-01T00:00:00Z", "--as-of", "2026-10-13T00:00:00Z",
				"--no-default-homes",
			},
		},
		{
			name:  "tag scope",
			query: "since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z&tag=streamlake-pinned",
			cliArgs: []string{
				"--format", "json", "--since", "2026-10-01T00:00:00Z", "--as-of", "2026-10-13T00:00:00Z",
				"--tag", "streamlake-pinned", "--no-default-homes",
			},
			wantTagScope: []string{"streamlake-pinned"},
		},
		{
			name:  "pinned card",
			query: "range=custom&since=2026-10-01T00:00:00Z&as_of=2026-10-13T00:00:00Z&card_version=streamlake-floor@2026-10-21",
			cliArgs: []string{
				"--format", "json", "--since", "2026-10-01T00:00:00Z", "--as-of", "2026-10-13T00:00:00Z",
				"--card-version", "streamlake-floor@2026-10-21", "--no-default-homes",
			},
			wantCardVersion: "streamlake-floor@2026-10-21",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := getCache(t, mux, "/api/v1/cache?"+tc.query)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			var served cacheEnvelopeData
			if err := json.Unmarshal(rec.Body.Bytes(), &served); err != nil {
				t.Fatal(err)
			}
			var out, diag bytes.Buffer
			if code := runCache(tc.cliArgs, &out, &diag); code != 0 {
				t.Fatalf("runCache = %d: %s", code, diag.String())
			}
			var cli cacheEnvelopeData
			if err := json.Unmarshal(out.Bytes(), &cli); err != nil {
				t.Fatalf("decode cli: %v\n%s", err, out.String())
			}
			servedData, cliData := compactJSON(t, served.Data), compactJSON(t, cli.Data)
			if !bytes.Equal(servedData, cliData) {
				t.Fatalf("data differs between endpoint and CLI:\nendpoint %s\ncli      %s", servedData, cliData)
			}
			if served.Matched != cli.Matched || served.N != cli.N || served.NUnit != cli.NUnit ||
				served.Grain != cli.Grain || served.Partial != cli.Partial {
				t.Fatalf("envelope differs: served %+v cli %+v", served, cli)
			}
			// Carried, not merely equal: a fact missing from both sides would
			// pass a bare comparison.
			if served.Stale == nil || len(served.AgentLink) == 0 {
				t.Fatalf("envelope facts absent: stale=%s rate_card_version=%q agent_link=%s",
					served.Stale, served.RateCardVersion, served.AgentLink)
			}
			if served.RateCardVersion != tc.wantCardVersion {
				t.Fatalf("rate_card_version = %q, want %q", served.RateCardVersion, tc.wantCardVersion)
			}
			if !bytes.Equal(compactJSON(t, served.Stale), compactJSON(t, cli.Stale)) ||
				served.RateCardVersion != cli.RateCardVersion ||
				!bytes.Equal(compactJSON(t, served.AgentLink), compactJSON(t, cli.AgentLink)) ||
				strings.Join(served.TagScope, ",") != strings.Join(cli.TagScope, ",") {
				t.Fatalf("envelope facts differ: served stale=%s card=%q tags=%v link=%s\ncli    stale=%s card=%q tags=%v link=%s",
					served.Stale, served.RateCardVersion, served.TagScope, served.AgentLink,
					cli.Stale, cli.RateCardVersion, cli.TagScope, cli.AgentLink)
			}
			if strings.Join(served.TagScope, ",") != strings.Join(tc.wantTagScope, ",") {
				t.Fatalf("tag_scope = %v, want %v", served.TagScope, tc.wantTagScope)
			}
		})
	}
}

// TestCacheTextRendersNulls: an empty window prints unknown/n/a with reasons,
// never 0% or $0.00.
func TestCacheTextRendersNulls(t *testing.T) {
	res, subs := cacheFixtureResult(t), []pricing.Subscription{localfixture.Subscription()}
	pinCacheFixture(t, res)
	mux := cacheMux(t, res, writeTagFixture(t), cacheFixtureGenerations(t), subs)
	_ = mux

	var out, diag bytes.Buffer
	if code := runCache([]string{
		"--format", "text", "--since", "2020-01-01T00:00:00Z", "--as-of", "2020-01-02T00:00:00Z",
		"--no-default-homes",
	}, &out, &diag); code != 0 {
		t.Fatalf("runCache = %d: %s", code, diag.String())
	}
	text := out.String()
	for _, want := range []string{"window rate unknown", "unknown", "n/a"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text lacks %q:\n%s", want, text)
		}
	}
	for _, banned := range []string{"$0.000000", "0.0000%"} {
		if strings.Contains(text, banned) {
			t.Fatalf("text invents a zero (%q):\n%s", banned, text)
		}
	}
	if !strings.Contains(text, "no_sessions_in_window") {
		t.Fatalf("text does not name the flapping null reason:\n%s", text)
	}
}
