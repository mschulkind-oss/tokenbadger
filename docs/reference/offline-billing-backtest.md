---
title: "Private offline billing backtest system and operator reference"
date: 2026-10-14
status: accepted
stage: CURRENT
verified: 2026-10-14
verified_commit: 30bb423cd8bd4da96b739d07b2fc1c9253e6e80a
covers:
  - engines/bedrock-spend/internal/backtest/
  - engines/bedrock-spend/cmd/billing-backtest/
  - tests/test_bedrock_billing_backtest.py
tags: [billing, offline, private, operations]
summary: "Owned closed-copy export and immutable CUR2 CSV comparison; synthetic controls are not real AWS qualification."
---

# Private offline billing backtest system and operator reference

**Status:** Verified 2026-10-14 against `30bb423`. MEASURED: foreground synthetic closed-copy export and immutable-delivery comparison; independently accepted by Luna for synthetic preparation only. The [dated QA qualification](../offline-billing-backtest-qa.md) owns gate and review evidence. Real host/AWS applicability remains unmeasured.

> **In short:** The foreground command compares saved local observations with a complete, explicitly chosen aggregate billing delivery. It has no acquisition, provider, execution or dashboard API.

**Reads with:** [reviewed AWS limitations](../research/delayed-bedrock-billing.md), [synthetic QA qualification](../offline-billing-backtest-qa.md), [public Usage v1](usage-v1.md). The public contract and existing producer/pricing/accounting schema are unchanged.

## Meaning and applicability

A **cohort** is daily UTC plus an opaque scope, currency and exact compatible model-version, route, tier and billing/pricing-region dimensions. Optional operation/allocation and caller/destination regions remain distinct when declared; meters identify disjoint input, output, cache-read and cache-write quantities, with cache-write TTL constraining the mapping. It is not a request or session invoice. Mappings are always `operator-unverified-assertion`; mechanical matching never proves AWS identity, exclusive account use or complete capture.

Only exact `Usage` USD rows contribute the primary unblended Usage-line subtotal. Public/list and nullable net amounts are separate channels. Every other charge type remains a signed, currency-separated residual, never a paid-final invoice. CUR2 declares numeric source fields DOUBLE; exact rational aggregation preserves CSV spellings without undoing upstream binary precision. Relative ratios are half-even display values, not source precision.

No delivery means `pending`, without absent-delivery no-row flags or unmatched-estimate residuals; an admitted complete delivery with no matched rows means `no-observed-row`. `zero` requires every matched primary amount to be explicitly observed zero: blanks or offsetting nonzero amounts never establish literal zero. Missing amounts retain known partial subtotals and null complete amounts. Incomplete/malformed deliveries refuse publication. A caller-selected revision replaces its whole partition; it is never added to the old receipt. Provisional and revised flags are independent, with no elapsed-time finality rule.

> [!IMPORTANT]
> The persisted reader decodes Event before saved-scope filtering and intentionally has no date predicate to preserve undated/outside counts. The export preflight caps **all actual currently published decoder candidates**, even for a narrow interval. Unrelated unpriced observation, retired and contribution records are not decoder candidates. Larger published datasets produce a v1 export-limit refusal, not a billing mismatch or evidence of missing capture. A future scoped-reader enhancement is separate work; there is no override.

Read-only export does not discover or open producers, reprice, update, report, migrate or checkpoint. The operator must supply a closed standalone owned copy. Sidecars are checked initially, after each database reader closes, and again with final input verification before publication. These bounded hash/stat/integrity/sidecar checks are not a live transactional snapshot or proof no other process can write.

## System flow and invariants

1. **Export saved evidence:** Admit the supplied scope and closed accounting DB, integrity-check and preflight it read-only, then project saved normalized Event tokens and stored Price through the existing scoped reader. Persisted aware Event timestamps determine UTC days; acquisition time, mtime and report timezone never do. Undated and outside-window observations are separate counts. Production export never invokes ingestion, reporting, discovery or pricing.
2. **Admit one whole delivery:** Retain the original manifest bytes and select its column list, file-key list and whole-month endpoints through exact pointers. Admit every listed CSV/CSV.gz file, including empty chunks; validate hashes, sizes, header/period agreement and bounds. No glob, inferred schema, partial prefix or provider calls.
3. **Compare compatible aggregates:** Exact bindings and meter selectors establish conditional matches, not provider verification. Only selected-response facts and stored strict prices are additive. Independent-operation, summary, diagnostic and client estimates remain separate nonadditive evidence. Missing Price/token facts and unmatched selected observations remain visible, never silently promoted to zero or lost.
4. **Verify, then publish:** Recheck all tracked bytes/identities and database sidecars before atomic rooted no-overwrite publication. Cancellation or invalid input leaves no new success artifact and no overwritten prior receipt. V1 does not emit an optional failure receipt; fixed stderr codes are the failure surface.

The interval is nonempty, half-open, with UTC-midnight endpoints inside one monthly partition. A billed interval must fit wholly inside one UTC day and the requested window to match; straddling or coarser rows are residuals, never prorated. Saved local offsets normalize to UTC, so DST cannot alter membership. Every complete revision is caller-selected, not chosen by latest timestamp. Its identity hashes original-manifest bytes plus sorted exact object-key/hash/length associations, excluding local paths and acquisition time. Legitimately repeated-valued rows within one revision still count twice.

Stored catalog revision/mode/rate/assumption evidence is retained without replacing historical prices with current ones. Event/Price token disagreement is diagnosed separately. Currency-separated adjustment counts, known subtotals and missing counters retain the evidence needed to explain partial results. Deltas are billed minus estimate; known partial deltas are distinct from nullable complete deltas. Zero or unknown denominators yield null ratios. A compatible stored price enters once per cohort, not once per meter, and no channel is summed with another channel.

Detailed receipts contain only allowlisted aggregate labels, hashes, technical provenance and bounded code/count diagnostics. Raw source selectors, accounts, payer/principal identifiers and arbitrary provenance references remain private input evidence; unsafe references are projected to hashes. Whole Event/Price/cache objects, request/session/event IDs, prompts, raw usage and freeform notes are not output. Numerical equality never upgrades `coverageComplete` or `invoiceCoverageComplete` from false.

## Why it's this way

| ID | Constraint and reason | Present mechanism |
| :--- | :--- | :--- |
| OQ-B1 | Contradictory AWS request/grain/delay prose cannot establish session charges or time-finality. Usage-only USD and declared DOUBLE precision keep the cost basis honest. | Aggregate daily conditional comparisons, separate public/net/residual channels and persistent unverified mapping/coverage flags. |
| B2 | A synthetic JSON layout is not an AWS manifest schema, and local hashes do not authenticate acquisition. | Original bytes retained with explicit RFC6901 pointers and complete exact file associations. Actual sample compatibility is separately owed. |
| B3 | The saved reader decodes Event before scope rejection; a narrow interval does not bound decoder work. | Read-only predecode byte/row preflight mirrors current publication and independent branches. Keep it aligned with reader changes; a scoped-reader enhancement is separate, not a budget bypass. |

## Build and private workspace

Run build and synthetic tests from the repository; no credentials or host billing inputs are needed:

```bash
go -C engines/bedrock-spend build -o /tmp/billing-backtest ./cmd/billing-backtest
/tmp/billing-backtest --help
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s tests -p 'test_bedrock_billing_backtest.py' -v
```

For actual operator work, choose your own private paths; the examples below are fictional. Execute acquisition/host commands only after separate authorization. Do not run them inside an implementation/test session.

Each recipe below is a contained fail-fast Bash subshell. A nonzero result means **stop**: do not continue to preparation, diagnostics or export, and never reuse a stale destination. Set paths explicitly under a trusted owned private parent; these fictional paths are not host acquisition authority.

```bash
OWNED="$HOME/private-offline-billing"
(
  set -euf -o pipefail
  umask 077
  if test -e "$OWNED" || test -L "$OWNED"; then
    printf '%s\n' 'owned-destination-exists' >&2
    exit 1
  fi
  mkdir -m 700 -- "$OWNED"
  mkdir -m 700 -- "$OWNED/results" "$OWNED/logs" "$OWNED/delivery-a"
  # Logs and all raw inputs stay private. Never attach them to public issues.
)
```

## Closed database copy and diagnostic reads

First stop or otherwise exclude the owning writer using its separately approved lifecycle procedure. Do not blindly copy a live SQLite main file or delete WAL/SHM files. If a transactional backup is needed, let the owning system produce it under separate authority; this tool does not create one. Copy only a verified closed standalone source with no sidecars into the owned root.

```bash
(
  set -euf -o pipefail
  set -C # Exclusive new files, including the DB; no cp-no-clobber success inference.
  umask 077
  : "${OWNED:?new private workspace required}"
  : "${CLOSED_SOURCE:?operator-certified closed standalone source required}"
  if test -e "$OWNED/copy.sqlite" || test -L "$OWNED/copy.sqlite"; then
    printf '%s\n' 'copy-destination-exists' >&2
    exit 1
  fi
  test -d "$OWNED"
  test ! -L "$OWNED"
  test -O "$OWNED"
  test "$(stat -c '%a' -- "$OWNED")" = 700
  test -d "$OWNED/logs"
  test ! -L "$OWNED/logs"
  test -O "$OWNED/logs"
  test "$(stat -c '%a' -- "$OWNED/logs")" = 700
  test -f "$CLOSED_SOURCE"
  test ! -L "$CLOSED_SOURCE"
  test -O "$CLOSED_SOURCE"
  for suffix in -wal -shm -journal; do
    test ! -e "$CLOSED_SOURCE$suffix"
    test ! -L "$CLOSED_SOURCE$suffix"
  done
  stat -c '%d:%i:%s:%Y:%Z:%a:%u' -- "$CLOSED_SOURCE" > "$OWNED/logs/source-before.stat"
  sha256sum -- "$CLOSED_SOURCE" > "$OWNED/logs/source-before.sha256"
  # Read-only original diagnostics; no checkpoint, writable reopen or repair.
  sqlite3 -readonly "$CLOSED_SOURCE" 'PRAGMA integrity_check;' \
    > "$OWNED/logs/source-integrity.txt" 2>&1
  test "$(cat "$OWNED/logs/source-integrity.txt")" = ok
  sqlite3 -readonly "$CLOSED_SOURCE" 'PRAGMA application_id; PRAGMA user_version;' \
    > "$OWNED/logs/source-metadata.txt" 2>&1
  for suffix in -wal -shm -journal; do
    test ! -e "$CLOSED_SOURCE$suffix"
    test ! -L "$CLOSED_SOURCE$suffix"
  done
  # Bash noclobber opens the destination exclusively, even if another file appears.
  cat -- "$CLOSED_SOURCE" > "$OWNED/copy.sqlite"
  chmod 600 "$OWNED/copy.sqlite"
  sha256sum -- "$OWNED/copy.sqlite" > "$OWNED/logs/database-before.sha256"
  test "$(cut -d ' ' -f 1 "$OWNED/logs/source-before.sha256")" = \
    "$(cut -d ' ' -f 1 "$OWNED/logs/database-before.sha256")"
  stat -c '%d:%i:%s:%Y:%Z:%a:%u' -- "$OWNED/copy.sqlite" > "$OWNED/logs/database-before.stat"
  sqlite3 -readonly "$OWNED/copy.sqlite" \
    'PRAGMA integrity_check; PRAGMA application_id; PRAGMA user_version;' \
    > "$OWNED/logs/database-diagnostics.txt" 2>&1
  test "$(head -n 1 "$OWNED/logs/database-diagnostics.txt")" = ok
  sqlite3 -readonly "$OWNED/copy.sqlite" 'PRAGMA application_id; PRAGMA user_version;' \
    > "$OWNED/logs/database-metadata.txt" 2>&1
  cmp "$OWNED/logs/source-metadata.txt" "$OWNED/logs/database-metadata.txt"
  sqlite3 -readonly "$OWNED/copy.sqlite" \
    "SELECT length(CAST(value AS BLOB)) FROM settings WHERE key='update_state';" \
    > "$OWNED/logs/cache-size.txt" 2>&1
  for database in "$CLOSED_SOURCE" "$OWNED/copy.sqlite"; do
    for suffix in -wal -shm -journal; do
      test ! -e "$database$suffix"
      test ! -L "$database$suffix"
    done
  done
  sha256sum -- "$CLOSED_SOURCE" > "$OWNED/logs/source-after.sha256"
  cmp "$OWNED/logs/source-before.sha256" "$OWNED/logs/source-after.sha256"
  stat -c '%d:%i:%s:%Y:%Z:%a:%u' -- "$CLOSED_SOURCE" > "$OWNED/logs/source-after.stat"
  cmp "$OWNED/logs/source-before.stat" "$OWNED/logs/source-after.stat"
  sha256sum -- "$OWNED/copy.sqlite" > "$OWNED/logs/database-verified.sha256"
  cmp "$OWNED/logs/database-before.sha256" "$OWNED/logs/database-verified.sha256"
  stat -c '%d:%i:%s:%Y:%Z:%a:%u' -- "$OWNED/copy.sqlite" > "$OWNED/logs/database-verified.stat"
  cmp "$OWNED/logs/database-before.stat" "$OWNED/logs/database-verified.stat"
)
```

The nested Go accounting DB is required, not the Python oracle DB. Inspect the retained original/copy schema metadata before export; equality alone does not make an unsupported schema valid, and the exporter independently refuses it. Failed integrity/schema, copy-identity or sidecar checks mean obtain a new legitimate copy; never repair this input in place. Diagnose aggregate phase/counters in the private receipt rather than dumping events, identifiers, raw usage or whole cache state into a shared terminal/log.

## Separately authorized immutable delivery collection

Use one complete CUR2 CSV/CSV.gz manifest execution, not a partial prefix or an accumulation of revisions. Account export configuration, actual manifest shape, delivery consistency and unit/model/region mappings are **unverified on real AWS**. The retained synthetic originals are not AWS samples or a manifest schema. Parquet, legacy CUR and Cost Explorer are unsupported.

The following operator commands read an explicitly supplied object only. They do not configure exports or credentials. Set the already-authorized profile/bucket/exact original manifest key yourself; never copy credentials into sidecars or logs.

```bash
(
  set -euf -o pipefail
  set -C
  umask 077
  : "${OWNED:?new private workspace required}"
  if test -e "$OWNED/delivery-a/original-manifest.json" || test -L "$OWNED/delivery-a/original-manifest.json"; then
    printf '%s\n' 'manifest-destination-exists' >&2
    exit 1
  fi
: "${AWS_PROFILE:?existing approved profile required}"
: "${BILLING_BUCKET:?explicit approved bucket required}"
: "${MANIFEST_KEY:?exact immutable execution manifest key required}"
aws --profile "$AWS_PROFILE" s3api head-object \
  --bucket "$BILLING_BUCKET" --key "$MANIFEST_KEY" \
  > "$OWNED/logs/manifest-head-before.json"
aws --profile "$AWS_PROFILE" s3api get-object \
  --bucket "$BILLING_BUCKET" --key "$MANIFEST_KEY" \
  "$OWNED/delivery-a/original-manifest.json" \
  > "$OWNED/logs/manifest-get.json"
aws --profile "$AWS_PROFILE" s3api head-object \
  --bucket "$BILLING_BUCKET" --key "$MANIFEST_KEY" \
  > "$OWNED/logs/manifest-head-after.json"
cmp "$OWNED/logs/manifest-head-before.json" "$OWNED/logs/manifest-head-after.json"
sha256sum "$OWNED/delivery-a/original-manifest.json" \
  > "$OWNED/logs/original-manifest.sha256"
)
```

Privately inspect the original JSON and retained export configuration. Select exact [RFC6901 JSON pointers](https://www.rfc-editor.org/rfc/rfc6901) to unique column/header strings, unique data object-key strings and aware monthly period endpoints. Supply those pointers explicitly; there is no inferred schema or wildcard selection. A failed pre/post check requires discarding that acquisition and starting a new complete immutable execution, not selecting convenient unchanged chunks.

For each **exact selected data object key**, choose a distinct confined owned filename, and perform the same pre/head → get-object → post/head comparison. This loop consumes a privately inspected tab-separated inventory of exact object key and safe local filename; it does not discover files or guess manifest pointers:

```bash
(
  set -euf -o pipefail
  set -C
  umask 077
# data-objects.tsv is operator-authored from the selected original-manifest array.
# Use simple local filenames without slashes, tabs or newlines; no aliases.
while IFS=$'\t' read -r object_key local_name; do
  case "$local_name" in ''|.*|*[!A-Za-z0-9._-]*) exit 1;; esac
  test ! -e "$OWNED/delivery-a/$local_name"
  test ! -L "$OWNED/delivery-a/$local_name"
  aws --profile "$AWS_PROFILE" s3api head-object \
    --bucket "$BILLING_BUCKET" --key "$object_key" \
    > "$OWNED/logs/$local_name-head-before.json"
  aws --profile "$AWS_PROFILE" s3api get-object \
    --bucket "$BILLING_BUCKET" --key "$object_key" \
    "$OWNED/delivery-a/$local_name" > "$OWNED/logs/$local_name-get.json"
  aws --profile "$AWS_PROFILE" s3api head-object \
    --bucket "$BILLING_BUCKET" --key "$object_key" \
    > "$OWNED/logs/$local_name-head-after.json"
  cmp "$OWNED/logs/$local_name-head-before.json" "$OWNED/logs/$local_name-head-after.json"
done < "$OWNED/data-objects.tsv"
)
```

Independently verify the inventory equals the complete selected original-manifest key set, with no extras/duplicates/missing files, including empty chunks. Retain acquisition/configuration/maturity evidence privately; ETag/head comparison and local SHA256 are consistency checks, not proof of authentic AWS provenance or atomic cross-file acquisition.

## Scope, pointer and hash preparation

The [private document shapes](#private-document-shapes) and owning `internal/backtest` types define version1 inputs and receipts. Use the [SYNTHETIC scope](../../engines/bedrock-spend/internal/backtest/testdata/scope.json) and [delivery sidecar](../../engines/bedrock-spend/internal/backtest/testdata/delivery-a.json) only as shape examples, never as real account/model/unit authority.

Explicitly declare the saved local source selectors and account/cohort assertion, exact raw meter selectors and token multipliers, model version, route/tier and billing region. Keep caller/destination regions distinct when declared. Record declaration time/reference and unverified status. Missing/ambiguous/conflicting mappings stay unmatchable. Inspect actual meter/unit/SKU/operation definitions instead of inventing multipliers from a description. Four token components are disjoint; cache-write TTL refines the parent count, never adds another count.

After writing your original-manifest pointer and exact file associations into a **new** sidecar, fill only hashes and lengths from owned bytes. This is adapter metadata, not a financial oracle:

```bash
(
  set -euf -o pipefail
  set -C
  umask 077
python3 - "$OWNED" <<'PY'
import hashlib, json, pathlib, sys
root = pathlib.Path(sys.argv[1]).resolve(strict=True)
path = root / 'delivery-a.json'
d = json.loads(path.read_text())
def payload(relative):
    p = root / relative
    if p.is_symlink() or not p.is_file() or not p.resolve().is_relative_to(root):
        raise SystemExit('unsafe input')
    return p.read_bytes()
d['manifest']['sha256'] = hashlib.sha256(payload(d['manifest']['path'])).hexdigest()
for f in d['files']:
    b = payload(f['path'])
    f.update(sha256=hashlib.sha256(b).hexdigest(), bytes=len(b))
# Exclusive new output preserves the inspected sidecar; operator chooses it below.
with (root / 'delivery-a-hashed.json').open('x') as out:
    json.dump(d, out, indent=2)
PY
)
```

The command additionally refuses traversal, symlinks in any component, nonregular/unowned or changing files, duplicate JSON/header keys, period/header conflicts, unsupported versions and malformed numeric/time evidence. Local paths and acquisition time do not enter revision identity; the original manifest hash and sorted exact object-key/hash/bytes associations do.

## Private document shapes

These are private adapter documents, not public Usage v1 or an AWS JSON schema. Every document has integer `version:1` and one distinguishing `kind`. The authoritative field definitions are in [`internal/backtest` types](../../engines/bedrock-spend/internal/backtest/types.go); the [admission code](../../engines/bedrock-spend/internal/backtest/cur2.go) defines supported logical CSV columns. Unknown versions, duplicate JSON keys and malformed required values refuse, rather than selecting a convenient interpretation.

| Document / kind | Shape and responsibility |
| :--- | :--- |
| Scope / `offline-billing-scope` | `interval:{start,end}`, explicit `localScope:{workspaceRoots,nativeRoots}`, `bindings`, `meters`, `provenance`. At least one saved source selector; no default account or discovered scope. |
| Binding | Opaque `label`, private `usageAccount`, exact `local:{provider,model,route,tier}`, canonical `dimensions` and provenance. Usage account is not payer, CLI profile, inference profile or conversation session. |
| Meter | Exact `source:{productCode,usageType,operation,sku,unit}`, canonical dimensions, `meter`, decimal-string `tokenMultiplier`, nullable `cacheWriteTTL`, `unitProvenance` and provenance. An empty optional selector matches absence, not any value. Ambiguous/conflicting bindings have no arbitrary winner. |
| Estimate / `offline-billing-estimate` | Interval/cutoff, `source:{databaseHash,scopeHash,closedAcknowledged,integrity}`, cache phase/completeness and safe diagnostics, undated/outside counts, cohorts, `unmatchedSelected` and nonadditive role/client evidence. Cache completeness is not capture completeness. |
| Estimate cohort | Aggregate key, four-meter token/missing objects, pricing known/nullable complete USD, partial/priced/unpriced/excluded/zero counts and safe catalog/mode/rate provenance with separate Price token/mismatch evidence. |
| Delivery / `offline-billing-delivery` | `partition`, `manifest:{path,sha256,columnsPointer,filesPointer,periodStartPointer,periodEndPointer}`, exact `files:[{objectKey,path,sha256,bytes}]`, explicit logical-name→header `columns`, configuration, nullable execution, acquisition time, maturity and provenance. |
| Comparison / `offline-billing-comparison` | Interval/partition, estimate/scope/revision hashes, assertion provenance, source precision/basis, billing state/flags, cohorts, signed residuals, retained cache/nonadditive/unmatched-selected evidence and nullable `revisionChange`. Both coverage flags remain false. |
| Amount channel | Decimal strings `estimateKnown`/`billedKnown`, nullable `estimateComplete`/`billedComplete`, nullable `knownDelta`/`completeDelta`/`relativeDelta`, observed row and missing counts. Meter channels use quantities; unblended/public/net use their separate amount bases. |
| Residual / revision | Exact line-type→currency signed subtotals plus adjustment/missing counts, unmatched billing/estimate facts and outside rows. Replacement records prior receipt/revision and current revision hashes with null-safe delta changes, including removed cohorts. |

All provenance supplies `declaredAt`, supporting `reference` and `verification:operator-unverified-assertion`, including unit provenance. Canonical output labels are bounded technical strings, not raw identifiers. Missing dimensions or unit evidence cannot be repaired by fuzzy names, description parsing or a price-derived billed amount.

Delivery configuration names `COST_AND_USAGE_REPORT` and `DAILY` or `HOURLY`; matching remains whole daily UTC. Maturity is `provisional` or `unspecified`, independent of the revised flag. The selected original period must be exactly the declared whole UTC month and contain the scope interval. Required logical columns cover bill/usage period, usage account, service/meter/operation, quantity, currency, line type, unblended cost and unit. Optional public/net, product-map/SKU and invoice/payer fields require explicit header mappings; no implicit product-map dimensions or public/net fallback. Duplicate mapped/header names, absent required columns and conflicting file schemas reject admission.

Before hashing, privately write `scope.json` and a new delivery declaration from the shape examples. For the manifest, record pointers to arrays of unique header strings and unique data object-key strings, plus aware period strings. Record every selected object key exactly once with its confined path; inventory equality includes empty chunks. Use RFC6901 escaping (`~0`, `~1`), never wildcard pointers. Preserve separately authorized configuration/acquisition evidence; the command validates consistency, not AWS authenticity or atomic multi-object acquisition. Collect B in a new delivery directory/declaration with its own complete inventory before using `--prior`.

## Export, comparison and replacement

```bash
(
  set -euf -o pipefail
  set -C
  umask 077
/tmp/billing-backtest export --input-root "$OWNED" --database copy.sqlite \
  --scope scope.json --ack-closed --out-dir "$OWNED/results" --out estimate.json \
  > "$OWNED/logs/export.stdout" 2> "$OWNED/logs/export.stderr"
sha256sum "$OWNED/copy.sqlite" > "$OWNED/logs/database-after.sha256"
cmp "$OWNED/logs/database-before.sha256" "$OWNED/logs/database-after.sha256"
/tmp/billing-backtest compare --input-root "$OWNED" --scope scope.json \
  --estimate results/estimate.json --delivery delivery-a-hashed.json \
  --out-dir "$OWNED/results" --out comparison-a.json \
  > "$OWNED/logs/compare-a.stdout" 2> "$OWNED/logs/compare-a.stderr"
# Omit --delivery for pending, not a zero-dollar receipt.
# Collect B as a separate complete immutable execution and hashed sidecar first.
/tmp/billing-backtest compare --input-root "$OWNED" --scope scope.json \
  --estimate results/estimate.json --delivery delivery-b-hashed.json \
  --prior results/comparison-a.json --out-dir "$OWNED/results" --out comparison-b.json \
  > "$OWNED/logs/compare-b.stdout" 2> "$OWNED/logs/compare-b.stderr"
)
```

Inspect the private receipt: known-versus-complete deltas, missing counters, unpriced/partial/excluded/zero observations, nonadditive roles/client evidence, stale diagnostics, Price-token mismatch evidence, mapping residuals and currency-separated adjustments. A stored price enters once per compatible cohort, not once per meter. An empty result never implies complete capture or a free bill. Prior compatibility requires the same estimate/scope hashes, interval and partition; changed deltas describe replacement, not cumulative usage. Existing receipt filenames cannot be overwritten; retain both versions.

## Failure handling and code map

Exit0 publishes a completed receipt, including pending/partial/unmatchable. Exit2 is a flag/schema/version error. Exit1 is I/O, integrity, changed-input, bounds, cancellation or publication failure. Stdout/stderr use fixed codes/counts, never raw paths, accounts or amounts. Inspect only private owned inputs/logs to repair the stated cause. Do not retry by raising budgets, bypassing sidecars, altering an old receipt or subtracting arbitrary invoice adjustments.

| Mechanism | Owning package / symbol |
| :--- | :--- |
| Foreground flags and safe status | `internal/backtest.Run`, command `billing-backtest` |
| Closed coherence and bounded decoder candidates | `internal/backtest.export`, `preflightUsage`, existing `spend.OpenReadOnly` / `VisitUsage` |
| Confined immutable admission | `internal/backtest.inputs`, `admit`, `streamDelivery` |
| Exact separate arithmetic and replacement | `internal/backtest.decimal`, `compare`, `revisionChange` |
| Private atomic no-overwrite output | `internal/backtest.publish` |

## Current values

These are fixed v1 applicability limits, not AWS service limits; definitions live in `internal/backtest`.

| Value | Setting |
| :--- | :--- |
| Combined logical input (including DB), decompressed payload and output | 64 MiB each per invocation |
| Actual Event decoder candidates / estimate-plus-CSV rows | 100,000 |
| JSON/CSV/usage record and metadata document | 1 MiB |
| Aggregate keys | 10,000 |
| Decimal spelling / exponent magnitude | 128 characters / 18 |
| Private output directory / files | Existing owned0700 / atomic0600 |
| Public/backend/producer/schema changes | None |

## Later operator sequence and private LOG

These steps are **later-user-only**, after explicit authority for each real source. The recipes above document the copy/acquisition/preparation/export sequence: closed-copy, preparation, export and comparison behavior was exercised only with synthetic inputs, while AWS acquisition remains unexecuted, untested and unverified; do not execute acquisition or host lifecycle commands during documentation or synthetic QA. Use Bash and a separately available read-only `sqlite3` CLI; availability is not permission to access a host DB.

1. Build/help and run synthetic tests without credentials using the first fence. Create a fresh owned workspace using the workspace fence; never reuse an existing or dangling destination.
2. Separately stop/exclude the owning writer, explicitly set `CLOSED_SOURCE`, and run the entire closed-copy fence. Review private original/copy integrity, schema metadata and unchanged hash/stat/sidecar diagnostics. Any nonzero stage means stop; do not checkpoint, repair or delete sidecars.
3. Under separately approved AWS read authority, supply exact profile/bucket/manifest key and run the original-manifest fence. Privately inspect configuration/JSON, author the exact inventory, fetch each selected file and check complete inventory equality. No export/profile/logging/tag configuration is authorized by these examples.
4. Privately author exact scope/meter/unit/model/region provenance and the declaration/pointers; run the hash-preparation fence. Do not treat fake fixture values as real mappings or rates.
5. Export, compare A, and only after collecting/hashing a separate complete B, compare B with A as prior. The existing export fence logs each stage privately. Pending is available by omitting delivery and prior, not by inventing an empty bill.

For a private build/help and command transcript instead of the example `/tmp` executable, run the following **after** the new workspace and prepared inputs. `REPO` is an explicitly selected checkout. `LOG` is a new private file, not a public terminal dump; the existing diagnostic files remain the DB receipt. This alternate sequence uses the same supported CLI, with a private executable path; it does not acquire anything.

```bash
(
  set -euf -o pipefail
  set -C
  umask 077
  : "${REPO:?explicit checkout required}"
  : "${OWNED:?new private workspace and prepared inputs required}"
  test -d "$OWNED/logs"
  test ! -L "$OWNED/logs"
  test -O "$OWNED/logs"
  test "$(stat -c '%a' -- "$OWNED/logs")" = 700
  LOG="$OWNED/logs/operator.log"
  test ! -e "$LOG"
  test ! -L "$LOG"
  exec > "$LOG" 2>&1 # Noclobber creates the private log exactly once.
  chmod 600 "$LOG"
  mkdir -m 700 -- "$OWNED/bin"
  go -C "$REPO/engines/bedrock-spend" build -o "$OWNED/bin/billing-backtest" ./cmd/billing-backtest
  "$OWNED/bin/billing-backtest" --help
  "$OWNED/bin/billing-backtest" export --input-root "$OWNED" --database copy.sqlite \
    --scope scope.json --ack-closed --out-dir "$OWNED/results" --out estimate.json
  sha256sum "$OWNED/copy.sqlite" > "$OWNED/logs/database-after.sha256"
  cmp "$OWNED/logs/database-before.sha256" "$OWNED/logs/database-after.sha256"
  "$OWNED/bin/billing-backtest" compare --input-root "$OWNED" --scope scope.json \
    --estimate results/estimate.json --delivery delivery-a-hashed.json \
    --out-dir "$OWNED/results" --out comparison-a.json
  # B must already be separately collected, fully inventoried and hashed.
  "$OWNED/bin/billing-backtest" compare --input-root "$OWNED" --scope scope.json \
    --estimate results/estimate.json --delivery delivery-b-hashed.json \
    --prior results/comparison-a.json --out-dir "$OWNED/results" --out comparison-b.json
)
```

Choose either export sequence once, not both: existing result/log filenames refuse replacement. Inspect detailed private JSON and LOG only inside the trusted owned workspace; stdout success is only `completed receipts=1`, not proof of real matching, complete capture or invoice reconciliation. Do not publish raw DBs, original manifests, sidecars, inventory, input mappings or logs.

## Remaining qualification

Permanent controls use invented prices and literal source-shaped SYNTHETIC deliveries. Go/Python estimator parity proves estimator wiring, not billing truth. No real account export, manifest sample, acquisition, capture coverage, mapping, private rate, invoice or host acceptance has been validated by these controls. Obtain separate operator authority and evidence before making real-data claims. Independent code acceptance covers only this synthetic preparation. The completed design and plan are retired into this reference and the dated QA receipt; real-data/host qualification remains separately owned. [Roadmap priorities6/7](../../roadmap.md#priority-order), including the verified default application and safe host upgrade, are still owed. Final documentation/link acceptance remains the parent’s separate review gate, not a claim made by this reference.
