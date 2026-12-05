---
title: "Tokenbadger architecture: one derivation for every number, two programs at one seam"
date: 2026-11-01
status: in-review
stage: DESIGN
tags: [design, tokenbadger, architecture, accounting, quota, derivation, realignment]
summary: "The target architecture for tokenbadger: a post-hoc accounting program (Collect, Reprice, Derive, Annotate, Serve) and a quota-recording program that meet only at a read-only evidence seam, one derivation per number with grains never pooled, honesty invariants stated as schema rules, one durable-root resolver, one writer per durable artifact, and a deletion policy that removes the duplicated derivations, parsers, rate sources, and dead state the tree carries at a62c66b."
vantage:
  status-chip: true
---

# Tokenbadger architecture: one derivation for every number, two programs at one seam

> **In short.** Tokenbadger is a post-hoc accounting system for one person's
> LLM work: it reads usage evidence that agents and providers already wrote
> to disk, prices that evidence under a versioned rate card, and derives —
> once, in one place — the cost, cache, speed, coordination, and routing
> numbers the owner uses to choose models and providers. A second program,
> the quota recorder, polls subscription quota state and appends what it
> observed to durable logs. The two programs share a durable directory and a
> small contract library, and nothing else: the recorder never prices, the
> accounting program never probes, and the web tier never collects. Every
> number either system shows has exactly one derivation, carries its grain,
> its coverage, and its freshness in the same envelope, and is null with a
> named reason — never zero — when the evidence does not support it.

This document is the target state. It states the architecture in the present
tense, as the standard the tree and the document set are brought to obey.
Where the current tree diverges, the divergent site is named with an anchor
and marked as a violation to remove; the implementation plan that sequences
that work is a separate document. Settled owner rulings are conformed to,
not reopened: the stories S1–S14, the five surfaces, principles PA–PF, and
the backend derivation architecture in
[§7](web-experienced-user.md#7-backend-architecture-data-derivations-and-flow); the null, coverage,
identity, and fidelity invariants in [usage-ledger](usage-ledger.md) and
[price-model](price-model.md); and the operator hard rules in `AGENTS.md`.
Claims about the current tree are checked at base commit `a62c66b` against
the tree itself.

**Terms of art, defined once.** An **observation** is one normalized record
of one upstream model response (or, for non-additive evidence, one record
of one invocation, message, or attempt) as a source store reported it.
A **grain** is the producer-declared measurement boundary an observation
belongs to ([§4.2](#42-the-grain-model)); two observations in different grains measure different
things even when their fields have the same names. A **derivation** is the
one named function that turns observations into a reported number.
**Fidelity** is the per-field label — `observed`, `estimated`,
`reconstructed`, or `unavailable` — saying how a value came to exist.
The **durable root** is the single directory holding every authoritative
append-only log and derived cache either program uses ([§3.4](#34-one-durable-root-resolver)). The
**envelope** is the one response shape every derivation is served in ([§2.3](#23-one-envelope-mandatory-answers-a5)).

---

## 1. Scope and the program boundary

### 1.1 What this project is

Tokenbadger answers, after the fact and from evidence already on disk,
four questions about the owner's own LLM work: what was used, what it cost
and what it would have cost on another route, how well cache and providers
behaved, and how coordinated agent work spent its tokens. Its founding
intent is cost optimization advice grounded in the owner's actual token
mix — "if I use an option, what will the effective price be for the work
that I do?" — with cache behavior treated as the decider and exact
reconciliation explicitly not required: coverage is visible, totals are
floors, and directional answers with honest gaps beat exhaustive answers
with silent ones (owner's founding sessions, 2026-09-21).
It is a single-user, single-machine system. Its readers are the owner,
through five web surfaces, and agents, through a CLI/JSON contract of
equal standing.

### 1.2 What this project is not

The following are out of scope by design, not by omission:

- **Not an in-path component.** Nothing in this project sits between an
  agent and a provider, records inside the wire bridge, steers traffic,
  enforces budgets, or gates which models an agent may call. Post-hoc
  analysis is the product; enforcement, if it is ever wanted, is a
  separate layer owned elsewhere whose logs tokenbadger may read as one
  more source.
- **Not a quota-watching product.** Quota headroom and burn-rate
  projection are served by always-on sources outside this UI. The quota
  recorder exists because quota *transitions* are evidence — they bound
  subscription capacity and explain cost — not because quota display is a
  goal. There is no quota gauge, no operator drawer, and no measurement
  debugging surface in the web UI (ruling PF).
- **Not a content system.** No prompts, responses, transcript text, raw
  session identifiers, home paths, or credentials appear in stored
  evidence, in envelopes, or in the web UI (ruling PC). Repository names
  and stable hashed keys are the identity surface.
- **Not a benchmark harness.** Benchmark and index designs exist as
  research this project's evidence can feed; running evaluations,
  scoring model quality, and deriving quality from retries or rework are
  outside the program boundary (decision D15, open principle [`OQ-ARCH4`](#OQ-ARCH4)).
- **Not a billing system of record.** Provider analytics and bills remain
  the upstream truth for what was charged. Tokenbadger reconciles against
  them where they exist and says so where they do not; it never presents
  a shadow or blended figure as a bill.

### 1.3 One program or two: two programs (answers A1)

**Tokenbadger is two programs sharing a durable directory:**

1. **The accounting program** (`collect`, `compare`, `requests`,
   `sources`, the derivation-backed surface commands, `tags`, `web`,
   `doctor`, `config`, and provider-fetch commands). It is post-hoc and
  read-mostly: it reads source stores and durable logs, reprices,
   derives, annotates, and serves. It writes only derived caches, fetched
   upstream evidence, and the tags store through its annotating command.
2. **The quota recorder** (`quota watch` and the service that runs it, plus
   read-only quota inspection commands). It is a long-lived poller: it
   executes the quota probe, classifies transitions, and is the sole
   writer of quota telemetry, edges, gaps, and tracker state.

The evidence for the split is what the two halves do not share. They run
on different cadences (a 30-second poll loop,
`cmd/tokenbadger/quota.go:444`, versus on-demand scans), under different
failure disciplines (the recorder must never miss a transition; the
collector must never invent an observation), with different write
authority (the recorder is the single writer of quota state; the
accounting program must be safe to run against a read-only mount of that
state, per `AGENTS.md:96`). At `a62c66b` they share one binary, one
durable root, and — by duplication rather than by design — two session
transcript parsers over the same files
(`internal/local/local.go:342` and `internal/quota/session_cache.go:17-37`).
No owner statement ever asked for quota watching as a product; the
founding statement is the opposite — "more interested in post-hoc analysis
than quota watching" — and the recorder's value to the owner is entirely
as an evidence source for the accounting program (owner, 2026-09-21).

The two programs may continue to ship as one Go module and, provisionally,
one binary with disjoint subcommand trees; distribution shape is reversible
and does not paint a corner. The boundary that is not provisional is the
dependency and authority boundary:

- Neither program imports the other's internals. They share only a
  contract layer: durable-root and session-root resolution
  (`internal/config`), the quota evidence record types ([§6](#6-the-quotaaccounting-seam)), and the
  observation types the collector produces (`internal/local`).
- The accounting program treats quota logs exactly as it treats any other
  source store: read-only evidence with a fidelity and a freshness, never
  a live handle. In particular the web tier never constructs a tracker,
  never calls `Tick`, and never executes the probe — removing the current
  in-process tracker construction at `cmd/tokenbadger/web.go:933-947` and
  the HTTP-path probe execution through `internal/quota/probe.go:281`.
- The quota recorder never prices, never derives a dollar, and never
  attributes tokens to its own edges ([§6.3](#63-attribution-and-calibration-live-in-derive)). Token attribution over an
  edge interval is a derivation, and derivations belong to the accounting
  program.
- The accounting CLI never resolves its durable root, classifies a model,
  or performs any other job through the quota package — removing the
  upward dependencies at `cmd/tokenbadger/main.go:45` and
  `internal/aggregate/aggregate.go:23`.

> Provisional (PA): the two programs ship as one binary, `tokenbadger`,
> with `tokenbadger quota …` as the recorder's subcommand tree, until the
> import graph is clean enough that a separate `tokenbadger-quota` binary
> costs nothing. The program boundary, the write authority, and the
> no-cross-import rule take effect immediately; only the executable split
> waits.

---

## 2. The layer contract

### 2.1 The five layers

The accounting program is the five stages named in
[§7.1](web-experienced-user.md#71-pipeline-existing-stages-named-as-architecture) — Collect, Reprice,
Derive, Annotate, Serve — stated here as an enforceable contract. Data
flows one way: Collect → Reprice → Derive → Serve, with Annotate feeding
Derive only. A layer may read only the outputs of the layers before it,
plus the durable artifacts [§3](#3-state-ownership) assigns to it. A layer that needs a value an
earlier layer does not produce does not reach around the contract to get
it; the earlier layer's output grows a field, under its owner's rules.

| Layer | May read | May write | Owns | Seam symbol |
| :--- | :--- | :--- | :--- | :--- |
| **Collect** | Source stores (agent homes, workflow journals, core performance captures), durable quota logs, fetched upstream logs; all read-only | The evidence object in memory; the accounting cache; fetched upstream logs (provider fetch only) | Source discovery, parsing, fidelity assignment, started/closed pairing, identity and dedupe, coverage accounting | `local.Scan` (`internal/local/local.go:342`) returning `local.Result` (`internal/local/local.go:109`) |
| **Reprice** | Observations from Collect; the pinned rate-card table; subscription capacity configuration | Priced components on derived values only; never mutates an observation | Every conversion of tokens to dollars; card matching; capacity amortization; price-gap reporting | `pricing.Price` (`internal/pricing/price.go:84`) and `pricing.Rollup` (`internal/pricing/price.go:141`) |
| **Derive** | Collect output, Reprice output, tag annotations, quota evidence records | Nothing durable; derivation results are recomputed per request | Every reported number: buckets, shares, effective rates, per-grain speed, cache trend and savings, coordination rollups, brief events, comparison and readiness, edge attribution and calibration | The derivation catalog functions in `internal/derive`, each taking a filter and returning an envelope-ready value |
| **Annotate** | The tags store | The tags store (append only, CLI only) | Named date-range tags: write grammar, supersede/tombstone resolution, tag scoping semantics | `tags.Append` and `tags.Load` (`internal/tags/store.go:24`, `internal/tags/store.go:46`) |
| **Serve** | Derive output only | HTTP responses, CLI stdout/stderr, exit codes | The envelope, scope parsing, projection to JSON and text, HTTP and CLI transport | `internal/serve` envelope construction (`internal/serve/envelope.go:1-12`) |

Three rules make the contract enforceable rather than aspirational:

1. **Serve computes nothing.** A handler or command parses scope, calls one
   derivation, and projects the result. Any arithmetic, filtering rule, or
   window rule found in `cmd/tokenbadger` is a layering violation — the
   current counterexamples at `cmd/tokenbadger/web.go:1067` (quota
   response assembly) and `cmd/tokenbadger/web_scope.go:26` (window
   rules) are removed, not imitated.
2. **Reprice is beneath Derive, never downstream of aggregation.** Pricing
   is a pure function of an observation's token mix and a card version
   ([§3.5](price-model.md#35-purity-recomputation-one-writer)). No derivation prices by calling
   another derivation's helper, removing the current shape in which
   `internal/report/report.go:205` and `internal/aggregate/aggregate.go:256`
   both reach into Derive to price.
3. **Collect is the only layer that touches a source store.** Derive never
   opens a transcript, a provider log, or a quota log directly; it reads
   what Collect normalized. The one production type for collected
   evidence is shared by producer and consumer, replacing the current
   pair of by-convention agreements between `cmd/tokenbadger/collect.go:68`
   and `internal/report/compare.go:21-35`. A field rename that breaks a
   consumer at decode time is a contract defect the type system must catch.

### 2.2 Which packages own the layers, and their fates (answers A4)

One derivation layer means one package computes reported numbers.
`internal/derive` is that package. The other two computing packages do
not survive as computation layers:

| Package today | Layer | Fate under this architecture |
| :--- | :--- | :--- |
| `internal/local` | Collect | **Survives** as the sole collector and the sole session-transcript parser, including for the quota seam ([§6](#6-the-quotaaccounting-seam)) |
| `internal/provider` | Collect (upstream fetch) | **Survives narrowed**: it fetches and stores upstream evidence (generations, analytics timing) and owns no derivation; era filtering and timing-row selection that feed numbers move to Derive |
| `internal/pricing` | Reprice | **Survives** as the only place tokens become dollars; the only rate-card table ([§4.6](#46-one-rate-source)) |
| `internal/derive` | Derive | **Survives and absorbs**: speed, context, TTFT, and provider derivations; comparison and readiness; breakdown and insights derivations; edge attribution and calibration |
| `internal/aggregate` | (second derivation layer) | **Dies as a computing package.** Its derivations are re-expressed in Derive over the one filter and the one rollup; the package is deleted when its last caller moves ([§4.5](#45-what-happens-to-aggregate-derive-and-report)) |
| `internal/report` | (schema plus third derivation site) | **Dies as a computing package.** Its evidence schema types move to the Collect contract; `Compare` and readiness become Derive derivations; the `report` command becomes a Serve projection of Derive output |
| `internal/tags` | Annotate | **Survives** unchanged in role |
| `internal/serve` | Serve | **Survives** as the mandatory envelope ([§2.3](#23-one-envelope-mandatory-answers-a5)); it serializes values passed to it and carries no derivation types of its own invention |
| `internal/uistate` | Serve (scope grammar) | **Survives** as the one URL/scope grammar, mirrored in the static UI against shared test vectors |
| `internal/config` | Contract layer | **Survives and absorbs** durable-root resolution from `internal/quota/plan.go` ([§3.4](#34-one-durable-root-resolver)); dead keys removed ([§8.2](#82-categories-currently-condemned)) |
| `internal/quota` | Quota recorder program | **Survives as the second program**, narrowed to probing, transition classification, and durable quota logs; its session parser, calibration derivations, and path resolution leave it ([§6](#6-the-quotaaccounting-seam)) |
| `internal/agy` | Collect (one source) | **Survives** as a Collect source adapter under the same fidelity rules |
| `cmd/tokenbadger` | Serve (dispatch) | **Survives thinned**: argument parsing, layer wiring, projection; no derivation, no pricing, no window rules |
| `scripts/reprice.py`, `data/rate-cards/*.json` as pricing inputs | (second Reprice) | **Die as a pricing path** ([§4.6](#46-one-rate-source)) |

This is the A4 answer in one sentence: `aggregate` and `report` are not
rebuilt alongside `derive`; they are retired into it, because a derivation
layer that shares its job with two other packages is three layers
regardless of what the documents call them.

### 2.3 One envelope, mandatory (answers A5)

Every derivation result served over HTTP or emitted as CLI JSON travels in
the one envelope defined by `internal/serve`: `data` plus `as_of`,
`coverage`, `warnings`, `matched`, `limited`, `partial`, `scope`, `grain`,
`n` and `n_unit`, `rate_card_version`, `subscription_model_version`,
`tag_scope`, `stale`, and `agent_link`, as catalogued in
`docs/reference/internal-cli.md:88`. The envelope is mandatory for three
reasons that are schema properties, not style: freshness and coverage are
part of every answer (S10); unknown and partial are values a consumer must
be unable to coerce silently ([§5](#5-honesty-invariants-as-schema-rules)); and CLI/web parity (Principle 6) is
only checkable if both consumers receive the same shape.

No handler writes raw JSON of its own construction. The handlers that do
so today — the `/api/v1/quota/*` and legacy session handlers at
`cmd/tokenbadger/web.go:465-838` — are brought under the envelope or
deleted with their endpoints ([§6.5](#65-legacy-endpoints-answers-a6)). The two sanctioned exceptions are
transport, not data: `/healthz`, which reports process liveness only, and
the websocket delta stream, which carries envelope-shaped bundles per
delta and derives nothing the HTTP path does not. Text output is a
projection of the same derivation result, never a second computation, and
exit code 2 (partial evidence) remains part of the Serve contract: partial
artifacts are retained and flagged, never dropped or completed.

---

## 3. State ownership

### 3.1 Three kinds of state (answers A2)

The architecture recognizes exactly three kinds of state, and the kind of
an artifact determines who may write it and what its loss means:

1. **Source evidence** — stores tokenbadger reads but never writes: agent
   homes and transcripts, workflow journals, core performance captures.
   These are authoritative for what happened and are owned by their
   producers. Tokenbadger's correctness never depends on being able to
   write to them, and collection never enables a producer's capture.
2. **Authoritative durable state** — append-only logs and small registries
   under the durable root that cannot be reconstructed from anything else:
   quota telemetry, edges, and gaps; the tags store; fetched upstream
   generations and timing logs; the plan registry; configuration. Each has
   exactly one writer process ([§3.3](#33-the-state-ownership-table)). Loss of an artifact in this class
   changes a reported number permanently, and [§3.3](#33-the-state-ownership-table) says which.
3. **Derived state** — caches and snapshots that are pure functions of
   classes 1 and 2: the accounting cache, the telemetry scan cache, edge
   attribution output, the in-memory web snapshot. Derived state may be
   deleted at any time; the cost is recomputation, never correctness. No
   number's *value* may depend on derived state being present — only its
   latency may.

### 3.2 Is the persistent ledger still the target: no (answers A3)

The persistent SQLite ledger specified in
[§9](usage-ledger.md#9-storage-and-one-writer) is **not** the target architecture and
is retired as a direction. What ships and remains is ephemeral
collect-and-derive: each invocation scans source evidence (incrementally,
through the accounting cache), normalizes it under the ledger's event,
fidelity, identity, and coverage rules, and derives answers per request.
The ledger's *vocabulary and invariants* are load-bearing and survive
intact in [§5](#5-honesty-invariants-as-schema-rules) and [§6](#6-the-quotaaccounting-seam) of this document; its *storage* claims do not. There
is no `dedupe_key` unique constraint because there is no database
(`go.mod` carries no SQLite dependency and no Go code names the field); identity is enforced by
Collect's dedupe rule within a scan ([§5.5](#55-h5--identity-precedes-aggregation-and-ambiguity-is-excluded-not-averaged)), and the one-writer discipline
applies to the durable logs in [§3.3](#33-the-state-ownership-table), which is where this system actually
keeps state that outlives a process.

The reason is the one the shipped collector already proved: the source
stores are the durable record, they are append-only by their producers'
construction, and a second persistent copy would be a second source of
truth requiring its own reconciliation — for a system whose owner does
not require exact reconciliation and whose answers are recomputed as rate
cards and rules change. A materialized store may be reintroduced only as
derived state (class 3), rebuildable from a scan, if measured scan cost
ever demands it; it may never become authoritative.

> Provisional (PA): retirement of the ledger target is recorded as
> decision D7. Not building a database paints no corner — the evidence
> contract is storage-neutral — so this decision blocks nothing and can
> be revisited on measured scan-cost evidence.

### 3.3 The state ownership table

`<db>` below is the durable root ([§3.4](#34-one-durable-root-resolver)). "On corrupt" states what a reader
does when the artifact exists but does not parse; "on missing" what it
does when the artifact is absent. The governing principle is stated once:
**corruption is never silently equivalent to absence, and absence is
never silently equivalent to zero.** A reader that cannot use an artifact
says so in `warnings` and degrades the affected numbers to null or
partial; it never substitutes an empty value and continues as if evidence
had been read.

| Artifact | Writer (sole) | Readers | Kind | On missing | On corrupt |
| :--- | :--- | :--- | :--- | :--- | :--- |
| Source stores (agent homes, journals, `<performance-dir>`) | External producers | Collect | Source evidence | Source reported absent in `coverage`; scan continues partial | Unparseable records counted in `warnings`; never guessed |
| Accounting cache (`--cache-dir`, else `<db>/accounting-cache`) | Collect (`internal/local/cache.go:516`) | Collect | Derived | Full parse; slower, same result | Entry discarded and reparsed; cache requires mode 0700 or is disabled with a warning (`internal/local/local.go:345-348`) |
| Evidence JSON (`collect` output file) | `collect` command | `compare` | Derived snapshot | `compare` fails: it never rescans (`cmd/tokenbadger/compare.go:22`) | Decode failure is an error; windows wider than the file are rejected (`internal/report/compare.go:316`) |
| `<db>/quota_telemetry.jsonl` | Quota recorder (`internal/quota/tracker.go:991`) | Derive (via Collect), `doctor`, quota inspection | Authoritative | Quota derivations null with `source_absent`; accounting unaffected | Torn final line tolerated and re-read next scan (`internal/quota/telemetry_scan_cache.go:592-611`); unparseable complete lines counted in `warnings`, never dropped silently |
| `<db>/quota_edges.jsonl` | Quota recorder (`internal/quota/tracker.go:1008`) | Derive, `doctor`, quota inspection | Authoritative | Edge attribution and calibration null, named as absent | Same line discipline as telemetry; no repair is invented |
| `<db>/quota_gaps.jsonl` | Quota recorder (`internal/quota/gaps.go:127`) | Derive, `doctor` | Authoritative (holes) | Treated as "no recorded holes", and the freshness line says the gap log is absent rather than implying continuity | Same line discipline; a failed gap *write* is a recorder error surfaced in its tick summary, never swallowed (`internal/quota/gaps.go:142-143` is a violation to remove) |
| `<db>/quota_state.json` | Quota recorder (`internal/quota/tracker.go:352`) | Quota recorder (comparison base) | Authoritative checkpoint | Next poll per plan is a `first_snapshot`; no edge is recorded across the hole, and a gap row records why | **Fail visible**: the recorder refuses to treat a corrupt state file as empty, records a gap, and alerts through `doctor`; the current silent swallow at `internal/quota/tracker.go:301` is a violation to remove |
| `<db>/quota_probe_debug.jsonl` | Quota recorder (`internal/quota/probe_debug.go:440`) | `doctor`, quota inspection | Authoritative diagnostic | Diagnosis degrades; no quota number changes | Same line discipline; loss is named in `doctor` output |
| `<db>/quota_config.json` (plan registry) | Quota CLI (`internal/quota/plan.go:363`) | Recorder, accounting readers | Authoritative config | Recorder fails to start: an unnamed plan set is a configuration error, not an empty one | Startup error naming the file; never a synthesized registry |
| `<db>/quota-cache/*-telemetry-summary.json` | Whoever scans telemetry (`internal/quota/telemetry_scan_cache.go:312`) | Same | Derived | Rescan of the log prefix | Identity mismatch (dev/ino/size/mtime) invalidates and rescans (`internal/quota/telemetry_scan_cache.go:614`) |
| `<db>/edge_attribution.json` | Derive, on explicit backfill command | Quota inspection, agents | Derived | "No backfill has run" — a provenance statement, never an error and never an empty attribution | Discarded and recomputed on next backfill; readers report it absent-with-warning |
| Tags store (`tags.path`, else `<db>/tag_annotations.jsonl`) | `tokenbadger tags` CLI (`internal/tags/store.go:24`) | Derive, `/api/v1/tags` | Authoritative | "No tags defined": a `tag=` scope naming an unknown tag is an error, never all data | Corrupt line becomes a `Warning{code, line}` and the read is partial (`internal/tags/store.go:50-70`) |
| `<db>/openrouter_generations.jsonl`, `<db>/openrouter_sync.json` | Provider fetch, host-side only (`internal/provider/sync.go:1069`) | Derive | Authoritative fetched evidence | OpenRouter-dependent derivations null with the staleness named; never read as zero activity | Line discipline as telemetry; sync summary mismatch reported by `doctor` |
| `<db>/or-analytics-timing.jsonl` | `openrouter timing` (`internal/provider/upstream.go:401`) | Derive (`or-upstream` grain) | Authoritative fetched evidence | `or-upstream` series absent with reason; local grains unaffected | As above |
| Rate-card table (in `internal/pricing`) | Hand-edited, reviewed change (`internal/pricing/card.go:38-48`) | Reprice | Authoritative config | A model with no card prices null with `no_card`, and a price-gap row names it | A card that fails validation (missing `billed` flag, missing source) is rejected at load, never partially applied |
| Subscription capacity (`pricing.subscriptions` in user config) | Operator via `config set` | Reprice | Authoritative config | Subscription rows price null with `capacity_unknown`; they never fall back to a metered rate | Config load error naming the key |
| User config (`$TOKENBADGER_CONFIG`, else XDG `tokenbadger/config.json`) | `tokenbadger config` | Both programs | Authoritative config | Documented defaults apply, stated per key; absence of a key is never the zero value | Load error naming the file and key; no silent defaulting over a corrupt file |
| Web snapshot (in memory) | Serve (`cmd/tokenbadger/explore.go:429`) | Web handlers | Derived | First request triggers a scan | Not applicable; its age is bounded and reported ([§5.4](#54-h4--freshness-is-computed-from-sources-never-asserted-by-the-presenter)) |

Artifacts whose loss changes a reported number are exactly the
authoritative rows: quota telemetry, edges, gaps, and state; the plan
registry; the tags store; the fetched upstream logs; and configuration.
Everything else is rebuildable. Notably absent from the authoritative
class is the quota session cache (`<db>/quota_session_cache.json`,
`internal/quota/session_cache.go:48-59`): under [§6.3](#63-attribution-and-calibration-live-in-derive) it ceases to exist,
because the recorder no longer parses sessions and the collector's scan
is the one session index. With it goes its worst property — a corrupt
file loading as a silently empty index (`internal/quota/session_cache.go:57`)
— which [§5.7](#57-h7--absence-of-evidence-and-evidence-of-absence-are-different-states-in-every-store) forbids as a class.

Two ownership rules cut across the table:

- **Single writer is enforced, not advised.** At `a62c66b` no lock file,
  `flock`, or `O_EXCL` claim exists anywhere in the tree; the
  one-writer rule holds in the jail only because the mount is read-only.
  The quota recorder takes an exclusive advisory lock on a lockfile in
  the durable root at startup and refuses to run without it; a second
  recorder is a startup error naming the holder, never a silent
  co-writer. This is new mechanism beside none: the survey establishes
  that nothing currently does this job, and the failure it prevents —
  wholesale last-writer wins on `quota_state.json` — is silent edge loss.
- **The web tier writes only derived caches, and only where writable.**
  `tokenbadger web` never appends to an authoritative log, never writes
  the tags store, and never runs provider sync: OpenRouter autosync in
  the web process (`cmd/tokenbadger/web.go:970-981`) is removed, and
  fetching happens only from explicit fetch commands or a host-side
  scheduled fetch. Where the durable root is the read-only mount, derived
  caches that cannot be written degrade to in-memory operation with the
  degradation named, as the telemetry scan cache already does
  (`internal/quota/telemetry_scan_cache.go:741-748`). "Read-only web
  tier" is a property of the process, not only of its HTTP verbs.

### 3.4 One durable-root resolver

There is one function, in `internal/config`, that decides where the
durable root is. Both programs and every command call it; no other code
path resolves, probes, or guesses a durable directory. The precedence
order is fixed and total:

1. An explicit `--durable-dir` flag on the invoking command.
2. `$TOKENBADGER_DB_DIR`.
3. The `quota.db_dir` key in the user config.
4. `/ctx/tokenbadger`, if it exists as a directory (the jail's read-only
   mount of the host's live state).
5. The XDG data directory (`$XDG_DATA_HOME/tokenbadger`, else
   `$HOME/.local/share/tokenbadger`).

Everything outside this list is deleted as a resolution mechanism: the
`TOKENBADGER_DATA_DIR` alias, the `quota.durable_dir` config alias
(`internal/config/config.go:84`), the git-subprocess probe
(`internal/quota/plan.go:203`), and every cwd-relative candidate
(`internal/quota/plan.go:203-233`). The two current
resolvers — `cmd/tokenbadger/main.go:36-46` and
`internal/quota/plan.go:164-241` — disagree in precedence so that one
deployment can read tags and upstream logs from different directories;
that class of divergence is what a single resolver exists to make
impossible. Two properties complete the contract:

- **Resolution is pure.** It spawns no subprocess, reads no working
  directory, and returns the same answer for the same environment and
  config in every process. Which step matched is reported by `doctor`
  and `config` so an operator can audit the choice.
- **Writability is checked by the writer, not assumed by the resolver.**
  The resolver returns a root; the quota recorder additionally requires
  that root to be writable and refuses to start against the read-only
  mount, while accounting readers accept a read-only root. "Where state
  lives" and "may I write it" are separate questions with separate code.

Session roots — the agent-home directories Collect scans and the recorder
no longer scans at all — resolve through one function in
`internal/config` with one default set. The present pair,
`DefaultSessionRoots` and `DefaultCollectorRoots`
(`internal/config/config.go:168-233`), exists because reuse was judged to
risk silently dropping roots; under one collector that risk is owned by
the single resolver's root list and its tests, and the second resolver
dies. An explicitly configured root that does not exist is a collection
failure surfaced in `coverage`, uniformly for `doctor` and for scans —
never a printed "missing (skipped)" that continues as if the hole were
not there (`cmd/tokenbadger/quota.go:463-466` is a violation to remove).

---

## 4. The one-number rule

### 4.1 The rule, stated enforceably

**Every reported number has exactly one derivation, and grains are never
pooled.** Both halves are testable properties, stated here so a reviewer
can check them mechanically:

- For every number in the derivation catalog
  ([§7.2](web-experienced-user.md#72-derivation-catalog-one-definition-per-number), incorporated by
  reference and not restated here), exactly one function in
  `internal/derive` computes it. CLI commands, web handlers, and text
  renderers project that function's result; a second implementation of
  the same number, however equivalent it looks, is a defect on sight.
- No derivation sums, averages, or takes quantiles over observations from
  more than one grain. A result over multiple grains is a *set* of
  per-grain series, each labeled; the word `all` in a grain selector
  means "every series", never "one pooled series". Where a catalog entry
  is defined over money rather than timing, the same rule binds the
  evidence beneath the dollars: non-additive evidence (SDK observations
  beside transcripts, workflow-agent totals beside requests) is never
  summed into one token or dollar figure.

**One derivation is not one storage.** The same derived value may be
cached in several places — the accounting cache, the web snapshot, an
exported evidence file — provided each copy is produced by the one
derivation, is rebuildable, and carries enough provenance (derivation
inputs' fingerprint, card and model versions, build instant) for a reader
to tell when it was made and from what. What is forbidden is a second
*computation*: two code paths that can disagree about the same number,
because the disagreement is undetectable until an owner notices two
surfaces contradicting each other.

### 4.2 The grain model

Producer-declared evidence grains are the canonical vocabulary:
`sdk_stream_invocation` and `sdk_assistant_message` for SDK observations
(`internal/local/evidence.go:153`), `legacy_tokrate`,
`transport_generation_attempt` for core attempts, plus the transcript
observations' own boundary. The analytics vocabulary —
`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`, `all`
(`internal/aggregate/speed.go:31-38`) — is a *selector* vocabulary for
timing views, and the architecture keeps it in exactly that role:

- A selector names a family of series. `sdk` selects the two SDK evidence
  grains and yields two series; it never yields one pooled SDK number.
- `or-upstream` is the canonical spelling; `openrouter-upstream`, which
  exists in documents but in no code path, is deleted from the
  document set rather than added to the code.
- Every timing rate is labeled with its boundary: client-observed
  completion is not upstream decode, `tokStats` wait is not time to first
  token, and first-content proxies are named as proxies (`AGENTS.md`
  hard rules). A series whose boundary cannot be named does not ship.
- Session-grain sources (Gemini/Antigravity brain transcripts) remain
  their own grain with their own fidelity limits; their totals are
  computed only under a verified field-containment rule or not at all —
  tokenbadger never guesses a formula for a total
  (`docs/design/agy-token-accounting.md:29`). The undecided containment
  claim in that design stays a warning on the evidence until it is
  proven, per open principle [`OQ-ARCH2`](#OQ-ARCH2).

### 4.3 The four pooling sites are violations

At `a62c66b` four sites pool grains. Under this architecture each is a
named violation of [§4.1](#41-the-rule-stated-enforceably) to remove, with a regression test that builds a
mixed-grain fixture and asserts the per-grain result — the absence of
such tests today is part of the violation:

1. `derive.PriceRollup` sums dollars across all grains and labels the sum
   with the most-populated one (`internal/derive/rollup.go:97-110`). In
   the target architecture a rollup is computed per additive evidence
   class, and a blended total is a sum over *money senses* ([§4.4](#44-the-canonical-dollar)) of
   non-overlapping additive rows — never a relabeling of a pooled sum.
2. The `sdk` speed grain merges both producer SDK grains without reading
   the grain field (`internal/aggregate/speed.go:252-273`). In the target
   architecture it emits one series per producer grain.
3. `report.Compare` nulls rate metrics on mixed boundaries but keeps
   pooled prompt, output, and cache-share distributions
   (`internal/report/compare.go:384-395`). In the target architecture a
   `mixed_boundaries_not_pooled` result pools *nothing*: every
   distribution is per `grain:boundary` or absent.
4. `aggregate.CostTotal` prices buckets with no grain dimension at all
   (`internal/aggregate/aggregate.go:255`). In the target
   architecture the function does not exist; breakdown buckets come from
   the Derive rollup, which carries grain and evidence class on every row.

### 4.4 The canonical dollar

Blending in this system applies to money senses, never to evidence
grains. The canonical dollar (owner ruling 2026-10-21, Principle 2 of
[web-experienced-user](web-experienced-user.md)) is the sum of actual
metered dollars and fully-loaded subscription shadow dollars over the
same additive row set, always labeled `blended`, always drillable into
its `metered` and `subscription (fee ÷ capacity)` components
(`internal/pricing/price.go:13`; the disjointness rule is `:74`). This ruling supersedes the
blanket prohibition in [price-model](price-model.md): that document's
underlying rules survive in narrowed form — an amortized *ratio* is
never added to a dollar amount, a counterfactual price is never blended
into an observed total, and a bill is never presented as a comparison or
the reverse — while its "never summed" sentences are overwritten to say
so ([§8.2](#82-categories-currently-condemned)). There is one cumulative-cost implementation, the Derive rollup
over `pricing.Rollup` with subscription capacity wired from configuration;
the second implementation, which passes a hardcoded `nil` capacity and
therefore nulls every bucket containing a subscription row
(`internal/aggregate/aggregate.go:237-317`), is deleted with its package.
Two surfaces must never again be able to disagree about the same window's
dollars because one of them cannot price subscriptions.

### 4.5 What happens to `aggregate`, `derive`, and `report`

The fifteen duplicated jobs catalogued at `a62c66b` reduce to zero
unreconciled duplicates under the following assignments. Each job names
its one surviving owner; everything else that does the job today is
deleted when its callers move:

| Job | One owner in the target architecture |
| :--- | :--- |
| Token→dollar pricing | `internal/pricing` ([§4.6](#46-one-rate-source)); the Python repricer dies |
| Cumulative cost totals | Derive rollup over `pricing.Rollup` |
| Window/scope filter predicate | One `Filter` type in Derive, used by every derivation and parsed once in Serve |
| Additive-row predicate (dropping ambiguous-identity rows) | One predicate in Collect's output contract, applied by Derive |
| Speed and tok/s statistics, quantiles, prompt-context recovery | Derive (performance derivations); one quantile implementation, one prompt-context implementation |
| Comparison and readiness | Derive derivations consuming Collect's evidence type |
| Session transcript parsing | `internal/local` ([§6.3](#63-attribution-and-calibration-live-in-derive)) |
| Session grouping for dollars | Derive sessions derivation |
| Breakdown and insights | Derive derivations over the one rollup; the commands become Serve projections |
| Model-family aliasing | `internal/pricing` (`regime.go`), already single; wrapper duplicates collapse to direct calls |
| Model-type classification | Moves out of `internal/quota` (`internal/quota/session_cache.go:882`) into the pricing/regime contract layer both programs may read |
| Durable-root and session-root resolution | `internal/config` ([§3.4](#34-one-durable-root-resolver)) |
| Plan identity normalization | One function in the quota evidence contract ([§6](#6-the-quotaaccounting-seam)), applied at record time and at read time identically |
| Calibration over edges | One Derive derivation ([§6.3](#63-attribution-and-calibration-live-in-derive)) |
| Quota percent series | Per-window steps are the canonical series ([§6.1](#61-what-the-recorder-records)); the scalar headline is a labeled selection, never a second dataset |

The deliberate-and-documented duplications that remain are mirrors held
together by shared test vectors, not second computations: the URL scope
grammar in Go and JavaScript (`internal/uistate/scope.go:1-5`), pinned by
`uistate_vectors.json`. A mirror that can drift from its vectors fails its
tests; a duplicate derivation that drifts fails silently, which is the
difference the rule cares about.

### 4.6 One rate source

Rates enter Reprice from exactly one table: the pinned card table owned
by `internal/pricing` (`internal/pricing/card.go:38-48`), versioned,
sourced, and dated per [§4](price-model.md#4-the-rate-card). The fetched JSON
dumps under `data/rate-cards/` are review staging for updating that
table, never a runtime input; `scripts/reprice.py`, which prices from the
dumps, is deleted as a pricing path, and documents that call it "the
repricer" are corrected ([§8.2](#82-categories-currently-condemned)). A price is reproducible from
`(workload, card_version)` alone, and every envelope that carries dollars
names the card and subscription-model versions that produced them.

---

## 5. Honesty invariants as schema rules

The owner's standing complaint about this system is informational: numbers
that claim more than their evidence supports. The invariants below are
therefore stated as schema rules — properties of the types and the
envelope that make the dishonest value inexpressible or visibly labeled —
rather than as reviewer vigilance. Each rule names the current-tree
instance it exists to forbid, drawn from
the current tree.

### 5.1 H1 — Null is a value with a reason, never a zero

Every nullable numeric field in evidence and in derivations is either a
number or an explicit null accompanied by a machine-readable reason
(`rate_unknown`, `capacity_unknown`, `field_unavailable`,
`usage_unknown`, `no_card`, …). Zero is emitted only for a measured zero.
No code path coalesces null to zero, in ingestion, pricing, aggregation,
or rendering; the browser renders null as "unknown", never `0`. A token
field whose route is known to destroy it is null with fidelity
`unavailable` even when the source writes `0` — fidelity branches on route
knowledge, never on the value (`docs/design/usage-ledger.md:186,201`).
*Instance forbidden:* a failed or windowless quota probe becoming a 0%
reading or a comparison base (guarded today by `IsQuotaReading`,
`internal/quota/plan_health.go:137`; the rule generalizes that guard to
every field in both programs).

### 5.2 H2 — Coverage travels with every aggregate

Every aggregate reports `sum_known`, `count_known`, `count_unavailable`,
and `coverage`; `coverage = 0` makes the value null, and
`0 < coverage < 1` marks the result partial in the envelope, in the
freshness strip, and in the CLI exit code
(`docs/design/usage-ledger.md:206`). Exit 0 never claims producer
completeness; exit 2 preserves the partial artifact
(`docs/reference/request-evidence.md:40`). Readiness for comparison —
which fields are missing, in what counts, and what would close the gap —
is stated up front in the answer area, not buried in a warnings array.

### 5.3 H3 — Observed, estimated, and reconstructed are different types of claim

Fidelity is a required field, assigned by the adapter or derivation that
produced the value, and never inferred downstream. A reconstructed value
(backfilled attribution, re-derived window markers) carries fidelity
`reconstructed` and the name of the rule that reconstructed it; an
estimated value names its basis. No derivation may upgrade fidelity: a
number computed from estimated inputs is at most estimated.
*Instances forbidden:*

- `gap_recovery` edges carrying full token attribution identically to
  observed edges (`internal/quota/tracker.go:778-786,838`). Under [§6.4](#64-what-may-never-cross),
  attribution over a collection hole is `reconstructed`, labeled with the
  gap duration, and excluded from consumption totals — or withheld where
  no principled reconstruction exists.
- `isReset := delta < 0` presenting an unclassified decrease as an
  observed reset (`internal/quota/tracker.go:732`). Under [§6.1](#61-what-the-recorder-records), a decrease
  is recorded as an unclassified transition until window-roll,
  window-switch, gap, and confirmation-hysteresis classification resolves
  it; recorded markers are the record, and bulk re-derivation of markers
  over history (`internal/quota/tracker.go:925`) is a migration tool, not
  a standing correction layer.
- Intent riding as observation: a requested thinking level is a
  *requested-settings* value with its own provenance field, never an
  observed setting (`internal/local/settings.go:177` keeps the two
  distinct; the constant `"unknown"` assigned as if observed at
  `internal/local/evidence.go:112` is replaced by an absent field whose
  absence readiness reports, so honesty does not depend on a downstream
  string comparison at `internal/report/readiness.go:255`).
- Invented provenance strings: a provenance field is producer-supplied or
  absent; a hardcoded sentence stamped on every row
  (`internal/local/performance.go:33`) is a boundary label and is named
  as one, in a `boundary` field, not as provenance.

### 5.4 H4 — Freshness is computed from sources, never asserted by the presenter

Every envelope's `as_of` is the collection instant, every series carries
its source watermarks, and any source whose newest data predates the
window's expectations is named `stale` in the envelope and in the
freshness strip. Collection mode is computed from what the scan actually
did (files parsed versus cache-reused, `internal/local/cache.go:17-32`),
never a constant: the present `Mode: "fresh"` assigned once at
`internal/local/local.go:344`, with `verified_at` stamped by the
reporting command at `cmd/tokenbadger/collect.go:91-92`, is the canonical
violation — a fully cache-served scan claiming fresh verification. The
web snapshot's age is bounded (`cmd/tokenbadger/explore.go:53`) and its
build instant, not the request instant, is the `as_of` its payloads
carry; a snapshot older than its bound is rebuilt or served flagged
`stale`, never served as current. Live stores do not form an atomic
snapshot, and the envelope says so rather than implying one.

### 5.5 H5 — Identity precedes aggregation, and ambiguity is excluded, not averaged

One upstream response is one observation, deduplicated at Collect by the
identity rule (upstream generation id when present, else the composite of
store, session, and record id; `docs/design/usage-ledger.md:271`) before
any aggregation sees it. Observations whose identity cannot be resolved
are retained as non-additive evidence and excluded from additive totals
by the one additive-row predicate ([§4.5](#45-what-happens-to-aggregate-derive-and-report)) — never summed, never split by
guess. Started/closed SDK observations are paired by identity, retries
stay distinct, replay is excluded, and `total_tokens_reported` remains a
cross-check that enters no sum (`docs/design/usage-ledger.md:159`).
Stable hashed keys are the only identifiers past Collect; a key-scheme
change is a schema version change, and old artifacts are recollected
rather than joined blindly.

### 5.6 H6 — A selection is labeled as a selection

Where a derivation must choose one representative from many — a headline
quota window, a default grain, a dominant model — the chosen identity and
the rule that chose it are fields in the output, and the unchosen values
remain available. The quota headline percent is therefore always
"window W's percent, selected by rule R", with W's identity and R recorded
on the row (the present `headline_window_rule`,
`docs/reference/host-layout-and-quota-pipeline.md:165`, becomes mandatory
schema rather than telemetry commentary), and a pinned window that the
current report no longer headlines is visibly pinned, never silently
substituted. The Models ledger's one-grain-per-table rule (ruling PD) is
the same invariant on the accounting side: rows are comparable because
the grain is chosen once, named in the provenance line, and never filled
per-row from each model's best-populated grain.

### 5.7 H7 — Absence of evidence and evidence of absence are different states, in every store

"No turns matched" and "the index could not be read" produce different
outputs: the first is an observed empty result; the second is a coverage
failure with a warning and null downstream numbers. This is H1 applied to
whole artifacts, and [§3.3](#33-the-state-ownership-table)'s corruption column is its enumeration.
*Instances forbidden:* a corrupt quota session cache loading as an empty
index so every edge reports "no evidence"
(`internal/quota/session_cache.go:57` — the artifact itself is deleted by
[§6.3](#63-attribution-and-calibration-live-in-derive), and the rule binds its replacement); a corrupt `quota_state.json`
becoming an empty comparison base (`internal/quota/tracker.go:301`); a
tags store on an unreadable path answering "no tags" where the honest
answer is "store unreadable". Every one of these is the same defect — a
load error wearing the clothes of an empty result — and the schema rule
is that loaders return errors and readers surface them.

### 5.8 H8 — Determinism: the same evidence derives the same answer

Derivations are pure functions of their inputs: the same collected
evidence, card version, and scope produce byte-identical results
regardless of worker count, tick timing, or cache state. A derivation
whose result depends on input order — the standing example being window
-marker re-derivation whose totals change with row order
(`internal/quota/tracker.go:925` and its recorded 1583.0 vs 1327.0
discrepancy) — is a defect in the derivation, to be fixed in the
derivation, not documented as a caveat. Privacy is the same kind of
schema property: the allowlist of fields that may leave a transcript is
defined in Collect, and no later layer can widen it
(`docs/design/token-badger-overhaul.md:38`).

---

## 6. The quota/accounting seam

### 6.1 What the recorder records

The quota recorder's whole job is to turn probe output into durable,
classified transition evidence. Per tick it polls the configured probe,
applies the `IsQuotaReading` gate (a response with no window identity is
telemetry, never a reading, never a comparison base, never an edge),
appends telemetry, classifies any transition as burn, window roll,
window switch, gap recovery, or — after confirmation hysteresis (S14) —
a reset, and appends the resulting edge and any gap rows. Per-window data
is recorded per window: `window_secs` is authoritative, one window object
per source window, so no percent borrows another window's `reset_at`
(`docs/reference/host-layout-and-quota-pipeline.md:163`). The canonical
percent series for a plan is its per-window step series (derived from
telemetry by one rule, as `internal/quota/window_steps.go:1-40` already
recognizes scalar edges conflate windows); scalar edges remain the
transition log, and the headline percent is a labeled selection over
windows under H6.

Classification is completed at record time, under hysteresis: a
transition that upstream flapping could still retract (the phantom reset
and unreset of S14) is held as unconfirmed until a confirming poll
arrives or the hysteresis window lapses, and only confirmed transitions
become permanent edges. Transient states are telemetry, with their
variance preserved — they are evidence about the upstream, never silently
discarded and never prematurely committed. Plan identity is normalized
by the one function in the evidence contract at record time; an unknown
vendor in probe output is recorded as telemetry naming the unknown
source, never collected under a synthesized plan
(`internal/quota/tracker.go:486-500` is a violation to remove).

### 6.2 What crosses the seam, in which direction

The seam is a set of files and their record types — the quota evidence
contract — read by the accounting program and written only by the
recorder (with the one derived exception below). Traffic is one-way:

- **Recorder → accounting:** telemetry rows, edges, gaps, and the plan
  registry, as source evidence ([§3.1](#31-three-kinds-of-state-answers-a2) class 2). Collect reads them under
  the same discovery, fidelity, and coverage discipline as any other
  store; Derive consumes the normalized result.
- **Accounting → recorder:** nothing at runtime. The two programs share
  configuration (durable root, plan registry location) by reading the
  same files, and share record types by importing the same contract
  package. The recorder's behavior never depends on a derivation.
- **Derived output placed beside the seam:** edge attribution
  (`edge_attribution.json`) is written by an explicit accounting command
  into the durable root for agent convenience. It is class-3 derived
  state, labeled with the derivation and inputs that produced it; the
  recorder never reads it.

### 6.3 Attribution and calibration live in Derive

The quantitative bridge between the programs — which tokens burned
between two edges, and what a quota percent is therefore worth — is
accounting work, and it lives in Derive:

- **Edge token attribution** joins edges to collected observations over
  the edge-to-edge interval (the one window rule, today at
  `internal/quota/tracker.go:889`, moves into the derivation). It uses
  `internal/local`'s fidelity-carrying scan, which is why the recorder
  needs no session parser of its own: `internal/quota/session_cache.go`
  and its whole-file index are deleted, and with them the second schema
  over the same transcripts. Attribution for a burn edge is `observed`
  where observations cover the interval; across a gap it is
  `reconstructed` or withheld under H3; for resets and window switches
  it is not computed, because a redefinition burns nothing.
- **Calibration** — tokens per quota percent per plan, from calibrated
  single-step edges (`internal/quota/tracker.go:111`) — is one Derive
  derivation. The two current implementations over the same edges
  (`internal/quota/correlate.go` and `internal/quota/regression.go`)
  collapse into it; correlation views and regression status become
  projections of the one calibration result or are deleted where they
  answer no story. Calibration feeds Reprice's subscription capacity
  only through configuration the operator or a reviewed update sets —
  never by a derivation silently rewriting the capacity it also prices
  against.
- **Quota continuity (S14)** is a derivation over telemetry and edges
  owned by `doctor` and surfaced as a Brief alert ([§7.3](#73-where-s11s14-live)): it classifies
  phantom resets, unresets, and multi-pool headline flips after the
  fact, complementing the recorder's record-time hysteresis. The
  recorder prevents false edges; the derivation explains suspicious ones.

### 6.4 What may never cross

Four prohibitions guard the seam, each forbidding a failure the current
tree either commits or invites:

1. **No provenance-free attribution.** Tokens accumulated over a
   collection hole are never presented as observed attribution for an
   edge (H3). A gap-recovery edge carries its gap; any attribution over
   the gap is labeled reconstructed with its basis, and calibration
   excludes it.
2. **No execution crosses into accounting.** The probe binary is executed
   by the recorder and by explicit quota CLI commands, never by the web
   tier, a derivation, or a collector scan. `/api/v1/quota/current` as a
   live-probe endpoint (`cmd/tokenbadger/web.go:486`,
   `cmd/tokenbadger/websocket.go:912`) is replaced by a read of the
   recorder's latest telemetry and state, labeled with its age; if that
   data is stale, the honest answer is its staleness.
3. **No collection crosses into the web tier.** The web process triggers
   no provider fetch, no probe, and no forced reparse as a side effect of
   serving a page. Its scan snapshot is accounting-program collection
   under the same rules as the CLI's, bounded and labeled ([§5.4](#54-h4--freshness-is-computed-from-sources-never-asserted-by-the-presenter)).
4. **No dollars cross into the recorder.** Edges and telemetry record
   percents, windows, and classifications — never token counts, never
   prices. A field on an edge record that no reader consumes
   (`EdgeRecord.ResetCredit`, `internal/quota/tracker.go:53`) is deleted,
   not carried.

### 6.5 Legacy endpoints (answers A6)

The retained-endpoint table in [§2](../reference/internal-cli.md#2-the-retained-endpoint-contract) is a
record of what exists, not a compatibility promise; no owner ruling
establishes external consumers who need versioned stability (open
principle [`OQ-ARCH3`](#OQ-ARCH3)). Under PF, measurement-debugging *data and endpoints*
are retained for agents while their web *panels* are gone. The endpoint
inventory therefore resolves as follows:

- **Story-surface endpoints** (`brief`, `projects`, `models`, `cache`,
  `coordination`, `sessions`, `tags`) are the contract. They are
  envelope-wrapped ([§2.3](#23-one-envelope-mandatory-answers-a5)), derivation-backed, and mirrored by CLI
  commands.
- **Quota diagnostic endpoints** (`quota/edges`, `quota/analysis`,
  `quota/correlate`, `quota/cache-lifetimes`, `quota/sources`,
  `system/doctor`, and a read-only `quota/current` per [§6.4](#64-what-may-never-cross)) are retained
  as agent-facing JSON under the same envelope, reading durable artifacts
  only. Retention is for in-jail investigation against read-only
  snapshots; it confers no stability guarantee beyond the envelope shape.
- **Duplicate legacy endpoints are deleted**: `/api/v1/explore/*` and
  `/api/v1/performance/*` (superseded by the Projects/Models derivations
  over the same snapshot) and the legacy session aggregates
  (`/api/v1/sessions/summary|query|repo|time-*`, superseded by the Derive
  sessions derivation). Two HTTP surfaces for one shape is the one-number
  violation at the transport layer. `/api/v1/costs/price` survives only
  if it is a pure projection of `pricing.Price`; as an independent
  computation it is deleted.
- **Retired hash routes** redirect for exactly the window PF set — two
  releases, with a server-meaningful definition of a release — and then
  become unknown routes to the Brief. The redirect map is a migration
  aid with an expiry date, not a permanent second routing table.
- The orphan test's definition of a consumer is corrected: an endpoint's
  consumer is a UI caller, a CLI parity command, or a named agent
  contract in this document. Being mentioned in a reference table
  (`cmd/tokenbadger/web_orphans_test.go:67-71`) no longer counts as being
  consumed — that definition is how 27 of 37 endpoints acquired consumers
  without having callers.

---

## 7. The surface contract

(The seam's protocol details live in [§6](#6-the-quotaaccounting-seam); this section states what the
surfaces and commands consume. It does not redesign any surface:
[§3](web-experienced-user.md#3-proposed-surfaces-story--surface-exactly-one-primary-each) and [§6](web-experienced-user.md#6-ui-spec-widgets-controls-filters-states) remain the
authority on widgets and layout.)

### 7.1 The contract every surface consumes

Five story surfaces — Brief, Projects, Models, Cache, Coordination — plus
the shared session-detail drill, each consume derivations under four
rules:

1. **Envelope only.** A surface renders envelope fields; if a value is not
   in the envelope, the surface cannot claim it. The freshness strip and
   per-panel provenance lines are renderings of `as_of`, `coverage`,
   `partial`, `stale`, `grain`, and `n`, not text the UI invents.
2. **CLI parity.** For each surface there is a CLI command emitting the
   same envelope from the same derivation (Principle 6). A UI-only number
   is a bug; a CLI-only number (measurement debugging, `compare`,
   `doctor`) is legitimate and stays off the web (PF).
3. **One scope grammar.** Window, project, model, provider, and tag scope
   are parsed by the one grammar (`internal/uistate`), held in the URL
   hash after the route, and interpreted identically by every derivation.
   An unknown tag is an error, never all data. `last-seen` is resolved by
   the client; the server never accepts the token
   (`docs/reference/web-url-state.md:68`). There are no built-in eras:
   named historical regimes are tags (owner data), and the retired
   `--era` spelling is removed on PF's schedule, becoming a usage error —
   never a silently ignored filter (`docs/reference/internal-cli.md:123`).
4. **Explanation is part of the value.** Every derived number carries its
   one-line explanation and its drill path to components, card versions,
   and inputs (ruling PE), supplied by Derive as fields, so CLI consumers
   get the same explanation the hover shows.

### 7.2 The command surface

The 23 subcommands at `a62c66b` (`cmd/tokenbadger/main.go:63-131`)
resolve onto the layers without remainder. Each command is either a layer
entry point or a Serve projection, and there is one spelling per job:

| Commands | Role in the architecture |
| :--- | :--- |
| `collect`, `sources`, `requests` | Collect entry points: evidence emission, source enumeration, request-row projection of one scan |
| `compare`, `performance`, `report`, `breakdown`, `insights` | Serve projections of Derive derivations (comparison/readiness, performance families, priced report, breakdown, insight events); none computes its own variant |
| `brief`, `projects`, `models`, `cache`, `coordination`, `session` | CLI parity commands for the five surfaces plus the drill |
| `openrouter fetch|sync|timing`, `agy ingest` | Collect source-fetch commands: the only writers of fetched evidence and AGY capture input respectively |
| `tags` | The Annotate writer |
| `quota …` (watch, status, edges, correlate, backfill, plans, service, resets) | The recorder program and its read-only inspection commands; `backfill` is the Derive attribution writer of [§6.2](#62-what-crosses-the-seam-in-which-direction) and moves to the accounting side of the seam in implementation, keeping its operator-facing name |
| `session-cache` | **Deleted** with the recorder's session parser ([§6.3](#63-attribution-and-calibration-live-in-derive)); its questions are answered by `requests` and `session` over the one scan |
| `service` | **Deleted** as a second spelling of `quota service` (`cmd/tokenbadger/main.go:81`, `cmd/tokenbadger/quota.go:82-83`) |
| `doctor`, `config`, `web` | Cross-cutting: evidence and state diagnosis, configuration, and the Serve HTTP process |

### 7.3 Where S11–S14 live

Stories S11–S14 were added to the design on 2026-10-24, after the R0–R6
surfaces shipped, and no roadmap row owns them. They are the
largest gap between the owner's complaint — "it just doesn't have the
right information" — and the shipped system, so this architecture assigns
each a derivation owner, a surface home, and a CLI home. No new surface
is created for any of them.

| Story | Derivation(s), owned by Derive | Surface home | CLI/agent home |
| :--- | :--- | :--- | :--- |
| **S11 Degradation: queue stalls vs decode throttling** | Per-grain TTFT decomposition separating queue wait (TTFT outliers beyond the PD-set threshold) from decode rate; per-endpoint speed-by-context derivation exposing bandwidth collapse under context depth; endpoint error/timeout rates from generations evidence. Queue and decode are separate series under H1's boundary rule: a stall is never averaged into a decode tok/s | Models (provider choice & health panel), Brief (stall alert events), Session detail (per-request queue-vs-decode vitals) | `performance` ttft and speed families; `compare` readiness where cohorts are unmatched |
| **S12 Counterfactuals and schedule traps** | Cross-workload reprice: workload A on card B and workload B on card A at *settled parity cache hit rates* (ruling 2026-10-24), isolating active-token savings from cache effects; peak-schedule exposure from card schedule rules crossed with generation timestamps, with the card's timezone and holiday calendar made explicit ([§4.5](price-model.md#45-time-dependent-rates-and-purchase-tax)) | Models (counterfactual toggle on the ledger, peak-trap badges on the provider panel) | `compare` is the primary home; agent-driven by design (S9) |
| **S13 Compaction prefix breaks** | Prefix-break detection over the session request series: a context-swollen turn with `cached_tokens = 0` following warm turns, classified as an architectural prefix break (out-of-band prompt reformatting) rather than provider invalidation, with cold-prefill volume and latency quantified against the warm continuation | Cache (events list), Session detail (compaction marker on the timeline), Brief (spike events) | `session` drill output; `requests` rows carry the classification field for agent analysis |
| **S14 Quota continuity** | Continuity sentinel over telemetry and edges: phantom-reset and unreset classification, multi-pool headline-flip detection, hysteresis audit ([§6.3](#63-attribution-and-calibration-live-in-derive)). This is measurement debugging under PF, with one sanctioned web presence: a Brief alert, because "dispatch into an exhausted pool" is a story-level consequence, not a debugging detail | Brief (alert event only; no quota surface) | `doctor` quota-continuity checks; `quota` inspection commands |

Two honesty constraints bind all four. First, each derivation degrades
under H2 and the readiness discipline: where the evidence cannot separate
queue from decode, or cohorts cannot be matched for a counterfactual, the
surface shows the readiness statement in place of the number — naming the
missing fields and their counts — rather than shipping the number with a
caveat. Second, thresholds (the stall threshold, the cold-prefill volume
floor, the hysteresis window) are PD design-system constants: defined
once, named in the envelope, tunable with use, and never re-decided
per-surface.

### 7.4 Session detail and the content fence

Session detail is a drill target, not a tab, reachable in two clicks from
any outlier with filter and scroll state preserved (S7). Everything it
and the session endpoints expose is fenced by PC: counts, timings, model
and provider labels, and stable hashed keys — field by field. The fence
is verified against the endpoint schemas and then frozen
([§7.4](#74-session-detail-and-the-content-fence)): a new field on a
session payload requires the same review a new Collect allowlist entry
does ([§5.8](#58-h8--determinism-the-same-evidence-derives-the-same-answer)), because the two fences are the same fence seen from
different layers.

---

## 8. Deletion policy

### 8.1 The principle

**Code and state earn their place by being the one mechanism for a job
this architecture assigns, or by holding evidence that cannot be
reconstructed. Everything else is deleted.** Applied as four tests, in
order; failing any one condemns the item, subject only to the safety rule
that nothing is removed until its replacement answers its story
(`docs/design/ui/r6-cleanup.md:4`):

1. **Uniqueness.** Is this the one mechanism for its job under [§2](#2-the-layer-contract) and [§4](#4-the-one-number-rule)?
   A second implementation of a derivation, a parser, a resolver, a rate
   source, or a pricing path is deleted in favor of the assigned owner —
   including where the second implementation is currently the better one,
   in which case the owner adopts its behavior first and the duplicate
   still dies.
2. **Consumption.** Does a reader, caller, or story consume it? State with
   a writer and no reader, configuration with a setter and no consumer,
   and endpoints whose only consumer is a document mentioning them are
   deleted. A mechanism kept "because a contract table says so" has no
   consumer in the sense that counts.
3. **Honesty.** Can its output be labeled truthfully under [§5](#5-honesty-invariants-as-schema-rules)? State whose
   corruption is indistinguishable from emptiness, fields that assert
   freshness or provenance they do not have, and derivations that cannot
   name their grain or boundary are deleted or rebuilt until they can —
   a label that requires a downstream string check to stay honest is not
   a label.
4. **Irreplaceability.** Is it evidence that cannot be reconstructed from
   source stores or authoritative logs? Irreplaceable evidence is kept
   even when ugly (its *interpretation* may be rebuilt; the rows stay).
   Everything rebuildable is class-3 state and holds no veto over change.

Deletion is the default disposition for diverged code, not repair in
place, because repair preserves the second mechanism that caused the
divergence. Where history must be preserved for provenance — an audit
over rows whose cause was fixed at ingest, a superseded document — the
artifact is archived as a dated record and its mechanism is still
deleted; the document shelf already operates this way, with zero outright
deletions among 116 files and status honesty doing the work instead.

### 8.2 Categories currently condemned

The policy condemns the following categories at `a62c66b`. The
implementation plan enumerates files; this document fixes the categories
so the enumeration is mechanical:

- **Duplicated derivations** ([§4.5](#45-what-happens-to-aggregate-derive-and-report)): the second cumulative-cost
  implementation and its unreachable shadow path
  (`internal/aggregate/aggregate.go:237-317`), the second speed-statistics
  stack, duplicate quantile and prompt-context helpers, duplicate filter
  and additive predicates, the second calibration implementation, and the
  second percent series as a dataset (it survives as a labeled selection).
- **Duplicated parsers and resolvers**: the quota session-transcript
  parser and its cache file; the second durable-root resolver with its
  git probe and cwd candidates; the second session-root set; the second
  and third plan-identity normalizers; the `DefaultDurableDir` alias that
  made the legacy name the live one (`internal/quota/plan.go:244-247`).
- **The second rate source**: `scripts/reprice.py` as a pricing path and
  `data/rate-cards/*.json` as a runtime pricing input.
- **Dead and unpublished state**: `quota_edges.log` (writer only,
  `internal/quota/tracker.go:1025-1086`), `EdgeRecord.ResetCredit`,
  `Tracker.EdgesTxt`, the `fabricated_reset.go` standing audit (archived
  as a record; the ingest gate it audits is the mechanism now), and every
  field whose only write is a constant (`Collection.Mode` as specified,
  `SDKObservation.ReasoningSettings` as a constant, hardcoded provenance
  strings) — each replaced by a computed value or an absent field under [§5](#5-honesty-invariants-as-schema-rules).
- **Dead configuration**: `web.auto_refresh_sec`, `quota.interval_sec`
  (the live interval is the plan registry's), and `openrouter.since_hours`,
  all settable and unconsumed;
  the `quota.durable_dir` alias.
- **Retired spellings**: the `--era` flag (a rename of window scoping that
  outlived its window; it becomes a usage error, never an ignored
  filter), `tokenbadger service` beside `quota service`, `openrouter-upstream`
  in documents, and the legacy endpoint duplicates of [§6.5](#65-legacy-endpoints-answers-a6).
- **Diverged documents**: every tracked document whose normative claims
  this architecture supersedes is corrected or archived in the same
  campaign that lands the code — the price model's cost-summing
  prohibition ([§4.4](#44-the-canonical-dollar)), the usage ledger's storage section ([§3.2](#32-is-the-persistent-ledger-still-the-target-no-answers-a3)), the
  mount-liveness and durable-directory instructions that contradict
  `AGENTS.md:96` and [§3.4](#34-one-durable-root-resolver), the transcript-cache version claims (the code
  is at v9, `internal/local/cache.go:43-44`), and `roadmap.md`'s shipped
  tables, which are not authority for anything in this document. A design
  document that contradicts the tree is a defect of the same order as
  code that contradicts this one.

Nothing in this list touches measured evidence: QA records, dated
research measurements, and the archaeology packets are provenance, kept
under test 4 even where the conclusions they recorded are superseded.

---

## 9. Open questions, as principles

Five principles remain for the owner to rule on. Each is stated with the
concrete decisions it settles and the provisional position this
architecture builds under in the meantime (PA). Ruling on the principle
answers its consequences without further questions.

### 💬 [`OQ-ARCH1`](#OQ-ARCH1): Retention follows irreplaceability, not convenience

<!-- vantage: question id=OQ-ARCH1 leaning="Keep telemetry, edges, and tags unbounded; give probe-debug a retention window; any rotated authoritative segment is archived and stays readable by Collect." -->

**Do authoritative logs stay unbounded, with probe-debug the only log that rotates? Nothing in the tree rotates today, and probe-debug output alone is estimated at 25–75 MB/day.**

_Leaning:_ Keep telemetry, edges, and tags unbounded; give probe-debug a retention window; any rotated authoritative segment is archived and stays readable by Collect.

**Answer:**

#### What the ruling settles

- Consequence: telemetry, edges, and tags are kept unbounded (they are
  small and irreplaceable); probe-debug is the one log eligible for a
  retention window and rotation.
- Consequence: any rotation of an authoritative log produces an archived,
  checksummed segment that Collect can still read, rather than a deletion.
- Consequence: derived caches carry no retention policy at all; any may be
  swept at any time.

> Provisional (PA): no rotation is built now; growth is measured by
> `doctor` and reported, and rotation is designed when a measured size
> demands it. Building nothing is reversible; deleting history is not.

### 💬 [`OQ-ARCH2`](#OQ-ARCH2): When evidence is ambiguous, null the number or label the estimate

<!-- vantage: question id=OQ-ARCH2 leaning="Null until proven, per the founding bias for fidelity over completeness. Estimates are permitted where a derivation, not a guess, produces them and the envelope carries the basis." -->

**Where a producer's field semantics are unproven — token containment on a new source, subscription capacity before calibration — does the owner prefer a null until semantics are proven, or a labeled estimate whose basis is named?**

_Leaning:_ Null until proven, per the founding bias for fidelity over completeness. Estimates are permitted where a derivation, not a guess, produces them and the envelope carries the basis.

**Answer:**

#### What the ruling settles

- Consequence: AGY totals stay warnings, not numbers, until containment
  is empirically settled (`docs/design/agy-token-accounting.md:13,125`
  currently claims both).
- Consequence: unmeasured subscription capacity keeps shadow cost null
  (`capacity_unknown`) rather than pricing at a guessed utilization.
- Consequence: reconstructed attribution across gaps ([§6.3](#63-attribution-and-calibration-live-in-derive)) is published
  labeled, or withheld, by the same ruling.

> Provisional (PA): null until proven, per the founding P1. Estimates are
> permitted only where a derivation, not a guess, produces them and the
> envelope carries the basis. This matches every honesty ruling to date.

### 💬 [`OQ-ARCH3`](#OQ-ARCH3): The only consumers owed stability are the owner and agents

<!-- vantage: question id=OQ-ARCH3 leaning="No external compatibility tier. If a real external consumer appears, it can be granted one at the envelope, which is the designed seam for exactly that." -->

**Is compatibility owed only to the owner's workflows and to agents reading current envelopes, and not to hypothetical external consumers of legacy endpoints, flags, or schemas?**

_Leaning:_ No external compatibility tier. If a real external consumer appears, it can be granted one at the envelope, which is the designed seam for exactly that.

**Answer:**

#### What the ruling settles

- Consequence: [§6.5](#65-legacy-endpoints-answers-a6)'s endpoint deletions and [§8](#8-deletion-policy)'s spelling retirements
  proceed on PF's two-release schedule without a versioned legacy tier.
- Consequence: envelope schema changes are versioned and announced in the
  schema itself, but old envelopes are not served side by side.
- Consequence: collected-evidence files are recollected across schema
  changes rather than migrated.

> Provisional (PA): no external compatibility tier. If a real consumer
> appears, it can be granted one at the envelope, which is the designed
> seam for exactly that.

### 💬 [`OQ-ARCH4`](#OQ-ARCH4): Benchmarks consume this project's evidence; they are not this project

<!-- vantage: question id=OQ-ARCH4 leaning="Benchmarks are out of scope for the program boundary and in scope as evidence consumers. The boundary costs nothing to move later because the evidence contract is the interface either way." -->

**Does evaluating models on constructed tasks stay outside the program boundary, reading tokenbadger's evidence exports, rather than being built into either program?**

_Leaning:_ Benchmarks are out of scope for the program boundary and in scope as evidence consumers. The boundary costs nothing to move later because the evidence contract is the interface either way.

**Answer:**

#### What the ruling settles

- Consequence: no benchmark harness, scorer, or index computation is built
  into either program; the documents remain research, clearly statused.
- Consequence: the role-index and ranking artifacts are consumers of
  `collect` evidence, regenerated from it, never a second cost source.
- Consequence: a future benchmark project gets its own repository and
  consumes the evidence contract like any agent.

> Provisional (PA): benchmarks are out of scope for the program boundary
> ([§1.2](#12-what-this-project-is-not), D15) and in scope as evidence consumers. The boundary costs
> nothing to move later because the evidence contract is the interface
> either way.

### 💬 [`OQ-ARCH5`](#OQ-ARCH5): The system is pull-only; urgency is shown, never pushed

<!-- vantage: question id=OQ-ARCH5 leaning="Pull-only. A push channel, if ever wanted, is an agent consuming the Brief envelope, outside both programs." -->

**Does tokenbadger answer only when asked — no notifications, no dispatched remediation, however story-worthy a quota unreset or stall cascade — with every finding a derivation its consumers poll?**

_Leaning:_ Pull-only. A push channel, if ever wanted, is an agent consuming the Brief envelope, outside both programs.

**Answer:**

#### What the ruling settles

- Consequence: S11 and S14 alerts are Brief events and `doctor` findings,
  with freshness bounded by the recorder's poll and the scan snapshot,
  never webhooks or dispatched remediation.
- Consequence: the recorder's hysteresis ([§6.1](#61-what-the-recorder-records)) is tuned for record
  correctness, not for alert latency.
- Consequence: "last eight hours, what happened" remains a pull gesture
  (S1); no digest or morning feature is built on top of it.

> Provisional (PA): pull-only, consistent with the post-hoc founding
> intent and the S1 ruling. A push channel, if ever wanted, is an agent
> consuming the Brief envelope — outside both programs.

---

## 10. Decision ledger

| ID | Date | Decision | Governs |
| :--- | :--- | :--- | :--- |
| D1 | 2026-11-01 | Tokenbadger is two programs — the post-hoc accounting program and the quota recorder — sharing one durable directory and a contract layer, with no cross-imports of internals. Answers A1 | [§1.3](#13-one-program-or-two-two-programs-answers-a1), [§2.2](#22-which-packages-own-the-layers-and-their-fates-answers-a4), [§6](#6-the-quotaaccounting-seam) |
| D2 | 2026-11-01 | Provisional (PA): the two programs ship as one binary with disjoint subcommand trees until the import graph makes a split free; write authority and the dependency boundary are immediate | [§1.3](#13-one-program-or-two-two-programs-answers-a1) |
| D3 | 2026-10-21 | Canonical cost is one blended dollar (actual metered + fully-loaded subscription shadow), always labeled and drillable; the price model's blanket no-summing prohibition is superseded in its narrowed form | [§4.4](#44-the-canonical-dollar) |
| D4 | 2026-11-01 | One derivation layer: `internal/derive` computes every reported number; `internal/aggregate` and `internal/report` are retired as computing packages into it. Answers A4 | [§2.2](#22-which-packages-own-the-layers-and-their-fates-answers-a4), [§4.5](#45-what-happens-to-aggregate-derive-and-report) |
| D5 | 2026-11-01 | One envelope is mandatory for every HTTP and CLI-JSON derivation result; no handler computes or hand-writes its own JSON. Answers A5 | [§2.3](#23-one-envelope-mandatory-answers-a5) |
| D6 | 2026-11-01 | One durable-root resolver in `internal/config` with the five-step precedence of [§3.4](#34-one-durable-root-resolver); git probing, cwd candidates, and all alias spellings are deleted. Answers A2 (with [§3.3](#33-the-state-ownership-table)) | [§3.4](#34-one-durable-root-resolver) |
| D7 | 2026-11-01 | Provisional (PA): the persistent SQLite ledger is retired as the target; ephemeral collect-and-derive over source stores is the storage architecture, and any future materialized store is derived state only. Answers A3 | [§3.2](#32-is-the-persistent-ledger-still-the-target-no-answers-a3) |
| D8 | 2026-11-01 | The quota recorder takes an exclusive lock on the durable root; single-writer is enforced by mechanism, and the web tier writes only derived caches and runs no sync or probe | [§3.3](#33-the-state-ownership-table), [§6.4](#64-what-may-never-cross) |
| D9 | 2026-11-01 | Grains are never pooled, for timing or for dollars; the four pooling sites of [§4.3](#43-the-four-pooling-sites-are-violations) are violations to remove with mixed-grain regression tests | [§4.1](#41-the-rule-stated-enforceably)–4.3 |
| D10 | 2026-11-01 | One rate source: the pinned `internal/pricing` card table; the Python repricer and JSON card dumps cease to be pricing inputs | [§4.6](#46-one-rate-source) |
| D11 | 2026-11-01 | Honesty invariants H1–H8 are schema rules on evidence types and the envelope; corruption is never presented as emptiness, and freshness is computed, never asserted | [§5](#5-honesty-invariants-as-schema-rules) |
| D12 | 2026-11-01 | Edge token attribution and calibration are Derive derivations over the seam; the recorder records transitions only, and its session parser and cache are deleted | [§6.3](#63-attribution-and-calibration-live-in-derive) |
| D13 | 2026-11-01 | Confirmation hysteresis completes classification at record time; unclassified decreases are never recorded as resets, and per-window steps are the canonical percent series. Answers the S14 mechanism | [§6.1](#61-what-the-recorder-records) |
| D14 | 2026-11-01 | Legacy duplicate endpoints (`explore/*`, `performance/*`, legacy session aggregates) are deleted; quota diagnostic endpoints are retained read-only under the envelope per PF. Answers A6 | [§6.5](#65-legacy-endpoints-answers-a6) |
| D15 | 2026-11-01 | Provisional (PA): benchmarks and indices are outside the program boundary and consume the evidence contract as external readers. Answers A7; principle at [`OQ-ARCH4`](#OQ-ARCH4) | [§1.2](#12-what-this-project-is-not), [§9](#9-open-questions-as-principles) |
| D16 | 2026-11-01 | S11–S14 are assigned derivation owners and homes on the existing five surfaces and CLI; no new surface is created for them | [§7.3](#73-where-s11s14-live) |
| D17 | 2026-11-01 | Deletion is the default disposition for diverged code under the four tests of [§8.1](#81-the-principle); irreplaceable evidence is archived, its mechanisms still deleted | [§8](#8-deletion-policy) |
| D18 | 2026-11-01 | Provisional (PA) positions at [`OQ-ARCH1`](#OQ-ARCH1) (no rotation yet), [`OQ-ARCH2`](#OQ-ARCH2) (null until proven), [`OQ-ARCH3`](#OQ-ARCH3) (no external compatibility tier), and [`OQ-ARCH5`](#OQ-ARCH5) (pull-only) are in force until the owner rules on the principles | [§9](#9-open-questions-as-principles) |

No open question stands without a ledger row: [`OQ-ARCH1`](#OQ-ARCH1), [`OQ-ARCH2`](#OQ-ARCH2),
[`OQ-ARCH3`](#OQ-ARCH3), and [`OQ-ARCH5`](#OQ-ARCH5) are governed provisionally by D18, and [`OQ-ARCH4`](#OQ-ARCH4)
by D15. The settled rulings PA–PF and the story, surface, and derivation
decisions of [web-experienced-user](web-experienced-user.md) remain in
force as recorded in its Decision Ledger and are not restated here.