import { describe, expect, it } from "vitest";
import fixture from "./testdata/ledger-usage.json";
import { parseUsageSnapshot } from "./usageApi";

describe("ledger-backed usage v1 compatibility", () => {
  it("accepts the snapshot projected from the ledger", () => {
    const parsed = parseUsageSnapshot(fixture);
    expect(parsed).not.toBeNull();
    expect(parsed?.timezone).toBe("America/New_York");
    expect(parsed?.undatedEvents).toBe(1);
    const today = parsed!.windows!.today;
    expect(today.pricing.costUSD).toBeNull();
    expect(today.pricing.reasons["model-not-in-catalog"]).toBe(1);
    // The GitHub Copilot responses are estimated in the subscription block, never in the metered pricing.
    expect(today.pricing.knownCostUSD).toBe("0.006");
    expect(today.subscription).toMatchObject({
      events: 3,
      knownCostUSD: "0.003",
      costUSD: null,
      pricedEvents: 1,
      unpricedEvents: 1,
    });
    const copilot = today.byModel.find((group) => group.key === "gpt-6.1-sol");
    expect(copilot?.subscription?.costUSD).toBe("0.003");
    expect(today.byAgent.map((group) => group.key)).toEqual(["claude", "pi"]);
    expect(today.byWorkspace.map((group) => group.key)).toEqual([
      "(unknown)",
      "/home/u/alpha",
    ]);
    expect(parsed?.daily.map((window) => window.date)).toEqual([
      "2026-11-01",
      "2026-11-02",
    ]);
  });
});
