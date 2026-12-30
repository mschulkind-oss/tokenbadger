package derive

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// The coordination fixtures are the test's own rows: workflow_agents lanes,
// paired sdk_observations and additive transcript observations, priced with
// the default card and no subscriptions unless a case names them.

const coordFloorModel = "deepseek/deepseek-v4.1-flash:floor"

// sessionHash is the fixture's session identity: the payload's own key, so a
// lane and an SDK observation join on it exactly as the tree does.
func sessionHash(name string) string { return SessionKey("sess-" + name) }

func laneTokens(in, out, cached int64) local.Tokens {
	return local.Tokens{
		Input: wfToken(in), Output: wfToken(out), CacheRead: wfToken(cached),
		CacheWrite: wfToken(0), Reasoning: wfToken(0), Total: wfToken(in + out + cached),
	}
}

func wfToken(n int64) local.Token { return local.Token{Value: i64(n), Fidelity: "observed"} }

// wfLane is one included workflow agent under a run.
func wfLane(run, repo, model, session, start, end string, tokens local.Tokens, recorded *float64) local.WorkflowAgent {
	return local.WorkflowAgent{
		RunKey: run, AgentKey: run + "/" + start, Index: 0, Repo: repo, Model: model,
		Provider: "unknown", Grain: "workflow_agent", Status: "completed",
		StartedAt: briefAt(start), EndedAt: briefAt(end),
		SessionKey: sessionHash(session), Disposition: "included",
		Tokens: tokens, RecordedUSD: recorded,
	}
}

// pairedSDK is one paired, non-conflicted SDK observation.
func pairedSDK(key, repo, session, ts string, total int64) local.SDKObservation {
	return local.SDKObservation{
		Key: key, InvocationKey: key + "-inv", SessionKey: sessionHash(session), Repo: repo,
		Pairing: "paired", Disposition: "nonadditive_evidence",
		Grain: "sdk_stream_invocation", Outcome: "success", RetryRelation: "unknown",
		Time: briefAt(ts), Tokens: local.Tokens{Total: wfToken(total)},
	}
}

// transcriptRow is one additive observation with no ancestry at all.
func transcriptRow(repo, session, ts string, total int64) local.Observation {
	return local.Observation{
		IdentityKey: "id-" + session + ts, Disposition: "included", Agent: "pi",
		Repo: repo, Session: "sess-" + session, Model: "m1", Provider: "openrouter",
		Time: briefAt(ts),
		Tokens: local.Tokens{
			Input: wfToken(total), Output: wfToken(0), CacheRead: wfToken(0),
			CacheWrite: wfToken(0), Reasoning: wfToken(0), Total: wfToken(total),
		},
	}
}

func coordWindow() Filter {
	return Filter{Since: briefAt("2026-10-10T00:00:00Z"), AsOf: briefAt("2026-10-10T12:00:00Z")}
}

func usd(v float64) *float64 { return &v }

func coordNear(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// TestCoordinationRunsFanOut pins run grouping by run identity, the fan-out
// quantiles over runs (not lanes), the lane count, and the window rule: a run
// whose interval misses the window is not in the population.
func TestCoordinationRunsFanOut(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-a", "alpha", coordFloorModel, "a2", "2026-10-10T01:05:00Z", "2026-10-10T01:35:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-b", "alpha", coordFloorModel, "b1", "2026-10-10T02:00:00Z", "2026-10-10T02:10:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-b", "alpha", coordFloorModel, "b2", "2026-10-10T02:10:00Z", "2026-10-10T02:20:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-b", "alpha", coordFloorModel, "b3", "2026-10-10T02:20:00Z", "2026-10-10T02:30:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-b", "alpha", coordFloorModel, "b4", "2026-10-10T02:30:00Z", "2026-10-10T02:40:00Z", laneTokens(10, 5, 0), nil),
		// The window's other side: a run the filter must exclude.
		wfLane("run-late", "alpha", coordFloorModel, "late", "2026-10-11T01:00:00Z", "2026-10-11T01:10:00Z", laneTokens(10, 5, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)

	if p.Rollups.Runs != 2 || len(p.Runs) != 2 {
		t.Fatalf("runs = %d (rows %d), want the 2 in-window runs", p.Rollups.Runs, len(p.Runs))
	}
	if p.Rollups.AgentsN != 6 {
		t.Fatalf("agents_n = %d, want the 6 included lanes", p.Rollups.AgentsN)
	}
	// The test's own division over the run population's agent counts [2 4].
	wantMedian := (2.0 + 4.0) / 2
	if p.Rollups.AgentsMedian == nil || !coordNear(*p.Rollups.AgentsMedian, wantMedian) {
		t.Fatalf("agents_median = %v, want %v", p.Rollups.AgentsMedian, wantMedian)
	}
	// Nearest rank over two values: ceil(0.9*2) = 2 -> the larger.
	if p.Rollups.AgentsP90 == nil || !coordNear(*p.Rollups.AgentsP90, 4) {
		t.Fatalf("agents_p90 = %v, want 4", p.Rollups.AgentsP90)
	}
	// Median over the six lanes would be 1.5; the fixture's runs are what it
	// divides.
	if coordNear(*p.Rollups.AgentsMedian, 1.5) {
		t.Fatal("agents_median divides lanes, not runs")
	}
	if p.Rollups.AgentsP90 != nil && *p.Rollups.AgentsP90 < *p.Rollups.AgentsMedian {
		t.Fatal("p90 below the median")
	}
	for _, r := range p.Runs {
		if len(r.Lanes) != r.Agents {
			t.Fatalf("run %s: lanes %d != agents %d", r.RunKey, len(r.Lanes), r.Agents)
		}
	}
}

// TestCoordinationRoleSplit pins PA-R5-2: the root frame is the coordinator,
// a child frame is a worker, and a transcript row with no ancestry is counted
// in role_unknown_tokens and enters neither segment. Both rows carry a child
// attempt key, as the producer writes one on every observation: that key is
// not a role, so the coordinator must stay a coordinator.
func TestCoordinationRoleSplit(t *testing.T) {
	c := card(t)
	root := pairedSDK("obs-root", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	root.RootRunKey, root.FrameRunKey, root.ChildAttemptKey = "root-hash", "root-hash", "attempt-root"
	child := pairedSDK("obs-child", "alpha", "a2", "2026-10-10T01:10:00Z", 50)
	child.RootRunKey, child.FrameRunKey, child.ChildAttemptKey = "root-hash", "child-hash", "attempt-child"
	res := local.Result{
		SDKObservations: []local.SDKObservation{root, child},
		Observations:    []local.Observation{transcriptRow("alpha", "a3", "2026-10-10T01:20:00Z", 30)},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	r := p.Rollups

	// The test's own division over the two keyed rows only: 100 and 50.
	wantCoord := 100.0 / 150 * 100
	wantWork := 50.0 / 150 * 100
	if r.SplitTokens == nil || *r.SplitTokens != 150 {
		t.Fatalf("split_tokens = %v, want 150 (the two keyed segments)", r.SplitTokens)
	}
	if r.CoordinatorPct == nil || !coordNear(*r.CoordinatorPct, wantCoord) {
		t.Fatalf("coordinator_pct = %v, want %v", r.CoordinatorPct, wantCoord)
	}
	if r.WorkerPct == nil || !coordNear(*r.WorkerPct, wantWork) {
		t.Fatalf("worker_pct = %v, want %v", r.WorkerPct, wantWork)
	}
	if !coordNear(*r.CoordinatorPct+*r.WorkerPct, 100) {
		t.Fatalf("segments sum to %v, want 100", *r.CoordinatorPct+*r.WorkerPct)
	}
	// The transcript row's own total sits beside the split, in neither
	// segment: 150, never 180.
	if r.RoleUnknownTokens == nil || *r.RoleUnknownTokens != 30 {
		t.Fatalf("role_unknown_tokens = %v, want the transcript row's 30", r.RoleUnknownTokens)
	}
	if *r.SplitTokens == 180 {
		t.Fatal("the transcript row entered a role segment")
	}
	if r.RoleSource != RoleSource || r.DenominatorSplit != DenominatorSplit {
		t.Fatalf("role_source = %q, denominator = %q", r.RoleSource, r.DenominatorSplit)
	}
	// The run's only lane carries frame evidence, so no run is role-unknown.
	if r.RoleUnknownRuns != 0 {
		t.Fatalf("role_unknown_runs = %d, want 0", r.RoleUnknownRuns)
	}
}

// TestCoordinationRoleSplitResolvesOnRealShape pins the split on the shape the
// producer actually writes: one coordinator frame, two worker frames below it,
// and every row carrying a child attempt key. A row whose ancestry is
// incomplete is counted as role-unknown tokens, never defaulted to a worker.
func TestCoordinationRoleSplitResolvesOnRealShape(t *testing.T) {
	c := card(t)
	coordinator := pairedSDK("obs-c", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	coordinator.RootRunKey, coordinator.FrameRunKey, coordinator.ChildAttemptKey = "root", "root", "attempt-c"
	worker := pairedSDK("obs-w1", "alpha", "a2", "2026-10-10T01:05:00Z", 60)
	worker.RootRunKey, worker.FrameRunKey, worker.ChildAttemptKey = "root", "child-1", "attempt-w1"
	secondWorker := pairedSDK("obs-w2", "alpha", "a3", "2026-10-10T01:06:00Z", 40)
	secondWorker.RootRunKey, secondWorker.FrameRunKey, secondWorker.ChildAttemptKey = "root", "child-2", "attempt-w2"
	// A frame with no root, and a row with no frame at all: neither ancestry
	// resolves a role.
	orphan := pairedSDK("obs-o", "alpha", "a4", "2026-10-10T01:07:00Z", 7)
	orphan.FrameRunKey, orphan.ChildAttemptKey = "child-3", "attempt-o"
	frameless := pairedSDK("obs-n", "alpha", "a5", "2026-10-10T01:08:00Z", 5)
	frameless.ChildAttemptKey = "attempt-n"
	res := local.Result{
		SDKObservations: []local.SDKObservation{coordinator, worker, secondWorker, orphan, frameless},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	r := Coordination(res, coordWindow(), &c, nil).Rollups

	// The split is the coordinator's 100 against the workers' 100.
	if r.SplitTokens == nil || *r.SplitTokens != 200 {
		t.Fatalf("split_tokens = %v, want 200 (one coordinator frame, two worker frames)", r.SplitTokens)
	}
	if r.CoordinatorPct == nil || !coordNear(*r.CoordinatorPct, 50) {
		t.Fatalf("coordinator_pct = %v, want 50: every root-frame row is labelled worker", r.CoordinatorPct)
	}
	if r.WorkerPct == nil || !coordNear(*r.WorkerPct, 50) {
		t.Fatalf("worker_pct = %v, want 50", r.WorkerPct)
	}
	// The two unresolvable rows sit beside the split, in neither segment.
	if r.RoleUnknownTokens == nil || *r.RoleUnknownTokens != 12 {
		t.Fatalf("role_unknown_tokens = %v, want 12 (the orphan frame's 7 + the frameless 5)", r.RoleUnknownTokens)
	}
}

// TestCoordinationRoleSplitEmptySegment pins the empty side of the tree: a
// window whose every framed request is on the root frame is a 100% coordinator
// split, not an unknown one, because the sweep measured the worker side at
// zero. A window with no frame ancestry at all stays unknown.
func TestCoordinationRoleSplitEmptySegment(t *testing.T) {
	c := card(t)
	root := pairedSDK("obs-root", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	root.RootRunKey, root.FrameRunKey, root.ChildAttemptKey = "root", "root", "attempt-root"
	lanes := []local.WorkflowAgent{
		wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
	}
	r := Coordination(local.Result{SDKObservations: []local.SDKObservation{root}, WorkflowAgents: lanes}, coordWindow(), &c, nil).Rollups
	if r.SplitTokens == nil || *r.SplitTokens != 100 {
		t.Fatalf("split_tokens = %v, want 100", r.SplitTokens)
	}
	if r.CoordinatorPct == nil || !coordNear(*r.CoordinatorPct, 100) || r.WorkerPct == nil || !coordNear(*r.WorkerPct, 0) {
		t.Fatalf("split = %v/%v, want 100/0: the worker side was measured, not missing", r.CoordinatorPct, r.WorkerPct)
	}

	// No frame key anywhere: neither segment is known.
	bare := pairedSDK("obs-bare", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	r = Coordination(local.Result{SDKObservations: []local.SDKObservation{bare}, WorkflowAgents: lanes}, coordWindow(), &c, nil).Rollups
	if r.CoordinatorPct != nil || r.WorkerPct != nil || r.SplitTokens != nil {
		t.Fatalf("split = %v/%v of %v, want unknown on all three", r.CoordinatorPct, r.WorkerPct, r.SplitTokens)
	}
}

// TestCoordinationExclusionsShareTheWindow pins the exclusion counts to the
// numerator's population: a conflict outside the window is not printed beside
// a windowed retry rate. Replays carry no instant, so theirs stays the corpus
// count the cell labels all-time.
func TestCoordinationExclusionsShareTheWindow(t *testing.T) {
	c := card(t)
	inWindow := pairedSDK("obs-x", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	inWindow.Pairing, inWindow.Disposition = "conflict", "excluded_conflict"
	outOfWindow := pairedSDK("obs-y", "alpha", "a2", "2026-10-11T01:00:00Z", 10)
	outOfWindow.Pairing, outOfWindow.Disposition = "conflict", "excluded_conflict"
	res := local.Result{
		SDKObservations: []local.SDKObservation{inWindow, outOfWindow},
		Evidence:        local.EvidenceCoverage{Conflicts: 2, Replays: 4},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	r := Coordination(res, coordWindow(), &c, nil).Rollups
	if r.ExcludedConflicts != 1 {
		t.Fatalf("excluded_conflicts = %d, want the 1 in-window conflict, not the corpus 2", r.ExcludedConflicts)
	}
	if r.ExcludedReplays != 4 {
		t.Fatalf("excluded_replays = %d, want the corpus 4 (replays carry no window)", r.ExcludedReplays)
	}
}

// TestCoordinationRetriesPerProject pins the two divisions: each project's
// rate is its own retries over its own paired rows, and the window rate is
// the pooled division over both (unequal denominators, so it is not the mean
// of the two project rates).
func TestCoordinationRetriesPerProject(t *testing.T) {
	c := card(t)
	retry := pairedSDK("obs-a1", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	retry.RetryRelation, retry.RetryKey = "observed", "obs-a0"
	res := local.Result{
		SDKObservations: []local.SDKObservation{
			retry,
			pairedSDK("obs-a2", "alpha", "a2", "2026-10-10T01:10:00Z", 10),
			pairedSDK("obs-b1", "beta", "b1", "2026-10-10T02:00:00Z", 10),
			pairedSDK("obs-b2", "beta", "b2", "2026-10-10T02:10:00Z", 10),
			pairedSDK("obs-b3", "beta", "b3", "2026-10-10T02:20:00Z", 10),
			pairedSDK("obs-b4", "beta", "b4", "2026-10-10T02:30:00Z", 10),
		},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
			wfLane("run-b", "beta", coordFloorModel, "b1", "2026-10-10T02:00:00Z", "2026-10-10T02:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	shares := map[string]*float64{}
	for _, row := range p.Projects {
		shares[row.Project] = row.RetryRatePct
	}
	wantAlpha, wantBeta := 1.0/2*100, 0.0/4*100
	if shares["alpha"] == nil || !coordNear(*shares["alpha"], wantAlpha) {
		t.Fatalf("alpha retry rate = %v, want %v", shares["alpha"], wantAlpha)
	}
	if shares["beta"] == nil || !coordNear(*shares["beta"], wantBeta) {
		t.Fatalf("beta retry rate = %v, want %v", shares["beta"], wantBeta)
	}
	wantWindow := 1.0 / 6 * 100
	if p.Rollups.RetryRatePct == nil || !coordNear(*p.Rollups.RetryRatePct, wantWindow) {
		t.Fatalf("window retry rate = %v, want the pooled %v", p.Rollups.RetryRatePct, wantWindow)
	}
	mean := (wantAlpha + wantBeta) / 2
	if coordNear(*p.Rollups.RetryRatePct, mean) {
		t.Fatal("the window rate is the mean of project rates")
	}
	if p.Rollups.Retries != 1 || p.Rollups.EligibleCalls != 6 {
		t.Fatalf("retries/eligible = %d/%d, want 1/6", p.Rollups.Retries, p.Rollups.EligibleCalls)
	}
	if p.Rollups.DenominatorRetry != DenominatorRetry {
		t.Fatalf("denominator_retry = %q", p.Rollups.DenominatorRetry)
	}
}

// TestCoordinationRetriesDistinct pins the retry unit: two rows of one
// invocation are one call and at most one retry, a replay is not a call, and
// a conflicted identity is excluded and counted instead of divided.
func TestCoordinationRetriesDistinct(t *testing.T) {
	c := card(t)
	first := pairedSDK("obs-1", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	first.RetryRelation, first.RetryKey = "observed", "obs-0"
	// The start and close views of one invocation: two observation IDs, one
	// invocation identity, so the invocation is one call and one retry.
	second := first
	second.Key = "obs-1-close"
	conflict := pairedSDK("obs-x", "alpha", "a9", "2026-10-10T01:30:00Z", 10)
	conflict.Pairing, conflict.Disposition = "conflict", "excluded_conflict"
	// An observed relation with no named target: the ordinal alone is not a
	// retry (the producer writes ordinal 1 on every row), so this invocation's
	// retry status is unknown and it is counted beside the retries.
	ordinal := int64(2)
	childAttempt := pairedSDK("obs-2", "alpha", "a2", "2026-10-10T02:00:00Z", 10)
	childAttempt.RetryRelation, childAttempt.ChildAttemptOrdinal = "observed", &ordinal

	res := local.Result{
		SDKObservations: []local.SDKObservation{first, second, conflict, childAttempt},
		Evidence:        local.EvidenceCoverage{Conflicts: 1, Replays: 3},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T02:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	// obs-1/obs-2 are the two distinct invocations; the conflict is excluded
	// and the replay never enters.
	if p.Rollups.EligibleCalls != 2 {
		t.Fatalf("eligible_calls = %d, want 2 distinct invocations", p.Rollups.EligibleCalls)
	}
	if p.Rollups.EligibleCalls == 3 {
		t.Fatal("two rows of one invocation counted as two calls")
	}
	if p.Rollups.Retries != 1 {
		t.Fatalf("retries = %d, want 1 (one per invocation, never two for one)", p.Rollups.Retries)
	}
	if p.Rollups.RetryUnknown != 1 {
		t.Fatalf("retry_unknown = %d, want the 1 invocation whose target was not recorded", p.Rollups.RetryUnknown)
	}
	if p.Rollups.ExcludedConflicts != 1 || p.Rollups.ExcludedReplays != 3 {
		t.Fatalf("excluded = %d conflicts, %d replays", p.Rollups.ExcludedConflicts, p.Rollups.ExcludedReplays)
	}
}

// TestCoordinationRetryRateUnknownWithoutTarget pins the retry cell's honesty:
// an observed relation with no named target is not a retry, and a population
// with no counted retry but unknown relations reports an unknown rate instead
// of a 0% that claims there were none.
func TestCoordinationRetryRateUnknownWithoutTarget(t *testing.T) {
	c := card(t)
	first := pairedSDK("obs-1", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	first.RetryRelation = "observed"
	second := pairedSDK("obs-2", "alpha", "a2", "2026-10-10T01:10:00Z", 10)
	second.RetryRelation = "observed"
	res := local.Result{
		SDKObservations: []local.SDKObservation{first, second},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:30:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	if p.Rollups.Retries != 0 {
		t.Fatalf("retries = %d, want 0: no row named a retry target", p.Rollups.Retries)
	}
	if p.Rollups.RetryUnknown != 2 || p.Rollups.EligibleCalls != 2 {
		t.Fatalf("retry_unknown/eligible = %d/%d, want 2/2", p.Rollups.RetryUnknown, p.Rollups.EligibleCalls)
	}
	if p.Rollups.RetryRatePct != nil {
		t.Fatalf("retry_rate_pct = %v, want null: an unknown relation is not a 0%% rate", *p.Rollups.RetryRatePct)
	}
	if len(p.Projects) != 1 || p.Projects[0].RetryRatePct != nil {
		t.Fatalf("project retry rate = %v, want null under the same rule", p.Projects)
	}
}

// TestCoordinationOutcomeMix pins the mix: paired rows only, one count per
// observation ID, "aborted" printed as abandoned, unknown kept separate, and
// the unpaired views counted beside the mix instead of inside it.
func TestCoordinationOutcomeMix(t *testing.T) {
	c := card(t)
	ok := pairedSDK("obs-ok", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	failed := pairedSDK("obs-err", "alpha", "a2", "2026-10-10T01:10:00Z", 10)
	failed.Outcome = "error"
	aborted := pairedSDK("obs-ab", "alpha", "a3", "2026-10-10T01:20:00Z", 10)
	aborted.Outcome = "aborted"
	unknown := pairedSDK("obs-unk", "alpha", "a4", "2026-10-10T01:30:00Z", 10)
	unknown.Outcome = "unknown"
	// The same observation ID appended twice is one outcome.
	dup := ok
	dup.Time = briefAt("2026-10-10T01:00:01Z")
	open := pairedSDK("obs-open", "alpha", "a5", "2026-10-10T01:40:00Z", 10)
	open.Pairing = "open"
	closeOnly := pairedSDK("obs-close", "alpha", "a6", "2026-10-10T01:50:00Z", 10)
	closeOnly.Pairing = "close_only"

	res := local.Result{SDKObservations: []local.SDKObservation{ok, failed, aborted, unknown, dup, open, closeOnly}}
	p := Coordination(res, coordWindow(), &c, nil).Rollups

	if p.OutcomeOK != 1 || p.OutcomeError != 1 || p.OutcomeAbandoned != 1 || p.OutcomeUnknown != 1 {
		t.Fatalf("mix = ok %d error %d abandoned %d unknown %d, want 1 each",
			p.OutcomeOK, p.OutcomeError, p.OutcomeAbandoned, p.OutcomeUnknown)
	}
	if p.OutcomeDenominator != 4 {
		t.Fatalf("outcome_denominator = %d, want the 4 paired observations", p.OutcomeDenominator)
	}
	if p.OutcomeOpen != 1 || p.OutcomeCloseOnly != 1 {
		t.Fatalf("unpaired = open %d close_only %d, want 1 each", p.OutcomeOpen, p.OutcomeCloseOnly)
	}
	if p.OutcomeBasis != OutcomeBasis {
		t.Fatalf("outcome_basis = %q", p.OutcomeBasis)
	}
	if p.OutcomeDenominator == p.OutcomeOpen+p.OutcomeCloseOnly+p.OutcomeDenominator {
		t.Fatal("an unpaired view entered the mix")
	}
}

// TestCoordinationOutcomePct pins that each percentage is the payload's own
// division of its own count by the paired denominator, that they sum to 100,
// and that an unpaired row moves no percentage (non-goal 7: the renderer
// divides nothing).
func TestCoordinationOutcomePct(t *testing.T) {
	c := card(t)
	ok := pairedSDK("obs-ok", "alpha", "a1", "2026-10-10T01:00:00Z", 10)
	failed := pairedSDK("obs-err", "alpha", "a2", "2026-10-10T01:10:00Z", 10)
	failed.Outcome = "error"
	aborted := pairedSDK("obs-ab", "alpha", "a3", "2026-10-10T01:20:00Z", 10)
	aborted.Outcome = "aborted"
	unknown := pairedSDK("obs-unk", "alpha", "a4", "2026-10-10T01:30:00Z", 10)
	unknown.Outcome = "unknown"
	unpaired := pairedSDK("obs-open", "alpha", "a5", "2026-10-10T01:40:00Z", 10)
	unpaired.Pairing = "open"

	base := Coordination(local.Result{SDKObservations: []local.SDKObservation{ok, failed, aborted, unknown}}, coordWindow(), &c, nil).Rollups
	withUnpaired := Coordination(local.Result{SDKObservations: []local.SDKObservation{ok, failed, aborted, unknown, unpaired}}, coordWindow(), &c, nil).Rollups

	want := 1.0 / 4 * 100
	for name, got := range map[string]*float64{
		"ok": base.OutcomeOKPct, "error": base.OutcomeErrorPct,
		"abandoned": base.OutcomeAbandonedPct, "unknown": base.OutcomeUnknownPct,
	} {
		if got == nil || !coordNear(*got, want) {
			t.Fatalf("%s pct = %v, want %v", name, got, want)
		}
	}
	sum := *base.OutcomeOKPct + *base.OutcomeErrorPct + *base.OutcomeAbandonedPct + *base.OutcomeUnknownPct
	if !coordNear(sum, 100) {
		t.Fatalf("percentages sum to %v, want 100", sum)
	}
	if withUnpaired.OutcomeOKPct == nil || !coordNear(*withUnpaired.OutcomeOKPct, *base.OutcomeOKPct) {
		t.Fatal("an unpaired row moved a percentage")
	}
	if withUnpaired.OutcomeDenominator != base.OutcomeDenominator {
		t.Fatalf("an unpaired row changed the denominator: %d != %d", withUnpaired.OutcomeDenominator, base.OutcomeDenominator)
	}
	// No paired evidence: the rate is unknown, never 0%.
	empty := Coordination(local.Result{}, coordWindow(), &c, nil).Rollups
	if empty.OutcomeOKPct != nil || empty.RetryRatePct != nil || empty.CoordinatorPct != nil {
		t.Fatalf("an empty window invented rates: %+v", empty)
	}
}

// TestCoordinationProjectShare pins the share rule: each row divides its own
// dollars by the known total, an unpriceable project carries a nil share with
// a reason and sorts last, and the priced shares are the whole known table.
func TestCoordinationProjectShare(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), usd(0.002)),
		wfLane("run-b", "beta", coordFloorModel, "b1", "2026-10-10T02:00:00Z", "2026-10-10T02:10:00Z", laneTokens(10, 5, 0), usd(0.001)),
		// A model the regime table cannot classify and no recorded bill: the
		// project's dollars are unknown, never $0.
		wfLane("run-c", "gamma", "mystery-model", "c1", "2026-10-10T03:00:00Z", "2026-10-10T03:10:00Z", laneTokens(10, 5, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)
	if len(p.Projects) != 3 {
		t.Fatalf("projects = %d, want 3", len(p.Projects))
	}
	known := 0.002 + 0.001
	byProject := map[string]CoordinationShare{}
	for _, row := range p.Projects {
		byProject[row.Project] = row
	}
	for _, name := range []string{"alpha", "beta"} {
		row := byProject[name]
		if row.SharePct == nil {
			t.Fatalf("%s share is nil", name)
		}
		want := *row.BlendedCost / known * 100
		if !coordNear(*row.SharePct, want) {
			t.Fatalf("%s share = %v, want %v", name, *row.SharePct, want)
		}
	}
	last := p.Projects[len(p.Projects)-1]
	if last.Project != "gamma" {
		t.Fatalf("last row = %q, want the unpriceable project", last.Project)
	}
	if last.SharePct != nil || last.BlendedCost != nil || last.NullReason == "" {
		t.Fatalf("unpriceable row = %+v", last)
	}
	sum := *byProject["alpha"].SharePct + *byProject["beta"].SharePct
	if !coordNear(sum, 100) {
		t.Fatalf("priced shares sum to %v, want 100 of the known total", sum)
	}
}

// TestCoordinationPeakRunLanes pins the sweep: the peak is the largest lane
// overlap, its instant is the earliest at that peak, and the source label is
// this derivation's own, never R2's session intervals.
func TestCoordinationPeakRunLanes(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T03:00:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-a", "alpha", coordFloorModel, "a2", "2026-10-10T01:00:00Z", "2026-10-10T03:00:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-b", "alpha", coordFloorModel, "b1", "2026-10-10T02:00:00Z", "2026-10-10T02:30:00Z", laneTokens(10, 5, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)
	if p.Rollups.Peak != 3 {
		t.Fatalf("peak = %d, want the 3 overlapping lanes", p.Rollups.Peak)
	}
	if p.Rollups.PeakAt != "2026-10-10T02:00:00Z" {
		t.Fatalf("peak_at = %q, want the earliest instant at the peak", p.Rollups.PeakAt)
	}
	if p.Rollups.PeakSource != RunLaneIntervalSource {
		t.Fatalf("peak_source = %q", p.Rollups.PeakSource)
	}
	if RunLaneIntervalSource == SessionIntervalSource {
		t.Fatal("R5 and R2 share one interval source label")
	}
	// R2's brief keeps its own label: the two numbers are never compared
	// across versions unlabeled.
	b := Brief(res, coordWindow(), &c, nil, BriefInputs{})
	if b.PeakConcurrency.Source != SessionIntervalSource {
		t.Fatalf("brief interval source = %q, want %q", b.PeakConcurrency.Source, SessionIntervalSource)
	}
}

// TestCoordinationRunCostBlended pins one dollar per run: the run is the
// rollup over its lanes' mixes (a recorded bill plus a card-priced lane), the
// components stay separable, and an unclassifiable lane nulls the run with a
// reason instead of pricing it at zero.
func TestCoordinationRunCostBlended(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(1_000_000, 0, 0), usd(0.002)),
		wfLane("run-a", "alpha", coordFloorModel, "a2", "2026-10-10T01:10:00Z", "2026-10-10T01:20:00Z", laneTokens(1_000_000, 0, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)
	run := p.Runs[0]
	// The test's own card arithmetic for the second lane: 1M input at the
	// card's input rate.
	cardLane := 1_000_000.0 * c.InputPerM / 1e6
	want := 0.002 + cardLane
	if run.Cost.Blended == nil || !coordNear(*run.Cost.Blended, want) {
		t.Fatalf("run blended = %v, want %v", run.Cost.Blended, want)
	}
	if run.Cost.Actual == nil || !coordNear(*run.Cost.Actual, want) {
		t.Fatalf("run actual = %v, want %v", run.Cost.Actual, want)
	}
	if run.Cost.Shadow != nil {
		t.Fatalf("a marketplace run has no shadow: %v", run.Cost.Shadow)
	}
	// The run is the rollup over both lanes, never one lane's rounded dollar.
	if len(run.Lanes) != 2 {
		t.Fatalf("lanes = %d", len(run.Lanes))
	}
	var laneSum float64
	for _, l := range run.Lanes {
		if l.Cost.Blended == nil {
			t.Fatalf("lane cost unknown: %+v", l.Cost)
		}
		laneSum += *l.Cost.Blended
	}
	if !coordNear(laneSum, *run.Cost.Blended) {
		t.Fatalf("lane sum %v != run %v", laneSum, *run.Cost.Blended)
	}

	unknown := Coordination(local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-u", "alpha", "mystery-model", "u1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil),
	}}, coordWindow(), &c, nil)
	if unknown.Runs[0].Cost.Blended != nil || unknown.Runs[0].Cost.NullReason == "" {
		t.Fatalf("unknown-rate run = %+v", unknown.Runs[0].Cost)
	}
}

// TestCoordinationNoSDKSumIntoLaneTokens pins the nonadditivity rule: the
// lane's tokens are the workflow_agents total, the SDK total sits in its own
// cross-check field, and no field is their sum.
func TestCoordinationNoSDKSumIntoLaneTokens(t *testing.T) {
	c := card(t)
	res := local.Result{
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil),
		},
		SDKObservations: []local.SDKObservation{
			pairedSDK("obs-1", "alpha", "a1", "2026-10-10T01:00:00Z", 999),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	lane := p.Runs[0].Lanes[0]
	if lane.Tokens.Total == nil || *lane.Tokens.Total != 15 {
		t.Fatalf("lane tokens = %v, want the workflow total 15", lane.Tokens.Total)
	}
	if lane.SDKTokens == nil || *lane.SDKTokens != 999 {
		t.Fatalf("sdk_crosscheck_tokens = %v, want 999", lane.SDKTokens)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "1014") {
		t.Fatalf("the payload carries a lane+SDK sum:\n%s", raw)
	}
}

// TestCoordinationNoQualityScore pins the invariant: no field in the payload
// family names a success, quality, effectiveness, health or grade verdict,
// and outcome_basis says what ok does mean.
func TestCoordinationNoQualityScore(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeOf(CoordinationPayload{}), reflect.TypeOf(Rollups{}),
		reflect.TypeOf(CoordinationShare{}), reflect.TypeOf(Run{}), reflect.TypeOf(Lane{}),
	} {
		for i := 0; i < typ.NumField(); i++ {
			tag := strings.ToLower(strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
			for _, banned := range []string{"success", "quality", "effectiveness", "health", "grade"} {
				if strings.Contains(tag, banned) {
					t.Fatalf("%s.%s carries a %q field", typ.Name(), typ.Field(i).Name, banned)
				}
			}
		}
	}
	c := card(t)
	p := Coordination(local.Result{}, coordWindow(), &c, nil)
	if p.Rollups.OutcomeBasis != OutcomeBasis || OutcomeBasis != "closed_without_error" {
		t.Fatalf("outcome_basis = %q", p.Rollups.OutcomeBasis)
	}
}

// TestCoordinationUnknownNeverZero pins that an unknown dollar serializes as
// null with a reason, never as 0: a $0 would read as a measured zero.
func TestCoordinationUnknownNeverZero(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-u", "alpha", "mystery-model", "u1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)
	if p.Runs[0].Cost.Blended != nil {
		t.Fatalf("blended = %v, want null", *p.Runs[0].Cost.Blended)
	}
	if p.Runs[0].Cost.NullReason == "" {
		t.Fatal("a null dollar has no reason")
	}
	raw, err := json.Marshal(p.Runs[0].Cost)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"blended_usd":null`) {
		t.Fatalf("null blended serialized as something else: %s", raw)
	}
	if strings.Contains(string(raw), `"blended_usd":0`) {
		t.Fatalf("unknown became zero: %s", raw)
	}
	// The project row is unknown too, and its share never divides.
	for _, row := range p.Projects {
		if row.BlendedCost != nil || row.SharePct != nil || row.NullReason == "" {
			t.Fatalf("project row = %+v", row)
		}
	}
}

// TestCoordinationUnattributedLanesAreCountedNotSummed pins the two
// predicates the live relation re-applies: a non-included lane is counted in
// unattributed_lanes, is not an agent, and its tokens never reach the run.
func TestCoordinationUnattributedLanesAreCountedNotSummed(t *testing.T) {
	c := card(t)
	kept := wfLane("run-a", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil)
	dropped := wfLane("run-a", "alpha", coordFloorModel, "a2", "2026-10-10T01:10:00Z", "2026-10-10T01:20:00Z", laneTokens(1_000, 500, 0), nil)
	dropped.Disposition = "usage_unavailable"
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{kept, dropped}}
	p := Coordination(res, coordWindow(), &c, nil)
	run := p.Runs[0]
	if run.Agents != 1 || run.Unattributed != 1 || !run.Partial {
		t.Fatalf("agents/unattributed/partial = %d/%d/%v", run.Agents, run.Unattributed, run.Partial)
	}
	if run.Agents+run.Unattributed != 2 {
		t.Fatalf("a lane row vanished: %d+%d", run.Agents, run.Unattributed)
	}
	if run.Tokens.Total == nil || *run.Tokens.Total != 15 {
		t.Fatalf("run tokens = %v, want the included lane's 15 only", run.Tokens.Total)
	}
	if len(run.Lanes) != 1 {
		t.Fatalf("lanes = %d, want the included lane only", len(run.Lanes))
	}
	if p.Rollups.AgentsN != 1 {
		t.Fatalf("agents_n = %d", p.Rollups.AgentsN)
	}
}

// TestCoordinationWindowInterval pins the inclusion rule at the edges: a run
// that started before the window but overlaps it is in, and a run wholly
// outside is out.
func TestCoordinationWindowInterval(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-straddle", "alpha", coordFloorModel, "s1", "2026-10-09T23:00:00Z", "2026-10-10T01:00:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-before", "alpha", coordFloorModel, "b1", "2026-10-09T01:00:00Z", "2026-10-09T02:00:00Z", laneTokens(10, 5, 0), nil),
		wfLane("run-after", "alpha", coordFloorModel, "a1", "2026-10-10T13:00:00Z", "2026-10-10T14:00:00Z", laneTokens(10, 5, 0), nil),
	}}
	p := Coordination(res, coordWindow(), &c, nil)
	if len(p.Runs) != 1 || p.Runs[0].RunKey != "run-straddle" {
		t.Fatalf("runs = %+v, want only the straddling run", p.Runs)
	}
	// A project scope selects the same population the instant predicate would.
	scoped := coordWindow()
	scoped.Projects = []string{"beta"}
	if q := Coordination(res, scoped, &c, nil); !q.Empty || len(q.Runs) != 0 {
		t.Fatalf("a project filter leaked rows: %+v", q.Runs)
	}
}

// TestCoordinationRunAndLaneOutcome pins the outcome fold: a run whose lanes
// share one outcome reports it, a run whose lanes disagree reports unknown,
// and a lane with no paired evidence is unknown rather than ok.
func TestCoordinationRunAndLaneOutcome(t *testing.T) {
	c := card(t)
	failed := pairedSDK("obs-a2", "alpha", "a2", "2026-10-10T01:05:00Z", 10)
	failed.Outcome = "error"
	res := local.Result{
		SDKObservations: []local.SDKObservation{pairedSDK("obs-a1", "alpha", "a1", "2026-10-10T01:00:00Z", 10), failed},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-mixed", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil),
			wfLane("run-mixed", "alpha", coordFloorModel, "a2", "2026-10-10T01:10:00Z", "2026-10-10T01:20:00Z", laneTokens(10, 5, 0), nil),
			wfLane("run-bare", "alpha", coordFloorModel, "bare", "2026-10-10T02:00:00Z", "2026-10-10T02:10:00Z", laneTokens(10, 5, 0), nil),
		},
	}
	p := Coordination(res, coordWindow(), &c, nil)
	byKey := map[string]Run{}
	for _, r := range p.Runs {
		byKey[r.RunKey] = r
	}
	if byKey["run-mixed"].Outcome != OutcomeUnknown {
		t.Fatalf("mixed run outcome = %q, want unknown", byKey["run-mixed"].Outcome)
	}
	if byKey["run-bare"].Outcome != OutcomeUnknown {
		t.Fatalf("bare run outcome = %q, want unknown", byKey["run-bare"].Outcome)
	}
	if got := byKey["run-mixed"].Lanes[0].Outcome; got != OutcomeOK {
		t.Fatalf("lane a1 outcome = %q, want ok", got)
	}
	if got := byKey["run-mixed"].Lanes[1].Outcome; got != OutcomeError {
		t.Fatalf("lane a2 outcome = %q, want error", got)
	}
	// A run whose lanes agree reports that outcome.
	agree := Coordination(local.Result{
		SDKObservations: []local.SDKObservation{pairedSDK("obs-a1", "alpha", "a1", "2026-10-10T01:00:00Z", 10)},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-ok", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z", laneTokens(10, 5, 0), nil),
		},
	}, coordWindow(), &c, nil)
	if agree.Runs[0].Outcome != OutcomeOK {
		t.Fatalf("agreeing run outcome = %q, want ok", agree.Runs[0].Outcome)
	}
}

// TestCoordinationSubscriptionLaneNeedsRoute pins the limit the tree holds: a
// lane records no provider, so a subscription-billed lane's shadow cannot
// resolve and the dollar is unknown with a reason, never a guessed route and
// never $0 (PA-R5-A).
func TestCoordinationSubscriptionLaneNeedsRoute(t *testing.T) {
	c := card(t)
	res := local.Result{WorkflowAgents: []local.WorkflowAgent{
		wfLane("run-sub", "alpha", "gpt-5.1-codex", "s1", "2026-10-10T01:00:00Z", "2026-10-10T01:10:00Z",
			laneTokens(2_000_000, 500_000, 0), usd(0.004)),
	}}
	p := Coordination(res, coordWindow(), &c, []pricing.Subscription{localfixtureSubscription()})
	run := p.Runs[0]
	if run.Cost.Blended != nil {
		t.Fatalf("blended = %v, want null without a lane route", *run.Cost.Blended)
	}
	if run.Cost.NullReason == "" {
		t.Fatal("an unresolved subscription has no reason")
	}
	if run.Cost.Actual != nil {
		// A subscription row is not a bill: the journal's client-side estimate
		// is not the actual component.
		t.Fatalf("a subscription lane booked an actual: %v", *run.Cost.Actual)
	}
}

// localfixtureSubscription is the shared capacity entry, in this package's
// own spelling so the test reads no fixture file.
func localfixtureSubscription() pricing.Subscription {
	fee := 200.0
	capacity := int64(721_000_000)
	measured, _ := time.Parse(time.RFC3339, "2026-10-01T00:00:00Z")
	m := measured.UTC()
	return pricing.Subscription{
		Route: "codex", FeeUSD: &fee, Period: "30d",
		CapacityTokens: &capacity, Models: []string{"gpt-5.1-codex"},
		MeasuredAt: &m, Source: "owner",
	}
}

func TestCoordination_GrainSeparationTagBoundsAndAgentFilter(t *testing.T) {
	c := card(t)
	stream1 := pairedSDK("st-1", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	stream1.RootRunKey, stream1.FrameRunKey = "r1", "r1"
	stream1.Grain = SpeedGrainSDKStream

	stream2 := pairedSDK("st-2", "alpha", "a1", "2026-10-10T01:02:00Z", 100)
	stream2.RootRunKey, stream2.FrameRunKey = "r1", "f2"
	stream2.Grain = SpeedGrainSDKStream

	msg1 := pairedSDK("ms-1", "alpha", "a1", "2026-10-10T01:00:00Z", 100)
	msg1.RootRunKey, msg1.FrameRunKey = "r1", "r1"
	msg1.Grain = SpeedGrainSDKMessage

	frameless := pairedSDK("fl-1", "alpha", "a1", "2026-10-10T01:05:00Z", 7)
	frameless.Grain = SpeedGrainSDKStream

	res := local.Result{
		SDKObservations: []local.SDKObservation{stream1, stream2, msg1, frameless},
		Observations:    []local.Observation{transcriptRow("alpha", "a3", "2026-10-10T01:10:00Z", 30)},
		WorkflowAgents: []local.WorkflowAgent{
			wfLane("run-in", "alpha", coordFloorModel, "a1", "2026-10-10T01:00:00Z", "2026-10-10T01:20:00Z", laneTokens(10, 5, 0), nil),
			wfLane("run-out", "alpha", coordFloorModel, "a2", "2026-10-10T03:00:00Z", "2026-10-10T03:20:00Z", laneTokens(10, 5, 0), nil),
		},
	}

	f := coordWindow()
	f.TagSince = briefAt("2026-10-10T00:30:00Z")
	f.TagUntil = briefAt("2026-10-10T02:00:00Z")
	f.Agent = "pi"

	got := Coordination(res, f, &c, nil).Rollups
	if got.Runs != 1 {
		t.Fatalf("Runs = %d, want 1 (run-out excluded by TagUntil)", got.Runs)
	}
	if got.SplitTokens == nil || *got.SplitTokens != 200 {
		t.Fatalf("SplitTokens = %v, want 200 (sdk_assistant_message must not double-count)", got.SplitTokens)
	}
	if got.RoleUnknownTokens == nil || *got.RoleUnknownTokens != 7 {
		t.Fatalf("RoleUnknownTokens = %v, want 7 (SDK unknown only, not 7+30)", got.RoleUnknownTokens)
	}
	if got.OutcomeDenominator != 3 {
		t.Fatalf("OutcomeDenominator = %d, want 3 (one grain only)", got.OutcomeDenominator)
	}
}
