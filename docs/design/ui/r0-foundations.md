# R0 Foundations — global state, canonical numbers, agent contract

Status: design for roadmap slice R0 ([`docs/reference/web-experienced-user.md`](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)).
R0 ships **no user surface**: no Brief, no Projects table, no charts. It ships
the foundations every later slice builds on: shared global state, one
shadow-cost implementation, a provenance/freshness component, a tags
mechanism, and the agent (CLI/JSON) contract. Built-in eras are explicitly
out of scope (parent Decision `51cdf2c1`).

Grounding: parent doc [`docs/reference/web-experienced-user.md`](../../reference/web-experienced-user.md) ([Principles](../../reference/web-experienced-user.md#principles-and-honesty-invariants),
[global chrome & constants](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants), [settled rulings](../../reference/web-experienced-user.md#settled-rulings-and-provenance), honesty invariants);
`docs/research/ux-research-synthesis-2026-10-20.md` [§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question) (data reality);
`docs/reference/price-model.md` (repricer, null-never-zero, blended cost);
existing surfaces `cmd/tokenbadger/explore.go` (query params + snapshot),
`cmd/tokenbadger/collect.go` / `requests.go` (coverage/warnings/limited
envelope), `cmd/tokenbadger/performance_web.go` + `performance.go`
(per-grain endpoints), `cmd/tokenbadger/web.go` (route patterns),
`cmd/tokenbadger/web/static/index.html:27-62,110-135` + `url_state.js:12-26`
(current tabs, hidden coverage, partial URL state).


**Design-system framing (PD).** R0 is the design-system slice: shared chrome, constants, and components are designed artifacts decided in R0's design brief. Surfaces (R1+) implement against them and may not re-decide them during implementation. Where a label could follow tokens or money, it follows the host surface's primary ranking metric, as specified here.

### Constants table (global, set once in R0)

| Constant | Value | Applies to |
|---|---|---|
| Min-output floor | 1k output tokens | waste ranking (Models), cold-heavy ranking (Cache) — a session can't be noise on one surface and a finding on another |
| Share-display "Other" | fixed top-8 | every share display (Projects share bar, Models mix, provider choice) |
| Brief floor | 8h | since-last-seen floor (Q7 stands until owner rules otherwise) |
| Grain default | single rule: most-populated grain where >1 exists, named in provenance line, never pooled | every per-model ledger row-group (Models ledger shows one grain for every model row so rows stay comparable) |


**Provisional-decision notes (PA).** Format: `> Provisional (PA): <decision> — reversible, recorded <date>; revisit: <trigger>.` Decisions that let implementation move forward and are reversible are decided now, recorded as provisional, and revisited later.

## 1. Goal + non-goals

**Goal.** After R0, any future surface can:

- (a) read the same global range/scope from the URL;
- (b) price any token mix through one version-pinned repricer;
- (c) render one shared provenance/freshness component;
- (d) read agent-written tags;
- (e) expose identical numbers to browsers and agents.
Acceptance is integration-level: R1–R5 consume these without re-deriving
them.

**Non-goals (not in this slice):**

1. No user surface. No Brief feed, no ranking table, no trend chart, no
   anomaly detector. R0 is verifiable via existing tabs plus new API/CLI
   endpoints and the chrome scaffolding only.
2. No built-in eras. The pre/post-2026-10-07T18:12:00Z pinning split
   (`docs/reference/provider-routing-eras.md`) is never hardcoded; it
   arrives as owner data via tags ([§5](#5-tags)).
3. No quota gauge, burn-rate projection, health score, or A/B comparison
   view (parent [non-feature exclusions](../../reference/web-experienced-user.md#principles-and-honesty-invariants) stand).
4. No new timing instrumentation. Grains stay as-collected
   (sdk/tokstats/legacy_tokrate/core/or-upstream); R0 labels them, never
   pools them.
5. Tags mechanism yes ([§5](#5-tags)): store, write path, read API, validation. No tag
   UX beyond the global Tag scope filter and tag bands' data contract.

## 2. Global state spec

### 2.1 URL parameter schema

Single source of truth lives in the URL **hash fragment after the route** (extending the existing
`url_state.js` Explore+Performance pattern to all surfaces), e.g. `#/brief?range=8h&project=a` —
never `?` before the hash. API query params mirror these names 1:1 (`?range=8h&repo=a`;
`project` URL param ↔ `repo` API param is the one renamed pair, see [§6](#6-agent-contract)). All params
optional; absent = default ([§2.3](#23-defaults)).

| Param | Type | Values |
|---|---|---|
| `range` | preset token | `last-seen` \| `8h` \| `24h` \| `7d` \| `30d` \| `custom` |
| `since` | RFC3339 | only meaningful with `range=custom` (start, inclusive) |
| `as_of` | RFC3339 | only with `range=custom` (end, exclusive); also pins "now" for preset evaluation in deep links |
| `project` | multi | comma-separated repo names, e.g. `project=a,b` |
| `model` | multi | comma-separated model aliases, e.g. `model=deepseek-floor,astra` |
| `provider` | multi | comma-separated providers, e.g. `provider=streamlake,together` |
| `tag` | multi | comma-separated tag slugs; scopes the window to the **union** of tagged ranges (see [§2.2](#22-precedence-rules)) |

Multi-select encoding: repeated keys are also accepted
(`project=a&project=b` inside the hash, e.g. `#/brief?project=a&project=b`) and normalized to comma form on write. Empty =
all (no `all` token).

### 2.2 Precedence rules

1. `range=custom` requires both `since` and `as_of`; if either is missing
   or `since >= as_of`, fail closed to `range=24h` with a chrome-level
   notice (never a silent partial aggregate — cf. `explore.go:15` "bad
   values fail closed with 400").
2. `since`/`as_of` outside `custom` are ignored except: `as_of` pins the
   evaluation instant for presets in shared links (reproducible "last 24h
   as of Tue 14:00").
3. `tag` intersects the time window, it does not extend it: effective
   window = (range window) ∩ (union of tag ranges). If the intersection
   is empty, the surface renders the **empty** state ([§7](#7-states-inherited-by-every-surface)), never unscoped
   data.
4. Multiple tags are a union, never blended: where a derivation would emit ONE stability/aggregate
   number spanning multiple tags, it must emit per-tag aggregates instead (provenance naming tags
   alone is not enough). Ranking/total derivations (cost, tokens) may sum across tags with tags
   named ([§4](#4-provenance--freshness-component-spec)). Differently-tagged regimes are never merged into one
   stability number (honesty invariant).
5. Dimension filters (`project`/`model`/`provider`) AND with each other;
   values within one dimension OR. Unknown values (no such repo/model in
   window) yield empty, not error.
6. Every surface obeys global state; no surface-local range/filter except
   R3's grain selector and Abs/% toggle (parent [Models surface](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill)), which are display
   choices, not scope.

### 2.3 Defaults

- Global default `range=24h`. The Brief surface default is `last-seen` (surface-level default;
  the global control still shows it when Brief is active). Parent Open Q7 narrows to floor
  length only (8h floor stands until the owner rules otherwise).
- No dimension or tag scope (all).
- Grain default per surface: most-populated grain where >1 exists (parent
  [design-system constants](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)); never pooled.

### 2.4 Deep-link / two-tab behavior

- Full global state serializes into the URL hash on every change (replace
  history on slider/typing, push on preset/scope commits), so copy-URL,
  Back/Forward, and two-tabs-side-by-side reproduce exactly (parent S9:
  comparison = two tabs + tags, no A/B view).
- Row-click scope (e.g. R1 project row) writes `project=X` to the URL and
  renders a visible `scoped: X ✕` chip; ✕ clears the param.
- Session drill links carry a return pointer (hash snapshot) so Back
  restores exact prior view including scroll (parent [Session detail](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill)).

### 2.5 Since-last-seen storage

- `last-seen` = one timestamp per browser, stored in `localStorage` key
  `tb.lastSeen` (no server state, no account).
- Resolve the preset from the stored value BEFORE updating it. Update the stored value on
  page visibility-hidden and on unload only — never on load before resolution. The preset
  evaluates `since = max(lastSeen, now − 7d)` (7-day cap prevents an
  unbounded first-visit window), `as_of = now`.
- First visit (no stored value): `last-seen` degrades to `8h` with the
  notice "no previous visit recorded — showing last 8h".
- Never sent to the server: the client resolves `last-seen` to concrete
  `since`/`as_of` before calling the API (keeps server stateless, keeps
  deep links reproducible via pinned `as_of`).

## 3. Canonical blended-cost contract

**Definition (owner ruling 2026-10-21).** The canonical dollar is
**blended**: `actual_usd` (real metered dollars, e.g. OpenRouter) +
`shadow_usd` (subscription usage priced by the fully-loaded,
full-utilization subscription model in `docs/reference/price-model.md` —
*not* repriced as if metered). Every priced response carries all three
components `{actual_usd, shadow_usd, blended_usd}` plus assumption
versions (rate-card version for metered components; subscription-model
version for shadow). The UI displays blended, labeled, and drills to
components. Pinned starting cards for metered pricing: StreamLake floor
($0.150 uncached input / $0.003 cached / $0.600 output) and Kilo
($0.30 / $1.20 / $0.006) per synthesis [§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question)(a);
card versions live in `docs/reference/rate-cards.md`. This section
implements the parent derivation catalog ([`web-experienced-user.md`](../../reference/web-experienced-user.md#backend-derivation-pipeline-and-catalog));
it does not redefine it.

**Unknown = null.** Unavailable token fields or unmatched models/rates
price to **null, never 0**. Subscription usage prices to *shadow*, not
null ([price-model](../../reference/price-model.md#principles-and-invariants);
synthesis [§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question)(a)). Aggregates skip nulls and count them
(`cost_unknown_n`, `cost_unknown_models[]`); a fully-unknown total renders
"cost unknown" ([§7](#7-states-inherited-by-every-surface)). SDK and transcript evidence are never summed into one
total (honesty invariant).

**One implementation.** A single Go package (new `internal/pricing`,
wrapping the existing repricer logic; CLI `compare`'s effective-$/Mtok
ledger at `compare.go` and Explore's cost toggle converge onto it) is
consumed by both web and CLI/JSON. No parallel JS repricer: the browser
displays server-computed blended cost (with components) only.

**API shapes (extend `/api/v1/*`, no parallel stack):**

- `GET /api/v1/costs/price?since=&as_of=&repo=&model=&provider=&tag=&card_version=`
  → priced rollup (window totals, per-project/model rows, card version,
  unknown counts) inside the standard envelope ([§6](#6-agent-contract)).
- `GET /api/v1/explore/breakdown` (and siblings in `explore.go`) gain
  `tag=` and `card_version=` params and a `cost{actual,shadow,blended}` +
  `cost_null` per bucket, computed by the same package.
- CLI: `tokenbadger report --show-cost --card-version <ver>`
  and `tokenbadger compare --format json` emit the identical fields;
  Agent-link ([serving contract](../../reference/web-experienced-user.md#serving-contract-tags-store-and-clijson-parity)) shows the exact CLI/endpoint per surface.
- `card_version` omitted = current pinned default, always echoed back in
  the response so any dollar figure is traceable to its card.

## 4. Provenance / freshness component spec

One shared component (server partial + JS renderer), mandatory on every
panel — no panel ships without it (parent [global chrome](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)). Two lines:

**Freshness strip** (chrome-level, always visible, never collapsible;
replaces today's `display:none` coverage at `index.html:167-171`):

- Fields: `as_of` (HH:MM local + date), `coverage_pct`, `partial?`,
  per-source staleness notes.
- Rendering: `as of 14:32 · coverage 97%` + only applicable extras:
  `· partial` (exit-2 evidence retained, never silent), `· generations
  log: Oct 13 (stale)` — stale sources named, never reading as zero
  (Principle 7; synthesis [§3](../../research/ux-research-synthesis-2026-10-20.md#3-data-reality-per-question)(h): read-only mount quota-live /
  generations-stale).


**Number-explanation contract (PE, provisional under PA).** Every derived number carries: hover = one-line explanation including the actual/shadow split for dollars; click = calculation/rollup exploration view. Supporting payload fields: `components` (actual/shadow/total + rate-card and subscription-model versions), `inputs` link (query/params reproducing the rollup). Fine depth/placement is provisional — v1 builds hover+click and adjusts after use.

**Provenance line** (per panel, small text):

- Fields: `window` (e.g. `last 24h` or `custom Jun 3 00:00–Jun 4 00:00`),
  `tag scope` (tag slugs or `all time in window`), `grain` (named single
  grain, e.g. `client-observed completion (sdk)`), `n` (requests/sessions
  with denominator, e.g. `n=3,204 sessions`), `card` (rate-card version
  wherever $ appears), `era note` only as tag reference
  (e.g. `within tag streamlake-pinned`).
- Rendering rules: one line, abbreviations with `title` tooltips; grain
  always named; differently-tagged regimes listed, never blended; missing
  `n` (uncollectible join) renders the readiness text instead of a number.

## 5. Tags

**Data model (append-only, settled per PB).** JSONL log
`<durable>/tag_annotations.jsonl`, one record per line:

```json
{"slug":"streamlake-pinned","label":"Pinned to StreamLake","since":"2026-10-07T18:12:00Z","until":null,"notes":"floor prioritized list; ERA2","created_by":"owner","created_at":"2026-10-22T...Z","supersedes":null}
```

`until=null` = open-ended. Edits/deletes forbidden (agent lean per parent
Open Q2): corrections are new records with `supersedes: <slug>`; history
under a tag never silently rewrites. Slugs `[a-z0-9-]{1,64}`, unique;
`since < until` enforced; overlapping tags allowed (union semantics, [§2.2](#22-precedence-rules)).

**Writer = agent via CLI (exact command sketch):**

```bash
tokenbadger tags add --slug streamlake-pinned --label "Pinned to StreamLake" \
  --since 2026-10-07T18:12:00Z [--until ...] --notes "..." [--supersedes old-slug]
tokenbadger tags list --format json
```

`tags add` validates, appends, and prints the record; owner override is
`--created-by owner`. No tag creation UI in R0 (display + filter only).

**Read API.** `GET /api/v1/tags` → `{"tags":[...]}` (full records, same
envelope [§6](#6-agent-contract)). All windowed endpoints accept `tag=` ([§2.1](#21-url-parameter-schema)) resolved
server-side against this log. Tag bands on trends (R4) consume the same
endpoint.

**Validation.** Fail closed: bad slug/range/overlap-with-self → 400 with
named reason; unknown `tag=` on read → 400 (never silent all-data).

**Edit/delete policy (settled per PB).** Append-only JSONL in durable beside quota logs; corrections/removals are new records (supersede/tombstone) — display derives from current state, full history stays debuggable.

**Migration note.** The owner's historical eras (pre/post-pinning split,
quota watcher Era A/B) become tags as data, not code: seed records
(`streamlake-pinned` from 2026-10-07T18:12:00Z; `quota-era-b` from
2026-10-08) written via the same `tags add` path at migration time. No era
literal may appear in UI code or endpoint defaults after R0; the Era2
default in the then-live UI is removed (R6 finished the removal: no shipped
JS carries an era literal, `TestNoEraLiteralInStatic`) and every query is
explicit about window + tag scope.

## 6. Agent contract

**Rule.** Every number on screen is retrievable without scraping: each
surface documents one CLI command and one endpoint reproducing it
(parent Principle 6), shown in the per-surface "CLI/JSON" affordance.

**Endpoint naming.** Extend existing `/api/v1/*` families; no new stack:

- `.../breakdown|buckets|detail|insights` (explore), `/sessions/*`
  (sessions), `/performance/speed|context|ttft|providers|matrix`
  (per-grain), `/costs/price` (new, [§3](#3-canonical-blended-cost-contract)), `/tags` (new, [§5](#5-tags)).
- Query params share [§2.1](#21-url-parameter-schema) vocabulary (`since/as_of/repo/model/provider/
  tag/grain/era`→deprecated in favor of `tag`) plus `format=json` where a
  text default exists.

**CLI naming.** `tokenbadger collect|requests|report|compare|performance|
tags` with `--since/--as-of/--repo/--model/--provider/--tag/--grain/
--format json` mirroring the URL params one-for-one.

**JSON envelope.** Every response carries (extending the existing
`collect.go:73-86` / `requests.go:153-162` coverage pattern to all
endpoints):

```json
{"data":{...},"coverage":[...],"warnings":[...],"matched":0,"limited":false,
 "sdk_limited":false,"as_of":"...","partial":false,"grain":"sdk",
 "rate_card_version":"...","tag_scope":["..."]}
```

`coverage`/`warnings` surface inline (never `display:none`);
exit-2 partials set `partial:true` and stay visible ([§7](#7-states-inherited-by-every-surface)).

## 7. States (inherited by every surface)

| State | Semantics | Render |
|---|---|---|
| Loading | scoped fetch in flight | skeleton with panel title retained |
| Empty | no activity in effective window (incl. empty tag∩window) | `no activity in window` — never zeros |
| Partial | exit-2 evidence, capped scans, capped cohorts | data shown + `partial` in freshness strip + reason in provenance `title` |
| Unknown | null price/thinking/usage (unmatched model, unmeasured capacity, uncollected field) | `unknown` with reason (`cost unknown · 2 models, rate unknown`); never 0 |
| Stale | any backing log older than its freshness bound (e.g. generations Oct-13 on the mount) | named in freshness strip (`generations log: Oct 13 (stale)`); stale figures never presented as current zeros |
| Unready | comparison not claimable (thinking unknown n=…, unmatched cohorts, missing join key) | readiness text naming the missing field + capture step, in place of the number (parent [Models surface](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill) Readiness slot; synthesis [§4](../../research/ux-research-synthesis-2026-10-20.md#4-cross-cutting-tensions)) |

Honesty invariants (parent [principles and honesty invariants](../../reference/web-experienced-user.md#principles-and-honesty-invariants), binding on all slices): grains never pooled
and always named; differently-tagged regimes never blended; SDK +
transcript evidence never summed; unknown ≠ zero; provider switches are a
day-precision lower bound (lead metric sessions-with->1-provider);
requested settings ≠ server-applied parity; partial labeled; no keys, home
paths, or prompt/response bodies in UI or API output.

## 8. Acceptance checks + open questions

**Acceptance checks (testable):**

1. URL round-trip: set every [§2.1](#21-url-parameter-schema) param → reload → identical scope on all
   mounted surfaces; copy URL to second tab → identical view (S9 two-tab
   mechanism).
2. `tag=` intersection: `range=7d&tag=X` returns only in-tag data; empty
   intersection renders empty-state, not unscoped data.
3. Parity: `report --show-cost` and `GET /api/v1/costs/price` for
   the same window agree on all three components to the cent; card + model versions echoed in both; UI shows blended, drills to components.
4. Null handling: fixture with unknown-model usage prices null, counted in
   `cost_unknown_*`, rendered "cost unknown" — grep asserts no `$0.00`
   for those rows; subscription usage prices to shadow, not null.
5. Envelope: every [§6](#6-agent-contract) endpoint returns `coverage/warnings/matched/limited/
   as_of/partial`; UI shows coverage inline with no `display:none`.
6. Tags: `tags add` → `tags list` → `GET /api/v1/tags` agree; second
   `add` with same slug fails; supersede chain resolves; no era literal
   in UI code (`grep -ri era1\|era2` in `web/static` returns only tag
   references/tests).
7. Freshness: fixture with stale generations log renders the named stale
   note, not zero; exit-2 fixture renders `partial`.
8. `last-seen`: fresh profile degrades to 8h with notice; stored value
   caps at 7d; server never receives the token `last-seen`.

**Open questions needing owner ruling** (from parent [settled rulings](../../reference/web-experienced-user.md#settled-rulings-and-provenance)):

- **Q1 (canonical cost).** Settled 2026-10-21 (parent Principle 2 + Decision Ledger): one blended
  dollar (actual metered + fully-loaded subscription shadow), identified and drillable. Q1-remainder settled by PE (provisional): hover = actual/shadow one-liner, click = calculation view with components, card+model versions, inputs link.
- **Q2 (tag mechanics).** Settled per PB (append-only JSONL in durable beside quota logs, supersede/tombstone, display from current state). Removed from open questions.
- (Q4 session depth, Q5 Operator home, Q6 route-log key, Q7 Brief default
  noted for their slices; not R0 blockers beyond the `24h`-until-ruled
  default in [§2.3](#23-defaults).)
