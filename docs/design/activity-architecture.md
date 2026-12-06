---
title: "Observe agents without owning their execution"
date: 2026-10-09
status: accepted
stage: CURRENT
next: "Maintain the existing application contract; unfinished replacement delivery is owned by the delivery design"
tags: [design, activity]
summary: "A standalone read-only host dashboard consumes private source snapshots from optional harness observers."
---

# Observe agents without owning their execution

**Status:** 2026-10-14. This document describes the existing application and its preserved scope decisions. Source inspection confirms integrated activity, usage, quota, and discovery; historical verification below is not a fresh standalone gate. The [repository audit](../repository-status.md) owns current checks and the [delivery design](delivery.md) owns unfinished indexing work.

> **In short.** Publish bounded observations where execution is known, then collect them on the host without gaining agent-control authority.

**Needs your ruling:** None for the first version.

**Reads with:** [Research](../research/capabilities.md), [implementation plan](implementation-plan.md), [task record](tasks.md) and [source interface](../reference/activity-v1.md).

## Boundaries

The standalone subtree owns a Go host collector/server, a React/TypeScript/Vite frontend,
an optional generic recording pack, and agent-usage history transformations. It is one
application with one workspace/source inventory: live activity, token/model usage and
cost analysis are views of discovered agent evidence, not separate tools doing duplicate
discovery. Reuse existing tested Bedrock Spend accounting rather than rebuilding it.

It does not own orchestration, permissions, model calls or agent communication. No mutation
HTTP endpoint, shell execution proxy or arbitrary file viewer belongs in this version.
History ingestion may inspect supported local harness records to extract safe accounting
evidence; that does not authorize retaining or serving prompts, transcript text or secrets.

The application is now extracted into this private standalone repository. Optional YOLO pack adoption, host deployment, and public distribution remain separate steps. Personal dotfiles policies and deployment selection must not become dependencies.

## State and failure semantics

Execution state, attention and source freshness are independent. Running children remain visible under an idle parent. A stale source retains last-known state and discloses stale observation; it never silently becomes completed. A child requesting its supervisor is not necessarily requesting the human. Unsupported coverage is not an empty worker list.

Each producer startup owns one snapshot file with a monotonic sequence and opaque startup ID. Session identity is separate. Parent edges are explicit, not inferred from task text. The collector uses registered source locations for workspace attribution, not arbitrary paths from producer payloads. Overlapping observations require exact identity, not matching labels.

Filesystem notifications may be lost; bounded periodic reconciliation repairs them. Atomic replacement gives readers a complete snapshot. Malformed, oversized, unsafe or inaccessible inputs become sanitized coverage diagnostics. Observer failure must not stop, retry or delay model requests. Coalesced observation work runs outside awaited execution hooks.

## Browser and security

[Server-Sent Events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events/Using_server-sent_events) carry one-way live snapshots. A fresh GET snapshot repairs missed updates on reconnect. Normal polling is the source-reconciliation fallback, not a control channel.

The service defaults to loopback. Host/origin validation, bounded input, private files and escaped labels defend local browser exposure. Raw prompts, task instructions, tool arguments/results, shell output, credentials and raw exception bodies are not recorded. Purpose labels must be intentionally safe; this is not automatic prompt redaction.

## Shared inventory and distinct transformations

The same registered workspace inventory supplies live observation roots and supported
history roots. Activity state, historical usage and accounting uncertainty remain separate
evidence types. Multiple transformations can consume one discovered source without
repeating filesystem discovery or claiming different coverage silently. A historical token
record never acts as a liveness heartbeat, and an unpriced request is not free.

The first version exposes a historical usage view alongside live work and reuses the
existing accounting engine. Its canonical source is the nested engine module with a
small public integration bridge. Any former-repository compatibility symlink belongs
to that repository, not this extraction. Source, catalog and tests remain inside this
project, without a second engine copy or a former-repository runtime dependency.
Shared inventory supplies both transformations.

## Historical cost projection

The usage API retains known Bedrock list-price subtotals, but its complete estimate
for an observed window/group stays unknown if any provider is unpriced or excluded.
In particular, confirmed non-Bedrock token usage must not render as free service.
The application projects a null complete cost and explicit partial status for those
exclusions while preserving the engine's existing Bedrock-scoped summaries and
counts unchanged. This is a new application interface, not a historical rewrite.
Missing token counters stay distinguishable from measured zero. Duration buckets
are subdivisions of cache-write usage, not extra tokens added to the same total.

## Automatic provider quota capture

The same agent-usage application must capture available provider quota observations
without requiring the operator to launch a separate collector. The user's phrase
**quota edges** refers here to recorded changes in allowance utilization, limits,
active windows and resets, plus observation failures or gaps; it is not a provider
billing term. Claude is the first concrete provider; other providers need
explicit support or an honest unavailable/unsupported state, not a fabricated zero.

Capture belongs to the existing application lifecycle and retains useful history,
not only a current dashboard value. Provider/account identity and freshness remain
explicit. Quota percentages are not token quantities or dollars, and a reset is not
negative consumption. The existing credential owner still refreshes credentials;
the observer must not copy, log, refresh or rewrite them. Provider rate limits and
server-requested retry delays must be respected.

This capability is locally implemented and tested through offline provider fixtures,
retained-history regressions and the integrated browser wire; see [quota QA](../quota/qa.md).
Live provider collection and host adoption were not exercised during integration.
The existing separate watcher remains until deliberate coordinated adoption; it is
not a required second service in the delivered application.

## Cohesive host and ad hoc defaults

The delivered product is one host-runnable application, also usable for ad hoc
reports in a jail. Dashboard and reporting commands share the configured inventory,
accounting cache and retained quota evidence. An ordinary report must not require
window-extraction scripts, a separately started quota collector or knowledge of
internal accounting commands.

**Incremental reuse is the normal path.** Owned persistent state survives process
restarts; report windows filter that state rather than selecting a fresh database.
First-run initialization must be visible and distinguishable from rebuilding an
existing cache. Inventory changes, stale data, failed updates, deadlines and malformed
state must not silently trigger a full rebuild or erase the last useful result.
Concurrent dashboard/report use has one routine writer: the daemon. Every report
queries committed owned state read-only, without producer discovery, registry
writes, writer-lock competition or quota sampling. `--cached` is a compatibility
no-op. Missing cache directs users to start or deploy the daemon; stale/incomplete
cache remains a disclosed result, not an instruction to ingest during reporting.

Daemon progress callbacks publish committed cache counters without recomputing
history while holding the application writer lock. Retained usage windows remain
visible until the unlocked report projection finishes; that pending publication is
not presented as newly ready. First publication remains loading. This prevents
report work from consuming the bounded ingestion job's time.

Exact correlation between independent Claude evidence and selected history uses
session/request and session/entry keys computed once per read query, not a full
selected-history scan for every observation. This is temporary query work, not a
persistent cache rebuild, producer read or write-side index migration.

Rebuilding existing accounting state is deliberate maintenance: require an explicit
maintenance command and force/confirmation option. That command acts only on owned
cache state, preserves quota observations and never modifies source histories or
credentials. An ordinary host or jail invocation must make the safe path easier than
a cold full-history import. Unsupported providers and unknown invoice costs remain
explicit; cohesive tooling does not invent missing evidence.

The cohesive implementation passes local gates and independent correctness review;
see [defaults QA](../defaults/qa.md). Complete synthetic multi-day/replacement/maintenance
checks and truthful partial real-cache reuse are verified. Full-history initialization
and practical throughput, interactive browser verification and host adoption remain
separate limitations, not silently completed acceptance.

## Automatic workspace and host discovery

The profile describes **where to look**, not an exhaustive enrollment list. Normal
startup and periodic reconciliation discover existing and newly created workspaces
under configured collection paths. Defaults cover the user's code, projects and
dotfiles collections. A Git root or a directory containing `.yolo` identifies a
workspace; Git is not required. Discovery continues into legitimate nested
workspaces but does not treat producer histories, owned state or tool/dependency
caches as workspace collections. Users must not rerun enrollment scripts after
creating another workspace. Generated `.wharf`/`.direnv` trees and Python package
installation directories are not automatic workspace collections. Ordinary Git
worktrees (additional repository checkouts) remain discoverable; explicitly configured
workspace/native roots still authorize their chosen locations.

Accounting looks up retained directory metadata only for authorized paths it visits;
it does not deserialize every old directory row at startup. Reconciliation discards
obsolete generated-dependency continuations without deleting retained accounting or
directory metadata. This fixes the identified startup mechanisms locally; host
throughput and completion still require redeployment and measurement.

Supported histories in standard native host agent directories join the same
accounting lifecycle. This authorizes reading supported history locations, not
recursively inspecting the entire home directory, credentials or unrelated files.
Unsupported clients remain explicit. Native cwd may group records under a trusted
workspace for display, but it does not grant source or report-scope authority.
Removing a native history path excludes its cached records unless a genuinely
authorized physical workspace copy also supplies them. Manual roots remain
optional additions, not the default operating model. One discovered inventory feeds live activity and
accounting; accounting records never substitute for live observer evidence.

New sources enter incremental accounting without a fresh database. Incomplete,
unreadable or interrupted discovery retains useful cached membership and facts,
with visible coverage diagnostics; it does not erase history or announce complete
coverage. Explicit removal of a configured collection changes reporting scope
without deleting retained accounting. A discovered workspace count above the old
32-root enrollment limit must not silently omit sources or reject ordinary use.
The application keeps bounded traversal and response projections while disclosing
partial discovery instead of making manual enrollment the safety mechanism.

Automatic startup/reconciliation is implemented and locally verified; see
[discovery QA](../discovery/qa.md). [The persistent-cache requirement](#cohesive-host-and-ad-hoc-defaults)
still applies. User-service deployment is explicit below; observer installation
and actual host adoption remain separate from automatic source discovery.

## Durable diagnosis and user-service deployment

The daemon retains bounded private operational logs covering startup, discovery,
ingestion phases, source paths/cursors, progress, timings and safe error classes.
No credentials, raw error bodies or transcript/event payloads enter diagnostics.
Observers cannot change accounting outcomes. Public usage projections remain
sanitized; private source paths are not new browser fields.

`tokenbadger deploy` installs the current executable and a Linux systemd user
unit, then reloads, enables and restarts that unit on every deployment. `just deploy`
builds first. No sudo, forced cache rebuild or lingering-policy change is implied.
Deployment is tested with a fake user manager, and the October11 host user journal
verifies actual service startup and its loopback listener. Boot-before-login behavior
and full-history throughput remain unverified. [Operating instructions](../../README.md#linux-user-service-deployment-and-diagnostics)
own the commands and private log locations.

## Adoption

Explicit source roots and optional pack loading provide a working local path before upstream changes. YOLO integration should publish machine-readable discovery and source-root mapping without taking ownership of harness status. Dotfiles can adopt the generic pack without removing sibling mods or reimplementing the dashboard.

The recording pack remains independently useful to any consumer and does not perform
pricing. The unified application applies activity and accounting transformations separately:
neither successful request telemetry nor usage history proves current worker inventory.
The outstanding complete-accounting capture improvement remains a separate versioned
producer effort, not something achieved by combining the UI.

## Decision ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | User authorizes building a working first version here, without waiting on nonblocking questions. | 2026-10-09 | [Boundaries](#boundaries) | Local integration verified |
| D2 | Initial product is read-only; no agent actions or two-way communication. | 2026-10-09 | [Browser and security](#browser-and-security) | GET guards/observer boundaries verified |
| D3 | All project code, pack source, tooling and project docs live in this independently extractable subtree. | 2026-10-09 | [Boundaries](#boundaries) | Components and canonical engine integrated |
| D4 | User makes live activity and historical token/cost analysis one agent-usage application with shared workspace/source discovery and distinct transformations. | 2026-10-09 | [Shared inventory](#shared-inventory-and-distinct-transformations) | Cached API/UI and passive history verified |
| D5 | Application implementation choice: excluded provider costs make the complete observed estimate unknown while known Bedrock subtotal and legacy engine semantics are preserved. | 2026-10-09 | [Cost projection](#historical-cost-projection) | Tests and actual UI verified |
| D6 | User requires provider quota observations and edges to be captured by the existing monitor, starting with Claude, without running a separate collector. | 2026-10-09 | [Automatic quota capture](#automatic-provider-quota-capture) | Offline integrated capture/history/wire verified; adoption separate |
| D7 | User requires one cohesive host/ad hoc application that reuses persistent incremental state by default; rebuilding cache must be explicit forced maintenance rather than an easy accidental path. | 2026-10-09 | [Cohesive defaults](#cohesive-host-and-ad-hoc-defaults) | Persistent reports and forced-generation maintenance locally verified; full-history throughput incomplete |
| D8 | User requires automatic discovery under configured collection paths and supported native host directories; new Git or `.yolo` workspaces appear without remembered manual enrollment. | 2026-10-09 | [Automatic discovery](#automatic-workspace-and-host-discovery) | Locally implemented and verified; host adoption separate |
| D9 | User requires reports to query committed state read-only; routine ingestion belongs exclusively to the daemon. | 2026-10-11 | [Cohesive defaults](#cohesive-host-and-ad-hoc-defaults) | Read-only and missing-cache regressions verified |
| D10 | User requires durable private operational diagnostics and a deployment command that installs, enables and restarts a user service on each deployment. | 2026-10-11 | [Diagnosis and deployment](#durable-diagnosis-and-user-service-deployment) | Offline logging/fake-manager deployment verified; host service startup observed |

These are scope rulings, not evidence of complete harness coverage or deployment.
