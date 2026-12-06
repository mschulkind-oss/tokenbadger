---
title: "Existing activity and recording capabilities"
date: 2026-10-09
status: draft
tags: [research, activity, recording]
summary: "Separate verified local interface evidence from current implementation coverage and upstream adoption needs."
next: "Replace provisional coverage claims with the recorder test and passive acceptance results."
---

# Existing activity and recording capabilities

## Stack evidence

Inspected Vantage uses Go, an embedded React frontend, TypeScript, Vite, Tailwind,
Lucide icons, npm, Vitest/testing-library, ESLint/Prettier, Air and Overmind.
This project follows that specific combination rather than the older general
portfolio recommendation of a different web framework. Standard Go caches
are writable and shared; there is no worktree-local build cache.

Inspected locations, not runtime dependencies:

```text
/ctx/code/vantage/frontend/package.json
/ctx/code/vantage/frontend/vite.config.ts
/ctx/code/vantage/Justfile
/ctx/code/vantage/mise.toml
/ctx/code/vantage/go.mod
```

## Pi

Installed extension events cover session start/shutdown, agent execution and
individual tools. The final settled event differs from an intermediate end
because automatic recovery can continue. Extensions load in multiple modes;
observation cannot depend on terminal rendering.

Subagents expose process-local read-only status RPC and bounded current-worker
projections. Opaque Fleet display keys are not async run IDs. Foreground children
share the parent process and do not inherit ambient extensions. Detached children
can outlive their parent session. Existing status-file age is not a heartbeat;
quiet long tool calls can leave old files while work continues.

The managed background-task service supplies list/status and immutable lifecycle
subscriptions. Tasks are not additional agents. Service replacement requires
rediscovery rather than retaining stale references. No raw task output needs to
enter an activity record.

```text
/home/agent/.local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent/docs/extensions.md
/home/agent/.local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent/docs/sdk.md
/home/agent/.pi/agent/yolo-patched/pi-subagents/docs/extension-api.md
/home/agent/.pi/agent/yolo-patched/pi-subagents/docs/observability.md
/home/agent/.pi/agent/yolo-patched/pi-background-tasks/README.md
```

## Claude and dotfiles

Earlier local Claude research verified turn, spawn and classic subagent hooks,
but ordinary agent lists omitted workflow agents. Historical print-mode probes
are not proof of every current interactive/approval path. Implementation must
inspect current declarations and validate supported adapters offline.

The personal work pack currently supplies incoming harness handoff; its proposed
lane files and checkpoints are readable work context, not a complete structured
worker registry. Those skills remain optional. Existing independently packaged
cloud-usage recording observes inference metadata; it must not be mistaken for
activity coverage or silently duplicated by this pack.

```text
/ctx/dotfiles/yolo-packs/matt-agentwork/README.md
/ctx/dotfiles/docs/agent-work-control/design.md
/ctx/dotfiles/docs/tok-stats/research/claude-platform.md
/ctx/dotfiles/yolo-packs/matt-mods/mods/cloud-usage/
/home/agent/.claude/mods/tok-stats/.claude-plugin/types/claude-code/index.d.ts
```

## YOLO

Inspected JSON discovery reports runtime, enumeration success and known
jail/workspace/problem fields. Failure can still exit zero. Container listing
also prunes stale tracking files, so it is not a strict zero-mutation interface.
Enumeration selects a runtime; coexisting backends require aggregation.

Workspace mounts can carry explicit activity snapshots to the host. They do not
make jail-private temporary artifacts visible. A shipped optional recording pack
should have an environment/source-location contract, private permissions and
safe host-readable discovery, not a dependency on a personal dotfiles checkout.

```text
/ctx/code/yolo-jail/internal/cli/ps.go
/ctx/code/yolo-jail/internal/cli/describe.go
/ctx/dotfiles/yolo-packs/matt-mods/pack.json
```

## Publication and adoption boundary

The first deliverable is an extraction-ready private project and an independent
optional activity pack. It is not an already published project or a natively
shipped YOLO pack. Native adoption requires upstream packaging, source visibility,
compatible runtime testing and a deliberate ownership decision.

A general recording pack can later compose activity and inference-accounting
modules. They should publish separate versioned interfaces: execution state is
not billable usage, and usage observations are not another activity heartbeat.
The existing accounting improvement effort must retain all safely observable
request/response evidence and duplicate-safe correlation rather than being
reduced to this activity schema. No cloud-usage journal rewrite or personal mod
removal is part of this build.
