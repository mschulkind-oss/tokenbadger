# `pack/yeet-tap/` — Optional Local `yeet` eBPF Wire-Usage Tap

An opt-in, 100% local, signed-out `yeetd` eBPF observer that captures LLM API token/timing metadata off the request path and prints strictly content-free schema v1 JSONL records to stdout (one JSON object per line) for a user systemd unit to append to `~/.local/state/tokenbadger/wire-usage.jsonl`.

> **Historical ingestion test:** On Linux 7.3 (`yeet` 0.26.0 signed-out, `tokenbadger-yeet-tap.service`, `cc018c3`): 279/279 live `github-copilot` / `agent: pi` records ingested with zero duplicates, zero content leaks, and `tokenbadger doctor` `wire-tap` PASS. The test counted received records, not all requests made. It did not verify Pi Codex coverage in Podman over HTTP or WebSockets.

## Architecture & Privacy

- **Zero cloud / signed-out `yeetd`:** No `yeet login`, no hosted routes, no HTTP server or listening ports. `yeet run -T` runs the isolate locally and prints one JSONL record per line on stdout; a user systemd unit redirects stdout (`StandardOutput=append:%h/.local/state/tokenbadger/wire-usage.jsonl`, `UMask=0077`) because `yeet` isolates have no filesystem API.
- **Off the request path:**
  - `bpf/tls_classic.bpf.c` (`SSL_write`/`SSL_read`) and `bpf/tls_ex.bpf.c` (`SSL_write_ex`/`SSL_read_ex`) copy OpenSSL/BoringSSL plaintext buffers asynchronously into a kernel ring buffer, attached independently and best-effort so targets without `_ex` (e.g. BoringSSL) still attach cleanly.
  - `bpf/tls_rustls.bpf.c` (split `rustls` BPF uprobe, `d5c86a5`) is built and best-effort attached alongside the classic/ex probes.
  - `bpf/tls_gotls.bpf.c` attaches offset-based uprobes to Go `crypto/tls.(*Conn).Write` and `Read` (entry + every `ret` instruction, keyed by `{pid, g_ptr}`), enabled via `--gotls` and `scripts/discover-gotls-targets.py`.
  - `bpf/loopback_tap.bpf.c` (`tcp_sendmsg`/`tcp_recvmsg` kprobes) observes plaintext HTTP traffic on loopback (`127.0.0.1` / `::1`) to configured local provider bridge ports (default `8216`, e.g. `yolo-jaild`'s `/provider/github-copilot` bridge), preserving the requesting process's `pid`/`ppid`/`comm`.
  - `bpf/proc_tree.bpf.c` tracks `sched_process_fork`/`exec`/`exit` in a separate ring buffer.
- **HTTP/2 & HPACK:** `src/http2.js` adds HTTP/2 + HPACK stream reassembly (`735d41c`) alongside the HTTP/1.1/chunked/SSE parser.
- **Content-free allowlist boundary:** `src/llm_parser.js` extracts only usage, model, timing (`ebpf_wire`), request ID, and process-tree metadata (`pid`, `ppid`, `comm`, `agent`), dropping all `Authorization`/`x-api-key`/`Cookie` headers and prompt/completion bodies in memory. Request ID is the validated top-level OpenRouter `/api/v1/chat/completions` response-body generation ID first (bounded `gen-`/historical `gen_<ULID>` shape, first valid ID wins, reject never trim/slice), else the response-header allowlist (`request-id`, `x-request-id`, `x-amzn-requestid`, `x-goog-request-id`, `x-openrouter-request-id`); all other providers/paths stay header-only and nested `id` values are never read. TokenBadger's Go `ParseWireEventLine` independently rejects any line containing forbidden keys.
- **Host security note (`yeetd` socket):** `yeetd`'s default `0666` user socket allows an unprivileged user systemd unit to load and attach these probes without `sudo`, which also means **any local user on the host can attach uprobes to any process's TLS plaintext (root's included)**. That is `yeetd`'s design, not TokenBadger's; only install `yeetd` on single-user workstations where that trust model is acceptable.

## Prerequisites (Linux only)

- Linux kernel 6.6+ with BTF (`/sys/kernel/btf/vmlinux`)
- Signed-out `yeetd` + `yeet` CLI, `clang`, and `bpftool`
  - **Arch Linux:** `yay -S yeet-bin bpf && sudo systemctl enable --now yeetd` (`bpftool` is in the `bpf` package; note that AUR `yeet` without `-bin` is an unrelated pacman wrapper).
- Node.js 24+ is only needed to run the pure-JS unit tests (`node --test`), not to run the tap under `yeetd`.

## Build, Test, and Install (User Systemd Unit)

```bash
# Run pure-JS parser & BTF-bridge unit tests (cross-platform, no root or yeetd required)
node --test pack/yeet-tap/tests/*.test.js

# On Linux host with clang + bpftool + yeetd:
make -C pack/yeet-tap bpf

# Ad-hoc foreground test (stdout = JSONL, stderr = attach diagnostics):
yeet run -T pack/yeet-tap/src/main.js

# Optional flags:
#   --binary libssl.so.4           (repeatable or CSV; defaults to libssl.so.4,libssl.so.3,libssl.so.1.1)
#   --gotls /path@w@r_in@r1:r2     (repeatable or CSV; Go crypto/tls offsets from discover-gotls-targets.py)
#   --pid 12345                    (optional: scope SSL uprobes to one PID)
#   --loopback-port 8216           (repeatable or CSV; default 8216; pass --no-loopback to disable)
#   --agents claude,pi,codex       (optional: extra process names to tag as coding agents)
#   --proc-tree                    (optional: also attach sched_process_fork/exec/exit tracepoints for multi-hop descendants; off by default to minimize CPU)

# Install a frozen copy into ~/.local/share/tokenbadger/yeet-tap/ and install the user systemd unit
# (writes ~/.local/state/tokenbadger/wire-usage.jsonl, mode 0600; checkout edits only take effect on reinstall):
make -C pack/yeet-tap install-user
systemctl --user daemon-reload
systemctl --user enable --now tokenbadger-yeet-tap.service
```

Once JSONL lines land in `~/.local/state/tokenbadger/wire-usage.jsonl`, `tokenbadger-activity.service` automatically ingests them every 30 seconds, or you can run:

```bash
tokenbadger ledger wire ingest
tokenbadger ledger wire status --days 7
tokenbadger doctor
```

## Measured Coverage & Known Blind Spots

- **Host OpenSSL (`libssl.so.4` / `libssl.so.3` / `libssl.so.1.1`):** Covered via `tls_classic.bpf.o` + `tls_ex.bpf.o` uprobes.
- **Jailed agents sharing host `/nix` libraries (e.g. `yolo-jail`):** `yeet` attaches uprobes by inode, so passing the shared host library path via `--binary /nix/store/.../lib/libssl.so.3` covers direct-TLS jailed processes mapping that inode (default `--binary` only covers system `libssl.so.4`, `libssl.so.3`, `libssl.so.1.1`; `pi` over the `8216` bridge is covered automatically by the loopback tap below).
- **Local plaintext provider bridges (e.g. `yolo-jaild` on `127.0.0.1:8216`, `github-copilot`):** Covered via `loopback_tap.bpf.o` (`tcp_sendmsg`/`tcp_recvmsg` kprobes filtered to loopback + configured bridge ports).
- **Claude Code native binary (Bun, statically linked):** Covered via BoringSSL offset discovery (`scripts/discover-boringssl-targets.py` + `--boringssl /path@write_off@read_off` on `bpf/tls_classic.bpf.o`, wired automatically by `scripts/run-yeet-tap.py`).
- **Codex (`rustls`) & Go `crypto/tls`:** Rustls split uprobe is shipped (`bpf/tls_rustls.bpf.c`, `d5c86a5`); live Codex HTTP/WebSocket coverage is still unverified. Go `crypto/tls` (`agy` / `cloudcode-pa.googleapis.com` -> `antigravity`) is covered via `bpf/tls_gotls.bpf.c` + `scripts/discover-gotls-targets.py` (`--gotls`).
- **HTTP/3 (QUIC):** UDP/QUIC traffic is not tapped.
- **Large non-streaming responses (`> 64 KiB` per read):** Capped at `16 × 4096` bytes per call (`MAX_CHUNKS = 16` in `bpf/tls_common.h`, `truncated: true`). SSE streaming frames are small and unaffected.
