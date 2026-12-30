// SPDX-License-Identifier: MIT
// Architecture and invariants: docs/reference/yeet-tap-ebpf.md
// Shared eBPF TLS uprobe helpers for TokenBadger pack/yeet-tap.
// Copies plaintext OpenSSL/BoringSSL buffers asynchronously into a ring buffer;
// never blocks or modifies traffic on the request path.

#ifndef TOKENBADGER_TLS_COMMON_H
#define TOKENBADGER_TLS_COMMON_H

#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_tracing.h>
#include <bpf/bpf_core_read.h>

char LICENSE[] SEC("license") = "Dual MIT/GPL";

#define MAX_CHUNK_SIZE    4096
#define MAX_CHUNKS        16
#define MAX_CALL_BYTES    (MAX_CHUNK_SIZE * MAX_CHUNKS)
#define TASK_COMM_LEN     16
#define TLS_BUCKET_SMALL  256
#define TLS_BUCKET_MEDIUM 1024
#define TLS_BUCKET_LARGE  MAX_CHUNK_SIZE

enum tls_dir {
	TLS_DIR_WRITE = 0,
	TLS_DIR_READ  = 1,
};

struct tls_data_event {
	u8  dir;
	u8  truncated;
	u8  chunk_idx;
	u8  _pad;
	u32 pid;
	u32 ppid;
	u32 tid;
	u32 len;
	u32 total_len;
	u64 ts_ns;
	u64 conn_id;
	char comm[TASK_COMM_LEN];
	u8  data[];
};

static __always_inline u32 tls_bucket_cap(u32 chunk_len)
{
	if (chunk_len <= TLS_BUCKET_SMALL) {
		return TLS_BUCKET_SMALL;
	}
	if (chunk_len <= TLS_BUCKET_MEDIUM) {
		return TLS_BUCKET_MEDIUM;
	}
	return TLS_BUCKET_LARGE;
}

// Keep struct tls_data_event in object BTF so yeet's btf_struct decoder finds it.
const struct tls_data_event *unused_tls_data_event __attribute__((unused));

struct ssl_call_args {
	u64 ssl_ptr;
	u64 buf_ptr;
	u64 len_ptr;
	u32 orig_len;
	u8  is_ex;
	u8  dir;
	u8  _pad[2];
};

struct {
	__uint(type, BPF_MAP_TYPE_RINGBUF);
	__uint(max_entries, 16 * 1024 * 1024);
} tls_rb SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, struct ssl_call_args);
} active_reads SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, struct ssl_call_args);
} active_writes SEC(".maps");

// Per-connection request-header tracking: once request headers have been emitted
// for the current HTTP turn on conn_id, skip subsequent body writes in-kernel until
// a response read arrives (or a new HTTP/1.x request line starts).
//   0 / absent: awaiting request headers
//   1: first small header write emitted (allow 1 more non-JSON header continuation)
//   2: request headers done; drop remaining request body writes
struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, u8);
} conn_req_state SEC(".maps");

enum tls_stat_key {
	STAT_RB_FAIL_READ     = 0,
	STAT_RB_FAIL_WRITE    = 1,
	STAT_COPY_FAIL_READ   = 2,
	STAT_ACTIVE_MISS_READ = 3,
	STAT_SUBMIT_READ      = 4,
	STAT_SUBMIT_WRITE     = 5,
	STAT_FILTERED_COMM    = 6,
};

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 16);
	__type(key, u32);
	__type(value, u64);
} tls_stats SEC(".maps");

static __always_inline void inc_tls_stat(u32 key)
{
	u64 *val = bpf_map_lookup_elem(&tls_stats, &key);
	if (val) {
		__sync_fetch_and_add(val, 1);
	} else {
		u64 one = 1;
		bpf_map_update_elem(&tls_stats, &key, &one, BPF_NOEXIST);
	}
}

static __always_inline bool starts_with_http_method(const u8 p[4])
{
	// GET , POST, PUT , PATC, DELE, HEAD, OPTI
	if (p[0] == 'P' && p[1] == 'O' && p[2] == 'S' && p[3] == 'T') return true;
	if (p[0] == 'G' && p[1] == 'E' && p[2] == 'T' && p[3] == ' ') return true;
	if (p[0] == 'P' && p[1] == 'U' && p[2] == 'T' && p[3] == ' ') return true;
	if (p[0] == 'P' && p[1] == 'A' && p[2] == 'T' && p[3] == 'C') return true;
	if (p[0] == 'D' && p[1] == 'E' && p[2] == 'L' && p[3] == 'E') return true;
	if (p[0] == 'H' && p[1] == 'E' && p[2] == 'A' && p[3] == 'D') return true;
	if (p[0] == 'O' && p[1] == 'P' && p[2] == 'T' && p[3] == 'I') return true;
	return false;
}

static __always_inline u32 current_ppid(void)
{
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	if (!task) {
		return 0;
	}
	return BPF_CORE_READ(task, real_parent, tgid);
}

// Fast in-kernel comm allowlist so bulk non-agent HTTPS traffic (browsers,
// podman, nix, git, cargo, desktop apps) never enters active_calls or tls_rb.
// Checked against both group_leader->comm and real_parent->group_leader->comm.
static __always_inline bool is_agent_comm(const char c[TASK_COMM_LEN])
{
	// pi (exact)
	if (c[0] == 'p' && c[1] == 'i' && c[2] == '\0') return true;
	// node / nodejs
	if (c[0] == 'n' && c[1] == 'o' && c[2] == 'd' && c[3] == 'e') return true;
	// claude*
	if (c[0] == 'c' && c[1] == 'l' && c[2] == 'a' && c[3] == 'u' && c[4] == 'd' && c[5] == 'e') return true;
	// codex*
	if (c[0] == 'c' && c[1] == 'o' && c[2] == 'd' && c[3] == 'e' && c[4] == 'x') return true;
	// copilot*
	if (c[0] == 'c' && c[1] == 'o' && c[2] == 'p' && c[3] == 'i' && c[4] == 'l' && c[5] == 'o' && c[6] == 't') return true;
	// opencode*
	if (c[0] == 'o' && c[1] == 'p' && c[2] == 'e' && c[3] == 'n' && c[4] == 'c' && c[5] == 'o' && c[6] == 'd' && c[7] == 'e') return true;
	// agy*
	if (c[0] == 'a' && c[1] == 'g' && c[2] == 'y') return true;
	// bun (exact or bun-*)
	if (c[0] == 'b' && c[1] == 'u' && c[2] == 'n' && (c[3] == '\0' || c[3] == '-')) return true;
	// deno
	if (c[0] == 'd' && c[1] == 'e' && c[2] == 'n' && c[3] == 'o') return true;
	// python*
	if (c[0] == 'p' && c[1] == 'y' && c[2] == 't' && c[3] == 'h' && c[4] == 'o' && c[5] == 'n') return true;
	// aider / goose / cline / cursor / windsurf / zed / tillr / tokenbadger / wirebridge
	if (c[0] == 'a' && c[1] == 'i' && c[2] == 'd' && c[3] == 'e' && c[4] == 'r') return true;
	if (c[0] == 'g' && c[1] == 'o' && c[2] == 'o' && c[3] == 's' && c[4] == 'e') return true;
	if (c[0] == 'c' && c[1] == 'l' && c[2] == 'i' && c[3] == 'n' && c[4] == 'e') return true;
	if (c[0] == 'c' && c[1] == 'u' && c[2] == 'r' && c[3] == 's' && c[4] == 'o' && c[5] == 'r') return true;
	if (c[0] == 'w' && c[1] == 'i' && c[2] == 'n' && c[3] == 'd' && c[4] == 's' && c[5] == 'u' && c[6] == 'r' && c[7] == 'f') return true;
	if (c[0] == 'z' && c[1] == 'e' && c[2] == 'd' && (c[3] == '\0' || c[3] == '-')) return true;
	if (c[0] == 't' && c[1] == 'i' && c[2] == 'l' && c[3] == 'l' && c[4] == 'r') return true;
	if (c[0] == 't' && c[1] == 'o' && c[2] == 'k' && c[3] == 'e' && c[4] == 'n' && c[5] == 'b' && c[6] == 'a' && c[7] == 'd') return true;
	if (c[0] == 'w' && c[1] == 'i' && c[2] == 'r' && c[3] == 'e' && c[4] == 'b' && c[5] == 'r' && c[6] == 'i' && c[7] == 'd') return true;
	// MainThread (Node/Bun/Electron agent workers)
	if (c[0] == 'M' && c[1] == 'a' && c[2] == 'i' && c[3] == 'n' && c[4] == 'T' && c[5] == 'h' && c[6] == 'r' && c[7] == 'e') return true;
	return false;
}

static __always_inline bool is_current_task_agent(void)
{
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	if (!task) {
		return true;
	}
	char comm[TASK_COMM_LEN] = {};
	BPF_CORE_READ_STR_INTO(&comm, task, group_leader, comm);
	if (is_agent_comm(comm)) {
		return true;
	}
	char pcomm[TASK_COMM_LEN] = {};
	BPF_CORE_READ_STR_INTO(&pcomm, task, real_parent, group_leader, comm);
	if (is_agent_comm(pcomm)) {
		return true;
	}
	return false;
}

static __always_inline int enter_ssl_rw(struct pt_regs *ctx, u8 dir, u8 is_ex)
{
	if (!is_current_task_agent()) {
		inc_tls_stat(STAT_FILTERED_COMM);
		return 0;
	}
	u64 pid_tgid = bpf_get_current_pid_tgid();
	struct ssl_call_args args = {};

	args.ssl_ptr  = (u64)PT_REGS_PARM1(ctx);
	args.buf_ptr  = (u64)PT_REGS_PARM2(ctx);
	args.orig_len = (u32)PT_REGS_PARM3(ctx);
	args.len_ptr  = is_ex ? (u64)PT_REGS_PARM4(ctx) : 0;
	args.is_ex    = is_ex;
	args.dir      = dir;

	if (!args.buf_ptr) {
		return 0;
	}
	if (dir == TLS_DIR_READ) {
		bpf_map_update_elem(&active_reads, &pid_tgid, &args, BPF_ANY);
	} else {
		bpf_map_update_elem(&active_writes, &pid_tgid, &args, BPF_ANY);
	}
	return 0;
}

static __always_inline bool emit_tls_chunk_bucket(
	u32 bucket_cap,
	u64 conn_id,
	u64 src_ptr,
	u32 chunk_len,
	u32 total_len,
	u8 dir,
	u8 truncated,
	u8 chunk_idx,
	u32 pid,
	u32 ppid,
	u32 tid,
	u64 ts_ns,
	const char comm[TASK_COMM_LEN])
{
	struct tls_data_event *ev = bpf_ringbuf_reserve(&tls_rb, sizeof(*ev) + bucket_cap, 0);
	if (!ev) {
		inc_tls_stat(dir == TLS_DIR_READ ? STAT_RB_FAIL_READ : STAT_RB_FAIL_WRITE);
		return false;
	}
	ev->dir       = dir;
	ev->truncated = truncated;
	ev->chunk_idx = chunk_idx;
	ev->_pad      = 0;
	ev->pid       = pid;
	ev->ppid      = ppid;
	ev->tid       = tid;
	ev->len       = chunk_len;
	ev->total_len = total_len;
	ev->ts_ns     = ts_ns;
	ev->conn_id   = conn_id;
	__builtin_memcpy(ev->comm, comm, TASK_COMM_LEN);

	u32 safe_len = chunk_len >= bucket_cap
		? bucket_cap
		: (chunk_len & (bucket_cap - 1));
	if (safe_len == 0 ||
	    bpf_probe_read_user(ev->data, safe_len, (const void *)src_ptr) != 0) {
		if (dir == TLS_DIR_READ) {
			inc_tls_stat(STAT_COPY_FAIL_READ);
		}
		bpf_ringbuf_discard(ev, 0);
		return false;
	}
	bpf_ringbuf_submit(ev, 0);
	inc_tls_stat(dir == TLS_DIR_READ ? STAT_SUBMIT_READ : STAT_SUBMIT_WRITE);
	return true;
}

static __always_inline void emit_tls_chunks(u64 conn_id, u64 base_ptr, u32 total_len, u8 dir)
{
	if (total_len == 0 || !base_ptr) {
		return;
	}

	u8 max_chunks = MAX_CHUNKS;
	if (dir == TLS_DIR_READ) {
		// Real response bytes reset request-body suppression for the next keep-alive turn.
		// Ignore tiny HTTP/2 control frames (< 24 bytes, e.g. 9B SETTINGS ACK or 13B
		// WINDOW_UPDATE) that arrive mid-upload on >64 KiB requests.
		if (total_len >= 24) {
			bpf_map_delete_elem(&conn_req_state, &conn_id);
		}
	} else {
		// Request direction: only HTTP headers are needed (provider/host/path/timing).
		// Drop request body writes and HTTP/2 DATA frames in-kernel before touching the ringbuf.
		u8 prefix[4] = {};
		bpf_probe_read_user(prefix, sizeof(prefix), (const void *)base_ptr);
		if (prefix[0] == 0x00 && prefix[3] == 0x00) {
			// Pure HTTP/2 DATA frame (length < 64 KiB, type == 0x00): never needed on write side,
			// and truncating a 16 KiB DATA frame to 4 KiB poisons http2.js's writeReader.
			return;
		}
		bool is_http_req = starts_with_http_method(prefix);
		bool is_http2_ctrl = (prefix[0] == 'P' && prefix[1] == 'R' && prefix[2] == 'I' && prefix[3] == ' ') ||
				     (prefix[0] == 0x00 && prefix[3] >= 0x01 && prefix[3] <= 0x09);
		bool is_http_ctrl = is_http_req || is_http2_ctrl;
		u8 *st = bpf_map_lookup_elem(&conn_req_state, &conn_id);

		if (!is_http_ctrl && st) {
			if (*st >= 2 || prefix[0] == '{' || prefix[0] == '[') {
				return;
			}
		}

		// Cap request writes to a single 4 KiB chunk (sufficient for HTTP headers).
		max_chunks = 1;
		u8 next_state = (total_len >= 1024 || (!is_http_ctrl && st && *st >= 1)) ? 2 : 1;
		bpf_map_update_elem(&conn_req_state, &conn_id, &next_state, BPF_ANY);
	}

	u64 pid_tgid = bpf_get_current_pid_tgid();
	u32 pid = (u32)(pid_tgid >> 32);
	u32 tid = (u32)pid_tgid;
	u32 ppid = current_ppid();
	u64 ts_ns = bpf_ktime_get_ns();
	char comm[TASK_COMM_LEN] = {};
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	if (task) {
		BPF_CORE_READ_STR_INTO(&comm, task, group_leader, comm);
	} else {
		bpf_get_current_comm(&comm, sizeof(comm));
	}
	u32 max_bytes = max_chunks == 1 ? MAX_CHUNK_SIZE : MAX_CALL_BYTES;
	u8 truncated = (dir == TLS_DIR_READ && total_len > MAX_CALL_BYTES) ? 1 : 0;
	u32 capped_total = total_len > max_bytes ? max_bytes : total_len;

	// Emit full 4 KiB chunks in a single-branch loop (no per-iteration bucket
	// branching) so the BPF verifier never multiplies bucket states across
	// MAX_CHUNKS iterations, then emit at most one bucketed tail chunk (< 4 KiB).
	u32 offset = 0;
	u8 chunk_idx = 0;
	bool failed = false;
	for (u8 i = 0; i < MAX_CHUNKS; i++) {
		if (i >= max_chunks || capped_total - offset < MAX_CHUNK_SIZE) {
			break;
		}
		if (!emit_tls_chunk_bucket(TLS_BUCKET_LARGE, conn_id, base_ptr + offset,
				MAX_CHUNK_SIZE, total_len, dir, truncated, i, pid, ppid, tid, ts_ns, comm)) {
			failed = true;
			break;
		}
		offset += MAX_CHUNK_SIZE;
		chunk_idx = i + 1;
	}

	if (!failed && chunk_idx < max_chunks && offset < capped_total) {
		u32 tail_len = capped_total - offset;
		if (tail_len <= TLS_BUCKET_SMALL) {
			emit_tls_chunk_bucket(TLS_BUCKET_SMALL, conn_id, base_ptr + offset,
				tail_len, total_len, dir, truncated, chunk_idx, pid, ppid, tid, ts_ns, comm);
		} else if (tail_len <= TLS_BUCKET_MEDIUM) {
			emit_tls_chunk_bucket(TLS_BUCKET_MEDIUM, conn_id, base_ptr + offset,
				tail_len, total_len, dir, truncated, chunk_idx, pid, ppid, tid, ts_ns, comm);
		} else {
			emit_tls_chunk_bucket(TLS_BUCKET_LARGE, conn_id, base_ptr + offset,
				tail_len, total_len, dir, truncated, chunk_idx, pid, ppid, tid, ts_ns, comm);
		}
	}
}

static __always_inline int exit_ssl_rw(struct pt_regs *ctx, u8 dir)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	void *active_map = dir == TLS_DIR_READ ? (void *)&active_reads : (void *)&active_writes;
	struct ssl_call_args *args = bpf_map_lookup_elem(active_map, &pid_tgid);
	if (!args) {
		if (dir == TLS_DIR_READ && is_current_task_agent()) {
			inc_tls_stat(STAT_ACTIVE_MISS_READ);
		}
		return 0;
	}

	s32 rc = (s32)PT_REGS_RC(ctx);
	u32 total_len = 0;

	if (args->is_ex) {
		if (rc != 1 || !args->len_ptr) {
			bpf_map_delete_elem(active_map, &pid_tgid);
			return 0;
		}
		u64 actual = 0;
		if (bpf_probe_read_user(&actual, sizeof(actual), (const void *)args->len_ptr) != 0) {
			bpf_map_delete_elem(active_map, &pid_tgid);
			return 0;
		}
		if (actual == 0) {
			bpf_map_delete_elem(active_map, &pid_tgid);
			return 0;
		}
		total_len = actual > 0x7fffffffULL ? 0x7fffffffU : (u32)actual;
	} else {
		if (rc <= 0) {
			bpf_map_delete_elem(active_map, &pid_tgid);
			return 0;
		}
		total_len = (u32)rc;
	}

	u64 base_ptr = args->buf_ptr;
	u64 conn_id = args->ssl_ptr;
	bpf_map_delete_elem(active_map, &pid_tgid);

	emit_tls_chunks(conn_id, base_ptr, total_len, dir);
	return 0;
}

#endif /* TOKENBADGER_TLS_COMMON_H */
