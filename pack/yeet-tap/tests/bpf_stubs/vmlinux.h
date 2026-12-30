/* Minimal userspace stub of vmlinux.h for testing pack/yeet-tap/bpf programs */
#ifndef TB_TEST_VMLINUX_H
#define TB_TEST_VMLINUX_H
#define __VMLINUX_H__

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>

typedef uint8_t  u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int32_t  s32;
typedef int64_t  s64;

#define BPF_MAP_TYPE_HASH     1
#define BPF_MAP_TYPE_LRU_HASH 9
#define BPF_MAP_TYPE_RINGBUF  27
#define BPF_ANY              0
#define BPF_NOEXIST          1

struct pt_regs {
	u64 di, si, dx, cx, ax;
};

struct task_struct {
	u32 tgid;
	char comm[16];
	struct task_struct *group_leader;
	struct task_struct *real_parent;
};

enum iter_type {
	ITER_IOVEC = 0,
	ITER_KVEC  = 1,
	ITER_BVEC  = 2,
	ITER_XARRAY = 4,
	ITER_UBUF  = 5,
};

struct iovec {
	void  *iov_base;
	size_t iov_len;
};

struct iov_iter {
	u8 iter_type;
	const struct iovec *__iov;
	void *ubuf;
	u64 count;
	u64 nr_segs;
};

struct msghdr {
	struct iov_iter msg_iter;
};

struct sock_common {
	u16 skc_family;
	u16 skc_dport;
	u32 skc_daddr;
	struct {
		union {
			u8 u6_addr8[16];
		} in6_u;
	} skc_v6_daddr;
};

struct sock {
	struct sock_common __sk_common;
};

#endif
