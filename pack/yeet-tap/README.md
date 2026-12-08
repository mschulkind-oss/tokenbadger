# `pack/yeet-tap/` — Optional Local `yeet` eBPF Wire-Usage Tap

An opt-in, 100% local, signed-out `yeetd` eBPF observer that captures LLM API token/timing metadata off the request path and prints strictly content-free schema v1 JSONL records to stdout (one JSON object per line).

## Guarantees

- **Zero cloud / signed-out `yeetd`:** No `yeet login`, no hosted routes, no HTTP server or listening ports.
- **Off the request path:** `bpf/tls_classic.bpf.c` (`SSL_write`/`SSL_read`) and `bpf/tls_ex.bpf.c` (`SSL_write_ex`/`SSL_read_ex`) copy OpenSSL/BoringSSL plaintext buffers asynchronously into a kernel ring buffer, attached independently and best-effort so targets without `_ex` (e.g. BoringSSL) still attach cleanly. `bpf/proc_tree.bpf.c` tracks `sched_process_fork`/`exec`/`exit` in a separate ring buffer.
- **Content-free allowlist boundary:** `src/llm_parser.js` extracts only usage, model, timing (`ebpf_wire`), request ID, and process-tree metadata (`pid`, `ppid`, `comm`, `agent`), dropping all `Authorization`/`x-api-key`/`Cookie` headers and prompt/completion bodies in memory. TokenBadger's Go `ParseWireEventLine` independently rejects any line containing forbidden keys.

## Prerequisites (Linux only)

- Linux kernel 6.6+ with BTF (`/sys/kernel/btf/vmlinux`)
- Signed-out `yeetd` + `yeet` CLI
- `clang` and `bpftool` (to compile `bin/*.bpf.o`)
- Node.js 24+ (to run `node --test`)

## Build, Test, and Run

```bash
# Run pure-JS parser & BTF-bridge unit tests (works cross-platform, no root or yeetd required)
node --test pack/yeet-tap/tests/*.test.js

# On Linux host with clang + bpftool + yeetd:
make -C pack/yeet-tap bpf

# Stream allowlisted JSONL to stdout (redirect/append into TokenBadger state dir):
yeet run -T pack/yeet-tap/src/main.js >> ~/.local/state/tokenbadger/wire-usage.jsonl

# Optional flags:
#   --binary libssl.so.4           (repeatable or comma-separated; defaults to libssl.so.4,libssl.so.3,libssl.so.1.1)
#   --pid 12345                    (optional: scope uprobes to one PID)
#   --agents claude,pi,codex       (optional: extra process names to tag as coding agents)
```

Once JSONL lines land in `~/.local/state/tokenbadger/wire-usage.jsonl`, `tokenbadger-activity.service` automatically ingests them every 30 seconds, or you can run:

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
