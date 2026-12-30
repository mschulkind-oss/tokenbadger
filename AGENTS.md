# TokenBadger Agent Guide

## Architecture & Charter

See [docs/charter.md](docs/charter.md) for the four-pillar scope and non-goals.
- `cmd/tokenbadger/` — Go CLI (`collect`, `compare`, `report`, `spend`, `ledger`, `activity`, `sources`, `requests`, `performance`, `quota`, `web`, `doctor`, `agy`).
- `internal/local/` — offline, content-free agent transcript/store readers.
- `internal/ledger/` — persistent SQLite usage ledger (`modernc.org/sqlite`), incremental per-file sync, repricing, coordinators, series, and billing channels (Bedrock metered, Copilot, Claude plan).
- `internal/activity/`, `internal/collector/`, `internal/discovery/`, `internal/activityquota/`, `internal/server/`, `internal/activitycli/` — live read-only activity observation, bounded workspace discovery, and `spend`/`ledger`/`activity` CLI handlers.
- `internal/quota/` — quota daemon, edge/gap tracking, plan correlation.
- `internal/aggregate/`, `internal/derive/`, `internal/pricing/` — speed/context/TTFT analytics, dashboard derivations, rate cards & Personal Pricing Index (MPI).
- `engines/bedrock-spend/` — Bedrock pricing catalog, spend engine, and offline CUR2 billing backtest.
- `cmd/tokenbadger/web/static/` — embedded web dashboard assets (`//go:embed` in `cmd/tokenbadger/web/embed.go`).
- `frontend/` + `web/` — React/Vite/TypeScript activity, usage, quota, and coordinators dashboard (built via `just build` / `npm --prefix frontend run build`).
- `pack/` — optional metadata-only Pi and Claude Code observer extensions.
- `tools/` + `tests/` — Bedrock catalog, pricing index (`pricing_index.py`), ledger recount, and Python verification suite (`just test-python`).

## Reading usage and performance data

- Use `tokenbadger collect` (schema 3) for comprehensive offline evidence across supported agent stores, or `tokenbadger performance` for speed/context/TTFT/provider analytics.
- Timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) measure different client/server boundaries and must never be pooled.
- `report` / `collect` never read authentication files or emit prompt/response bodies.
- See [docs/reference/request-evidence.md](docs/reference/request-evidence.md) and [docs/reference/personal-pricing-index.md](docs/reference/personal-pricing-index.md).

## Quality Gate

- Run `just check` locally (formats, vets, staticcheck, tests) or `just check-ci` (read-only).

## Flapboard

- Project: `tokenbadger` — run the `flapboard` skill to check in and absorb accepted tickets into `roadmap.md`.
