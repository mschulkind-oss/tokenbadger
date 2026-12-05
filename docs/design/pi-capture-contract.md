---
title: "What the ledger needs from pi — and the three fields pi can't get from anywhere else"
status: in-review
tags: [design, capture, pi, contract, requirements]
summary: "A capture contract between the usage ledger and pi: what pi already records well enough, the four additions that would close the remaining gaps, the config-only items that need no code, and the acceptance test that proves each one."
vantage:
  status-chip: true
---

# What the ledger needs from pi — and the three fields pi can't get from anywhere else

**Status:** DESIGN hand-off, partially implemented in the sampled OpenRouter pi sessions by 2026-09-23. The account-level [reconciliation](../research/effective-route-cost.md#what-pi-already-recorded-and-how-to-reconcile-it) verifies generation-ID join, provider-mirrored cached tokens and credential fingerprints; header objects exist but contain no allowlisted headers in the 680 matched records. Verify each client/jail independently rather than treating this historical design as current implementation status.

> **In short.** pi already records enough to price a request and to deduplicate it. What it cannot record is what the *provider* says about the same request, plus one thing only the client can see — the response headers. Four additive fields close that, and two of the four are already-configurable rather than code.

**Why it matters.** The ledger's whole value is that it can tell a measured number from an estimate from an unknown. On the current wire it cannot do that for the fields that decide the bill: input and cache tokens are written as literal zeros by the jail's protocol bridge, so a consumer cannot distinguish "this request had no cache reads" from "the bridge dropped that field". A zero that means *unknown* is the one error this project exists to prevent, and it is currently indistinguishable in the data.

**The shape.** pi stays the recorder; the ledger stays the interpreter. pi grows four additive fields on the existing per-request record (no new store, no new transport). Two more requirements are configuration that pi already supports and no code is needed.

**Cost.** Four fields on a record shape the ledger already parses, so the compatibility risk is additive-only. The expensive part is discipline: once `usage.cacheRead` has a stated provenance, any consumer that treated it as provider-reported must be corrected.

**Start at [§2](#2-what-pi-already-records-and-why-we-are-not-asking-again)** — the negative space is what keeps this small.

**Needs your ruling:** [OQ-PI1](#OQ-PI1), [OQ-PI2](#OQ-PI2), [OQ-PI3](#OQ-PI3).

**Reads with:** [usage-ledger](usage-ledger.md) (the field inventory and the fidelity vocabulary this extends), [price-model](price-model.md) (why time-dependent rates and route identity matter), [corpus-inventory](../reference/corpus-inventory.md) (how these records are found on disk).

---

## 1. The one-paragraph version for the implementer

pi writes JSONL message records with token mix, local estimated cost, provider/model, response ID when available, and UTC timestamp. In the sampled OpenRouter records, `usage.provider.source="mirror"`, `usage.provider.cachedTokens`, `providerResponse`, and `credential.fingerprint` now exist. Three management-key Analytics queries joined **680** pi `responseId` values to genuine OpenRouter generation IDs for one completed UTC day. Of these, 678 successful pi messages match the provider's native prompt/cache/output fields exactly; two billed aborted calls carry a response ID but zero local usage. The remaining asks concern error fidelity, useful response headers, and broader coverage, not adding fields already present in those sessions.

## 2. What pi already records, and why we are not asking again

Measured from a live session on 2026-09-21 — every assistant record carries:

```jsonc
{
  "message": {
    "role": "assistant",
    "provider": "kilo",
    "model": "deepseek/deepseek-v4.1-flash",
    "api": "openai-completions",
    "responseId": "gen_01M32Q1FWH86W71VR8YDEKDCRX",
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

## 3. The gaps

Each gap states what is missing, why no other source can supply it, and what would satisfy it.

### 3.1 Field provenance of `usage.cacheRead`

Tracked as [OQ-PI1](#OQ-PI1).

**Original gap; OpenRouter route partially resolved.** The sampled records now carry `usage.provider.source="mirror"` and a `cachedTokens` sibling. For the 680 ID-joined OpenRouter records, both that sibling and `usage.cacheRead` match Analytics native `cached_tokens` **680/680**. This validates the field's values for that route and sample, not an invariant for Kilo, a bridge route, or future clients. For a historical Kilo request `cacheRead` was 424,576 against `input` 144; that observation alone did not establish provenance.

**Why pi must answer it.** Only the client knows how it derived the number. A provider-side API cannot tell us what pi meant by a field pi wrote.

**Why it matters.** The ledger labels every field `observed` / `estimated` / `unavailable`. If `cacheRead` is provider-reported it is the authoritative billing quantity; if it is client-derived it is an estimate that must be reconciled against the provider's own count — and on the current bridge route the difference is the whole bill, because cache reads are ~93.6% of tokens.

**Satisfied by.** One of:
- a documented statement that `cacheRead` is taken verbatim from the provider response (with the provider field name it maps from), or
- a new sibling field carrying the provider's own number, leaving `usage.cacheRead` as pi's view.

Either is acceptable. Silence is not — an unlabelled number that looks authoritative is exactly the failure mode the ledger was built to prevent.

### 3.2 The provider's own cached split

Tracked as [OQ-PI1](#OQ-PI1).

**Original gap; present on the sampled OpenRouter route.** The pi `usage.provider.cachedTokens` sibling mirrors the provider's reported split on all 680 joined generations. Keep an absent key distinct from a provider-reported zero. Other routes still need independent provenance checks.

**Where else it can be read.** OpenRouter's management-key Analytics API reports `cached_tokens` grouped by generation ID; the regular-key `/generation` endpoint resolves a genuine ID and returns `native_tokens_cached`. DeepSeek direct has no comparable historical per-request API. Capturing the response in pi is still valuable for immediate observation, outages, and other providers.

**Why it matters.** This is the number that decides whether a route migration is profitable. Cache reads are billed at roughly 1/50th of uncached input, so a hit rate that is 97% on one route and 50% on another swings the input line by about 10×. Having the provider's own count is what makes that measurable rather than inferred.

**Satisfied by.** A nested object on the record, additive and namespaced so nothing existing breaks:

```jsonc
"usage": {
  "provider": {                       // NEW — provider-reported, verbatim
    "cachedTokens": 424576,           // the provider's cached/miss split, if it reports one
    "cacheWriteTokens": 0,
    "raw": { }                        // optional: untouched provider usage object
  }
}
```

Fidelity rules the addendum must respect: omit a key entirely when the provider did not report it. **Do not default to zero** — an absent field and a zero are different facts and the ledger treats them as different facts.

### 3.3 Response headers on the request record

Tracked as [OQ-PI2](#OQ-PI2).

**Missing.** No response header is captured, so several quantities that arrive only in headers are unrecoverable after the fact.

**Why pi must capture it.** Headers are consumed by the client and then dropped; the provider's API does not re-expose per-request headers later. Once the response is gone, so are they.

**Why it matters.** Two things live only there:
- **Window state.** Rate-limit and quota windows are reported in headers, not on disk. Without them the ledger cannot answer the "does a cache read consume quota" question, which flips the routing rule and is currently an open question in [price-model](price-model.md).
- **Retry and backoff signals.** A 429 with `retry-after` is a wall-hit observation, and wall-hits are the natural experiments that bound a subscription's capacity without any new instrumentation.

**Satisfied by.** pi's `after_provider_response` hook, which fires after the response arrives and before the body is consumed, and exposes `event.status` and `event.headers`. Capture an **allowlist** rather than everything — a header dump is a privacy and size problem, and this project's privacy posture is content-free by design:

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

Practical notes for the implementer, all measured:
- Header availability is provider-dependent; providers that abstract HTTP may expose none. Record an empty object rather than nothing, so "no headers" is distinguishable from "not captured".
- Redact anything matching an auth or cookie pattern, on the read side as well as the write.
- The hook does not expose the response **body**, so anything body-only must come from the existing normalized path ([§3.1](#31-field-provenance-of-usagecacheread), [§3.2](#32-the-providers-own-cached-split)).

### 3.4 A credential fingerprint

Tracked as [OQ-PI3](#OQ-PI3).

**Missing.** Records say which *provider* served a request but not which *account or key* paid for it.

**Why pi must capture it.** The client is the only place that knows which credential was presented for a given request.

**Why it matters.** Accounts pool and split: two keys may bill one balance, or one key may be swapped mid-window. Without a fingerprint, a per-credential cost model cannot attribute correctly, and this is an open question in [price-model](price-model.md) (per-credential versus per-account capacity).

**Satisfied by.** A **non-reversible fingerprint** — for example the first 8 hex characters of a SHA-256 of the key, or whatever opaque identifier the auth layer already holds. Never the key, never a prefix long enough to be useful to an attacker. If the auth layer exposes an id or label, prefer that.

## 4. Config-only requirements — no code

Both of these are already supported by pi and matter as much as the additions above.

1. **Choose routing per experiment; don't assume pinning saves money.** pi sends `openRouterRouting` verbatim as the request's `provider` field under a model override's `compat` block. OpenRouter's default balances healthy low-cost endpoints and [sticky routing](https://openrouter.ai/docs/guides/best-practices/prompt-caching) can preserve cache locality; it expires after ten idle minutes and permits fallback. An endpoint pin plus `allow_fallbacks: false` makes a fixed-price comparison easier but may reject requests when that endpoint is unavailable. Confirm serving endpoint, cache splits, and bill before treating any pin as a saving ([effective-route-cost](../research/effective-route-cost.md)).
2. **Send a session-affinity signal, but do not call it a hard pin.** `sendSessionAffinityHeaders` with `sessionAffinityFormat: "openrouter"` sends `x-session-id`. All 680 joined pi records' session headers match OpenRouter's `session_id`, yet 4 of the 7 locally covered sessions switched serving providers; stickiness permits fallback/expiry and is not a guarantee. A model with no `promptCache` lifetime configured is not warmed by pi, so a new route needs a verified lifetime if idle warming is desired.

## 5. Non-goals — please do not do these

- **No request or response bodies.** This ledger is content-free by design. Bodies are not wanted, and capturing them would break the privacy posture the whole design rests on.
- **No new store.** These are additive fields on the existing per-message record. A parallel sidecar re-creates the joining problem the record id already solves.
- **No proxy or interception layer.** The saving offered by a rehost is real, but it must not be made conditional on an in-path component: the ledger must be able to produce its numbers with no gateway running.
- **No instrumentation of the jail's protocol bridge.** It is yolo-owned, lives outside this repo, and its own contract forbids exactly this.
- **Do not change existing field meanings.** Additive only. A consumer that reads `usage.input` today must keep reading the same thing.

## 6. Acceptance test

The extension is done when a single live session produces a record in which all of the following hold. Run each check against the newest session file.

```bash
f=$(ls -t ~/.pi/agent/sessions/*/*.jsonl | head -1)

# 1. additive: the old shape is untouched
jq -r 'select(.message.usage) | .message.usage | keys_unsorted | join(",")' "$f" | tail -1

# 2. provenance: cacheRead now says where it came from (or a sibling carries the provider number)
jq -r 'select(.message.usage.provider) | .message.usage.provider' "$f" | tail -1

# 3. headers: allowlisted, redacted, and PRESENT as an object even when empty
jq -r 'select(.message.providerResponse) | .message.providerResponse' "$f" | tail -1

# 4. fingerprint: present, short, and not a key prefix
jq -r 'select(.message.credential) | .message.credential' "$f" | tail -1
```

Two properties must also hold, and both are cheap to test:

- **A provider that reports no cached split produces an absent key, not a `0`.** Verify by pointing at a provider known not to report one and confirming the key is missing rather than zero.
- **An interrupted or retried request still records a header object.** Verify by killing a request mid-turn and confirming `providerResponse` exists.

## 7. Can work start before these are answered?

**Yes — none of the three blocks the start.** Each is written with a leaning that happens to be the *safe superset* of its answers, so an implementer can build the additive version now and narrow or extend later. Two of the three are better answered by the implementer than by the operator, because the answer is a fact to look up rather than a preference to choose:

| Question | Blocking? | Why, and what to do while it is open |
| :--- | :--- | :--- |
| [OQ-PI1](#OQ-PI1) provenance of `cacheRead` | **No.** Investigate, then report | Capturing the provider's own split as a **new sibling field** is additive and safe under either answer, so build it. The provenance question itself is a fact about pi's implementation — the implementer should read the code path and report it, which converts a ruling into a finding. Do not change the meaning of the existing `cacheRead` in the meantime |
| [OQ-PI2](#OQ-PI2) header scope | **No.** The conservative default is already specified | [§3.3](#33-response-headers-on-the-request-record) names a narrow allowlist (rate-limit, `retry-after`, request-id). Build that; widening it later is additive. Widening first would be the irreversible direction |
| [OQ-PI3](#OQ-PI3) extension or fork | **No.** Extension first is the ordered path | An extension is also the cheapest way to *discover* whether a hook is sufficient. A fork should be justified by a specific hook gap that the extension attempt actually hit, not by anticipation |

What is genuinely blocked is narrower, and none of it is in the implementer's way:

- **Labeling the existing `cacheRead` as `observed` or `estimated`** in the ledger waits on [OQ-PI1](#OQ-PI1), because that label is a claim about pi's behaviour. Nothing needs to *stop* for it — the field simply stays unlabelled until it is known.
- **Widening the header allowlist** waits on [OQ-PI2](#OQ-PI2), and is a one-line change when it lands.

So hand it over as-is. If the implementer finds that a hook cannot supply something [§3](#3-the-gaps) requires, that discovery *is* the input to [OQ-PI3](#OQ-PI3) — report it rather than working around it.

## 8. Open questions

1. 💬 **OQ-PI1: Is `usage.cacheRead` provider-reported or client-derived — and if client-derived, do we add the provider's number beside it?**

   Everything downstream depends on the answer. If it is provider-reported, the ledger can label it `observed` and the cache analysis is a reading. If it is client-derived, it is an estimate on the highest-volume field in the bill, and the ledger must say so.

   <!-- vantage: oq id=OQ-PI1 leaning="Add the provider's own split as a sibling field regardless, and document the provenance of cacheRead explicitly — the sibling is cheap, and having both turns an ambiguity into a measurable agreement statistic." -->

   _Leaning:_ capture both, and state provenance.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-PI2: How much header surface is acceptable to keep?**

   More headers means better capacity and rate-limit reconstruction and a larger stored surface. The allowlist in [§3.3](#33-response-headers-on-the-request-record) is deliberately small.

   <!-- vantage: oq id=OQ-PI2 leaning="Keep the allowlist to rate-limit, retry-after and request-id headers; a full dump is a privacy and size problem for a marginal analytic gain." -->

   _Leaning:_ the narrow allowlist only.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-PI3: Extension, or fork?**

   An extension needs no fork maintenance and cannot drift from upstream. A fork is justified only if a hook proves insufficient — and the sharpest known limit is that `after_provider_response` does not expose the response body, so a body-only field would need the normalized path instead.

   <!-- vantage: oq id=OQ-PI3 leaning="Extension; fork only for a specific hook gap, and only after confirming the gap is real rather than assumed." -->

   _Leaning:_ extension first.

   **Answer:**
   > _(empty — fill in when decided)_
