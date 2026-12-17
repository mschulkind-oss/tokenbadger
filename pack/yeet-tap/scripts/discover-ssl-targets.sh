#!/bin/sh
# Discover live OpenSSL shared libraries (e.g. Nix store / container libssl.so*)
# and statically-linked Node.js binaries (which export SSL_read/SSL_write in
# .dynsym) from running processes under /proc.
#
# Prints a single comma-separated --binary list starting with the default
# system libssl names, deduplicated by (dev:ino) or canonical path.
#
# Environment:
#   PROC_ROOT      Override /proc for deterministic testing (default: /proc).
#   DISCOVER_HOME  Override $HOME for static node install discovery (default: $HOME).
#   NIX_STORE_DIR  Override /nix/store for static Nix OpenSSL/Node discovery (default: /nix/store).

set -eu

PROC_ROOT="${PROC_ROOT:-/proc}"
DISCOVER_HOME="${DISCOVER_HOME:-${HOME:-}}"
NIX_STORE_DIR="${NIX_STORE_DIR:-/nix/store}"

# Start with default system shared libraries resolved by yeetd.
out="libssl.so.4,libssl.so.3,libssl.so.1.1"
seen_keys="|"

add_target() {
  path="$1"
  [ -n "$path" ] || return 0
  [ -e "$path" ] || return 0

  # Skip standard system libssl paths already covered by the bare sonames above.
  case "$path" in
    /usr/lib/libssl.so.*|/usr/lib64/libssl.so.*|/lib/libssl.so.*|/lib64/libssl.so.*|/usr/lib/x86_64-linux-gnu/libssl.so.*|/usr/lib/aarch64-linux-gnu/libssl.so.*)
      return 0
      ;;
  esac

  key="$(stat -Lc '%d:%i' "$path" 2>/dev/null || printf '%s' "$path")"
  case "$seen_keys" in
    *"|$key|"*) return 0 ;;
  esac
  seen_keys="${seen_keys}${key}|"
  out="${out},${path}"
}

# 1. Scan /proc/<pid>/maps for non-system libssl.so* (e.g. /nix/store/.../lib/libssl.so.3).
for maps in "$PROC_ROOT"/[0-9]*/maps; do
  [ -r "$maps" ] || continue
  # Field 6+ is the pathname; ignore deleted mappings and non-absolute paths.
  while IFS= read -r line; do
    case "$line" in
      *"/libssl.so"*)
        case "$line" in
          *"(deleted)"*) continue ;;
        esac
        # Extract from first '/' onward.
        p="/${line#*/}"
        case "$p" in
          */libssl.so*) add_target "$p" ;;
        esac
        ;;
    esac
  done < "$maps" 2>/dev/null || true
done

# 2. Scan /proc/<pid>/exe for running node/nodejs binaries (mise, nvm, host-floor, etc.)
#    which often statically link OpenSSL and export SSL_read/SSL_write.
for exe in "$PROC_ROOT"/[0-9]*/exe; do
  target="$(readlink -f "$exe" 2>/dev/null || true)"
  [ -n "$target" ] || continue
  base="$(basename "$target")"
  case "$base" in
    node|nodejs)
      add_target "$target"
      ;;
  esac
done

# 3. Boot-time static scan of well-known OpenSSL/Node install locations so
#    tokenbadger-yeet-tap.service attaches even when started at boot before
#    any podman-self jails or host pi sessions are running.
if [ -n "$DISCOVER_HOME" ]; then
  for bin in \
    "$DISCOVER_HOME"/.local/share/yolo-jail/host-floor/node/*/bin/node \
    "$DISCOVER_HOME"/.local/share/yolo-jail/mise/installs/node/*/bin/node \
    "$DISCOVER_HOME"/.local/share/mise/installs/node/*/bin/node \
    "$DISCOVER_HOME"/.nvm/versions/node/*/bin/node; do
    [ -f "$bin" ] && [ -x "$bin" ] && add_target "$bin"
  done
fi

if [ -d "$NIX_STORE_DIR" ]; then
  for lib in "$NIX_STORE_DIR"/*-openssl-*/lib/libssl.so.3; do
    case "$lib" in
      *-dev/*|*-debug/*|*-man/*|*-doc/*) continue ;;
    esac
    [ -f "$lib" ] && add_target "$lib"
  done
  for bin in "$NIX_STORE_DIR"/*-nodejs-*/bin/node; do
    case "$bin" in
      *-dev/*|*-debug/*|*-man/*|*-doc/*) continue ;;
    esac
    [ -f "$bin" ] && [ -x "$bin" ] && add_target "$bin"
  done
fi

printf '%s\n' "$out"
