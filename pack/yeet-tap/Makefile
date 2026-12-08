CLANG ?= clang
BPFTOOL ?= bpftool
NODE ?= node
YEET_BIN ?= $(shell command -v yeet 2>/dev/null || echo /usr/bin/yeet)
ARCH := $(shell uname -m | sed 's/x86_64/x86/' | sed 's/aarch64/arm64/')

INSTALL_DIR ?= $(HOME)/.local/share/tokenbadger/yeet-tap
SYSTEMD_USER_DIR ?= $(HOME)/.config/systemd/user
UNIT_NAME := tokenbadger-yeet-tap.service

VMLINUX_H := bpf/vmlinux.h
BPF_OBJS := bin/tls_classic.bpf.o bin/tls_ex.bpf.o bin/proc_tree.bpf.o bin/loopback_tap.bpf.o

.PHONY: all bpf test check-load install-user uninstall-user clean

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

# Verify compiled BPF objects pass the kernel verifier and attach via yeetd (Linux host only).
check-load: bpf
	@out=$$(timeout 5 $(YEET_BIN) run -T src/main.js 2>&1 || [ $$? -eq 124 ]); \
	echo "$$out"; \
	echo "$$out" | grep -q 'failed to attach' && exit 1 || true; \
	echo "$$out" | grep -q 'attached ' || (echo "check-load: no probes attached" >&2; exit 1)

install-user: bpf
	@mkdir -p "$(INSTALL_DIR)/src" "$(INSTALL_DIR)/bin" "$(SYSTEMD_USER_DIR)"
	cp -f src/*.js "$(INSTALL_DIR)/src/"
	cp -f $(BPF_OBJS) "$(INSTALL_DIR)/bin/"
	sed -e 's|@YEET_BIN@|$(YEET_BIN)|g' -e 's|@INSTALL_DIR@|$(INSTALL_DIR)|g' \
		tokenbadger-yeet-tap.service.in > "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Installed frozen tap to $(INSTALL_DIR) and unit to $(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Enable with: systemctl --user daemon-reload && systemctl --user enable --now $(UNIT_NAME)"

uninstall-user:
	rm -f "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	rm -rf "$(INSTALL_DIR)"

clean:
	rm -rf bin $(VMLINUX_H)
