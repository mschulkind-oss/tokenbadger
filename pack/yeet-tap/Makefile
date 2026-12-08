CLANG ?= clang
BPFTOOL ?= bpftool
NODE ?= node
YEET_BIN ?= $(shell command -v yeet 2>/dev/null || echo /usr/bin/yeet)
ARCH := $(shell uname -m | sed 's/x86_64/x86/' | sed 's/aarch64/arm64/')

PACK_DIR := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
SYSTEMD_USER_DIR ?= $(HOME)/.config/systemd/user
UNIT_NAME := tokenbadger-yeet-tap.service

VMLINUX_H := bpf/vmlinux.h
BPF_OBJS := bin/tls_classic.bpf.o bin/tls_ex.bpf.o bin/proc_tree.bpf.o bin/loopback_tap.bpf.o

.PHONY: all bpf test install-user uninstall-user clean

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

install-user: bpf
	@mkdir -p "$(SYSTEMD_USER_DIR)"
	sed -e 's|@YEET_BIN@|$(YEET_BIN)|g' -e 's|@PACK_DIR@|$(PACK_DIR)|g' \
		tokenbadger-yeet-tap.service.in > "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Installed $(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Enable with: systemctl --user daemon-reload && systemctl --user enable --now $(UNIT_NAME)"

uninstall-user:
	rm -f "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"

clean:
	rm -rf bin $(VMLINUX_H)
