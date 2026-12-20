/* Minimal userspace stub of vmlinux.h for testing pack/yeet-tap/bpf/tls_common.h */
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

#define BPF_MAP_TYPE_HASH    1
#define BPF_MAP_TYPE_RINGBUF 27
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

#endif
