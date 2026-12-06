# Ledger v1 series fixtures

Synthetic answers of [`GET /api/ledger/series`](../ledger-v1.md#get-apiledgerseries)
and `agent-activity ledger series --format json`, with the capabilities answer, for a consumer to test its
reader against. Every name, path, token count, cost and quota weight here is invented: the
workspaces are `ws` and `ws2`, and `mystery-9` is a model no catalog prices.

A test builds each ledger and compares the reader's answer with the file
(`TestSeriesFixtures` in `internal/ledger`), so a file changes only when the
answer does. Regenerate after an intended change with
`go test ./internal/ledger -run TestSeriesFixtures -update-fixtures`.

| File | Exercises |
| :--- | :--- |
| `series-empty.json` | A grouped series with nothing in range: `groups` is empty. This is a successful answer |
| `series-zero-only.json` | `groupBy=none` with nothing in range: one group whose `columns` object is empty, because every counter is zero |
| `series-subscription.json` | `groupBy=channel`: a metered response, a Claude plan response with tokens and no cost, and GitHub Copilot responses with a cost |
| `series-unpriced.json` | `channel=subscription:github-copilot` grouped by model: two priced models and one with `subscriptionUnpriced` and no cost column |
| `series-quota-percent.json` | `channel=subscription` by model with the estimated quota percent columns, and `quotaWeights`. The weights are invented and far larger than real ones so that a ten-token response shows |
| `series-objects.json` | The `objects` layout with two dimensions, `groupBy=harness,channel` |
| `series-dst-23-hour-day.json` | Day buckets in `America/New_York` across 2026-03-08, a 23-hour day |
| `series-dst-25-hour-day.json` | Day buckets in `America/New_York` across 2026-11-01, a 25-hour day |
| `series-late-correction-before.json`, `series-late-correction-after.json` | The same query before and after a response dated in the first bucket is read late: the first bucket's values and `generation` change |
| `series-open-bucket.json` | A range that reaches past `generatedAt`: `range.requested` beside the widened `range`, two buckets with `"state": "open"`, and `columns=knownCostUSD,unpriced` |
| `capabilities.json` | The whole answer of [`GET /api/ledger/capabilities`](../ledger-v1.md#get-apiledgercapabilities) |
| `error-too-many-buckets.json` | The body of a refusal, HTTP status 400. The command prints `ledger series: too-many-buckets` on standard error and exits 2 |
