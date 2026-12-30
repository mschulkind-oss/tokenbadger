// Wire-contract formatter for /api/ledger/* (mirrors internal/ledger/wire/types.go).
// Retained for cross-language golden contract tests against frontend/src/testdata/ledger-*.json.

import type {
  LedgerRun,
  LedgerSession,
  LedgerSubscription,
  LedgerUsage,
} from "./ledgerTypes";

type CostPair = Pick<LedgerUsage, "costUSD" | "knownCostUSD">;

const DECIMAL = /^(\d+)(?:\.(\d*))?$/;

// Rounds a non-negative decimal string half up to `places` digits, as a scaled BigInt.
function scaled(whole: string, fraction: string, places: number): bigint {
  const padded = fraction.padEnd(places + 1, "0");
  const base = BigInt(whole + padded.slice(0, places));
  return padded.charCodeAt(places) >= 53 ? base + 1n : base;
}

function group(whole: string): string {
  return whole.replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

function fixed(value: bigint, places: number): string {
  const text = value.toString().padStart(places + 1, "0");
  const whole = text.slice(0, text.length - places);
  return `${group(whole)}.${text.slice(text.length - places)}`;
}

// Cents at one dollar and above, four decimals below; rounds on the decimal text.
export function formatUSD(value: string): string {
  const match = DECIMAL.exec(value);
  if (!match) return `$${value}`;
  const whole = match[1]!.replace(/^0+(?=\d)/, "");
  const fraction = match[2] ?? "";
  if (whole === "0") {
    const small = scaled("0", fraction, 4);
    if (small < 10_000n) return `$${fixed(small, 4)}`;
    return "$1.00";
  }
  return `$${fixed(scaled(whole, fraction, 2), 2)}`;
}

// Exact sum of non-negative decimal strings.
export function sumDecimals(values: string[]): string {
  const parts = values.map((value) => DECIMAL.exec(value));
  const places = Math.max(0, ...parts.map((m) => (m?.[2] ?? "").length));
  let total = 0n;
  for (const m of parts) {
    if (!m) continue;
    total += BigInt(m[1]! + (m[2] ?? "").padEnd(places, "0"));
  }
  if (places === 0) return total.toString();
  const text = total.toString().padStart(places + 1, "0");
  const fraction = text.slice(text.length - places).replace(/0+$/, "");
  const whole = text.slice(0, text.length - places);
  return fraction ? `${whole}.${fraction}` : whole;
}

function toScaled(value: string, places: number): bigint {
  const m = DECIMAL.exec(value);
  if (!m) return 0n;
  return BigInt(m[1]! + (m[2] ?? "").padEnd(places, "0"));
}

export function compareDecimals(a: string, b: string): number {
  const places = Math.max(
    (DECIMAL.exec(a)?.[2] ?? "").length,
    (DECIMAL.exec(b)?.[2] ?? "").length,
  );
  const x = toScaled(a, places);
  const y = toScaled(b, places);
  return x === y ? 0 : x > y ? 1 : -1;
}

// Percent with one decimal, by integer math; null when the whole is zero.
export function formatShare(part: string, whole: string): string | null {
  const places = Math.max(
    (DECIMAL.exec(part)?.[2] ?? "").length,
    (DECIMAL.exec(whole)?.[2] ?? "").length,
  );
  const total = toScaled(whole, places);
  if (total === 0n) return null;
  const tenths = (toScaled(part, places) * 2000n + total) / (total * 2n);
  if (tenths === 0n && toScaled(part, places) > 0n) return "<0.1%";
  return `${tenths / 10n}.${tenths % 10n}%`;
}

export interface ModelGroup {
  label: string;
  requested: string[];
  runs: number;
  responses: number;
  outputTokens: number;
  costUSD: string | null;
  knownCostUSD: string;
  share: string | null;
  subscription: LedgerSubscription;
}

const countFormat = new Intl.NumberFormat("en-US");

export function subscriptionTokens(sub: LedgerSubscription): number {
  const t = sub.tokens;
  return (
    t.input +
    t.output +
    t.cacheRead +
    t.cacheWrite5m +
    t.cacheWrite1h +
    t.cacheWriteUnsplit
  );
}

// The GitHub Copilot estimate a subscription block carries: responses priced at Copilot's published rates,
// and those Copilot does not publish a rate for.
export interface SubscriptionCost {
  knownCostUSD: string;
  costUSD: string | null;
  priced: number;
  unpriced: number;
}

// Subscription responses are counted in tokens; null when there are none. A GitHub Copilot estimate is added
// when any response went to Copilot, and is marked partial when some Copilot response could not be priced.
export function subscriptionText(
  responses: number,
  tokens: number | null,
  cost?: SubscriptionCost,
): string | null {
  if (responses === 0) return null;
  const noun = responses === 1 ? "response" : "responses";
  const tokenText =
    tokens === null
      ? "tokens not recorded"
      : `${countFormat.format(tokens)} tokens`;
  const counts = `${countFormat.format(responses)} ${noun}, ${tokenText}`;
  if (!cost || cost.priced + cost.unpriced === 0)
    return `Subscription (not priced): ${counts}`;
  const estimate = `GitHub Copilot estimate ${formatUSD(cost.costUSD ?? cost.knownCostUSD)}`;
  const partial =
    cost.costUSD === null
      ? cost.unpriced > 0
        ? ` (partial: ${countFormat.format(cost.unpriced)} unpriced)`
        : " (partial)"
      : "";
  return `Subscription: ${counts}; ${estimate}${partial}, not in the metered cost`;
}

export function sumSubscriptions(
  subs: LedgerSubscription[],
): LedgerSubscription {
  const total: LedgerSubscription = {
    responses: 0,
    tokens: {
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite5m: 0,
      cacheWrite1h: 0,
      cacheWriteUnsplit: 0,
    },
    nonTerminal: 0,
    unknownCounter: 0,
    knownCostUSD: sumDecimals(subs.map((sub) => sub.knownCostUSD)),
    costUSD: null,
    priced: 0,
    unpriced: 0,
  };
  for (const sub of subs) {
    total.responses += sub.responses;
    total.nonTerminal += sub.nonTerminal;
    total.unknownCounter += sub.unknownCounter;
    total.priced += sub.priced;
    total.unpriced += sub.unpriced;
    for (const key of Object.keys(total.tokens) as Array<
      keyof typeof total.tokens
    >)
      total.tokens[key] += sub.tokens[key];
  }
  if (subs.every((sub) => sub.costUSD !== null))
    total.costUSD = total.knownCostUSD;
  return total;
}

export function requestedLabel(run: LedgerRun): string {
  if (!run.requestedAlias) return "not recorded";
  return run.requestedEffort
    ? `${run.requestedAlias} · ${run.requestedEffort}`
    : run.requestedAlias;
}

function modelLabel(run: LedgerRun): string {
  return run.observedModels.length === 0
    ? "No model recorded"
    : [...run.observedModels].sort().join(", ");
}

// The wire has no per-model split inside a run, so a run is grouped by its
// whole set of observed models; no split is invented.
export function workersByModel(session: LedgerSession): ModelGroup[] {
  const groups = new Map<string, LedgerRun[]>();
  for (const run of session.runs) {
    if (run.role !== "worker") continue;
    if (run.scope !== "new" && run.scope !== "continuing") continue;
    const label = modelLabel(run);
    groups.set(label, [...(groups.get(label) ?? []), run]);
  }
  const rows = [...groups].map(([label, runs]) => {
    const known = sumDecimals(runs.map((r) => r.inRange.knownCostUSD));
    return {
      label,
      requested: [...new Set(runs.map(requestedLabel))],
      runs: runs.length,
      responses: runs.reduce((n, r) => n + r.inRange.responses, 0),
      outputTokens: runs.reduce((n, r) => n + r.inRange.tokens.output, 0),
      costUSD: runs.some((r) => r.inRange.costUSD === null) ? null : known,
      knownCostUSD: known,
      share: null as string | null,
      subscription: sumSubscriptions(runs.map((r) => r.inRange.subscription)),
    };
  });
  const all = sumDecimals(rows.map((row) => row.knownCostUSD));
  for (const row of rows) row.share = formatShare(row.knownCostUSD, all);
  return rows.sort((a, b) => compareDecimals(b.knownCostUSD, a.knownCostUSD));
}

// Coordinator first; workers by in-range known cost, highest first, unpriced first on ties.
export function sortRuns(runs: LedgerRun[]): LedgerRun[] {
  const rank = (run: LedgerRun) => (run.role === "coordinator" ? 0 : 1);
  return runs
    .map((run, index) => ({ run, index }))
    .sort((a, b) => {
      if (rank(a.run) !== rank(b.run)) return rank(a.run) - rank(b.run);
      const byCost = compareDecimals(
        b.run.inRange.knownCostUSD,
        a.run.inRange.knownCostUSD,
      );
      if (byCost !== 0) return byCost;
      const unknown = (r: LedgerRun) => (r.inRange.costUSD === null ? 0 : 1);
      return unknown(a.run) - unknown(b.run) || a.index - b.index;
    })
    .map((entry) => entry.run);
}

export function exactUSD(usage: CostPair): string {
  return usage.costUSD ?? usage.knownCostUSD;
}
