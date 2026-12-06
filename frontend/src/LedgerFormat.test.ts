import { describe, expect, it } from "vitest";
import {
  compareDecimals,
  formatShare,
  formatUSD,
  sortRuns,
  sumDecimals,
  sumSubscriptions,
  workersByModel,
} from "./ledgerFormat";
import type {
  LedgerRun,
  LedgerSession,
  LedgerSubscription,
  LedgerUsage,
} from "./ledgerTypes";
import session from "./testdata/ledger-session.json";

describe("formatUSD", () => {
  it.each([
    ["31.545187725", "$31.55"],
    ["31.544999", "$31.54"],
    ["31.545", "$31.55"],
    ["1", "$1.00"],
    ["1.004", "$1.00"],
    ["7.26454", "$7.26"],
    ["0.010274625", "$0.0103"],
    ["0.00005", "$0.0001"],
    ["0.00004", "$0.0000"],
    ["0.99994", "$0.9999"],
    ["0.99995", "$1.00"],
    ["0.995", "$0.9950"],
    ["0", "$0.0000"],
    ["0.0", "$0.0000"],
    ["1234567.891", "$1,234,567.89"],
    ["99999999999999999999.995", "$100,000,000,000,000,000,000.00"],
    ["12.", "$12.00"],
  ])("formats %s as %s", (wire, shown) => {
    expect(formatUSD(wire)).toBe(shown);
  });
});

describe("decimal arithmetic", () => {
  it("sums exactly", () => {
    expect(sumDecimals(["0.1", "0.2"])).toBe("0.3");
    expect(sumDecimals(["27.4312", "3.2"])).toBe("30.6312");
    expect(sumDecimals(["1", "2"])).toBe("3");
    expect(sumDecimals(["0.000000000001", "0.999999999999"])).toBe("1");
    expect(sumDecimals([])).toBe("0");
  });
  it("compares and shares", () => {
    expect(compareDecimals("3.2", "3.19")).toBe(1);
    expect(compareDecimals("3.20", "3.2")).toBe(0);
    expect(formatShare("1", "3")).toBe("33.3%");
    expect(formatShare("2", "3")).toBe("66.7%");
    expect(formatShare("0", "0")).toBeNull();
    expect(formatShare("0.0103", "31.6")).toBe("<0.1%");
    expect(formatShare("0", "5")).toBe("0.0%");
  });
});

function usage(cost: string | null, known: string, extra = {}): LedgerUsage {
  const base = (session.runs[1] as unknown as LedgerRun).inRange;
  return {
    ...base,
    responses: 10,
    tokens: { ...base.tokens, output: 100 },
    costUSD: cost,
    knownCostUSD: known,
    ...extra,
  };
}

function worker(
  id: string,
  models: string[],
  cost: string | null,
  known: string,
  over: Partial<LedgerRun> = {},
): LedgerRun {
  return {
    ...(session.runs[1] as unknown as LedgerRun),
    agentId: id,
    observedModels: models,
    scope: "new",
    requestedAlias: "sonnet",
    requestedEffort: "medium",
    inRange: usage(cost, known),
    ...over,
  };
}

function withRuns(workers: LedgerRun[]): LedgerSession {
  const clone = structuredClone(session) as unknown as LedgerSession;
  clone.runs = [clone.runs[0]!, ...workers];
  return clone;
}

describe("workersByModel", () => {
  it("sums exactly, shares known cost and lists requested aliases", () => {
    const rows = workersByModel(
      withRuns([
        worker("a", ["m-a"], "0.1", "0.1"),
        worker("b", ["m-a"], "0.2", "0.2", { requestedEffort: null }),
        worker("c", ["m-b"], "0.7", "0.7", { requestedAlias: "opus" }),
      ]),
    );
    expect(rows.map((r) => r.label)).toEqual(["m-b", "m-a"]);
    const a = rows[1]!;
    expect(a.knownCostUSD).toBe("0.3");
    expect(a.costUSD).toBe("0.3");
    expect(a.runs).toBe(2);
    expect(a.responses).toBe(20);
    expect(a.outputTokens).toBe(200);
    expect(a.requested).toEqual(["sonnet · medium", "sonnet"]);
    expect(a.share).toBe("30.0%");
    expect(rows[0]!.share).toBe("70.0%");
  });

  it("marks a group not fully priced when one run has a null cost", () => {
    const rows = workersByModel(
      withRuns([
        worker("a", ["m-a"], "1.5", "1.5"),
        worker("b", ["m-a"], null, "0.25", {
          inRange: usage(null, "0.25", { unpriced: 2 }),
        }),
      ]),
    );
    expect(rows).toHaveLength(1);
    expect(rows[0]!.costUSD).toBeNull();
    expect(rows[0]!.knownCostUSD).toBe("1.75");
  });

  it("groups a multi-model run under its set of models without splitting", () => {
    const rows = workersByModel(
      withRuns([
        worker("a", ["claude-sonnet-5-5", "claude-opus-5-5"], "2", "2"),
        worker("b", ["claude-opus-5-5"], "1", "1"),
      ]),
    );
    expect(rows.map((r) => r.label)).toEqual([
      "claude-opus-5-5, claude-sonnet-5-5",
      "claude-opus-5-5",
    ]);
  });

  it("leaves out workers outside the range", () => {
    const rows = workersByModel(
      withRuns([
        worker("a", ["m-a"], "1", "1"),
        worker("b", ["m-z"], "0", "0", { scope: "outside" }),
        worker("c", ["m-c"], "4", "4", { scope: "continuing" }),
      ]),
    );
    expect(rows.map((r) => r.label)).toEqual(["m-c", "m-a"]);
    expect(rows[0]!.share).toBe("80.0%");
  });
});

describe("sumSubscriptions", () => {
  const sub = (
    knownCostUSD: string,
    costUSD: string | null,
    priced: number,
    unpriced: number,
  ): LedgerSubscription => ({
    responses: priced + unpriced + 1,
    tokens: {
      input: 1,
      output: 2,
      cacheRead: 0,
      cacheWrite5m: 0,
      cacheWrite1h: 0,
      cacheWriteUnsplit: 3,
    },
    nonTerminal: 0,
    unknownCounter: 0,
    knownCostUSD,
    costUSD,
    priced,
    unpriced,
  });

  it("sums the GitHub Copilot estimate exactly and keeps it complete only when every part is", () => {
    const whole = sumSubscriptions([
      sub("0.01128", "0.01128", 1, 0),
      sub("0.01003", "0.01003", 1, 0),
    ]);
    expect(whole).toMatchObject({
      responses: 4,
      knownCostUSD: "0.02131",
      costUSD: "0.02131",
      priced: 2,
      unpriced: 0,
    });
    expect(whole.tokens.cacheWriteUnsplit).toBe(6);
    const partial = sumSubscriptions([
      sub("0.01128", "0.01128", 1, 0),
      sub("0", null, 0, 1),
    ]);
    expect(partial).toMatchObject({
      knownCostUSD: "0.01128",
      costUSD: null,
      priced: 1,
      unpriced: 1,
    });
    expect(sumSubscriptions([])).toMatchObject({
      knownCostUSD: "0",
      costUSD: "0",
    });
  });
});

describe("sortRuns", () => {
  it("keeps the coordinator first, then highest cost, unpriced first on ties", () => {
    const sorted = sortRuns([
      worker("low", ["m"], "1", "1"),
      worker("high", ["m"], "9", "9"),
      worker("tie-priced", ["m"], "5", "5"),
      worker("tie-null", ["m"], null, "5"),
      session.runs[0] as unknown as LedgerRun,
      worker("zero", ["m"], null, "0"),
    ]);
    expect(sorted.map((r) => r.agentId)).toEqual([
      null,
      "high",
      "tie-null",
      "tie-priced",
      "low",
      "zero",
    ]);
  });
});
