---
title: "Ingestion efficiency for large JSONL/log corpora"
status: draft
date: 2026-10-14
summary: "Ranked options to cut Token Badger cold/warm scan time: parser choice, prefiltering, indexes, and incremental patterns. Web-verified 2026-10-14 (coordinator web_search) + local toolchain check (go1.26.8); gains marked speculative where unmeasured."
---

# Ingestion efficiency for large JSONL/log corpora

> NOTE (updated 2026-10-14): findings below were **web-verified via coordinator `web_search` on 2026-10-14** — see [Sources](#sources-annotated-web-verified-2026-10-14) and the [Verification log](#verification-log-2026-10-14) appendix. Magnitudes remain order-of-magnitude recollections from public benchmarks unless noted as verified claims; re-measure on OUR hot paths before committing. Each spike proposal names its success criterion.
>
> Local toolchain (verified 2026-10-14): `go version go1.26.8 linux/amd64`. `encoding/json/v2` compiles and runs **only** under `GOEXPERIMENT=jsonv2` (without the experiment, build constraints exclude all Go files in the package); plain `encoding/json` on this toolchain does **not** yet ride the v2 backend (that lands in Go 1.27). Check was a tiny temp module in `$YOLO_DURABLE_DIR` scratch (`scratch-jsonv2-check`), NOT in the repo.

## Context (Token Badger hot paths)

- Per-file JSONL parse into projected fields; hash-chained workflow journal replay; file-stat cache.
- Cold all-stores scan historically ~90s; warm 17–27s; current: worker pool + `encoding/json` single-unmarshal.
- Bottleneck hypothesis (unverified): JSON decode + per-line allocation/GC pressure + full re-parse of large changed files, not syscall overhead. Profile before optimizing (`BenchmarkCollectorScan`, `pprof` alloc/CPU).

## Ranked recommendations

| # | Technique | Expected gain on OUR hot paths | Effort | Risk | Source / provenance |
|---|-----------|-------------------------------|--------|------|---------------------|
| 1 | **Two-phase skim-then-parse**: `memchr`-style newline scan + cheap substring/regex prefilter (e.g. only lines containing `"requestObservations"`, `"tokenUsage"`, `"tokRate"`), full-unmarshal only matching lines | **High, low-risk**: transcript/session files are mostly irrelevant lines; typical 2–5× wall-time cut on parse-bound scans (speculative for our mix — measure). | S (days) | Low; must keep a "no-prefilter" fallback + test that filter keys cover all schemas | ripgrep architecture (BurntSushi memchr+SIMD prefilter essays); Loki/Vector "filter before parse" pipeline pattern — best knowledge |
| 2 | **Streaming decode + field projection**: replace `Unmarshal` into full structs with `json.Decoder`/`json.RawMessage` per-line, extracting only needed fields; reuse buffers, avoid `map[string]any` | **Medium-high**: commonly 1.5–3× and large alloc reduction vs full-struct unmarshal (speculative magnitude). | S | Low-medium | Go stdlib docs; goccy/go-json README benchmarks; general Go JSON tuning lore — best knowledge |
| 3 | **Drop-in faster JSON library (goccy/go-json first; sonic second)**: `goccy/go-json` as `encoding/json` replacement; `sonic` (bytedance) where fallback/quirk path acceptable | **Medium**: goccy ~1.5–2× std on unmarshal-heavy loads; sonic ~5× unmarshal claims (vendor) on amd64 with JIT+SIMD, per their published benchmarks (speculative on our schema). | S–M | Medium: json-iterator/go is **ARCHIVED (read-only since Dec 15 2025; last release 2021)** — do NOT adopt; sonic is amd64/arm64-only, carries Go version constraints (1.18–1.27 excluding 1.24.0), higher memory use, and an unsafe/asm maintenance burden; goccy is actively maintained, drop-in, and tracks Go 1.27 semantics — best compat record | goccy/go-json repo (maintained, 1.27-semantics tracking); sonic repo (arch/version/memory/unsafe caveats); json-iterator/go releases (archived) — **web-verified 2026-10-14** |
| 4 | **Persistent per-file summaries (manifest sidecar)**: extend file-stat cache to store per-file projected aggregates + per-line-count/offset checkpoints so unchanged-prefix appends skip re-parse | **Medium-high on warm/repeat scans** (the 17–27s case): turns warm scan into stat-checks; no gain on true cold scan. | M | Medium: invalidation correctness (hash chain already helps for journals; need same for plain JSONL: size+mtime+content-hash of prefix) | ccache/make-style manifest pattern; our own cache.go design — inferred |
| 5 | **Line-offset index sidecar** (`.idx`: newline offsets + coarse per-block key bitmap), optionally mmap'd | **Medium on large changed files**: enables parallel chunk parsing + prefix-skip; mmap itself rarely beats `read`+pool on Linux sequential scans. | M | Medium: index maintenance/invalidation; mmap adds SIGBUS edge cases | ripgrep `mmap` vs read discussion; Arrow/Parquet "sidecar index" pattern — best knowledge |
| 6 | **SQLite sidecar for compare/query** (cache dir DB of per-request rows), NOT DuckDB-in-CLI | **Low on scan, high on repeated compare/report**: scan cost unchanged; `compare` becomes SQL instead of re-walk. | M | Medium: schema migration burden; DuckDB Go bindings pull heavy native deps — avoid in CLI. (DuckDB `read_ndjson` / Polars `scan_ndjson` lazy scan with predicate+projection pushdown validates the sidecar/query-layer pattern of row 6 — as an **external analysis tool**, not a Go-CLI embed.) | sqlite ubiquity; DuckDB `read_ndjson` docs + Polars `scan_ndjson` docs (pattern validation, external-tool-only) — **web-verified 2026-10-14** |
| 7 | **`encoding/json/v2` — immediate spike on our toolchain, not future** | **Low-medium, available now**: experimental since Go 1.25 (`GOEXPERIMENT=jsonv2`); Go 1.27 makes v2 the backend for `encoding/json`. Unmarshal substantially faster (Go blog claims up to ~10× in some benches; independent benches ~1.8–2× typical, dataset-dependent, Marshal at parity). Local toolchain is go1.26.8, so plain `encoding/json` does NOT yet ride v2 — but the explicit `encoding/json/v2` API compiles+runs under `GOEXPERIMENT=jsonv2` (verified 2026-10-14). | S | Low-medium: experiment-gated API (build constraints exclude it without `GOEXPERIMENT=jsonv2`); API churn risk until 1.27 stabilizes | Go jsonv2-exp blog; Lemire + ReqFleet independent benches; local toolchain check — **web-verified 2026-10-14** |
| 8 | **simdjson-go / valyala/fastjson zero-alloc tape parsing** | **Medium on narrow projections**: minio/simdjson-go tape parser is GB/s-class (~10× std parse, 40–60% of C++ simdjson); valyala/fastjson zero-alloc no-reflection parser (~538 MB/s large-object bench). Awkward API (tape traversal), weak struct mapping; only if projection is tiny and stable. | M | Medium-high: code complexity, error-model differences | simdjson-go + fastjson repos — **web-verified 2026-10-14** |

## Not worth it (with reasons)

- **jsoniter**: fastest in its era, but the repository is **ARCHIVED (read-only since Dec 15 2025; last release 2021)** with a known-issue backlog; compat risk for a CLI that must parse hostile third-party logs. Rejected — archive status strengthens the earlier maintenance-mode rejection.
- **mmap as primary speedup**: on Linux, sequential `read()` with large buffers + worker pool is typically within noise of mmap; mmap's win is random access into huge files, which we do rarely. Rejected as scan optimization; acceptable as index-access mechanism.
- **Arrow/Parquet columnar rewrite of the corpus**: pays off for repeated analytic queries over stable wide schemas; our schemas are heterogeneous, evolving, third-party-owned. Sidecar SQLite (row 6) captures most of the query benefit at far lower cost. Rejected.
- **Rust sidecar/FFI (serde/simd-json) or Python (orjson/polars) subprocess**: FFI/subprocess boundary (serialization, deployment, jail portability) dwarfs a 2–4× parse win; Go-native options (rows 1–3) get most of the gain. Rejected unless/until profiling shows decode still dominant after rows 1–4 AND the sidecar can own a long-lived daemon (not per-invocation fork). Python specifically rejected: interpreter start + IPC per scan.
- **Full-file content hashing on every scan** (sha256 of GBs to validate cache): more expensive than the parse it guards; use size+mtime+sample-hash tiering instead. Rejected.
- **Core HTTP-attempt ingestion perf work before coverage lands**: optimizing a path with no enabled producers is premature. Rejected ordering, not the technique.

## Streaming / incremental patterns from real projects (what transfers)

- **ripgrep**: literal-prefilter (memchr/SIMD) → regex confirm → only then expensive handling; parallelism by file/chunk with work-stealing. Transfer: our two-phase skim (row 1) + worker pool by file chunk.
- **fd**: parallel directory walk decoupled from stat/processing. Transfer: keep discovery walk separate from parse pool (already the case; don't regress).
- **scc (tokei-class counters)**: per-file single-pass state machines, no full AST. Transfer: per-line minimal state machine for journal chain validation instead of full unmarshal where only sequence/hash fields matter.
- **Loki/Vector/Promtail**: parse-at-edge with label-first extraction, drop/keep decisions before JSON decode; persistent positions (offsets) for tail resumption. Transfer: per-file offset checkpoints (row 4) + key-prefilter drop.
- **LLM-observability tools (Langfuse/LangSmith exporters)**: batch + background flush, never inline with request path. Transfer: `collect` writes summaries incrementally; `compare` never re-scans (feeds row 6).

## Fast-moving — verify before building

- `encoding/json/v2` benchmark deltas on OUR schema (status now verified: experimental since 1.25, v2 backend in 1.27; remaining question is our-schema speedup, not availability).
- `sonic` arch support matrix and `encoding/json` compat gaps (version constraints 1.18–1.27 excl. 1.24.0 verified; still confirm against whichever Go version the build uses).
- `goccy/go-json` latest release and any open correctness issues on `RawMessage`/`Decoder` paths (maintained status verified; release freshness still needs a check at build time).
- DuckDB Go binding size/build tags (only relevant if row 6 is ever reconsidered; `read_ndjson`/Polars `scan_ndjson` confirmed as external-tool pattern only).

## Spike proposals

### Spike A — prefilter + projected decode (rows 1–2)
- Change: line scan with `bytes.Index` cheap-key check → `json.RawMessage` projection of needed fields only; buffer reuse; keep old path behind flag.
- Success criterion: `BenchmarkCollectorScan` wall time down ≥30% AND alloc/op down ≥30% on checked-in large-file fixture, no evidence diff vs baseline (`compare --input` identical).
- Cost: 1–3 days.

### Spike A2 (variant) — explicit `encoding/json/v2` on the projection path (row 7)
- Change: benchmark the collector under the current toolchain (go1.26.8, plain `encoding/json`) vs the explicit `encoding/json/v2` API (build with `GOEXPERIMENT=jsonv2`) for the Spike-A projection path.
- Success criterion: measured unmarshal/alloc delta on `BenchmarkCollectorScan` decides whether v2 becomes the decode layer under Spike A/B; if ~parity on our schema, stay on stdlib until the 1.27 backend flip.
- Cost: hours, gated on a toolchain that supports the experiment (verified: go1.26.8 does).

### Spike B — drop-in parser swap (row 3)
- Change: build-tag-gated `goccy/go-json` (and optionally `sonic` on amd64) behind the Spike-A projection layer; fuzz round-trip on `internal/local/testdata`.
- Success criterion: additional ≥20% over Spike-A baseline on `BenchmarkCollectorScan`, zero golden-diff failures, `go vet`+race clean; else revert to stdlib.
- Cost: 2–4 days including compat triage.

### Spike C — append-aware manifest checkpoints (row 4)
- Change: store per-file `(size, mtime, line-count, prefix-hash, projected aggregates)`; on rescan with grown-only file + matching prefix-hash, parse only the tail; measure live `ElapsedMS` warm.
- Success criterion: warm repeat `collect` on music store down ≥50% in live `ElapsedMS` with identical evidence output; invalidation tests (truncate, rewrite-same-size, journal fork) all pass.
- Cost: 3–5 days; correctness-heavy.

## Sources (annotated; web-verified 2026-10-14)

- Go json v2: experimental since Go 1.25 (`GOEXPERIMENT=jsonv2`); Go 1.27 makes v2 the backend for `encoding/json`. Unmarshal substantially faster — Go blog claims up to ~10× in some benches; independent benches ~1.8–2× typical, dataset-dependent, Marshal at parity:
  - https://go.dev/blog/jsonv2-exp
  - https://lemire.me/blog/2026/08/29/the-new-go-json-api-twice-as-fast-or-1-5x-slower
  - https://reqfleet.com/blog/benchmarking-go-1-27-encoding-json-the-any-trap
- goccy/go-json (actively maintained, drop-in, tracks Go 1.27 semantics): https://github.com/goccy/go-json
- bytedance/sonic (JIT+SIMD, ~5× unmarshal claims, amd64/arm64 only, Go 1.18–1.27 excl. 1.24.0, higher memory, unsafe/asm burden): https://github.com/bytedance/sonic
- json-iterator/go releases (ARCHIVED Dec 15 2025, read-only; last release 2021): https://github.com/json-iterator/go/releases
- minio/simdjson-go (tape parser, GB/s class): https://github.com/minio/simdjson-go ; valyala/fastjson (zero-alloc no-reflection parser): https://github.com/valyala/fastjson
- DuckDB `read_ndjson` (lazy scan, predicate+projection pushdown): https://duckdb.org/docs/lts/data/json/loading_json.html ; Polars `scan_ndjson`: https://docs.pola.rs/user-guide/io/json/
- Local toolchain check (2026-10-14): `go version go1.26.8 linux/amd64`; `encoding/json/v2` compiles+runs under `GOEXPERIMENT=jsonv2`, excluded by build constraints without it (temp module in `$YOLO_DURABLE_DIR` scratch, not in repo).
- Still best-knowledge (carried over, not web-verified): ripgrep memchr+SIMD prefilter essays; ccache manifest/invalidation design; Vector/Loki/Promtail positions + filter-before-parse; sqlite ubiquity; scc/fd transfer patterns; Langfuse/LangSmith batch-flush pattern.

## Verification log (2026-10-14)

- **Verified:** json v2 experimental since 1.25 / v2-backend in 1.27 / benchmark magnitudes (blog up-to-10× vs independent ~1.8–2× typical, Marshal parity); goccy/go-json maintained + tracks 1.27 semantics; sonic arch/version/memory/unsafe caveats; json-iterator/go archived Dec 15 2025, last release 2021; simdjson-go tape GB/s-class + fastjson zero-alloc positioning; DuckDB `read_ndjson` / Polars `scan_ndjson` lazy pushdown as external-tool pattern.
- **Corrected:** json v2 row (was "future/spike only" → toolchain-dependent immediate spike, Spike A2); sonic gain (was recalled 2–4×+ → vendor ~5× unmarshal claims, still speculative on our schema); jsoniter rejection (was "maintenance mode" → archived/read-only, stronger); row 6 (added DuckDB/Polars external-tool validation note); provenance header + this log (were "best-knowledge, no live web access").
- **Still unverified:** all OUR-hot-path magnitudes (rows 1–2 prefilter/projection gains, goccy/sonic/simdjson deltas on our schema); `goccy/go-json` latest release + open `RawMessage`/`Decoder` issues at build time; `sonic` compat gaps against the build Go version; DuckDB Go binding size/build tags; `BenchmarkCollectorScan` baselines (Spikes A/A2/B/C success criteria unchanged).

## Verdicts

- **Adopt next:** Spike A (prefilter + projection) — best gain/risk on our hot paths.
- **New:** Spike A2 (`encoding/json/v2` variant) rides along with Spike A — no reorder of A/B/C. Rationale: local toolchain go1.26.8 already supports the explicit v2 API under `GOEXPERIMENT=jsonv2`, so v2 is a cheap same-sprint measurement, not a future bet; it does not displace the prefilter/projection work that all parser options build on.
- **Shortlist:** Spikes B and C in that order (unchanged).
- **Rejected:** jsoniter (now archived — stronger), mmap-as-speedup, Arrow/Parquet rewrite, Rust/Python sidecar, full-content rehash, attempt-path perf before coverage.

## Spike results (measured 2026-10-14, worker worktree)

Scope: `BenchmarkCollectorScan -count=3 -benchmem` (median) + one live scoped
`collect --home /home/agent/.pi --agent pi` (cold = fresh cache-dir in durable
scratch, warm = rerun; `ElapsedMS` from output JSON). Toolchain go1.26.8
linux/amd64 (i7-8700K, shared jail — host load caveat on all wall times).
Binaries: baseline `78cfd2bb…40cb9b96`, prefilter `bc52bd5b…32e26367d9`
(`$YOLO_DURABLE_DIR/spike-a/`, not in repo). Base commit `d64c4e4`.

| Metric | Baseline | Spike A2 (`GOEXPERIMENT=jsonv2`, measure only, no code change) | Spike A (skim-then-parse prefilter) |
|---|---|---|---|
| Bench median ns/op (`-count=3`) | 29,858,236 (29.86 / 29.68 / 31.91 ms) | 35,047,324 (37.33 / 35.05 / 31.12 ms; **+17.4% wall, noisy**) | 29,526,238 (31.21 / 29.53 / 29.41 ms; **-1.1%**) |
| Bench B/op | ~36.95M | ~29.58M (**-20%**) | ~36.95M (fixture has 0% skippable lines) |
| Bench allocs/op | ~460.4k | ~413.6k (**-10%**) | ~460.4k |
| Live cold `ElapsedMS` (page-cache-hot pair, same 82,511,156 srcBytes) | 2819 ms (parsed 99, matched 2509) | n/a (no binary change) | 3006 ms (parsed 99, matched 2509; **+6.6%, noise — no win**) |
| Live warm `ElapsedMS` | 376 ms | n/a | 126 ms (**not comparable**: live store drifted between runs — 96 reused/3 parsed vs 99 reused/0 parsed) |
| Compat | — | `go test ./internal/local/ ./internal/aggregate/ -count=1` PASS under `GOEXPERIMENT=jsonv2` | `go vet` clean; `go test -race ./internal/local/ -count=1` PASS (with spike code); determinism + privacy tests PASS |

Method notes: the first cold pair (4397 vs 2705 ms) was confounded by OS page
cache (baseline ran disk-cold, spike ran cache-hot) and live-store drift
(+445 KB srcBytes, matched 2483→2508 from the session's own transcript
writes); the reported cold pair re-ran both binaries back-to-back on identical
srcBytes. Warm runs are not comparable for the same drift reason.

Skip-rate analysis (why A is ~no-op): per-agent byte markers derived from the
consume/project/thinking-tree logic skip **0% of real pi lines** (every line
carries `id`/ancestry the Pi thinking tree resolves — dropping any id-line
changes `RequestedSettings` reasons/conflicts), vs 45% lines / 68% bytes on
real codex sessions and 69% / 71% on real claude projects. pprof of the bench
suggests JSON encode/decode dominates CPU in the observed run (`stateInString`
≈14% flat, `appendCompact`/`checkValid` from projection Marshal; profile not
retained), but the prefilter cannot
skip the dominant pi lines — parse cost remains, so the honest conclusion is
that line-skipping is the wrong lever for the pi store; projection/tree-cost
reduction (rows 2/4) is where a pi win would have to come from.

Identity proofs (all with spike code, prefilter ON by default):

- `TestPrefilterOnOffIdentical` (added with spike, reverted with it): scanbench
digests byte-identical cache/nocache × on/off, duplicates/conflicts equal.
- Live pi scope old-vs-new binary, timing fields excluded: **byte-identical**
(3,130,684 bytes each, matched 2509 = 2509).
- Live codex+claude scope old-vs-new: stripped JSON identical (45,644 bytes).
- Kill switch (`Options.NoPrefilter` + `TOKENBADGER_NO_PREFILTER`) verified
end-to-end on scanbench scope (matched 1282 = 1282); invalid marker-less
lines still warn `parse_failure` (unit test); skipped transcript text absent
from caches/aggregates.

Verdicts: **Spike A2: NO-ADOPT** (measure-only; wall regressed noisily, alloc
win alone does not justify experiment-gated API churn — stay on stdlib until
the 1.27 backend flip). **Spike A: NO-ADOPT** (bench -1.1% misses the ≥15%
criterion, live shows no win, identity proofs pass — code reverted, this note
kept). The prefilter design (per-agent markers, `json.Valid` fallback,
kill switch) is recorded here if codex/claude-heavy corpora ever justify
reviving it; for pi-heavy scans prefer Spike B/C direction.

## Spike B results (measured 2026-10-17, worker worktree)

Scope: `BenchmarkCollectorScan` on the checked-in `testdata/scanbench`
fixture (400 KB synthetic corpus). Spike A was reverted, so the Spike-A
baseline is current main (stdlib `encoding/json`). Toolchain go1.26.8
linux/amd64 (i7-8700K, shared jail — host load was high and variable
throughout, so baseline and spike runs were interleaved round-by-round
and compared by median; treat absolute ns/op as load-contaminated, the
paired delta as the signal). Protocol: `-benchtime=5x -count=3
-benchmem`, 3 interleaved rounds per backend = 9 samples each. A clean-main
run before any spike code landed (same flags family, `-benchtime=3x
-count=3`) gave 68.19 / 46.55 / 67.71 ms (median 67.71 ms, ~37.09M B/op,
~461.9k allocs/op) under different host load; the paired table below uses
the default (stdlib) backend of the spike tree as the baseline, whose
`jsonMarshal`/`jsonUnmarshal` seam is a pass-through to `encoding/json`.

Change: every `json.Marshal`/`json.Unmarshal` call in `internal/local`
(non-test) now goes through the `jsonMarshal`/`jsonUnmarshal` seam in
`json_backend_std.go` / `json_backend_goccy.go`. Default build is stdlib,
unchanged; `-tags goccyjson` swaps in `github.com/goccy/go-json v0.11.2`
(fetched cleanly from the module proxy in this jail). All
`json.RawMessage` types remain stdlib types. `sonic` was not tried: it is
optional in the spike proposal and goccy already clears the bar without
sonic's amd64/arm64-only JIT/asm burden.

| Metric (median of 9, range) | Baseline (stdlib) | Spike B (`-tags goccyjson`) | Delta |
|---|---|---|---|
| Bench ns/op | 48,160,757 (42.78–56.54 ms) | 34,095,775 (28.53–41.55 ms) | **-29.2%** |
| Bench B/op | ~37.11M | ~28.31M | -23.7% |
| Bench allocs/op | ~462.0k | ~278.4k | -39.7% |

The ns/op ranges do not overlap (slowest goccy sample 41.55 ms < fastest
stdlib sample 42.78 ms), so the win survives the shared-jail noise.

Correctness (all with spike code):

- `go test -count=1 ./internal/local/` PASS under both default and
  `goccyjson` tags; `go test -race -count=1 ./internal/local/` PASS under
  both tags; `go vet ./...` clean under both tags; `go build ./...`
  exit 0 under both tags.
- Cross-backend parity on the fixture corpus (now covered by the committed
  `TestJSONBackendGoldenParity` in `internal/local/json_backend_parity_test.go`,
  run under both build tags): cold and warm scan result digests byte-identical between
  backends (882,051 bytes each), and cache-file contents identical as a
  set after normalizing only the path-derived file names and stamp
  fields. Zero golden/collect diffs.
- Repo-wide `go test -count=1 ./...`: only failure is
  `TestCurrentQuotaEndpoint` (`cmd/tokenbadger`, quota-plan data), which
  fails identically on a pristine `git archive` of main — pre-existing,
  unrelated to this spike.

Verdict: **Spike B: ADOPT (opt-in)**. The doc criterion is met: -29.2%
median wall (≥20% required) with zero golden-diff failures and vet/race
clean. Adoption stays behind `-tags goccyjson` rather than becoming the
default: the fixture is small and synthetic, the default single-binary /
air-gap build keeps zero third-party dependencies (goccy is not linked
into the default build; `go.mod`/`go.sum` retain it only so the tagged
build resolves), and the stdlib path remains the reference implementation
the parity proof compares against. Revisit making goccy the default only
with a live-store measurement on a real corpus. Reproduction:

```bash
go test -run '^$' -bench BenchmarkCollectorScan -benchtime=5x -count=3 -benchmem ./internal/local/
go test -tags goccyjson -run '^$' -bench BenchmarkCollectorScan -benchtime=5x -count=3 -benchmem ./internal/local/
go test -tags goccyjson -count=1 ./internal/local/
```
