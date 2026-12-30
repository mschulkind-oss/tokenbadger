/* Minimal userspace stub of <bpf/bpf_helpers.h> for testing bpf programs */
#ifndef TB_TEST_BPF_HELPERS_H
#define TB_TEST_BPF_HELPERS_H

#include <stddef.h>
#include <stdint.h>

#ifndef __always_inline
#define __always_inline inline __attribute__((always_inline))
#endif

#define SEC(name)
#define __uint(name, val) int (*name)[val]
#define __type(name, val) typeof(val) *name

void *bpf_ringbuf_reserve(void *ringbuf, u64 size, u64 flags);
void  bpf_ringbuf_submit(void *data, u64 flags);
void  bpf_ringbuf_discard(void *data, u64 flags);
long  bpf_probe_read_user(void *dst, u32 size, const void *unsafe_ptr);
long  bpf_probe_read_kernel(void *dst, u32 size, const void *unsafe_ptr);
void *bpf_map_lookup_elem(void *map, const void *key);
long  bpf_map_update_elem(void *map, const void *key, const void *value, u64 flags);
long  bpf_map_delete_elem(void *map, const void *key);
u64   bpf_get_current_pid_tgid(void);
u64   bpf_ktime_get_ns(void);
u64   bpf_get_current_task(void);
long  bpf_get_current_comm(void *buf, u32 size_of_buf);

#endif
