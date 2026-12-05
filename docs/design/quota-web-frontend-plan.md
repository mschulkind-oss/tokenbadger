---
title: "The Quota and Usage Web Front-End in build order — an implementation sketch"
date: 2026-10-12
status: deprecated
stage: SUPERSEDED
tags: [design, sketch, quota, web, dashboard, observability]
summary: "Implementation sketch and parking lot for the Quota and Usage Web Front-End: Go HTTP routing, static embed layout, prober debouncing details, and UI asset structure."
depends-on: [quota-web-frontend.md#OQ-1, quota-web-frontend.md#OQ-2]
---

# The Quota and Usage Web Front-End in build order — an implementation sketch

**Status:** SKETCH, 2026-10-12; superseded — the build order it sketches landed as `cmd/tokenbadger/web.go` and was then replaced by the R0–R6 slice plans. Kept as history, not as a hand-off.

> [!WARNING]
> This is a parking lot, **not a hand-off artifact**. An agent must not build from it while it is stamped `SKETCH`. The design in [`quota-web-frontend.md`](quota-web-frontend.md) wins on behavior: if the two disagree, the design is right and this file is stale.

Everything below was measured in this jail on 2026-10-12. Nothing here chooses behavior — an entry that would need a ruling carries a `Blocked on` link to the design doc instead. The design's own build order is [§10](quota-web-frontend.md#10-sequencing-what-i-would-build-in-order); this file holds the layer underneath it.

---

## 1. Candidate Libraries and Go Packages

The design mandates zero runtime external dependencies and no `npm` build step ([§1](quota-web-frontend.md#1-principles-and-invariants), Principle P4).

### 1.1 Go Standard Library Assets

| Component | Standard Library Package | Notes |
| :--- | :--- | :--- |
| **HTTP Multiplexer** | `net/http` | Standard library `http.NewServeMux()` with Go 1.22+ method-matching (e.g. `GET /api/v1/...`). |
| **Asset Embedding** | `embed` | Native `//go:embed static/*` directive embedding CSS, JS, and HTML into the binary. |
| **JSON Serialization** | `encoding/json` | Streaming JSON encoder writing directly to `http.ResponseWriter`. |
| **Process Timeout** | `context` | `context.WithTimeout(ctx, 10*time.Second)` wrapping CLI sub-processes (`ai-usagebar`, `codex`). |

### 1.2 Frontend Asset Structure

Blocked on [OQ-2](quota-web-frontend.md#OQ-2) — charting approach remains under ruling.

Directory layout in Go binary:
```
cmd/usage/
└── web/
    └── static/
        ├── index.html     (Dashboard single-page shell)
        ├── style.css      (High-contrast responsive styles)
        └── app.js         (Vanilla JS controller, polling, and SVG charts)
```

---

## 2. File and Component Allocation Map

When implementation begins, changes will land across the following files:

1. `cmd/usage/web.go`: CLI subcommand definition for `usage web [--port 8080] [--host 127.0.0.1]`, HTTP router configuration, and graceful shutdown handling.
2. `cmd/usage/web/static/`: Static HTML5, CSS, and JS assets.
3. `internal/quota/correlate.go`: Regression solver porting empirical weights calculation from `.yolo/durable/correlate_quota.py`.
4. `internal/quota/server.go`: REST API handler implementations for `/api/v1/quota/current`, `/api/v1/quota/edges`, `/api/v1/quota/correlate`, and `/api/v1/sessions/summary`.

---

## 3. Local Invariants and Traps to Avoid

- **Trap 1: Long-lived child process locks.** `codex app-server --stdio` pipes must not be left unread; always consume stdio with timeouts or select loops to prevent process deadlocks.
- **Trap 2: Port forward host reachability.** When running inside the YOLO jail container, binding to `127.0.0.1` makes the server unreachable from the host machine even when port 8080 is forwarded. Blocked on [OQ-1](quota-web-frontend.md#OQ-1).
- **Trap 3: JSONL trailing line partials.** Live sessions actively append to `quota_edges.jsonl`. A partial trailing line must be discarded gracefully rather than failing the entire edge query.
