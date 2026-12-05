package main

// The Models parity gate (plan §1.2 row 8): one fixture scan drives both
// consumers, and json.Marshal(data) is byte-identical for the same pinned
// window, grain, sense and tag scope. The text renderer's nulls are asserted
// here too, because a rendering that invents a number is the same defect.

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/localfixture"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// pinModelsCLI points the CLI seams at one fixture for the duration of a
// test, so the parity gate drives runModels without a temp home. The seam
// applies the scan's own bounds (modelsWindowedResult mirrors local.Scan), so
// a fixture can hold rows outside the requested window and still drive a
// realistic CLI scan.
func pinModelsCLI(t *testing.T, res local.Result, subs []pricing.Subscription, tagsPath, generationsPath string) {
	t.Helper()
	oldScan, oldSubs, oldPaths := modelsScan, modelsSubscriptions, modelsPaths
	t.Cleanup(func() { modelsScan, modelsSubscriptions, modelsPaths = oldScan, oldSubs, oldPaths })
	modelsScan = func(o local.Options) local.Result { return modelsWindowedResult(res, o.Since, o.AsOf) }
	modelsSubscriptions = func() []pricing.Subscription { return subs }
	modelsPaths = func() (string, string) { return tagsPath, generationsPath }
}

// modelsWindowRow is one request observation at a chosen time and provider,
// so a fixture can carry rows outside the pinned window.
func modelsWindowRow(ts, model, provider string) local.Observation {
	t, _ := time.Parse(time.RFC3339, ts)
	one := int64(1)
	return local.Observation{
		IdentityKey: "window-" + ts, Disposition: "included", Agent: "pi",
		Repo: "alpha", Model: model, Provider: provider, Time: t,
		Tokens: local.Tokens{Input: local.Token{Value: &one, Fidelity: "observed"}},
	}
}

func runModelsView(t *testing.T, args ...string) modelsEnvelopeView {
	t.Helper()
	var out, diag strings.Builder
	if code := runModels(args, &out, &diag); code != 0 {
		t.Fatalf("runModels exit %d: %s", code, diag.String())
	}
	var env modelsEnvelopeView
	if err := json.Unmarshal([]byte(out.String()), &env); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	return env
}

// TestModelsEndpointMatchesCLI: the same fixture, window, grain and sense
// through both consumers yields byte-identical data (explain included) and
// the same envelope facts. Both a pinned window and a tag-scoped request are
// exercised, because a tag narrows the window in a second place.
func TestModelsEndpointMatchesCLI(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	since, asOf := "2026-10-01T00:00:00Z", "2026-10-13T00:00:00Z"
	// Rows outside the pinned window, on the first route: the scan drops both
	// sides, so an endpoint readiness built from the unscoped snapshot would
	// report a different n and denominator for that route.
	res.Observations = append(res.Observations,
		modelsWindowRow("2026-09-20T00:00:00Z", "mystery-old", ""),
		modelsWindowRow("2026-10-20T00:00:00Z", "mystery-late", ""),
		modelsWindowRow("2026-10-20T01:00:00Z", "mystery-later", ""))

	cases := []struct {
		name       string
		tagsPath   string
		cliArgs    []string
		endpointQS string
	}{
		{
			name:     "pinned-window",
			tagsPath: "",
			cliArgs: []string{"--format", "json", "--since", since, "--as-of", asOf,
				"--grain", "tokstats", "--sense", "shadow"},
			endpointQS: "since=" + since + "&as_of=" + asOf + "&grain=tokstats&sense=shadow",
		},
		{
			name:     "tag-scoped",
			tagsPath: writeModelsTagFixture(t),
			cliArgs: []string{"--format", "json", "--since", since, "--as-of", asOf,
				"--grain", "tokstats", "--sense", "shadow", "--tag", "mid"},
			endpointQS: "since=" + since + "&as_of=" + asOf + "&grain=tokstats&sense=shadow&tag=mid",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pinModelsCLI(t, res, subs, tc.tagsPath, "")
			cli := runModelsView(t, tc.cliArgs...)
			mux := modelsMux(t, res, tc.tagsPath, "", subs)
			rec, endpoint := getModels(t, mux, "/api/v1/models?"+tc.endpointQS)
			if rec.Code != 200 {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}

			if len(cli.Data.Ledger) == 0 || cli.Data.WindowCost.Explain == nil {
				t.Fatalf("payload is too thin to prove parity: ledger=%d explain=%v",
					len(cli.Data.Ledger), cli.Data.WindowCost.Explain)
			}
			cliData, err := json.Marshal(cli.Data)
			if err != nil {
				t.Fatal(err)
			}
			endpointData, err := json.Marshal(endpoint.Data)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(cliData, endpointData) {
				i := 0
				for i < len(cliData) && i < len(endpointData) && cliData[i] == endpointData[i] {
					i++
				}
				lo := i - 60
				if lo < 0 {
					lo = 0
				}
				hi := i + 60
				if hi > len(cliData) {
					hi = len(cliData)
				}
				hi2 := i + 60
				if hi2 > len(endpointData) {
					hi2 = len(endpointData)
				}
				t.Fatalf("data bytes differ at %d:\n cli: %s\n api: %s", i, cliData[lo:hi], endpointData[lo:hi2])
			}

			if cli.Grain != endpoint.Grain || cli.N != endpoint.N || cli.NUnit != endpoint.NUnit ||
				cli.Partial != endpoint.Partial {
				t.Fatalf("envelope facts differ: cli(grain=%q n=%d unit=%q partial=%v) api(grain=%q n=%d unit=%q partial=%v)",
					cli.Grain, cli.N, cli.NUnit, cli.Partial, endpoint.Grain, endpoint.N, endpoint.NUnit, endpoint.Partial)
			}
			if !reflect.DeepEqual(cli.TagScope, endpoint.TagScope) {
				t.Fatalf("tag_scope = %v vs %v", cli.TagScope, endpoint.TagScope)
			}
			if !reflect.DeepEqual(cli.Stale, endpoint.Stale) {
				t.Fatalf("stale = %+v vs %+v", cli.Stale, endpoint.Stale)
			}
			if cli.AgentLink != endpoint.AgentLink {
				t.Fatalf("agent_link = %+v vs %+v", cli.AgentLink, endpoint.AgentLink)
			}
			if cli.AgentLink.CLI == "" || cli.AgentLink.Endpoint == "" {
				t.Fatalf("agent_link = %+v, want both strings", cli.AgentLink)
			}
			// Pin the scan semantics the parity relies on: only the one in-window
			// row on that route counts, neither the pre-since nor the post-as_of
			// rows do.
			if len(cli.Data.Readiness.Gaps) == 0 || cli.Data.Readiness.Gaps[0].Affected != 1 ||
				cli.Data.Readiness.Gaps[0].Denominator != 1 {
				t.Fatalf("readiness gap = %+v, want affected/denominator 1/1", cli.Data.Readiness.Gaps)
			}
		})
	}
}

// TestModelsTextRendersUnknownAndInsufficientN: text mode renders the same
// payload, with `unknown` for every null and `insufficient_n` for a speed cell
// below the median gate; a null dollar never prints as $0.00.
func TestModelsTextRendersUnknownAndInsufficientN(t *testing.T) {
	res, subs := modelsFixtureResult(), []pricing.Subscription{localfixture.Subscription()}
	pinModelsCLI(t, res, subs, "", "")
	var out, diag strings.Builder
	code := runModels([]string{"--format", "text", "--since", "2026-10-01T00:00:00Z",
		"--as-of", "2026-10-13T00:00:00Z", "--grain", "tokstats"}, &out, &diag)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	body := out.String()
	for _, want := range []string{"ledger", "waste", "providers", "readiness", "insufficient_n", "unknown"} {
		if !strings.Contains(body, want) {
			t.Fatalf("text missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "$/Mtok $0.00") {
		t.Fatalf("a null rate rendered as $0.00:\n%s", body)
	}
}
