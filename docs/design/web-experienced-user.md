---
title: "Web UI for the experienced user: stories first, then surfaces"
date: 2026-10-20
status: accepted
stage: BUILT
tags: [design, tokenbadger, web, ux]
summary: "The experienced-user stories, the five surfaces they force, and the backend derivation architecture the UI plugs into; the source of the R0–R6 slices."
vantage:
  status-chip: true
---

# Web UI for the experienced user: stories first, then surfaces

**Status:** accepted, 2026-10-24; **built** 2026-12-07 (verified against `ee0720f`).
This document is the exercise the owner asked for: start from what an
experienced user wants to know, derive user stories, and only then propose an
interface. Slices R0–R6 (stories S1–S10) and the 2026-10-24 extension (stories
S11–S14: queue stalls & decode bandwidth degradation, counterfactual reprice &
peak schedule exposure, compaction prefix breaks, quota continuity hysteresis &
`tokenbadger doctor quota-continuity`, and their Brief/Models/Cache/Session
widgets and CLI/JSON parity per [`web-experienced-user-plan.md`](web-experienced-user-plan.md))
are complete and built; [§7](#7-backend-architecture-data-derivations-and-flow)
is the backend architecture the surfaces consume.

Evidence base (2026-10-20 scouts, synthesized in
`docs/research/ux-research-synthesis-2026-10-20.md`):

- Audit of the current UI: 9 tabs (`cmd/tokenbadger/web/static/index.html:27-62`).
  Of the owner's seven named questions, one is easy, four are buried, two are
  impossible. Three tabs (Explore, Breakdown, Sessions) overlap with no
  canonical total; cache hit % appears in four places with four denominators.
- Data inventory: most answers already exist in `collect` / `compare` /
  `performance` outputs and the durable logs, but several have no UI surface
  at all (per-lane coordinator cost, era-filtered cache trend, savings in $).
- AgentsView (agentsview.io; github.com/kenn-io/agentsview, MIT): a
  local-first session archive with cost/activity analytics. Worth borrowing
  patterns from (see [§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each)), not worth copying wholesale: it has no provider
  routing/era analysis, no client-vs-upstream timing separation, and no
  coordinator view — three things that are core here.

**"The whale"** in this document means the cross-project coordinator the
owner is designing: the layer that fans work out to subagents/lanes across
repositories. Per owner ruling (see Decision Ledger), the whale is **not** a
built-in concept of this UI: the UI gathers generic coordination stats and
exposes them to agents; whale-specific analysis is work an agent does with
that data, not a screen this tool ships.

---

## 1. Principles the stories forced

Writing the stories first produced these constraints. They are stated here
because every surface decision in [§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each) traces to one of them.

1. **Two kinds of question, two kinds of answer.** "What happened last
   night?" and "what hurt cache?" are *event* questions: the answer is a
   short list of notable things, ranked. "Which projects use most?" and
   "what's my model mix?" are *ranking/trend* questions: the answer is a
   sorted table or a share-over-time chart. The current UI answers everything
   with charts and tables, which is why the event questions feel unanswerable
   even though the data exists.
2. **One canonical dollar, labeled and drillable** (owner ruling
   2026-10-21). The UI shows one blended dollar total combining *actual*
   metered dollars (e.g. OpenRouter) with *shadow* dollars for
   subscription usage — shadow meaning the fully-loaded cost of the work
   under the full-utilization subscription model previously established
   (see `docs/reference/price-model.md`), not a metered repricing. Conditions:
   the blend is always **identified** as such, and every blended figure
   **drills down** into its actual vs shadow components (and from there to
   the rate/utilization assumptions). Unknown-model/rate usage stays null
   (never zero), and nonadditive evidence (SDK vs transcript) is still
   never summed — blending applies to money senses, not evidence grains.
3. **Caveats are part of the answer, not a banner.** Era (pre/post
   2026-10-07T18:12:00Z pinning), timing grain (sdk / tokstats /
   legacy_tokrate / core / or-upstream, never pooled), unknown-vs-zero, and
   day-precision provider sequences currently appear as glossary walls. In
   the redesign each panel carries its own one-line provenance ("Era 2 only ·
   client-observed completion · n=3,204") and nothing more. Readiness gaps go
   up front, in the answer area, not in a collapsible.
4. **Shared time range, in the URL, everywhere.** Today only Explore and
   Performance persist state (`url_state.js:12-26`); each tab has different
   defaults. Every story below begins "in the period I'm looking at…" — so
   the period is a single global control, and every view is deep-linkable
   (an AgentsView pattern worth borrowing exactly).
5. **Generic, not owner-specific.** This tool should be useful to people
   who do not have the owner's routing history. Nothing owner-specific is a
   first-class built-in: not the pre/post-pinning "eras," not the whale.
   Where history needs naming, the mechanism is **tags**: named, annotated
   date ranges (e.g. "pinned to StreamLake from Oct 7") created through
   the CLI/API — most naturally by an agent, since agents help evaluate
   this data. The UI displays and filters by tags; it never hardcodes one
   user's eras. The owner's eras become the owner's tags.
6. **Agents are first-class readers.** Every view has a CLI/JSON equivalent
   an agent can pull with minimal effort, because the interesting second-
   order analyses (the whale, cache-impact hypotheses) are agent work.
   If a number is on screen, an agent can get the same number without
   scraping the screen.
7. **Freshness is visible or the number doesn't ship.** Coverage is currently
   `display:none` by default (`index.html:167-171`). Every surface shows
   "data as of HH:MM, coverage X%" inline. Stale generations/timing logs
   (Oct-13 on the read-only mount) must read as stale, not as zero.

## 2. The stories

Cost terminology: stories below were drafted before the 2026-10-21 cost
ruling and say "shadow cost" for the canonical dollar — read that as
**blended cost** (Principle 2) everywhere except where the shadow
*component* itself is meant.

Format: **trigger** (when the owner asks) → **the 30-second answer** (what
must be on screen, without clicking, to satisfy the story) → **data**
(ready / buried / missing) → **acceptance** (how we'd know the surface
works). Stories S1–S7 are the owner's named questions; S8–S10 are the
questions those imply on contact with the data (S9 is a deliberate
non-feature, recorded so it is not reinvented).

### S1. What happened recently? (the Brief)

- **Trigger:** Any time I come back to the tool: "last eight hours — what
  ran, what did it cost, what was unusual?" There is nothing special about
  *morning* or *overnight*; the only special property is *unattended time
  since I last looked*, which a generic recent-window brief covers at any
  hour. (Owner ruling; agent's one counter-consideration — longer
  unattended spans make anomalies more valuable — argues for the anomaly
  ranking, not for a clock-based feature.)
- **30-second answer:** A brief for the current window (preset chips:
  since-last-seen, 8h, 24h, 7d, custom), newest first: total shadow cost
  and tokens vs the same-length trailing median; top 3 projects and top 3
  sessions by shadow cost; peak concurrency with its timestamp (clickable
  to the sessions running then — borrowed from AgentsView Activity); any
  anomaly ≥2× median, cache hit-rate drop, or new provider seen. If nothing
  was unusual, it says so in one line.
- **Data:** Buried. Day/hour buckets and anomaly-vs-median exist; there is
  no recent-window preset and no shipped anomaly detector, just Insights
  cards behind 3 clicks. "Since last seen" needs one stored timestamp per
  browser, nothing more.
- **Acceptance:** Owner opens the UI after any absence and can say, within
  30 seconds, "the music-lab workflow burned $X across N lanes, cache held
  at 98%" — or name the one thing that didn't hold.

### S2. Which projects are using the most?

- **Trigger:** Weekly sense-check; deciding where agent effort (and money)
  is actually going.
- **30-second answer:** Ranked project table for the global range: shadow
  cost, total/uncached/output tokens, sessions, share of total, Δ vs
  previous equal period, dominant model. One click on a project scopes every
  other surface to it.
- **Data:** Ready — the one question the current UI already answers easily
  (Explore split-by=repo; Sessions repo table). The fix is canonicalizing
  it: this table's totals are *the* totals everywhere.
- **Acceptance:** The #1 project and its share match the `collect`/`report`
  numbers for the same window, and the same total appears on every surface.

### S3. What mix of models am I using?

- **Trigger:** "Am I actually routing work the way I think I am?" — e.g.
  after changing defaults, pinning, or model aliases.
- **30-second answer:** Model share over time as a percent-stacked trend
  (Absolute/Percent toggle, borrowed from AgentsView), per project on
  drill-in; each model row shows share of tokens, share of shadow cost, and
  share of sessions — the three diverging is itself the insight (a model can
  be 5% of sessions and 60% of cost).
- **Data:** Buried. Day×repo×model×provider buckets exist; current UI has
  stacked buckets but no percent-share view.
- **Acceptance:** Owner can state "deepseek-floor is ~80% of tokens but
  Astra is ~half the shadow cost" from one screen, for any chosen week.

### S4. How efficiently am I using models?

- **Trigger:** Cost feels high; or before/after a routing change; "is the
  expensive model earning it?"
- **30-second answer:** Per model: effective $/Mtok (cache-adjusted), output
  share, completion tok/s p50/p90 *per named grain* (never pooled), and
  cost-per-output-token trend. A waste ranking: sessions with the highest
  shadow cost per output token, and cache-write volume explicitly *not*
  labeled waste (it isn't). Where a comparison isn't ready (unknown
  thinking level, unmatched cohorts), the panel says what's missing instead
  of showing a number.
- **Data:** Buried/partial. `compare` effective $/Mtok, `performance`
  speed/context/ttft per grain, and OR upstream timing all exist; the UI
  has no cost-per-output view and no waste ranking. Causal claims stay
  prohibited for unmatched cohorts — the UI presents matched-cohort framing
  only, with readiness up front.
- **Acceptance:** Owner can name the most and least cost-effective model in
  use and the top waste sessions, and can see *why* a head-to-head isn't
  claimable when it isn't.

### S5. How is cache performing — and what impacted it?

- **Trigger:** Costs jump or latency feels cold; after any routing/provider
  change; verifying the StreamLake pin is still doing its job.
- **30-second answer:** One cache panel, one denominator, stated: hit-rate
  trend over the current window, total-vs-uncached input split (borrowed
  from AgentsView), estimated savings in shadow $ (cached tokens ×
  (uncached−cached rate)), and an *events* list underneath: sessions with
  >1 provider (the honest day-precision metric; switches shown only as a
  labeled lower bound), cold-start-heavy sessions, provider share changes.
  **Tags, not eras:** named date ranges (Principle 5) render as bands on
  the trend and can scope the panel ("show me hit rate within the
  `streamlake-pinned` tag"), but no user's era is built in, and ranges
  from different tags are never silently blended into one number.
- **Data:** Trend is buried (hit % exists in 4 places, none a trend, no
  savings-$); impact attribution is **impossible today** — there is no
  miss↔provider-switch join, because the route cache log has no session key
  (deferred). The story therefore ships in two honesty tiers: trend +
  savings now; the events list shows correlation candidates, labeled as
  such, until session-keyed route logging lands. SDK input-token convention
  (openai-completions excludes cache from input, `compare.go:139`) is
  labeled wherever it applies.
- **Acceptance:** Owner can say "hit rate held 97.7–98.2% all week, worth
  ~$X" — and on a bad day can see the candidate causes on the same screen,
  with "candidate" not dressed up as "cause".

### S6. Coordinated work, generically — and agent access to it

- **Trigger:** "Is fan-out concentrated, retry-prone, or burning worker
  tokens on coordination?" The owner's version of this is whale analysis,
  but the *tool's* job is generic (owner ruling): gather the coordination
  stats generically in the UI, and make them trivially available to an
  agent, because whale-shaped questions are agent analysis, not a screen.
- **30-second answer (UI, generic):** Where role/ancestry data exists:
  coordinator-vs-worker token split, fan-out (agents per run, peak
  concurrency), retry rate, outcome mix (closed ok / error / abandoned),
  per-run shadow-cost distribution — filterable by project like everything
  else. No whale vocabulary anywhere.
- **30-second answer (agent):** The same rollups, plus the underlying
  run/lane records, via one documented CLI/JSON call per surface
  (Principle 6). An agent doing whale analysis should never need to parse
  raw journals to get what the UI already computed.
- **Data:** Derivable, currently surfaced nowhere. `workflow_agents` token
  totals, paired `sdk_observations` (run/root/frame/retry identity), and
  transcript ancestry exist; the current Coordinator-vs-Worker cards are a
  worker split only, and Explore observations carry no role at all
  ("always unassigned"). **Missing:** any success/rework signal — ruled
  unrecoverable from current evidence, so neither UI nor API implies a
  quality verdict (also why AgentsView's 0–100 health score is a
  don't-borrow).
- **Acceptance:** In the UI, owner can see coordination overhead share and
  retry concentration per project; separately, an agent can reproduce
  every one of those numbers from the CLI/JSON contract alone.

### S7. What did that one expensive run/session actually do?

- **Trigger:** Any surface shows an outlier (S1 anomaly, S4 waste ranking,
  S6 costly lane). The next question is always "show me."
- **30-second answer:** Drill path bucket → session list → session detail:
  model(s), timeline, token/cache split, per-request vitals where the grain
  supports them, lane/child breakdown for workflow runs. (AgentsView's
  drill-to-transcript is the pattern; whether to show transcript *content*
  is an Open Question — vitals may be enough and keeps prompts out of the
  UI entirely.)
- **Data:** Buried. Session summaries and per-request evidence exist;
  current drilldowns are click-heavy modals that lose scroll/filter state.
- **Acceptance:** From any outlier anywhere, two clicks reach the session
  that explains it, and the back button restores the exact prior view.

### S8. Provider stability — split by *why* we care

(Former quota-wall story cut by owner ruling: quota headroom is already
served better by the status bar and other always-on sources that need no
historical analysis, and pace is not predictable when opening/closing a
project changes it outright. No quota gauge, no burn-rate projection in
this UI. The quota measurement-debugging tabs demote to Operator per [§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each).)

- **Trigger:** Periodically, and after any routing/config change: "is
  provider choice stable, and is it the choice I intended?"
- **30-second answer — two concerns, two homes:**
  - *Flapping → Cache surface.* Sessions-with->1-provider, provider
    switches as a labeled lower bound, first-seen new providers — shown
    next to hit rate, because the harm of flapping is cache fragmentation.
  - *Majority choice → Models surface.* Provider share of generations/
    tokens and its shadow-cost consequence, next to model efficiency,
    because the reason to care which provider won is pricing.
  Tag bands (Principle 5) mark known routing regimes on both; no era is
  built in, and a tagged regime is never blended into a stability claim
  about a different one.
- **Data:** Buried in Performance Providers/Matrix; generations log is
  day-precision (lead metric is sessions-with->1-provider) and the mounted
  copy is stale (Oct-13) — freshness label (Principle 7) is load-bearing
  here. Floor adherence renders `n/a` at zero floor requests, never 100%.
- **Acceptance:** Owner can assert "choice held: 99.5% one provider, 12/429
  sessions multi-provider, cache unaffected" with the as-of date attached.

### S9. Comparing two periods — deliberately *not* a feature

"I changed defaults last Tuesday; did it help?" is probably not causally
answerable, and to the extent it is, two browser tabs answer it (owner
ruling). So no A/B comparison view is built. What *is* required: URL-
persisted state on every surface (Principle 4) so two tabs can hold two
windows side by side, and tags (Principle 5) so "before/after the change"
is a named range an agent or the owner can scope to. Rigorous matched-
cohort comparison stays where it belongs: the `compare` CLI, agent-driven.

### S10. Can I trust what I'm looking at?

- **Trigger:** Any time a number surprises. This story has no surface of its
  own; it is a property of all of them.
- **30-second answer:** Every surface carries, inline: as-of timestamp,
  coverage %, era, grain, n, and whether evidence is partial (exit-2
  artifacts are retained and shown as partial, never silently treated as
  complete). "Unknown" renders as unknown, never 0 (cost, thinking, usage).
- **Data:** The facts exist (`coverage`, `warnings`, `matched`, `limited`);
  the UI hides them by default today.
- **Acceptance:** No number on any surface is more than one glance away from
  its provenance line.

### S11. Why is my model/provider slow right now? (Degradation, Queue Stalls, and Decode Contention)

- **Trigger:** Request latency suddenly spikes from seconds to minutes, or an
  interactive coding agent feels stuck (e.g. DeepInfra cluster strain,
  Cloudflare failover queue stalls).
- **30-second answer:** Provider health & degradation breakdown per endpoint on
  the Models/Cache surfaces and Brief alerts:
  - **Queue Stalls vs Decode Throttling:** Explicitly separates *Queue Stall*
    (unbounded TTFT where a provider accepts the connection but queues
    execution, e.g. Cloudflare median 124.8s–171.3s, max 320s / 5.3 min when
    DeepInfra fails over) from *Decode Throttling* (collapse in output tok/s
    under heavy context, e.g. DeepInfra dropping from normal ~120 tok/s to
    median 58.9 tok/s, down to 16.1 tok/s at 174k context due to KV memory
    bandwidth contention).
  - **Endpoint Health & Uptime:** Live endpoint availability (e.g. DeepInfra at
    ~74.8% uptime during degradation vs GMICloud at 99.92%), surfacing failover
    cascades immediately.
  - **Failover Route Recommendations:** Highlights healthy routing
    alternatives (e.g. GMICloud dedicated H100 SXM clusters at 40% promo,
    flat 24/7 pricing, and sustained ~85–90 tok/s) and warns against known queue
    traps (Cloudflare unbounded queueing) or peak pricing traps (DeepSeek Direct).
- **Data:** `performance --section ttft` and `performance --section speed` per
  endpoint; generation provider sequence logs; endpoint health status and
  error/timeout rates.
- **Acceptance:** Owner can immediately see whether a stall is queue-induced or
  decode-limited, identify the degrading endpoint, and see if failover is stuck
  in a tail-latency trap.

### S12. Are we actually coming out ahead per token all-in? (Counterfactuals & Schedule Traps)

- **Trigger:** Evaluating a model upgrade or provider migration (e.g.,
  `deepseek-v4.1-flash` `0910` StreamLake → `1017` DeepInfra/GMICloud): "All-in,
  with cache hit rate and token distribution factored in, are we saving money
  per token, and are we walking into peak schedule traps?"
- **30-second answer:** Apples-to-apples counterfactual ledger on Models surface
  and CLI:
  - **Normalized Cross-Workload Pricing:** Re-evaluates baseline workload on
    candidate rate card, and candidate workload on baseline rate card at
    parity cache rates. At settled 98.14% cache hit: old workload on DeepInfra
    `1017` is **28.32% cheaper** ($0.006242/Mtok vs $0.008708/Mtok on StreamLake);
    new workload on DeepInfra is **16.26% cheaper** ($0.007292/Mtok vs
    $0.008708/Mtok); active token blended cost dropped **58.6%** ($0.3734 →
    $0.1547/Mtok); and per-turn spend dropped **~50%** ($0.0015 → $0.0007) due
    to `1017` generating ~27% shorter outputs for equivalent tasks.
  - **Peak Schedule Trap Exposure:** Detection and warnings for providers with
    peak/off-peak surcharges (e.g. DeepSeek Direct 2× surcharge for 35 hrs/wk:
    01:00–04:00 & 06:00–10:00 UTC Mon–Fri) vs flat 24/7 promo tiers (DeepInfra
    51% promo, GMICloud 40% promo).
- **Data:** Counterfactual reprice engine (`compare` extension); schedule-aware
  rate card validator cross-referenced against generation timestamps.
- **Acceptance:** Owner can cite all-in blended $/Mtok under both workloads at
  matched cache rates, see the active-vs-cached token rate reduction, and verify
  zero exposure to peak-schedule surcharges.

### S13. Why did context compaction take 10 minutes, and why did a cached session suddenly cold-prefill? (KV-Cache Invalidation Traps)

- **Trigger:** Context compaction stalls interactive work (e.g. 10–11 minutes on
  a 540k+ token session in `dotfiles`), or a long session abruptly records a
  massive uncached prefill spike.
- **30-second answer:** Compaction anomaly card in Session drill and Cache events:
  - **Prefix Cache Invalidation Diagnostic:** Detects when an in-band
    conversation history is reformatted out-of-band by a compaction engine (e.g.
    Pi replacing the system prompt with `SUMMARIZATION_SYSTEM_PROMPT` and
    packing conversation turns into a single markdown string `# Conversation\n...`),
    destroying KV-cache prefix alignment from token #0.
  - **Cold Prefill & Latency Impact:** Quantifies the resulting cold-prefill
    volume (e.g. 540k cold prefill + massive reasoning decode) and latency cost
    vs Turn N+1 warm continuation.
- **Data:** Session request timeline showing context-swollen turn with
  `cached_tokens = 0` despite identical preceding message history; prompt
  template transition flag.
- **Acceptance:** Owner can identify that latency was caused by KV-cache prefix
  invalidation during compaction, rather than network stalls or provider
  inference throttling.

### S14. Did quota actually reset, or was it a phantom flip? (Quota State Continuity & Unreset Resilience)

- **Trigger:** A coding agent or subscription provider (e.g. Antigravity, Claude,
  Codex) reports 0% quota usage or an early reset date, and the owner wonders if
  the window truly rolled over.
- **30-second answer:** Quota continuity sentinel in CLI doctor and Brief alert:
  - **Upstream Flap & Unreset Detection:** Tracks upstream quota reporting
    anomalies, identifying "phantom early resets" and upstream "unresets" (e.g.
    Antigravity on 2026-10-23 reporting 0% weekly usage and an Oct 30 deadline at
    16:38 UTC, then unresetting 3 minutes later at 16:41 UTC back to 95% weekly
    and an Oct 24 deadline).
  - **Confirmation Hysteresis:** Distinguishes authoritative window boundaries
    from transient API dropouts; logs state flaps with hysteresis before
    recording permanent edge transitions.
- **Data:** `quota_edges.jsonl` with rollback/unreset sentinel; multi-pool API
  polling variance logging.
- **Acceptance:** Owner/agent can see whether a reported 0% window is an
  authoritative billing boundary or a transient API artifact, preventing
  premature workload dispatch into exhausted pools.

## 3. Proposed surfaces (story → surface, exactly one primary each)

Nine tabs become five story surfaces plus one operator drawer. The global
range/tag/project-scope controls sit above all of them (Principle 4).

| Surface | Stories | Absorbs from today | Primary answer type |
|---|---|---|---|
| **Brief** (default landing) | S1 recent window, S10 trust, S11 queue stall alert, S14 quota unreset alert | Explore Insights, Breakdown anomalies | events list |
| **Projects** | S2 top projects, S6 (per-project coordination) | Explore breakdown, Sessions repo table | ranking table |
| **Models** | S3 mix, S4 efficiency, S8 provider-choice/pricing, S11 decode contention, S12 counterfactuals & schedule traps | Performance speed/context/ttft + providers (choice), Calibration economics | share trend + per-model ledger |
| **Coordination** | S6 generic rollups, S7 drill-in (entry) | Sessions coordinator/worker cards (rebuilt on real role/ancestry data) | rollup + per-run distribution |
| **Cache** | S5 cache + impact, S8 flapping, S11 failover traps, S13 compaction prefix breaks | Performance providers/matrix (flapping), Cache Lifetimes | trend + events list |
| *(none — CLI/doctor)* | measurement debugging, S14 quota continuity & unreset sentinel | Quota, Edges, Calibration, Sources/doctor leave the web UI (PF ruling) | internal CLI commands |

S9 (two-period comparison) maps to no surface by design: URL state + two
tabs + tags cover it. There is no quota surface (S8 ruling), no whale
surface (S6 ruling), and no operator drawer (PF ruling): the web UI is
five story surfaces, and measurement debugging is CLI/doctor only.

Session detail (S7, S11 request vitals, S13 compaction cold prefill) is a shared drill target from every surface, not a tab.

**Cuts and demotions** (extraneous today, per audit): Explore/Breakdown/
Sessions triple overlap collapses into Projects + Brief with one canonical
shadow-cost total; cache hit % gets one definition, shown in one place as a
trend (other surfaces link to it rather than restating it with a different
denominator); Quota/Edges/Calibration/Sources demote into Operator — kept,
because the measurement sometimes *is* the question, but no longer four of
nine top-level tabs; jargon banners are replaced by per-panel provenance
lines (Principle 3); the hardcoded "Nominal TTL 5.0m" and unexplained
"Units" labels go away or get defined inline.

**Borrowed from AgentsView:** clickable peak-concurrency card → session list
(S1/S6); total-vs-uncached input split (S5); Absolute/Percent toggle (S3);
top-sessions-by-cost list, as *shadow* cost (S1/S4); URL-persisted shared
range/filters and CLI/JSON parity per view (Principles 4 and 6 —
tokenbadger's CLI already computes most of these; the UI should consume the
same numbers). Its pairwise period comparison is *not* borrowed (S9 ruling:
two tabs suffice).

**Not borrowed:** 0–100 health grade and heuristic "generated insights"
(false-precision risk against our nonadditivity rules); semantic
search/recall over transcripts; 60-format ingest ambitions; catalog-price
estimates presented as actuals.

**Honesty invariants on every surface** (from the data inventory; violating
any of these is a bug, not a style choice): timing grains never pooled and
always named; differently-tagged routing regimes never blended into one
stability number; SDK and transcript evidence never summed; unknown ≠ zero;
provider switches are a day-precision lower bound (lead with
sessions-with->1-provider); requested settings are not server-applied
parity; partial (exit-2) evidence labeled partial; no keys, home paths,
prompt or response bodies anywhere in the UI.

## 4. Open questions for the owner

These are the decisions the stories could not settle from evidence. Per
owner request (2026-10-21) they are grouped under **ruling principles**:
the owner rules on the six principles, and every numbered question below
(plus the per-item questions in R0–R6) is then answered by applying them.
Leans are the design lead's recommendations, marked as such.

- **PA — Reversible decisions never block implementation** *(owner
  ruling 2026-10-21)*. If a decision lets implementation move forward
  and can be revisited later without painting us into a corner — data
  model, wire format, stored history — decide it now, record it as
  provisional, and tee up the discussion for later. Only irreversible
  or corner-painting choices wait for a ruling. Applied to evidence:
  a partial/candidate answer ships labeled rather than gating on new
  instrumentation. Settles: Q6 (two-tier cache impact now;
  session-keyed route log later), Q3 (coordination = cost/shape now;
  outcome signal is a future project outside this UI), R2 concurrency
  source conflicts (label the winning source, don't block on resolving),
  R2 cache-drop threshold (fixed >2pts now, revisit with data).
- **PB — History is append-only; agents annotate, the owner overrides**
  *(owner ruling 2026-10-21)*. Named history (tags) is append-only data
  written via CLI/API, mostly by agents. Corrections and removals are
  new records (supersede/tombstone), so current display can change
  freely while the full history stays debuggable; storage size is not a
  concern at this scale. JSONL in the durable dir beside the quota logs.
  Settles: Q2 fully (R0/R3/R4 tag questions).
- **PC — The web UI shows metadata and vitals, never content** *(owner
  ruling 2026-10-21, for v1)*. No prompts, responses, or transcript
  text from any repository in this UI; repository names and hashed
  session/run keys are fine. Content (AgentsView-style archive/search/
  drill-to-transcript) is an explicit stage-two candidate: session keys
  are kept stable so a later content layer can link in without
  re-identifying anything. Settles: Q4 (session detail = vitals only).
- **PD — Shared design decisions live in a design system, not in
  implementations** *(owner ruling 2026-10-21)*. Decisions about design
  elements, conventions, thresholds, and defaults are made at the global
  application level, from a design brief specified at a higher level —
  never decided ad hoc while implementing a surface. Anything common to
  multiple surfaces is factored out into its own design first (that is
  R0's job: shared chrome, constants, and components are designed
  artifacts, and surfaces implement against them). The failure this
  prevents is already in the current UI: four tabs each computed a
  slightly different total, and cache hit % meant four different things,
  because each surface made its own local choices. Where a label could
  follow tokens or money, it follows the host surface's primary ranking
  metric — as specified in the design system.
  What it concretely settles:
  - "Small session" is one global constant (proposed 1k output tokens):
    the waste ranking (Models) and the cold-heavy ranking (Cache) use
    the same floor, so a session can't be noise on one surface and a
    finding on another (R3 Q1, R4 Q3).
  - The Models ledger shows *one* timing grain for every model row
    (chosen once, shown in the provenance line), so rows stay
    comparable — instead of each model silently using its best-populated
    grain, which would make the table look precise while comparing
    different measurements (R3 Q2).
  - `dominant_model` on the Projects table means "model with the most
    blended cost", because Projects is a cost ranking — not tokens,
    even though tokens is defensible in isolation (R1 Q2).
  - "Other" in share displays means fixed top-8 everywhere (R1 Q3);
    cost-per-output always divides by recorded output tokens (R3 Q3);
    the Brief's since-last-seen floor is 8h (Q7 remainder); tag bands
    appear only on surfaces that own a trend (Models/Cache), not on
    Projects (R1 Q4).
  The real cost of adopting PD: occasionally a surface displays on a
  sparser grain or a cruder threshold than its data could support. The
  lead judges that cheaper than re-teaching the user each surface's
  private conventions.
- **PE — Numbers explain themselves: hover summarizes, click explores**
  *(owner ruling 2026-10-21, provisional under PA)*. A derived number
  carries a simple hover explanation (what it is; for dollars, the
  actual/shadow split in one line) and a click goes to a calculation
  view where the rollup can be explored: components, rate-card and
  subscription-model versions, inputs beneath. Fine depth/placement
  cannot be judged before seeing it in practice, so v1 builds
  hover+click and adjusts after use. Settles: Q1 remainder (drill depth).
- **PF — Measurement debugging is CLI/doctor only; the web UI is story
  surfaces only** *(owner ruling 2026-10-21, against the lead/R6 lean)*.
  Quota probers, edge logs, calibration regressions, and source doctor
  are not really human-facing web material: they leave the web UI
  entirely and live as internal CLI/doctor commands, not part of the
  public/external surface. Data and diagnostic endpoints stay (agents
  and in-jail investigation against read-only snapshots use them); only
  the web panels go. Legacy redirects and the old `--era` flag expire on
  a fixed schedule (2 releases, then silent) rather than living forever.
  Settles: Q5 (CLI-only; no Operator drawer), R6 legacy window and
  URL-param questions.

### Question index (each maps to a principle above)

1. ~~**Canonical cost.**~~ **Settled 2026-10-21:** one blended dollar
   (actual metered + fully-loaded subscription shadow), identified and
   drillable — see Principle 2 and the Decision Ledger. What remains open
   is only drill-down depth: assumption-level (rate card + utilization
   parameters) from every blended figure, or one level (actual/shadow
   split) with assumptions on a single reference panel?
2. **Tag mechanics.** Tags are now load-bearing (Principle 5): who writes
   them (agent via CLI/API, per ruling), where do they live (a durable
   annotations log alongside quota edges? DB?), and can a tag be edited/
   deleted or is it append-only history? Agent's lean: append-only JSONL,
   agent-written with owner override, because an editable tag silently
   rewrites every historical claim made under it.
3. **Outcome signal.** Coordination cost-and-shape (S6) is all current
   evidence supports. Is a real outcome signal (landed/reverted, review
   findings, rework) worth an instrumentation project *outside this UI*
   later, given agent-side analysis could join it in? (Not a UI decision;
   recorded so S6's limit is a choice, not a surprise.)
4. **Session drill depth.** Vitals only, or transcript content too (the
   AgentsView way)? Content makes S7 far more diagnostic and puts prompt
   text in a web UI, with the privacy posture that implies.
5. **Operator demotion.** With the quota gauge cut (S8 ruling), Operator is
   purely measurement debugging. Does it stay one drawer in this UI, or
   move entirely to CLI/doctor output and leave the web UI story-only?
6. **Cache-impact instrumentation.** S5's second half ("what impacted it")
   cannot be answered causally until the route log carries a session key.
   Ship the two-tier honest version now (trend + labeled candidates), or is
   the session-keyed route log worth prioritizing so the story ships whole?
7. **Brief default scope.** Since-last-seen with an 8h floor, or a fixed
   preset (8h/24h)? Only relevant detail left from the former "last
   night" question after the S1 ruling.

## 5. Roadmap (sequenced slices)

Each item is one shippable slice with its own per-item design (fanned out
from [§6](#6-ui-spec-widgets-controls-filters-states)). Dependencies are hard: an item starts only when what it lists is
landed. Order is chosen so the canonical numbers exist before anything
displays them, and the default landing surface (Brief) is not first — it
depends on the ranking and anomaly machinery beneath it.

### Execution handoff (read this first, executing session)

This roadmap is scoped for a whale/coordinator session to execute end to
end. State as of 2026-10-21:

- **Designed (settled):** stories and principles ([§1](#1-principles-the-stories-forced)–[§2](#2-the-stories)), surfaces ([§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each)), all owner
  questions ruled via PA–PF ([§4](#4-open-questions-for-the-owner)), widget-level UI spec ([§6](#6-ui-spec-widgets-controls-filters-states)), backend/data
  architecture ([§7](#7-backend-architecture-data-derivations-and-flow)), and one per-slice design doc each:
  `docs/design/ui/r0-foundations.md` … `r6-cleanup.md`. Evidence base:
  `docs/research/ux-research-synthesis-2026-10-20.md`.
- **Not designed (the executing session produces these):** implementation
  plans. No per-slice implementation plan exists yet, by owner decision.
  The first task of *each* slice is to write its implementation plan from
  that slice's design doc (grounded in the current tree), then implement
  against it. Do not re-open settled design questions while planning;
  surface conflicts as new PA-judged provisional decisions instead.
- **Per-slice loop:** implementation plan → build (new/changed behavior
  gets tests in the same commit) → verify against the slice's acceptance
  checks in its design doc → one independent review → land. One commit per
  coherent slice outcome; `vantage-check` clean for any doc touched.
- **Entry gate per slice:** listed dependencies landed. **Exit gate:** the
  slice design doc's acceptance checks pass against CLI numbers (same
  window/predicate), and every number the slice puts on screen is
  reproducible via its documented CLI/JSON contract.
- **Guardrails (not re-litigable during execution):** honesty invariants
  ([§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each)); blended cost with labeled components, never $0 for unknown;
  grains never pooled; no built-in eras (tags are data); no
  prompts/responses/transcripts in UI or payloads; no quota gauge, health
  grade, A/B view, whale surface, or operator drawer.
- **First move:** write R0's implementation plan. R0 is the design-system
  slice (PD): global URL state, constants, provenance/freshness and
  number-explanation components, blended-cost implementation, tags store,
  agent contract. Everything else waits on it.

| # | Slice | Delivers | Depends on |
|---|---|---|---|
| R0 | **Foundations:** global state + canonical numbers + agent contract | URL-persisted range/tag/project/model scope shared by all surfaces; one shadow-cost implementation consumed by UI and CLI/JSON alike; per-panel provenance/freshness component; tags store (append-only, agent-writable via CLI) with read API | — |
| R1 | **Projects** (S2) | Canonical ranked project table; project click scopes all surfaces; kills the Explore/Breakdown/Sessions triple-total | R0 |
| R2 | **Brief** (S1) | Recent-window events list: totals vs trailing median, top projects/sessions, peak-concurrency card, anomaly/new-provider/cache-drop events; since-last-seen preset | R1 (rankings), R0 |
| R3 | **Models** (S3, S4, S8-choice) | Mix share trend (Abs/%), per-model ledger (effective $/Mtok, per-grain speed, cost/output trend), waste ranking, provider-choice share + price consequence, comparison-readiness states in place of numbers | R0; consumes R1 totals |
| R4 | **Cache** (S5, S8-flapping) | Single-denominator hit-rate trend with tag bands, total-vs-uncached split, savings $, flapping events list (two-tier honesty: candidates labeled) | R0 (tags) |
| R5 | **Coordination + session drill** (S6, S7) | Generic coordination rollups (role split, fan-out, retries, outcomes) + agent API parity; bucket→sessions→session-detail drill preserving filter/scroll state | R0; drill targets linked from R2–R4 as they land |
| R6 | **Cleanup** | Old tabs removed; Quota/Edges/Calibration/Sources demoted to Operator drawer (or CLI, per Open Q5); jargon banners deleted in favor of provenance lines; stale labels fixed | R1–R5 (nothing removed until its replacement answers its story) |

Explicitly **not** on the roadmap (rulings, recorded so they are not
re-proposed): quota headroom gauge / burn-rate projection (S8 comment);
built-in eras (S5 comment); whale-specific surface (S6 comment); built
A/B period-comparison view (S9); health grades / heuristic "insights."

**Deferred (stage two / separate projects, do not build in R0–R6):**
transcript/content layer over the stable hashed keys (PC); session-keyed
route logging for causal cache-impact attribution (PA/Q6); coordination
outcome signal instrumentation (PA/Q3). Each needs its own design before
any build.

**Provisional decisions in force (PA — build, then revisit with use):**
PE hover/click depth and placement; cache-drop threshold (>2pts);
concurrency source precedence in Brief v1 (session intervals); the PD
global constants' values (1k floor, top-8, 8h floor) — values may be
tuned in the design system, their single-definition-ness may not.

## 6. UI spec (widgets, controls, filters, states)

Written as the UI designer of record. "Widget" = one bounded element with
one job. Every widget lists its data, its controls, and its
empty/partial/stale behavior, because S10 (trust) lives in those states,
not in the happy path. Per-item designs refine layout; they may not add
widgets that answer no story in [§2](#2-the-stories).

### 6.0 Global chrome (every surface)

| Widget | Type | Behavior |
|---|---|---|
| Range control | preset chips (Since last seen · 8h · 24h · 7d · 30d · Custom…) + datetime pair for Custom | Single source of truth; writes to URL; every surface obeys it; Custom is two fields, never a calendar grid |
| Scope filters | multi-select: Project · Model · Provider · Tag | Empty = all; selections in URL; Project scope selected here is the same object R1's row-click sets |
| Freshness strip | one-line text: "as of HH:MM · coverage 97% · partial" (only terms that apply) | Always visible, never collapsible; stale sources named ("generations log: Oct 13") instead of silently reading as zero |
| Provenance line | per-panel small text: window · tag scope · grain · n | Replaces all glossary banners; no panel ships without one |
| Agent link | per-surface "CLI/JSON" affordance showing the exact command/endpoint reproducing this view | Principle 6 made visible; copyable |
| Shared states | — | Loading = skeleton with panel title retained; empty = "no activity in window" (not zeros); partial = data shown + "partial" in freshness strip; unknown values render "unknown", never 0 |

### 6.1 Brief (default landing) — S1, S10

Layout: single column, newest-first feed. No charts except one sparkline.

| Widget | Shows | Controls / interaction |
|---|---|---|
| Window summary card | Shadow cost, total/output tokens, sessions; Δ vs same-length trailing median (7 windows) | Click cost → Projects scoped to window |
| Top projects (3) | Name, shadow cost, share, dominant model | Row click scopes global Project filter |
| Top sessions (3) | Session (project, model, start), shadow cost, output tokens | Row click → session detail (R5) |
| Peak concurrency card | "9 agents at 14:32" + mini timeline sparkline | Click → session list at that timestamp |
| Events feed | Ranked event rows: anomaly ≥2× median, new provider first-seen, cache hit-rate drop >2pts vs trailing, tag created, provider queue stall (TTFT >60s / failover tail latency, S11), compaction cold-prefill spike (>100k cold tokens following long context, S13), and quota unreset/oscillation event (S14). Each row: time, one-sentence description, deep link to owning surface pre-scoped | If none: single row "Nothing unusual in this window." |

Filters: global only. No Brief-local filters — if it needs filtering, it
belongs on its owning surface.

### 6.2 Projects — S2 (and S6 per-project entry)

| Widget | Shows | Controls |
|---|---|---|
| Ranked table (the canonical totals) | Project · shadow cost · tokens (in/uncached/out) · sessions · share % · Δ vs previous equal window · dominant model | Sort by any column (cost default desc); row click sets global Project scope and stays, with a visible "scoped: X ✕" chip; column set fixed (no column configurator) |
| Share bar | One stacked horizontal bar of cost share, top 8 + Other | Hover = exact %; click segment = row click |

Empty state: "No project activity in window." Projects with unknown cost
(null rate card) sort by tokens and show "cost unknown" — never $0.

### 6.3 Models — S3, S4, S8 (provider choice), S11 (degradation), S12 (counterfactuals)

| Widget | Shows | Controls |
|---|---|---|
| Mix trend | Stacked share over time (bucket = hour <48h, else day) | Absolute/Percent toggle; legend click toggles a model; global Project scope applies |
| Model ledger table | Per model: share of tokens / shadow cost / sessions (three columns, divergence is the point), effective $/Mtok, output tok/s p50·p90 **with grain named per row-group**, cost-per-output trend sparkline, and counterfactual reprice toggle (evaluates current workload at candidate rate cards under settled parity cache rates, S12) | Grain selector where >1 grain exists (default: most-populated; grains never merged in one row); counterfactual candidate card picker; sort by any column |
| Waste ranking | Top sessions by shadow cost per output token (min-output floor to avoid divide-by-tiny noise) | Row → session detail; caption states cache-write volume is not waste and is excluded by construction |
| Provider choice & health panel | Provider share of generations + shadow-cost consequence of that choice; endpoint health and degradation breakdown (separating TTFT queue stalls from decode rate collapse under context, S11); peak schedule trap badges for 35h/wk windowed surcharges (S12); tag bands marking routing regimes | Click provider → sets global Provider filter; toggle health metrics |
| Readiness slot | Where S4 head-to-head is not claimable: text naming the missing field (thinking unknown n=…, unmatched cohorts) in place of a number | Links `compare` CLI via Agent link |

### 6.4 Cache — S5, S8 (flapping), S11 (failover traps), S13 (compaction prefix breaks)

| Widget | Shows | Controls |
|---|---|---|
| Hit-rate trend | One line, one stated denominator (cached ÷ total input incl. cached), bucketed as 6.3; tag bands as shaded regions with tag name on hover | Tag click scopes panel to that tag's range; no smoothing toggle (honest buckets only) |
| Total-vs-uncached split | Stacked bars: uncached vs cached input per bucket | Same bucketing; shares axis with trend |
| Savings card | Cached tokens × rate delta = shadow $ saved in window | Caption names the rate card version; unknown-rate models excluded and counted ("excl. 2 models, rate unknown") |
| Flapping & failure events | Sessions-with->1-provider (count + list), switch lower bound (labeled), new-provider first-seen, cold-heavy sessions, failover queue traps (e.g. Cloudflare tail latency cascades, S11), and compaction prefix-break events (out-of-band prompt reformatting causing cold prefill, S13) | Each row links to session detail; header states day-precision caveat in one line |
| Candidates note | Tier-2 honesty text: impact rows are correlation candidates until session-keyed route logging exists (Open Q6) | Static; removed only when the join exists |

SDK input-convention differences are labeled on the affected rows, not in
a banner.

### 6.5 Coordination + session detail — S6, S7, S11 (request vitals), S13 (compaction)

| Widget | Shows | Controls |
|---|---|---|
| Rollup strip | Runs, agents/run (median, p90), peak concurrency, coordinator-vs-worker token split %, retry rate, outcome mix (ok/error/abandoned) | Global filters apply; per-project table below sorts by coordination share |
| Per-run table | Run: project, started, agents, tokens, shadow cost, retries, outcome | Row expands in place to lane rows (agent, model, tokens, cost, outcome) — no modal |
| Session detail (shared drill target) | Header: project, model(s), window, tokens by type, cache split, shadow cost; request timeline with per-request vitals (TTFT queue wait vs decode rate decomposition, S11; compaction cold-prefill warning where `cached_tokens == 0` on context-swollen turns, S13); lane tree for workflow sessions | Arrives from any surface with filter state preserved; browser Back restores the exact prior view incl. scroll; vitals only — no transcript content pending Open Q4 |

No quality/effectiveness score anywhere on this surface (S6 ruling).

### 6.6 Measurement debugging — CLI/doctor only (no web surface)

Per PF ruling there is no operator drawer. Quota prober/edge detail,
calibration regressions, quota continuity & unreset sentinel (`tokenbadger doctor quota-continuity`,
tracking upstream transient 0% reports and enforcing confirmation hysteresis before edge commit, S14),
and source catalog/doctor are internal CLI commands (data and diagnostic endpoints retained for agents
and in-jail use). Rule: nothing CLI-only may be required to answer any [§2](#2-the-stories) story;
if a measurement ever becomes story-relevant, it is promoted to a surface
by a new design decision. Derived numbers across all surfaces follow PE:
hover = one-line explanation, click = calculation/rollup exploration view.

## Decision Ledger

| ID | Date | Decision | Governs |
|---|---|---|---|
| 72350c72 | 2026-10-20 | No special "last night"/morning feature; Brief is a generic recent-window view (since-last-seen/8h/24h presets). | S1, [§6.1](#61-brief-default-landing--s1-s10) |
| 51cdf2c1 | 2026-10-20 | No built-in eras; named date-range **tags** (agent-written via CLI/API) are the generic mechanism; owner's eras become owner's tags. | Principle 5, S5, S8 |
| 774180ba | 2026-10-20 | No whale-specific surface; generic coordination stats in UI + first-class agent access (CLI/JSON parity); whale analysis is agent work. | Principle 6, S6, [§6.5](#65-coordination--session-detail--s6-s7) |
| ee69a9cb | 2026-10-20 | No quota-wall gauge or burn-rate projection in this UI (served better elsewhere; pace unpredictable); quota detail is CLI/doctor debugging only (PF). | S8 preamble, [§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each), [§6.6](#66-measurement-debugging--clidoctor-only-no-web-surface) |
| f624950c | 2026-10-20 | Provider stability splits by motive: flapping lives on Cache (cache harm), majority choice lives on Models (pricing). No standalone pinning surface. | S8, [§6.3](#63-models--s3-s4-s8-provider-choice), [§6.4](#64-cache--s5-s8-flapping) |
| 2ebea7a9 | 2026-10-20 | No built A/B period-comparison view; URL state + two tabs + tags cover it; rigorous comparison stays in `compare` CLI. | S9, [§3](#3-proposed-surfaces-story--surface-exactly-one-primary-each) |
| (owner, in session) | 2026-10-21 | Two-layer design at matched levels: a backend/data architecture (derivations are table stakes, designed explicitly) and a UI that plugs into it. Neither layer invents the other's contracts. Design loop: designer agents draft, the lead reads and corrects, designers revise (input is cheaper than output; no read-and-rewrite by the lead). | [§7](#7-backend-architecture-data-derivations-and-flow) |
| (owner, in session) | 2026-10-21 | Canonical cost = one blended dollar: actual metered dollars combined with fully-loaded subscription shadow dollars (full-utilization model); always identified as blended, always drillable into components. | Principle 2, [§7.2](#72-derivation-catalog-one-definition-per-number) |
| (owner, in session) | 2026-10-21 | PA (reversibility): a decision that lets implementation proceed and paints no corner (data model, wire format, stored history) is made immediately as provisional and revisited later; only irreversible choices block. | [§4](#4-open-questions-for-the-owner) PA |
| (owner, in session) | 2026-10-21 | PB (append-only history): tags are append-only with supersede/tombstone records; display derives from current state, full history retained for debugging. | [§4](#4-open-questions-for-the-owner) PB |
| (owner, in session) | 2026-10-21 | PC (no content in v1): no prompts/responses/transcripts in the web UI; repository names and hashed keys allowed; content layer is a stage-two candidate enabled by stable keys. | [§4](#4-open-questions-for-the-owner) PC |
| (owner, in session) | 2026-10-21 | PD (design system first): shared elements/conventions/thresholds decided at global level from a higher-level design brief, factored into their own designs (R0) before surfaces implement; no ad hoc per-surface decisions during implementation. | [§4](#4-open-questions-for-the-owner) PD |
| (owner, in session) | 2026-10-21 | PE (provisional under PA): derived numbers carry a one-line hover explanation; click opens a calculation/rollup exploration view; depth adjusted after seeing it in use. | [§4](#4-open-questions-for-the-owner) PE |
| (owner, in session) | 2026-10-21 | PF (CLI-doctor only): measurement debugging (quota/edges/calibration/doctor) leaves the web UI for internal CLI commands; no Operator drawer; data/endpoints retained. Overrules the R6 drawer recommendation. | [§4](#4-open-questions-for-the-owner) PF, [§6.6](#66-measurement-debugging--clidoctor-only-no-web-surface) |
| (owner, in session) | 2026-10-24 | Counterfactual reprice normalization must evaluate cross-workload pricing at settled parity cache hit rates, isolating active token savings from cache effects. | S12, [§6.3](#63-models--s3-s4-s8-provider-choice-s11-degradation-s12-counterfactuals), [§7.2](#72-derivation-catalog-one-definition-per-number) |
| (owner, in session) | 2026-10-24 | Queue stalls (unbounded TTFT >60s) must be reported separately from provider decode throughput, exposing failover tail-latency traps (e.g. Cloudflare). | S11, [§6.3](#63-models--s3-s4-s8-provider-choice-s11-degradation-s12-counterfactuals), [§6.4](#64-cache--s5-s8-flapping-s11-failover-traps-s13-compaction-prefix-breaks) |
| (owner, in session) | 2026-10-24 | Compaction cold-prefill spikes (caused by out-of-band prompt reformatting) must be classified as architectural prefix breaks rather than provider cache invalidation. | S13, [§6.4](#64-cache--s5-s8-flapping-s11-failover-traps-s13-compaction-prefix-breaks), [§6.5](#65-coordination--session-detail--s6-s7-s11-request-vitals-s13-compaction) |
| (owner, in session) | 2026-10-24 | Quota state logging must enforce confirmation hysteresis before committing permanent resets, resilient against upstream transient 0% reports and unresets. | S14, [§6.6](#66-measurement-debugging--clidoctor-only-no-web-surface), [§7.2](#72-derivation-catalog-one-definition-per-number) |

## 7. Backend architecture: data derivations and flow

The UI in [§6](#6-ui-spec-widgets-controls-filters-states) is one consumer
of this layer; the CLI/JSON agent contract is the other, equal consumer
(Principle 6). **Layering rule:** every number has exactly one derivation,
owned here; widgets and CLI commands render derivations, they never
recompute variants of them. (Today's four cache denominators are what
this rule exists to prevent.)

### 7.1 Pipeline (existing stages, named as architecture)

| Stage | Responsibility | Exists today as |
|---|---|---|
| **Collect** | Discover sources (agent homes, jail-local stores), parse, normalize to request/session observations, pair started/closed, dedupe aliases, never sum nonadditive evidence | `collect` (schema 3), accounting cache |
| **Reprice** | Produce cost components: actual metered $ where billed, subscription shadow $ (fully-loaded/full-utilization) where not; unknown model/rate → null, never 0 | repricer + subscription model, `docs/reference/price-model.md` |
| **Derive** | The canonical derivation catalog ([§7.2](#72-derivation-catalog-one-definition-per-number)): buckets, shares, effective rates, per-grain speed, cache trend/savings, coordination rollups, brief events | `compare`, `performance`, report assembly — to be unified behind one derivation layer in R0 |
| **Annotate** | Tags (named date ranges) written by agents via CLI, read by Derive (tag scoping/bands); append-only per Open Q2 lean | new in R0 |
| **Serve** | One JSON envelope per derivation set, consumed identically by web handlers and CLI commands; coverage/warnings ride in the envelope, never side-channel | `/api/v1/*` + CLI subcommands |

Data flows one way: Collect → Reprice → Derive → Serve. Annotate feeds
Derive only. Serve never reaches back into raw sources; if a widget needs
a number Derive doesn't produce, the derivation is added to the catalog —
the widget does not grow a query.

### 7.2 Derivation catalog (one definition per number)

Each entry: definition, inputs, and the consumers allowed to display it.
Per-item designs (R0–R6) refine parameters; they may not redefine.

| Derivation | Definition (canonical) | Inputs | Displayed by |
|---|---|---|---|
| Blended cost | actual metered $ (e.g. OpenRouter) + subscription shadow $ (fully-loaded, full-utilization model); components always separable; null when rate/model unknown | observations + rate cards + subscription/utilization model | every $-bearing widget; labeled blended, drills to components |
| Project ranking | shadow cost + token split (in/uncached/out) + sessions, grouped by repo, window-scoped | request summaries | Projects table (canonical totals), Brief top-3 |
| Model mix share | per-model share of tokens / shadow cost / sessions per bucket (hour <48h, else day) | day×repo×model×provider buckets | Models trend + ledger |
| Effective $/Mtok | cache-adjusted shadow cost per million total tokens, per model | compare ledger | Models ledger |
| Speed (per grain) | completion tok/s p50/p90 within ONE named grain (sdk / tokstats / legacy_tokrate / core / or-upstream); grains never pooled | performance sections | Models ledger, session vitals |
| Cache hit rate | cached ÷ total input **including** cached (the one denominator); SDK input-convention differences labeled per source row | cached_tokens + input by source | Cache trend only — other surfaces link, never restate |
| Cache savings | cached tokens × (uncached − cached rate) at pinned card; unknown-rate models excluded and counted | reprice | Cache savings card |
| Flapping | sessions-with->1-provider (lead); switches as labeled day-precision lower bound | generations log | Cache events |
| Provider choice | provider share of generations/tokens + shadow-cost consequence | generations + reprice | Models provider panel |
| Coordination rollups | coordinator/worker token split, agents-per-run median+p90, retry rate (retries distinct, replay excluded), outcome mix from paired observations, per-run/lane shadow cost | workflow_agents + paired sdk_observations + ancestry — never summed with transcripts | Coordination surface + agent API |
| Brief events | vs trailing same-length median (7 windows): anomalies ≥2×, cache-hit drop, new provider first-seen, tag created; peak concurrency from run/session intervals | derivations above | Brief feed + brief JSON |
| Queue stall / TTFT outlier | TTFT > threshold (e.g. Cloudflare median 125s–171s, max 320s) distinguishing queue wait from decode time | performance TTFT sections, request vitals | Brief events, Cache flapping/events, Session detail |
| Decode bandwidth degradation | output tok/s collapse correlated with prompt context depth (e.g. DeepInfra 174k context memory bandwidth contention) | performance speed sections, tokStats | Models ledger, Session detail |
| Counterfactual reprice | cross-workload re-pricing (Workload A on Rate Card B at parity cache hit rate, factoring active vs cached token rates) | request summaries + candidate rate cards + cache hit rates | Models ledger, `compare` CLI |
| Peak schedule exposure | surcharge detection for schedule-windowed providers (e.g. DeepSeek Direct 35h/wk 2× peak trap: 01:00–04:00 & 06:00–10:00 UTC Mon–Fri) | generation timestamps + rate card schedule rules | Models provider panel, Brief warnings |
| Compaction prefix break | sudden `cached_tokens == 0` on context compaction boundary with prompt template alteration (e.g. Pi `SUMMARIZATION_SYSTEM_PROMPT` reformatting) | session request series + cached/uncached token split | Cache events, Session detail |
| Quota oscillation sentinel | detection of quota rollback or reset-time reversion within confirmation hysteresis window (e.g. Antigravity phantom reset/unreset) | quota edges + plan polling telemetry | Brief alerts, CLI doctor quota-continuity |

### 7.3 Serving contract (what UI and agents both consume)

- **Envelope:** every response carries `as_of`, `coverage`, `warnings`,
  `limited`/`matched` where applicable, the scope it was computed under
  (window, project/model/provider filters, tag), and per-series `grain`
  and `n`. The freshness strip and provenance lines in the UI are
  renderings of envelope fields — if it isn't in the envelope, the UI
  cannot claim it.
- **Unknown is a value:** null with a reason (`rate_unknown`,
  `thinking_unknown`, `usage_unknown`), distinct from 0 at the schema
  level, so neither consumer can silently coerce it.
- **Partial is a value:** exit-2 (partial) evidence is served flagged
  `partial`, with the gap named; consumers display it as partial rather
  than dropping or completing it.
- **Parity rule:** for each surface there is a CLI command emitting the
  same envelope; the web handler and the CLI call the same Derive
  functions. A UI-only number is a bug; a CLI-only number is fine
  (Operator-grade detail need not surface).
- **No secrets, ever:** envelopes contain opaque hashed keys only — no
  home paths, session raw IDs, prompt/response bodies, or credentials,
  matching existing collector privacy discipline.

### 7.4 Freshness and caching

Collect is incremental via the existing file-stat-invalidated accounting
cache; Derive runs per request over collected windows (bounded by the
global window scope) rather than maintaining a second materialized store,
until measurement says otherwise. Live logs are not an atomic snapshot:
every envelope's `as_of` is the collection instant, late completions may
postdate it, and stale mounted logs are named in `warnings` instead of
reading as zero. `--revalidate`-style forced reparse remains an explicit
operator/agent action, not a UI side effect.
