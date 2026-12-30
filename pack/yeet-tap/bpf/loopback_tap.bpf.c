// SPDX-License-Identifier: MIT
// Plaintext loopback TCP tap for local LLM provider bridges (e.g. yolo-jaild on 127.0.0.1:8216).
// Runs in the requesting process's context so pid/ppid/comm preserve agent attribution.
// Emits the same struct tls_data_event on tls_rb as the SSL uprobe taps.

#include "tls_common.h"
#include <bpf/bpf_endian.h>

#define AF_INET  2
#define AF_INET6 10

// Destination ports on loopback (host byte order) to observe unconditionally.
struct {
	__uint(type, BPF_MAP_TYPE_HASH);
	__uint(max_entries, 64);
	__type(key, u16);
	__type(value, u8);
} loopback_ports SEC(".maps");

// Loopback sockets auto-detected as carrying HTTP/1.x LLM bridge traffic
// (e.g. ephemeral per-session bridges like YOLO_PI_COPILOT_BRIDGE_URL=http://127.0.0.1:<port>/provider/...).
// LRU eviction automatically cleans up closed sockets without needing a tcp_close kprobe.
struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
	__uint(max_entries, 16384);
	__type(key, u64);
	__type(value, u8);
} active_loopback_sks SEC(".maps");

#define MAX_READ_IOVS 4

struct tcp_read_seg {
	u64 base;
	u32 len;
	u32 _pad;
};

struct tcp_read_args {
	u64 sk;
	u32 nr_segs;
	u32 _pad;
	struct tcp_read_seg segs[MAX_READ_IOVS];
};

struct {
	__uint(type, BPF_MAP_TYPE_LRU_HASH);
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

static __always_inline bool capture_read_args(struct sock *sk, struct msghdr *msg, struct tcp_read_args *a)
{
	struct iov_iter *it = msg_iter(msg);
	u8 type = BPF_CORE_READ(it, iter_type);

	a->sk = (u64)sk;
	a->nr_segs = 0;

	if (type == bpf_core_enum_value(enum iter_type, ITER_UBUF)) {
		u64 base = (u64)BPF_CORE_READ(it, ubuf);
		u64 ulen = (u64)BPF_CORE_READ(it, count);
		if (!base || ulen == 0) {
			return false;
		}
		a->segs[0].base = base;
		a->segs[0].len  = ulen > 0xffffffffULL ? 0xffffffffU : (u32)ulen;
		a->nr_segs = 1;
		return true;
	}
	if (type != bpf_core_enum_value(enum iter_type, ITER_IOVEC)) {
		return false;
	}

	const struct iovec *iov = iter_iov(it);
	u64 nr = BPF_CORE_READ(it, nr_segs);
	if (!iov || nr == 0) {
		return false;
	}
#pragma unroll
	for (int i = 0; i < MAX_READ_IOVS; i++) {
		if ((u64)i >= nr) {
			break;
		}
		struct iovec v = {};
		if (bpf_probe_read_kernel(&v, sizeof(v), &iov[i]) != 0) {
			break;
		}
		u64 vlen = (u64)v.iov_len;
		a->segs[i].base = (u64)v.iov_base;
		a->segs[i].len  = vlen > 0xffffffffULL ? 0xffffffffU : (u32)vlen;
		a->nr_segs = (u32)(i + 1);
	}
	return a->nr_segs > 0;
}

static __always_inline bool is_loopback_addr(struct sock *sk)
{
	if (!sk) {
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

static __always_inline bool is_loopback_bridge(struct sock *sk)
{
	if (!is_loopback_addr(sk)) {
		return false;
	}
	u16 rport = bpf_ntohs(BPF_CORE_READ(sk, __sk_common.skc_dport));
	if (bpf_map_lookup_elem(&loopback_ports, &rport)) {
		return true;
	}
	u64 sk_key = (u64)sk;
	return bpf_map_lookup_elem(&active_loopback_sks, &sk_key) != NULL;
}

// Detect ephemeral loopback LLM bridge requests on their first POST line:
//   "POST /provider/" (e.g. YOLO_PI_COPILOT_BRIDGE_URL=http://127.0.0.1:<port>/provider/github-copilot/...)
// Intentionally narrow so local Go httptest mock servers (/v1/messages, /chat/completions) are not captured.
static __always_inline bool is_loopback_llm_post(u64 base, u32 len)
{
	if (!base || len < 15) {
		return false;
	}
	u8 p[16] = {};
	if (bpf_probe_read_user(p, 15, (const void *)base) != 0) {
		return false;
	}
	return p[0] == 'P' && p[1] == 'O' && p[2] == 'S' && p[3] == 'T' && p[4] == ' ' && p[5] == '/' &&
	       p[6] == 'p' && p[7] == 'r' && p[8] == 'o' && p[9] == 'v' &&
	       p[10] == 'i' && p[11] == 'd' && p[12] == 'e' && p[13] == 'r' && p[14] == '/';
}

SEC("kprobe/tcp_sendmsg")
int BPF_KPROBE(probe_tcp_sendmsg, struct sock *sk, struct msghdr *msg, u64 size)
{
	if ((long)size <= 0 || !is_loopback_addr(sk)) {
		return 0;
	}

	struct iov_iter *it = msg_iter(msg);
	u8 type = BPF_CORE_READ(it, iter_type);

	bool tracked = is_loopback_bridge(sk);
	if (type == bpf_core_enum_value(enum iter_type, ITER_UBUF)) {
		u64 base = (u64)BPF_CORE_READ(it, ubuf);
		u32 len  = (u32)BPF_CORE_READ(it, count);
		if (!tracked) {
			if (!is_loopback_llm_post(base, len)) {
				return 0;
			}
			u64 sk_key = (u64)sk;
			u8 one = 1;
			bpf_map_update_elem(&active_loopback_sks, &sk_key, &one, BPF_ANY);
		}
		emit_tls_chunks((u64)sk, base, len, TLS_DIR_WRITE);
		return 0;
	}
	if (type != bpf_core_enum_value(enum iter_type, ITER_IOVEC)) {
		return 0;
	}

	const struct iovec *iov = iter_iov(it);
	u64 nr = BPF_CORE_READ(it, nr_segs);
	if (nr == 0) {
		return 0;
	}
	if (!tracked) {
		struct iovec first = {};
		if (bpf_probe_read_kernel(&first, sizeof(first), &iov[0]) != 0 ||
		    !is_loopback_llm_post((u64)first.iov_base, (u32)first.iov_len)) {
			return 0;
		}
		u64 sk_key = (u64)sk;
		u8 one = 1;
		bpf_map_update_elem(&active_loopback_sks, &sk_key, &one, BPF_ANY);
	}
#pragma unroll
	for (int i = 0; i < 4; i++) {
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
	if (!capture_read_args(sk, msg, &a)) {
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
	struct tcp_read_args *a_ptr = bpf_map_lookup_elem(&active_tcp_reads, &pid_tgid);
	if (!a_ptr) {
		return 0;
	}
	struct tcp_read_args a = *a_ptr;
	bpf_map_delete_elem(&active_tcp_reads, &pid_tgid);

	s32 rc = (s32)PT_REGS_RC(ctx);
	if (rc <= 0) {
		return 0;
	}
	u32 rem = (u32)rc;
#pragma unroll
	for (int i = 0; i < MAX_READ_IOVS; i++) {
		if ((u32)i >= a.nr_segs || rem == 0) {
			break;
		}
		u64 base = a.segs[i].base;
		u32 seg_len = a.segs[i].len;
		if (!base || seg_len == 0) {
			continue;
		}
		u32 take = rem < seg_len ? rem : seg_len;
		emit_tls_chunks(a.sk, base, take, TLS_DIR_READ);
		rem -= take;
	}
	return 0;
}
