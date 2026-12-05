# TokenBadger Agent Guide

## Architecture & Charter

See [docs/charter.md](docs/charter.md) for the four-pillar scope and non-goals.
- `cmd/tokenbadger/` — Go CLI (`collect`, `compare`, `report`, `sources`, `requests`, `performance`, `quota`, `web`, `doctor`, `agy`).
- `internal/local/` — offline, content-free agent transcript/store readers.
- `internal/quota/` — quota daemon, edge/gap tracking, plan correlation.
- `internal/aggregate/`, `internal/derive/`, `internal/pricing/` — speed/context/TTFT analytics, dashboard derivations, rate cards & Personal Pricing Index (MPI).
- `cmd/tokenbadger/web/static/` — embedded web dashboard assets (`//go:embed` in `cmd/tokenbadger/web/embed.go`).

## Reading usage and performance data

- Use `tokenbadger collect` (schema 3) for comprehensive offline evidence across supported agent stores, or `tokenbadger performance` for speed/context/TTFT/provider analytics.
- Timing grains (`sdk`, `tokstats`, `legacy_tokrate`, `core`, `or-upstream`) measure different client/server boundaries and must never be pooled.
- `report` / `collect` never read authentication files or emit prompt/response bodies.
- See [docs/reference/request-evidence.md](docs/reference/request-evidence.md) and [docs/reference/personal-pricing-index.md](docs/reference/personal-pricing-index.md).

## Quality Gate

- Run `just check` locally (formats, vets, staticcheck, tests) or `just check-ci` (read-only).
