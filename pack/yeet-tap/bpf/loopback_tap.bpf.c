// SPDX-License-Identifier: MIT
// Plaintext loopback TCP tap for local LLM provider bridges (e.g. yolo-jaild on 127.0.0.1:8216).
// Runs in the requesting process's context so pid/ppid/comm preserve agent attribution.
// Emits the same struct tls_data_event on tls_rb as the SSL uprobe taps.

#include "tls_common.h"
#include <bpf/bpf_endian.h>

#define AF_INET  2
#define AF_INET6 10

// Destination ports on loopback (host byte order) to observe.
// Seeded from JS before traffic arrives; empty map emits nothing.
struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 64);
	__type(key, u16);
	__type(value, u8);
} loopback_ports SEC(".maps");

#define MAX_RECV_IOVS 4

struct tcp_read_args {
	u64 sk;
	u8  nr_segs;
	u8  _pad[7];
	u64 bases[MAX_RECV_IOVS];
	u32 lens[MAX_RECV_IOVS];
};

struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, struct tcp_read_args);
} active_tcp_reads SEC(".maps");

// CO-RE flavor for kernels < 6.4 where struct iov_iter used `iov` instead of `__iov`.
struct iov_iter___old {
	const struct iovec *iov;
};

static __always_inline const struct iovec *iter_iov(struct iov_iter *it)
{
	if (bpf_core_field_exists(struct iov_iter___old, iov)) {
		return BPF_CORE_READ((struct iov_iter___old *)it, iov);
	}
	return BPF_CORE_READ(it, __iov);
}

static __always_inline struct iov_iter *msg_iter(struct msghdr *msg)
{
	return (void *)msg + bpf_core_field_offset(struct msghdr, msg_iter);
}

static __always_inline bool capture_recv_iovs(struct msghdr *msg, struct tcp_read_args *a)
{
	struct iov_iter *it = msg_iter(msg);
	u8 type = BPF_CORE_READ(it, iter_type);

	if (type == bpf_core_enum_value(enum iter_type, ITER_UBUF)) {
		u64 base = (u64)BPF_CORE_READ(it, ubuf);
		u32 len  = (u32)BPF_CORE_READ(it, count);
		if (!base || len == 0) {
			return false;
		}
		a->nr_segs  = 1;
		a->bases[0] = base;
		a->lens[0]  = len;
		return true;
	}
	if (type != bpf_core_enum_value(enum iter_type, ITER_IOVEC)) {
		return false;
	}

	const struct iovec *iov = iter_iov(it);
	u64 nr = BPF_CORE_READ(it, nr_segs);
	if (nr == 0) {
		return false;
	}
	u8 saved = 0;
#pragma unroll
	for (int i = 0; i < MAX_RECV_IOVS; i++) {
		if ((u64)i >= nr) {
			break;
		}
		struct iovec v = {};
		if (bpf_probe_read_kernel(&v, sizeof(v), &iov[i]) != 0) {
			break;
		}
		a->bases[i] = (u64)v.iov_base;
		a->lens[i]  = (u32)v.iov_len;
		saved++;
	}
	a->nr_segs = saved;
	return saved > 0;
}

static __always_inline bool is_loopback_bridge(struct sock *sk)
{
	if (!sk) {
		return false;
	}
	u16 rport = bpf_ntohs(BPF_CORE_READ(sk, __sk_common.skc_dport));
	if (!bpf_map_lookup_elem(&loopback_ports, &rport)) {
		return false;
	}

	u16 family = BPF_CORE_READ(sk, __sk_common.skc_family);
	if (family == AF_INET) {
		u32 daddr = BPF_CORE_READ(sk, __sk_common.skc_daddr);
		// Network byte order: 127.x.x.x has 0x7f in the lowest byte on little-endian.
		return (bpf_ntohl(daddr) >> 24) == 127;
	}
	if (family == AF_INET6) {
		u8 addr[16] = {};
		BPF_CORE_READ_INTO(&addr, sk, __sk_common.skc_v6_daddr.in6_u.u6_addr8);
		// ::1
		if (addr[15] != 1) {
			return false;
		}
#pragma unroll
		for (int i = 0; i < 15; i++) {
			if (addr[i] != 0) {
				return false;
			}
		}
		return true;
	}
	return false;
}

SEC("kprobe/tcp_sendmsg")
int BPF_KPROBE(probe_tcp_sendmsg, struct sock *sk, struct msghdr *msg, u64 size)
{
	if ((long)size <= 0 || !is_loopback_bridge(sk)) {
		return 0;
	}

	struct iov_iter *it = msg_iter(msg);
	u8 type = BPF_CORE_READ(it, iter_type);

	if (type == bpf_core_enum_value(enum iter_type, ITER_UBUF)) {
		u64 base = (u64)BPF_CORE_READ(it, ubuf);
		u32 len  = (u32)BPF_CORE_READ(it, count);
		emit_tls_chunks((u64)sk, base, len, TLS_DIR_WRITE);
		return 0;
	}
	if (type != bpf_core_enum_value(enum iter_type, ITER_IOVEC)) {
		return 0;
	}

	const struct iovec *iov = iter_iov(it);
	u64 nr = BPF_CORE_READ(it, nr_segs);
#pragma unroll
	for (int i = 0; i < 8; i++) {
		if ((u64)i >= nr) {
			break;
		}
		struct iovec v = {};
		if (bpf_probe_read_kernel(&v, sizeof(v), &iov[i]) != 0) {
			break;
		}
		if (v.iov_len > 0) {
			emit_tls_chunks((u64)sk, (u64)v.iov_base, (u32)v.iov_len, TLS_DIR_WRITE);
		}
	}
	return 0;
}

SEC("kprobe/tcp_recvmsg")
int BPF_KPROBE(probe_tcp_recvmsg_enter, struct sock *sk, struct msghdr *msg)
{
	if (!is_loopback_bridge(sk)) {
		return 0;
	}
	struct tcp_read_args a = {};
	a.sk = (u64)sk;
	if (!capture_recv_iovs(msg, &a)) {
		return 0;
	}
	u64 pid_tgid = bpf_get_current_pid_tgid();
	bpf_map_update_elem(&active_tcp_reads, &pid_tgid, &a, BPF_ANY);
	return 0;
}

SEC("kretprobe/tcp_recvmsg")
int BPF_KRETPROBE(probe_tcp_recvmsg_exit)
{
	u64 pid_tgid = bpf_get_current_pid_tgid();
	struct tcp_read_args *ap = bpf_map_lookup_elem(&active_tcp_reads, &pid_tgid);
	if (!ap) {
		return 0;
	}
	struct tcp_read_args a = *ap;
	bpf_map_delete_elem(&active_tcp_reads, &pid_tgid);

	s32 rc = (s32)PT_REGS_RC(ctx);
	if (rc <= 0) {
		return 0;
	}
	u32 remaining = (u32)rc;
#pragma unroll
	for (int i = 0; i < MAX_RECV_IOVS; i++) {
		if (i >= a.nr_segs || remaining == 0) {
			break;
		}
		u32 take = a.lens[i] < remaining ? a.lens[i] : remaining;
		if (take > 0 && a.bases[i]) {
			emit_tls_chunks(a.sk, a.bases[i], take, TLS_DIR_READ);
		}
		remaining -= take;
	}
	return 0;
}
