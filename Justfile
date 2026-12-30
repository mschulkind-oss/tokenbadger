# Live LLM quota tracking, multi-plan management, edge correlation, and service deployment

default:
    @just --list

# Sync frontend/node_modules whenever frontend/package-lock.json changes (cross-platform hash stamp)
frontend-deps:
    #!/usr/bin/env bash
    set -euo pipefail
    STAMP="frontend/node_modules/.package-lock.sha256"
    if command -v sha256sum >/dev/null 2>&1; then
        LOCK_HASH="$(sha256sum frontend/package-lock.json | awk '{print $1}')"
    else
        LOCK_HASH="$(shasum -a 256 frontend/package-lock.json | awk '{print $1}')"
    fi
    if [ ! -d frontend/node_modules ] || [ ! -f "$STAMP" ] || [ "$(cat "$STAMP")" != "$LOCK_HASH" ]; then
        npm --prefix frontend ci --no-audit --no-fund
        printf '%s\n' "$LOCK_HASH" > "$STAMP"
    fi

# Build release binary into .yolo/durable/tokenbadger (including embedded frontend assets)
build: frontend-deps
    #!/usr/bin/env bash
    set -euo pipefail
    npm --prefix frontend run build
    mkdir -p .yolo/durable
    rm -f .yolo/durable/usage
    VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo unknown)"
    COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
    go build -trimpath -o .yolo/durable/tokenbadger ./cmd/tokenbadger
    echo "✓ Built .yolo/durable/tokenbadger (${VERSION} @ ${COMMIT})"

# Install tokenbadger binary to ~/.local/bin/tokenbadger and stage in .yolo/durable
install: build
    #!/usr/bin/env bash
    set -euo pipefail
    mkdir -p "${HOME}/.local/bin"
    install -m 0755 .yolo/durable/tokenbadger "${HOME}/.local/bin/tokenbadger" || cp -f .yolo/durable/tokenbadger "${HOME}/.local/bin/tokenbadger"
    rm -f "${HOME}/.local/bin/usage"
    echo "✓ Installed tokenbadger to ${HOME}/.local/bin/tokenbadger"

# Write the systemd user unit, then reload + enable it (idempotent)
install-service: install
    #!/usr/bin/env bash
    set -euo pipefail
    export PATH="${HOME}/.local/bin:${PATH}"
    tokenbadger quota plans --init
    tokenbadger quota service install --exec-path "${HOME}/.local/bin/tokenbadger" --yolo-host
    if [ -z "${YOLO_VERSION:-}" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
        if [ -f "${HOME}/.config/systemd/user/tokenbadger-yeet-tap.service" ] || (command -v yeet >/dev/null 2>&1 && command -v clang >/dev/null 2>&1); then
            make -C pack/yeet-tap install-user
            echo "✓ Built and installed pack/yeet-tap (BPF + JS + unit)"
        fi
        systemctl --user daemon-reload
        if ! systemctl --user is-enabled --quiet tokenbadger.service 2>/dev/null; then
            systemctl --user enable tokenbadger.service >/dev/null
            echo "✓ Enabled tokenbadger.service"
        fi
    fi

# Restart the systemd service(s), picking up any unit-file changes first
restart-service:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -z "${YOLO_VERSION:-}" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
        systemctl --user daemon-reload
        restart_unit() {
            local unit="$1"
            systemctl --user restart "$unit"
            sleep 0.5
            if ! systemctl --user is-active --quiet "$unit"; then
                echo "ERROR: ${unit} is not running after restart" >&2
                systemctl --user status "$unit" --no-pager --lines=20 >&2 || true
                exit 1
            fi
            local pid exe cgroup cpid cexe
            pid="$(systemctl --user show -P MainPID "$unit")"
            if [ -n "$pid" ] && [ "$pid" != "0" ]; then
                exe="$(readlink "/proc/$pid/exe" 2>/dev/null || true)"
                case "$exe" in
                    *"/tokenbadger (deleted)")
                        echo "ERROR: ${unit} (pid $pid) is still running a replaced tokenbadger binary:" >&2
                        echo "       $exe" >&2
                        echo "       The restart did not take — the new build is NOT live." >&2
                        exit 1
                        ;;
                    *" (deleted)")
                        echo "WARN: ${unit} wrapper (pid $pid) is running a replaced binary: $exe" >&2
                        ;;
                esac
            fi
            cgroup="$(systemctl --user show -P ControlGroup "$unit" 2>/dev/null || true)"
            if [ -n "$cgroup" ] && [ -r "/sys/fs/cgroup${cgroup}/cgroup.procs" ]; then
                while read -r cpid; do
                    [ -n "$cpid" ] || continue
                    cexe="$(readlink "/proc/$cpid/exe" 2>/dev/null || true)"
                    case "$cexe" in
                        *"/tokenbadger (deleted)")
                            echo "ERROR: ${unit} child (pid $cpid) is still running a replaced tokenbadger binary:" >&2
                            echo "       $cexe" >&2
                            echo "       The restart did not take — the new build is NOT live." >&2
                            exit 1
                            ;;
                    esac
                done < "/sys/fs/cgroup${cgroup}/cgroup.procs"
            fi
            echo "✓ ${unit} active (pid ${pid})"
        }
        restart_unit tokenbadger.service
        if systemctl --user is-active --quiet tokenbadger-activity.service 2>/dev/null || systemctl --user is-enabled --quiet tokenbadger-activity.service 2>/dev/null; then
            restart_unit tokenbadger-activity.service
        fi
        if [ -f "${HOME}/.config/systemd/user/tokenbadger-yeet-tap.service" ] || systemctl --user is-active --quiet tokenbadger-yeet-tap.service 2>/dev/null || systemctl --user is-enabled --quiet tokenbadger-yeet-tap.service 2>/dev/null; then
            restart_unit tokenbadger-yeet-tap.service
        fi
    else
        echo "ℹ In container: staged unit at .yolo/durable/tokenbadger.service and installer at .yolo/durable/install-quota-service-host.sh"
    fi

# Full rebuild, install, write/refresh unit, and restart daemon service
deploy: install install-service restart-service
    @echo "✓ tokenbadger deployed and service restarted"

# Show service status
status:
    #!/usr/bin/env bash
    export PATH="${HOME}/.local/bin:${PATH}"
    if [ -z "${YOLO_VERSION:-}" ] && command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
        systemctl --user status tokenbadger.service --no-pager
    else
        tokenbadger quota service status
    fi

# View service logs (follow mode)
logs:
    journalctl --user -u tokenbadger.service -f

# Run environment, service, and quota diagnostics via installed binary
doctor *args:
    tokenbadger doctor {{args}}

# Manage systemd user service via installed binary (install, restart, start, stop, status, cat, uninstall)
service cmd="status" *args:
    tokenbadger quota service {{cmd}} {{args}}

# Quality gate (local dev): format, lint, and run tests
check: format lint test

# Quality gate (CI / pre-commit): read-only verification without writing
check-ci: lint-ci test

# Verify Markdown line-anchored code references (file.go:NNN, #LNNN) still hit real lines.
# Census TOTAL includes advisory skips (external/unresolved), so read ok/skipped, not just TOTAL.
check-doc-anchors:
    python3 scripts/check-doc-anchors.py

# Self-test for check-doc-anchors: plants fixture anchors (blank line, past-EOF,
# root-relative and RELATIVE missing file, all-blank range, symbol drift,
# quoted-message drift, code-token drift, external skip)
check-doc-anchors-selftest:
    python3 scripts/test_check_doc_anchors.py

# Install toolchain dependencies
setup:
    mise install

# End-of-session verification gate
done: check-ci

# Print the latest semver tag
last-release:
    @git tag --list 'v[0-9]*' --sort=-v:refname | head -n 1

# Request a release of CHANGELOG.md's newest dated section, for this exact commit.
# Takes no version argument: renames [Unreleased] -> [X.Y.Z] - YYYY-MM-DD in CHANGELOG.md,
# commits, pushes to main, and runs `just release`. See docs/reference/release-process.md.
release *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ -n {{ quote(args) }} ]; then
        if v="$(sh scripts/release-version.sh 2>/dev/null)"; then
            echo "✗ 'just release' takes no version; it releases $v from CHANGELOG.md — run 'just release' with no argument." >&2
        else
            echo "✗ 'just release' takes no version; it reads it from CHANGELOG.md's newest dated section — run 'just release' with no argument." >&2
        fi
        exit 2
    fi
    if ! v="$(sh scripts/release-version.sh)"; then
        echo "  No release request was sent." >&2
        exit 1
    fi
    echo "Releasing v$v, CHANGELOG.md's newest dated section."
    if [ -n "$(git status --porcelain)" ]; then
        echo "✗ the working tree is dirty — commit or stash first. No release request was sent." >&2
        git status --short >&2
        exit 1
    fi
    sha="$(git rev-parse HEAD)"
    if ! git fetch --quiet --prune origin main; then
        echo "✗ could not refresh origin/main — restore connectivity and retry. No release request was sent." >&2
        exit 1
    fi
    if ! git merge-base --is-ancestor "$sha" FETCH_HEAD; then
        echo "✗ HEAD ($sha) is not contained in origin/main — push/merge this exact commit first." >&2
        echo "  No release request was sent and no newer main commit will be substituted." >&2
        exit 1
    fi
    if ! refs="$(git ls-remote origin "refs/tags/v$v" "refs/tags/v$v^{}")"; then
        echo "✗ could not ask origin whether v$v is already tagged — restore connectivity and retry. No release request was sent." >&2
        exit 1
    fi
    if [ -n "$refs" ]; then
        tagged="$(printf '%s\n' "$refs" | awk -v peeled="refs/tags/v$v^{}" '$2 == peeled { print $1 }')"
        [ -n "$tagged" ] || tagged="$(printf '%s\n' "$refs" | awk 'NR == 1 { print $1 }')"
        if [ "$tagged" = "$sha" ]; then
            echo "v$v is already tagged at HEAD; requesting it again, which only a tag-only release can resume (docs/reference/release-process.md)."
        elif [ "$(sh scripts/release-version.sh --unreleased)" = content ]; then
            echo "✗ v$v, CHANGELOG.md's newest dated section, is already tagged at $tagged, and [Unreleased] holds the changes since — rename '## [Unreleased]' to '## [X.Y.Z] - $(date -u +%Y-%m-%d)' for the next version, commit, and run 'just release' again. No release request was sent." >&2
            exit 1
        else
            echo "✗ v$v, CHANGELOG.md's newest dated section, is already tagged at $tagged, and nothing is under [Unreleased] — there is nothing new to release. No release request was sent." >&2
            exit 1
        fi
    fi
    if ! sh scripts/changelog-section.sh "$v" >/dev/null; then
        echo "✗ CHANGELOG.md has no usable section for $v — write and commit it, then retry. No release request was sent." >&2
        exit 1
    fi
    repo="$(sh scripts/github-repo-of.sh)"
    if ! gh workflow run release-request.yml ${repo:+--repo "$repo"} --ref main -f "version=$v" -f "sha=$sha"; then
        echo "✗ could not submit the release request — check gh authentication and Actions permissions, then retry. No tag was created by this command." >&2
        exit 1
    fi
    echo "Release request submitted for v$v at $sha."
    echo "Inspect Actions: gh run list ${repo:+--repo "$repo" }--workflow release-request.yml --limit 5"

# Format Go code
format:
    gofmt -w cmd internal web tools/release-gate engines/bedrock-spend

# Lint Go code with go vet and staticcheck
lint:
    go vet ./cmd/... ./internal/... ./web/... ./tools/release-gate/...
    (cd engines/bedrock-spend && go vet ./...)
    staticcheck ./cmd/... ./internal/... ./web/... ./tools/release-gate/...
    (cd engines/bedrock-spend && staticcheck ./...)

# Read-only lint check for CI and hooks
lint-ci:
    test -z "$(gofmt -l cmd internal web tools/release-gate engines/bedrock-spend)" || (gofmt -l cmd internal web tools/release-gate engines/bedrock-spend && exit 1)
    go vet ./cmd/... ./internal/... ./web/... ./tools/release-gate/...
    (cd engines/bedrock-spend && go vet ./...)
    staticcheck ./cmd/... ./internal/... ./web/... ./tools/release-gate/...
    (cd engines/bedrock-spend && staticcheck ./...)
    sh scripts/test-changelog-section.sh

# Run Go test suite for engines/bedrock-spend sub-module
test-bedrock *args:
    cd engines/bedrock-spend && go test -p 1 ./... {{args}}

# Run Go test suite (-p 1 avoids SQLite IO contention across ledger/usage packages)
# with per-test timing: prints each test's duration and the slowest tests, and
# keeps the raw `go test -json` stream in .test-metrics/last.json (gotestsum pinned).
test *args:
    mkdir -p .test-metrics
    go run gotest.tools/gotestsum@v1.13.0 --jsonfile .test-metrics/last.json --format testname -- -p 1 ./cmd/... ./internal/... ./web/... ./tools/release-gate/... {{args}}; rc=$?; just slowest; [ $rc -eq 0 ] || exit $rc
    if [ -z {{ quote(args) }} ]; then just test-bedrock; fi

# Alias for `just test` (which now surfaces per-test timing directly).
test-slow *args:
    just test {{args}}

# Print the 20 slowest tests (over 1s) from the last `just test` run.
slowest:
    go run gotest.tools/gotestsum@v1.13.0 tool slowest --jsonfile .test-metrics/last.json --threshold 1s --num 20

# Run frontend lint, typecheck, and vitest suite
test-frontend: frontend-deps
    npm --prefix frontend run lint
    npm --prefix frontend run typecheck
    npm --prefix frontend test

# Run observer pack syntax lint and tests
test-pack:
    npm --prefix pack run lint
    npm --prefix pack test

# Run yeet-tap pure-JS parser and C BPF-helper unit tests
test-yeet-tap:
    make -C pack/yeet-tap test

# Run Python bedrock/pricing-index/backtest/scripts test suite
test-python:
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s tests -v
    PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts -p "test_*.py" -v

# Run all suites (Go + bedrock-spend + frontend + pack + yeet-tap + Python + doc-anchors)
test-all: test test-frontend test-pack test-yeet-tap test-python check-doc-anchors check-doc-anchors-selftest

# Watch live quota on the host or in-jail across enabled plans (Codex, Metamuse)
watch-quota interval="30":
    tokenbadger quota watch --interval {{interval}}

# Query live quota status and reset credits across active plans without burning tokens
quota *args:
    tokenbadger quota status {{args}}

# List, enable, or disable quota plans (e.g. just quota-plans or just quota-enable metamuse-coder)
quota-plans *args:
    tokenbadger quota plans {{args}}

quota-enable plan:
    tokenbadger quota plans --enable {{plan}}

quota-disable plan:
    tokenbadger quota plans --disable {{plan}}

# Correlate recorded edges and compute empirical model weights
correlate-quota plan="":
    tokenbadger quota correlate --plan "{{plan}}"

# Sync OpenRouter upstream activity, generation records, and optionally reconcile with session cache
openrouter-sync *args:
    tokenbadger openrouter sync {{args}}

# Run read-only web UI dashboard (uses port from ~/.config/tokenbadger/config.json if omitted)
web port="":
    tokenbadger web {{ if port != "" { "--port " + port } else { "" } }}

# Dev live-reload dashboard: Go rebuild+restart web server (use `npm --prefix frontend run dev`
# for Vite HMR on :8311 proxying /api to :8310).
# Defaults to deterministic synthetic demo data (`just dev`); pass
# `just dev 8310 live` to read real local agent stores. Ctrl+C stops all.
dev port="8310" mode="demo" host="":
    #!/usr/bin/env bash
    set -euo pipefail
    BIN=".yolo/durable/tokenbadger-dev"
    DEMO_FLAG=""
    if [ "{{mode}}" = "demo" ]; then
        DEMO_FLAG="--demo"
    elif [ "{{mode}}" != "live" ]; then
        echo "usage: just dev [port] [demo|live] [host]" >&2
        exit 2
    fi
    HOST_FLAG=""
    if [ -n "{{host}}" ]; then
        HOST_FLAG="--host {{host}}"
    fi
    mkdir -p .yolo/durable
    go build -o "$BIN" ./cmd/tokenbadger
    start_srv() {
        "$BIN" web $DEMO_FLAG $HOST_FLAG --port {{port}} --no-autosync &
        SRV=$!
    }
    start_srv
    cleanup() { kill "$SRV" 2>/dev/null || true; wait "$SRV" 2>/dev/null || true; }
    trap cleanup EXIT INT TERM
    # find(1) is unavailable in some sandboxes; probe once, else compare via go list.
    if find . -maxdepth 0 >/dev/null 2>&1; then USE_FIND=1; else USE_FIND=0; fi
    go_changed() {
        if [ "$USE_FIND" = "1" ]; then
            [ -n "$(find cmd internal -name '*.go' -newer "$BIN" 2>/dev/null)" ]
        else
            for dir in $(go list -f '{{{{.Dir}}' ./cmd/... ./internal/... 2>/dev/null); do
                for f in "$dir"/*.go; do
                    if [ "$f" -nt "$BIN" ]; then return 0; fi
                done
            done
            return 1
        fi
    }
    while sleep 2; do
        if go_changed; then
            echo "↻ Go sources changed; rebuilding..."
            kill "$SRV" 2>/dev/null || true
            wait "$SRV" 2>/dev/null || true
            if go build -o "$BIN.next" ./cmd/tokenbadger; then
                mv -f "$BIN.next" "$BIN"
                echo "✓ rebuilt $BIN"
            else
                rm -f "$BIN.next"
                echo "✗ build failed; restarting previous binary" >&2
            fi
            start_srv
            echo "✓ dev server restarted on :{{port}} ({{mode}})"
        fi
    done

# Spin up the flicker-free `spend today --watch` CLI watcher with synthetic demo data
dev-spend interval="30s":
    go run ./cmd/tokenbadger spend today --demo --watch --interval {{interval}}

# Capture README hero screenshot of `tokenbadger spend today --demo` (full ANSI color)
screenshot-hero out="docs/assets/spend-today-hero.png":
    #!/usr/bin/env bash
    set -euo pipefail
    BIN=".yolo/durable/tokenbadger-dev"
    HTML=".yolo/durable/hero-cli.html"
    mkdir -p .yolo/durable "$(dirname "{{out}}")"
    go build -o "$BIN" ./cmd/tokenbadger
    "$BIN" spend today --demo --color always --timezone America/New_York \
        | python3 scripts/render-cli-hero.py --title '$ tokenbadger spend today --watch' -o "$HTML"
    SHOT=(uvx shot-scraper)
    if command -v shot-scraper >/dev/null 2>&1; then SHOT=(shot-scraper); fi
    # On NixOS containers, Playwright's downloaded headless shell lacks FHS libs;
    # shim PLAYWRIGHT_BROWSERS_PATH to the Nix-wrapped /bin/chromium when present.
    if [ -z "${PLAYWRIGHT_BROWSERS_PATH:-}" ] && [ -x /bin/chromium ]; then
        case "$(readlink -f /bin/chromium 2>/dev/null || true)" in
            /nix/store/*)
                REV_DIR="$(ls -d "${HOME}/.cache/ms-playwright"/chromium_headless_shell-* 2>/dev/null | head -n 1 || true)"
                if [ -n "$REV_DIR" ]; then
                    REV_NAME="$(basename "$REV_DIR")"
                    PW_SHIM="$PWD/.yolo/durable/pw-browsers"
                    mkdir -p "$PW_SHIM/$REV_NAME/chrome-headless-shell-linux64"
                    ln -sf /bin/chromium "$PW_SHIM/$REV_NAME/chrome-headless-shell-linux64/chrome-headless-shell"
                    export PLAYWRIGHT_BROWSERS_PATH="$PW_SHIM"
                fi
                ;;
        esac
    fi
    "${SHOT[@]}" "$HTML" \
        -o "{{out}}" \
        --selector "#hero" \
        --omit-background \
        --width 1600 \
        --wait 600 \
        --retina
    echo "✓ Captured {{out}}"
