/*
 * Permanent host-compiled C regression test for pack/yeet-tap/bpf/tls_common.h:
 * - Verifies flexible-array struct tls_data_event layout (56-byte header, u8 data[])
 * - Verifies compile-time-constant bucket selection (256 / 1024 / 4096) across all
 *   cap boundaries: 1, 256, 257, 1024, 1025, 4096, 4097, 65536, 70000
 * - Verifies timestamp, truncation, chunk_idx, payload integrity, and failure stats
 *   (STAT_RB_FAIL_READ, STAT_RB_FAIL_WRITE, STAT_COPY_FAIL_READ, STAT_SUBMIT_*)
 */
#include <assert.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "vmlinux.h"
#include "tls_common.h"

#define MAX_EVENTS 64

struct recorded_event {
	u64 reserve_size;
	struct tls_data_event hdr;
	u8 payload[MAX_CHUNK_SIZE];
};

static struct recorded_event g_submitted[MAX_EVENTS];
static int g_submitted_count = 0;
static int g_discarded_count = 0;
static int g_fail_reserve_after = -1; /* -1 = never fail */
static int g_reserve_calls = 0;
static int g_fail_probe_read_after = -1; /* -1 = never fail */
static int g_probe_read_calls = 0;
static u64 g_stats[16];
static u64 g_fake_ts_ns = 123456789000ULL;
static u64 g_fake_pid_tgid = ((u64)4242 << 32) | 4243;

static struct task_struct g_parent = { .tgid = 100, .comm = "pi" };
static struct task_struct g_task = { .tgid = 4242, .comm = "node" };

struct pending_alloc {
	u64 size;
	u8 *buf;
};
static struct pending_alloc g_pending;

static void reset_harness(void)
{
	memset(g_submitted, 0, sizeof(g_submitted));
	g_submitted_count = 0;
	g_discarded_count = 0;
	g_fail_reserve_after = -1;
	g_reserve_calls = 0;
	g_fail_probe_read_after = -1;
	g_probe_read_calls = 0;
	memset(g_stats, 0, sizeof(g_stats));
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
	if (g_fail_reserve_after >= 0 && g_reserve_calls >= g_fail_reserve_after) {
		g_reserve_calls++;
		return NULL;
	}
	g_reserve_calls++;
	g_pending.size = size;
	g_pending.buf = (u8 *)malloc((size_t)size);
	assert(g_pending.buf != NULL);
	/* Fill with sentinel 0xA5 so uninitialized padding is detectable */
	memset(g_pending.buf, 0xA5, (size_t)size);
	return g_pending.buf;
}

void bpf_ringbuf_submit(void *data, u64 flags)
{
	(void)flags;
	assert(data == g_pending.buf);
	assert(g_submitted_count < MAX_EVENTS);
	struct recorded_event *slot = &g_submitted[g_submitted_count++];
	slot->reserve_size = g_pending.size;
	memcpy(&slot->hdr, g_pending.buf, sizeof(struct tls_data_event));
	size_t payload_cap = (size_t)(g_pending.size - sizeof(struct tls_data_event));
	assert(slot->hdr.len <= payload_cap);
	assert(payload_cap <= MAX_CHUNK_SIZE);
	memcpy(slot->payload, g_pending.buf + sizeof(struct tls_data_event), slot->hdr.len);
	free(g_pending.buf);
	g_pending.buf = NULL;
	g_pending.size = 0;
}

void bpf_ringbuf_discard(void *data, u64 flags)
{
	(void)flags;
	assert(data == g_pending.buf);
	g_discarded_count++;
	free(g_pending.buf);
	g_pending.buf = NULL;
	g_pending.size = 0;
}

long bpf_probe_read_user(void *dst, u32 size, const void *unsafe_ptr)
{
	if (g_fail_probe_read_after >= 0 && g_probe_read_calls >= g_fail_probe_read_after) {
		g_probe_read_calls++;
		return -14; /* -EFAULT */
	}
	g_probe_read_calls++;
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
	return NULL;
}

long bpf_map_update_elem(void *map, const void *key, const void *value, u64 flags)
{
	(void)flags;
	if (map == &tls_stats) {
		u32 k = *(const u32 *)key;
		assert(k < 16);
		g_stats[k] = *(const u64 *)value;
	}
	return 0;
}

long bpf_map_delete_elem(void *map, const void *key)
{
	(void)map;
	(void)key;
	return 0;
}

u64 bpf_get_current_pid_tgid(void) { return g_fake_pid_tgid; }
u64 bpf_ktime_get_ns(void) { return g_fake_ts_ns; }
u64 bpf_get_current_task(void) { return (u64)(uintptr_t)&g_task; }

long bpf_get_current_comm(void *buf, u32 size_of_buf)
{
	strncpy((char *)buf, "node", size_of_buf - 1);
	((char *)buf)[size_of_buf - 1] = '\0';
	return 0;
}

static void fill_pattern(u8 *buf, size_t n)
{
	for (size_t i = 0; i < n; i++) {
		buf[i] = (u8)((i * 31 + 7) & 0xff);
	}
}

int main(void)
{
	/* 1. Flexible-array header layout */
	assert(sizeof(struct tls_data_event) == 56);
	assert(offsetof(struct tls_data_event, data) == 56);

	/* 2. Bucket cap boundary selection */
	assert(tls_bucket_cap(1) == 256);
	assert(tls_bucket_cap(256) == 256);
	assert(tls_bucket_cap(257) == 1024);
	assert(tls_bucket_cap(1024) == 1024);
	assert(tls_bucket_cap(1025) == 4096);
	assert(tls_bucket_cap(4096) == 4096);

	/* 3. Single-chunk boundary reserves via emit_tls_chunks() */
	static u8 src[70000];
	fill_pattern(src, sizeof(src));

	const struct {
		u32 len;
		u64 expected_reserve;
	} cases[] = {
		{ 1,    56 + 256  },
		{ 256,  56 + 256  },
		{ 257,  56 + 1024 },
		{ 1024, 56 + 1024 },
		{ 1025, 56 + 4096 },
		{ 4096, 56 + 4096 },
	};

	for (size_t i = 0; i < sizeof(cases) / sizeof(cases[0]); i++) {
		reset_harness();
		emit_tls_chunks(0x11223344ULL, (u64)(uintptr_t)src, cases[i].len, TLS_DIR_READ);
		assert(g_submitted_count == 1);
		assert(g_discarded_count == 0);
		assert(g_submitted[0].reserve_size == cases[i].expected_reserve);
		assert(g_submitted[0].hdr.dir == TLS_DIR_READ);
		assert(g_submitted[0].hdr.len == cases[i].len);
		assert(g_submitted[0].hdr.total_len == cases[i].len);
		assert(g_submitted[0].hdr.chunk_idx == 0);
		assert(g_submitted[0].hdr.truncated == 0);
		assert(g_submitted[0].hdr.ts_ns == g_fake_ts_ns);
		assert(g_submitted[0].hdr.conn_id == 0x11223344ULL);
		assert(memcmp(g_submitted[0].payload, src, cases[i].len) == 0);
		assert(g_stats[STAT_SUBMIT_READ] == 1);
	}

	/* 4. Multi-chunk tail uses smallest fitting bucket: 4097 = 4096 (large) + 1 (small) */
	reset_harness();
	emit_tls_chunks(0x99ULL, (u64)(uintptr_t)src, 4097, TLS_DIR_READ);
	assert(g_submitted_count == 2);
	assert(g_submitted[0].reserve_size == 56 + 4096);
	assert(g_submitted[0].hdr.len == 4096);
	assert(g_submitted[0].hdr.chunk_idx == 0);
	assert(g_submitted[0].hdr.truncated == 0);
	assert(g_submitted[1].reserve_size == 56 + 256);
	assert(g_submitted[1].hdr.len == 1);
	assert(g_submitted[1].hdr.chunk_idx == 1);
	assert(g_submitted[1].hdr.total_len == 4097);
	assert(g_submitted[1].payload[0] == src[4096]);
	assert(g_stats[STAT_SUBMIT_READ] == 2);

	/* 4b. Multi-chunk + medium tail (4096 + 4096 + 257) and large tail (4096 + 1025) */
	reset_harness();
	emit_tls_chunks(0x9AULL, (u64)(uintptr_t)src, 8192 + 257, TLS_DIR_READ);
	assert(g_submitted_count == 3);
	assert(g_submitted[0].reserve_size == 56 + 4096 && g_submitted[0].hdr.len == 4096 && g_submitted[0].hdr.chunk_idx == 0);
	assert(g_submitted[1].reserve_size == 56 + 4096 && g_submitted[1].hdr.len == 4096 && g_submitted[1].hdr.chunk_idx == 1);
	assert(g_submitted[2].reserve_size == 56 + 1024 && g_submitted[2].hdr.len == 257 && g_submitted[2].hdr.chunk_idx == 2);
	assert(memcmp(g_submitted[2].payload, src + 8192, 257) == 0);

	reset_harness();
	emit_tls_chunks(0x9BULL, (u64)(uintptr_t)src, 4096 + 1025, TLS_DIR_READ);
	assert(g_submitted_count == 2);
	assert(g_submitted[0].reserve_size == 56 + 4096 && g_submitted[0].hdr.len == 4096);
	assert(g_submitted[1].reserve_size == 56 + 4096 && g_submitted[1].hdr.len == 1025 && g_submitted[1].hdr.chunk_idx == 1);
	assert(memcmp(g_submitted[1].payload, src + 4096, 1025) == 0);

	/* 4c. WRITE direction caps to max_chunks=1 (no tail chunk emitted past 4096) */
	reset_harness();
	static u8 big_req[5000];
	memcpy(big_req, "POST /v1/messages HTTP/1.1\r\n", 28);
	fill_pattern(big_req + 28, sizeof(big_req) - 28);
	emit_tls_chunks(0x9CULL, (u64)(uintptr_t)big_req, sizeof(big_req), TLS_DIR_WRITE);
	assert(g_submitted_count == 1);
	assert(g_submitted[0].reserve_size == 56 + 4096);
	assert(g_submitted[0].hdr.len == 4096);
	assert(g_submitted[0].hdr.total_len == sizeof(big_req));
	assert(g_submitted[0].hdr.truncated == 0);
	assert(g_stats[STAT_SUBMIT_WRITE] == 1);

	/* 5. Truncation semantics: 65536 (exact cap, not truncated) vs 70000 (truncated=1) */
	reset_harness();
	emit_tls_chunks(0xAAULL, (u64)(uintptr_t)src, MAX_CALL_BYTES, TLS_DIR_READ);
	assert(g_submitted_count == MAX_CHUNKS);
	assert(g_submitted[0].hdr.truncated == 0);
	assert(g_submitted[MAX_CHUNKS - 1].hdr.chunk_idx == MAX_CHUNKS - 1);

	reset_harness();
	emit_tls_chunks(0xABULL, (u64)(uintptr_t)src, 70000, TLS_DIR_READ);
	assert(g_submitted_count == MAX_CHUNKS);
	assert(g_submitted[0].hdr.truncated == 1);
	assert(g_submitted[0].hdr.total_len == 70000);

	/* 6. Reserve failure accounting on READ and WRITE */
	reset_harness();
	g_fail_reserve_after = 0;
	emit_tls_chunks(0xB1ULL, (u64)(uintptr_t)src, 128, TLS_DIR_READ);
	assert(g_submitted_count == 0);
	assert(g_stats[STAT_RB_FAIL_READ] == 1);
	assert(g_stats[STAT_SUBMIT_READ] == 0);

	reset_harness();
	g_fail_reserve_after = 0;
	static const char req[] = "POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n";
	emit_tls_chunks(0xB2ULL, (u64)(uintptr_t)req, (u32)(sizeof(req) - 1), TLS_DIR_WRITE);
	assert(g_submitted_count == 0);
	assert(g_stats[STAT_RB_FAIL_WRITE] == 1);
	assert(g_stats[STAT_SUBMIT_WRITE] == 0);

	/* 7. Copy failure discards ringbuf reservation and increments STAT_COPY_FAIL_READ */
	reset_harness();
	g_fail_probe_read_after = 0;
	emit_tls_chunks(0xC1ULL, (u64)(uintptr_t)src, 512, TLS_DIR_READ);
	assert(g_submitted_count == 0);
	assert(g_discarded_count == 1);
	assert(g_stats[STAT_COPY_FAIL_READ] == 1);
	assert(g_stats[STAT_SUBMIT_READ] == 0);

	/* 8. Mid-loop reserve or copy failure stops immediately without emitting tail chunk */
	reset_harness();
	g_fail_reserve_after = 1;
	emit_tls_chunks(0xD1ULL, (u64)(uintptr_t)src, 8192 + 100, TLS_DIR_READ);
	assert(g_submitted_count == 1);
	assert(g_submitted[0].hdr.chunk_idx == 0);
	assert(g_stats[STAT_SUBMIT_READ] == 1);
	assert(g_stats[STAT_RB_FAIL_READ] == 1);

	reset_harness();
	g_fail_probe_read_after = 1;
	emit_tls_chunks(0xD2ULL, (u64)(uintptr_t)src, 8192 + 100, TLS_DIR_READ);
	assert(g_submitted_count == 1);
	assert(g_submitted[0].hdr.chunk_idx == 0);
	assert(g_discarded_count == 1);
	assert(g_stats[STAT_SUBMIT_READ] == 1);
	assert(g_stats[STAT_COPY_FAIL_READ] == 1);

	printf("tls_common_bucket_test: all assertions passed\n");
	return 0;
}
