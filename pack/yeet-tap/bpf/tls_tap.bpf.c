// SPDX-License-Identifier: MIT
// Bounded eBPF TLS uprobe + process-tree observer for TokenBadger pack/yeet-tap.
// Copies plaintext OpenSSL/BoringSSL buffers asynchronously into a ring buffer;
// never blocks or modifies traffic on the request path.

#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_tracing.h>
#include <bpf/bpf_core_read.h>

char LICENSE[] SEC("license") = "Dual MIT/GPL";

#define MAX_CHUNK_SIZE 4096
#define MAX_CHUNKS     8
#define MAX_CALL_BYTES (MAX_CHUNK_SIZE * MAX_CHUNKS)
#define TASK_COMM_LEN  16

enum tls_dir {
	TLS_DIR_WRITE = 0,
	TLS_DIR_READ  = 1,
};

enum tap_event_type {
	EVENT_TLS_DATA  = 1,
	EVENT_PROC_FORK = 2,
	EVENT_PROC_EXEC = 3,
	EVENT_PROC_EXIT = 4,
};

struct tls_data_event {
	u8  type;
	u8  dir;
	u8  truncated;
	u8  chunk_idx;
	u32 pid;
	u32 ppid;
	u32 tid;
	u32 len;
	u32 total_len;
	u64 ts_ns;
	u64 conn_id;
	char comm[TASK_COMM_LEN];
	u8  data[MAX_CHUNK_SIZE];
};

struct proc_event {
	u8  type;
	u8  _pad[3];
	u32 pid;
	u32 ppid;
	u64 ts_ns;
	char comm[TASK_COMM_LEN];
};

struct ssl_call_args {
	u64 ssl_ptr;
	u64 buf_ptr;
	u64 len_ptr;
	u32 orig_len;
	u8  is_ex;
	u8  dir;
	u8  _pad[2];
};

struct proc_info {
	u32 ppid;
	u64 start_ns;
	char comm[TASK_COMM_LEN];
};

struct {
	__uint(type, BPF_MAP_TYPE_RINGBUF);
	__uint(max_entries, 4 * 1024 * 1024);
} rb SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, struct ssl_call_args);
} active_calls SEC(".maps");

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 32768);
	__type(key, u32);
	__type(value, struct proc_info);
} proc_map SEC(".maps");

static __always_inline u32 lookup_ppid(u32 pid)
{
	struct proc_info *pi = bpf_map_lookup_elem(&proc_map, &pid);
	if (pi) {
		return pi->ppid;
	}
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	if (!task) {
		return 0;
	}
	return BPF_CORE_READ(task, real_parent, tgid);
}

static __always_inline int enter_ssl_rw(struct pt_regs *ctx, u8 dir, u8 is_ex)
{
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
	bpf_map_update_elem(&active_calls, &pid_tgid, &args, BPF_ANY);
	return 0;
}

static __always_inline int exit_ssl_rw(struct pt_regs *ctx, u8 dir)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	struct ssl_call_args *args = bpf_map_lookup_elem(&active_calls, &pid_tgid);
	if (!args) {
		return 0;
	}

	long rc = (long)PT_REGS_RC(ctx);
	u32 total_len = 0;

	if (args->is_ex) {
		if (rc != 1 || !args->len_ptr) {
			bpf_map_delete_elem(&active_calls, &pid_tgid);
			return 0;
		}
		u64 actual = 0;
		if (bpf_probe_read_user(&actual, sizeof(actual), (const void *)args->len_ptr) != 0) {
			bpf_map_delete_elem(&active_calls, &pid_tgid);
			return 0;
		}
		if (actual == 0) {
			bpf_map_delete_elem(&active_calls, &pid_tgid);
			return 0;
		}
		total_len = actual > 0x7fffffffULL ? 0x7fffffffU : (u32)actual;
	} else {
		if (rc <= 0) {
			bpf_map_delete_elem(&active_calls, &pid_tgid);
			return 0;
		}
		total_len = (u32)rc;
	}

	u32 pid = (u32)(pid_tgid >> 32);
	u32 tid = (u32)pid_tgid;
	u32 ppid = lookup_ppid(pid);
	u64 ts_ns = bpf_ktime_get_ns();
	u8 truncated = total_len > MAX_CALL_BYTES ? 1 : 0;
	u32 capped_total = truncated ? MAX_CALL_BYTES : total_len;
	u64 base_ptr = args->buf_ptr;
	u64 conn_id = args->ssl_ptr;

	bpf_map_delete_elem(&active_calls, &pid_tgid);

	u32 offset = 0;
	for (u8 i = 0; i < MAX_CHUNKS; i++) {
		if (offset >= capped_total) {
			break;
		}
		u32 remaining = capped_total - offset;
		u32 chunk_len = remaining > MAX_CHUNK_SIZE ? MAX_CHUNK_SIZE : remaining;

		struct tls_data_event *ev = bpf_ringbuf_reserve(&rb, sizeof(*ev), 0);
		if (!ev) {
			break;
		}
		ev->type      = EVENT_TLS_DATA;
		ev->dir       = dir;
		ev->truncated = truncated;
		ev->chunk_idx = i;
		ev->pid       = pid;
		ev->ppid      = ppid;
		ev->tid       = tid;
		ev->len       = chunk_len;
		ev->total_len = total_len;
		ev->ts_ns     = ts_ns;
		ev->conn_id   = conn_id;
		bpf_get_current_comm(&ev->comm, sizeof(ev->comm));

		if (bpf_probe_read_user(ev->data, chunk_len & (MAX_CHUNK_SIZE - 1) ? chunk_len : MAX_CHUNK_SIZE,
					(const void *)(base_ptr + offset)) != 0) {
			bpf_ringbuf_discard(ev, 0);
			break;
		}
		bpf_ringbuf_submit(ev, 0);
		offset += chunk_len;
	}

	return 0;
}

SEC("uprobe/SSL_write")
int BPF_UPROBE(uprobe_ssl_write)
{
	return enter_ssl_rw(ctx, TLS_DIR_WRITE, 0);
}

SEC("uretprobe/SSL_write")
int BPF_URETPROBE(uretprobe_ssl_write)
{
	return exit_ssl_rw(ctx, TLS_DIR_WRITE);
}

SEC("uprobe/SSL_write_ex")
int BPF_UPROBE(uprobe_ssl_write_ex)
{
	return enter_ssl_rw(ctx, TLS_DIR_WRITE, 1);
}

SEC("uretprobe/SSL_write_ex")
int BPF_URETPROBE(uretprobe_ssl_write_ex)
{
	return exit_ssl_rw(ctx, TLS_DIR_WRITE);
}

SEC("uprobe/SSL_read")
int BPF_UPROBE(uprobe_ssl_read)
{
	return enter_ssl_rw(ctx, TLS_DIR_READ, 0);
}

SEC("uretprobe/SSL_read")
int BPF_URETPROBE(uretprobe_ssl_read)
{
	return exit_ssl_rw(ctx, TLS_DIR_READ);
}

SEC("uprobe/SSL_read_ex")
int BPF_UPROBE(uprobe_ssl_read_ex)
{
	return enter_ssl_rw(ctx, TLS_DIR_READ, 1);
}

SEC("uretprobe/SSL_read_ex")
int BPF_URETPROBE(uretprobe_ssl_read_ex)
{
	return exit_ssl_rw(ctx, TLS_DIR_READ);
}

SEC("tracepoint/sched/sched_process_fork")
int tp_sched_process_fork(struct trace_event_raw_sched_process_fork *ctx)
{
	u32 parent_pid = (u32)ctx->parent_pid;
	u32 child_pid  = (u32)ctx->child_pid;
	u64 ts_ns      = bpf_ktime_get_ns();

	struct proc_info info = {};
	info.ppid     = parent_pid;
	info.start_ns = ts_ns;
	bpf_probe_read_kernel_str(info.comm, sizeof(info.comm), ctx->child_comm);
	bpf_map_update_elem(&proc_map, &child_pid, &info, BPF_ANY);

	struct proc_event *ev = bpf_ringbuf_reserve(&rb, sizeof(*ev), 0);
	if (ev) {
		ev->type  = EVENT_PROC_FORK;
		ev->pid   = child_pid;
		ev->ppid  = parent_pid;
		ev->ts_ns = ts_ns;
		__builtin_memcpy(ev->comm, info.comm, sizeof(ev->comm));
		bpf_ringbuf_submit(ev, 0);
	}
	return 0;
}

SEC("tracepoint/sched/sched_process_exec")
int tp_sched_process_exec(struct trace_event_raw_sched_process_exec *ctx)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	u32 pid      = (u32)(pid_tgid >> 32);
	u32 ppid     = lookup_ppid(pid);
	u64 ts_ns    = bpf_ktime_get_ns();

	struct proc_info info = {};
	info.ppid     = ppid;
	info.start_ns = ts_ns;
	bpf_get_current_comm(&info.comm, sizeof(info.comm));
	bpf_map_update_elem(&proc_map, &pid, &info, BPF_ANY);

	struct proc_event *ev = bpf_ringbuf_reserve(&rb, sizeof(*ev), 0);
	if (ev) {
		ev->type  = EVENT_PROC_EXEC;
		ev->pid   = pid;
		ev->ppid  = ppid;
		ev->ts_ns = ts_ns;
		__builtin_memcpy(ev->comm, info.comm, sizeof(ev->comm));
		bpf_ringbuf_submit(ev, 0);
	}
	return 0;
}

SEC("tracepoint/sched/sched_process_exit")
int tp_sched_process_exit(struct trace_event_raw_sched_process_exit *ctx)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	u32 pid      = (u32)(pid_tgid >> 32);
	u32 tid      = (u32)pid_tgid;

	// Only clean up when the thread-group leader exits.
	if (pid != tid) {
		return 0;
	}

	u32 ppid = lookup_ppid(pid);
	bpf_map_delete_elem(&proc_map, &pid);

	struct proc_event *ev = bpf_ringbuf_reserve(&rb, sizeof(*ev), 0);
	if (ev) {
		ev->type  = EVENT_PROC_EXIT;
		ev->pid   = pid;
		ev->ppid  = ppid;
		ev->ts_ns = bpf_ktime_get_ns();
		bpf_get_current_comm(&ev->comm, sizeof(ev->comm));
		bpf_ringbuf_submit(ev, 0);
	}
	return 0;
}
