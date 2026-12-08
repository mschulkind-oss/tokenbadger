CLANG ?= clang
BPFTOOL ?= bpftool
NODE ?= node
ARCH := $(shell uname -m | sed 's/x86_64/x86/' | sed 's/aarch64/arm64/')

BPF_SRC := bpf/tls_tap.bpf.c
BPF_OBJ := bin/tls_tap.bpf.o
VMLINUX_H := bpf/vmlinux.h

.PHONY: all bpf test install clean

all: bpf

$(VMLINUX_H):
	$(BPFTOOL) btf dump file /sys/kernel/btf/vmlinux format c > $(VMLINUX_H)

$(BPF_OBJ): $(BPF_SRC) $(VMLINUX_H)
	@mkdir -p bin
	$(CLANG) -O2 -g -target bpf -D__TARGET_ARCH_$(ARCH) \
		-I bpf \
		-c $(BPF_SRC) -o $(BPF_OBJ)

bpf: $(BPF_OBJ)

test:
	$(NODE) --test tests/*.test.js

install: bpf
	yeet service import .

clean:
	rm -rf bin $(VMLINUX_H)
