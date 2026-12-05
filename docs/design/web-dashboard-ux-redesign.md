---
title: "Web dashboard UX redesign: navigation, Explore, Quota, and Performance"
date: 2026-10-16
status: deprecated
stage: DESIGN
next: "Superseded by web-experienced-user.md and the R0–R6 slices in docs/design/ui/; its seven measurement tabs were retired in 8ad5dd5"
tags: [design, tokenbadger, web, dashboard, ux]
summary: "One implementable redesign specification synthesized from the three item-70 UX audits: a grouped navigation and slim header, per-page layouts for Explore, the Quota sections, and Performance, hard honesty/contrast/grain constraints, and an ordered, single-writer implementation slice plan. Specification only; no code is changed by this document."
vantage:
  status-chip: true
---

# Web dashboard UX redesign: navigation, Explore, Quota, and Performance

**Status:** In review, 2026-10-16. This is a specification for follow-on
implementation; it changes no code, API, or data behaviour itself.

> **In short.** Replace the flat, overflowing eight-tab strip with a grouped
> navigation rail, remove the header's competing time control, and give each
> audited page an answer-first layout: a KPI/answer strip, then its primary
> chart, then its breakdown, then caveats and definitions. Honesty labelling
> (prior vs measured, reconstructed vs observed, per-grain timing boundaries)
> becomes larger and closer to the numbers it qualifies — never smaller,
> never hover-only.

**Why it matters.** The owner's complaint is that navigation "isn't great",
and the three audits (Explore, Quota, Performance + shell) converge on why:
destinations are named in implementation vocabulary, the highest-value page
sits off-screen, each page invents its own filter and time idiom, and the
first screen of each audited page answers none of its primary questions.

**Start at [[§1](#1-navigation-and-information-architecture-decision)](#1-navigation-and-information-architecture-decision)** — the
one global structure every page slice then assumes.

**Reads with:** [`../qa/contrast-audit.md`](../qa/contrast-audit.md) (the
binding WCAG AA palette and pair matrix),
[`performance-analytics.md`](performance-analytics.md) (grain boundaries and
the Performance sections being re-presented), and the three item-70 audit
reports this specification synthesizes (Explore, Quota, and
Performance + shell audits, 2026-10-16).

---

## 1. Navigation and information architecture (decision)

**Decision: one grouped navigation, implemented as a left rail on wide
viewports and a compact top bar on narrow ones. There is no second
navigation model.**

- **Structure.** `.app-nav` (`cmd/tokenbadger/web/static/index.html:33-59`)
  becomes three labelled groups of short, task-named links, in this order:
  - **Usage** — Explore (default landing), Breakdown, Sessions, Sources
  - **Live quota** — Quota, Edges
  - **Analysis** — Performance, Calibration, Cache Lifetimes
- **Labels.** At most two words, user tasks not implementation vocabulary:
  `Explore`, `Quota`, `Edges`, `Breakdown`, `Calibration`,
  `Cache Lifetimes`, `Sessions`, `Sources`, `Performance`. This retires
  "Monotonic Edge Stream", "Empirical Regression & Cache", "Quota Meters &
  Live Plans", and "Projects & Session Drilldown" as *nav labels*; the
  longer phrases may survive as in-page `<h2>` subtitles where they aid
  recognition. Cache Lifetimes is a new ninth destination created by
  splitting it out of `#tab-calibration` ([§3.3](#33-calibration-tab-calibration-and-cache-lifetimes-split)); it lives under Analysis,
  which absorbs the extra item without reviving horizontal overflow.
- **Mechanics.** Nav items become real links (`<a href="#/…">`) so
  deep-linking, middle-click, and URL preview work; the `#/` hash router is
  extended to all tabs while existing `#/explore?…`, `#/performance?…`, and
  legacy `#tab-*` routes keep working. `data-tab` ids (`tab-explore`,
  `tab-quota`, …) are unchanged. The active link carries
  `aria-current="page"` and the blue-underline active style, and is scrolled
  into view on activation. Emoji nav icons are dropped (they render as tofu
  boxes on some platforms); grouping and typography carry wayfinding.
- **Responsive form.** At ≥901px the rail is a slim left column; header plus
  rail never consume more than a slim header row of vertical space. At
  ≤900px the rail collapses to a top bar showing the current group with a
  "More" disclosure for the rest — never a silently clipped horizontal
  scroll strip with destinations off-screen. The active destination is
  always visible without scrolling the nav.
- **Header.** `.app-header` (`index.html:13-29`) collapses to one row:
  brand mark + `tokenbadger`, the current page title as wayfinding text,
  and on the right a *labelled* snapshot/refreshed time ("Snapshot
  HH:MM:SS", replacing the unlabelled `#last-refreshed-time` clock) and the
  `#ws-status-badge`. The subtitle feature list ("Zero-Token LLM Quota,
  Regression & Telemetry Dashboard") leaves the header. Sticky chrome
  (header + nav combined) is ≤64px tall at every scroll position.
- **One time model.** `.global-time-slices` is **removed from the header**
  (see conflict C1, [§5](#5-conflicts-between-the-audits-resolved)). Each page keeps exactly one time control — its own
  filter-bar range component ([§2](#2-explore-tab-explore)–[§4](#4-performance-tab-performance)) with identical presets, labels, and
  Apply/Reset behaviour everywhere. No control may render on a page it does
  not drive.

This is the whole IA decision: grouped rail, short task labels, real links,
one time control per page in the page's own filter bar, slim labelled
header. Page slices below must not re-litigate it.

---

## 2. Explore (`#tab-explore`)

Real DOM today: `.panel-filters` with `#xp-granularity`, `#xp-group-by`,
`#xp-since`/`#xp-until`, `#xp-repo`/`#xp-model`, `#xp-apply`/`#xp-reset`;
then `#xp-crumbs`, `#xp-coverage`, `#xp-status`, the chart card
(`#xp-chart`, `#xp-buckets-table`), `#xp-groups-card`, `#xp-detail-card`,
and the Insights card (`#xp-insights`, `#xp-caveats`, `#xp-insights-badge`).

### 2.1 Layout order (top → bottom)

1. **Panel header** — `<h2>Explore</h2>` plus a one-line plain-English
   description of what the user will learn ("Where did tokens and cost go,
   by period and by repo/model/provider?"). The current
   implementation-speak description ("Deep-linkable drilldown over the
   shared aggregation core…") is removed.
2. **KPI strip (new `#xp-kpis`)** — Total tokens, Cost, Units, Cache hit %,
   and Δ vs the previous equivalent period, computed from the same
   breakdown response already summed in `xpRenderDetail`. This is the
   first content on the page and answers "how much, where" above the fold.
   Each KPI honours unavailable-vs-zero: an unknown value renders as
   unavailable, never `0`.
3. **Filter bar** (`.panel-filters`, restyled) — see [[§2](#2-explore-tab-explore).3](#23-controls).
4. **Breadcrumb + coverage line** — `#xp-crumbs` and `#xp-coverage` merge
   into one line. The breadcrumb is hidden entirely at the root level (a
   lone "Explore" crumb is noise); `#xp-coverage` renders only when
   non-empty (today it renders as an empty bordered box before data).
   When drilled, a visible "← Back one level" button sits beside the
   crumbs; Reset remains the only full clear.
5. **Chart card** — `#xp-chart` with its metric switcher and Chart/Table
   toggle ([[§2](#2-explore-tab-explore).2](#22-chart-changes-xp-chart-xprenderbuckets)). On viewports ≥1200px the chart card (2fr) and the
   Insights card (1fr) sit side by side in a two-column grid; below that
   they stack, chart first.
6. **Breakdown card** (`#xp-groups-card`) — always visible for the current
   bucket, not only after a drill.
7. **Detail card** (`#xp-detail-card`) — unchanged position, after the
   breakdown it was opened from.
8. **Insights** (`#xp-insights`) — in the right rail on wide viewports
   (position 5), stacked after the chart card on narrow ones. Never below
   the buckets table as today.
9. **Metric-definitions glossary** (`<details>`, the pre-R6 `index.html`; deleted
   with the Explore panel in R6, `8ad5dd5`) — stays at the bottom, content
   unchanged.

Loading state: while the breakdown request is in flight, the KPI strip and
chart card render skeleton placeholders with elapsed-time copy that is
honest about cold starts ("First load after a server start can take a
minute or more while the snapshot builds"). The current copy ("usually
under a second… ~a minute") understated an observed >180s load and is
replaced. No number appears until its data has arrived; skeletons never
render as `0` or `--` values that could be read as data.

### 2.2 Chart changes (`#xp-chart`, `xpRenderBuckets`)

- Height rises from the fixed 320px (`style.css` `.xp-chart`) to
  380–420px.
- Series cap rises from top **6** + grey `Other` to top **10** + `Other`;
  `Other` is toggleable via legend click so the long tail can be inspected
  instead of permanently collapsed. With repo splits, most information
  currently hides in `Other`; that is the density fix that matters most.
- The legend is scrollable and each legend entry carries its series total
  and share % appended to the name — the legend becomes a ranking, not
  just a key.
- Tooltip adds **share % and cost** per series (both fields already exist
  on bucket/group objects) alongside the current tokens + total/units.
  Tooltip and legend text use the AA-verified colours from the contrast
  audit (`#8e9fad` legend, `#93a7bd` axis — see [§6](#6-hard-constraints-carried-through-every-slice)); no information is
  carried by series colour alone.
- A **metric switcher** (segmented control above `#xp-chart`: Tokens |
  Cost | Cache %) re-renders the same buckets on the chosen metric. Cache %
  is a line on its own axis, never stacked with token bars, and renders
  unavailable where the underlying units lack the fields.
- `dataZoom` is enabled always (inside zoom as well as the slider), not
  only beyond 24 buckets. Zero-filled time buckets stay exactly as they
  are: empty periods render as zero-height, present in the axis, and
  drill-down keeps its current click-segment and row-link behaviour
  (`xpChart.on('click')`, `xpBucketLink`, `xpSegmentLink`).
- Anomaly days (≥2× trailing median, the existing glossary rule) get
  `markPoint` annotations on the chart.
- Chart and table no longer stack unconditionally: a **Chart | Table**
  segmented toggle switches which is visible. The table stays in the DOM
  and reachable (it is the accessible twin and the drill-down surface);
  the toggle changes visibility, not existence. Chart/table duplication
  without cross-highlight was the waste; the toggle removes the vertical
  cost while keeping both.
- The buckets table loses its "Top \<group_by\>" comma-text column, which
  duplicates tooltip content.

### 2.3 Controls

- **Keep:** `#xp-granularity` segmented control — minus the `Minute`
  button, which the backend does not accept (month|day|hour only) and
  which currently clamps silently. Removing a control that lies is a
  correctness fix, not a feature cut. `#xp-group-by` keeps its six
  dimensions (repo/model/provider/agent/role/model-type).
- **Add:** a second "…then by" select beside `#xp-group-by` for two-level
  breakdown (e.g. repo → model), so "model mix within repo X" is one
  view, not three round trips through exact-match text filters. This is
  the one Explore item that may need backend support — see [§7](#7-implementation-slice-plan), B2.
- **Change:** `#xp-since`/`#xp-until` become
  `<input type="datetime-local">` (the current 11em free-text fields
  truncate the RFC3339 value being edited). Preset range buttons
  (Today / 7d / 30d / Month / All / Custom) write the same fields and the
  same hash. `#xp-repo`/`#xp-model` become `<input list>` with
  `<datalist>` options fed by distinct values from the breakdown
  response, ending exact-string guessing.
- **Move:** Apply/Reset stay at the right end of the filter bar; the
  granularity-vs-Apply asymmetry is documented by making granularity,
  split, and presets all take effect on Apply (one commit point, hash
  written once) — no control applies half the state.
- **Remove:** the `Minute` button, the "Top \<group_by\>" table column,
  the empty coverage pill, the lone root breadcrumb.

### 2.4 Breakdown table (`xpRenderGroups`)

Add **Share %**, **Cache %**, and **Δ% vs previous period** columns to the
current Key / Units / Total tokens / Cost. Where a group object lacks a
field, the cell renders unavailable per the glossary rules — never `0`,
never blank-with-no-explanation. Sort buttons (`data-xp-sortb/g`) stay.

---

## 3. Quota sections (`#tab-quota`, `#tab-edges`, `#tab-calibration`)

Real DOM today: `#tab-quota` holds `#quota-cards-container`,
`#plan-inspector-box` (`#insp-used`, `#insp-remaining`, `#insp-reset-time`,
`#insp-velocity`, `#insp-lockout`, `#insp-source`, `#insp-view-edges-btn`,
`#insp-view-reg-btn`), and `#doctor-summary-box`. `#tab-edges` holds
`#edges-plan-filter`, `#edges-type-filter`, `#edges-limit-filter`,
`#edge-stats-ribbon`, `#edge-timeline-svg`, `#edges-table`, and
`#edges-attribution-warning`. `#tab-calibration` holds
`#calibration-plan-filter`, `#calibration-status-badge`,
`#calibration-fit-badge`, `#multipliers-container`, `#burn-rates-tbody`,
`#economics-kv-list`, and — glued underneath — the cache-decay block
(`#cache-vendor-filter`, `#cache-verdict-text`, `#cache-decay-tbody`).

One shared concept is introduced first: **`state.selectedPlan` is the
single source of plan selection** across Quota, Edges, and Calibration.
All three plan filters show the same plans in the same order, driven by
it. Today's three independent filters with different option sets and
different defaults (Edges defaults to Codex while the Quota landing may
not even show a Codex card) are the flow bug; shared state is the fix.

### 3.1 Quota — Current (`#tab-quota`, `renderQuota`)

Layout order:

1. **Summary strip** — one line per registered plan answering the owner's
   three questions: how much burned, how fast, when it resets. This strip
   renders even when a plan has no live reading (value: unavailable, with
   reason), so the page's first screen is never two cards and empty black.
2. **Plan cards — one per registered plan, always.** Six registered plans
   (anthropic, antigravity, deepseek, metamuse, openai-codex, openrouter)
   means six cards. A plan with no live reading gets a greyed card:
   "No live reading · last seen \<time\> · prober: \<reason\>" — absence is
   surfaced, never silent. (Making the reason available may need a small
   API addition; see [§7](#7-implementation-slice-plan), B1. The card renders with the fields the API
   does provide until then.)
3. Each card gains a **mini-sparkline** of the current window's % slope
   (from the edges data the page already can fetch) and two visible text
   links, **"Edges →"** and **"Calibration →"**, which set
   `state.selectedPlan` and switch tabs pre-filtered. These links are on
   the card itself, not hidden inside the inspector.
4. **Inspector** (`#plan-inspector-box`) — populate or don't open. Clicking
   a card with no live data does not open an inspector full of `--` under
   a confident "Under Budget" badge; the click target is disabled for
   such plans and the status badge renders only after `#insp-used`
   resolves. The hardcoded exchange-ratio strings in the inspector
   (`app.js` ~1231–1242, "5.60x / 7.06x / ~36x" as static text) are
   **removed** and replaced with values injected from the
   `/api/v1/quota/analysis` response, or omitted where that response has
   no value — static numbers presented as per-plan solved values are an
   honesty defect, not copy.
5. **Doctor summary leaves this tab.** `#doctor-summary-box` moves to the
   Sources panel as a "System diagnostics" section. Quota answers quota
   questions; a diagnostics wall (including raw filesystem paths at
   800px) does not belong under the meters. No check content is deleted.

Bug fix carried in this section: the OpenRouter credit card's
"Resets In:" label renders a spend value (`$102.71 of $110.00 used
(93%)`); the credit branch's label becomes "Spend:".

### 3.2 Edges — History (`#tab-edges`)

Layout order:

1. **Scope line + plain-English gloss.** One line states the filter scope
   in numbers ("241 of 874 edges · Codex · all time") — today the 874 in
   the doctor data vs 241 shown is unexplained on-page. Under the `<h2>`,
   one sentence defines the unit: "An edge is one observed 1% drop in a
   plan's quota." Insider vocabulary ("Monotonic Edge Stream",
   "Active 1% Steps") is retired or glossed at first use.
2. **Stats ribbon** (`#edge-stats-ribbon`) — `#stat-edge-delta` is
   relabelled "Quota consumed (excl. resets): X%" or removed; the current
   "+149.0%" sums resets and window rolls into a number that reads as
   consumption and actively misleads.
3. **Provenance legend (new, visible text)** — one row above the chart
   defining, in words on the page: **observed** (measured by the prober),
   **reconstructed** (backfilled later, not measured), and **window roll**
   (a new quota window, not consumption). Today these exist only as
   `title=` hover text (`app.js` badge logic ~1401–1429); [§6](#6-hard-constraints-carried-through-every-slice) requires
   them legible at a glance. The badges themselves keep their exact
   semantics and wording.
4. **Timeline** (`#edge-timeline-svg`) — the diagonal-line plot is
   replaced with a **step plot** (hold-then-drop, which is what quota
   actually does): each quota window shaded, resets and window rolls as
   vertical rules, dots only on calibrated 1% steps, y = % remaining,
   x = time with window boundaries labelled. A toggle switches
   "% level | burn %/hr". Legend series with no data are greyed and
   labelled "no data", not drawn as peers. "Click a point to locate it
   in the table" only ships if points are individually distinguishable at
   real density; otherwise the affordance is removed rather than
   promised.
5. **Table** (`#edges-table`) — consecutive single-step runs collapse
   into expandable range rows ("51%→100%, 49 steps, 82m"); reset and
   window-roll rows are visually highlighted and never collapsed into a
   run. The Poll-gap column leaves the table body (its value is poll
   cadence, ~constant; it moves to a row expander/tooltip, keeping its
   "NOT time-to-burn" wording verbatim). The result is a table whose
   default rows are the informative ones, at a fraction of today's
   50-identical-rows height.

### 3.3 Calibration (`#tab-calibration`) and Cache Lifetimes (split)

- The cache-decay block becomes its own destination, **Cache Lifetimes**
  (`#tab-cache`, reached from the Analysis nav group in [§1](#1-navigation-and-information-architecture-decision)), carrying
  `#cache-vendor-filter`, the cache stat ribbon
  (`#stat-cache-halflife/-cutoff/-claimed/-turns`), `#cache-verdict-text`,
  and `#cache-decay-tbody`. The Wilson-CI table content and hit-rate bars
  are unchanged — only placement changes. Calibration stops being two
  pages glued together; cache users stop landing in regression first.
- **Calibration layout**, in order:
  - Plan filter (shared `state.selectedPlan`, same options/order as Edges).
  - **Hero multiplier card** — kept as the best-designed block in the area
    (ratio ± SE, 95% CI, one-sentence interpretation), with
    `#calibration-status-badge` (Prior Guess ↔ Empirical Ground Truth
    (Calibrated)) and `#calibration-fit-badge` (R², residual SE) moved
    **into the hero card header**, plus n-edges and the window date range
    beside R². Prior-vs-measured is therefore legible at the number it
    qualifies, without hover, without scrolling — the badges keep their
    exact semantics, only their distance from the hero changes.
  - Burn-rate table with a plain-English lead sentence ("Astra burns quota
    ~40× faster per token than Luna"), sorted by burn descending, CI
    columns kept.
  - Economics KV list.
- Plain-English leads are added wherever a number currently assumes
  insider vocabulary; no fitted value, CI, or caveat is removed to make
  room for them.

---

## 4. Performance (`#tab-performance`)

Real DOM today: filters `#pf-grain`, `#pf-model`, `#pf-provider`,
`#pf-repo`, `#pf-since`, `#pf-era`, `#pf-apply`, `#pf-snapshot`; then
`#pf-grain-def`, sections `#pf-speed`, `#pf-context` + `#pf-scatter` +
`#pf-regression`, `#pf-ttft`, `#pf-providers`, `#pf-matrix`, each `<h3>`
carrying a `CLI: tokenbadger performance --section …` span.

### 4.1 Layout order (top → bottom)

1. **Filter bar** — same component idiom as Explore's ([[§2](#2-explore-tab-explore).3](#23-controls)): labelled
   controls, Apply, and a new **Reset** button (Performance is the only
   audited page without one). Hash-write model (`#pf-apply`,
   `pfParseHash`) unchanged.
2. **Grain banner** — one persistent plain-language banner ([[§4](#4-performance-tab-performance).3](#43-grain-comprehensibility-presentation-only--the-data-rule-is-in-section-6))
   replacing the four repeated never-pooled disclaimers.
3. **Answer strip (new)** — 3–4 KPI cards computed from the speed and
   providers responses: fastest cohort (model · provider · grain badge,
   p50 tok/s, n), median TTFT p50, multi-provider session share plus
   pinning adherence, and snapshot time (`#pf-snapshot` content). Every
   card is badged with its grain and anchors to its section. Adherence
   keeps its `n/a (0/0 floor requests)` semantics — never a fake 100%.
4. **In-page TOC chips** — Speed · Matrix · Providers · TTFT · Context,
   sticky under the filter bar, anchoring to section ids. Sections are
   collapsible (`<details>`) on narrow viewports.
5. **Speed profile** (`#pf-speed`) — first detail section. When the grain
   view is "all", cohorts render as **per-grain cohort cards**, one card
   per grain, never one pooled mega-table ([[§4](#4-performance-tab-performance).3](#43-grain-comprehensibility-presentation-only--the-data-rule-is-in-section-6)).
6. **Cross-provider matrix** (`#pf-matrix`) — moved up from last: the
   comparison view is the decision view ("who is fast/cheap, should I
   switch?"). Insufficient cells stay greyed and never ranked.
7. **Upstream providers** (`#pf-providers`) — share list compressed:
   top-N bars sorted descending, 0.0% rows collapsed into
   "other (n providers, <0.1% each)". A full viewport of 0.0% rows is
   zero information density and is the explicit anti-pattern.
8. **TTFT decomposition** (`#pf-ttft`).
9. **Context effect** (`#pf-context`, `#pf-scatter`, `#pf-regression`) —
   moved last; it is the most caveated, observational section. Scatter
   and the regression plain-language line render together in one card,
   not split by a filter-group div.

Section headings lose their per-heading `CLI: …` spans; one
"CLI equivalent" link per section lives in the section header's overflow
position. Headings read as a designed page, not a CLI manual.

Loading: `pfRenderAll` fires five section fetches in parallel; each
section gets a skeleton plus an elapsed/first-load note ("first load can
take ~1 min while the snapshot builds"), so a slow section reads as slow,
not broken, and `#pf-snapshot` explains provenance on success. Sections
that have rendered are never blanked by a slower sibling.

### 4.2 Charts (information density)

Performance currently has one chart (the hand-rolled `#pf-scatter` SVG)
and otherwise tables and `.pf-bar` divs. The redesign reuses the already
vendored ECharts stack that Explore uses (`vendor/echarts.min.js`):

- **Speed:** horizontal p50 tok/s bars per cohort with p90 whiskers,
  sorted descending, faceted by grain (one facet per grain, grain badge
  on the facet). Sorted bar + whisker replaces scanning a dense table
  for the ranking the user actually wants.
- **TTFT:** stacked TTFT/generation bar per cohort, promoted from
  `.pf-bar` divs to the same chart treatment.
- **Providers:** one stacked horizontal bar per day (provider share over
  time), not a row per provider-day.
- **Context scatter:** x-axis becomes the real prompt-token scale (log
  toggle), binned medians plus an optional fit line labelled
  observational. `#pf-logx-note` ("x is bin order (equal spacing), not
  prompt-token scale") is **deleted** — the fix is the axis, not a
  caption confessing the axis misleads.
- Every chart keeps the table twin that already exists in the render
  functions (`pfRenderSpeed`/`pfRenderContext`/`pfRenderTTFT`). Tables
  are the accessible form; charts must not become the only form.

### 4.3 Grain comprehensibility (presentation only — the data rule is in section 6)

- `#pf-grain` becomes a segmented control with **human labels and a
  boundary subtitle** per grain: "Workflow SDK (client completion)",
  "Pi tokStats (client)", "Legacy tokRate (client)", "Transport core",
  "OpenRouter upstream (server)". Internal values are unchanged
  (`sdk|tokstats|legacy_tokrate|core|or-upstream` in `PF_GRAIN_DEFS`).
- Each grain gets a **colour badge**; the badge appears on every cohort
  card header, table, and answer-strip card for that grain, so "never
  pooled" is seen at every number, not read once in a disclaimer. Badge
  text colours come only from the AA-verified set in [§6](#6-hard-constraints-carried-through-every-slice).
- The default view is a **grain-tabbed compare**: cohorts side by side,
  one column/facet per grain, explicitly labelled as a comparison of
  separate measurements. "All grains" as an undifferentiated stacked
  table is removed. The `grain=all` hash value keeps working and maps to
  this compare presentation (see conflict C4, [§5](#5-conflicts-between-the-audits-resolved)).
- The one persistent banner reads, in substance: "Speeds are
  client-observed completion, not provider decode — except OpenRouter
  upstream, which is server-measured. Each measurement type (grain) is
  shown separately and never averaged together." The panel-desc,
  grain-def, glossary, and matrix-desc repetitions collapse into this
  banner plus the per-number badges. The caveat *content* is consolidated,
  never deleted.
- `#pf-era` keeps its values and gains a one-line hint in situ: "Era 2 =
  pinned routing (current). Era 1 mixes providers and is not comparable."
  Era scoping in `pfQuery` is untouched.

### 4.4 Controls

- **Keep:** `#pf-apply` hash-write, era select (+ hint above), sortable
  speed columns (`data-pf-sort`), matrix→Explore cell links
  (`pfExploreLink`), `#pf-snapshot` provenance.
- **Move:** Since joins the same preset-range component idiom as Explore
  (still page-local, still hash-backed); the Terms glossary becomes a
  "How to read this page" first-visit dismissible card instead of a
  collapsed `<details>` nobody opens.
- **Remove:** per-heading CLI spans, `#pf-logx-note`, the footer
  marketing lines ("Air-gapped Read-only Architecture", "Go net/http •
  Zero Build Dependencies") — chrome, not content.
- **Add:** Reset button; `<datalist>` autocomplete on
  `#pf-model`/`#pf-provider`/`#pf-repo` fed from speed-response cohorts;
  per-section skeletons ([[§4](#4-performance-tab-performance).1](#41-layout-order-top--bottom)); empty-state recovery copy ("no cohorts
  match — clear the model filter") instead of guaranteed dead ends from
  typos; a copy button beside the `tokenbadger openrouter timing --days 3`
  remediation in the matrix empty state, with last-fetched status where
  the API provides it.

---

## 5. Conflicts between the audits, resolved

The audits disagree in six places. Each is resolved here, once; slices in
[§7](#7-implementation-slice-plan) implement the resolution, not the alternatives.

- **C1 — Global time control: wire it up (Explore) vs remove or wire it
  (shell).** *Resolution: remove `.global-time-slices` from the header;
  each page owns one preset-range component in its own filter bar.*
  Why: the pages' windows are not the same semantics (Explore's explicit
  Since/Until range, Performance's `#pf-since` + era, Quota's live
  present), so a single global control would either lie on some pages or
  force a shared window none of them wants. One idiom, page-local state,
  hash-backed — the user learns the control once and it always drives
  the page they are on.
- **C2 — Cache decay: split into its own tab (Quota) vs an already
  overflowing 8-tab nav (shell, Explore).** *Resolution: split it
  (Cache Lifetimes, [§3.3](#33-calibration-tab-calibration-and-cache-lifetimes-split)) — the grouped rail in [§1](#1-navigation-and-information-architecture-decision) is what makes a ninth
  destination affordable.* Why: cache decay has its own filter
  (`#cache-vendor-filter`), stats, and task; gluing it under Calibration
  was the finding. The nav problem was flatness and jargon, not count.
- **C3 — Cross-links: on the card (Quota) vs inspector buttons
  (existing `#insp-view-edges-btn`/`#insp-view-reg-btn`).** *Resolution:
  both, with card links primary.* Why: the inspector path is hidden and
  currently hollow (F2 of the Quota audit); card-level "Edges →" /
  "Calibration →" links are discoverable without opening anything. The
  inspector buttons remain for users already inspecting.
- **C4 — Performance default grain view: explicit compare mode (shell)
  vs the existing `grain=all` default and hash compat (both audits'
  keep-lists).** *Resolution: keep `grain=all` as the hash/API value;
  change only its presentation to the side-by-side grain compare of
  [[§4](#4-performance-tab-performance).3](#43-grain-comprehensibility-presentation-only--the-data-rule-is-in-section-6).* Why: deep links and CLI parity keep working byte-for-byte,
  while the pooled-looking stacked table — the comprehensibility
  problem — disappears.
- **C5 — Explore Chart/Table: toggle (Explore) vs every chart keeps a
  table twin (shell).** *Resolution: toggle visibility, never existence.*
  The table stays in the DOM as the accessible, drillable twin; the
  toggle only decides which is on screen. Why: the audits target
  different harms (vertical duplication vs chart-only accessibility);
  this satisfies both.
- **C6 — Doctor summary: move to Sources/System (Quota audit option A)
  vs collapse into `<details>` on Quota (option B).** *Resolution: move
  it to the Sources panel as "System diagnostics".* Why: collapsing
  keeps a sysadmin wall on the quota page, one click shallower; the
  checks are source/system health, which is what Sources is for. No
  check content is deleted or reworded.
- **C7 — Near-duplicate Usage pages: Explore competes with Breakdown and
  Sessions (Explore audit) vs keep all destinations (shell nav).**
  *Resolution: keep all three as separate Usage destinations; do not
  merge.* Why: they answer different questions (aggregate drilldown,
  time breakdown, per-project/session detail) and Explore's detail view
  already links out to them. The fix is naming and grouping ([§1](#1-navigation-and-information-architecture-decision)), not
  consolidation; merging is out of scope for this redesign.

---

## 6. Hard constraints (carried through every slice)

These are invariants, not preferences. A slice that violates one is
rejected at review regardless of visual quality.

1. **Provenance/honesty labelling gets more legible, never designed
   away.** Prior vs measured (Prior Guess ↔ Calibrated), reconstructed
   vs observed (edges), client-observed vs upstream decode
   (Performance), unavailable vs zero (Explore) — each label moves
   *closer* to the number it qualifies (into the hero header, above the
   table as visible text, onto every cohort as a badge) and never
   becomes hover-only, smaller, or deleted. Static numbers that mimic
   measured values (the inspector's hardcoded multipliers) are removed,
   not restyled.
2. **Grain separation is a data rule, not clutter.** `sdk`, `tokstats`,
   `legacy_tokrate`, `core`, and `or-upstream` are never pooled,
   averaged, or ranked against each other as if commensurable — in data
   or in presentation. The redesign makes separation *visible* (badges,
   facets, compare columns); merging grains to reduce visual noise is
   prohibited. Era handling (`pfQuery` era scoping, era1/era2 split)
   is likewise untouched.
3. **WCAG AA palette.** All text colours come from the verified set in
   [`../qa/contrast-audit.md`](../qa/contrast-audit.md): AA normal-text
   (4.5:1) on every surface the text renders on. Red text is `#fb7185`
   (the landed fix; `--accent-red #f43f5e` remains border/fill/stroke
   only). New badges, grain colours, legend entries, and skeleton copy
   must be checked against that pair matrix before landing; chart fills
   may use non-text colours only where legend/tooltip text (in verified
   colours) carries the name, so no information is colour-only.
4. **Zero-filled time charts and drill-down stay.** Explore's
   zero-filled buckets, click-segment drill, row links, breadcrumb
   model, and hash deep-linking (`#/explore?…`, `xpBuildHash`/
   `xpRouteFromHash`) are preserved exactly; the redesign adds
   affordances (Back-one-level, datalists, presets) around them.
5. **Honest loading and empty states.** Skeletons and elapsed-time copy
   replace false-precision promises; no placeholder renders as a number;
   insufficient matrix cells stay greyed and unranked; adherence stays
   `n/a` at 0/0.
6. **Read-only posture.** The web tier stays read-only with no
   `TOKENBADGER_DB_DIR` override in the jail wiring; no slice adds a
   mutation, a new credential path, or prompt/response content anywhere.

---

## 7. Implementation slice plan

All slices touch the same three shared files
(`cmd/tokenbadger/web/static/index.html`, `app.js`, `style.css`), so the
plan is strictly **serial**: one writer at a time, slices land in order,
each independently landable, reviewable, and screenshot-verifiable before
the next begins. No two slices are ever in flight against these files.
Each slice's acceptance checks include, unless stated otherwise:
`go build ./...`, the existing web tests unmodified in outcome, and
before/after screenshots at 1440px and 800px (server + browser started,
shot, and killed inside one shell invocation, per the jail constraint)
compared against the slice's stated visual change.

**Flag legend:** **[FE]** pure frontend (static files only) ·
**[API]** needs a backend/API change, specified separately and landed
before the frontend slice that consumes it.

1. **S1 — Nav + header shell. [FE]** Grouped rail/top bar per [§1](#1-navigation-and-information-architecture-decision), short
   labels, real `<a href="#/…">` links with `aria-current`, legacy
   `#tab-*` compat, slim header with labelled Snapshot time, removal of
   `.global-time-slices` and the subtitle. *Acceptance:* every
   destination reachable and visible at 1440px and 800px with no
   clipped nav; active tab correct on deep link and on back/forward;
   screenshots of two tabs (Explore, Performance) at both widths.
2. **S2 — Cache Lifetimes split. [FE]** Move the cache-decay block from
   `#tab-calibration` into new `#tab-cache` under Analysis; nav entry
   from S1 lights up. *Acceptance:* cache table, vendor filter, and
   verdict render identically on the new tab; Calibration page ends at
   the economics list; deep link to the new tab works; screenshots of
   both tabs at 1440px.
3. **S3 — Shared plan state + Quota Current. [FE]** `state.selectedPlan`
   plumbed through the three plan filters; six always-present plan
   cards with no-live-reading placeholders (using fields the current
   API provides); summary strip; card sparkline + Edges/Calibration
   links; inspector populate-or-don't-open; hardcoded inspector
   multipliers removed in favour of `/api/v1/quota/analysis` values;
   OpenRouter "Spend:" label fix. *Acceptance:* all six plans visible
   with live or explicitly-unavailable states; inspector never opens
   hollow; plan chosen on Quota is the plan shown on Edges/Calibration;
   screenshots at both widths.
4. **S4 — Doctor move. [FE]** `#doctor-summary-box` relocates to Sources
   as "System diagnostics", content unchanged. *Acceptance:* Quota page
   contains no diagnostics; Sources shows all checks; screenshot of
   both tabs at 1440px.
5. **S5 — Edges history. [FE]** Scope line, 1% gloss, `#stat-edge-delta`
   relabel, visible provenance legend, step-plot timeline with window
   shading and %/burn toggle, run-collapsed table with highlighted
   reset/window-roll rows, poll-gap moved to expander. *Acceptance:*
   provenance legend visible without hover; a known reset row is
   highlighted and uncollapsed; timeline reads as steps, not a diagonal;
   screenshots at both widths against live edges data.
6. **S6 — Calibration hero. [FE]** Status + fit badges into the hero
   header with n-edges and window range; plain-English burn-table lead.
   *Acceptance:* prior-vs-measured state legible in the hero without
   hover in both Prior and Calibrated states (or a fixture thereof);
   screenshot at 1440px.
7. **S7 — Explore KPI strip + filter bar. [FE]** `#xp-kpis` from the
   breakdown response; preset ranges; `datetime-local` inputs;
   repo/model datalists; Apply as single commit point; `Minute` button
   removed; breadcrumb hidden at root; coverage pill only when
   non-empty; skeleton loading with honest cold-start copy.
   *Acceptance:* KPIs above the fold answer totals without summing the
   table; full Since/Until values visible while editing; unknown repo
   strings are prevented by the datalist; loading screenshot shows
   skeletons, not a bare 320px box.
8. **S8 — Explore chart density. [FE]** 380–420px height, top-10 +
   toggleable Other, legend totals/share, tooltip share % + cost,
   Tokens|Cost|Cache% switcher, always-on dataZoom, anomaly markPoints,
   Chart/Table visibility toggle, "Top \<group_by\>" column removed.
   *Acceptance:* >6-group split shows ten named series; tooltip and
   legend carry share and cost; zero-filled buckets and click-drill
   behaviour unchanged (click a segment, land on the same hash as
   before); screenshots default and drilled, both widths.
9. **S9 — Performance shell: order, answer strip, TOC, loading. [FE]**
   Section reorder per [[§4](#4-performance-tab-performance).1](#41-layout-order-top--bottom), answer strip, TOC chips, per-section
   skeletons, Reset button, CLI spans out of headings, footer marketing
   lines removed, datalists fed from speed cohorts, empty-state recovery
   copy, copy button for the timing remediation. *Acceptance:* answer
   strip renders from live responses with grain badges; a slow section
   shows its skeleton while siblings render; screenshots top + matrix
   at both widths.
10. **S10 — Performance grains + charts. [FE]** Grain segmented control
    with human labels/boundary subtitles, per-grain badges on every
    cohort, compare presentation for `grain=all`, single persistent
    banner (four repetitions removed), era hint, ECharts speed/TTFT/
    provider charts, real-token-scale context scatter with
    `#pf-logx-note` deleted. *Acceptance:* no view pools grains
    (inspect each grain=all facet); banner appears exactly once;
    scatter axis is token-scaled; table twins present under every
    chart; screenshots of speed + context at both widths.

### Backend/API items (flagged, not in the FE slices)

- **B1 — Per-plan liveness in `/api/v1/quota/current`. [API]** Expose
  last-seen time and prober status/reason per registered plan (the
  doctor already knows both) so S3's no-live-reading cards can state
  *why*. S3 lands without it using available fields; B1 enriches the
  placeholder copy. Lands independently, before or after S3.
- **B2 — Explore two-level breakdown + group fields. [API, verify
  first]** The "…then by" select ([[§2](#2-explore-tab-explore).3](#23-controls)) and the Share %/Cache %/Δ%
  columns ([[§2](#2-explore-tab-explore).4](#24-breakdown-table-xprender-groups)) depend on group objects carrying a second grouping
  dimension and those fields. First step is verification against a warm
  `/api/v1/explore/breakdown` response (the audits could not capture
  one — the endpoint exceeded 100–180s under concurrent audit load);
  only if the fields are absent does this become an API change. Until
  B2 resolves, the second select and any unavailable column ship
  rendering *unavailable*, never fabricated.
- **B3 — Nothing else.** No other slice needs an API change: quota
  sparklines reuse the edges data, Performance datalists reuse the
  speed response, and all other items are presentation over existing
  responses. Any implementer who believes a slice needs an API change
  stops and amends this section first.

---

## 8. What NOT to change (consolidated keep-list)

From all three audits, verbatim in intent:

- **Hash routing and deep-linking** — `#/explore?…` and
  `#/performance?…` formats, `xpBuildHash`/`xpRouteFromHash`,
  `pfParseHash`, and legacy `#tab-*` compatibility. Routes are the state
  model; only nav markup changes around them.
- **The honesty system itself** — coverage banner content,
  unavailable-vs-zero handling, glossary definitions, observed vs
  reconstructed badge semantics and wording, Window Roll
  classification, the poll-gap "NOT time-to-burn" wording, Prior/
  Calibrated + R²/SE badge semantics, snapshot `X-Snapshot-At`
  provenance, "insufficient cells grayed, never ranked", and
  `n/a (0/0 floor)` adherence. Placement and legibility change;
  meaning does not.
- **Grain and era data rules** — `PF_GRAIN_DEFS`, `pfQuery` era scoping,
  split-mode provider side-by-side, and the client-observed vs
  upstream-decode caveat content (consolidated into one banner, never
  deleted).
- **Explore's interaction core** — click-segment-to-drill, row links,
  breadcrumb/drilldown model (the strongest IA in the app; [§1](#1-navigation-and-information-architecture-decision)
  generalizes its spirit, S8 adds affordances, nothing replaces it),
  table sort buttons, the ECharts vendor stack + dark theme +
  `XP_STACK_COLORS`, and the repo-detail reuse of
  `/api/v1/sessions/repo` for the KPI strip pattern.
- **Quota's best blocks** — the hero multiplier format (ratio ± SE, 95%
  CI, one-sentence interpretation; replicated in spirit elsewhere, not
  redesigned), gauge card visual language, the edges API shape, and the
  cache-decay table content (Wilson CIs, hit-rate bars) — placement
  only.
- **Performance's correctness furniture** — sortable speed columns,
  matrix→Explore cell links (`pfExploreLink`), CLI parity of numbers,
  and table twins under charts.
- **The platform posture** — read-only web tier, no-autosync jail
  wiring, no `TOKENBADGER_DB_DIR` override, zero-build static assets,
  and the AA-verified palette ([§6](#6-hard-constraints-carried-through-every-slice), constraint 3).

---

## 9. Open risks

- **Loaded-state screenshots are still owed.** The Explore audit could
  not capture data states (breakdown API >180s under concurrent audit
  load) and the Performance audit captured providers/matrix but not
  populated speed/context/TTFT. S7/S8/S9/S10 acceptance requires warm,
  solo re-capture before and after; findings F4–F6 of the Explore audit
  are code-verified, not pixel-verified.
- **B2 is unverified by construction** (see [§7](#7-implementation-slice-plan)): the two-level breakdown
  may already be servable. The verification step is cheap; skipping it
  and assuming either way is the risk.
- **Live-data era specificity.** The missing-Codex-card observation may
  be subscription-ended reality rather than a render bug; the redesign
  is correct either way (the UX must surface absence), but S3 acceptance
  must test with a plan genuinely lacking a live reading, not assume
  today's data still shows one.
