/* Minimal userspace stub of <bpf/bpf_core_read.h> for testing tls_common.h */
#ifndef TB_TEST_BPF_CORE_READ_H
#define TB_TEST_BPF_CORE_READ_H

#include <string.h>

#define BPF_CORE_READ(src, a, b) ((src)->a ? (src)->a->b : 0)

#define _TB_CORE_READ_STR_4(dst, src, a, b) \
	do { \
		const char *_s = ((src) && (src)->a) ? (src)->a->b : ""; \
		strncpy((char *)(dst), _s, sizeof(*(dst)) - 1); \
		((char *)(dst))[sizeof(*(dst)) - 1] = '\0'; \
	} while (0)

#define _TB_CORE_READ_STR_5(dst, src, a, b, c) \
	do { \
		const char *_s = ((src) && (src)->a && (src)->a->b) ? (src)->a->b->c : ""; \
		strncpy((char *)(dst), _s, sizeof(*(dst)) - 1); \
		((char *)(dst))[sizeof(*(dst)) - 1] = '\0'; \
	} while (0)

#define _TB_GET_MACRO(_1, _2, _3, _4, _5, NAME, ...) NAME
#define BPF_CORE_READ_STR_INTO(...) \
	_TB_GET_MACRO(__VA_ARGS__, _TB_CORE_READ_STR_5, _TB_CORE_READ_STR_4)(__VA_ARGS__)

#endif
