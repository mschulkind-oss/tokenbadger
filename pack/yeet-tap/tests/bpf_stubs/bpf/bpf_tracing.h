/* Minimal userspace stub of <bpf/bpf_tracing.h> for testing tls_common.h */
#ifndef TB_TEST_BPF_TRACING_H
#define TB_TEST_BPF_TRACING_H

#define PT_REGS_PARM1(x) ((x)->di)
#define PT_REGS_PARM2(x) ((x)->si)
#define PT_REGS_PARM3(x) ((x)->dx)
#define PT_REGS_PARM4(x) ((x)->cx)
#define PT_REGS_RC(x)    ((x)->ax)

#endif
