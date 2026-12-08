// SPDX-License-Identifier: MIT
// Process-tree tracepoint observer for TokenBadger pack/yeet-tap.
// Emits fork/exec/exit events on proc_rb so userspace can attribute child processes
// (e.g. curl/node/python) back to their parent coding-agent process.

#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_core_read.h>

char LICENSE[] SEC("license") = "Dual MIT/GPL";

#define TASK_COMM_LEN 16

enum proc_event_type {
	EVENT_PROC_FORK = 2,
	EVENT_PROC_EXEC = 3,
	EVENT_PROC_EXIT = 4,
};

struct proc_event {
	u8  type;
	u8  _pad[3];
	u32 pid;
	u32 ppid;
	u64 ts_ns;
	char comm[TASK_COMM_LEN];
};

// Keep struct proc_event in object BTF so yeet's btf_struct decoder finds it.
const struct proc_event *unused_proc_event __attribute__((unused));

struct {
	__uint(type, BPF_MAP_TYPE_RINGBUF);
	__uint(max_entries, 512 * 1024);
} proc_rb SEC(".maps");

static __always_inline u32 current_ppid(void)
{
	struct task_struct *task = (struct task_struct *)bpf_get_current_task();
	if (!task) {
		return 0;
	}
	return BPF_CORE_READ(task, real_parent, tgid);
}

SEC("tracepoint/sched/sched_process_fork")
int tp_sched_process_fork(struct trace_event_raw_sched_process_fork *ctx)
{
	struct proc_event *ev = bpf_ringbuf_reserve(&proc_rb, sizeof(*ev), 0);
	if (!ev) {
		return 0;
	}
	ev->type  = EVENT_PROC_FORK;
	ev->pid   = (u32)ctx->child_pid;
	ev->ppid  = (u32)ctx->parent_pid;
	ev->ts_ns = bpf_ktime_get_ns();
	bpf_probe_read_kernel_str(ev->comm, sizeof(ev->comm), ctx->child_comm);
	bpf_ringbuf_submit(ev, 0);
	return 0;
}

SEC("tracepoint/sched/sched_process_exec")
int tp_sched_process_exec(struct trace_event_raw_sched_process_exec *ctx)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	u32 pid      = (u32)(pid_tgid >> 32);

	struct proc_event *ev = bpf_ringbuf_reserve(&proc_rb, sizeof(*ev), 0);
	if (!ev) {
		return 0;
	}
	ev->type  = EVENT_PROC_EXEC;
	ev->pid   = pid;
	ev->ppid  = current_ppid();
	ev->ts_ns = bpf_ktime_get_ns();
	bpf_get_current_comm(&ev->comm, sizeof(ev->comm));
	bpf_ringbuf_submit(ev, 0);
	return 0;
}

SEC("tracepoint/sched/sched_process_exit")
int tp_sched_process_exit(struct trace_event_raw_sched_process_exit *ctx)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	u32 pid      = (u32)(pid_tgid >> 32);
	u32 tid      = (u32)pid_tgid;

	// Only report when the thread-group leader exits.
	if (pid != tid) {
		return 0;
	}

	struct proc_event *ev = bpf_ringbuf_reserve(&proc_rb, sizeof(*ev), 0);
	if (!ev) {
		return 0;
	}
	ev->type  = EVENT_PROC_EXIT;
	ev->pid   = pid;
	ev->ppid  = current_ppid();
	ev->ts_ns = bpf_ktime_get_ns();
	bpf_get_current_comm(&ev->comm, sizeof(ev->comm));
	bpf_ringbuf_submit(ev, 0);
	return 0;
}
