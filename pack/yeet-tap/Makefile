CLANG ?= clang
BPFTOOL ?= bpftool
NODE ?= node
ARCH := $(shell uname -m | sed 's/x86_64/x86/' | sed 's/aarch64/arm64/')

VMLINUX_H := bpf/vmlinux.h
BPF_OBJS := bin/tls_classic.bpf.o bin/tls_ex.bpf.o bin/proc_tree.bpf.o

.PHONY: all bpf test clean

all: bpf

$(VMLINUX_H):
	$(BPFTOOL) btf dump file /sys/kernel/btf/vmlinux format c > $(VMLINUX_H)

bin/%.bpf.o: bpf/%.bpf.c bpf/tls_common.h $(VMLINUX_H)
	@mkdir -p bin
	$(CLANG) -O2 -g -target bpf -D__TARGET_ARCH_$(ARCH) \
		-I bpf \
		-c $< -o $@

bpf: $(BPF_OBJS)

test:
	$(NODE) --test tests/*.test.js

clean:
	rm -rf bin $(VMLINUX_H)
