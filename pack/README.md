# Agent Activity observer pack

**Optional, metadata-only, read-only observers. Nothing here installs or enables itself.**
No model calls, agent actions, dashboard control channel, transcript reads, or host services.
The installed Pi API baseline checked here is `@earendil-works/pi-coding-agent` 1.0.4;
older lifecycle/UI surfaces have not been validated.
Node 24+ is required for the snapshot helper and offline tests. Runtime code has no npm
dependencies; npm dependencies are development tools only.

## Load independently

Use one loading route per harness. From an extraction containing this `pack/` directory:

```sh
# Pi only, one explicitly requested extension in a NEW session:
pi --extension /absolute/path/to/pack/pi/observer.ts

# Claude only, one explicitly requested plugin in a NEW session:
claude --plugin-dir /absolute/path/to/pack/skills/agent-activity
```

The latter uses current **function hooks**, not settings command hooks. Claude Code mods
require a compatible build and permission to load mods; the implementation was validated
with 2.1.291 and inspected against the 2.1.288 declarations. Older/non-CLI builds are not
supported. No function-hook enable flag or permission policy is set by this pack. If your
build requires a function-hook opt-in, configure that yourself using its own documentation.
Do not register `write-snapshot.mjs` directly as a classic hook: its stdin expects an
**already projected activity snapshot**, not a classic hook's raw event.

Alternatively, deliberately select this folder as a **YOLO user-config pack** alongside
existing harness packs, after inspecting its footprint:

```sh
yolo pack lint /absolute/path/to/pack
yolo pack footprint /absolute/path/to/pack
```

An example user-config entry (instruction only, not an executed deployment):

```json
{ "packs": ["pi", "claude", "file:///absolute/path/to/pack"] }
```

[`pack.json`](pack.json) uses current `requires`, `files`, and wrapped-plugin `skills` contributions.
The Pi entry imports its private runtime under `~/.local/share/agent-activity/`; Claude
loads the wrapped plugin under `~/.claude/skills/agent-activity/`. This copies no personal
policies, enables no environment flags, and does not replace either harness's settings.
Keep development `node_modules/` out of distributed packs: YOLO's local footprint also
inspects untracked files, although this pack contributes none of that directory.
There is no need to run npm install in a delivered pack.

## Deliberately register the source root

Loading an observer is the explicit recording opt-in. Its default is
`<initial session cwd>/.yolo/agent-activity/v1`. Register that workspace in the dashboard
server separately. To choose an exact root, set **absolute** `AGENT_ACTIVITY_ROOT` before
starting the harness and register that same root with the server's `--source-root` option.
The observer cannot verify server registration; it never discovers other workspaces.
Relative overrides fail closed. The initial workspace remains fixed until a new session
producer is started; a mid-session `/cd` does not silently move existing observations.

The writer creates directories as 0700 and snapshots as 0600, checking every directory
ancestor for links/unsafe ownership, refusing non-sticky shared writable ancestors,
refusing an existing public source root, and refusing linked/hard-linked or public
snapshot files. It never chmods existing user directories to repair them. Use a dedicated
private root, not `/tmp` itself or a public project directory. POSIX ownership/mode
checks are best effort on platforms without `getuid`; Windows has not been validated.
As with Node pathname-based operations generally, a hostile same-user process replacing
ancestors between checks is not fully excluded (no `openat` directory-fd traversal).

Each observed session startup gets a nonce producer ID and isolated `<producer-id>.json`.
A session ID is independently SHA-256 projected, so session-file paths are not emitted.
Writes are serialized/coalesced, size bounded to 1 MiB, and atomically replaced. Items
are allowlisted: IDs, explicit parent edges, generated generic names, state, attention,
model/tool metadata, and timestamps only. Freeform child labels/descriptions/goals,
prompts, task text, commands, tool arguments/results, error messages, output and PIDs
are never serialized. Model/tool identifiers outside a bounded metadata alphabet are
omitted. Producer display name is intentionally generic; workspace path is the one
approved path field.

The first 499 non-main identities are retained for a producer; subsequent new identities
are omitted with a count rather than recycling IDs. This is a deliberately bounded first
version, not unbounded history. Upstream omission counts are added (byte truncation is
counted as one additional unknown omission, a lower bound). Missing rows keep their last
observed state; disappearance, staleness and shutdown never mean child completion.
After shutdown the final snapshot remains; the server owns view retention/freshness.

## Actual coverage

| Harness | Main                               | Children                                                           | Tasks                                                                  | Attention | Heartbeat                                   |
| ------- | ---------------------------------- | ------------------------------------------------------------------ | ---------------------------------------------------------------------- | --------- | ------------------------------------------- |
| Pi      | lifecycle + model/tool identifiers | partial when async-status v1 is available; otherwise unsupported   | partial when shell-task v1 service is available; otherwise unsupported | partial   | real quiet-time publication every 5 seconds |
| Claude  | lifecycle + model/tool identifiers | partial via read-only `$.agent.list()` at observed hook boundaries | unsupported                                                            | partial   | **false**, event-driven only                |

Pi requests only **untargeted `status`** on `subagents:rpc:v1:request`, with correlated
versioned replies and a 1.5-second timeout. It never calls spawn/manage/steer/stop/resume,
cost, transcript/fleet views, or execution tools. It projects `data.asyncSnapshot` with
parent edges and upstream truncation. It intentionally does **not** combine `data.fleet`
with async rows: fleet keys have no public async-ID crosswalk, state or parent edges,
so doing so could double-count work or invent relationships. **Foreground child coverage
is missing**, not inferred from PIDs or activity text. Async nested coverage is bounded
by the upstream snapshot (currently default 20 runs, 8 children/node, depth 3, 32 KiB).
No separate child-process liveness or exhaustive nested graph is claimed. Ambient Pi
loads in `PI_SUBAGENT_CHILD=1` background runners are skipped to avoid duplicate main rows.

Shell tasks use `pi-background-tasks:v1:discover` / `:service`, and only `isAvailable`,
`list`, and `subscribe` on a matching session's v1 service. Only `started`, `finished`, and
`watch-fired` discriminants trigger rereads; command/output-bearing fields are never inspected.
`output-committed` events are ignored to avoid scan/write storms; periodic scans reconcile quiet
status. No start, stop, logs, watches, wake, or management method is called. Other shell commands and
services without that public contract are not covered.

Pi blocking UI prompts identify user attention. Child `needs_attention` lacks a public
recipient, so its attention is `unknown`, not an invented supervisor/user routing.
Reported failure states become error attention. Claude observes `session.start`,
`turn.start`, `tool.call`, `turn.complete`, and `session.end`; `AskUserQuestion` supplies
main-loop user attention while it awaits. Agent status is refreshed only at those
boundaries. Agent descriptions/names are deliberately discarded, nested parent IDs
are preserved when present, and missing parents/cycles count as omitted. Claude's list
has no child-model field, so no child model is invented.

Claude uses fixed argv `["node", "<plugin-root>/hooks/write-snapshot.mjs", "publish"]`
with a bounded **projected** DTO on stdin, never shell interpolation. The short-lived
helper is a writer, not agent-liveness proof; **heartbeat is false**, even if the helper
runs successfully. Quiet Claude sessions therefore become stale honestly. Main-loop
tool hooks do not await helper writes. Shutdown drains best effort under the engine's
short end budget; forced exit/hot reload may leave the last-known main state.
Observer failures yield a fixed diagnostic only and never retry/swallow the engine's
`next(e)`, which is called exactly once in each middleware.

### Duplicate guards and remaining upstream seams

Pi uses a process-global session/cwd owner claim; multiple loaded copies emit one producer.
Claims and subscriptions are released on session shutdown. Claude uses a module registration
guard and process-local `AGENT_ACTIVITY_CLAUDE_OWNER` environment claim, established before
calling the next plugin in the session-start chain. It is cleared on ordinary session end,
including `/clear`, then a new producer starts lazily on the next observed hook. Do not set
this internal owner variable yourself. If a mod hot-reloads or its end hook is cut before
cleanup, **restart Claude**: the claim can suppress a replacement rather than risk duplicate
recording. An inherited owner for a different session is ignored, but an independent process
resuming the **same** session with that inherited claim is conservatively suppressed; there is no
validated mod process-identity/singleton API here. Overlapping starts outside the normal serialized
session-start chain are not claimed duplicate-safe. Never load both the explicit source and
delivered copy intentionally.

Pending seams for fuller coverage (not prerequisites for this partial opt-in version):

- Pi: public foreground terminal/state/parent records, plus a public fleet↔async identity
  crosswalk, so foreground and async rows can be merged without duplication. A richer
  untruncated nested observation feed is needed for complete child coverage.
- Claude: a public read-only shell/background-task inventory with IDs/status/parent
  relationships. Current inspected `EngineInterface` exposes `agent.list`, not a task-list
  service. Task-related classic event fields are not an exhaustive inventory.
- Claude: a documented session-scoped quiet-time observer/timer and reload-safe per-process
  singleton/cleanup seam. Current mod global declarations have no timer API; no imaginary
  heartbeat hook or detached liveness daemon is used. Child-model and explicit attention
  recipient metadata would also improve coverage.

## Compose with an agent-usage application

Activity and historical token/cost analysis can share the application's registered workspace/source
inventory **without sharing transformations or recording twice**. This pack remains pricing-neutral:
activity-v1 contains no usage/billing counters, and the pack neither reads nor copies the
independently packaged `cloud-usage` metadata journal/accounting implementation. Configure each
source root in that one inventory; activity snapshots and historical usage journals remain distinct
formats with independent retention/freshness and permissions. The host inventory, not emitter
workspace claims, decides which workspace owns a source.

Later native YOLO optional recording can load this same Pi extension/Claude plugin and separately
load the generic cloud-usage package. Select exactly one delivery route for **each** recorder;
do not also load personal packs that deliver the same cloud-usage hooks, and do not fork either
recorder into the application. The activity loader guard is specific to activity and is not a
substitute for cloud-usage's own duplicate guard. No personal prompts, permission policy, model
routing or pricing tables belong in either native activity-loader handoff. This component changes
no accounting code and requires no native YOLO deployment for its standalone opt-in route.

## Offline validation and fixtures

```sh
cd /absolute/path/to/pack
npm ci --offline --ignore-scripts
npm test
npm run lint
npm run typecheck:pi
npm run check:pi-loader
npm run format:check
claude plugin validate ./skills/agent-activity
```

Pi typechecking uses the current installed API by default from
`$HOME/.local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent`; override
`PI_AGENT_MODULE` with another installed package root. No vendor API/personal code is
copied into this pack. The [loader check](scripts/check-pi-loader.mjs) optionally loads the standalone
entry through that same installed extension loader, without starting a session or model.
No inference is needed or performed by any test.

`npm run fixtures` exercises both real adapters, Pi's private publisher, and Claude's
actual helper parser/writer in temporary private directories, then copies the exact
emitted snapshots into [`fixtures/synthetic-pi.json`](fixtures/synthetic-pi.json) and
[`fixtures/synthetic-claude.json`](fixtures/synthetic-claude.json). Inputs and API mocks
are in [`tests/harness.mjs`](tests/harness.mjs); orchestration is in
[`scripts/synthetic-snapshots.mjs`](scripts/synthetic-snapshots.mjs). All inputs are
synthetic; **do not register the fixture directory as live data**. Fixture tests compare
actual emissions, normalizing only startup nonce and coalescing-dependent sequence.
Regeneration intentionally gives the fixtures new startup nonces.

Permanent tests cover privacy canaries, strict DTO bounds, topology, bounded omission,
unsupported capabilities, real quiet-time publication, independent freshness/activity
timestamps, terminal retention, duplicate loading, helper argv/stdin safety, private
permissions, atomic writes, links/hardlinks, and exactly-once middleware/error propagation.

### Inspected evidence (local, read-only)

- Current YOLO manifest/interface: `/ctx/dotfiles/yolo-packs/matt-mods/pack.json`,
  `/ctx/code/yolo-jail/docs/reference/pack-system.md`, and
  `/ctx/code/yolo-jail/userguide/guides/claude-plugins-and-mods.md`.
- Current Pi types:
  `/home/agent/.local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent/dist/core/extensions/types.d.ts`;
  lifecycle/tool/UI events and `pi.events`, not a fabricated heartbeat API.
- Installed subagent public RPC:
  `/home/agent/.pi/agent/yolo-patched/pi-subagents/docs/extension-api.md`,
  `src/extension/rpc.ts`, and `src/runs/shared/async-status-projection.ts` in that package.
- Installed shell-task public contract:
  `/home/agent/.pi/agent/yolo-patched/pi-background-tasks/service.ts` and `core.ts`.
- Current Claude `EngineInterface`, lifecycle/agent/process/env types and mod globals:
  `/home/agent/.claude/mods/tok-stats/.claude-plugin/types/claude-code/index.d.ts`
  (written by 2.1.288); validation used actual Claude 2.1.291.

**Promotion status:** ready for review and explicit passive jail loading as this limited
v1 observer. Native YOLO adoption, host enablement, real-runtime passive confirmation,
complete child/task coverage, and a Claude heartbeat are **not** claimed complete.
