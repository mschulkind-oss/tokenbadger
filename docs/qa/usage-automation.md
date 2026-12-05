---
title: "Read-only usage report QA"
date: 2026-09-25
status: accepted
tags: [qa, usage]
summary: "Fixture-based verification and known boundaries of the Go usage report."
---

# Read-only usage report QA

## Verification

The Go fixture suite exercises Claude repeated blocks and unavailable bridged counters, pi workflow duplication, Codex contained cache and ignored cumulative counts, Copilot overlapping session stores, Antigravity session-only coverage, identity conflicts, missing and partial files, oversized lines, fixed-clock repeatability, provider HTTP failures, missing keys, Analytics ID-set mismatch, and a partial UTC day. The CLI fixture verifies a private, deterministic JSON result, explicit empty scope, missing-key exit status and a mode-0600 output file. HTTP provider tests use local servers; no external write API was called.

Run `gofmt -w cmd internal`, `go test ./...`, `go vet ./...`, and `uvx vantage-check README.md docs/qa/usage-automation.md` to recheck. The tests use synthetic identities, keys and usage, not private transcripts. A fixed clock and unchanged fixture yield byte-identical JSON.

## Live corpus check

A full read-only run with `--providers` on 2026-09-26 at 18:15 UTC read 91 Copilot model segments (zero rejected; 21 empty shutdowns were correctly skipped) and 150 Antigravity sessions. OpenRouter's four completed account days passed Analytics-to-activity validation: September 22 joined 965 pi generations to 3,351 billed generations, and September 23 joined 274 to 369. These are partial local-traffic matches, not attribution of the unjoined account remainder. Kilo day history and its negative balance were read successfully on this run.

The run still exited with partial status: two host Claude paths were unreadable under the read-only mount, seven Codex lines exceeded the 8 MiB bound, six Claude identity conflicts remain, and five Copilot shutdowns contain fractional premium-request units that the integer field cannot represent. They are explicitly warned and left unavailable rather than rounded. An exit `2` from the built binary is surfaced as `1` by `go run` (`exit status 2` on stderr). Unreadable mount permissions cannot be repaired from this jail; no source was modified.

## Limits

Coverage counts only discovered readable stores and response units; it is not a completeness percentage. Default mounts may be absent and produce warnings. An unavailable provider, failed endpoint or missing key does not mean zero spend. The current UTC day is partial, and an Analytics day with incomplete grouping is not reconciled. Account balances and plain-key usage are not daily spend; local actual USD remains null. Antigravity tokens and other unsupported providers are unavailable. Provider matching requires a verified pi response ID, session ID and model; unmatched provider spend remains account-level. No ledger, pricing, cursor, daemon or historical provider snapshot is created. A report may include safe model names and user-supplied root labels, so select labels without sensitive data and store output privately.
