---
title: "Provider quota capture backend"
date: 2026-10-09
status: accepted
stage: CURRENT
next: "Maintain integrated lifecycle and cached routes; verify host provider behavior only after authorization"
tags: [interface, quota]
summary: "Read-only cached provider allowance observations and private append-only history."
---

# Provider quota capture backend

The package [`internal/quota`](../../internal/quota/) owns a cancellable serial
sampler. It records provider allowance observations and errors, not token usage,
invoices, spend totals, account identity, provider liveness or reconstructed
consumption. Its browser-facing methods only return immutable cached bytes; a GET
caller does not read credentials, scan history, write storage or contact a provider.

## Go API and lifecycle

`quota.Start(ctx, quota.Options) *quota.Service` returns with a loading snapshot and
starts immediately in the background. It accepts `StateDir`, `HomeDir`,
`ClaudeConfigDir`, trusted `WorkspaceRoots`, `Demo`, `Interval`, `Timeout` and an
optional `Now` clock. Defaults are a private user-cache state directory, 60-second
sampling, 15-second provider timeout and the user home / `CLAUDE_CONFIG_DIR`
locations. The sampler does not depend on an active browser view.

- `(*Service).JSON() []byte` returns the current schema-version-1 snapshot.
- `(*Service).HistoryJSON() []byte` returns recent retained observations.
- `(*Service).Close() error` cancels in-flight work, waits for the worker and
  returns only a sanitized storage error.
- `quota.Initial(mode, status)` returns a correctly shaped empty snapshot.
- `quota.Demo(now)` returns an empty explicitly synthetic snapshot; `Start` with
  `Demo` performs no credential, journal or provider I/O.

The package is under `internal/`; this is an integration seam within Agent
Activity, not a second command or collector. The internal sampler interface is
injectable by package tests and accepts synthetic results only. Claude is the
only implemented adapter. The account and observation types are provider-neutral
for future adapters; there is no claim that the unsupported providers are
currently sampled.

## Observations and retained evidence

Each Claude credential source receives a safe label (`Claude credential source N`)
and an account key derived from its canonical credential path. `identity` remains
`unverified`; a file path cannot prove which user or organization is active.
Discovery checks a maximum of 16 deterministic configured, home/shared and trusted
workspace candidates. Credential files are reread before each sampling cycle,
including token rotation. OAuth `accessToken` is used only in an in-memory request;
refresh tokens are ignored, credentials are never copied or rewritten, and equal
access tokens are sampled once per cycle while preserving their distinct source
rows. Native Keychain and API-key quota are unsupported.

The adapter uses one fixed HTTPS GET to `api.anthropic.com/api/oauth/usage`,
refuses redirects and environment proxies, keeps TLS verification enabled, applies
a 15-second timeout and reads at most 64 KiB of successful response data. Error
bodies and provider exception text are not read or retained. Every top-level key whose value is an object carrying at least one window field
(`utilization`, `resets_at`, `available`, `limit`, `remaining`, `unit`,
`limit_dollars`, `used_dollars`, `remaining_dollars`) is recorded as a window,
up to 64 per observation. The six known ids (`five_hour`, `seven_day`,
`seven_day_sonnet`, `seven_day_opus`, `seven_day_oauth_apps` and
`seven_day_cowork`) keep fixed labels and may also be `null`, which is an unknown
window. An unknown id must match `^[a-z][a-z0-9_]{0,63}$` and gets a derived
label: `five_hour` and `seven_day` prefixes become "5-hour" and "7-day", and the
other underscore-separated words are title-cased (`seven_day_fable` is "7-day
Fable"; `fable_weekly` is "Fable Weekly"). Known ids are listed first, then
unknown ids, each group sorted by id. Other top-level keys (except
`extra_usage`) are ignored, never as errors; their names, not values, are
recorded on the observation as a sorted `ignoredKeys` list of at most 32 names
that match the same pattern, with `ignoredKeysOmitted` counting the rest. Both
fields are omitted when empty, so older journal lines load unchanged.

Windows are also found one level down. A top-level key whose value is an array of
objects becomes one window per element that carries a window field and a usable
identifier (the first of `id`, `key`, `name`, `kind`, `type`, `model` and `scope`
whose value is a string matching `^[A-Za-z0-9][A-Za-z0-9_. -]{0,63}$`). A
top-level object whose values are objects carrying window fields becomes one
window per such child, identified by the child key. The id is
`<topkey>.<identifier>` with the identifier lowercased and spaces, dots and
dashes turned into underscores (`limits.fable_weekly`); it must stay within 64
characters or the element is skipped, and the first of two equal ids wins. The
label is the top key's derived label followed by the identifier's title-cased
words (`Limits Fable Weekly`). Nested windows follow the known and top-level
unknown windows, sorted by id, under the same 64-window cap, and their edges
work like any other window's. Elements without a window field produce no
window. A top-level key that yielded nested windows is not listed in
`ignoredKeys`.

A window's usage is its `utilization`, or its `percent` when `utilization` is
absent (same rule: a number, not negative). The top-level `limits` list gets
specific handling because the provider reports its newer bars there. An entry's
`kind` names it: the id is `limits.<kind>` and the label is `Session` for
`session`, `Weekly (all models)` for `weekly_all`, `Weekly (scoped)` for
`weekly_scoped`, and the title-cased kind for anything else. When the entry's
`scope` is a non-null string, or an object whose first present field among
`model`, `model_family`, `name`, `id`, `key`, `kind`, `type`, `label` and
`display_name` is a string, and that string matches
`^[A-Za-z0-9][A-Za-z0-9_. :-]{0,63}$`, the id gains a suffix (`.fable`: the value
lowercased, each run of other characters turned into `_`) and the label names
the scope (`Weekly (Fable)`; other kinds read `Session (Fable)`). Two entries
with the same id get `_2`, `_3` in input order. An entry without a usable `kind`
falls back to the generic rule above. `is_active`, `severity` and `group` are
not recorded: `is_active` does not mean the quota is unavailable, which is what
a window's `available` shows.

The provider names no model for an unscoped `weekly_scoped` bar, so the owner can
label it in the profile instead of the code guessing. The optional profile object
`quotaLabels` maps a window id to a display label
(`{"quotaLabels": {"limits.weekly_scoped": "Weekly (Fable)"}}`). A window whose id
equals a key exactly gets that label, for any provider; the id is unchanged and
windows with no matching key keep their derived label. The override is applied when
the service records an observation, so it shows in the quota snapshot and in the
observations persisted from then on. Observations already stored keep the label they
were written with, and the profile is read at server start, so a change needs a
restart. Keys are 1 to 96 bytes, labels 1 to 64 characters after trimming with no
control characters, at most 32 entries; anything else fails profile load with an
error naming `quotaLabels`.

`weekly_scoped_shares` entries refer to a `limits` position through
`limit_index` (the position in the list as sent, including entries that became no
window). The matching window gains `allowancePercentOfWeekly` and
`usedPercentOfWeekly` (from `allowance_percent_of_weekly` and
`used_percent_of_weekly`; non-negative numbers, omitted from the journal when
absent). An index that matches no window is ignored. A change in either value
produces a `usage_changed` edge, with no delta unless utilization itself moved.
The frontend does not show these two numbers yet.

`ignoredShape` exists so that a window the parser cannot yet recognize can be
located without recording the provider's answer. For every top-level key that is
not a window, the known `extra_usage` or a nested-window source, and for every
key that yielded nested windows, it maps a path to a type: `object`, `array[N]`
(length shown up to `100+`), `number`, `bool`, `null`, and `string`,
`string:timestamp` (an RFC 3339 time) or `string:empty` for strings. Object
children appear as `key.child`, to four levels of keys. An array's elements (the
first 64 of each) are described together as `key[]` and `key[].child`: a path
whose type differs between elements lists the sorted distinct types joined with
`|` (`limits[].scope = null|object`, with `limits[].scope.model` for the object
variant), and if the elements themselves differ in type, `key[]` reads `mixed:`
followed by the sorted types. It holds names and types
only: no string text and no number is ever recorded. A key name that does not
match `^[A-Za-z_][A-Za-z0-9_]{0,63}$` is written as `<key>`. At most 256 paths are
kept and `ignoredShapeOmitted` counts the rest. Both fields are omitted when
empty. Because the shape rarely changes, the service writes it on the first
successful observation of each run for a source and afterwards only when it
differs from the previous one, so an observation without `ignoredShape` means
"unchanged", not "none". Other unknown fields and arbitrary labels are dropped. Missing/invalid known
fields produce an invalid-response gap rather than fabricated zero values.

Each success or failed attempt is appended and fsynced in private daily JSONL
segments. Errors have empty windows and null `extraUsage`; a failure does not
replace the current or previous successful observation. Baselines are per process
run. Deltas require two known utilization percentages, known resets within one
second and no intervening failed observation. A first failure opens one gap; a
recovery closes it; missed time while stopped is not reconstructed. Reset changes
preserve the provider-reported time and are not claims of a rollover.

### Historical evidence and bounded API

The private journal is append-only and is **not automatically pruned**. This is an
approved historical-evidence override: seven days and 10,000 observations bound
startup replay, in-memory history and API output; they do not delete older durable
records. History JSON is at most 4 MiB and the snapshot at most 1 MiB. Startup reads
at most 16 MiB of journal data, skips malformed lines with fixed diagnostics, and
never uses old observations as fresh state or compares across process runs. Bounds
set the response `truncated` flags. The journals can therefore grow with use; a
future storage-maintenance decision must preserve older evidence or make any
removal explicit rather than silently applying response limits to disk.

Files and state directories must be owned by the current user, private, regular,
non-symlink targets; hard-linked files, unsafe credential targets and group/other
writable credentials are refused. An exclusive nonblocking lock in the default
quota state directory applies even when `StateDir` is explicit. It covers other
TokenBadger instances, not unrelated external pollers or other machines.
The existing separate host quota watcher is outside this lock. This package's
synthetic tests and acceptance never call a provider; integrating or wiring this
service does not stop an already-running external watcher. The integration owner
must coordinate that watcher before starting the app live to avoid duplicate
polling.

Storage failure stops this sampler and publishes unavailable state; it does not
change the separate activity or usage collectors.

### Readings as a series

`tokenbadger activity quota series` prints the retained readings in a shape for
charting. It reads the journal only: it takes no lock, reads no credential, asks
no provider and works while `serve` runs. It is the same seven days and 10,000
observations that bound the history route, without that route's 4 MiB limit on
the encoded answer; six days of two accounts is about 120 KB.

| Flag | Default | Meaning |
| :--- | :--- | :--- |
| `--profile` | The default profile path | Profile whose state directory holds the journal |
| `--format` | `table` | `table` or `json` |
| `--from`, `--to` | All retained readings | RFC 3339 instants: inclusive start, exclusive end |
| `--window` | Every window | One window id, such as `five_hour` or `seven_day` |

A bad flag or value is a usage failure (exit 2). An empty or missing journal is
an answer with no accounts, not a failure.

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `schemaVersion` | number | `1` |
| `generatedAt` | instant | When the answer was assembled |
| `range` | object | The `from` and `to` asked for; null for an open end |
| `retentionDays` | number | How far back readings are read |
| `truncated` | boolean | The journal holds more than was read |
| `accounts` | array | One entry per account with a successful reading in range: `provider`, `accountKey`, `accountLabel`, `at` and `windows` |
| `at` | array of instants | The time of each successful reading, oldest first. Failed readings are left out |
| `windows` | array | One entry per window that reported a percentage: `id`, `label` (with the profile's own labels applied), `percent`, `resets` and `edges` |
| `percent` | array | The reported utilization at each reading, aligned by index with `at`; null where that reading did not report the window |
| `resets` | array | In order, `index` and `resetsAt`: the reading from which each reported reset time holds. Every entry after the first is a **reset edge**: the window rolled over, or the provider moved its reset time |
| `edges` | array | The changes recorded against the previous successful reading in the same run: `index`, `kind` and `utilizationDelta`. The kinds are `baseline` (the first reading of a run, compared with nothing), `usage_changed`, `reset_changed`, `limit_changed`, `availability_changed`, `window_added` and `window_removed`. Only edges that name a window are listed; account-level ones, such as a gap in sampling, are not |

`utilizationDelta` is set only on a `usage_changed` edge whose reset time did not
move, so it is never a difference taken across a rollover.

These are the provider's own percentages. For usage expressed as an estimated
share of the same bars, see
[estimated quota percent](../reference/ledger-v1.md#estimated-quota-percent) in
the usage ledger's series. The two can be drawn together: the reading is where
the bar stood, and the estimate is what the recorded usage added.

## Additive Claude evidence

The shared quota contract was expanded with additive safe accounting evidence.
`Observation.extraUsage` is null or a closed object containing the explicitly
reported enabled/user-disabled/spend-limit-reached booleans, utilization,
monthly limit, used credits, decimal places and uppercase currency code. Numeric
amounts are retained with null uncertainty; a missing currency never implies USD.
These policy values are not represented as a fake seventh subscription window.
Changes can produce `availability_changed` or `limit_changed` edges under the
fixed `extra_usage` identifier.

`Window.reported` is null or contains only reported `limit_dollars`, `used_dollars`
and `remaining_dollars`. The existing generic `limit`, `remaining`, `unit` and
`available` fields are populated only from corresponding explicit evidence. These
additions preserve reported provider values without converting or inferring spend.
No raw response object, unknown string, token, account email or error detail enters
the normalized journal or API. The consumer may render fewer safe fields than the
backend retains.

## Coverage and validation

Snapshots always list explicit unsupported rows for `openai`, `bedrock`, `gemini`
and `other`. The only live supported adapter is Claude OAuth file credentials.
The endpoint is undocumented and may change; file source identity remains
unverified; sampling can miss transient transitions; token de-duplication and the
app lock do not coordinate with external pollers; and durable journal growth is
unbounded until a safe historical-retention policy is approved. This package makes
no real quota calls during tests.

Focused validation is `go test -race ./internal/quota/...` from the extracted
module. Tests use fixture credentials, deterministic clocks and synthetic
transports for response bounds, retry behavior, rotation, gaps, storage safety,
retained-history reads, cancellation and cached wire shape.
