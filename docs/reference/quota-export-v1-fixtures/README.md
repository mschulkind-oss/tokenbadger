# Quota export v1 golden fixtures

These JSON files are exact golden outputs of `tokenbadger quota export --json`,
verified byte-for-byte by `TestQuotaExportGoldenFixtures` in
`cmd/tokenbadger/quota_export_golden_test.go`.

See [`../quota-export-v1.md`](../quota-export-v1.md) for the field-by-field wire
contract.

| Fixture | Scenario |
| --- | --- |
| [`all-vendors-ok.json`](all-vendors-ok.json) | All six built-in plans (`anthropic-claude`, `antigravity`, `deepseek`, `metamuse-coder`, `openai-codex`, `openrouter`) in `status: "ok"`, covering multi-window `binding`/`metrics` (integer and fractional `percent`, with and without `reset_at`) and balance-only plans (`metrics: []`, `binding` omitted, `balances: [...]`). |
| [`mixed-states.json`](mixed-states.json) | Fresh `"ok"`, stale `"ok"` (`age > --max-age`), `"error"` (with `error` + `fetched_at`), and `"unavailable"` (including a disabled plan with `--include-disabled`). |
| [`missing-state.json`](missing-state.json) | Missing `quota_state.json`: all enabled plans return `status: "unavailable"`, `stale: true`, `error: "quota_state.json not found"`, `metrics: []`, `balances: []`, with `fetched_at` and `binding` omitted. |

To regenerate fixtures after an intentional contract change:

```sh
UPDATE_GOLDEN=1 go test ./cmd/tokenbadger -run TestQuotaExportGoldenFixtures
```
