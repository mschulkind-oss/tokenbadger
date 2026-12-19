// SPDX-License-Identifier: MIT
// Rustls Writer::write & Reader::read uprobes for TokenBadger pack/yeet-tap.
// Kept in a separate object so OpenSSL/BoringSSL targets without rustls symbols attach cleanly.

#include "tls_common.h"

#if defined(bpf_target_x86)
#define PT_REGS_RC2(x) (__PT_REGS_CAST(x)->dx)
#elif defined(bpf_target_arm64)
#define PT_REGS_RC2(x) (__PT_REGS_CAST(x)->regs[1])
#else
#define PT_REGS_RC2(x) 0
#endif

static __always_inline int enter_rustls_rw(struct pt_regs *ctx, u8 dir)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	struct ssl_call_args args = {};

	u64 self_ptr = (u64)PT_REGS_PARM1(ctx);
	u64 conn_ptr = 0;
	if (self_ptr &&
	    bpf_probe_read_user(&conn_ptr, sizeof(conn_ptr), (const void *)self_ptr) == 0 &&
	    conn_ptr != 0) {
		args.ssl_ptr = conn_ptr;
	} else {
		args.ssl_ptr = self_ptr;
	}

	args.buf_ptr  = (u64)PT_REGS_PARM2(ctx);
	args.orig_len = (u32)PT_REGS_PARM3(ctx);
	args.len_ptr  = 0;
	args.is_ex    = 0;
	args.dir      = dir;

	if (!args.buf_ptr) {
		return 0;
	}
	void *active_map = dir == TLS_DIR_READ ? (void *)&active_reads : (void *)&active_writes;
	bpf_map_update_elem(active_map, &pid_tgid, &args, BPF_ANY);
	return 0;
}

static __always_inline int exit_rustls_rw(struct pt_regs *ctx, u8 dir)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	void *active_map = dir == TLS_DIR_READ ? (void *)&active_reads : (void *)&active_writes;
	struct ssl_call_args *args = bpf_map_lookup_elem(active_map, &pid_tgid);
	if (!args) {
		return 0;
	}

	// std::io::Result<usize> is returned as (discriminant, usize) in (ax, dx) / (x0, x1):
	// discriminant == 0 indicates Ok(actual_bytes).
	u64 discriminant = (u64)PT_REGS_RC(ctx);
	u64 actual = (u64)PT_REGS_RC2(ctx);
	u64 base_ptr = args->buf_ptr;
	u64 conn_id = args->ssl_ptr;
	u32 orig_len = args->orig_len;
	bpf_map_delete_elem(active_map, &pid_tgid);

	if (discriminant != 0 || actual == 0) {
		return 0;
	}

	u32 total_len = actual > 0x7fffffffULL ? 0x7fffffffU : (u32)actual;
	if (orig_len > 0 && total_len > orig_len) {
		total_len = orig_len;
	}

	emit_tls_chunks(conn_id, base_ptr, total_len, dir);
	return 0;
}

SEC("uprobe")
int BPF_UPROBE(uprobe_rustls_write)
{
	return enter_rustls_rw(ctx, TLS_DIR_WRITE);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_rustls_write)
{
	return exit_rustls_rw(ctx, TLS_DIR_WRITE);
}

SEC("uprobe")
int BPF_UPROBE(uprobe_rustls_read)
{
	return enter_rustls_rw(ctx, TLS_DIR_READ);
}

SEC("uretprobe")
int BPF_URETPROBE(uretprobe_rustls_read)
{
	return exit_rustls_rw(ctx, TLS_DIR_READ);
}
