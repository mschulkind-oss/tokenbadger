---
title: "eBPF and yeet.cx as a Fallback Data Source for LLM Usage"
date: 2026-12-07
status: in-review
tags: [research, ebpf, yeet, observability, tls-uprobes, fallback-source]
summary: "Evaluates eBPF TLS uprobes and yeet.cx (yeetd, httpscope, agentcap) as a fallback/alternate LLM usage data source for TokenBadger: charter fit, TLS-stack and container coverage gaps, privacy guardrails, deduplication against local stores, and build-vs-adopt verdicts."
---

# eBPF and yeet.cx as a Fallback Data Source for LLM Usage

**Survey date:** 2026-12-07. **Method:** primary sources — `yeet.cx` raw documentation (`llms-full.txt`), `yeet-src/httpscope`, `yeet-src/agentcap`, `honeybee-studio/honeybeepf-llm`, and `open-telemetry/opentelemetry-ebpf-instrumentation` (PR #2394) — read 2026-12-07.

## 1. Why investigate a wire-level fallback

TokenBadger's primary ingestion reads local agent transcripts (Claude Code, Codex, Gemini, OpenCode, Copilot, pi, Antigravity) into `ledger.sqlite`. That covers known coding agents cheaply and cross-platform, with rich session/repo/coordinator attribution — but leaves two structural blind spots:

1. **Uninstrumented callers:** ad-hoc scripts (`curl`, Python SDKs, Go binaries), new or closed-source coding agents, IDE extensions, and sub-agents that do not write a local usage log.
2. **Coverage verification:** local stores cannot prove that *no other process on the host* burned metered tokens or subscription quota.

[eBPF](https://ebpf.io/what-is-ebpf/) **TLS uprobes** (user-space probes attached to `SSL_write` / `SSL_read` in OpenSSL/BoringSSL, `rustls`, or Go's `crypto/tls`) read plaintext HTTP frames *before encryption* and *after decryption* by copying buffers into a kernel ring buffer — without sitting in the network path, without a MITM proxy or custom CA certificate, and without modifying or restarting applications.

## 2. Charter & privacy fit

Per [docs/charter.md](../charter.md), TokenBadger has two relevant boundaries:

- **Not a proxy or interception layer.** eBPF uprobes are **off the request path**: traffic is copied asynchronously into a ring buffer rather than held, modified, or redirected. If the observer crashes or stops, LLM calls continue unaffected. This satisfies the non-interception boundary.
- **Content-free by default.** TLS uprobes *transiently* observe full plaintext HTTP requests and responses (including `Authorization` headers, API keys, and prompt/completion bodies). Any TokenBadger eBPF collector **must strip everything in memory before anything touches disk or IPC**, retaining only:
  - Transport/identity metadata: `timestamp`, `pid`, `ppid`, `comm`, `/proc/<pid>/cwd` (best-effort repo/workspace hint), cgroup/container ID, destination host, HTTP method/path, HTTP status, provider request ID (`x-request-id`, `request-id`, `x-amzn-requestid`).
  - Usage & timing metadata: `model`, `input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, `reasoning_tokens`, stream TTFT (time to first SSE data frame), and total duration.
  - **Never persisted:** `Authorization`/`x-api-key`/cookie headers, prompt text, tool arguments, or completion text.

> [!IMPORTANT]
> Stock [`httpscope`](https://github.com/yeet-src/httpscope) explicitly documents *"No authentication or redaction on the routes. Everything captured, `Authorization` headers and request bodies included, is readable by anyone who can reach port 3000."* Never run stock `httpscope` as a TokenBadger backend; any `yeet`-based integration must be a dedicated, content-free script that parses usage fields inside the isolate and discards headers and bodies immediately.

## 3. What `yeet.cx` offers (and where it hits walls)

[yeet](https://yeet.cx/) is a Rust host daemon (`yeetd`, Linux + BTF) that manages eBPF program lifecycles and exposes kernel ring buffers + a live GraphQL `SysGraph` (processes, sockets, containers, FDs) to sandboxed V8 JavaScript scripts (`yeet run` / `yeet service import`). Running local scripts does **not** require `yeet login` (login is only required for hosted web routes, platform alerts, and `yeet:ai`). Checked in [`yeet.cx/llms-full.txt`](https://yeet.cx/llms-full.txt), 2026-12-07.

### Relevant shipped tools in `yeet-src`

| Tool | What it captures | Relevance to TokenBadger |
| :--- | :--- | :--- |
| [`httpscope`](https://github.com/yeet-src/httpscope) | Plaintext (`tcx`) + TLS uprobes (`libssl` `SSL_read`/`SSL_write`/`_ex`, `rustls`, Node, Deno, Bun); decodes HTTP/1.x and HTTP/2 (HPACK). | Proves `yeet` can tap **Node, Bun, Deno, OpenSSL, and `rustls`** — covering most host-native coding agents (pi, Gemini CLI, Claude Code, OpenCode, Codex) without a proxy. |
| [`agentcap`](https://github.com/yeet-src/agentcap) | Kernel LPM-trie process-tree tracking for 16 coding agents (`claude`, `codex`, `gemini`, `opencode`, `pi`, `aider`, `cursor`, etc.) via tracepoints + BPF LSM + fexit. | Reusable pattern for attributing child `bash`/`node`/`curl` processes back to the parent coding agent and workspace. Tracks tools/domains/ports/bytes only — **no TLS plaintext or tokens**. |
| [`wssnoop`](https://github.com/yeet-src/wssnoop) | WebSocket frames over TLS (OpenSSL). | Relevant for OpenAI Realtime / Responses and Gemini Live WebSocket APIs. |

### Hard limitations of `yeet.cx` / `httpscope` for TokenBadger (verified 2026-12-07)

1. **No TLS inside containers yet (major gap for `yolo-jail`):** `httpscope` attaches uprobes using the library path inside the container, which does not resolve to the host file, so **TLS inside Podman/Docker containers stays ciphertext** ([`httpscope` README — "What it can't see"](https://github.com/yeet-src/httpscope#what-it-cant-see)). Because heavy agent workloads run inside `yolo-jail` Podman containers, this is a critical blind spot unless container overlayfs / `/proc/<pid>/root` library attachment is solved.
2. **No Go `crypto/tls` in `httpscope` yet:** Go `crypto/tls` probes exist only as a self-test (their `RET` offsets come from a `pclntab` parser in Node that is not yet wired into the isolate). Go-based LLM clients and SDKs are currently invisible.
3. **32 KiB per TLS call cap:** `httpscope` copies up to `8 × 4095` bytes per `SSL_read`/`SSL_write` call; large single-frame responses are reported with holes (SSE streaming chunks are typically small, so final `usage` frames usually fit, but large non-streaming responses can truncate).
4. **Linux 6.6+ only (`tcx` + BTF):** macOS and Windows are unsupported natively (only via a Docker VM, which cannot see native macOS agent processes).
5. **HTTP/3 (QUIC) invisible:** UDP/QUIC is not tapped.
6. **External daemon & runtime dependency:** Requires installing and maintaining `yeetd` (Rust daemon + V8 isolates) as a privileged host service alongside `tokenbadger`.

## 4. Direct eBPF alternatives (without `yeetd`)

| Option | Stack & License | TLS Stacks Covered | LLM Protocols Built In | Pros | Cons |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **A. Custom `yeet` script** (`tokenbadger-tap`) | `yeetd` + C BPF + JS (V8) | OpenSSL, `rustls`, Node, Deno, Bun | DIY (parse SSE/JSON `usage` in JS isolate) | Fastest prototype (1–2 days); reuses `httpscope` HTTP/2 + `agentcap` process-tree LPM trie; zero Go CGO/clang build burden in `tokenbadger`. | Requires `yeetd`; **no container TLS** and **no Go `crypto/tls`** today; Linux 6.6+ only. |
| **B. [`honeybeepf-llm`](https://github.com/honeybee-studio/honeybeepf-llm)** (v0.6.0) | Rust (Aya) standalone binary or DaemonSet, Apache-2.0 | OpenSSL, **Go 1.20+ `crypto/tls`** | **OpenAI, Anthropic, Gemini, Bedrock, Vertex, DeepSeek, OpenRouter**; HTTP/1.1, HTTP/2, SSE, OpenAI Realtime/Gemini Live WS. | Production-tested across Linux 5.10–7.2; ~55 µs/call CPU, 32 MB RSS; runs without Kubernetes (`run-binary`); exports OTLP metrics; container-aware cgroup mapping. | **No `rustls` (Codex) or BoringSSL/Bun yet**; separate Rust daemon + OTLP ingestion bridge needed in TokenBadger. |
| **C. [OTel eBPF Instrumentation (OBI)](https://github.com/open-telemetry/opentelemetry-ebpf-instrumentation)** | Go + eBPF, Apache-2.0 | OpenSSL, Go `crypto/tls`, Node, Python, Java | GenAI SSE streaming + 256 KB capture merged June 2026 ([#2394](https://github.com/open-telemetry/opentelemetry-ebpf-instrumentation/pull/2394)); standard OTLP `gen_ai.*` metrics/spans. | Vendor-neutral OTel GenAI semantic conventions; active upstream maintenance; Go ecosystem. | Heavy general-purpose APM agent; generic HTTP/2 TLS still has caveats; BoringSSL/Bun coverage varies by binary build. |
| **D. Native `cilium/ebpf` helper in `tokenbadger`** | Pure Go (`cilium/ebpf`) + C BPF | Whatever we build & maintain (OpenSSL, BoringSSL, `rustls`, Go `crypto/tls`) | Full control over TokenBadger schema & container `/proc/<pid>/root` uprobe attachment. | Zero external daemon; exact content-free redaction; can solve Podman `yolo-jail` container TLS directly. | **High maintenance cost**: privileged root helper (`CAP_BPF`+`CAP_PERFMON`), kernel BTF matrix CI, HTTP/2 HPACK + gzip/brotli + 4 TLS ABI targets. |

## 5. How a wire-capture fallback should integrate with `ledger.sqlite`

Regardless of which capture engine produces events, TokenBadger's existing architecture already provides the exact seam needed so wire capture **augments** local stores without corrupting or double-counting them:

```mermaid
flowchart LR
    A["Local agent stores\n(primary: rich session/repo/coord)"] --> L["ledger.sqlite\n(source_kind = local)"]
    B["eBPF / yeet wire tap\n(content-free JSONL / OTLP)"] --> W["ledger.sqlite\n(source_kind = ebpf_wire)"]
    L --> R["Reconcile & Deduplicate\n(by request_id or model+ts+tokens)"]
    W --> R
    R --> Q["spend / performance / coverage gap"]
```

1. **Strict grain separation:** Store wire-captured records in a distinct source grain (`source_kind = "ebpf_wire"`), never merged blindly into local transcript totals.
2. **Deterministic deduplication:** Wire responses carry provider request IDs (`request-id`, `x-request-id`, `x-amzn-requestid`) that match many local stores directly; where absent, match by `(provider, model, timestamp ±5s, input_tokens, output_tokens)` to classify each wire call as **matched** (already accounted for by local store) or **unlogged** (fallback-only!).
3. **High-value use cases even with partial coverage:**
   - **Fallback accounting** for unlogged callers (`curl`, Python/Go scripts, unsupported agents).
   - **Coverage-gap auditing** (`tokenbadger doctor` / `spend` footnote: *"97% of wire-observed LLM calls matched local transcripts; 3% from unlogged `python3` scripts"*).
   - **Wire-grade TTFT**: true TLS-boundary time-to-first-SSE-token as its own timing grain (`ebpf_wire`, never pooled with `sdk`/`tokstats`/`core`).

## 6. Verdicts & Recommended Path

| Approach | Verdict | Why |
| :--- | :--- | :--- |
| **Stock `httpscope` as a backend** | **Rejected** | Exposes unauthenticated `Authorization` headers and request bodies on `:3000`; violates TokenBadger's content-free invariant; misses container TLS and Go `crypto/tls`. |
| **Embedded `cilium/ebpf` inside `tokenbadger`** | **Rejected for v1** | 5×+ code and maintenance burden (4 TLS ABIs, HTTP/2 HPACK, privileged daemon, kernel matrix) for a Linux-only fallback source. |
| **Standalone OTLP / content-free JSONL ingestion seam in `tokenbadger` + external tap (`honeybeepf-llm` or custom `yeet` script)** | **Recommended (shortlisted)** | Keeps `tokenbadger` unprivileged, cross-platform, and content-free. Adding a lightweight `ebpf_wire` / OTLP `gen_ai.client.token.usage` ingest adapter in `internal/ledger` lets operators plug in **either** `honeybeepf-llm` (best for OpenSSL + Go + Bedrock/Anthropic/OpenAI/Gemini + containers) **or** a small custom `yeet` script (best for host-native Node/Bun/`rustls` coding agents + `agentcap`-style process-tree attribution) without coupling `tokenbadger` to any single kernel daemon. |

### Recommended phased experiment (if we decide to build)

1. **Phase 0 (1-day spike on host):** Verify which TLS libraries the live agents actually link (`ldd` / `nm` on `claude`, `pi`, `codex`, `gemini`, `opencode`, and inside a `yolo-jail` Podman container) to confirm whether BoringSSL/OpenSSL/`rustls` dominates.
2. **Phase 1 (Ingestion seam):** Define a minimal, content-free `wire-usage.jsonl` (or OTLP `gen_ai.*`) ingest schema in `internal/ledger` with `source_kind = "ebpf_wire"` and deduplication against local facts.
3. **Phase 2 (Tap adapter):** Ship an optional companion `pack/yeet-tap/` script (or `honeybeepf-llm` OTLP bridge) that emits only stripped usage + timing + `pid`/`comm`/`cwd` metadata — never prompts, responses, or auth headers.

## 7. Fast-moving — verify before building

- **`yeet` / `httpscope` container TLS & Go `crypto/tls` support** (checked 2026-12-07): both are actively developed; re-check [`httpscope` "What it can't see"](https://github.com/yeet-src/httpscope#what-it-cant-see) before building a `yeet` script, as landing container-rootfs uprobe attachment or isolate-side Go `pclntab` probing would remove its two biggest blind spots.
- **`honeybeepf-llm` `rustls` / BoringSSL support** (v0.6.0, checked 2026-12-07): currently covers OpenSSL + Go 1.20+; re-check [What is supported](https://honeybee-studio.github.io/honeybeepf-llm/providers/) for `rustls` and Bun/BoringSSL.
- **Coding agent TLS stacks**: Claude Code and OpenCode ship on Bun (BoringSSL); Codex ships in Rust (`rustls`/native-tls); Pi and Gemini CLI ship on Node.js (OpenSSL). Verify with `ldd`/`readelf` on the host before choosing a tap.

## Sources

- [yeet `llms-full.txt`](https://yeet.cx/llms-full.txt) — authoritative architecture, `yeetd` security model, TLS uprobe coverage, and kernel requirements (checked 2026-12-07).
- [`yeet-src/httpscope`](https://github.com/yeet-src/httpscope) — eBPF HTTP/1.x + HTTP/2 + TLS (`libssl`/`rustls`/Node/Deno/Bun) capture, limitations, and GraphQL query surface (checked 2026-12-07).
- [`yeet-src/agentcap`](https://github.com/yeet-src/agentcap) — eBPF LPM-trie process-tree tracking for 16 coding agents (checked 2026-12-07).
- [`honeybee-studio/honeybeepf-llm`](https://github.com/honeybee-studio/honeybeepf-llm) — Apache-2.0 Rust/Aya eBPF LLM token/latency agent covering OpenSSL + Go `crypto/tls`, SSE, WebSocket, and major providers with overhead benchmarks (checked 2026-12-07).
- [`open-telemetry/opentelemetry-ebpf-instrumentation#2394`](https://github.com/open-telemetry/opentelemetry-ebpf-instrumentation/pull/2394) — GenAI SSE streaming and 256 KB capture support in OBI (merged 2026-06-25, checked 2026-12-07).
- [TokenBadger Charter](../charter.md) — non-interception and content-free scope boundaries.
