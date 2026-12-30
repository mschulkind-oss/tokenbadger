/*
 * Host-compiled C regression test that directly includes and executes
 * pack/yeet-tap/bpf/loopback_tap.bpf.c against tests/bpf_stubs/:
 * - Drives probe_tcp_recvmsg_enter / probe_tcp_recvmsg_exit and capture_read_args
 * - Verifies multi-segment ITER_IOVEC reads bound each emit_tls_chunks call to
 *   its segment's iov_len (preventing out-of-bounds reads past iov[0])
 * - Verifies >MAX_READ_IOVS segments cap at MAX_READ_IOVS
 * - Verifies ITER_UBUF single-buffer reads, rc <= 0 cleanup, and invalid iterators
 */
#include <assert.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "vmlinux.h"
#include "loopback_tap.bpf.c"

#define MAX_EVENTS 64

struct recorded_event {
	struct tls_data_event hdr;
	u8 payload[MAX_CHUNK_SIZE];
};

static struct recorded_event g_submitted[MAX_EVENTS];
static int g_submitted_count = 0;
static u64 g_stats[16];
static u64 g_fake_ts_ns = 987654321000ULL;
static u64 g_fake_pid_tgid = ((u64)5150 << 32) | 5151;
static u8 g_port_present = 1;
static u16 g_tracked_port = 8216;

static struct tcp_read_args g_active_read;
static u64 g_active_read_key = 0;
static bool g_active_read_present = false;

static struct task_struct g_parent = { .tgid = 100, .comm = "pi" };
static struct task_struct g_task = { .tgid = 5150, .comm = "node" };

struct pending_alloc {
	u64 size;
	u8 *buf;
};
static struct pending_alloc g_pending;

static void reset_harness(void)
{
	memset(g_submitted, 0, sizeof(g_submitted));
	g_submitted_count = 0;
	memset(g_stats, 0, sizeof(g_stats));
	memset(&g_active_read, 0, sizeof(g_active_read));
	g_active_read_key = 0;
	g_active_read_present = false;
	if (g_pending.buf) {
		free(g_pending.buf);
		g_pending.buf = NULL;
	}
	g_pending.size = 0;
	g_parent.group_leader = &g_parent;
	g_task.group_leader = &g_task;
	g_task.real_parent = &g_parent;
}

void *bpf_ringbuf_reserve(void *ringbuf, u64 size, u64 flags)
{
	(void)ringbuf;
	(void)flags;
	g_pending.size = size;
	g_pending.buf = (u8 *)malloc((size_t)size);
	assert(g_pending.buf != NULL);
	memset(g_pending.buf, 0xA5, (size_t)size);
	return g_pending.buf;
}

void bpf_ringbuf_submit(void *data, u64 flags)
{
	(void)flags;
	assert(data == g_pending.buf);
	assert(g_submitted_count < MAX_EVENTS);
	struct recorded_event *slot = &g_submitted[g_submitted_count++];
	memcpy(&slot->hdr, g_pending.buf, sizeof(struct tls_data_event));
	assert(slot->hdr.len <= MAX_CHUNK_SIZE);
	memcpy(slot->payload, g_pending.buf + sizeof(struct tls_data_event), slot->hdr.len);
	free(g_pending.buf);
	g_pending.buf = NULL;
	g_pending.size = 0;
}

void bpf_ringbuf_discard(void *data, u64 flags)
{
	(void)flags;
	assert(data == g_pending.buf);
	free(g_pending.buf);
	g_pending.buf = NULL;
	g_pending.size = 0;
}

long bpf_probe_read_user(void *dst, u32 size, const void *unsafe_ptr)
{
	memcpy(dst, unsafe_ptr, size);
	return 0;
}

long bpf_probe_read_kernel(void *dst, u32 size, const void *unsafe_ptr)
{
	memcpy(dst, unsafe_ptr, size);
	return 0;
}

void *bpf_map_lookup_elem(void *map, const void *key)
{
	if (map == &tls_stats) {
		u32 k = *(const u32 *)key;
		assert(k < 16);
		return &g_stats[k];
	}
	if (map == &loopback_ports) {
		u16 port = *(const u16 *)key;
		return (port == g_tracked_port) ? &g_port_present : NULL;
	}
	if (map == &active_tcp_reads) {
		u64 k = *(const u64 *)key;
		if (g_active_read_present && g_active_read_key == k) {
			return &g_active_read;
		}
		return NULL;
	}
	return NULL;
}

long bpf_map_update_elem(void *map, const void *key, const void *value, u64 flags)
{
	(void)flags;
	if (map == &tls_stats) {
		u32 k = *(const u32 *)key;
		assert(k < 16);
		g_stats[k] = *(const u64 *)value;
		return 0;
	}
	if (map == &active_tcp_reads) {
		g_active_read_key = *(const u64 *)key;
		g_active_read = *(const struct tcp_read_args *)value;
		g_active_read_present = true;
		return 0;
	}
	return 0;
}

long bpf_map_delete_elem(void *map, const void *key)
{
	if (map == &active_tcp_reads) {
		u64 k = *(const u64 *)key;
		if (g_active_read_present && g_active_read_key == k) {
			g_active_read_present = false;
			g_active_read_key = 0;
		}
	}
	return 0;
}

u64 bpf_get_current_pid_tgid(void) { return g_fake_pid_tgid; }
u64 bpf_ktime_get_ns(void) { return g_fake_ts_ns; }
u64 bpf_get_current_task(void) { return (u64)(uintptr_t)&g_task; }

long bpf_get_current_comm(void *buf, u32 size_of_buf)
{
	memset(buf, 0, size_of_buf);
	strncpy((char *)buf, g_task.comm, size_of_buf - 1);
	return 0;
}

static struct sock make_loopback_sock(u16 host_port)
{
	struct sock sk;
	memset(&sk, 0, sizeof(sk));
	sk.__sk_common.skc_family = AF_INET;
	sk.__sk_common.skc_dport = bpf_htons(host_port);
	sk.__sk_common.skc_daddr = bpf_htonl(0x7f000001U); /* 127.0.0.1 */
	return sk;
}

static void test_multi_segment_iter_iovec(void)
{
	reset_harness();
	struct sock sk = make_loopback_sock(g_tracked_port);

	/* Distinct non-contiguous buffers so reading past seg0 would read garbage/poison. */
	u8 buf0[32];
	u8 buf1[32];
	u8 buf2[32];
	memset(buf0, 0xCC, sizeof(buf0));
	memset(buf1, 0xCC, sizeof(buf1));
	memset(buf2, 0xCC, sizeof(buf2));
	memcpy(buf0, "HTTP/1.1 2", 10);
	memcpy(buf1, "00 OK\r\nContent-Type:", 20);
	memcpy(buf2, " text/plain\r\n\r\n", 15);

	struct iovec iovs[3] = {
		{ .iov_base = buf0, .iov_len = 10 },
		{ .iov_base = buf1, .iov_len = 20 },
		{ .iov_base = buf2, .iov_len = 15 },
	};
	struct msghdr msg;
	memset(&msg, 0, sizeof(msg));
	msg.msg_iter.iter_type = ITER_IOVEC;
	msg.msg_iter.__iov = iovs;
	msg.msg_iter.nr_segs = 3;

	struct pt_regs enter_regs = { 0 };
	assert(probe_tcp_recvmsg_enter(&enter_regs, &sk, &msg) == 0);
	assert(g_active_read_present);
	assert(g_active_read.nr_segs == 3);
	assert(g_active_read.segs[0].len == 10);
	assert(g_active_read.segs[1].len == 20);
	assert(g_active_read.segs[2].len == 15);

	/* Return 35 bytes: 10 from seg0 + 20 from seg1 + 5 from seg2. */
	struct pt_regs exit_regs = { .ax = 35 };
	assert(probe_tcp_recvmsg_exit(&exit_regs) == 0);
	assert(!g_active_read_present);
	assert(g_submitted_count == 3);

	assert(g_submitted[0].hdr.dir == TLS_DIR_READ);
	assert(g_submitted[0].hdr.len == 10);
	assert(memcmp(g_submitted[0].payload, "HTTP/1.1 2", 10) == 0);

	assert(g_submitted[1].hdr.dir == TLS_DIR_READ);
	assert(g_submitted[1].hdr.len == 20);
	assert(memcmp(g_submitted[1].payload, "00 OK\r\nContent-Type:", 20) == 0);

	assert(g_submitted[2].hdr.dir == TLS_DIR_READ);
	assert(g_submitted[2].hdr.len == 5);
	assert(memcmp(g_submitted[2].payload, " text", 5) == 0);
}

static void test_iovec_caps_at_max_read_iovs(void)
{
	reset_harness();
	struct sock sk = make_loopback_sock(g_tracked_port);
	u8 segs[5][8];
	struct iovec iovs[5];
	for (int i = 0; i < 5; i++) {
		memset(segs[i], 'A' + i, 8);
		iovs[i].iov_base = segs[i];
		iovs[i].iov_len = 8;
	}
	struct msghdr msg;
	memset(&msg, 0, sizeof(msg));
	msg.msg_iter.iter_type = ITER_IOVEC;
	msg.msg_iter.__iov = iovs;
	msg.msg_iter.nr_segs = 5;

	struct pt_regs enter_regs = { 0 };
	assert(probe_tcp_recvmsg_enter(&enter_regs, &sk, &msg) == 0);
	assert(g_active_read.nr_segs == MAX_READ_IOVS);

	struct pt_regs exit_regs = { .ax = 40 };
	assert(probe_tcp_recvmsg_exit(&exit_regs) == 0);
	assert(g_submitted_count == MAX_READ_IOVS);
	for (int i = 0; i < MAX_READ_IOVS; i++) {
		assert(g_submitted[i].hdr.len == 8);
		assert(memcmp(g_submitted[i].payload, segs[i], 8) == 0);
	}
}

static void test_iter_ubuf_and_edge_cases(void)
{
	reset_harness();
	struct sock sk = make_loopback_sock(g_tracked_port);
	u8 ubuf[24];
	memcpy(ubuf, "0123456789abcdefghijklmn", 24);

	struct msghdr msg;
	memset(&msg, 0, sizeof(msg));
	msg.msg_iter.iter_type = ITER_UBUF;
	msg.msg_iter.ubuf = ubuf;
	msg.msg_iter.count = 24;

	struct pt_regs enter_regs = { 0 };
	assert(probe_tcp_recvmsg_enter(&enter_regs, &sk, &msg) == 0);
	assert(g_active_read.nr_segs == 1);
	assert(g_active_read.segs[0].len == 24);

	struct pt_regs exit_regs = { .ax = 18 };
	assert(probe_tcp_recvmsg_exit(&exit_regs) == 0);
	assert(g_submitted_count == 1);
	assert(g_submitted[0].hdr.len == 18);
	assert(memcmp(g_submitted[0].payload, "0123456789abcdefgh", 18) == 0);

	/* rc <= 0 cleans up active_tcp_reads and emits nothing. */
	reset_harness();
	assert(probe_tcp_recvmsg_enter(&enter_regs, &sk, &msg) == 0);
	assert(g_active_read_present);
	struct pt_regs err_exit = { .ax = (u64)(s64)-11 };
	assert(probe_tcp_recvmsg_exit(&err_exit) == 0);
	assert(!g_active_read_present);
	assert(g_submitted_count == 0);

	/* capture_read_args rejects empty ITER_UBUF, empty ITER_IOVEC, and ITER_KVEC. */
	struct tcp_read_args out;
	msg.msg_iter.count = 0;
	assert(!capture_read_args(&sk, &msg, &out));

	msg.msg_iter.iter_type = ITER_IOVEC;
	msg.msg_iter.__iov = NULL;
	msg.msg_iter.nr_segs = 0;
	assert(!capture_read_args(&sk, &msg, &out));

	msg.msg_iter.iter_type = ITER_KVEC;
	assert(!capture_read_args(&sk, &msg, &out));
}

int main(void)
{
	test_multi_segment_iter_iovec();
	test_iovec_caps_at_max_read_iovs();
	test_iter_ubuf_and_edge_cases();
	printf("loopback_recvmsg_test: all assertions passed\n");
	return 0;
}
