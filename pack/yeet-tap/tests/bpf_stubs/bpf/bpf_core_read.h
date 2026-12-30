/* Minimal userspace stub of <bpf/bpf_core_read.h> for testing bpf programs */
#ifndef TB_TEST_BPF_CORE_READ_H
#define TB_TEST_BPF_CORE_READ_H

#include <stddef.h>
#include <string.h>

#define _TB_CORE_READ_2(src, a) ((src)->a)
#define _TB_CORE_READ_3(src, a, b) ((src)->a ? (src)->a->b : 0)
#define _TB_CORE_READ_MACRO(_1, _2, _3, NAME, ...) NAME
#define BPF_CORE_READ(...) \
	_TB_CORE_READ_MACRO(__VA_ARGS__, _TB_CORE_READ_3, _TB_CORE_READ_2)(__VA_ARGS__)

#define BPF_CORE_READ_INTO(dst, src, a) \
	memcpy((dst), &((src)->a), sizeof(*(dst)))

#define bpf_core_field_exists(type, field) 0
#define bpf_core_field_offset(type, field) offsetof(type, field)
#define bpf_core_enum_value(enum_type, val) (val)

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
