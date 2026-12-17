package main

// The deletion proof and the CLI parity gates. Every absence assertion is
// scoped to a named deleted site: the legacy Sessions panel's repo table and
// repo drilldown were deleted outright by R5 (the additive session list
// replaced them), so those sites are asserted absent rather than sliced.

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/derive"
	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

func readRepoFile(t *testing.T, parts ...string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatalf("read %v: %v", parts, err)
	}
	return string(raw)
}

// mustNotContain fails if region contains any banned substring.
func mustNotContain(t *testing.T, region, site string, banned ...string) {
	t.Helper()
	for _, b := range banned {
		if strings.Contains(region, b) {
			t.Errorf("%s still contains %q", site, b)
		}
	}
}

// TestNoRivalProjectCost: the legacy RepoDetailResponse type is gone from web.go.
func TestNoRivalProjectCost(t *testing.T) {
	webGo := readRepoFile(t, "web.go")
	mustNotContain(t, webGo, "web.go", "type RepoDetailResponse struct")
}

// windowedResult applies the scan bounds the way local.Scan does (inclusive
// since and as-of). Without this the stub would return the whole fixture for
// any window, and a CLI that scanned too little would still match the
// unbounded endpoint snapshot.
func windowedResult(res local.Result, since, asOf time.Time) local.Result {
	out := res
	out.Observations = nil
	for _, o := range res.Observations {
		if !since.IsZero() && o.Time.Before(since) {
			continue
		}
		if !asOf.IsZero() && o.Time.After(asOf) {
			continue
		}
		out.Observations = append(out.Observations, o)
	}
	out.SDKObservations = nil
	for _, o := range res.SDKObservations {
		if !since.IsZero() && o.Time.Before(since) {
			continue
		}
		if !asOf.IsZero() && o.Time.After(asOf) {
			continue
		}
		out.SDKObservations = append(out.SDKObservations, o)
	}
	return out
}

func pinProjectsFixture(t *testing.T, res local.Result, subs []pricing.Subscription) {
	t.Helper()
	oldScan := projectsScan
	projectsScan = func(o local.Options) local.Result { return windowedResult(res, o.Since, o.AsOf) }
	oldSubs := costSubscriptions
	costSubscriptions = func() []pricing.Subscription { return subs }
	t.Cleanup(func() {
		projectsScan = oldScan
		costSubscriptions = oldSubs
	})
}

func runProjectsJSON(t *testing.T, args ...string) map[string]json.RawMessage {
	t.Helper()
	var out, diag bytes.Buffer
	if code := runProjects(args, &out, &diag); code != 0 {
		t.Fatalf("runProjects exit %d: %s", code, diag.String())
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal CLI output: %v\n%s", err, out.String())
	}
	return env
}

func projectRanking(t *testing.T, env map[string]json.RawMessage) derive.ProjectRanking {
	t.Helper()
	var r derive.ProjectRanking
	if err := json.Unmarshal(env["data"], &r); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	return r
}

// TestProjectsTotalsMatchReport: acceptance 1's equality leg. The endpoint
// and the CLI both price the same fixture rows to the same raw value, and no
// row is unknown in this window.
func TestProjectsTotalsMatchReport(t *testing.T) {
	res, subs := projectFixture()
	pinProjectsFixture(t, res, subs)
	mux := projectMux(t, res, "", subs)

	_, env := getProjects(t, mux, "/api/v1/projects/summary?since=2026-10-10T00:00:00Z&as_of=2026-10-12T02:30:00Z&card_version=streamlake-floor@2026-10-21")
	if env.Data.TotalBlendedCost == nil {
		t.Fatal("endpoint total is null in the equality window")
	}
	if *env.Data.TotalBlendedCost != 0.6946993240055478 {
		t.Fatalf("endpoint total = %v, want 0.6946993240055478", *env.Data.TotalBlendedCost)
	}
	if env.Data.UnknownRows != 0 {
		t.Fatalf("unknown_rows = %d, want 0", env.Data.UnknownRows)
	}

	cli := projectRanking(t, runProjectsJSON(t, "--format", "json", "--since", "2026-10-10T00:00:00Z", "--as-of", "2026-10-12T02:30:00Z", "--card-version", "streamlake-floor@2026-10-21"))
	if cli.TotalBlendedCost == nil || *cli.TotalBlendedCost != *env.Data.TotalBlendedCost {
		t.Fatalf("CLI total = %v, endpoint = %v", cli.TotalBlendedCost, env.Data.TotalBlendedCost)
	}
}

// TestProjectsNullTotalNamesReason: acceptance 1's unknown-present leg. No
// dollar literal is typed here; every expectation comes from the payload.
func TestProjectsNullTotalNamesReason(t *testing.T) {
	res, subs := projectFixture()
	mux := projectMux(t, res, "", subs)
	_, env := getProjects(t, mux, "/api/v1/projects/summary?since=2026-10-10T00:00:00Z&as_of=2026-10-13T00:00:00Z&card_version=streamlake-floor@2026-10-21")
	data := env.Data
	if data.TotalBlendedCost != nil {
		t.Fatalf("total = %v, want null", *data.TotalBlendedCost)
	}
	var nullRepos []string
	known := 0.0
	for _, row := range data.Rows {
		if row.BlendedCost == nil {
			nullRepos = append(nullRepos, row.Repo)
			if row.Explain == nil || row.Explain.NullReasons["blended"] != pricing.ReasonRegimeUnknown {
				t.Fatalf("null row %q does not name regime_unknown", row.Repo)
			}
			continue
		}
		known += *row.BlendedCost
	}
	if len(nullRepos) != 1 || nullRepos[0] != "beta" {
		t.Fatalf("null repos = %v, want [beta]", nullRepos)
	}
	if data.UnknownRows != len(nullRepos) {
		t.Fatalf("unknown_rows = %d, null repos = %d", data.UnknownRows, len(nullRepos))
	}
	if math.Abs(known-data.KnownCost) > 1e-12 {
		t.Fatalf("known_cost = %v, Σ non-null = %v", data.KnownCost, known)
	}
	if env.Partial {
		t.Fatal("partial = true; an unpriceable row is not exit-2 evidence")
	}
}

// TestProjectsEndpointMatchesCLI: the same window through the handler and the
// verb produces byte-identical data after normalization.
func TestProjectsEndpointMatchesCLI(t *testing.T) {
	res, subs := projectFixture()
	pinProjectsFixture(t, res, subs)
	mux := projectMux(t, res, "", subs)
	_, env := getProjects(t, mux, "/api/v1/projects/summary?since=2026-10-10T00:00:00Z&as_of=2026-10-13T00:00:00Z&card_version=streamlake-floor@2026-10-21")
	cli := projectRanking(t, runProjectsJSON(t, "--format", "json", "--since", "2026-10-10T00:00:00Z", "--as-of", "2026-10-13T00:00:00Z", "--card-version", "streamlake-floor@2026-10-21"))
	want, err := json.Marshal(env.Data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(cli)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("data differs\nendpoint: %s\nCLI:      %s", want, got)
	}
}

// TestProjectsDeltaMatchesCLI: for a window with a priced previous row, the
// endpoint and the verb report the same Δ value (and the same null reason
// where there is none). The endpoint derives from its unbounded snapshot;
// the CLI must scan back one equal window so attachDelta sees those rows.
func TestProjectsDeltaMatchesCLI(t *testing.T) {
	res, subs := projectFixture()
	pinProjectsFixture(t, res, subs)
	mux := projectMux(t, res, "", subs)
	const path = "/api/v1/projects/summary?since=2026-10-11T02:00:00Z&as_of=2026-10-12T02:00:00Z&card_version=streamlake-floor@2026-10-21"
	_, env := getProjects(t, mux, path)
	cli := projectRanking(t, runProjectsJSON(t, "--format", "json", "--since", "2026-10-11T02:00:00Z", "--as-of", "2026-10-12T02:00:00Z", "--card-version", "streamlake-floor@2026-10-21"))

	endpoint := map[string]derive.ProjectRow{}
	for _, row := range env.Data.Rows {
		endpoint[row.Repo] = row
	}
	if len(endpoint) != len(cli.Rows) {
		t.Fatalf("endpoint rows = %d, CLI rows = %d", len(endpoint), len(cli.Rows))
	}
	deltaRows := 0
	for _, row := range cli.Rows {
		e, ok := endpoint[row.Repo]
		if !ok {
			t.Fatalf("CLI row %q missing from endpoint", row.Repo)
		}
		if (row.DeltaPct == nil) != (e.DeltaPct == nil) {
			t.Fatalf("%s: CLI delta = %v, endpoint delta = %v", row.Repo, row.DeltaPct, e.DeltaPct)
		}
		if row.DeltaNullReason != e.DeltaNullReason {
			t.Fatalf("%s: CLI reason = %q, endpoint reason = %q", row.Repo, row.DeltaNullReason, e.DeltaNullReason)
		}
		if row.DeltaPct != nil {
			deltaRows++
			if math.Abs(*row.DeltaPct-*e.DeltaPct) > 1e-12 {
				t.Fatalf("%s: CLI delta = %v, endpoint delta = %v", row.Repo, *row.DeltaPct, *e.DeltaPct)
			}
		}
	}
	if deltaRows == 0 {
		t.Fatal("window produced no priced delta; the gate would not exercise attachDelta")
	}
}

// TestProjectsCLITextUnknown: text mode prints `unknown` for every null.
func TestProjectsCLITextUnknown(t *testing.T) {
	res, subs := projectFixture()
	pinProjectsFixture(t, res, subs)
	var out, diag bytes.Buffer
	if code := runProjects([]string{"--format", "text", "--since", "2026-10-10T00:00:00Z", "--as-of", "2026-10-13T00:00:00Z", "--card-version", "streamlake-floor@2026-10-21"}, &out, &diag); code != 0 {
		t.Fatalf("exit %d: %s", code, diag.String())
	}
	text := out.String()
	if !strings.Contains(text, "unknown") {
		t.Fatalf("text output has no unknown marker:\n%s", text)
	}
	for _, field := range strings.Fields(text) {
		if field == "$0.00" {
			t.Fatalf("text output rendered $0.00 for an unknown cost:\n%s", text)
		}
	}
}
