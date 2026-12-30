/* Minimal userspace stub of <bpf/bpf_tracing.h> for testing bpf programs */
#ifndef TB_TEST_BPF_TRACING_H
#define TB_TEST_BPF_TRACING_H

#define PT_REGS_PARM1(x) ((x)->di)
#define PT_REGS_PARM2(x) ((x)->si)
#define PT_REGS_PARM3(x) ((x)->dx)
#define PT_REGS_PARM4(x) ((x)->cx)
#define PT_REGS_RC(x)    ((x)->ax)

#define BPF_KPROBE(name, ...) \
	name(__attribute__((unused)) struct pt_regs *ctx, ##__VA_ARGS__)

#define BPF_KRETPROBE(name, ...) \
	name(__attribute__((unused)) struct pt_regs *ctx, ##__VA_ARGS__)

#endif
