---
title: "AWS billing supports aggregate Bedrock reconciliation, not session invoices"
date: 2026-10-14
status: accepted
next: "Use the settled synthetic-first handoff; verify actual source compatibility only after separately authorized acquisition"
tags: [research, bedrock, billing]
summary: "Reviewed public evidence supports the settled aggregate/daily/Usage-only contract; contradictory AWS prose remains a limitation."
---

# AWS billing supports aggregate Bedrock reconciliation, not session invoices

**Verification:** Public AWS source passages checked on 2026-10-14; independent public-source/scope review passed on 2026-10-14 and the parent adopted its conservative contract. Repository seams re-read at `deb7d5f`. No account configuration, credentials, provider API, host, private history, archive or live accounting state was accessed.

> My recommendation is a bounded offline CSV CUR2 comparison at common evidenced aggregate dimensions. Neither invocation logs nor captured session IDs establish actual billed dollars per agent session.

**Reads with:** [shipped system reference](../reference/offline-billing-backtest.md) and [synthetic QA qualification](../offline-billing-backtest-qa.md). This note owns public evidence, not real-data or host acceptance.

## What the project already knows

- [Read-only engine access](../../engines/bedrock-spend/internal/spend/defaults.go#L23-L57) exposes `UsageRow`, `OpenReadOnly`, and [time/scoped streaming](../../engines/bedrock-spend/internal/spend/defaults.go#L149-L237) through `VisitUsage`. It reads stored provenance without opening producer paths.
- [Event and Price](../../engines/bedrock-spend/internal/spend/types.go#L111-L171) carry local/session/request evidence and catalog/list-price provenance, not first-class AWS billed amounts/account identity. `BillingMetadata` is request evidence, not an invoice row.
- [Existing report output](../../engines/bedrock-spend/internal/spend/report.go#L358) is USD, `ListEstimate:true`, `CoverageComplete:false`. [Report preparation](../../engines/bedrock-spend/internal/spend/report.go#L245-L250) can write generations; it is not the proposed export seam.
- [Public API](../reference/usage-v1.md) excludes session/request/event IDs. Keep it unchanged; later export uses an explicit private closed database, not a live report endpoint.
- [Independent parity tests](../../tests/test_bedrock_spend_go_parity.py#L84-L124) compare isolated synthetic Go output against Python pricing/reporting. That is a reusable oracle pattern, not existing AWS billing comparison acceptance.

## Dataset disposition

| Candidate | Capability | First-step disposition |
| :--- | :--- | :--- |
| Data Exports CUR2 CSV/CSV.gz | Billing-derived rows, configured time grain, product maps, optional resource/IAM allocation, revision manifests | Recommended sole billed adapter; explicit synthetic fixtures first. |
| Legacy CUR | Variable columns and cumulative monthly versions; no per-request billing identifier | Defer adapter; accept existing operator data only through a separately approved extension. |
| Cost Explorer | Aggregates, chosen cost metric, amount/unit, estimated flags, pagination, at most two groupings | Defer API fallback; not needed to prove offline scaffolding. |
| Invoice/Bills | Invoice context and final-period totals, later corrections possible | Later aggregate control, not a request/session join. |
| Invocation logs | Request metadata/token usage, sensitive bodies, disabled by default | Usage evidence only; no collection or logging enablement here. |
| CloudWatch metrics | Token/cache/invocation/error/latency counters | Not actual charge evidence. |
| Application inference profile / IAM allocation | Activated resource/principal tags allocate aggregated billed dollars | Use existing evidence if available later; no new profile/tag/IAM operations. |

## Unresolved source conflicts — keep conservative, not falsely settled

The following exact passages still conflict. Independent source review supports the conservative interpretation recorded in the [retained rationale](../reference/offline-billing-backtest.md#why-its-this-way). AWS has not clarified the contradictions; that is a limitation, not a build blocker for aggregate/daily/no-time-finality comparison.

| Topic | Exact authoritative passages checked 2026-10-14 | Reviewed conservative interpretation |
| :--- | :--- | :--- |
| Request-level billed data | [Bedrock CUR](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-understanding-cur-data.html): “CUR 2.0 provides line-item detail for every Amazon Bedrock inference request.” Same page: “CUR does not contain per-request line items.” and “neither carries a per-requestId identifier.” | Aggregate rows only; no request/session billed join. |
| Log-to-bill join | [Request metadata](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-request-metadata.html): “Neither classic CUR nor CUR 2.0 includes a per-request identifier on its line items.” Later: “To analyze costs by metadata dimension, join your invocation logs with your Cost and Usage Report on requestId.” | Reject the unsupported requestId instruction; log IDs join usage observations only. |
| Allocation versus schema grain | [AIP](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-application-inference-profiles.html): “The finest grain is per usage type per day; they do not produce per-request cost.” [IAM allocation](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-iam-principal-tracking.html): “The finest grain is per usage type per day, attributed by identity or tag — it does not produce per-request cost.” [CUR2 configuration](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2.html): “For example, selecting "HOURLY" will make all line items represent a single hour of usage.” | Default daily comparison; generic hourly schema does not prove hourly attributed dollars. |
| 24-hour completeness | [IAM allocation](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-iam-principal-tracking.html): “Cost data can take up to 24 hours to appear in AWS Cost Explorer and CUR 2.0 after a request is made.” [CE overview](https://docs.aws.amazon.com/cost-management/latest/userguide/ce-what-is.html): “However, this depends on your upstream data from your billing applications, and some data might be updated later than 24 hours.” | No fixed invocation completeness deadline, nor automatic finality after quiet time. |

## Verified passages supporting the comparison proposal

Short exact quotations are whitespace-normalized only. All URLs below were accessed 2026-10-14; these are public documentation, not account observations.

| Source | Exact passage | Consequence |
| :--- | :--- | :--- |
| [CUR2 table](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2.html) | “The SQL table name for CUR 2.0 is COST_AND_USAGE_REPORT.” | Concrete billing source and configured schema. |
| [CUR2 IAM configuration](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2.html) | “This configuration only adds data in the new columns starting April 8, 2026.” | Optional `INCLUDE_IAM_PRINCIPAL_DATA`, not universal historical identity. |
| [Export creation](https://docs.aws.amazon.com/cur/latest/userguide/dataexports-create.html) | “It can take up to 24 hours for AWS to start delivering exports to your Amazon S3 bucket.” | Initial delivery is distinct from per-invocation latency. |
| [Export delivery](https://docs.aws.amazon.com/cur/latest/userguide/dataexports-export-delivery.html) | “The Manifest.json is only delivered once all of the export data files have been delivered to S3.” | Admit only one complete manifest-listed revision. |
| [Export delivery](https://docs.aws.amazon.com/cur/latest/userguide/dataexports-export-delivery.html) | “After the billing period ends, AWS may update the export delivery for the previous billing period within the first two weeks after it ended.” | Revisit prior partitions; not a universal permanent-finality promise. |
| [Legacy CUR timeline](https://docs.aws.amazon.com/cur/latest/userguide/what-is-cur.html) | “Each report update in a given month is cumulative” and “The report updates that you receive throughout the month are estimates.” | Replace whole revisions, never add repeated month-to-date deliveries. |
| [Legacy CUR corrections](https://docs.aws.amazon.com/cur/latest/userguide/what-is-cur.html) | “After your report is finalized, AWS might update the report if AWS applies refunds, credits, or AWS Support fees to your usage for the month.” | Invoice issuance does not rule out later correction. |
| [CUR2 billing columns](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-bill.html) | “Until the report is final, the InvoiceId is blank.” | Preserve nullable invoice context and UTC billing-period/payer fields. |
| [CUR2 line items](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-line-item.html) | “The start date and time for the line item in UTC, inclusive.” / “The end date and time for the corresponding line item in UTC, exclusive.” | Half-open UTC intervals; no fractional invented precision. |
| [CUR2 line items](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-line-item.html) | “The actual after-discount cost that you're paying for the line item.” | Definition of net-unblended cost, distinct from unblended/public/list bases. |
| [Bedrock CUR meters](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-understanding-cur-data.html) | “The line_item_usage_type field identifies the model, token type, service tier, and whether the request used cross-region inference.” | Preserve raw meter; input/output/cache-read/cache-write all matter. Patterns are examples, not an exhaustive parser. |
| [CUR2 product map](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-product.html) | “These attributes are stored as keys within the product map rather than as static top-level columns” | Preserve `model`, `provider`, `inference_type`, `feature`; names may not identify exact model version. |
| [CUR2 pricing](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-pricing.html) | “If you have SKUs with multiple On-Demand public costs, the equivalent cost for the highest tier is displayed.” | Public on-demand cost is not universally an exact replay of catalog rates. |
| [Request metadata](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-request-metadata.html) | “Request metadata and token counts are written to your model invocation logs, not to your bill.” / “It does not reflect discounts, commitments, batch pricing, free tier, or provisioned throughput unless you model them.” | Logs-derived cost remains an estimate. |
| [Invocation logging](https://docs.aws.amazon.com/bedrock/latest/userguide/model-invocation-logging.html) | “Model invocation logging is disabled by default.” | No automatic complete request capture; logging may contain sensitive bodies. |
| [AIP tagging](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-application-inference-profiles.html) | “Cost allocation tags are not retroactive. Only costs incurred after activation are tagged.” | Do not infer historical profile/session coverage. |
| [IAM sessions](https://docs.aws.amazon.com/bedrock/latest/userguide/cost-mgmt-iam-principal-tracking.html) | “Identity and session tags are bound at AWS STS AssumeRole time and are recorded against the session, not the individual request.” | IAM credential sessions are not agent conversation sessions. |
| [CUR troubleshooting](https://docs.aws.amazon.com/cur/latest/userguide/troubleshooting-cur.html) | “The billing features round cost data in different ways.” | Preserve source precision and named basis; tolerate no silent conversion. |
| [CE API](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetCostAndUsage.html) | “You can group AWS costs using up to two different groups” / “the service aggregates all usage numbers without taking into account the units.” | API fallback needs separate design; broad usage quantities are not token totals. |

## Precision, scope, and timing findings

CUR2 dictionary quantities/costs use `double`, while rate fields are strings. CSV decimal text can be preserved without additional binary-float rounding; it does not recover precision AWS never delivered. Keep raw lexical values and reject malformed/nonfinite numbers. Currencies and units are observed fields, not assumptions; token scale requires an explicit meter mapping. Missing net amount is null, not zero or proof of no discount.

Billing deliveries are whole partition revisions. Export manifests enumerate files and execution paths; overwrite mode can replace chunks. Later authorized acquisition must save immutable copies, hashes and original manifest/configuration, rechecking overwrite consistency. Absence, download success, old invoice ID, or elapsed silence alone cannot prove complete billing. Source refresh policy and scope are separate evidence.

## Reviewed initial scope and cost basis

The [CUR2 line-item dictionary](https://docs.aws.amazon.com/cur/latest/userguide/table-dictionary-cur2-line-item.html), independently reviewed on 2026-10-14, distinguishes `Usage` from credits/refunds/taxes/fees and discount/covered/negation charge types. The settled initial subtotal permits **only exact `line_item_line_item_type=Usage`**, in USD; every other type is separately signed residual/adjustment evidence. Optional net-unblended and public on-demand values remain separate. This is not full invoice or final paid-net coverage. Non-USD rows remain unmatchable; no conversion.

Local account/profile/model/meter/unit/region/scope bindings are operator assertions with provenance, always labeled `operator-unverified-assertion`. Neither exact field matching nor a passing fake test verifies AWS scope or complete capture. Missing or ambiguous mapping prevents matching.

AWS delivery documentation establishes manifest information, not the exact JSON member spellings needed for a real adapter sample. The parent approved our private sidecar contract: retain original manifest/hash, explicit JSON pointers for columns/data-file keys/period and exact owned file associations. Synthetic source-shaped fixtures are **not actual AWS manifests**; later real compatibility remains unverified until an operator supplies one privately. This does not require private data before fake implementation.

## Fast-moving — verify before host acquisition

Actual account/service/SKU/model-version/unit mappings, cache-write TTL, tiers, route/pricing-region treatment, private rates/commitments, export settings, activated tags and local recorder coverage remain unknown. Caller, billing and routed-destination regions are distinct concepts. Neither unavailable account data nor disputed fine-grain allocation prevents building independent synthetic scaffolding after review; both prevent declaring a real cohort fully matched.

No prices, real export/profile creation, live AWS/Parquet/API fallback, proportional session allocation, or historical tag backfill belong in the first implementation. Source-review rulings are retained in the [system rationale](../reference/offline-billing-backtest.md#why-its-this-way); [independent synthetic code acceptance](../offline-billing-backtest-qa.md) remains separate from this public research verdict and real-data qualification.
