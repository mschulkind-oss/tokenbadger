---
title: "What the ledger needs from pi — and the three fields pi can't get from anywhere else"
date: 2026-12-07
status: accepted
stage: DECIDED
next: "Populate allowlisted headers and abort-path fidelity in the pi capture extension, verify route provenance beyond OpenRouter, and ingest usage.provider and credential.fingerprint"
tags: [design, capture, pi, contract, requirements]
summary: "A capture contract between the usage ledger and pi: what pi already records well enough, the four additive fields that close the remaining gaps, the config-only items that need no code, the extension-first delivery path, and the acceptance test that proves each one."
vantage:
  status-chip: true
---

# What the ledger needs from pi — and the three fields pi can't get from anywhere else

**Status:** 2026-12-07 (verified against `8d076ef`; capture status refreshed 2026-12-15 against `135d892`). Partially built on both sides: sampled OpenRouter pi sessions (verified 2026-09-23 in [effective-route-cost](../research/effective-route-cost.md#what-pi-already-recorded-and-how-to-reconcile-it)) already emit `usage.provider.source="mirror"`, `usage.provider.cachedTokens`, `providerResponse` (with empty `headers: {}`), and `credential.fingerprint` across 680 generation-ID-joined records. On the tokenbadger read side, `internal/ledger/extract/pi.go` now extracts the request-id header subset of `providerResponse` (`request-id`, `x-request-id`, `x-amzn-requestid`, `x-goog-request-id`, `x-openrouter-request-id`) into `RequestID`, and for OpenRouter (`case-insensitive provider`) prefers a validated top-level `message.responseId` generation ID (`gen-` or documented historical `gen_<ULID>`, bounded to 128 chars) with header fallback, matching the wire tap's body-first precedence; `internal/local/pool.go` reads `message.responseId` for observation identity, and `internal/local/local.go` (`extractActualUSD`) already reads `usage.provider.raw.cost`, while `internal/local/cache.go` preserves `usage.provider`. Neither path extracts `usage.provider` (beyond `raw.cost`), `credential.fingerprint`, or the full `providerResponse` payload/status. Live OpenRouter records still have `providerResponse.headers == {}`. Current `extract/pi.go` and the wire parser accept five request-id header names while this contract names only `x-request-id`; reconciling that allowlist is an open design/owner decision. Remaining unbuilt work: populating non-empty allowlisted headers in `providerResponse.headers`, preserving error/abort fidelity without coercing unknown counts to zero, verifying provenance on non-OpenRouter routes, and ingesting `usage.provider`/`credential.fingerprint` in the ledger. The validated OpenRouter `responseId` fallback is implemented in `extract/pi.go` with the wire tap's body-first/header-fallback precedence. All three open questions ([OQ-PI1](#9-decision-ledger)–[OQ-PI3](#9-decision-ledger)) are settled as designer decisions (overturnable by the owner) in the [Decision Ledger](#9-decision-ledger).

> **In short.** pi already records enough to price a request and to deduplicate it. What it cannot record without this contract is what the *provider* says about the same request, plus one thing only the client can see — the response headers. Four additive fields close that, delivered extension-first, and two more requirements are configuration that needs no code.

**Why it matters.** The ledger's whole value is that it can tell a measured number from an estimate from an unknown. On the current wire it cannot do that for the fields that decide the bill: input and cache tokens are written as literal zeros by the jail's protocol bridge, so a consumer cannot distinguish "this request had no cache reads" from "the bridge dropped that field". A zero that means *unknown* is the one error this project exists to prevent, and it is currently indistinguishable in the data.

**The shape.** pi stays the recorder; the ledger stays the interpreter. pi grows four additive fields on the existing per-request record (`usage.provider`, `providerResponse`, `credential.fingerprint`, plus explicit provenance for `usage.cacheRead`) with no new store and no new transport; two more requirements are configuration that pi already supports.

**Cost.** Four additive fields on a record shape the ledger already parses, so compatibility risk is additive-only. The expensive part is discipline: once `usage.cacheRead` carries stated provenance, any consumer that treated unverified routes as provider-reported must be corrected.

**Start at [§2](#2-what-pi-already-records-and-why-we-are-not-asking-again)** — the negative space is what keeps this small.

**Needs your ruling:** None.

**Reads with:** [usage-ledger](../reference/usage-ledger.md) (the field inventory and the fidelity vocabulary this extends), [sqlite-usage-ledger](../reference/sqlite-usage-ledger.md) (the persistent SQLite ledger that consumes pi JSONL), [price-model](../reference/price-model.md) (why time-dependent rates and route identity matter), [request-evidence](../reference/request-evidence.md) (how local session and request records are found and validated on disk).

---

## 1. The one-paragraph version for the implementer

pi writes JSONL message records with token mix, local estimated cost, provider/model, response ID when available, and UTC timestamp. In the sampled OpenRouter records, `usage.provider.source="mirror"`, `usage.provider.cachedTokens`, `providerResponse`, and `credential.fingerprint` already exist, and three management-key Analytics queries joined **680** pi `responseId` values to genuine OpenRouter generation IDs for one completed UTC day (678 successful messages match the provider's native prompt/cache/output fields exactly; two billed aborted calls carry a response ID but zero local usage). The settled contract keeps `usage.cacheRead` intact while requiring the additive `usage.provider` sibling with strict omit-not-zero semantics ([OQ-PI1](#9-decision-ledger)), populates `providerResponse.headers` with a narrow allowlist ([OQ-PI2](#9-decision-ledger)), and ships extension-first with a fork or upstream PR justified only by a confirmed hook gap ([OQ-PI3](#9-decision-ledger)). `providerResponse` request-id header extraction already exists in `internal/ledger/extract/pi.go`; remaining implementation work focuses on non-empty allowlisted headers, error/abort fidelity, broader route coverage, and tokenbadger ledger ingestion; the OpenRouter `responseId` ledger-extractor fallback is implemented.

## 2. What pi already records, and why we are not asking again

Measured from a live session on 2026-09-21 — every assistant record carries:

```jsonc
{
  "message": {
    "role": "assistant",
    "provider": "kilo",
    "model": "deepseek/deepseek-v4.1-flash",
    "api": "openai-completions",
    "responseId": "gen_01M32Q1FWH86W71VR8YDEKDCRX", // historical documented gen_<ULID> form; live OpenRouter records observed 2026-12-15 use gen- plus a 35-character suffix
    "timestamp": 1790018894115,
    "stopReason": "toolUse",
    "usage": {
      "input": 144, "output": 1870,
      "cacheRead": 424576, "cacheWrite": 0,
      "reasoning": 1043, "totalTokens": 426590,
      "cost": { "input": 4.32e-05, "output": 0.002244,
                "cacheRead": 0.002547456, "cacheWrite": 0, "total": 0.004834656 }
    }
  }
}
```

That is a good record. Specifically, we already have and do **not** need:

| Already present | Why it is enough |
| :--- | :--- |
| Full token mix per request | input, output, cacheRead, cacheWrite, reasoning, totalTokens — the repricer's entire input |
| `provider` + `model` | attributes the request to a route and a rate card |
| `responseId` | **Verified join on 680 September 22 OpenRouter pi messages**: exact match to management-key Analytics `generation_id`; 25 local errors/aborts lacked an ID and two ID-bearing aborts had zero local usage despite provider charges. A previous 404 on an unverified pi ID was not a general limitation ([reconciliation](../research/effective-route-cost.md#what-pi-already-recorded-and-how-to-reconcile-it)) |
| UTC timestamp, epoch ms | sufficient to derive the peak/off-peak window for a time-dependent rate card |
| `cost` breakdown by field | a usable in-session estimate, and the field that most needs a provenance label ([§3.1](#31-field-provenance-of-usagecacheread)) |
| `stopReason`, `rawStopReason` | distinguishes a completed turn from a truncation, which matters when an interrupted turn's tokens look like a cheap turn |

## 3. The additive contract

Each requirement states what is needed, why no other source can supply it, and the normative record shape.

### 3.1 Field provenance of `usage.cacheRead`

Settled in [OQ-PI1](#9-decision-ledger) (designer decision; owner may overturn).

**Current evidence.** The sampled OpenRouter records carry `usage.provider.source="mirror"` and a `cachedTokens` sibling. For the 680 ID-joined OpenRouter records, both that sibling and `usage.cacheRead` match Analytics native `cached_tokens` **680/680** (678 completed calls plus two aborted zero/zero matches). That validates the values for that route and sample, not as an invariant for Kilo, a bridge route, or future clients. For a historical Kilo request `cacheRead` was 424,576 against `input` 144; that observation alone did not establish provenance.

**Why pi must answer it.** Only the client knows how it derived the number. A provider-side API cannot tell us what pi meant by a field pi wrote.

**Why it matters.** The ledger labels every field `observed` / `estimated` / `unavailable`. If `cacheRead` is provider-reported it is the authoritative billing quantity; if it is client-derived it is an estimate that must be reconciled against the provider's own count — and on the current bridge route the difference is the whole bill, because cache reads are ~93.6% of tokens.

**Normative rule ([OQ-PI1](#9-decision-ledger)).**
- Keep `usage.cacheRead` unchanged for backward compatibility.
- Always record the provider's own split in the additive `usage.provider` sibling ([§3.2](#32-the-providers-own-cached-split)) with an explicit `source` provenance marker (e.g. `"mirror"` when copied verbatim from the provider response, or the provider field mapping).
- On the ledger read side, label `usage.cacheRead` as `observed` **only** when a verified provenance marker (`usage.provider.source` or a per-route verified mapping) confirms it; otherwise treat it as `estimated` / unverified until the route is verified. Do not conflate aborted calls that wrote zero local usage despite a valid `responseId` with zero-cost calls.

### 3.2 The provider's own cached split

Settled in [OQ-PI1](#9-decision-ledger) (designer decision; owner may overturn).

**Current evidence.** On the sampled OpenRouter route, the `usage.provider.cachedTokens` sibling mirrors the provider's reported split on all 680 joined generations. Other routes (Kilo, direct DeepSeek, bridged providers) still need independent provenance checks.

**Where else it can be read.** OpenRouter's management-key Analytics API reports `cached_tokens` grouped by generation ID; the regular-key `/generation` endpoint resolves a genuine ID and returns `native_tokens_cached`. DeepSeek direct has no comparable historical per-request API. Capturing the response in pi is still valuable for immediate observation, outages, and other providers.

**Why it matters.** This is the number that decides whether a route migration is profitable. Cache reads are billed at roughly 1/50th of uncached input, so a hit rate that is 97% on one route and 50% on another swings the input line by about 10×. Having the provider's own count is what makes that measurable rather than inferred.

**Normative shape.** A nested object on the record, additive and namespaced so nothing existing breaks:

```jsonc
"usage": {
  "provider": {                       // NEW — provider-reported, verbatim
    "source": "mirror",               // provenance of the provider split (e.g. "mirror")
    "cachedTokens": 424576,           // the provider's cached/miss split, if it reports one
    "cacheWriteTokens": 0,            // omit if the provider does not report cache writes
    "raw": { }                        // optional: untouched provider usage object (metadata only)
  }
}
```

**Fidelity rule.** Omit a key entirely when the provider did not report it. **Never default an absent key to `0`** — an absent field and a reported zero are different facts, and the ledger treats them as different facts.

### 3.3 Response headers on the request record

Settled in [OQ-PI2](#9-decision-ledger) (designer decision; owner may overturn).

**Current evidence.** Sampled OpenRouter records include a `providerResponse` object, but its `headers` map is empty in all 680 matched records, and remained empty across 5,162 sampled live OpenRouter assistant rows on 2026-12-15; `extract/pi.go` now reads headers when present, but live OpenRouter headers are not populated. Until allowlisted headers are populated, header-only quantities remain unrecoverable after the fact.

**Why pi must capture it.** Headers are consumed by the client and then dropped; the provider's API does not re-expose per-request headers later. Once the response is gone, so are they.

**Why it matters.** Two things live only there:
- **Window state.** Rate-limit and quota windows are reported in headers, not on disk. Without them the ledger cannot correlate per-request quota consumption against window state ([price-model](../reference/price-model.md)).
- **Retry and backoff signals.** A 429 with `retry-after` is a wall-hit observation, and wall-hits are the natural experiments that bound a subscription's capacity without any new instrumentation.

**Normative shape ([OQ-PI2](#9-decision-ledger)).** Capture via pi's `after_provider_response` hook (which fires after the response arrives and before the body is consumed, exposing `event.status` and `event.headers`) using a **narrow, explicit allowlist** — never a full header dump:

```jsonc
"providerResponse": {                 // NEW — allowlisted headers only
  "status": 200,
  "headers": {
    "retry-after": "…",
    "x-ratelimit-remaining-requests": "…",
    "x-ratelimit-remaining-tokens": "…",
    "x-request-id": "…"
  }
}
```

Normative header rules:
- **Allowlist:** `retry-after`, `x-ratelimit-*` (remaining, limit, reset), and `x-request-id`. Widening the allowlist later is strictly additive; full header dumps are forbidden.
- **Presence distinguishes empty from uncaptured:** Header availability is provider-dependent; providers that abstract HTTP may expose none. Always emit `headers: {}` as an empty object when the hook ran and saw no allowlisted headers, so "no allowlisted headers" is distinguishable from "hook did not run / not captured".
- **Defense-in-depth redaction:** Strip or reject any header name matching auth, authorization, cookie, set-cookie, api-key, or token patterns on both the write side and the ledger read side.
- **Body boundary:** `after_provider_response` does not expose the response **body**, so body-only usage fields come from the normalized usage path ([§3.1](#31-field-provenance-of-usagecacheread), [§3.2](#32-the-providers-own-cached-split)).
- **Allowlist mismatch (open design question):** current `extract/pi.go` and the wire parser accept five request-id header names (`request-id`, `x-request-id`, `x-amzn-requestid`, `x-goog-request-id`, `x-openrouter-request-id`), while this contract text names only `x-request-id`. Reconcile the contract allowlist with the implementation as a design/owner decision before expanding capture; live OpenRouter `providerResponse.headers` remain empty. Separately, `extract/pi.go` validates and prefers the top-level OpenRouter `message.responseId` (current `gen-` and historical `gen_<ULID>` forms) as `RequestID`, falling back to headers; the wire tap applies the same body-first precedence.

### 3.4 A credential fingerprint

**Current evidence.** Sampled OpenRouter records now emit `credential.fingerprint`; non-OpenRouter routes and tokenbadger's own extractors (`internal/ledger/extract/pi.go`, `internal/local/pool.go`) still need full coverage and ingestion. `providerResponse` request-id headers are partially extracted in `pi.go`, but `credential.fingerprint` is still not ingested by either extractor.

**Why pi must capture it.** The client is the only place that knows which credential was presented for a given request.

**Why it matters.** Accounts pool and split: two keys may bill one balance, or one key may be swapped mid-window. Without a fingerprint, a per-credential cost and capacity model cannot attribute correctly ([price-model](../reference/price-model.md#subscription-capacity-account-pools-and-project-amortization)).

**Normative shape.** A **non-reversible fingerprint** under `message.credential`:

```jsonc
"credential": {
  "fingerprint": "a1b2c3d4"           // first 8 hex chars of SHA-256 of the key, or opaque auth-layer ID/label
}
```

Never record the raw key, a key prefix long enough to identify the secret, or any auth header value. If the auth layer already exposes a stable opaque ID or label, prefer that over hashing the secret.

## 4. Config-only requirements — no code

Both of these are already supported by pi and matter as much as the additions above.

1. **Choose routing per experiment; don't assume pinning saves money.** pi sends `openRouterRouting` verbatim as the request's `provider` field under a model override's `compat` block. OpenRouter's default balances healthy low-cost endpoints and [sticky routing](https://openrouter.ai/docs/guides/best-practices/prompt-caching) can preserve cache locality; it expires after ten idle minutes and permits fallback. An endpoint pin plus `allow_fallbacks: false` makes a fixed-price comparison easier but may reject requests when that endpoint is unavailable. Confirm serving endpoint, cache splits, and bill before treating any pin as a saving ([effective-route-cost](../research/effective-route-cost.md)).
2. **Send a session-affinity signal, but do not call it a hard pin.** `sendSessionAffinityHeaders` with `sessionAffinityFormat: "openrouter"` sends `x-session-id`. All 680 joined pi records' session headers match OpenRouter's `session_id`, yet 4 of the 7 locally covered sessions switched serving providers; stickiness permits fallback/expiry and is not a guarantee. A model with no `promptCache` lifetime configured is not warmed by pi, so a new route needs a verified lifetime if idle warming is desired.

## 5. Non-goals — please do not do these

- **No request or response bodies.** This ledger is content-free by design. Bodies are not wanted, and capturing them would break the privacy posture the whole design rests on.
- **No new store.** These are additive fields on the existing per-message record. A parallel sidecar re-creates the joining problem the record ID already solves.
- **No proxy or interception layer.** The saving offered by a rehost is real, but it must not be made conditional on an in-path component: the ledger must be able to produce its numbers with no gateway running.
- **No instrumentation of the jail's protocol bridge.** It is yolo-owned, lives outside this repo, and its own contract forbids exactly this.
- **No unsolicited pi fork.** Ship as an extension first; fork or patch pi core only for a specifically confirmed hook gap ([§7](#7-delivery-path-and-holes-closed-by-name), [OQ-PI3](#9-decision-ledger)).
- **Do not change existing field meanings.** Additive only. A consumer that reads `usage.input` or `usage.cacheRead` today must keep reading the same thing.

## 6. Acceptance test

The contract is satisfied when a live session produces a record in which all of the following hold. Run each check against the newest session file.

```bash
f=$(ls -t ~/.pi/agent/sessions/*/*.jsonl | head -1)

# 1. additive: the old shape is untouched
jq -r 'select(.message.usage) | .message.usage | keys_unsorted | join(",")' "$f" | tail -1

# 2. provenance: usage.provider carries source and the provider's split
jq -r 'select(.message.usage.provider) | .message.usage.provider' "$f" | tail -1

# 3. headers: allowlisted, redacted, and PRESENT as an object even when empty
jq -r 'select(.message.providerResponse) | .message.providerResponse' "$f" | tail -1

# 4. fingerprint: present, short (8 hex chars or opaque label), and not a key prefix
jq -r 'select(.message.credential) | .message.credential' "$f" | tail -1
```

Two properties must also hold, and both are cheap to test:

- **A provider that reports no cached split produces an absent key, not a `0`.** Verify by pointing at a provider known not to report one and confirming `usage.provider.cachedTokens` is missing rather than `0`.
- **An interrupted or retried request still records a header object and preserves error fidelity.** Verify by aborting a request mid-turn and confirming `providerResponse` exists and unreceived usage counters are omitted rather than written as `0`.

## 7. Delivery path and holes closed by name

**Delivery path ([OQ-PI3](#9-decision-ledger), designer decision; owner may overturn).** Build and ship as a **pi extension first**, using `after_provider_response` and session/message lifecycle hooks. An extension requires no fork maintenance and cannot drift from upstream pi. Forking or patching pi core is justified **only** after confirming a concrete hook gap that an extension cannot bridge — specifically: (a) body-only provider usage fields inaccessible from `after_provider_response`, or (b) aborted-stream usage/header persistence before stream teardown.

Every boundary condition an implementer would otherwise have to guess is specified here:

| Boundary | Specification |
| :--- | :--- |
| **Degenerate inputs** | Provider reports no cached split ⇒ omit `cachedTokens` (never `0`). Provider exposes no HTTP headers ⇒ emit `providerResponse: { status, headers: {} }`. No credential available (e.g. local unauthenticated endpoint) ⇒ omit `credential` (never empty string `""`). |
| **Failure & abort paths** | On HTTP 4xx/5xx or stream abort, still emit `providerResponse` with `status` and allowlisted headers (especially `retry-after` on 429). Never coerce unreceived token counts to `0`; omit unknown usage keys so the ledger distinguishes an aborted zero-usage record from a billed zero-token call. |
| **Concurrency & ordering** | One assistant message record corresponds to one provider HTTP response; attach `providerResponse` to the exact request/response lifecycle that produced it. If a request is retried before producing an assistant message, attach the final response's headers (or emit each attempt if pi records separate attempt entries); never bleed headers from an earlier concurrent request into another message. |
| **Defaults, with units** | Fingerprint length: 8 lowercase hex characters (32 bits of SHA-256) when hashing a key. Header allowlist: `retry-after`, `x-ratelimit-*`, `x-request-id` (case-insensitive match, stored lowercase). |
| **Trigger** | Synchronous on each provider response (`after_provider_response`) and assistant message persistence; no background polling, no timers. |
| **Existing state** | Historical session JSONL files without `usage.provider`, `providerResponse`, or `credential` remain valid; tokenbadger readers treat absent fields as `unavailable` / unverified rather than failing or backfilling zeros. |
| **One writer** | pi (and its capture extension) is the sole writer of session JSONL files; tokenbadger (`internal/local/`, `internal/ledger/`) is strictly read-only. |
| **Forbidden behavior** | Never record request/response bodies; never record raw keys or auth/cookie/token headers; never default an absent provider metric to `0`; never mutate existing `usage.*` field semantics; never block or fail a model call if header/fingerprint capture throws (degrade by omitting the optional field). |

## 8. Open questions

None — all three questions ([OQ-PI1](#9-decision-ledger)–[OQ-PI3](#9-decision-ledger)) are settled as designer decisions (overturnable by the owner) and compacted into the [Decision Ledger](#9-decision-ledger).

## 9. Decision Ledger

The ledger is append-only and is the compaction target for the questions above. Every settled row below is a designer decision (not an owner ruling) that the owner may overturn.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| OQ-PI1 | **Keep `usage.cacheRead` unchanged and always record the provider's own split in the additive `usage.provider` sibling** (`source`, `cachedTokens`, `cacheWriteTokens`, optional `raw`) with strict **omit-not-zero** semantics; label `usage.cacheRead` as `observed` in the ledger only when a verified provenance marker or route check confirms it (designer decision; owner may overturn). | 2026-12-07 | [§3.1](#31-field-provenance-of-usagecacheread), [§3.2](#32-the-providers-own-cached-split) | Partial (`extractActualUSD` reads `usage.provider.raw.cost`; full `usage.provider`/credential ingestion unbuilt) |
| OQ-PI2 | **Capture only a narrow, explicit header allowlist** (`retry-after`, `x-ratelimit-*`, `x-request-id`) in `providerResponse.headers`, always emitting `headers: {}` when empty so uncaptured is distinguishable from empty, with auth/cookie/token redaction on both write and read; full header dumps are forbidden (designer decision; owner may overturn). | 2026-12-07 | [§3.3](#33-response-headers-on-the-request-record) | Partial — request-id header extraction landed in `internal/ledger/extract/pi.go` (`2111d89`), accepting five request-id header names, and the validated OpenRouter `responseId` body-first fallback is implemented; live OpenRouter headers empty; full providerResponse/allowlist population and ledger ingestion unbuilt |
| OQ-PI3 | **Deliver extension-first** via pi hooks (`after_provider_response` and session/message hooks); fork or patch pi core only for a specifically confirmed hook gap such as body-only usage fields or pre-teardown abort capture (designer decision; owner may overturn). | 2026-12-07 | [§5](#5-non-goals--please-do-not-do-these), [§7](#7-delivery-path-and-holes-closed-by-name) | Partial (extension hooks in use on sampled sessions; abort-path & header gaps remain) |
