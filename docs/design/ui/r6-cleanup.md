# R6 Cleanup — design (runs LAST, after R1–R5)

Source: `docs/design/web-experienced-user.md` [§1](../web-experienced-user.md#1-principles-the-stories-forced),[§3](../web-experienced-user.md#3-proposed-surfaces-story--surface-exactly-one-primary-each),[§5](../web-experienced-user.md#5-roadmap-sequenced-slices),[§6.6](../web-experienced-user.md#66-measurement-debugging--clidoctor-only-no-web-surface) + Decision Ledger; `docs/research/ux-research-synthesis-2026-10-20.md` [§2](../../research/ux-research-synthesis-2026-10-20.md#2-current-tokenbadger-ui); `cmd/tokenbadger/web/static/index.html` tabs (lines 27–61, panels 66–~950).
Status: design only. R6 starts only when R1–R5 are landed. Safety rule governs everything below: **nothing removed until its replacement answers its story**.

Existing tabs (9): Explore `#/explore`, Breakdown `#/breakdown`, Sessions `#/sessions`, Sources `#/sources`, Quota `#/quota`, Edges `#/edges`, Performance `#/performance`, Calibration `#/calibration`, Cache Lifetimes `#/cache`. Target: 5 surfaces (Brief, Projects, Models, Coordination, Cache) + shared session-detail drill target. Per PF ruling ([§4](../web-experienced-user.md#4-open-questions-for-the-owner), [§6.6](../web-experienced-user.md#66-measurement-debugging--clidoctor-only-no-web-surface)): measurement debugging is CLI/doctor only — no Operator drawer. This overrules the earlier drawer recommendation in [§2](#2-cli-only-disposition-pf-ruling--overrules-earlier-drawer-recommendation) below.

## 1. Disposition table (per existing tab/widget)

"Move-to-surface" names the exact R-slice widget that absorbs it. "Verify" = how to prove the replacement answers the story before deletion.

| Existing | Disposition | Target / replacement widget | Story check (verify before delete) |
|---|---|---|---|
| Explore buckets/groups chart+table | **Retire** (absorbed) | Projects ranked table (R1); Brief top-3 (R2) | S2: #1 project + share matches `collect`/`report` for same window on Projects surface; S1 brief renders without Explore endpoint |
| Explore Insights / anomaly cards | **Move** | Brief events feed (R2) | S1: anomaly ≥2× median, new-provider, cache-drop rows appear in Brief; acceptance: 30-sec brief test passes |
| Breakdown hour/day table + drill modal | **Retire** (absorbed) | Brief window summary + session detail drill (R2+R5) | S1/S7: outlier → session detail in 2 clicks with Back restoring state; no modal scroll loss |
| Sessions repo table + hero metrics | **Move** | Projects ranked table (R1, canonical totals) | S2: same totals everywhere; unknown-cost rows show "unknown", never $0 |
| Sessions Coordinator-vs-Worker cards | **Retire** (rebuilt, not moved) | Coordination rollup strip + per-run table (R5, real role/ancestry data) | S6: coordinator/worker split, fan-out, retry rate from paired observations; old cards deleted only after new rollups ship |
| Performance speed/context/ttft | **Move** | Models ledger table, per-grain rows (R3) | S4: p50/p90 per named grain, grains never pooled; readiness slot where unclaimable |
| Performance Providers/Matrix (flapping half) | **Move** | Cache flapping events: sessions-with->1-provider + lower-bound switches (R4) | S5/S8: count+list with day-precision caveat inline |
| Performance Providers/Matrix (choice half) | **Move** | Models provider-choice panel: share + blended-cost consequence (R3) | S8: "choice held 99.5%, 12/429 multi-provider" assertable with as-of date |
| Cache Lifetimes panel | **Move** | Cache trend + total-vs-uncached split + savings card (R4); TTL/t½ vendor detail → CLI (`tokenbadger doctor`) if still needed | S5: single-denominator trend + savings $; the hardcoded "Nominal TTL 5.0m" is already absent at `32d04e2` (R4 removed the panel), and the panel left in `8ad5dd5` |
| Quota tab (prober gauges) | **Remove from web; CLI/doctor internal commands** | Internal: `tokenbadger quota`, `tokenbadger doctor` | No [§2](../web-experienced-user.md#2-the-stories) story requires it (S8 ruling); verify: Brief/Projects/Models/Cache render with quota endpoints disabled |
| Edges tab (1%-step edges) | **Remove from web; CLI/doctor internal commands** | Internal: `tokenbadger quota`, `tokenbadger doctor` | Same verification as Quota; edges remain queryable via API |
| Calibration tab (regressions, economics — the pre-R6 panel, deleted in `8ad5dd5`) | **Split**: economics → **Move** to Models (R3); regressions → **Remove from web; CLI/doctor internal commands** | Models ledger effective $/Mtok + cost/output trend; regressions internal via `tokenbadger performance`/`compare` | S4: effective $/Mtok + waste ranking present before economics section deleted |
| Sources tab + `/system/doctor` | **Remove from web; CLI/doctor internal commands** | Internal: `tokenbadger sources`, `tokenbadger doctor` | S10 trust: every surface still shows freshness/provenance without opening drawer |
| Glossary/jargon banners (the pre-R6 `index.html` banner markup, deleted in `8ad5dd5`) | **Delete** | Per-panel provenance lines (R0 component) | [§4](#4-jargon-banner-deletion-checklist-tied-to-r0-provenance-component) checklist: every deleted banner sentence has a provenance-line home |
| Explore cost toggle, era2 default, "Units" ribbons, coverage `display:none` (the pre-R6 `index.html`) | **Delete/fix** | Global range/tag/scope + freshness strip (R0); legacy `era2` alias retired or kept as deprecated alias mapping to tag scoping via CLI `--era` flag (R3 contract targets tags) | [§5](#5-label-fixes) label fixes |

Safety rule enforcement — each row ships in this order:

1. the replacement is live behind the new route;
2. the story-check runs against `collect`/`compare`/`performance` CLI numbers for the same window;
3. the old tab is hidden for one release (satisfied here by the R1–R5 landing sequence, PA-R6-6);
4. the old tab is deleted. No step 4 without step 2 signed off.

## 2. CLI-only disposition (PF ruling — overrules earlier drawer recommendation)

Per PF ruling ([§4](../web-experienced-user.md#4-open-questions-for-the-owner), [§6.6](../web-experienced-user.md#66-measurement-debugging--clidoctor-only-no-web-surface)): measurement debugging is CLI/doctor ONLY — no Operator drawer, no `#/operator` route. The earlier recommendation in this section to keep a collapsed drawer is withdrawn.

- **Internal commands (not public surface):** `tokenbadger quota` (prober detail, edges), `tokenbadger sources` (source catalog), `tokenbadger doctor` (diagnostics/coverage), `tokenbadger performance` / `tokenbadger compare` (calibration regressions, multipliers/Wilson CIs).
- **Data/endpoints retained** for agents + in-jail read-only snapshot use (see [§6](#6-what-must-not-be-deleted)).
- **Rule:** nothing CLI-only may be required to answer any story; if a measurement ever is, it gets promoted to a surface by a new design decision.
- **Verify:** Brief/Projects/Models/Cache render with quota/edges/calibration/sources panels absent and their endpoints disabled.

## 3. Redirect / deep-link migration for old hashes

Map (JS hash router, permanent, with deprecation notice for 2 releases, then silent):

| Old hash | New target |
|---|---|
| `#/explore` | `#/projects` (same range params carried) |
| `#/breakdown` | `#/brief` |
| `#/sessions` | `#/projects`; session-deep links → shared session-detail route |
| `#/performance` | `#/models`; `?view=providers` → `#/models?panel=providers`; `?view=speed…` → `#/models?panel=efficiency` (query-param form per R0 URL schema; R3 defines no subroutes) |
| `#/cache` | `#/cache` (Cache Lifetimes → new Cache surface; params carried) |
| `#/quota`, `#/edges`, `#/calibration`, `#/sources` | docs/CLI page listing exact internal commands: `tokenbadger quota`, `tokenbadger doctor`, `tokenbadger sources`, `tokenbadger performance`/`compare` |
| Unknown `#/*` | `#/brief` + "that view moved" notice listing the table in [§1](#1-disposition-table-per-existing-tabwidget) |

Shared range/tag/project params (`since/as_of/tag/project/model/provider`) forward unchanged (R0 URL contract). Analytics: log redirect hits for 2 releases, then silent (legacy window settled: 2 releases then silent); any old hash with >trivial hits gets its mapping revisited before the silent phase.

## 4. Jargon banner deletion checklist (tied to R0 provenance component)

Delete the pre-R6 banner markup (deleted in `8ad5dd5`) only when each fact has a panel home:

- [ ] grain (sdk/tokstats/legacy_tokrate/core/or-upstream, never pooled) → Models ledger row-group label + provenance line per panel
- [ ] tokStats `wait` ≠ TTFT → TTFT panel caption states first-content proxy + invalid-epoch discard
- [ ] prefill tax (observational, not causal) → context panel caption
- [ ] MEASURED vs PRIOR → calibration/doctor drawer only, not surfaces
- [ ] era1/era2 → tag bands on Cache/Models (no hardcoded eras; Principle 5)
- [ ] SDK openai-completions excludes cache from input (`compare.go:139`) → labeled on affected Cache rows
- [ ] day-precision provider sequences / switches lower bound → flapping panel header one-liner
- [ ] unknown ≠ zero; exit-2 partial labeled → global freshness strip + per-panel provenance (S10)

Each item: grep banner text, confirm zero remaining references outside per-panel provenance captions, then delete.

## 5. Label fixes

1. **Hardcoded "Nominal TTL 5.0m":** replace with measured t½/TTL from data or delete. Never ship a constant as a measurement. Already absent at `32d04e2` (R4 removed the Cache Lifetimes panel); R6 keeps it absent.
2. **"Units":** every axis/column states its unit (tokens, $, %, tok/s, ms/1k) or the label goes.
3. **Four cache denominators → one:** canonical = cached ÷ total input incl. cached, stated on the Cache trend; all other surfaces link to it instead of restating. SDK-convention rows carry the `compare.go:139` label.
4. **Cost sense on every $ (Principle 2 + [§7.2](../web-experienced-user.md#72-derivation-catalog-one-definition-per-number)):** every $ figure labeled with its sense — actual, shadow, or blended — plus the rate-card version (and subscription-model version where shadow/blended) inline in the caption/label; blended figures drill to actual + shadow components. Unknown-rate models "cost unknown", never $0.
5. **Coverage/freshness:** un-hide (the pre-R6 `display:none` is gone; `TestNoHiddenCoverage` asserts one visible strip per surface); always-visible strip "as of HH:MM · coverage X% · partial?" with stale sources named ("generations log: Oct 13").
6. **Floor adherence `n/a`:** zero floor requests renders `n/a`, never 100%.

## 6. What must NOT be deleted

- **Quota measurement data:** `quota_telemetry.jsonl`, `quota_edges.jsonl` (Era B ground truth), prober/edge/calibration/source **endpoints** (`/api/v1/quota/*`, `/quota/current`, `/quota/sources`, `/system/doctor`, `/performance/*`, `/sessions/*`, `/api/v1/explore/*` until consumers migrate). UI tabs move; data and diagnostics stay — agents rely on them.
- **Doctor diagnostics** and coverage/warnings/matched/limited fields: S10 trust depends on them; agent CLI/JSON parity (Principle 6) depends on them.
- **Route/generations evidence** even when stale: label stale, never zero-out or drop.
- **No keys, home paths, prompt/response bodies** anywhere (inventory hard rule) — cleanup must not "fix" provenance by leaking identifiers.

## 7. Acceptance checks

1. 9 tabs → 5 surfaces, no drawer, no operator route (+ shared session detail): no top-level Quota/Edges/Calibration/Sources tab, no `#/operator` route, no Operator drawer.
2. Every [§2](../web-experienced-user.md#2-the-stories) story S1–S8, S10 still answerable: run the story acceptance lines (30-sec brief, canonical totals match CLI, mix/efficiency/waste, cache trend + candidates, coordination rollups, drill-in-2-clicks) against new surfaces.
3. Safety rule: each retired tab has a signed-off story-check ([§1](#1-disposition-table-per-existing-tabwidget) table) predating its deletion.
4. No orphan endpoints: every API route has ≥1 consumer (surface or documented CLI/JSON agent contract); redirect map covers all old hashes; redirect-hit log reviewed before silent phase.
5. No jargon banner text remains outside per-panel provenance captions (grep).
6. Label fixes [§5](#5-label-fixes) all verified (TTL, Units, one denominator, cost-sense + card/subscription-model versions inline with blended drill-down, visible freshness, `n/a` adherence).
7. Partial/exit-2 evidence still labeled partial; unknown renders unknown everywhere.

## Implementation note (as built)

Landed 2026-10-22 in four slices, each with its own tests: `5ad0bab`
(redirect map + five-surface route table), `8ad5dd5` (the seven retired panels
and their dead JS), `110d08d` (the R3 review's copy corrections: waste empty
state, token-share note, `observations`, `mode` in the URL), and
`docs(web): document the CLI-only measurement path and the two-release expiry`
for the reference, the `--era` window and the doc re-points. The build order,
the per-row story checks and the gates are in
[the plan](r6-cleanup-plan.md); the retained-endpoint contract and the expiry
schedule are in [the internal CLI reference](../../reference/internal-cli.md).

Recorded deviations, both stated in the plan under the precedence rule:
`#/sessions` stays a **route** (only its nav link is gone), because the R5 list
is itself the S7 surface; and `style.css` keeps the retired `.xp-*`/`.pf-*`
rules, because `contrast_test.go` reads them — pruning CSS is a separate change
with its own test edits (plan [§1](r6-cleanup-plan.md#1-scope-non-goals-and-the-exit-gate) non-goal 7).

Provisional decisions as built: PA-R6-1 (redirects permanent; notice and hit
counter expire after two landed `web/static` releases), PA-R6-2 (`panel` is
scroll-only), PA-R6-3 (retired hashes redirect to `#/brief` with a command
notice; no `#/cli` page), PA-R6-4 (`--era` warns for the same window, then is
removed and errors), PA-R6-5 (`localStorage['tb.legacyHits']`, no endpoint),
PA-R6-6 (the R1–R5 landing sequence is the one-release hiding step).

### Acceptance run (2026-10-22)

Run at `bfeeda6` (task 4 landed). The binary was built once
(`go build -trimpath -o .yolo/durable/tokenbadger ./cmd/tokenbadger`) and the
live numbers below use one pinned window,
`--since 2026-10-14T00:00:00Z --as-of 2026-10-21T00:00:00Z --cache-dir
.yolo/durable/accounting-cache`. Each row is the design
[§7](#7-acceptance-checks) check with the plan's
[proving command](r6-cleanup-plan.md#12-acceptance-check--proving-command);
`S=cmd/tokenbadger/web/static` throughout.

| # | Check | Command | Observed |
| :-- | :--- | :--- | :--- |
| 1 | five nav links, six panels, no retired id, no operator marker | the plan's row-1 `test`/`rg` chain on `$S/index.html` | exit 0: 5 `nav-tab` links, 6 `<section id="tab-` panels (five surfaces + the session drill), 0 retired `data-nav`/`tab-` ids, 0 `href="#/operator"`/`operator-drawer`/`tab-operator` |
| 2a | Brief renders events + totals from `/api/v1/brief` | `go test ./cmd/tokenbadger -run '^TestBrief' -count=1` | `ok` (0.13s) |
| 2b | Projects UI payload == CLI `data` | `go test ./cmd/tokenbadger -run '^TestProjects(EndpointMatchesCLI\|CanonicalTotals)' -count=1` | `ok` (0.19s) |
| 2c | Models/Cache/Coordination/Session | `go test ./cmd/tokenbadger -run '^(TestModels\|TestCache\|TestCoordination\|TestSession)' -count=1` | `ok` (13.76s) |
| 2d | drill in 2 clicks, Back restores scope+scroll, route table | `node --test $S/sessions_drill.test.mjs $S/scroll_restore.test.mjs $S/nav_links.test.mjs` | 26 pass, 0 fail |
| 3 | every retired hash has a live target, a notice and a recorded story-check | `node --test $S/legacy_redirects.test.mjs` | 13 pass, 0 fail; the file asserts `LEGACY_REDIRECTS.length === 7` and that every target is `PAGES` or the drill route |
| 4a | no orphan endpoint | `go test ./cmd/tokenbadger -run '^TestEveryEndpointHasConsumer$' -count=1` | `ok`: all 34 registered `mux.HandleFunc` literals have a consumer — a `web/static/*.js` fetch or a row in [the internal CLI reference](../../reference/internal-cli.md) |
| 4b | redirect map covers all 13 pre-R6 routes | the same `legacy_redirects` run | 13 pass: 6 `PAGES` entries + 7 redirect sources, none chained |
| 5 | no banner text or banner class survives | `! rg -q 'Metric definitions\|Performance terms' $S/index.html && ! rg -q 'pf-glossary\|xp-glossary\|pf-grain-banner' $S/index.html $S/*.js` | exit 0 |
| 6a | TTL/Units/Nominal gone | `! rg -q 'Nominal TTL\|>Units<\|Nominal Pace' $S/ && ! rg -q "' units'\|\" units\"" $S/*.js` | exit 0 |
| 6b | cost sense, card versions, freshness, `n/a` adherence | `node --test $S/provenance.test.mjs $S/models_page.test.mjs $S/cache_page.test.mjs $S/brief_cards.test.mjs` and `go test ./cmd/tokenbadger -run '^(TestNoHiddenCoverage\|TestNoZeroForUnknown)' -count=1` | 27 pass, 0 fail; `ok` |
| 7 | partial/unknown still labeled | `go test ./cmd/tokenbadger -run '^(Test.*Partial\|TestNoZeroForUnknownModelsCost)$' -count=1` | `ok` |
| doc | docs clean | `uvx vantage-check check --strict docs/design/ui/r6-cleanup-plan.md docs/design/ui/r6-cleanup.md docs/reference/internal-cli.md docs/reference/web-url-state.md docs/design/ui/r3-models.md README.md` and `python3 scripts/check-doc-anchors.py` | 6 files checked, nothing to fix; anchors 751 ok, 12 skipped-external, 27 skipped-unresolved, **0 failing** |

Full-suite corroboration, same tree: `go test ./cmd/tokenbadger ./internal/...
-count=1` passes every package, and `node --test $S/*.test.mjs` is 208 pass /
0 fail.

**Live numbers, one pinned window.** Each retired panel's replacement prints a
number for the same window:

| Surface | Command | Observed |
| :--- | :--- | :--- |
| Brief (S1) | `tokenbadger brief --format json` | 15 events (`n`=15), `as_of` 2026-10-21T00:00:00Z, `partial:false` |
| Projects (S2) | `tokenbadger projects --format json` | 13 project rows; `known_cost` $0.3496 over 2905 sessions; 12 rows with unknown cost; top `projects/pi` blended $0.3496, share 100% of known cost |
| Models (S3/S4/S8-choice) | `tokenbadger models --format json` | 14 ledger rows; mix 7 daily buckets (9 series over 14 families); waste `rows:[]` with `cost_unknown:2396` and `below_floor:508` — the P2-1 empty state names the 2396; readiness `claimable:false`, `unknown_thinking` (n=1005); provider adherence `n/a` at `floor_requests:0` |
| Cache (S5/S8-flapping) | `tokenbadger cache --format json` | 7 daily buckets, first `hit_rate_pct` 96.44 on `cached/(input+cached)`; savings null with `no_metered_rows_with_known_cache` / `capacity_model_has_no_cache_rate`; flapping `sessions_total:0`, `null_reason:no_sessions_in_window`; cold-heavy `below_floor:484` |
| Coordination (S6) | `tokenbadger coordination --format json` | 0 runs, `empty` — no workflow-agent evidence in this window, reported as empty rather than zero |
| Performance (raw grain) | `tokenbadger performance --section speed --grain tokstats --format json` | `n_timed` 106514 of 107481 (528 discarded invalid); top row deepseek-floor p50 78.96 output tok/s, first-content p50 1291 ms |
| Quota / Sources / doctor | `tokenbadger quota status`, `tokenbadger sources`, `tokenbadger doctor` | `quota status` exit 0 (antigravity 0.0%, ai-usagebar source cached 12s); `sources` exit 0 (hashed source keys only); `doctor` exit 1 on two **live-data** audits — edge continuity (2 unmarked stale recovery jumps >2%) and fabricated-reset audit (4 pairs among 4928 edges). Recorded, not waived: those are findings about the recorded edge log, not an R6 surface, and the R6 check they support (retained endpoints, no orphan) is row 4a. |

## Settled (formerly open questions)

- **Q5 — SETTLED (PF ruling):** CLI-only for measurement debugging; no Operator drawer ([§6.6](../web-experienced-user.md#66-measurement-debugging--clidoctor-only-no-web-surface)).
- URL param names for the R0 global range contract (R6 implements, doesn't invent — confirm with R0 design).
- Legacy window settled: `?legacy=1` / redirect notices live for 2 releases, then silent.
