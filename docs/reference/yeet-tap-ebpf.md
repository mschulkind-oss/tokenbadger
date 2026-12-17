---
title: "yeet-tap eBPF Capture Subsystem"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 99801b1
covers:
  - pack/yeet-tap/bpf/
  - pack/yeet-tap/scripts/
  - pack/yeet-tap/src/
  - pack/yeet-tap/Makefile
  - pack/yeet-tap/tokenbadger-yeet-tap.service.in
tags: [reference, ebpf, yeet, tls, gotls, http2]
summary: "As-built system reference for pack/yeet-tap: the six eBPF probe objects (OpenSSL classic/ex, rustls, Go crypto/tls, loopback TCP, process tree), ELF/inode target discovery and reload supervision, userspace ringbuf reordering and HTTP/1.1+HTTP/2+SSE parsing, and concrete capabilities that would be valuable for yeet to provide out of the box."
vantage:
  status-chip: true
---

# `yeet-tap` eBPF Capture Subsystem

**Status:** Verified 2026-12-17 against `99801b1`.

`pack/yeet-tap/` is TokenBadger's optional, signed-out Linux eBPF capture subsystem. Running as a local `yeetd` isolate, it attaches user-space TLS probes, kernel-space loopback TCP probes, and process-tree tracepoints to observe LLM API traffic off the request path, reassemble HTTP/1.1, Server-Sent Events (SSE), AWS EventStream, and HTTP/2 streams in memory, and emit strictly content-free JSONL usage records to stdout.

| Component | Lives in | Key symbols |
| :--- | :--- | :--- |
| Shared TLS ring buffer & request-suppression header | `pack/yeet-tap/bpf/tls_common.h` | `struct tls_data_event`, `emit_tls_chunks`, `conn_req_state`, `tls_rb`, `active_calls` |
| OpenSSL / BoringSSL probes | `pack/yeet-tap/bpf/tls_classic.bpf.c`, `tls_ex.bpf.c` | `uprobe_ssl_write`, `uprobe_ssl_read`, `uprobe_ssl_write_ex`, `uprobe_ssl_read_ex` |
| Rustls probe | `pack/yeet-tap/bpf/tls_rustls.bpf.c` | `uprobe_rustls_write`, `uprobe_rustls_read`, `uretprobe_rustls_write`, `uretprobe_rustls_read` |
| Go `crypto/tls` probe | `pack/yeet-tap/bpf/tls_gotls.bpf.c` | `uprobe_gotls_write`, `uprobe_gotls_read_enter`, `uprobe_gotls_read_ret_0`..`15`, `gotls_active_calls` |
| Plaintext loopback TCP probe | `pack/yeet-tap/bpf/loopback_tap.bpf.c` | `probe_tcp_sendmsg`, `probe_tcp_recvmsg_enter`, `probe_tcp_recvmsg_exit`, `loopback_ports`, `active_loopback_sks` |
| Process tree probe | `pack/yeet-tap/bpf/proc_tree.bpf.c` | `struct tb_proc_event`, `proc_rb`, `tp_sched_process_fork`, `tp_sched_process_exec`, `tp_sched_process_exit` |
| Target discovery & reload supervisor | `pack/yeet-tap/scripts/` | `discover-ssl-targets.sh`, `discover-gotls-targets.py`, `run-yeet-tap.py` |
| `yeet` isolate entrypoint & BTF bridge | `pack/yeet-tap/src/main.js`, `src/bridge.js` | `attachTaps`, `createTapBridge`, `resolveTapArgs`, `parseGotlsSpecs` |
| Pure-JS protocol & HPACK parsers | `pack/yeet-tap/src/llm_parser.js`, `src/http2.js` | `LlmTapParser`, `Http2Connection`, `Http2FrameReader`, `HpackDecoder`, `looksLikeHttp2Frame` |
| Build & systemd user deployment | `pack/yeet-tap/Makefile`, `tokenbadger-yeet-tap.service.in` | `bpf`, `check-load`, `install-user` |

**Reads with:** [`yeet-wire-usage-stack.md`](yeet-wire-usage-stack.md) (ledger `wire_events` schema, CLI ingest, and deduplication), [`../research/ebpf-wire-capture.md`](../research/ebpf-wire-capture.md) (eBPF and `yeet.cx` evaluation), and [`../../pack/yeet-tap/README.md`](../../pack/yeet-tap/README.md) (host build and service setup).

---

## Architecture and Standing Invariants

```mermaid
flowchart TD
    D["Target Discovery (discover-ssl-targets.sh, discover-gotls-targets.py)"] --> S["Supervisor (run-yeet-tap.py)"]
    S -->|"restarts on new Go TLS inode"| M["yeet run -T src/main.js"]
    M --> B1["tls_classic / tls_ex / tls_rustls"]
    M --> B2["tls_gotls (entry + ret offsets)"]
    M --> B3["loopback_tap (tcp_sendmsg / tcp_recvmsg)"]
    M --> B4["proc_tree (fork / exec / exit)"]
    B1 -->|"tls_rb (struct tls_data_event)"| RB["bridge.js Reorder Buffer"]
    B2 -->|"tls_rb (struct tls_data_event)"| RB
    B3 -->|"tls_rb (struct tls_data_event)"| RB
    B4 -->|"proc_rb (struct tb_proc_event)"| P["LlmTapParser + Http2Connection"]
    RB -->|"ts_ns-sorted chunks"| P
    P -->|"content-free JSONL"| OUT["stdout -> wire-usage.jsonl"]
```

- **Off-the-request-path async copy.** Probes read user or kernel buffers into an eBPF ring buffer (`tls_rb` or `proc_rb`) and return immediately without blocking or mutating the underlying TLS or TCP stream.
- **In-kernel prompt suppression.** Outbound request writes are capped to a single small header chunk, and subsequent request-body writes on the same connection are dropped in-kernel before touching the ring buffer, minimizing ring-buffer pressure and preventing prompt bodies from crossing into userspace.
- **Uniform data-plane envelope.** All five data-plane probe objects emit the same `struct tls_data_event` layout on `tls_rb`, letting the userspace bridge and protocol parser treat OpenSSL, BoringSSL, `rustls`, Go `crypto/tls`, and plaintext loopback sockets identically.
- **Split BPF objects per ABI and symbol family.** Probes whose target symbols may be absent on a binary (such as `SSL_write_ex`, `rustls` symbols, or Go `crypto/tls` offsets) live in separate `.bpf.o` objects so attachment failures stay isolated to that probe family.
- **Pure-JS testable boundary.** All `yeet:*` imports (`BpfObject`, `RingBuf`, `HashMap`) are confined to `src/main.js`; `src/bridge.js`, `src/llm_parser.js`, and `src/http2.js` remain pure ES modules runnable under `node --test`.
- **Content-free emission.** Auth headers, cookies, prompts, and completion text are discarded in memory; only allowlisted metadata fields leave `LlmTapParser`.

---

## Kernel Probes (`pack/yeet-tap/bpf/`)

### Shared TLS Capture and Request-Body Suppression (`tls_common.h`)

All five data-plane probe objects include `tls_common.h`, which defines the `tls_rb` ring buffer, the `active_calls` map for pairing function entry and exit arguments, and `emit_tls_chunks`.

To avoid copying megabytes of outbound prompt JSON into the ring buffer, `emit_tls_chunks` maintains a three-state machine per connection in `conn_req_state`:

1. **Awaiting headers (absent / `0`):** The first write is emitted (capped to a single chunk), and state advances to `1` for small writes or `2` when the write is large.
2. **Header continuation (`1`):** One additional non-JSON write (used by clients that split HTTP headers across two writes) is permitted, advancing state to `2`; writes starting with `{` or `[` or arriving in state `2` are dropped immediately in-kernel.
3. **Reset on response (`TLS_DIR_READ`):** Any response read on `conn_id` deletes the `conn_req_state` entry so the next keep-alive request turn captures its headers cleanly.

Read-side calls emit up to a fixed multi-chunk ceiling per call and set `truncated = 1` when `total_len` exceeds that ceiling. Write-side calls are capped at a single chunk without setting `truncated` (large write bodies are intentionally discarded, not accidentally truncated). Each event records `task->group_leader->comm` via CO-RE (`BPF_CORE_READ_STR_INTO`) so worker threads inside Node.js or Go runtimes attribute to the main process name rather than a thread pool name. A dummy pointer `unused_tls_data_event` retains `struct tls_data_event` in the object's BTF metadata so `yeet`'s `btf_struct` decoder can deserialize records without manual byte offsets.

### OpenSSL and BoringSSL (`tls_classic.bpf.c`, `tls_ex.bpf.c`)

`tls_classic.bpf.c` attaches `uprobe`/`uretprobe` pairs to `SSL_write` and `SSL_read`, while `tls_ex.bpf.c` attaches to OpenSSL 1.1.1+ / 3.x `SSL_write_ex` and `SSL_read_ex`. They are compiled into separate `.bpf.o` files because BoringSSL and older OpenSSL builds export only the classic symbols; `yeet` fails the whole object attach if any program in that object fails to resolve its symbol.

Both probes store `(ssl_ptr, buf_ptr, orig_len, len_ptr, is_ex, dir)` in `active_calls` keyed by `pid_tgid` on entry. On exit, classic probes take the return value as the byte count, while `_ex` probes check `rc == 1` and read the actual byte count from user memory at `len_ptr`. The `ssl_ptr` becomes `conn_id`.

### Rustls (`tls_rustls.bpf.c`)

`tls_rustls.bpf.c` attaches `uprobe`/`uretprobe` pairs to the mangled/unmangled Rust symbols `<rustls::conn::Writer as std::io::Write>::write` and `<rustls::conn::Reader as std::io::Read>::read`. Because `Writer` and `Reader` are thin wrappers holding a pointer to the underlying connection object as their first field, `enter_rustls_rw` dereferences `self` (`PARM1`) via `bpf_probe_read_user` so both write and read paths share the same `conn_id`.

On return, `exit_rustls_rw` decodes Rust's two-register `std::io::Result<usize>` ABI (`discriminant` in the primary return register, `actual` byte count in the secondary return register), clamping to `orig_len` and emitting only when `discriminant == 0` and `actual > 0`.

### Go `crypto/tls` (`tls_gotls.bpf.c`)

`tls_gotls.bpf.c` captures plaintext Go TLS traffic (including stripped C++/Go hybrid binaries such as `agy`) by attaching uprobes to `crypto/tls.(*Conn).Write` and `crypto/tls.(*Conn).Read`.

> [!WARNING]
> **Never attach a `uretprobe` to a Go function.** Go goroutines start with small growable stacks; when the runtime grows and copies a goroutine stack, any kernel `uretprobe` return-address trampoline still points into the old stack frame and crashes the target process. `tls_gotls.bpf.c` uses `ret`-instruction uprobes at explicit machine-code offsets instead.
>
> **Never redefine `LICENSE` in a probe file that includes `tls_common.h`.** `tls_common.h` already defines `char LICENSE[] SEC("license")`, and `clang` rejects duplicate definitions.

Because Go's scheduler migrates goroutines across OS threads between function entry and return, `gotls_active_calls` is keyed by `(pid, g_ptr)` rather than `pid_tgid`, reading the current goroutine pointer `g` from `r14` (x86_64) or `regs[28]` (arm64). `uprobe_gotls_write` reads `(conn_ptr, buf_ptr, buf_len)` from Go's register ABI (`ax`/`bx`/`cx` on x86_64; `regs[0..2]` on arm64) and emits immediately at entry. `uprobe_gotls_read_enter` records `(conn_ptr, buf_ptr)` in `gotls_active_calls`, and a fixed array of `DEFINE_GOTLS_READ_RET(N)` uprobe programs attaches to every `ret` instruction offset inside `crypto/tls.(*Conn).Read`, popping `gotls_active_calls` and emitting the returned byte count from `ax`/`regs[0]`.

### Plaintext Loopback TCP (`loopback_tap.bpf.c`)

Local LLM bridges (such as `yolo-jaild` or ephemeral per-session bridges configured via `YOLO_PI_COPILOT_BRIDGE_URL`) speak plaintext HTTP/1.x over `127.0.0.1` or `::1` and never enter a TLS library. `loopback_tap.bpf.c` attaches `kprobe/tcp_sendmsg` and `kprobe`/`kretprobe` on `tcp_recvmsg`, running in the requesting process context so `pid`, `ppid`, and `comm` preserve coding-agent attribution.

A loopback socket (`struct sock *` as `conn_id`) is captured if either:
- Its destination port is present in the `loopback_ports` hash map (populated from userspace `--loopback-port` flags), or
- Its first `tcp_sendmsg` payload begins with `"POST /provider/"`, which records the socket pointer in the LRU map `active_loopback_sks` (automatically evicting closed sockets without a `tcp_close` probe, while ignoring unrelated local `httptest` servers).

`probe_tcp_sendmsg` and `probe_tcp_recvmsg_enter` handle both `ITER_UBUF` and `ITER_IOVEC` kernel `iov_iter` layouts, using a CO-RE `iov_iter___old` flavor check for kernels older than 6.4 where the field was named `iov` instead of `__iov`.

### Process Tree (`proc_tree.bpf.c`)

When enabled via `--proc-tree`, `proc_tree.bpf.c` attaches to `sched/sched_process_fork`, `sched/sched_process_exec`, and `sched/sched_process_exit` (filtering exits to thread-group leaders where `pid == tid`). It emits `struct tb_proc_event` records on `proc_rb` so `LlmTapParser` can resolve short-lived child processes (`curl`, `python`, `node`) back to their parent coding agent.

---

## Target Discovery, Build, and Reload Supervision

### Build and Verification (`pack/yeet-tap/Makefile`)

`Makefile` dumps kernel BTF into `bpf/vmlinux.h` with `bpftool` and compiles all six `.bpf.c` sources to `bin/*.bpf.o` with `clang -target bpf` (falling back to Nix packages when host `bpftool`, `clang`, or `libbpf` headers are absent). The `check-load` target runs `yeet run -T src/main.js` under a short timeout to verify that every compiled object passes the kernel verifier and attaches cleanly. `install-user` freezes the JS sources, compiled `.bpf.o` objects, and discovery/supervisor scripts into the user data directory and writes the `tokenbadger-yeet-tap.service` systemd user unit.

### OpenSSL / Node Target Discovery (`scripts/discover-ssl-targets.sh`)

Linux hosts with Nix, `mise`, `nvm`, or containerized agents rarely load a single system `libssl.so`. `discover-ssl-targets.sh` builds a deduplicated (by `dev:ino`) `--binary` CSV list combining:

1. Default system shared-library sonames (`libssl.so.4`, `libssl.so.3`, `libssl.so.1.1`).
2. Active `/proc/<pid>/maps` entries matching `libssl.so*` (capturing Nix store and runtime library paths while skipping `(deleted)` mappings).
3. Active `/proc/<pid>/exe` targets named `node` or `nodejs` (which statically link OpenSSL and export `SSL_read`/`SSL_write` in `.dynsym`).
4. Boot-time static globs over `yolo-jail` host-floor Node installs, `mise`, `nvm`, and Nix store `openssl`/`nodejs` packages so the service attaches before any agent session launches.

### Go `crypto/tls` ELF Discovery (`scripts/discover-gotls-targets.py`)

`discover-gotls-targets.py` locates Go `crypto/tls.(*Conn).Write` and `Read` file offsets without requiring DWARF debug info, producing `<path>@0x<write_off>@0x<read_entry_off>@0x<ret1>:0x<ret2>...` specs:

- **PCLnTab location:** Reads `.gopclntab` directly when present, or scans `.lrodata`, `.rodata`, `.data.rel.ro`, and `PT_LOAD` segments for the Go 1.20+ pclntab magic header (`\xf1\xff\xff\xff\x00\x00`) in stripped C++/Go hybrid binaries such as `agy`.
- **Stripped PIE base relocation:** When `textStart` in the pclntab header is `0` (as in `agy`), resolves the relocated base address from `R_X86_64_RELATIVE` / `R_AARCH64_RELATIVE` entries in `.rela.dyn` whose target lies in `.go.module` and whose addend lies in `.text`.
- **Return-offset extraction:** Maps the function bounds of `crypto/tls.(*Conn).Read` through `objdump -d` and collects every `ret`/`retq` instruction file offset.
- **Candidate prioritization & deduplication:** Prefers currently running `/proc/<pid>/exe` `agy` processes (mapping deleted or container paths back to matching workspace inodes), `agy` on `PATH` / `~/.local/bin`, and recently modified workspace binaries from `discovery.json`, deduplicated by `(dev, ino)` and cached by `(size, sha256_prefix)`.

### Reload Supervision (`scripts/run-yeet-tap.py`)

Linux uprobes bind to a specific filesystem inode at attach time. When a workspace rebuilds or updates a binary such as `agy`, existing uprobes do not automatically attach to the new inode. `run-yeet-tap.py` supervises `yeet run -T src/main.js`, periodically polls `discover-gotls-targets.py` candidate inodes, and cleanly terminates and restarts the `yeet` child whenever an unseen inode appears.

---

## Userspace Bridge, Reordering, and Protocol Parsing (`pack/yeet-tap/src/`)

### Attachment Ordering and RingBuf Reordering (`src/main.js`, `src/bridge.js`)

`attachTaps` runs probes with bounded concurrency (`attachConcurrency`) in priority order: optional `proc_tree` tracepoints, then the plaintext `loopback_tap` (so local bridge traffic captures immediately), then Go `crypto/tls` targets, and finally OpenSSL/`rustls` targets. For Go `crypto/tls`, unused slots up to `GOTLS_TAP.maxRetProbes` bind to the first return offset so the static `.bpf.o` object loads cleanly regardless of how many `ret` instructions a given build of `Read` contains.

Because `yeet`'s `RingBuf.subscribe` can deliver events from multiple BPF objects or CPUs out of `ts_ns` order (for example, a response chunk arriving before the request headers), `createTapBridge` buffers incoming events per `${pid}:${connId}` for a short hold window (`reorderHoldMs`) and sorts each bucket by `(ts_ns, dir, chunk_idx, seq)` before feeding `LlmTapParser.onTlsData`.

### Protocol State Machine and eBPF Resilience (`src/llm_parser.js`, `src/http2.js`)

`LlmTapParser` and `Http2Connection` handle HTTP/1.1 (`Content-Length` and chunked transfer encoding), SSE streaming, AWS EventStream binary framing, and multiplexed HTTP/2 with HPACK header compression. Several mechanisms specifically handle artifacts of eBPF wire capture:

- **Long-lived HTTP/2 connection retention:** `agy` and other HTTP/2 clients reuse a single TLS connection across long think/tool-call pauses. `evictIdle` separates HTTP/1 idle eviction (minutes) from HTTP/2 idle eviction (hours), pruning only idle HTTP/2 streams via per-stream `lastActivityMs` while keeping the connection and its HPACK dynamic table alive.
- **Truncated write-side `DATA` frame resync:** Because `emit_tls_chunks` caps outbound writes to a single chunk and drops request bodies, an HTTP/2 write-side `DATA` frame whose declared length exceeds the captured chunk leaves `Http2FrameReader` waiting for missing bytes. `Http2Connection` constructs its write reader with `discardIncompleteData: true` and resyncs the stalled write buffer whenever a subsequent `HEADERS` or `SETTINGS` frame header appears.
- **Mid-stream HTTP/2 auto-detection:** If `yeet-tap` attaches after a persistent HTTP/2 connection has already exchanged its `PRI * HTTP/2.0` preface (or after a supervision restart), `looksLikeHttp2Frame` inspects incoming write/read buffers and promotes the connection to `http2` instead of misclassifying it as `http1`.
- **Resilient HPACK & host inheritance:** `HpackDecoder.decode` skips unknown dynamic-table indices (expected when capture starts mid-connection) rather than aborting the rest of the header block, and `_finalizeHttp2Stream` inherits `conn.lastHost` / `conn.lastPath` when a stream's write-side `HEADERS` frame was missed.

---

## What Would Be Nice for `yeet` to Provide Out of the Box

Everything in `pack/yeet-tap/bpf/` and `pack/yeet-tap/scripts/` works around capabilities that `yeet` currently leaves to each application pack:

1. **First-class TLS uprobe presets (OpenSSL, `rustls`, and especially Go `crypto/tls`).** Every TLS observer ends up rewriting the same `SSL_write`/`SSL_read` and `_ex` `active_calls` plumbing, `rustls` `Result` ABI decoding, and Go `.gopclntab` + `ret`-offset + goroutine-`g` tracking. A built-in `yeet` TLS tap (or standard library helper) would eliminate almost all custom C and ELF parsing here.
2. **Dynamic target discovery and hot-attach.** Uprobes bind to inodes at attach time, forcing `run-yeet-tap.py` to poll every 30 seconds and restart the entire `yeet` process when a new `agy` binary appears — dropping in-flight connection state and HPACK tables on every reload. Native `exec`/inode watching or hot-attaching new targets into a running isolate would avoid restarts completely.
3. **Optional symbol attachment and multi-offset uprobe arrays.** Today `tls_classic.bpf.c`, `tls_ex.bpf.c`, and `tls_rustls.bpf.c` must be split into three `.bpf.o` files because one missing symbol fails the whole `BpfObject.start()`, and `tls_gotls.bpf.c` has to stamp out 16 identical `DEFINE_GOTLS_READ_RET(N)` programs to attach to multiple return offsets. Supporting `{ optional: true }` per `.attach()` and `offsets: [...]` on a single uprobe program would remove both workarounds.
4. **Shared ring buffers / maps across `BpfObject` instances.** Each attached binary/tap currently allocates its own `tls_rb` ring buffer (one per target `BpfObject`), multiplying kernel memory usage and cross-stream ordering skew. Allowing multiple objects to bind or share a named ring buffer or map would cut memory overhead and simplify subscription management.
5. **Timestamp-ordered `RingBuf` delivery.** `createTapBridge` maintains an 80 ms per-connection reorder buffer because `RingBuf.subscribe` delivers events out of `ts_ns` order across buffers/CPUs. An opt-in `orderBy: "ts_ns"` (or bounded watermark merge) in `yeet` would make multi-probe event streams ordered by default.
6. **Composable userspace HTTP/1.1, SSE, and HTTP/2+HPACK framing helpers.** Even with raw TLS bytes, consumers still have to build custom truncation-tolerant HTTP/2 frame readers and HPACK decoders (~1,900 lines of JS across `llm_parser.js` and `http2.js`) to survive kernel capture caps and mid-stream attachment.
7. **Ergonomic BTF type retention and C-string/bounded-slice decoding.** Keeping `const struct ... *unused_*` pointers in C so BTF preserves event types, plus repeating `cleanCString` and `sliceEventData` in JS, is pure boilerplate that `yeet`'s BTF decoder could handle natively.

---

## Non-Goals and Blind Spots

- **No MITM proxy or TLS keylog injection:** Traffic is observed passively via uprobes and loopback kprobes; certificates, proxies, and `SSLKEYLOGFILE` are never touched.
- **No HTTP/3 (QUIC):** Only stream-oriented TLS libraries and loopback TCP are probed.
- **Other statically-linked TLS runtimes:** Binaries with stripped, non-OpenSSL, non-Go TLS implementations (such as statically-linked Bun/BoringSSL without exported `SSL_*` symbols) are not discovered by `discover-ssl-targets.sh` or `discover-gotls-targets.py`.
- **Large non-streaming responses:** Responses whose single `read` call exceeds the kernel read cap set `truncated: true` and may drop trailing usage JSON; SSE streaming responses remain unaffected because each chunk is smaller than the cap.

---

## Current Values

Verified at `99801b1`. The prose above explains what each setting is for; this table is the only place exact constants and paths are stated.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| `MAX_CHUNK_SIZE` | `4096` bytes | `pack/yeet-tap/bpf/tls_common.h` |
| `MAX_CHUNKS` / `MAX_CALL_BYTES` (read cap) | `16` chunks / `65,536` bytes (`64 KiB`) | `pack/yeet-tap/bpf/tls_common.h` |
| Request write cap | `1` chunk (`4096` bytes) | `pack/yeet-tap/bpf/tls_common.h` |
| `tls_rb` ring buffer size | `4 MiB` per `BpfObject` | `pack/yeet-tap/bpf/tls_common.h` |
| `proc_rb` ring buffer size | `512 KiB` | `pack/yeet-tap/bpf/proc_tree.bpf.c` |
| `active_calls`, `conn_req_state`, `gotls_active_calls`, `active_loopback_sks`, `active_tcp_reads` | `16,384` entries max | `pack/yeet-tap/bpf/tls_common.h`, `tls_gotls.bpf.c`, `loopback_tap.bpf.c` |
| `loopback_ports` map capacity | `64` entries | `pack/yeet-tap/bpf/loopback_tap.bpf.c` |
| `GOTLS_TAP.maxRetProbes` | `16` ret probes | `pack/yeet-tap/src/bridge.js`, `bpf/tls_gotls.bpf.c` |
| `DEFAULT_LOOPBACK_PORTS` | `[8216]` | `pack/yeet-tap/src/bridge.js` |
| `DEFAULT_REORDER_HOLD_MS` | `80` ms | `pack/yeet-tap/src/bridge.js` |
| `attachConcurrency` | `4` concurrent attaches | `pack/yeet-tap/src/bridge.js` |
| `MAX_CONN_BUFFER_BYTES` | `262,144` bytes (`256 KiB`) | `pack/yeet-tap/src/llm_parser.js` |
| `IDLE_EVICT_MS` (HTTP/1 idle timeout) | `300,000` ms (`5` min) | `pack/yeet-tap/src/llm_parser.js` |
| `HTTP2_IDLE_EVICT_MS` (HTTP/2 idle timeout) | `14,400,000` ms (`4` hours) | `pack/yeet-tap/src/llm_parser.js` |
| Supervisor `--poll-seconds` | `30.0` s | `pack/yeet-tap/scripts/run-yeet-tap.py` |
| Go TLS `--max-age-days` | `1.0` day | `pack/yeet-tap/scripts/discover-gotls-targets.py` |
| Stats stderr log interval | `60,000` ms (`60` s) | `pack/yeet-tap/src/main.js` |
| Frozen install dir & unit | `~/.local/share/tokenbadger/yeet-tap`, `tokenbadger-yeet-tap.service` | `pack/yeet-tap/Makefile`, `tokenbadger-yeet-tap.service.in` |
