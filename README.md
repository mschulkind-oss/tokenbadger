# TokenBadger

**A live, performant, ongoing SQLite indexer and query engine for LLM spend, quota, and inference performance** — across agents, providers, payment regimes, and machines.

TokenBadger is **not** a one-shot log-scraping script. A background indexer incrementally tails local agent stores into a persistent WAL-mode SQLite ledger (`ledger.sqlite`), keeping usage, pricing, quota windows, and coordinator attribution continuously up to date so CLI dashboards (`spend today --watch`), time-series queries (`ledger series`), and web views answer in milliseconds without rescanning disk.

- **Live & incremental**: file-watching collector (`fsnotify` + byte-offset cursors) with coalesced single-writer SQLite commits and zero-flicker live TUI/CLI watchers.
- **Queryable & portable**: SQL-backed usage ledger supporting instant breakdowns by project, repo, coordinator, model, billing channel, and time window — plus portable `ledger export` / `ledger merge` across machines.
- **Multi-regime accounting**: models metered APIs (Bedrock, OpenRouter, DeepSeek), subscription quotas (Claude 5h/weekly, Copilot, Codex, Gemini, Antigravity, Meta Muse), and gateways on one normalized scale.
- **Content-free & zero-interception**: observes only metadata and usage records already on disk — no proxy in the request path, no prompts or responses stored.

See [the charter](docs/charter.md) for the four pillars and scope boundaries.

![TokenBadger spend today CLI watcher showing live billed USD across Bedrock and GitHub Copilot, Claude plan 5-hour and weekly quota bars, project and model rankings, share bars, and hourly sparklines](docs/assets/spend-today-hero.png)

## Install

### Homebrew (recommended)

```bash
brew install mschulkind-oss/tap/tokenbadger
```

### Go

```bash
go install github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger@latest
```

### From source

```bash
git clone https://github.com/mschulkind-oss/tokenbadger
cd tokenbadger
mise install
just install
```

### Local dev with synthetic demo data

Try the CLI watcher or live-reload web dashboard backed by deterministic synthetic data (no local agent stores, ledger, or credentials read):

```bash
just dev-spend              # flicker-free `spend today --demo --watch` CLI watcher
just dev                    # http://127.0.0.1:8099 web dashboard with synthetic demo data
just dev 8099 live          # http://127.0.0.1:8099 web dashboard against real local stores
just screenshot-hero        # regenerate docs/assets/spend-today-hero.png from `spend today --demo`
```

## What this is

This repo is for answering, after the fact, what inference was actually used and what it cost. The evidence is scattered: the coding agents in play (Claude Code, pi, Copilot, Codex, Gemini, OpenCode) each write their own local store with its own schema and its own idea of what a token is, and the providers behind them sit in different payment regimes.

Three regimes have to be modelled together, because one session's evidence can span all of them:

- **Metered API keys** — billed per token, so a dollar figure is derivable even when the client did not record one.
- **Subscription plans** — Claude Max/Pro, ChatGPT-backed Codex, Copilot, Gemini: usage against an allowance, with no per-request dollar to record.
- **A marketplace gateway** — Kilo's OpenAI-compatible gateway, which prices third-party model paths that the local harness may not know about.

What a number *means* depends on which regime paid for it, so the regime has to be recorded alongside the count. The working hypothesis is that an event carries an actual cost where one exists, a shadow cost priced at API rates where it does not, and the regime of the credential that paid.

The approach is deliberately offline: read what the agents have already written to disk, and reconcile that against whatever the providers expose. It is not an interception layer; see [Non-goals](#non-goals).

## Status

**Live and in daily use.** Both the persistent SQLite usage ledger (`internal/ledger`, `spend`, `spend today --watch`, `ledger sync/status/series/coordinators/export/merge/reconcile/wire`) and the offline multi-store collector (`collect`, `report`, `performance`, `quota`, `pricing`, `web`) ship in a single Go binary. Pricing runs through `internal/pricing` (schedule-aware rate cards, Bedrock CUR2 backtesting, Personal Pricing Index, and blended actual + subscription shadow cost).

- **[docs/reference/sqlite-usage-ledger.md](docs/reference/sqlite-usage-ledger.md)** — the persistent SQLite usage ledger reference (schema, incremental sync, single-writer lock, repricing, export/merge).
- **[docs/reference/usage-ledger.md](docs/reference/usage-ledger.md)** — the event model, per-field fidelity, reconciliation, and multi-machine portability; the offline reporting surface is in [usage report reference](docs/reference/usage-report.md).
- **[roadmap.md](roadmap.md)** — the routing table: what is shipped, what is active, what is parked.

### Optional local wire-usage fallback (`pack/yeet-tap/`)

On Linux hosts, an optional, 100% local, signed-out `yeetd` eBPF TLS uprobe tap ([`pack/yeet-tap/`](pack/yeet-tap/README.md)) can observe unlogged LLM API calls (`curl`, ad-hoc scripts, unsupported agents) off the request path without any proxy, cloud login, or prompt/credential storage. It appends content-free usage metadata to `<state_dir>/wire-usage.jsonl`, which `tokenbadger` ingests into `ledger.sqlite` (`wire_events`, schema v9) and reconciles 1-to-1 against local transcripts (`request_id` then `(model, ±5s, input, output)`):

```bash
tokenbadger ledger wire ingest           # manual ingest + reconcile (activity service also auto-ingests every 30s)
tokenbadger ledger wire status --days 7  # wire-vs-local coverage %, unlogged USD, and agent/provider/model breakdown
tokenbadger doctor                       # checks optional wire-tap health (PASS when uninstalled or on macOS)
just test-yeet-tap                       # cross-platform pure-JS parser unit tests (7 providers + secret-canary checks)
```

Known v1 blind spots (container TLS, Go `crypto/tls`, HTTP/3 QUIC, and non-streaming responses `> 32 KiB`) are surfaced explicitly rather than hidden; see [docs/reference/yeet-wire-usage-stack.md](docs/reference/yeet-wire-usage-stack.md).

The only prior work on this project is a 2026-09-20 research prospectus written in a single Claude Code session. [docs/research/prior-prospectus.md](docs/research/prior-prospectus.md) preserves it verbatim and marks the body unverified; the session transcript it was extracted from is inventoried in [docs/reference/local-sources.md](docs/reference/local-sources.md).

## Usage CLI

Run `go run ./cmd/tokenbadger report` for a JSON report with no network requests. Use `--format text` for a summary, `--providers` to request fresh provider observations with environment keys (`KILO_API_KEY`, `OPENROUTER_MANAGEMENT_KEY`, `OPENROUTER_API_KEY`, `DEEPSEEK_API_KEY`), and `--out PATH` for an atomically replaced mode-0600 output file. `--home PATH` (repeatable) replaces default discovery with explicit agent-home roots; `--no-default-homes` disables defaults even when no explicit root is given. `--as-of YYYY-MM-DDTHH:MM:SSZ` fixes the reporting clock and excludes later local observations. No key files are read. Exit status 0 means no requested source failed; 2 means partial or empty searched scope; 1 means invalid arguments or output failure. JSON schema version 3 includes local token summaries, source coverage, warnings, separate billed provider days and conservative reconciliation findings. Local actual dollars are unavailable, not zero; a billed provider day is never assigned to a local repository. See [measured QA and limitations](docs/qa/usage-automation.md). The session-scan and collector roots these commands use are configuration-driven, and the probe parser now reads the multi-window `metrics[]` array; the 5-step durable-root resolver and state ownership rules are in [the architecture reference](docs/reference/tokenbadger-architecture.md#durable-root-resolver), and workspace discovery bounds are in [discovery walk bounds](docs/reference/discovery-walk-bounds.md).

### Comprehensive repeated collection

Use the comprehensive collector for automation across all accessible recognized
host and jail stores. It reads no credentials and makes no network calls:

```bash
umask 077
go build -o .yolo/durable/tokenbadger ./cmd/tokenbadger
.yolo/durable/tokenbadger collect --cache-dir .yolo/durable/accounting-cache
.yolo/durable/tokenbadger collect --repo example-repo --cache-dir .yolo/durable/accounting-cache
```

Schema 3 separates `request_summaries` (provider and accounting grain), newest
`requests`, and cumulative `workflow_agents`. `matched_local_units` excludes
workflow aggregates; Copilot units are model segments, not requests. Request
evidence has a `disposition` and a shared hashed `identity_key`. Views labeled
`ambiguous_identity` are nonadditive: summaries exclude their counters and unit
counts, expose `conflicted_views`, and count their fields as unavailable. The
matched/detail counts include evidence views, not an exact logical request count
when conflicts exist. Distinct request keys identify views of the shared identity.
Collect defaults to complete detail (`--limit 0`); an explicit row cap affects
transcript and SDK details independently, never their summary populations. Workflow
entries carry hashed run, agent, call and session keys, spans, status, nullable
counters and explicitly unavailable request timing **for cumulative agents**.
Separate committed workflow `requestObservations` do contain SDK usage/timing;
agent histories are not usage records. Schema 3 exposes paired `sdk_observations`,
independent nonadditive `sdk_request_summaries` and `evidence_coverage`. Required
SDK zeros remain unknown; replay is not another request. Core opt-in transport
attempts are explicitly uncollected, even when SDK activation health says enabled.
Recorded workflow cost is
source-reported, not verified billing. Do not add aggregate entries labeled
`raw_cross_check`, `duplicate_snapshot`, `ambiguous_overlap`,
`ambiguous_call_overlap`, `historical_unavailable` or `usage_unavailable`.

Discovery includes dotted/undotted agent homes, nested Pi sessions, version-1
subagent transcripts, legacy and committed version-2 workflow records, repo Pi
stores and bounded recognized worktree containers. Coverage and warnings expose
unsupported formats and inaccessible stores; this does not claim all installations
or lifetime traffic. `report` schema 3 also exposes separate workflow agents.

The optional private cache stores normalized accounting/evidence only, with
one-way identity projections rather than raw session/request/process IDs.
Workflow cache v7 and transcript cache v4 invalidate older projections. Every
invocation
rediscovers and stats sources; appends, truncations and replacements rebuild files.
`--revalidate` forces parsing; omitting `--cache-dir` disables caching. Collection
statistics distinguish parsed/reused files and bytes; reuse is freshly verified
filesystem metadata, not a fresh provider observation. There is no cache-only
mode, daemon or append cursor. See [collector QA](docs/qa/comprehensive-collector.md)
for measured latency and limits.

### Repeatable workload-matched route report

After building, two local commands collect globally with safe cache and report
from **complete**, untruncated evidence (no network or paid model calls):

```sh
umask 077
.yolo/durable/tokenbadger collect --cache-dir .yolo/durable/accounting-cache --limit 0 > .yolo/durable/all-evidence.json
.yolo/durable/tokenbadger compare --input .yolo/durable/all-evidence.json --grain all --format text > .yolo/durable/route-comparison.md
```

Retain code-2 artifacts: partial/insufficient evidence still produces valid output.
Use `--format json` for full machine metrics, identical `--since`/`--as-of` for a
fixed UTC cohort, `--grain all` for separate SDK and legacy timing strata. The
tracked comparison exposes counts, metric exclusions, boundary-compatible p50/p90,
weighted rates and workload bins; it does not pick a magical provider speed winner.
Raw sessions with SDK evidence are conservatively excluded, not added twice.
`scripts/bench-metrics.py --input ... --json` delegates to the same CLI; legacy
style/cost/gap modes fail explicitly instead of using a divergent scanner.
See [schema and comparison contract](docs/reference/request-evidence.md),
[producer research correction](docs/research/workflow-request-evidence.md), and
[regression/integration QA](docs/qa/request-evidence.md), and the
[fresh measured report](docs/research/route-performance-2026-10-03.md).
For the remaining producer/deployment requirements, see the
[explicit capture checklist](docs/research/comparison-capture-checklist.md).
Comparison readiness appears before speed tables; requested thinking recovered
from session ancestry is not the serialized setting sent to the API.
The measured warm repeat took about 17 seconds globally and 2 seconds for music;
initial collection/cache migration took several minutes globally.

### Recent request usage and timing

```bash
go run ./cmd/tokenbadger sources --repo example-repo
go run ./cmd/tokenbadger requests --repo example-repo --limit 20
go run ./cmd/tokenbadger requests --repo example-repo --since 2026-10-02T20:00:00Z --limit 100
```

`sources` lists existing automatically discovered agent homes as hashed source
keys and supported store kinds without reading transcripts or exposing paths. Discovery scans configured session roots and repo-local agent homes, regardless of gitignore rules. `--repo` selects
an exact label (such as `code/example-repo`) or basename **before** scanning.
`--home` overrides default discovery; explicit homes are labeled `LOCAL`.

`requests` returns the newest requests first, defaults to Pi and the last 24
hours, and accepts `--agent all`, `--since`, `--as-of`, and `--limit`. Time bounds
are inclusive. The JSON output includes token usage, stable hashed session and
request keys, source coverage, warnings, the total matching count, and whether
the output limit omitted matches. No prompt content, credentials, raw identifiers,
or provider response bodies are emitted. Build the CLI once for repeated checks;
Pi scans skip installed packages and caches. Use `--cache-dir` on `requests`
for unchanged-file reuse too. The output limit does not limit scan work.

Supported fork `tokRate` schema 1 fields appear under `performance`, preserving
recorded timing boundaries and calculated rates. These are **client-derived**:
calculated locally, not independently verified provider decode measurements.
Missing timing is omitted, not reported as zero. Compare like-sized prompts and
outputs on the same model and route before attributing speed changes. See
[agent instructions](AGENTS.md) for the default investigation procedure.

### One-shot hermetic run summary (`run-summary`)

For isolated agent homes (for example automated runs or benchmarks), `tokenbadger run-summary` performs a hermetic, read-only, single-pass rollup of tokens, canonical cache hit rate and `<5m` cold drops, unpooled TTFT, and user-derived PPI pricing without reading host user config or writing cache files:

```bash
tokenbadger run-summary --home /tmp/run-home --format json
tokenbadger run-summary --home /tmp/run-home --agent agy --ppi-shape-file shape.json --format text
```

- **Flags:** `--home DIR` (repeatable, disables defaults), `--no-default-homes`, `--agent all|pi|claude|claude-projects|codex|copilot|gemini|agy`, `--ppi-shape run|none`, `--ppi-shape-file PATH` (incompatible with `--ppi-shape none`), `--ppi-anchor MODEL`, `--card-version VER`, `--since RFC3339`, `--as-of RFC3339`, `--format json|text`, `--help`.
- **Exit codes:** `0` (`>= 1` additive observation), `1` (`0` additive observations; still writes valid JSON/text to stdout), `2` (invalid flags, unreadable shape file, unknown anchor/card, or encoding error; diagnostic on stderr). See [docs/reference/run-summary-cli.md](docs/reference/run-summary-cli.md) for the schema v1 contract and metric definitions.

### Explore aggregates: breakdown, insights, and the retained endpoints

One shared aggregation core (`internal/aggregate`) computes every number, so
the CLI and the Explore endpoints agree by construction. An **additive unit** is
one evidence view counted toward totals (conflicting views and nonadditive SDK
request evidence are excluded and named in `caveats`). **Granularity** is the
period bucket size (`month|day|hour`); **group-by** is the per-bucket dimension
split (`repo|model|provider|agent|role|model-type`). A **snapshot** is the one
shared evidence scan the server holds for 120 seconds; drilldown filters apply
on top of it, and its age travels in the `X-Snapshot-At` response header
(rendered as a "data as of" badge).

```bash
go run ./cmd/tokenbadger breakdown --granularity month --group-by repo --format json --since 2026-09-01T00:00:00Z
# identical scope, upper-bounded: --as-of 2026-10-01T00:00:00Z
# narrow exactly: --repo X --model X --provider X --agent X --role X --model-type X
go run ./cmd/tokenbadger insights --format text --since 2026-09-01T00:00:00Z
go run ./cmd/tokenbadger session-cache query --repo example-repo --json
```

`breakdown` answers period buckets with a per-bucket dimension split;
`insights` answers top drivers, mix shift, anomaly days, and expensive
sessions, each with its coverage/era caveats. Its payload is schema v3: the
`cache` key left it, because the one cache rate is `tokenbadger cache` (cached ÷
total input including cached). Filter matches are exact. Every subcommand answers `--help` and prints usage with exit 1 on bad
flags. R6 retired the web **Explore** tab: `#/explore*` redirects permanently
to `#/projects`, and the same core is served to agents at
`GET /api/v1/explore/{breakdown,buckets,detail,insights}` (the retained
endpoint contract is [the internal CLI reference](docs/reference/internal-cli.md)). WebSocket clients at `/api/v1/ws` send a
`subscribe` envelope (plans, repos, sections) after connect and receive only
their projected deltas plus section snapshots; oversized edge bursts arrive
with `truncated:true` and a `resume_edge_id` to continue from. See the
[overhaul design](docs/archive/token-badger-overhaul.md) for the historical contract.

### Priced dollars, tags, and the web read API

One repricer (`internal/pricing`) turns tokens into dollars, so
`report --show-cost` and `GET /api/v1/costs/price` agree by construction. A
row is priced through exactly one mix: metered usage fills `actual_usd`
(a reported bill, else the pinned card), subscription usage fills
`shadow_usd` (`fee_usd ÷ capacity_tokens` at 100% utilization), and
`blended_usd = actual + shadow` over **different** usage. Unknown data is
`null` with a named reason, never `$0.00`.

```bash
go run ./cmd/tokenbadger report --show-cost --format json --since 2026-10-14T00:00:00Z --as-of 2026-10-21T00:00:00Z
# scope the cost block (token totals stay unfiltered): --tag X --model X --provider X
# pin a card: --card-version streamlake-floor@2026-10-21
```

`tokenbadger projects` and `GET /api/v1/projects/summary` are the one project
ranking: the same `derive.Projects` rows in the same envelope, per repo, with
`blended_cost`/`actual_cost`/`shadow_cost`, the token split, sessions, share
of known cost and the previous-equal-window delta. Unknown cost is `null` with
a reason; text mode prints `unknown` and never `$0.00`.

```bash
go run ./cmd/tokenbadger projects --format json --since 2026-10-14T00:00:00Z --as-of 2026-10-21T00:00:00Z
go run ./cmd/tokenbadger projects --format text --project alpha
```

`tokenbadger brief` and `GET /api/v1/brief` are the one windowed brief
(catalog entry 11): `derive.Brief` emits window totals against the trailing
median of seven same-length windows, top 3 projects (share of **known** cost,
with `known_cost`/`unknown_rows` beside it) and sessions, peak concurrency from
observation-timestamp intervals (`session_intervals_v1`, zero-length sessions
counted), and the ranked event feed (`cost_anomaly`, `cache_drop`,
`new_provider_first_seen`, `multi_provider_session`, `tag_created`) with a
pre-scoped link per row. Event types the run cannot compute are listed in
`events_omitted` with a reason. Unknown is `null`, never `$0.00`.

```bash
go run ./cmd/tokenbadger brief --format json --since 2026-10-14T00:00:00Z --as-of 2026-10-21T00:00:00Z
go run ./cmd/tokenbadger brief --format text --project alpha
```

`tokenbadger models` and `GET /api/v1/models` are the one Models payload:
`derive.Models` returns the model mix per bucket (hour under 48h, else day),
the ledger (share of tokens / known cost / sessions, the metered effective
$/Mtok, per-grain completion tok/s p50·p90, the cost-per-output sparkline),
the waste ranking (top sessions by cost per output token, the 1k output floor,
one cost sense at a time), provider choice (share, consequence, floor
adherence) and the comparison-readiness slot. `--grain` names one timing grain
(default: the most-populated; `all` resolves, never merges), `--sense` picks
the waste ranking's cost sense (`shadow` default, or `actual`). Text mode
prints `unknown`/`insufficient_n` for nulls, never `$0.00`.

```bash
go run ./cmd/tokenbadger models --format json --since 2026-10-20T00:00:00Z --as-of 2026-10-21T00:00:00Z
go run ./cmd/tokenbadger models --format text --grain tokstats --sense actual --project alpha
```

`tokenbadger cache` and `GET /api/v1/cache` are the one Cache payload
(catalog entries 6, 7 and 8): the hit-rate trend over **one** denominator —
`cached ÷ total input including cached`, printed verbatim — the total-vs-uncached
split over the same buckets, savings at the pinned card, and flapping. Buckets
are hours under 48h and days otherwise; the window rate is token-weighted over
all rows, never a mean of buckets. Savings are two labeled figures: `actual`
(cached × the card's uncached−cached rate delta) and `shadow`, which is `null`
with `capacity_model_has_no_cache_rate` because the subscription capacity model
prices cached and uncached tokens alike — a model whose rate is unknown is
excluded, named and counted, never priced at `$0`. Flapping leads with
`sessions_multi_provider` (order-free) and prints switches as a day-precision
**lower bound**; first-seen providers and the coldest sessions follow, and the
tier-2 candidates note stands in place of a miss↔switch join until
session-keyed route logging exists. A tag scope narrows every number; two or
more tags emit per-tag aggregates and no single window rate. Unknown is `null`
with a reason, never `0`/`0%`.

```bash
go run ./cmd/tokenbadger cache --format json --since 2026-10-20T00:00:00Z --as-of 2026-10-21T00:00:00Z
go run ./cmd/tokenbadger cache --format text --tag streamlake-pinned --card-version streamlake-floor@2026-10-21
```

`tokenbadger coordination` and `GET /api/v1/coordination/{rollups,runs,runs/<runKey>/lanes}`
are the one Coordination payload (catalog entry 10): `derive.Coordination` groups
`workflow_agents` by run (interval intersection for the window, included lanes
summed, non-included lanes counted and never summed), sweeps lane intervals for
peak concurrency (`run_lane_intervals_v2`), splits coordinator from worker on the
SDK frame ancestry that exists (transcript rows are `role_unknown` and enter
neither segment), counts retries once per distinct invocation with replays and
conflicts excluded and named, and folds the outcome mix from **paired**
observations only (`ok` = closed without error; open/close-only rows move no
percentage). Each run and lane carries one blended dollar; the SDK total is a
cross-check column beside the transcript total, never added to it. There is no
success, quality, effectiveness or health score, because the evidence cannot
support one. The **Coordination** page (`#/coordination`) is the same payload:
a six-cell rollup strip (each cell prints its own denominator), the per-project
coordination-share table and the per-run table, whose rows expand **in place**
to their lane rows (no modal, no route change). Unknown is `null` with a reason,
never `0`/`$0.00`.

```bash
go run ./cmd/tokenbadger coordination --format text --since 2026-10-14T00:00:00Z --as-of 2026-10-21T00:00:00Z
go run ./cmd/tokenbadger coordination --format json --view lanes --run <runKey>
go run ./cmd/tokenbadger session --key <sessionKey> --format text
```

Every outlier drills into one **session detail** (`#/sessions/<key>`, and
`GET /api/v1/sessions/<key>`): the header's project, model(s), window, tokens by
type, the one cache split and the blended dollar, the request timeline with one
row-group per grain (`timing n/a (grain)` where that grain has no timing), and
the lane tree for a workflow session. It is vitals only — no prompt, response,
transcript or path — and the key is the collector's stable 24-hex
`session_key`. `#/sessions` is the scoped list the outliers' scope-only links
land on; every link into the detail carries the arrival scope, and Back restores
the prior view including scroll position.

Subscription capacity is configuration, never code. Add an entry to the
config file (`tokenbadger config get quota.db_dir` shows the config dir's
neighbour file) and the shadow side prices it; without one the shadow is
`null` with `capacity_unknown`, and `blended` is `null` with it:

```jsonc
"pricing": {
  "subscriptions": [
    {"route": "codex", "fee_usd": 200, "period": "30d",
     "capacity_tokens": 721000000, "models": ["gpt-5.1-codex"],
     "measured_at": "2026-10-01T00:00:00Z", "source": "owner"}
  ]
}
```

Tags are owner/agent annotations in an append-only JSONL store, written only
by the CLI and read by the web API (`GET /api/v1/tags`). In the jail the
default durable dir is read-only, so point `tags.path` (or `--path`, or
`web --tags-path`) at a writable directory:

```bash
tokenbadger tags add --slug streamlake-pinned --label "Pinned to StreamLake" \
  --since 2026-10-07T18:12:00Z --notes "floor prioritized list"
tokenbadger tags list --format json
tokenbadger web --port 8080 --no-autosync --tags-path /path/to/tag_annotations.jsonl
```

The URL grammar every tab reads is in
[web URL state](docs/reference/web-url-state.md); the pinned card versions are
in [rate cards](docs/reference/rate-cards.md).

### Performance analytics: speed, context, TTFT, providers, matrix

One shared speed core (`internal/aggregate`) computes every number, so the
CLI and the Performance endpoints agree by construction. A **grain** is one
timing stratum with its own client-derived boundary
(`sdk` / `tokstats` / `legacy_tokrate` / `core` / `or-upstream`); grains are
never pooled — each section names its grain and boundary inline. **Prefill
tax** is the OLS regression slope `ms_per_1k_prompt_tok` (completion time per
thousand prompt tokens); **first-content** is the TTFT proxy at the grain's
boundary (`first_content_ms` — `tokStats.wait` is never labeled TTFT).

```bash
go run ./cmd/tokenbadger performance --section speed --grain tokstats --format json
# sections: speed|context|ttft|providers|matrix|all; tag scoping: --tag SLUG
# (the era split is a tag now; --era era1|era2|all is deprecated and warns
# that it expires in 2 releases)
.yolo/durable/tokenbadger openrouter timing --days 7 --durable-dir .yolo/durable
```

`performance` answers per-model × provider speed profiles (completion
p50/p90, output tok/s), context-size bins with prefill-tax regression,
TTFT-vs-generation decomposition, upstream provider share and switching
(era-split at 2026-10-07T18:12:00Z), and the cross-provider matrix. Upstream
sections read the durable generations/timing logs; without fetched timing the
matrix prints a structured `not_fetched` section naming the exact command.
Generations carry day precision only, so same-midnight switch counts are an
order-dependent lower bound. R6 retired the web **Performance** tab:
`#/performance*` redirects permanently to `#/models` (the efficiency panel, or
the providers panel for `?view=providers`), and the same core is served at
`GET /api/v1/performance/{speed,context,ttft,providers,matrix}`. Per-grain
detail is `tokenbadger performance`, and the retained endpoint contract is
[the internal CLI reference](docs/reference/internal-cli.md). See the
[performance analytics reference](docs/reference/performance-analytics.md) for the contract.

## The measured problem

The design is motivated by three blind spots, each confirmed by reading this machine's own stores rather than by reasoning about what should be there. [docs/reference/local-sources.md](docs/reference/local-sources.md#the-three-measured-blind-spots) records the commands, counts, and quoted fields; the short version:

- **Zeroed tokens behind an intact schema.** Claude Code transcripts recorded through the wire-bridge to the marketplace gateway keep the Anthropic `usage` shape but zero its input and cache fields: on all 26 assistant records `input_tokens`, `cache_creation_input_tokens`, and `cache_read_input_tokens` are `0`, and only `output_tokens` carries a value. A scraper that trusts the schema reports a partial number as if it were the bill — and Claude's own `cost-state` record offers a third, unexplained output-token total for the same session, so there is no local figure that can simply be believed.
- **Complete tokens with no price.** pi's transcripts on the same path keep full fidelity — input, output, cache read, reasoning, total — but record `cost.total` of `0` for the marketplace model, because the harness price catalogue has no entry for the provider/model pair actually in use. The two agents thus offer disjoint halves of one answer: tokens without prices, and a price concept with zeroed tokens.
- **Nothing recorded at all.** Copilot's local stores carry no per-request token or cost data: the session database has no token, usage, cost, or model column, and the event stream's only token-shaped fields are compaction bookkeeping and a tool-result truncation budget. For Copilot there is nothing on disk to scrape, so any figure has to come from the provider.

The first two are not accidents of those agents. The [wire-bridge](docs/reference/environment.md#what-the-bridge-does-and-does-not-preserve) reports streamed input tokens as zero, never carries cache fields, and forbids the body logging and caching that recording usage would require — so the in-path chokepoint is both lossy and closed to instrumentation. That is why this project reads from the side.

## Non-goals

On 2026-09-21 the project owner ruled the primary goal to be **post-hoc analysis**, not quota watching, and directed that the design not centre on live enforcement, budget gates, rate-limit pacing, or redirecting traffic mid-flight. What follows is recorded so it is not re-opened by accident; each item names its own basis.

- **Not a quota watcher.** Tracking plan percentages, session windows, or remaining allowance is explicitly deprioritized and is not the centre of the design — this is the ruling.
- **Not a rate-limit pacer.** A post-hoc ledger sees a request only after it has completed, so nothing here throttles, queues, or schedules requests; this follows from the post-hoc goal rather than standing as a separate ruling.
- **Not an in-path proxy or enforcement point *for this ledger*.** No gateway, no traffic interception, no budget gates — a consequence of the post-hoc goal, since a ledger that reads history sees a request only after it has completed. This is a scope decision, not a prohibition: the wire-bridge's contract forbids extending *it* into a gateway and forbids the body logging and caching that recording usage there would need, which is why this project reads from the side. **Enforcing which models an agent may call is a different need, settled as out of scope for the ledger in [OQ-7](docs/reference/usage-ledger.md#why-its-this-way).** If a gateway is ever adopted for that policy, the ledger must still produce every number with no gateway running.

## Where to start reading

1. **[docs/reference/local-sources.md](docs/reference/local-sources.md)** — the measured evidence: which local stores exist, what each carries, and the three blind spots. Start here for the proof.
2. **[docs/reference/environment.md](docs/reference/environment.md)** — where inference flows, the two chokepoints, the credential and billing regimes present, and why the post-hoc route is the honest one.
3. **[docs/reference/usage-ledger.md](docs/reference/usage-ledger.md)** — the as-built usage-ledger reference.
4. **[docs/research/](docs/research/)** — the surveys the design rests on: the prior-art landscape ([prior-art.md](docs/research/prior-art.md)), the per-provider billing APIs ([provider-billing-apis.md](docs/research/provider-billing-apis.md)), and the preserved 2026-09-20 prospectus ([prior-prospectus.md](docs/research/prior-prospectus.md)).
5. **[roadmap.md](roadmap.md)** — the routing table: current status and what comes next.

## Local artefacts

This workspace is a yolo jail workspace, not a plain checkout. `.yolo/` (the jail runtime), `.claude/` (local agent settings), `.venv/`, and `node_modules/` (local toolchains, currently empty) are artefacts of running in this environment, not project content; [.gitignore](.gitignore) excludes their local state.

## Repo scaffolding still to do

The reporting CLI now has a Go module and tests; the remaining portfolio scaffolding is not yet in place. The portfolio's floor for a new repo is not in place yet — none of the following exists:

- `LICENSE` — the portfolio default is Apache 2.0; not chosen here yet.
- `CONTRIBUTING.md` and `CODE_OF_CONDUCT.md` — these are inherited from the portfolio's `.github` repository rather than copied into each project, so there is nothing repo-local yet.
- A one-line `CLAUDE.md` redirect to the existing [agent instructions](AGENTS.md).
- `Justfile` and `mise.toml` — task runner and toolchain pinning.
- `.github/workflows/ci.yml` and `.github/dependabot.yml`.
- `docs/` subdirectories that are not populated yet (`guides/`, `plans/`, `tasks/`, `qa/`).
- Git hooks (`pre-commit`, `commit-msg`, `pre-push`).
- `yolo-jail.local.jsonc` — the gitignored per-machine overrides; the committed generic [`yolo-jail.jsonc`](yolo-jail.jsonc) now exists.
- A `swarf/` sidecar for private notes.

They are left for the maintainer: the licence, the publication step, and the CI provider are calls that come with the repo, not with the design.

**Comparison capture is not settings-ready.** `collect`, `report` and `compare`
now expose route/grain missing-field counts and a capture checklist before speed
results. Requested Pi thinking levels are not effective settings. Use
`compare --grain transport_generation_attempt` for standalone, nonadditive
serialized-setting/client-boundary evidence, or `--grain all` for separate grains.
Legacy schema-3 inputs remain descriptive; compare output is schema 2. The benchmark
wrapper forwards core grains and `--allow-partial` (lower-bound evidence only).
See [capture/readiness instructions](docs/reference/request-evidence.md#comparison-readiness-and-separate-transport-strata)
for private mode-0700 capture/restart and explicitly scoped `--performance-dir` +
`--performance-repo` collection. Historical workflow options, exact SDK/core identity,
server-applied settings, durable loss health and upstream attribution remain missing;
new matched OpenRouter workflow samples are also required. Collection never enables
capture or deploys runtime changes.
