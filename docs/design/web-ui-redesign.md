---
title: "Web UI Redesign & Dashboard Convergence (Stub)"
date: 2026-12-07
status: draft
tags: [design, web-ui, frontend, deferred]
summary: "Deferred stub tracking the ground-up UX/visual redesign and convergence of TokenBadger's two web dashboards (cmd/tokenbadger/web/static and frontend/) into one coherent interface."
vantage:
  status-chip: true
---

# Web UI Redesign & Dashboard Convergence

> **Status:** Stub / Deferred (Roadmap P2 #6). Not scheduled for implementation right now; exists to capture current pain points and design constraints before any frontend work begins.

## Problem

`tokenbadger` currently ships two separate web dashboards served by two separate HTTP servers:

1. **Activity & Ledger UI** (`frontend/` → embedded in `web/dist/`, served by `tokenbadger activity serve` on `:8310`): covers live activity, coordinators, usage ledger, and Claude quota. Functionally wired to the live SQLite ledger, but the visual design, layout density, and information hierarchy are poor and need a ground-up redesign.
2. **Explore / Quota / Performance UI** (`cmd/tokenbadger/web/static/`, served by `tokenbadger web` on `:8080`): covers offline multi-store exploration, quota edges/regressions, and speed/TTFT performance analytics.

Running two separate servers and UIs splits the mental model, duplicates HTTP plumbing, and forces the user to rely on CLI (`tokenbadger spend today --watch`) and Sidescope cards for readable at-a-glance spend and quota views.

## Goals (when picked up)

- **One server, one UI:** Converge `:8080` and `:8310` into a single `tokenbadger` web surface with unified navigation across Today/Spend, Quota, Activity/Coordinators, Performance, and Explore.
- **Scannable hierarchy first:** Match the clarity and signal-to-noise ratio of `tokenbadger spend today` and Sidescope cards before adding secondary tables or chrome.
- **Profile-aware:** Reflect the P0 multi-profile model (switching or comparing personal vs. work profiles cleanly).
- **Content-free invariant preserved:** Continue displaying metadata, counts, costs, timing, and quota bars only — never prompt/response bodies.

## Non-goals (for now)

- Do not invest in incremental visual polish on the current `frontend/` layout before P0 (multi-profile + pricing alignment) and P1 (multi-machine history) settle the underlying data shapes.

## Open questions to settle before design

1. **Primary home view:** Should the landing screen be a unified "Today" overview (spend + quota bars + active coordinators + hourly sparklines) or a configurable workspace dashboard?
2. **Stack choice:** Keep React/Vite/TypeScript (`frontend/`) as the single shell and port the `cmd/tokenbadger/web/static/` views into it, or start fresh with a minimal component system?
3. **Live vs. offline modes:** How should the unified UI degrade cleanly when opened against an offline snapshot (`collect` / exported ledger) vs. the live systemd service?

## Related

- [`roadmap.md`](../../roadmap.md) (P2 #6)
- [`docs/design/web-experienced-user.md`](web-experienced-user.md)
- [`docs/design/activity-architecture.md`](activity-architecture.md)
