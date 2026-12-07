# R4 — Cache Surface: hit-rate trend, split, savings, flapping (S5 + S8-flapping)

Status: per-item design under [`docs/reference/web-experienced-user.md`](../../reference/web-experienced-user.md) ([principles](../../reference/web-experienced-user.md#principles-and-honesty-invariants), [five surfaces](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill), [global chrome](../../reference/web-experienced-user.md#global-chrome-and-design-system-constants)).
Depends on: R0 (global range/tag/project scope in URL, canonical shadow-cost, provenance/freshness component, append-only tag store). No built-in eras — owner's pinning history is tag data (e.g. `streamlake-pinned`), never hardcoded.
Bucketing: shared with Models mix trend — hour buckets for windows <48h, else day buckets. No smoothing control ships.

## 0. Denominator (stated once, on the panel header)

**Hit rate = cached input tokens / total input tokens including cached**, per bucket and for the window aggregate. Every widget on this surface uses this ONE denominator; the header prints it verbatim. SDK `openai-completions` convention (input excludes cached; `compare.go:139`) is labeled on each affected row/bucket tooltip, not in a banner.

## 1. Widgets

### 1.1 Hit-rate trend (primary)
- **Purpose:** Answer "did cache hold in this window?" at a glance (S5 30-second answer; S8 flapping context).
- **Renders:** single line of hit-rate per bucket across the global range; y-axis 0–100%; tag bands as shaded background regions with tag name on hover/click.
- **Derivation:** per bucket, `sum(cached) / sum(cached + uncached_input)` over in-scope evidence named per bucket (evidence source(s) listed: e.g. SDK observations, transcript cached tokens). SDK vs transcript cached tokens are never summed into one bucket; when both exist the panel uses separate series (or the stated precedence) and the active series is labeled. Window aggregate is token-weighted, never mean-of-buckets.
- **Tag-band rendering + tag-scope interaction:** bands from R0 tag store; click a band scopes the whole panel to that tag's range (URL-updated, reversible via chip ✕). **Differently-tagged regimes are never blended:** the aggregate line and window numbers recompute for the active scope only; when scope spans multiple tags, the trend shows per-bucket values with bands visible but the single window aggregate is replaced by per-tag aggregates listed side by side. No "era" label ships built-in.
- **Controls:** global range/scope only. No smoothing toggle (honest buckets only).

### 1.2 Total-vs-uncached split
- **Purpose:** Show volume behind the rate (a 99% rate on 10 tokens is not the story).
- **Renders:** stacked bars per bucket (uncached vs cached input tokens), same bucketing and x-axis as the trend (shared axis / aligned panels).
- **Derivation:** same token sums as 1.1; bar total = denominator. SDK-convention rows footnoted per bucket tooltip.

### 1.3 Savings card
- **Purpose:** "What was that hit rate worth?" under the blended model ([Principle 2 and derivation catalog](../../reference/web-experienced-user.md#backend-derivation-pipeline-and-catalog)): cache hits on metered routes save actual $; on subscription routes they save shadow $ / quota capacity, not cash.
- **Derivation:** per sense, `savings = Σ_cached_tokens × (uncached_rate − cached_rate)` at the **pinned rate-card version** named in the caption (e.g. "StreamLake floor card v<ver>: $0.150/$0.003/$0.600 per Mtok"). Models with unknown/no rate card are **excluded and counted**: caption reads "excl. N models, rate unknown" with the excluded cached-token volume stated. Unknown never renders as $0.
- **Renders:** two labeled figures — **actual $ saved** (metered routes) · **shadow $ saved** (subscription routes) — never one unlabeled "savings $". Caption carries card version, excluded count/volume, window. Links to Models ledger for per-model effective $/Mtok.

### 1.4 Flapping events list
- **Purpose:** S8-flapping home: is provider choice stable, and did instability plausibly fragment cache?
- **Lead metric:** **sessions-with->1-provider** (count + ratio over sessions in scope), from generations-log session provider sequences.
- **Secondary (labeled lower bound):** provider-switch count, captioned "lower bound — generations log is day-precision". First-seen new providers in window and cold-heavy sessions (lowest hit-rate sessions, min-token floor) listed below.
- **Derivation notes:** day-precision caveat in the list header, one line. Floor adherence (if shown) renders `n/a` at zero floor requests, never 100%.
- **Interaction:** each row links to session detail (R5 drill target); clicking a session preserves filter/scroll state with Back restoring it.

### 1.5 Candidates note (tier-2 honesty)
- **Static text under the events list:** "Correlation candidates — impact rows suggest, not prove, cache impact until session-keyed route logging exists (Open Q6). No miss↔switch join is claimed."
- Removed only when the session-keyed route log lands; then this section becomes causal attribution by a new design decision, not by relabeling.

## 2. Bucketing, controls, shared chrome
- Bucketing shared with trend ([Models surface](../../reference/web-experienced-user.md#five-surfaces-and-shared-session-drill) mix trend): hour <48h else day. Split bars share the trend's buckets and x-axis.
- Controls: global range chips + Custom datetime pair, Project/Model/Provider/Tag multi-selects, all URL-persisted (R0). No Cache-local filters except tag-band click-to-scope.
- Per-panel provenance line (R0): window · tag scope · grain/cohort · n (e.g. "7d · tag:streamlake-pinned · SDK grain · n=3,204 sessions"). Freshness strip names staleness explicitly — **stale generations log named** ("generations log: Oct 13 — flapping data stale") rather than reading as zero.
- Agent link per surface: exact CLI/JSON reproducing every number on screen (Principle 6).

## 3. Empty / partial / stale states
- **Empty:** "No activity in window." — never zeros.
- **Partial (exit-2):** data shown + "partial" in freshness strip; affected widgets keep provenance with reduced n.
- **Stale:** flapping section shows last generations-log date and "stale" label; trend/savings (SDK-sourced) unaffected but freshness strip still names the stale source. Unknown values render "unknown", never 0.
- **No-claim state:** where the route join is missing, candidates note stands in place of attribution; no heuristic grades or "insights".

## 4. API / CLI contract
- `tokenbadger report|compare` (JSON) exposes per-bucket `{bucket, cached_input, uncached_input, hit_rate}` with the denominator labeled in the payload; `performance --section providers|matrix` exposes `{sessions_multi_provider, sessions_total, switches_lower_bound, day_precision:true, generations_as_of}`; savings endpoint/field exposes `{savings_actual_usd, savings_shadow_usd, rate_card_version, excluded_models, excluded_cached_tokens}` (actual + shadow components, each labeled).
- Tags: R0 CLI `tags add/list` (append-only; agent-written, owner override); read API `GET /api/v1/tags` consumed by band rendering and scoping. Web UI consumes the same numbers the CLI prints — no screen-only math.
- No keys, home paths, or prompt/response bodies in any payload or view.

## 5. Acceptance checks (S5 statement)
1. Owner can say "hit rate held 97.7–98.2% all week, worth ~$X" from this surface alone, with denominator, card version, and as-of visible.
2. On a bad day the candidate causes (multi-provider sessions, new provider, cold-heavy sessions) appear on the same screen labeled "candidate", with the day-precision caveat attached.
3. Scoping to a tag recomputes every number; multi-tag spans never produce one blended stability number.
4. An agent reproduces every displayed number via the [§4](#4-api--cli-contract) contract without scraping the screen.

## 6. Settled by principles
- Settled — Q6 two-tier now (PA): ship trend + labeled candidates; session-keyed route log is a separate later project, not blocking S5. Candidates note stays.
- Settled — tags append-only JSONL durable (PB): supersede/tombstone corrections; band rendering uses current state. Depends on R0 store.
- Settled — cold-heavy min-token floor = shared R0 global constant (PD): same 1k floor as Models waste ranking.

## 7. Implementation note (as built)

Shipped by the build plan in [r4-cache-plan.md](r4-cache-plan.md), whose
[§10](r4-cache-plan.md#10-pa-provisional-decisions-recorded-here) records the ten
PA-provisional decisions this implementation rests on.

- **Derivations** (`internal/derive`, no new import): `Cache` is the assembler
  (one `additiveRows` pass, the same rows handed to every sub-function);
  `CacheTrend`/`cacheTrendOf` own the buckets and the split (one `CacheBucket`
  struct, PA-5); `CacheSavings` is catalog 7; `CacheFlapping` is catalog 8, with
  `FirstSeenProviders` the one spelling of "new provider" (Brief is its other
  reader) and `provider.AnalyzeSwitching(filtered, EraAll)` mapped by the caller
  (PA-1, `derive` never imports `provider`). `CacheBands` clips each current tag
  record to the window and the payload's `axis` states the bounds the trend, the
  bands and the split share.
- **Consumers:** `GET /api/v1/cache` (`cmd/tokenbadger/cache_web.go`) and
  `tokenbadger cache --format json|text` (`cmd/tokenbadger/cache.go`) call the
  same `buildCache` and serialize the same envelope, so a UI-only number cannot
  exist.
- **The rival denominator is gone:** `aggregate.CacheEfficiency`, its
  accumulation and `Insights.Cache` were deleted and `aggregate.SchemaVersion`
  went 2 → 3, so `data.cache` is absent from the insights payload. `insights`
  and the Explore insights card link to `#/cache` instead of restating a rate.
- **Surface:** `web/static/cache.js` mounts the five renderings over the payload;
  `#/cache` has no page-local URL param (PA-9) and the retired Cache Lifetimes
  `vendor` selector is gone from `url_state.SPECS` (PA-8). The
  `/api/v1/quota/cache-lifetimes` endpoint and the quota CLI's cache sections
  stay in the tree for R6.
- **What R4 does not delete, and does not display:** the session-cache grain's
  `cache_hit_rate_pct` stays in `cmd/tokenbadger/web.go`'s
  `GET /api/v1/sessions/repo` and `GET /api/v1/inference-sources` payloads as
  agent-facing data (PF keeps data endpoints), but no R4 surface prints it as a
  cache hit rate: the Sessions repositories table, the repository drilldown
  hero, Explore's repo detail and the Inference sources card link `#/cache`
  instead. Those panels are R6's to retire, and the same clause covers
  `internal/quota` and `/api/v1/quota/*`.
- **Deviation from the plan's file map:** the savings card's hover states the
  arithmetic from the payload's own operands instead of calling
  `Provenance.hoverLine`, because no `pricing.Explain` block is attached to
  catalog 7 — the savings figures are a rate delta, not the disjoint
  metered/subscription cost `Explain` describes, and inventing one would be a
  second pricing sense. The click-through explain therefore stays absent until a
  savings-shaped explain is designed.
