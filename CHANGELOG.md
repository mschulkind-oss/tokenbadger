# Changelog

What changed in each release of TokenBadger, newest first.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-17

TokenBadger's first release unifies offline agent usage collection, a persistent SQLite usage ledger, native subscription quota tracking, local eBPF wire-usage capture, pricing analytics, and a read-only web dashboard into one binary.

### Added

**Collect offline usage and performance data without reading prompt bodies.** `tokenbadger collect`, `report`, `compare`, `requests`, and `sources` scan local agent transcript stores and emit content-free schema 3 reports. `tokenbadger performance` tracks speed, context size, and time-to-first-token across timing grains without pooling incompatible boundaries.

**Persist request accounting in a SQLite usage ledger and reconcile across streams.** `tokenbadger spend`, `spend today`, and `ledger sync` store normalized per-request facts, costs, and coordinator spans in `ledger.sqlite` with named multi-profile isolation. `ledger export` and `ledger merge` share portable JSONL bundles across machines, and `ledger reconcile --matrix` compares local transcripts, statuslines, wire capture, and upstream billing across clean periods.

**Track live subscription quotas and attribute jail usage.** `tokenbadger quota watch`, `status`, `waybar`, `export --json`, `correlate`, and `usage --by workspace` monitor Anthropic, Antigravity, Codex, OpenRouter, DeepSeek, and Metamuse quota windows natively and feed Waybar and Sidescope. `tokenbadger agy` and statusline tailers attribute Antigravity and jailed session burn back to each quota window.

**Capture live LLM wire usage locally with eBPF.** `pack/yeet-tap/` attaches read-only OpenSSL, `rustls`, and Go `crypto/tls` uprobes to parse HTTP/1.1, HTTP/2 with HPACK, and Bedrock EventStream responses without proxies or TLS termination. `tokenbadger ledger wire ingest` and `status` record wire events and deduplicate them against local transcripts.

**Price and benchmark models on one scale.** `tokenbadger pricing`, `verdict`, and the embedded Bedrock spend engine combine rate cards, schedule-aware subscription economics, and the Personal Pricing Index (MPI) to compare metered APIs and flat-rate subscriptions. `ledger efficiency` and `ledger cold-cache` break down session wall-clock time and prompt-cache misses.

**Browse activity, quotas, and coordination in a read-only web dashboard.** `tokenbadger web` serves an embedded React and TypeScript interface over `/api/v1/*` JSON endpoints and live Server-Sent Events covering Today, Activity, Quota, Projects, Models, Cache, Coordination, and Session detail views.

**Install via Homebrew, GitHub Releases, or Go.** Releases ship prebuilt Linux and macOS archives via GoReleaser, a Homebrew formula (`brew install mschulkind-oss/tap/tokenbadger`), and `go install github.com/mschulkind-oss/tokenbadger/cmd/tokenbadger@latest`.
