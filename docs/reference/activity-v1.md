---
title: "Activity snapshot v1 interface"
date: 2026-10-09
status: accepted
stage: CURRENT
next: "Maintain producer/consumer interface regressions; actual observer adoption remains separate"
tags: [interface, activity]
summary: "Private current-state observations shared by independent emitters and a read-only host dashboard."
---

# Activity snapshot v1 interface

This is activity evidence, not inference accounting or a control protocol.
Producer capability limits are part of the interface. New incompatible meaning
requires a new version; historical snapshots are not silently rewritten.

## Source registration and persistence

Each registered root contains one JSON snapshot per producer startup. The filename
uses a safe opaque producer ID. A producer owns only its own file; private parent
directories and files use 0700/0600. Replacement is atomic, with link/ownership
checks rather than following arbitrary paths. A source root can be the shared
workspace location below or an explicitly configured absolute root.

```text
<workspace>/.yolo/tokenbadger/v1/<producer-id>.json
TOKENBADGER_ACTIVITY_ROOT=<explicit-absolute-source-root>
```

The collector registers host workspace/source roots explicitly. Producer-reported
workspace paths do not authorize filesystem reads or establish host mappings.
No reciprocal repository mount or access to private jail temporary directories
is required. Default root selection and unsupported override handling must be
reported by each concrete emitter.

## Source example

All identifiers and names in this example are synthetic.

```json
{
  "version": 1,
  "producer": {
    "id": "pi-example-startup",
    "harness": "pi",
    "sessionId": "example-session",
    "workspace": "/example/workspace",
    "name": "Example workspace"
  },
  "observedAt": "2026-10-09T05:00:00Z",
  "sequence": 1,
  "capabilities": {
    "children": "partial",
    "tasks": "partial",
    "attention": "partial",
    "heartbeat": true
  },
  "items": [
    {
      "id": "main",
      "parentId": null,
      "kind": "session",
      "name": "Main session",
      "state": "idle",
      "attention": "none",
      "updatedAt": "2026-10-09T05:00:00Z"
    },
    {
      "id": "example-child",
      "parentId": "main",
      "kind": "agent",
      "name": "Worker",
      "state": "running",
      "attention": "supervisor",
      "model": "example-model",
      "tool": "bash",
      "startedAt": "2026-10-09T04:59:00Z",
      "updatedAt": "2026-10-09T04:59:30Z"
    }
  ],
  "omitted": 0
}
```

## Meanings and bounds

| Field | Meaning |
| :--- | :--- |
| Version | Integer 1; required types and enums validated |
| Producer ID | Opaque startup identity, separate from resumable harness session identity |
| Harness | `pi`, `claude` or `other` |
| Observed time | Actual producer observation/publication time, not last work activity |
| Sequence | Nonnegative monotonic counter within one producer startup |
| Capabilities | Children/tasks/attention: `complete`, `partial` or `unsupported`; quiet-time heartbeat separately declared |
| Items | Current or retained recent work; explicit stable IDs and parent edges within a producer |
| Kind | `session`, `agent`, `workflow` or `task`; a wrapper/task is not counted as another leaf agent |
| State | `idle`, `running`, `queued`, `paused`, `completed`, `failed` or `unknown` |
| Attention | `none`, `user`, `supervisor`, `error` or `unknown`; not inferred from quiet time |
| Model/tool | Optional bounded identifier/name; never arguments or results |
| Item times | Required updated time, optional started/ended times; absence is unknown |
| Omitted | Known rows left out of this bounded publication, not a universal missing-worker count |

Initial bounds: 1 MiB per file, 500 items, IDs 128 characters, names/models 160,
tools 80 and workspace strings 4096. Validate timestamp and number types.
Consumers project known safe fields and may ignore future fields; ignoring an
unknown field does not permit displaying or retaining its arbitrary contents.

Execution, attention and freshness never overwrite one another. Heartbeat is true
only when the producer really publishes while quiet. A separate helper being
alive does not prove that the agent is alive. Parent idle does not terminalize
children; missing child observations do not mean zero children.

No prompts, delegated task instructions, completion text, raw errors, shell
commands/output, tool arguments/results, credentials or arbitrary event dumps.
These exclusions do not change the independent accounting producer's obligation
to retain safe usage/model/route/correlation evidence in its own interface.

## Browser/server interface

Read-only endpoints:

```text
GET /api/health
GET /api/snapshot
GET /api/events  # Server-Sent Events, event name: snapshot
```

`GET /api/health` answers `{"status":"ok","build":{...}}`. `build` identifies the running binary as the Go
toolchain recorded it at build time: `revision` (the full commit id, empty when the binary was built without
version-control data), `time` (that commit's time), `modified` (true when the checkout had uncommitted or
untracked files, so the binary may not match `revision` exactly) and `go` (the toolchain version). The same
line is printed by `tokenbadger version`, by `tokenbadger deploy` before it installs, and in the service
log when it starts listening.

Snapshot and event payloads have the same projected shape:

```json
{
  "version": 1,
  "generatedAt": "2026-10-09T05:00:00Z",
  "mode": "live",
  "workspaces": [
    {
      "id": "example-host-workspace",
      "path": "/example/host/workspace",
      "name": "Example workspace",
      "sources": [
        {
          "id": "pi-example-startup",
          "harness": "pi",
          "sessionId": "example-session",
          "observedAt": "2026-10-09T05:00:00Z",
          "sequence": 1,
          "freshness": "fresh",
          "capabilities": {
            "children": "partial",
            "tasks": "partial",
            "attention": "partial",
            "heartbeat": true
          },
          "items": [],
          "omitted": 0
        }
      ]
    }
  ],
  "diagnostics": []
}
```

Mode is `live` or explicitly synthetic `demo`. Freshness is `fresh`, `stale` or
`unavailable`; default stale threshold is 15 seconds. Empty lists remain lists,
not null. Diagnostics expose sanitized codes/messages, never raw parse errors or
payloads. Browser reconnect obtains a new snapshot. There are no ingestion,
control, approval, cancellation or arbitrary file-reading endpoints.
