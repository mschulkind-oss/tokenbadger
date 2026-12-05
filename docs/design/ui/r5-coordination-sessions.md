# R5: Coordination rollups + shared session-detail drill (S6, S7)

Status: per-item design under `docs/design/web-experienced-user.md` [§5](../web-experienced-user.md#5-roadmap-sequenced-slices) R5 / [§6.5](../web-experienced-user.md#65-coordination--session-detail--s6-s7).
Scope: generic Coordination surface (rollup strip + per-run table with in-place lane
expansion) and the shared session-detail drill target. Generic vocabulary only.
Depends on R0 (global range/tag/project scope in URL, blended-cost implementation,
provenance/freshness component, agent contract pattern).

## 1. Widgets

### 1.1 Rollup strip (S6 generic answer, 30 seconds)
Purpose: one-glance coordination shape for the current window: how much work is
fanned out, who pays (coordinator vs worker tokens), retry pressure, outcome mix.

Cells (each with one-line provenance: window · tag scope · n · denominator — each cell states its own denominator population; %s never mix evidence bases):
- Runs (count of workflow runs in scope; denominator: workflow_agents runs), Agents/run median + p90 (denominator: workflow_agents agents), Peak concurrency
  (count + timestamp, click → session list at that timestamp).
- Coordinator-vs-worker token split % (bar: two segments; denominator: transcript-ancestry tokens in scope).
- Retry rate % (retries / eligible closed calls; denominator: SDK pairs in scope).
- Outcome mix (closed-ok / error / abandoned counts + %; denominator: SDK pairs in scope).

Exact derivation:
- Run/agent population: `collect` schema-3 `workflow_agents` per-agent token totals
  grouped by run/root identity; fan-out = agents per run; median + p90 over runs in
  window; peak concurrency = R2 v1 session-interval derivation EXTENDED with lane intervals (run/lane start–close overlap, client-observed); provenance states version (R2 v1 vs R5 extended) with interval source — R2 and R5 numbers are never compared across versions unlabeled.
- Coordinator-vs-worker split: transcript cache-v6 ancestry + role where present.
  Coordinator = root/coordinator frame; worker = child-attempt/lane frames. Where
  role is absent the run contributes to "role unknown" (Explore observations stay
  "always unassigned" — they are excluded from this split, not guessed).
- Retries: distinct retry/child-attempt invocation identities stay distinct; retries
  counted per distinct invocation. Replay records excluded (non-request provenance,
  deduped by producer record ID). Conflicting closes / identity-boundary conflicts
  excluded, counted in the provenance line ("excl. N conflicts").
- Outcome mix: paired started/closed `sdk_observations` by observation ID only
  (independent of append order). Open-only or close-only views shown in coverage,
  excluded from the mix — never treated as ok or error. No success/quality verdict:
  there is no success signal in current evidence (Q3 decided per PA: cost/shape ships now; outcome signal is a future instrumentation project outside this UI), so ok = closed without
  error, nothing more.
- Evidence used: `workflow_agents` (cumulative accounting) for token totals,
  `sdk_observations`/`sdk_request_summaries` for pairing/retries/outcomes/timing.
  SDK vs transcript NEVER summed: the strip states which cell uses which ("split
  from transcript ancestry; retries/outcomes from SDK pairs").
- Cost on this surface (Principle 2, [§7.2](../web-experienced-user.md#72-derivation-catalog-one-definition-per-number) Blended cost): per-lane/run cost = one blended dollar — actual metered $ where billed + subscription shadow $ (fully-loaded/full-utilization model) otherwise — always labeled blended and drillable into components. Unknown only when rate/model unknown → null ("cost unknown"), never $0.

States: empty = "No coordinated runs in window." (not zeros); no-role-data = split
cell reads "role unknown for N/M runs" with the rest of the strip intact; partial
(exit-2) = strip shown + "partial" in freshness strip with warning count.

### 1.2 Per-run table with in-place lane expansion
Purpose: rank and open runs; per-project coordination entry (sort by coordination
share within global Project scope).

Columns: Run (project, started) · Agents · Tokens (by type) · Blended cost ·
Retries · Outcome. Sort by any column (blended cost default desc). Row expands
**in place** to lane rows (agent, model, tokens, blended cost, outcome) — no modal, page
and filter state preserved. Lane rows inherit the run's provenance; per-lane
blended cost (actual + shadow components, labeled) computed as above.

Derivation: same sources as strip; lane = one agent entry under the run's root
identity via ancestry/child-attempt attribution. Retries distinct per invocation;
replay excluded; outcome per lane from its paired closed observation (open-only →
"outcome unknown"). SDK evidence shown as cross-check alongside transcript lane
tokens, never added into the lane total.

States: empty = "No runs match these filters."; lanes with unknown outcome render
"unknown"; runs with ancestry gaps render lane tree "partial — N lanes unattributed".

### 1.3 Session detail (shared drill target, S7)
Purpose: answer "what did that one expensive run actually do" from any surface's
outlier in two clicks. Vitals only — no transcript content (pending Open Q4).

- Header: project, model(s), window/start, tokens by type, cache split,
  blended cost (actual + shadow, labeled), provenance line (window · tag scope · grain · n) + freshness.
- Request timeline: per-request vitals (start, model, tokens, cache, completion
  timing) **where the grain supports them**; grain named per row-group, grains
  never pooled. Requests without timing on that grain show "timing n/a (grain)".
- Lane tree: for workflow sessions, lane/child breakdown (agent, model, tokens,
  blended cost, outcome) from ancestry + paired observations; unattributed lanes grouped
  under "unattributed".
- No transcript/prompt/response bodies, no keys/paths. Unknown renders "unknown".

Drill path: bucket → session list → session detail, from Brief/Models/Cache/
Coordination alike. Browser Back (and an on-page Back) restores the exact prior
view including filter + scroll (URL-persisted range/tag/scope per R0). Session
list preserves the outlier's scope (window, project, model) as visible chips.

States: empty timeline = "No per-request vitals on this grain in window.";
partial = detail shown + partial flag; stale generations/timing (Oct-13 mount)
named in freshness line, never read as zero.

## 2. Agent API contract (first-class, Principle 6)

Every number on this surface reproduces from CLI/JSON without scraping:

| UI widget | CLI | HTTP |
|---|---|---|
| Rollup strip | `tokenbadger collect --limit 0 [--since/--as-of/--repo] ` → `workflow_agents`, `sdk_request_summaries`, `evidence_coverage` (JSON) | `GET /api/v1/coordination/rollups?since=&as_of=&project=&tag=` (R0 vocabulary: query param is `project=`; existing CLI `--repo` flag maps to project scope) |
| Per-run + lane rows | `tokenbadger requests --limit 0` (schema 2: transcript rows + ascending SDK rows, `limited`/`sdk_limited` checked) | `GET /api/v1/coordination/runs?...` (run records) + `GET /api/v1/coordination/runs/{runKey}/lanes` |
| Session detail | `tokenbadger report` (schema 3: accounting + full SDK observations + coverage) | `GET /api/v1/sessions/{sessionKey}?grain=` |

Contract rules: stable hashed run/session/request keys only (never raw IDs/paths);
`coverage`/`warnings`/`matched`/`limited` + `sdk_limited` embedded in every
response; exit-2 partials served as `partial:true`, never silently complete;
grain named on every timing field; unknown (cost/thinking/usage) serialized as
null, never 0. Agent link on each widget shows the exact command/endpoint with
the current scope filled in (copyable).

## 3. Acceptance checks (S6/S7)

- S6 UI: owner can see coordination overhead share (coordinator-vs-worker %) and
  retry concentration per project for the window, with role-unknown and partial
  states visible where they apply.
- S6 agent: an agent reproduces every strip/table number from the contract calls
  alone (no raw-journal parsing).
- S7: from any outlier (Brief anomaly, Models waste rank, Cache flapping row,
  Coordination costly lane), two clicks reach the explaining session detail; Back
  restores exact prior filter + scroll.
- Invariants: no whale vocabulary; no quality/effectiveness score; SDK +
  transcript never summed (each widget labels its evidence); unknown ≠ zero.

## 4. Open questions (settled)

- Q3 (outcome signal) — DECIDED per PA: cost/shape ships now; a real outcome
  signal (landed/reverted, review findings, rework) is a future instrumentation
  project outside this UI and doesn't block this surface.
- Q4 (drill depth) — SETTLED per PC: session detail is vitals only in v1; no
  transcript content. Transcript content is a stage-two candidate enabled by
  stable hashed session keys.

## 5. As built (2026-10-22)

Built in the order [`r5-coordination-plan.md`](r5-coordination-plan.md) set out, in six commits:
`derive.SessionKey` delegating to the collector's key and `uistate.Route.Key` for the path tail
(`8beee2e`), `derive.Coordination` as catalog entry 10 (`87c2a09`), `derive.Sessions` /
`derive.SessionDetail` (`18a421c`), the four routes and two CLI verbs with byte-identical `data`
(`bebc774`), the Coordination surface (`472da8c`), and the session list + vitals-only detail with the
drill and scroll restore. The provisional decisions above are what shipped: PA-R5-1 (`#/sessions/<key>`
is a path tail; `url_state.parseHash` carries `key` and `route_invalid` beside `page`), PA-R5-2
(`role_source = sdk_root_vs_child_frame`, transcript rows counted `role_unknown`), PA-R5-3 (lane join
by session key only), PA-R5-4 (`ok` = closed without error, `aborted` prints `abandoned`), PA-R5-5
(`#/sessions` is the additive list; `?repo=`/`?q=` map onto the `project` scope and are dropped),
PA-R5-6 (`run_lane_intervals_v2`), PA-R5-7 (expansion is `state.coordinationExpanded`, never a URL
key), PA-R5-8 (`tokenbadger session --key`), PA-R5-9 (`SPECS.sessions.sort` is the R5 column list with
`cost` as default; `hitRate` is gone).

Two tree facts the plan could not know, both reported rather than worked around: the legacy Sessions
panel's repo table, coordinator/worker cards and repo drilldown are **deleted** in the same commit that
mounts the R5 list (the tab keeps its slot; R6 owns the removal), and the live corpus holds its
`workflow_agents` rows in September, so a 2026-10-14 window answers the strip's honest empty state —
the live relation was run on `2026-09-01..2026-10-22` (847 runs, 1825 included lanes, 833 unattributed).
