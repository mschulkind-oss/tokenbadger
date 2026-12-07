# R2 Brief — per-widget design (default landing; depends on R0 + R1)

> **Implementation note (2026-10-22).** Built as `derive.Brief` (catalog entry 11)
> plus `derive.CacheRate` (entry 6), served by `GET /api/v1/brief` and
> `tokenbadger brief` — one payload, byte-identical through both consumers. The
> payload type is `derive.BriefPayload` because Go cannot name a function and a
> type `Brief`. Peak concurrency is labeled `session_intervals_v1`; the
> `cache_drop` threshold is PA-provisional; `new_provider_first_seen` links to
> `#/cache` until R3. Build plan and PA records:
> [`r2-brief-plan.md`](r2-brief-plan.md#10-pa-provisional-decisions-recorded-here).

Scope: implements S1 30-second answer + S10 trust on this surface. Layout per [`web-experienced-user.md`](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill):
single column, newest-first feed, one sparkline only (peak concurrency). No Brief-local
filters. No clock/morning features (Decision 72350c72). No heuristic insight grades
(never borrowed: no 0–100 health, no generated-insights).

Reuse rule: Brief consumes R0 (global range/tag/scope in URL, canonical blended cost,
provenance/freshness component, tags store, CLI/JSON parity) and R1 (ranked project
table + session-cost ranking). It adds no new aggregation core — only a windowed
rollup + event ranker over the same numbers. Current-code starting points:
`cmd/tokenbadger/insights.go` (anomaly ≥2× trailing median of up to 7 prior known days,
min 3 priors; expensive sessions), `cmd/tokenbadger/web/explore.go` + `web/static/app.js`
Insights cards, `breakdown.go` (`?granularity=day|hour&since/as_of` buckets).

## Widgets

### 1. Window summary card
- Purpose: "what ran, what did it cost" in one glance; anchor for the 30-second test.
- Shows: window label + preset chip state; blended cost (labeled "blended cost — actual + shadow"; card carries one-line split "actual $A · shadow $S"), total /
  output tokens, sessions count; Δ vs same-length trailing median over 7 prior
  same-length windows (median of the 7 window totals; needs ≥3 known priors or Δ
  reads the payload's `delta_null_reason`: `unknown_cost`, `zero_previous_cost`, or
  `fewer_than_3_prior_windows`). Per PE every number on this card
  hover-explains (one-line definition; dollars add actual/shadow split) and
  click-to-calculation opens the rollup (components, rate-card version, inputs).
- Derivation: window = global range (default: since-last-seen, 8h floor; else 8h/24h/7d/
  custom). Totals = R1 canonical rollup scoped to window (blended cost components per R0 blended-cost contract; unknown-rate usage null, never 0; SDK evidence never summed
  with transcript/workflow aggregates). Trailing median: 7 immediately-preceding
  same-length windows, additive totals only, exit-2 windows included but flagged.
- Provenance line: "window · tag scope · n sessions · coverage % · as of HH:MM".
- Deep link: click cost → Projects surface pre-scoped to same window (URL carries
  range+scope). Agent link: `tokenbadger brief --since … --as-of … --format json`.

### 2. Top projects (3)
- Purpose: where the cost went.
- Derivation: R1 ranking scoped to window, top 3 by blended cost. Row: name, blended
  cost, share of window total, dominant model (by tokens). Unknown-cost projects sort
  by tokens with "cost unknown", never $0.
- Deep link: row click sets global Project scope (same object as R1 row-click / scope
  filter) and stays, with "scoped: X ✕" chip. No local filter.

### 3. Top sessions (3)
- Purpose: the runs that explain the total; entry to S7 drill.
- Derivation: session-cost ranking scoped to window (same core as Insights expensive
  sessions), top 3 by blended cost. Row: session (project, model, start time), blended
  cost, output tokens.
- Deep link: row click → R5 session detail with filter state preserved; Back restores
  Brief incl. scroll. Agent link returns session keys (hashed, never paths/bodies).

### 4. Peak concurrency card
- Purpose: how parallel the window was (borrowed from AgentsView Activity).
- Derivation (R2 v1): peak concurrent sessions + timestamp, from session start/end intervals only (session summaries). Workflow run/lane intervals join when R5 lands; provenance names the interval source + version. No hard dependency on R5 internals.
  Conflict hierarchy (PA, never blocks): v1 session intervals are authoritative;
  when R5 lane intervals join, conflicts are labeled with the winning source in
  provenance, never block rendering.
  Mini timeline sparkline (the one chart) of concurrency over the window.
- Deep link: click → session/run list at that timestamp (pre-scoped owning surface:
  Coordination per-run table filtered to overlapping intervals). Provenance names the
  interval source and its precision; no success/rework signal implied.

### 5. Events feed (ranked event rows)
- Purpose: "what was unusual" — the only place Brief answers event questions.
- Event taxonomy (closed set; each row carries time + one-sentence template + deep link
  to owning surface pre-scoped to window/filter):
  1. `cost_anomaly` — window total ≥2× trailing median of 7 immediately-preceding same-length windows (additive totals only; min 3 known priors, else no event). No bucket-level anomaly. Template:
     "{Label} cost {X} was {M}× its trailing median ({med})." → Projects scoped.
  2. `cache_drop` — hit-rate drop >2 pts vs trailing same-length median, single stated
     denominator (cached ÷ total input incl. cached; SDK openai-completions convention
     labeled). Decided-provisional under PA: fixed >2 pts now, revisit with data. Template: "Cache hit rate {H}% is {D} pts below trailing median."
     → Cache surface.
  3. `new_provider_first_seen` — provider with no generations in trailing history
     (generations log, day-precision; freshness-labeled, stale Oct-13 mount named).
     Event timestamp = day (day-precision; template carries date only, never intraday time). Inside an 8h window it may still fire on day granularity. Template: "First generations from {provider} on {model} ({day})." → Models or
     Cache-flapping panel.
  4. `multi_provider_session` — sessions with >1 provider (lead metric; switches only
     as labeled lower bound). Template: "{N} session(s) touched >1 provider; cache
     candidates on Cache." → Cache flapping list.
  5. `tag_created` — a tag (Principle 5) created/overlapping the window. Template:
     "Tag {name} now covers {range}." → tag scope applied, no era built in.
- Ranking: cost_anomaly > cache_drop > new_provider > multi_provider > tag_created;
  within type, newest first. Tie-break: larger multiple/drop first.
- Dedup: one row per (type, key) per window — a session appearing in top-sessions and in multi_provider links both ways but
  feeds a single event row; re-renders with identical evidence emit identical rows
  (stable keys: type + window/bucket + provider/session/tag id).

### Presets incl. since-last-seen
- Chips: Since last seen · 8h · 24h · 7d · Custom (Custom = two datetime fields, never a
  calendar grid). Brief surface default: since-last-seen with 8h floor (i.e.
  window = [max(last_seen, now − X), now], minimum span 8h — settled PD global constant); global default remains
  24h per R0 [§2.3](r0-foundations.md#23-defaults) — surface default overrides global on this surface only.
- Since-last-seen storage per R0 [§2.5](r0-foundations.md#25-since-last-seen-storage) (localStorage key `tb.lastSeen`, 7d cap, resolve-before-update). Stamp shown in chip tooltip ("last seen {HH:MM}"). No "morning" /
  overnight logic anywhere.

## States
- Quiet window: single row "Nothing unusual in this window." (feed only; summary/top
  cards still show). Never an empty feed, never fabricated events.
- Empty: "No activity in window." — no zeros for cost/tokens; top lists and feed all
  collapse to this line; concurrency card reads "no sessions".
- Partial: data shown + "partial" in freshness strip + per-panel note naming the
  incomplete source (exit-2 artifacts retained, never silently complete).
- Stale: freshness strip names the stale source ("generations log: Oct 13") and
  provider/cache rows carry it; no stale number reads as zero or current.
- Loading: skeleton with panel titles retained. Unknown renders "unknown", never 0.

## API/CLI contract (agent gets the same brief as JSON)
- `tokenbadger brief --since RFC3339 --as-of … [--project X] [--model X] [--provider X]
  [--tag NAME] --format json` → `{ window, totals {blended_cost {blended, actual, shadow}, tokens, sessions,
  delta_vs_trailing_median}, top_projects[3], top_sessions[3], peak_concurrency
  {peak, at, source}, events[] {type, time, text, link}, provenance {as_of, coverage,
  partial, stale_sources[]}, cli }`. Same numbers as the screen, same null-vs-zero
  and nonadditivity rules; hashed session/run keys only — no keys, home paths,
  prompt/response bodies. UI consumes this endpoint (Principle 6 made visible via
  per-surface "CLI/JSON" affordance with copyable command).

## Acceptance checks (30-second test from S1)
1. Open Brief after any absence → within 30 s say "the {project} workflow burned
   {blended $X} across {N lanes}, cache held at {H}%" — or name the one thing that
   didn't hold (exactly one event row expanded or the quiet-window line).
2. Every number has a one-line provenance (window · tag · grain · n · as-of/coverage)
   within one glance; readiness gaps appear in the answer area, not a banner.
3. Any outlier reaches its session detail in ≤2 clicks; Back restores Brief exactly.
4. Agent reproduces every Brief number from the CLI/JSON contract alone.

## Settled (parent [rulings](../../reference/web-experienced-user.md#settled-rulings-and-provenance) 2026-10-21) / open questions
- Settled Q7 (PD global constant): since-last-seen floor = 8h. Surface default
  (since-last-seen) was already settled; the 8h floor is now decided, not open.
- Settled cache-drop threshold (PA decided-provisional): fixed >2 pts now, revisit
  with data.
- Settled concurrency conflicts (PA): v1 session intervals authoritative; R5 lane
  intervals join later with winning source labeled in provenance, never blocking.
- Settled Q4 (PC): session detail = vitals-only for v1; transcript content is a
  stage-two candidate via stable session keys.
- PE (provisional under PA): summary-card numbers hover-explain + click-to-calculation.
