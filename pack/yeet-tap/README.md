# `pack/yeet-tap/` — Optional Local `yeet` eBPF Wire-Usage Tap

An opt-in, 100% local, signed-out `yeetd` eBPF observer that captures LLM API token/timing metadata off the request path and writes strictly content-free JSONL to `~/.local/state/tokenbadger/wire-usage.jsonl`.

## Guarantees

- **Zero cloud / signed-out `yeetd`:** No `yeet login`, no hosted routes, no HTTP server or listening ports.
- **Off the request path:** `bpf/tls_tap.bpf.c` copies OpenSSL/BoringSSL `SSL_write`/`SSL_read`/`_ex` buffers asynchronously into a kernel ring buffer. If the tap stops, LLM calls continue unaffected.
- **Content-free allowlist boundary:** `src/llm_parser.js` extracts only usage, model, timing (`ebpf_wire`), request ID, and process-tree metadata (`pid`, `ppid`, `comm`, `agent`, `cwd`), dropping all `Authorization`/`x-api-key`/`Cookie` headers and prompt/completion bodies in memory. TokenBadger's Go `ParseWireEventLine` independently rejects any line containing forbidden keys.

## Prerequisites (Linux only)

- Linux kernel 6.6+ with BTF (`/sys/kernel/btf/vmlinux`)
- Signed-out `yeetd`
- `clang` and `bpftool` (to compile `bin/tls_tap.bpf.o`)
- Node.js 24+ (to run `node --test`)

## Build, Test, and Install

```bash
# Run pure-JS parser unit tests (works cross-platform, no root or yeetd required)
node --test pack/yeet-tap/tests/*.test.js

# On Linux host with clang + bpftool + yeetd:
make -C pack/yeet-tap bpf
make -C pack/yeet-tap install
```

Once running, `tokenbadger-activity.service` automatically ingests `~/.local/state/tokenbadger/wire-usage.jsonl` every 30 seconds, or you can run:

```bash
tokenbadger ledger wire ingest
tokenbadger ledger wire status --days 7
tokenbadger doctor
```

## Known v1 Blind Spots

- **Container TLS (`yolo-jail` Podman/Docker):** Uprobes attach to host libraries; TLS inside containers is not observed in v1.
- **Go `crypto/tls`:** Go binaries using `crypto/tls` are not probed in v1.
- **HTTP/3 (QUIC):** UDP/QUIC traffic is not tapped.
- **Large non-streaming responses (`> 32 KiB` per `SSL_read`):** Capped at `8 × 4096` bytes per call (`truncated: true`). SSE streaming frames are small and unaffected.
