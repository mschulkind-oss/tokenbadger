// SPDX-License-Identifier: Dual BSD/GPL
#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_tracing.h>
#include <bpf/bpf_core_read.h>

#include "tls_common.h"

struct gotls_call_key {
	u32 pid;
	u32 _pad;
	u64 g_ptr;
};

struct gotls_read_args {
	u64 conn_ptr;
	u64 buf_ptr;
};

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 16384);
	__type(key, struct gotls_call_key);
	__type(value, struct gotls_read_args);
} gotls_active_calls SEC(".maps");

static __always_inline u64 go_g_ptr(const struct pt_regs *ctx)
{
#if defined(__TARGET_ARCH_x86)
	return ctx->r14;
#elif defined(__TARGET_ARCH_arm64)
	return ctx->regs[28];
#else
	return 0;
#endif
}

static __always_inline u64 go_arg0(const struct pt_regs *ctx)
{
#if defined(__TARGET_ARCH_x86)
	return ctx->ax;
#elif defined(__TARGET_ARCH_arm64)
	return ctx->regs[0];
#else
	return 0;
#endif
}

static __always_inline u64 go_arg1(const struct pt_regs *ctx)
{
#if defined(__TARGET_ARCH_x86)
	return ctx->bx;
#elif defined(__TARGET_ARCH_arm64)
	return ctx->regs[1];
#else
	return 0;
#endif
}

static __always_inline u64 go_arg2(const struct pt_regs *ctx)
{
#if defined(__TARGET_ARCH_x86)
	return ctx->cx;
#elif defined(__TARGET_ARCH_arm64)
	return ctx->regs[2];
#else
	return 0;
#endif
}

static __always_inline s64 go_ret0(const struct pt_regs *ctx)
{
#if defined(__TARGET_ARCH_x86)
	return (s64)ctx->ax;
#elif defined(__TARGET_ARCH_arm64)
	return (s64)ctx->regs[0];
#else
	return 0;
#endif
}

SEC("uprobe")
int uprobe_gotls_write(struct pt_regs *ctx)
{
	u64 conn_ptr = go_arg0(ctx);
	u64 buf_ptr = go_arg1(ctx);
	s64 buf_len = (s64)go_arg2(ctx);
	if (buf_len <= 0 || !buf_ptr) {
		return 0;
	}
	emit_tls_chunks(conn_ptr, buf_ptr, (u32)buf_len, TLS_DIR_WRITE);
	return 0;
}

SEC("uprobe")
int uprobe_gotls_read_enter(struct pt_regs *ctx)
{
	u64 g_ptr = go_g_ptr(ctx);
	if (!g_ptr) {
		return 0;
	}
	struct gotls_call_key key = {
		.pid = (u32)(bpf_get_current_pid_tgid() >> 32),
		.g_ptr = g_ptr,
	};
	struct gotls_read_args args = {
		.conn_ptr = go_arg0(ctx),
		.buf_ptr = go_arg1(ctx),
	};
	bpf_map_update_elem(&gotls_active_calls, &key, &args, BPF_ANY);
	return 0;
}

static __always_inline int gotls_read_ret_impl(struct pt_regs *ctx)
{
	u64 g_ptr = go_g_ptr(ctx);
	if (!g_ptr) {
		return 0;
	}
	struct gotls_call_key key = {
		.pid = (u32)(bpf_get_current_pid_tgid() >> 32),
		.g_ptr = g_ptr,
	};
	struct gotls_read_args *args = bpf_map_lookup_elem(&gotls_active_calls, &key);
	if (!args) {
		return 0;
	}
	u64 conn_ptr = args->conn_ptr;
	u64 buf_ptr = args->buf_ptr;
	bpf_map_delete_elem(&gotls_active_calls, &key);

	s64 n = go_ret0(ctx);
	if (n <= 0 || !buf_ptr) {
		return 0;
	}
	emit_tls_chunks(conn_ptr, buf_ptr, (u32)n, TLS_DIR_READ);
	return 0;
}

#define DEFINE_GOTLS_READ_RET(N) \
	SEC("uprobe") \
	int uprobe_gotls_read_ret_##N(struct pt_regs *ctx) \
	{ \
		return gotls_read_ret_impl(ctx); \
	}

DEFINE_GOTLS_READ_RET(0)
DEFINE_GOTLS_READ_RET(1)
DEFINE_GOTLS_READ_RET(2)
DEFINE_GOTLS_READ_RET(3)
DEFINE_GOTLS_READ_RET(4)
DEFINE_GOTLS_READ_RET(5)
DEFINE_GOTLS_READ_RET(6)
DEFINE_GOTLS_READ_RET(7)
DEFINE_GOTLS_READ_RET(8)
DEFINE_GOTLS_READ_RET(9)
DEFINE_GOTLS_READ_RET(10)
DEFINE_GOTLS_READ_RET(11)
DEFINE_GOTLS_READ_RET(12)
DEFINE_GOTLS_READ_RET(13)
DEFINE_GOTLS_READ_RET(14)
DEFINE_GOTLS_READ_RET(15)
