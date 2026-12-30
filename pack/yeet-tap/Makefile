CC ?= cc
CLANG ?= clang
BPFTOOL ?= bpftool
NODE ?= node
YEET_BIN ?= $(shell command -v yeet 2>/dev/null || echo /usr/bin/yeet)
ARCH := $(shell uname -m | sed 's/x86_64/x86/' | sed 's/aarch64/arm64/')

INSTALL_DIR ?= $(HOME)/.local/share/tokenbadger/yeet-tap
SYSTEMD_USER_DIR ?= $(HOME)/.config/systemd/user
UNIT_NAME := tokenbadger-yeet-tap.service

VMLINUX_H := bpf/vmlinux.h
BPF_OBJS := bin/tls_classic.bpf.o bin/tls_ex.bpf.o bin/tls_rustls.bpf.o bin/tls_gotls.bpf.o bin/proc_tree.bpf.o bin/loopback_tap.bpf.o

.PHONY: all bpf test check-load install-user uninstall-user clean

all: bpf

$(VMLINUX_H):
	@set -eu; \
	bpftool_bin="$(BPFTOOL)"; \
	if ! command -v "$$bpftool_bin" >/dev/null 2>&1; then \
		if command -v nix >/dev/null 2>&1; then \
			bpftool_pkg=$$(nix --extra-experimental-features "nix-command flakes" build --no-link --print-out-paths nixpkgs#bpftools); \
			bpftool_bin="$$bpftool_pkg/bin/bpftool"; \
		else \
			echo "error: '$(BPFTOOL)' not found on PATH and nix is unavailable" >&2; \
			exit 127; \
		fi; \
	fi; \
	echo "$$bpftool_bin btf dump file /sys/kernel/btf/vmlinux format c > $(VMLINUX_H)"; \
	"$$bpftool_bin" btf dump file /sys/kernel/btf/vmlinux format c > "$(VMLINUX_H).tmp" && \
	mv "$(VMLINUX_H).tmp" "$(VMLINUX_H)"

bin/%.bpf.o: bpf/%.bpf.c bpf/tls_common.h $(VMLINUX_H)
	@mkdir -p bin
	@set -eu; \
	clang_bin="$(CLANG)"; \
	if ! command -v "$$clang_bin" >/dev/null 2>&1; then \
		if command -v nix >/dev/null 2>&1; then \
			clang_pkg=$$(nix --extra-experimental-features "nix-command flakes" build --no-link --print-out-paths nixpkgs#llvmPackages.clang-unwrapped); \
			clang_bin="$$clang_pkg/bin/clang"; \
		else \
			echo "error: '$(CLANG)' not found on PATH and nix is unavailable" >&2; \
			exit 127; \
		fi; \
	fi; \
	extra_inc=""; \
	if ! printf '#include <bpf/bpf_helpers.h>\n' | "$$clang_bin" -target bpf -E -x c - >/dev/null 2>&1; then \
		if command -v nix >/dev/null 2>&1; then \
			libbpf_pkg=$$(nix --extra-experimental-features "nix-command flakes" build --no-link --print-out-paths nixpkgs#libbpf); \
			extra_inc="-I $$libbpf_pkg/include"; \
		else \
			echo "error: <bpf/bpf_helpers.h> not found and nix is unavailable" >&2; \
			exit 1; \
		fi; \
	fi; \
	echo "$$clang_bin -O2 -g -target bpf -D__TARGET_ARCH_$(ARCH) -I bpf $$extra_inc -c $< -o $@"; \
	"$$clang_bin" -O2 -g -target bpf -D__TARGET_ARCH_$(ARCH) \
		-I bpf $$extra_inc \
		-c $< -o $@

bpf: $(BPF_OBJS)

test:
	$(NODE) --test tests/*.test.js
	@mkdir -p bin
	$(CC) -Wall -Wextra -Werror -Itests/bpf_stubs -Ibpf tests/tls_common_bucket_test.c -o bin/tls_common_bucket_test
	./bin/tls_common_bucket_test

# Verify compiled BPF objects pass the kernel verifier and attach via yeetd (Linux host only).
check-load: bpf
	@out=$$(timeout 5 $(YEET_BIN) run -T src/main.js 2>&1 || [ $$? -eq 124 ]); \
	echo "$$out"; \
	echo "$$out" | grep -q 'failed to attach' && exit 1 || true; \
	echo "$$out" | grep -q 'attached ' || (echo "check-load: no probes attached" >&2; exit 1)

install-user: bpf
	@mkdir -p "$(INSTALL_DIR)/src" "$(INSTALL_DIR)/bin" "$(INSTALL_DIR)/scripts" "$(SYSTEMD_USER_DIR)"
	cp -f src/*.js "$(INSTALL_DIR)/src/"
	cp -f $(BPF_OBJS) "$(INSTALL_DIR)/bin/"
	install -m 0755 scripts/discover-ssl-targets.sh "$(INSTALL_DIR)/scripts/discover-ssl-targets.sh"
	install -m 0755 scripts/discover-gotls-targets.py "$(INSTALL_DIR)/scripts/discover-gotls-targets.py"
	install -m 0755 scripts/discover-boringssl-targets.py "$(INSTALL_DIR)/scripts/discover-boringssl-targets.py"
	install -m 0644 scripts/workspace_discovery.py "$(INSTALL_DIR)/scripts/workspace_discovery.py"
	install -m 0755 scripts/run-yeet-tap.py "$(INSTALL_DIR)/scripts/run-yeet-tap.py"
	sed -e 's|@YEET_BIN@|$(YEET_BIN)|g' -e 's|@INSTALL_DIR@|$(INSTALL_DIR)|g' \
		tokenbadger-yeet-tap.service.in > "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Installed frozen tap to $(INSTALL_DIR) and unit to $(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	@echo "Enable with: systemctl --user daemon-reload && systemctl --user enable --now $(UNIT_NAME)"

uninstall-user:
	rm -f "$(SYSTEMD_USER_DIR)/$(UNIT_NAME)"
	rm -rf "$(INSTALL_DIR)"

clean:
	rm -rf bin $(VMLINUX_H)
