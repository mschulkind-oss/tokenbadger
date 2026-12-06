---
title: "Discovery walk bounds: ignore set, depth limit and diagnostics"
date: 2026-11-17
status: accepted
stage: CURRENT
next: "Decide whether lane worktrees under .tillr should be collected; set ignoreNames accordingly"
depends-on:
  - plan.md
---

# Discovery walk bounds: ignore set, depth limit and diagnostics

This is the reference for how `tokenbadger activity serve` bounds its walk of the profile's
`collectionPaths`. The [implementation contract](plan.md) defines the snapshot and
queue; this page covers what limits a walk and how to see them.

## Profile fields

All three discovery fields are optional. A missing field means no ignore rules and the default depth.

```json
{
  "version": 1,
  "collectionPaths": ["/home/you/code", "/home/you/.dotfiles"],
  "ignorePaths": ["/home/you/code/go/pkg"],
  "ignoreNames": [".tillr"],
  "discoveryMaxDepth": 6
}
```

| Field | Meaning | Validation |
| --- | --- | --- |
| `ignorePaths` | Absolute directories. Discovery never descends into one or anything under it. | Clean absolute paths (no `..`, `.` segments or trailing slash), at most 256. |
| `ignoreNames` | Directory base names skipped anywhere below a collection, in addition to the built-in list. | Plain names (no `/`, not `.` or `..`, no control characters), at most 255 bytes each, at most 256 names. |
| `discoveryMaxDepth` | Directories below a collection root that are still queued and checked for a marker. A direct child of the root has depth 1. | 1 to 32; default 6. |

A bad value fails profile load with an error naming the field. The profile is re-read on
every discovery pass, so a change applies on the next pass with no restart (the one
exception is `stateDir`). Previously retained workspaces that now fall under an ignore rule
are dropped on that pass.

Two things always win over an ignore rule: a path listed in `workspaces`, and a
`collectionPaths` entry itself (including one that sits under an ignored path or has an
ignored name). Ignoring `.tillr` therefore does not hide a lane workspace registered
explicitly. Ignore rules do apply to direct children of a collection.

## Built-in skip list

Skipped by directory name: `.git`, `.yolo`, `.claude`, `.pi`, `node_modules`, `vendor`,
`.cache`, `.npm`, `.venv`, `venv`, `__pycache__`, `.local`, `.wharf`, `.direnv`,
`site-packages`, `dist-packages`, `.pants.d`, `.tox`, `.mypy_cache`, `.pytest_cache`,
`.gradle`, `.terraform`, `.next` and `.turbo`.

Skipped by structure, because the name alone is ambiguous:

- A Go module cache: a directory named `mod` whose parent is named `pkg`.
- A Rust build directory: a directory named `target` that contains `CACHEDIR.TAG` or sits
  beside a `Cargo.toml`. A plain `target` directory is walked.

`.tillr` is not built in; whether lane worktrees are collected is the owner's choice.

## Diagnostics

These counters describe coverage and never make a finished walk count as incomplete. They
accumulate over one walk (all the passes from the first queue to the empty queue) and show
the totals when it ends.

| Code | Count of |
| --- | --- |
| `discovery-depth-limit` | Directories not queued because they are deeper than `discoveryMaxDepth`. |
| `discovery-ignored` | Directories skipped by `ignorePaths` or `ignoreNames`; the built-in list is not counted. |
| `discovery-queue-limit` | Queue entries dropped by the safety cap of 16,383 entries. The walk is depth-first, so the queue stays near depth times page fan-out and this should stay absent; if it appears, workspaces may have been missed. |
| `discovery-unreadable` | Directories below a collection root that could not be opened or listed: owned by another user, not a directory, vanished, or inaccessible. |

`discovery-partial` means the queue is not empty yet. Failure codes such as
`collection-unavailable` (a configured collection root that cannot be read) still mark a walk incomplete.

## Cadence

The queue is processed depth-first: a directory's children run before its siblings.
Direct children of every collection are checked on every pass. While the queue is
non-empty and the last pass expanded directories, the next pass follows after
`--rescan-interval`. When the queue is empty the walk is finished: `Complete` is true if
nothing failed, the fast cadence stops, and the next full walk starts after
`--discovery-interval`. Because depth is bounded, every walk ends. A steady-state pass reads `discovery.json` once and writes nothing unless
inventory changed; a queue-only change is written at most every 5 minutes.

The same profile also accepts `quotaLabels`, which is not a discovery field: a map from
quota window id to display label (at most 32 entries). It is documented in the
[quota backend](../quota/backend.md).
