---
title: "Plan: Antigravity Quota Usage Attribution — Additive Shares and Stable JSON Schema"
date: 2026-12-10
status: accepted
stage: DECIDED
planning-actions: none
next: "s1: retain raw cleaned workspace path on local.AntigravitySegment; then s2: implement additive ComputeAntigravityUsage engine in internal/derive; then s3: wire tokenbadger quota usage CLI"
depends-on: [quota-usage-attribution.md]
---

# Plan: Antigravity Quota Usage Attribution — Additive Shares and Stable JSON Schema

**Status:** 2026-12-10. Completed against the tree, written against `62f83bf`.
**Design:** [`quota-usage-attribution.md`](quota-usage-attribution.md).
Precedence: the design wins on behavior, the tree wins on fact (cosmetic drift only), this file is advice and is the first thing to be wrong.

**Stop and report; do not commit** when: a test does not fail the way the task predicted; a named file is dirty with someone else's work; a named symbol is gone; the fix needs a file outside the task's fence; a gate fails outside the task's scope.

## Map

| Path | Change |
| :--- | :--- |
| `internal/local/antigravity.go` | Add `Workspace string` to `AntigravitySegment` (`~42-54`); retain raw cleaned workspace path alongside normalized `Repo` in `antigravityHistoryWorkspaces` (`~285-314`) |
| `internal/local/local.go` | Populate `AntigravitySegment.Workspace` from `antigravityHistoryWorkspaces` (`~532`, `~604-633`) without fabricating it from `h.Repo` |
| `internal/local/antigravity_test.go` | Assert `Workspace` retention and placeholder exclusion (`/workspace`, `.`, `/`) in history workspace tests (`~386-412`) |
| `internal/derive/antigravity.go` | Prefer non-empty `Workspace` on `rankRepo` tie in `dedupeAntigravitySegments` (`~521-526`) |
| `internal/derive/antigravity_usage.go` | **new** — `AntigravityUsageOptions`, `AntigravityUsageReport`, `AntigravityUsageRow`, `AntigravityUsageTokens`, `ComputeAntigravityUsage`, and `RenderAntigravityUsageText` |
| `internal/derive/antigravity_usage_test.go` | **new** — unit tests for window selection, 4-tier matching, additive conservation, null-never-zero JSON, unmetered edges, and ranking |
| `cmd/tokenbadger/quota.go` | Dispatch `case "usage":` in `runQuota` (`~98`) and document `usage` in `printQuotaHelp` (`~151`) |
| `cmd/tokenbadger/quota_usage.go` | **new** — `runQuotaUsage` flag parsing, validation, JSON/text output, and injectable test seam `runQuotaUsageWithData` |
| `cmd/tokenbadger/quota_usage_test.go` | **new** — CLI validation, JSON v1 contract, and text table tests |
| `cmd/tokenbadger/quota_test.go` | Assert `tokenbadger quota help` documents `usage` (`~25`) |

## Reuse

- `internal/quota/plan_identity.go`: `quota.NormalizePlanID` (`~28`) for `--plan` normalization and edge filtering.
- `internal/quota/tracker.go`: `quota.EdgeCountsAsConsumption` (`~106`) and `quota.FilterEdgesByWindow` (`~130`) for consumption filtering and half-open `[since, until)` time bounds.
- `internal/derive/antigravity.go`: `dedupeAntigravitySegments` (`~483`), `labelKey` (`~427`), and the 4-tier segment-to-edge matcher (`~128-222`) + bracketed proportional `DeltaPercent` split (`~310-331`). Extract a shared internal helper `matchAntigravitySegments` if cleaner, keeping `AttributeAntigravity` output byte-identical.
- `cmd/tokenbadger/quota.go`: `scanAntigravitySegments(diag)` (`~626`) for read-only brain transcript scanning with stderr warnings on `source_failure`.
- `internal/local/local_test.go`: `put(t, root, path, data)` and `run(root)` for fixture tests.

## House style

- Pass `-timeout 60s` to every `go test` call and run targeted `-run` batches during development.
- `grep` and `find` are blocked in this environment; use `rg` and `fd`.

## Traps

- **No `omitempty` on nullable v1 JSON fields:** Every nullable field in `AntigravityUsageReport`, `AntigravityUsageRow`, and `AntigravityUsageTokens` must be a pointer without `omitempty` so JSON emits explicit `null` rather than omitting keys or defaulting to `0` / `""` ([§5](quota-usage-attribution.md#5-cli-surface-and-stable-json-schema)).
- **Do not fabricate `Workspace` from `h.Repo`:** When `history.jsonl` has no entry or a placeholder (`/workspace`, `.`, `/`), `AntigravitySegment.Repo` still falls back to `h.Repo` for existing callers, while `AntigravitySegment.Workspace` must remain `""` (serialized as `null` in `quota usage`).
- **Do not modify `AttributeAntigravity` or `RenderAntigravityAttribution` in this slice:** the `quota usage` tasks leave `quota correlate` behavior untouched; independent `quota correlate` fixes are scoped and landed separately ([§1](quota-usage-attribution.md#1-principles-and-non-goals)).
- **Always serialize `rows` and `notes` as `[]`, never `null`:** Initialize both slices to non-nil empty slices (`make([]..., 0)`) in `ComputeAntigravityUsage`.
- **Window-boundary exclusion of `GapRecovery`:** Automatic active-window selection (`--since` omitted) stops at the latest `IsReset || WindowRoll || WindowSwitch` edge in the selected series and explicitly excludes `GapRecovery` ([§3.1](quota-usage-attribution.md#31-input-filtering-and-window-selection)).

---

## Tasks

### Task s1: Retain raw cleaned workspace path on `local.AntigravitySegment`

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `local.AntigravitySegment` carries `Workspace string` (`json:"workspace,omitempty"`) populated from `<geminiBase>/antigravity-cli/history.jsonl` via `filepath.Clean(strings.TrimSpace(rec.Workspace))` when non-empty and not `""`, `"."`, `"/"`, or `"/workspace"`.
  - **c2:** Normalized `AntigravitySegment.Repo` behavior (including fallback to `h.Repo` on missing or placeholder workspace) is unchanged, and `Workspace` is never fabricated from `h.Repo`.
  - **c3:** `TestGeminiBrainHistoryWorkspaceAttribution`, `TestGeminiBrainHistoryContainerWorkspaceFallsBackToHomeRepo`, and `TestGeminiBrainHistoryWorkspacePreservesRawPath` pass under `go test -timeout 60s ./internal/local` and `go vet ./internal/local` passes.
- **Settled ([§4](quota-usage-attribution.md#4-workspace-vs-project-identity-and-grouping-dimensions), D2, do not re-open):** `AntigravitySegment.Workspace` stores `filepath.Clean(strings.TrimSpace(rec.Workspace))` when non-empty and not a generic placeholder (`""`, `"."`, `"/"`, `"/workspace"`), alongside normalized `AntigravitySegment.Repo`.
- **Preconditions:** `git status` is clean; `go test -timeout 60s ./internal/local -run TestGeminiBrainHistory` passes on base `62f83bf`. Stop and report if `antigravityHistoryWorkspaces` or `AntigravitySegment` is missing or dirty.
- **Tests first:** Add `TestGeminiBrainHistoryWorkspacePreservesRawPath` to `internal/local/antigravity_test.go`:

```go
func TestGeminiBrainHistoryWorkspacePreservesRawPath(t *testing.T) {
	d := t.TempDir()
	put(t, d, "gemini/antigravity-cli/history.jsonl",
		`{"display":"p1","timestamp":1784687598978,"workspace":"/home/user/code/alpha/","conversationId":"conv-a1"}`+"\n"+
			`{"display":"p2","timestamp":1784687599000,"workspace":"/home/user/code/alpha/worktrees/feat","conversationId":"conv-a2"}`+"\n"+
			`{"display":"p3","timestamp":1784687600000,"workspace":"/workspace","conversationId":"conv-jail"}`+"\n")
	for _, id := range []string{"conv-a1", "conv-a2", "conv-jail"} {
		put(t, d, brainPath(id),
			`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-09-20T00:01:00Z","input_tokens":10,"output_tokens":2}`+"\n")
	}
	r := run(d)
	bySession := map[string]AntigravitySegment{}
	for _, seg := range r.AntigravitySegments {
		bySession[seg.Session] = seg
	}
	if got := bySession["conv-a1"]; got.Workspace != "/home/user/code/alpha" || got.Repo != "code/alpha" {
		t.Fatalf("conv-a1: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
	if got := bySession["conv-a2"]; got.Workspace != "/home/user/code/alpha/worktrees/feat" || got.Repo != "code/alpha" {
		t.Fatalf("conv-a2: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
	if got := bySession["conv-jail"]; got.Workspace != "" || got.Repo != "projects/sample" {
		t.Fatalf("conv-jail: got workspace=%q repo=%q", got.Workspace, got.Repo)
	}
}
```

Red command: `go test -timeout 60s ./internal/local -run TestGeminiBrainHistoryWorkspacePreservesRawPath` (fails to compile until `AntigravitySegment.Workspace` exists).

- **Change:**
  - `internal/local/antigravity.go`: add `Workspace string` (`json:"workspace,omitempty"`) to `AntigravitySegment` (`~44`); add `cleanWorkspacePath(ws string) string`; update `antigravityHistoryWorkspaces` (`~285`) to return `map[string]antigravityWorkspaceMeta` (`Workspace`, `Repo`) — cheap choice: internal struct name.
  - `internal/local/local.go`: read `convWorkspaces := antigravityHistoryWorkspaces(base.path)` (`~532`); set `segRepo` with `h.Repo` fallback and `segWorkspace` with no fallback (`~604-607`), passing `Workspace: segWorkspace` into `AntigravitySegment` (`~629-633`).
- **Gates:** `go test -timeout 60s ./internal/local -run 'TestGeminiBrainHistory'` and `go vet ./internal/local`.
- **Fences (tier-3):** Touch only `internal/local/antigravity.go`, `internal/local/local.go`, and `internal/local/antigravity_test.go`. Do not touch `internal/derive/` or `cmd/tokenbadger/`.
- **Commit message:** `feat(local): retain raw cleaned workspace path on AntigravitySegment`
- **Report:** Paste the red compile/test output, the green targeted test + `go vet` output, and any line-number drift.

---

### Task s2: Additive Antigravity quota usage engine in `internal/derive`

- **After:** s1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `ComputeAntigravityUsage` implements two-stage filtering (`--window current|weekly`, explicit `[since, until)` or automatic active window since latest `IsReset || WindowRoll || WindowSwitch` excluding `GapRecovery`), 4-tier segment matching, and per-edge share partitioning (`sum(rows.delta_percent) + unattributed_delta_percent == observed_delta_percent` within `1e-9`).
  - **c2:** All four grouping dimensions (`workspace`, `model`, `session`, `project`), single-value-or-`null` non-key dimensions, unmetered equal-split fallback (`evidence_grain: "agy-brain-transcript-unmetered"` with `null` tokens), deterministic ranking, and explicit `null` JSON serialization (`schema_version: 1`, non-nil `rows`/`notes`) match [§3](quota-usage-attribution.md#3-additive-share-attribution-model)–[§5](quota-usage-attribution.md#5-cli-surface-and-stable-json-schema).
  - **c3:** `RenderAntigravityUsageText` renders a readable summary table, `dedupeAntigravitySegments` preserves non-empty `Workspace` on `rankRepo` ties, and existing `TestAttributeAntigravity*` tests remain green.
- **Settled ([§3](quota-usage-attribution.md#3-additive-share-attribution-model)–[§5](quota-usage-attribution.md#5-cli-surface-and-stable-json-schema), D1, D3, do not re-open):**
  - `current` selects `WindowMinutes == 300` (or smallest positive `WindowMinutes != 10080` if none); `weekly` selects `WindowMinutes == 10080`.
  - Without `--since`, take edges strictly after the latest `IsReset || WindowRoll || WindowSwitch` (not `GapRecovery`) in the series; if none exists, take the latest `5h` (`current`) or `168h` (`weekly`) span ending at the last edge.
  - Per consumption edge `e`: unmatched → `unattributed_delta_percent`; metered `sumTok > 0` → `e.DeltaPercent * (partTok_s / sumTok)` (co-occurring unmetered slices get `0`); unmetered-only → `e.DeltaPercent / len(S(e))`.
  - Unknown dimensions, multi-value non-key dimensions, unmetered token fields, zero-denominator shares, and missing timestamps serialize as JSON `null`, never `0`, `""`, or `"unknown"`.
  - Ranking: `delta_percent` desc, `tokens.total` desc (`nil` last), `key` asc (`nil` last), `reasoning_level` asc (`nil` last); 1-based `rank`.
- **Preconditions:** s1 is landed; `go test -timeout 60s ./internal/derive -run TestAttributeAntigravity` passes. Stop and report if `internal/derive/antigravity.go` or `quota.EdgeCountsAsConsumption` changed incompatibly.
- **Tests first:** Create `internal/derive/antigravity_usage_test.go` covering additive multi-segment conservation, unmetered equal-split, unmatched edge remainder, `--window current` vs `weekly` + reset boundary, all four `--by` modes, multi-value non-key `null`, zero-edge degenerate output, and raw JSON `null` key presence:

```go
package derive

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestComputeAntigravityUsageAdditiveConservationAndNullSchema(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		// Pre-reset edge must be excluded by automatic active window.
		{EdgeID: "old", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(-2 * time.Hour), EndTime: base.Add(-90 * time.Minute), DeltaPercent: 50},
		{EdgeID: "rst", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(-30 * time.Minute), EndTime: base, DeltaPercent: -50, IsReset: true},
		// Active window consumption edges: 10% shared (3:1 tokens) + 4% unmatched = 14% observed.
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(1 * time.Minute), EndTime: base.Add(10 * time.Minute), DeltaPercent: 10},
		{EdgeID: "e2", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base.Add(20 * time.Minute), EndTime: base.Add(25 * time.Minute), DeltaPercent: 4},
		// Weekly edge must be excluded when --window current.
		{EdgeID: "w1", Plan: "antigravity", WindowMinutes: 10080, HeadlineWindowLabel: "Weekly", WindowSeries: true, StartTime: base.Add(1 * time.Minute), EndTime: base.Add(10 * time.Minute), DeltaPercent: 2},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(2 * time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(300), CacheRead: p64(0), Output: p64(0)},
		{Session: "s2", Workspace: "/home/u/code/alpha", Repo: "code/alpha", Model: "Gemini 3.8 Flash", ReasoningLevel: "Low", First: base.Add(3 * time.Minute), Last: base.Add(6 * time.Minute), Metered: 1, Input: p64(100), CacheRead: p64(0), Output: p64(0)},
	}
	rep, err := ComputeAntigravityUsage(edges, segs, AntigravityUsageOptions{Window: "current", By: "workspace"})
	if err != nil {
		t.Fatalf("ComputeAntigravityUsage: %v", err)
	}
	if rep.SchemaVersion != 1 || rep.ObservedDeltaPercent != 14 || rep.UnattributedDeltaPercent != 4 || rep.UnattributedEdges != 1 {
		t.Fatalf("unexpected header: %+v", rep)
	}
	sum := rep.UnattributedDeltaPercent
	for _, r := range rep.Rows {
		sum += r.DeltaPercent
	}
	if math.Abs(sum-rep.ObservedDeltaPercent) > 1e-9 {
		t.Fatalf("conservation violated: sum=%.9f observed=%.9f", sum, rep.ObservedDeltaPercent)
	}
	if len(rep.Rows) != 1 || rep.Rows[0].Model != nil || rep.Rows[0].Session != nil {
		t.Fatalf("multi-model/session workspace row must emit nil model & session, got %+v", rep.Rows)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	rows := doc["rows"].([]any)
	row0 := rows[0].(map[string]any)
	for _, k := range []string{"model", "reasoning_level", "session"} {
		v, ok := row0[k]
		if !ok || v != nil {
			t.Fatalf("expected explicit JSON null for %q, present=%v val=%v", k, ok, v)
		}
	}
}
```

Red command: `go test -timeout 60s ./internal/derive -run TestComputeAntigravityUsageAdditiveConservationAndNullSchema` (fails to compile until `antigravity_usage.go` exists).

- **Change:**
  - `internal/derive/antigravity.go`: in `dedupeAntigravitySegments` (`~521-526`), when `rankRepo(s.Repo) == rankRepo(out[idx].Repo)` and `out[idx].Workspace == ""` and `s.Workspace != ""`, copy `s.Workspace`.
  - `internal/derive/antigravity_usage.go` (new): implement exported structs and `ComputeAntigravityUsage` + `RenderAntigravityUsageText` matching [§3](quota-usage-attribution.md#3-additive-share-attribution-model)–[§5](quota-usage-attribution.md#5-cli-surface-and-stable-json-schema). Cheap choice: internal accumulator map/struct shapes and text column widths.
  - `internal/derive/antigravity_usage_test.go` (new): add tests for `--by model`, `--by session`, `--by project`, `--window weekly`, unmetered-only edge equal split, mixed metered+unmetered edge, zero consumption edges, edges with zero matching segments, and `until <= since` error.
- **Gates:** `go test -timeout 60s ./internal/derive -run 'TestComputeAntigravityUsage|TestAttributeAntigravity'` and `go vet ./internal/derive`.
- **Fences (tier-3):** Touch only `internal/derive/antigravity.go`, `internal/derive/antigravity_usage.go`, and `internal/derive/antigravity_usage_test.go`. Do not change `AttributeAntigravity` behavior or touch `cmd/tokenbadger/`.
- **Commit message:** `feat(derive): add additive Antigravity quota usage attribution engine`
- **Report:** Paste the red compile/test output, the green targeted test + `go vet` output, and any line-number drift.

---

### Task s3: Wire `tokenbadger quota usage` CLI subcommand and help

- **After:** s2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `tokenbadger quota usage --plan antigravity [--window current|weekly] --by workspace|model|session|project [--since T] [--until T] [--format text|json]` dispatches from `runQuota` and exits `0` with `schema_version: 1` JSON (`--format json`) or text table (`--format text`).
  - **c2:** Missing/non-`antigravity` `--plan`, invalid `--window`, missing/invalid `--by`, invalid `--format`, invalid RFC3339 timestamps, and `until <= since` print actionable errors naming valid choices to `diag` (`stderr`) and exit `1`.
  - **c3:** `tokenbadger quota help` documents `usage`, and `go test -timeout 60s ./cmd/tokenbadger -run 'TestQuotaUsage|TestQuotaCLISubcommands'` and `go vet ./cmd/tokenbadger` pass.
- **Settled ([§5](quota-usage-attribution.md#5-cli-surface-and-stable-json-schema), D4, do not re-open):**
  - `--plan` is required and normalized via `quota.NormalizePlanID`; anything other than `antigravity` fails fast with exit `1` naming `antigravity`.
  - `--window` defaults to `current`; `--by` is required; `--format` defaults to `text`.
  - Brain transcript scan warnings go to `diag` (`stderr`) via `scanAntigravitySegments` without masking edge-side burn.
- **Preconditions:** s2 is landed; `go test -timeout 60s ./cmd/tokenbadger -run TestQuotaCLISubcommands` passes. Stop and report if `runQuota` or `scanAntigravitySegments` in `cmd/tokenbadger/quota.go` moved incompatibly.
- **Tests first:** Create `cmd/tokenbadger/quota_usage_test.go` covering flag validation and JSON/text output, and add a `usage` help assertion to `TestQuotaCLISubcommands` in `cmd/tokenbadger/quota_test.go`:

```go
package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/quota"
)

func TestQuotaUsageValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing plan", []string{"--by", "workspace"}, "antigravity"},
		{"unsupported plan", []string{"--plan", "anthropic", "--by", "workspace"}, "antigravity"},
		{"missing by", []string{"--plan", "antigravity"}, "workspace"},
		{"invalid by", []string{"--plan", "antigravity", "--by", "foo"}, "workspace"},
		{"invalid window", []string{"--plan", "antigravity", "--by", "workspace", "--window", "monthly"}, "current"},
		{"invalid format", []string{"--plan", "antigravity", "--by", "workspace", "--format", "yaml"}, "json"},
		{"bad since", []string{"--plan", "antigravity", "--by", "workspace", "--since", "not-a-time"}, "RFC3339"},
		{"until before since", []string{"--plan", "antigravity", "--by", "workspace", "--since", "2026-12-10T12:00:00Z", "--until", "2026-12-10T11:00:00Z"}, "until"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, diag := &bytes.Buffer{}, &bytes.Buffer{}
			code := runQuotaUsageWithData(tc.args, out, diag, nil, func(io.Writer) []local.AntigravitySegment { return nil })
			if code != 1 {
				t.Fatalf("exit code = %d, want 1 (stderr=%q)", code, diag.String())
			}
			if !strings.Contains(diag.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", diag.String(), tc.want)
			}
		})
	}
}

func TestQuotaUsageJSONOutput(t *testing.T) {
	p64 := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	edges := []*quota.EdgeRecord{
		{EdgeID: "e1", Plan: "antigravity", WindowMinutes: 300, HeadlineWindowLabel: "Gemini", StartTime: base, EndTime: base.Add(10 * time.Minute), DeltaPercent: 8},
	}
	segs := []local.AntigravitySegment{
		{Session: "s1", Workspace: "/home/u/code/tokenbadger", Repo: "code/tokenbadger", Model: "Gemini 4 Argon", ReasoningLevel: "Medium", First: base.Add(time.Minute), Last: base.Add(5 * time.Minute), Metered: 1, Input: p64(1000), CacheRead: p64(2000), Output: p64(500)},
	}
	out, diag := &bytes.Buffer{}, &bytes.Buffer{}
	code := runQuotaUsageWithData([]string{"--plan", "antigravity", "--by", "workspace", "--format", "json"}, out, diag, edges, func(io.Writer) []local.AntigravitySegment { return segs })
	if code != 0 {
		t.Fatalf("exit code = %d, stderr=%q", code, diag.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, out.String())
	}
	if doc["schema_version"] != float64(1) || doc["plan"] != "antigravity" || doc["by"] != "workspace" {
		t.Fatalf("unexpected json header: %+v", doc)
	}
}
```

Red command: `go test -timeout 60s ./cmd/tokenbadger -run TestQuotaUsage` (fails to compile until `quota_usage.go` exists).

- **Change:**
  - `cmd/tokenbadger/quota.go`: add `case "usage": return runQuotaUsage(subArgs, out, diag, tracker)` in `runQuota` (`~98`); add `usage` line to `printQuotaHelp` (`~151`).
  - `cmd/tokenbadger/quota_usage.go` (new): implement `runQuotaUsage` (reads edges via `tracker.ReadEdges(0, "antigravity")` and delegates to `runQuotaUsageWithData`) and `runQuotaUsageWithData` (validates flags, calls `derive.ComputeAntigravityUsage`, encodes indented JSON or calls `derive.RenderAntigravityUsageText`).
  - `cmd/tokenbadger/quota_test.go`: assert `strings.Contains(out.String(), "usage")` in `TestQuotaCLISubcommands` (`~25`).
- **Gates:** `go test -timeout 60s ./cmd/tokenbadger -run 'TestQuotaUsage|TestQuotaCLISubcommands'` and `go vet ./cmd/tokenbadger`.
- **Fences (tier-3):** Touch only `cmd/tokenbadger/quota.go`, `cmd/tokenbadger/quota_usage.go`, `cmd/tokenbadger/quota_usage_test.go`, and `cmd/tokenbadger/quota_test.go`. Do not touch `internal/local/` or `internal/derive/`.
- **Commit message:** `feat(cli): add tokenbadger quota usage subcommand with v1 JSON schema`
- **Report:** Paste the red compile/test output, the green targeted test + `go vet` output, and any line-number drift.

---

## Ships with

- **Unit & integration tests:**
  - `internal/local/antigravity_test.go`: `TestGeminiBrainHistoryWorkspacePreservesRawPath` (plus existing history workspace tests).
  - `internal/derive/antigravity_usage_test.go`: additive conservation across shared edges, unmatched remainder, unmetered equal-split, mixed metered+unmetered edge, `current` vs `weekly` window selection, automatic reset boundary (excluding `GapRecovery`), all four `--by` dimensions, multi-value non-key `null`, zero-edge degenerate output, and raw JSON `null` key presence.
  - `cmd/tokenbadger/quota_usage_test.go` + `cmd/tokenbadger/quota_test.go`: flag validation errors, JSON v1 output, text output, and `quota help` coverage.
- **Existing docs:** `docs/reference/antigravity-quota-model.md` remains accurate (no `quota usage` claims contradicted); after `s3` lands, graduate [`quota-usage-attribution.md`](quota-usage-attribution.md) to `docs/reference/` in a separate graduation step.
- **Surfaces:** `tokenbadger quota help` text, CLI exit code `1` error messages on `stderr`, and `schema_version: 1` JSON output contract.
- **Cheap and yours:** Internal helper naming in `internal/local/antigravity.go`, accumulator data structures and text table column spacing in `internal/derive/antigravity_usage.go`. **Stop and ask** if any caller requires non-`antigravity` plans in v1 or API-dollar weighting instead of token-weighted edge partitioning (both are explicit non-goals in [`quota-usage-attribution.md`](quota-usage-attribution.md#1-principles-and-non-goals)).

## Don't

- Don't modify `AttributeAntigravity` or `RenderAntigravityAttribution` behavior in `internal/derive/antigravity.go` as part of the `quota usage` tasks (independent `quota correlate` fixes are scoped separately).
- Don't add `omitempty` to nullable JSON fields in `AntigravityUsageReport`, `AntigravityUsageRow`, or `AntigravityUsageTokens`.
- Don't couple `ComputeAntigravityUsage` to `internal/pricing/` or API list prices.
- Don't read `antigravity-cli/settings.json` or prompt/response content bodies anywhere in this slice.
