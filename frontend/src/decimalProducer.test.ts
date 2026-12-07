import { describe, expect, it } from "vitest";
import demo from "./test/fixtures/usage-demo.json";
import { parseUsageSnapshot } from "./usageApi";

describe("client decimal wire bounds", () => {
  it("keeps exact bounded decimals, not a lossy JavaScript float requirement", () => {
    for (const knownUSD of [
      "0." + "0".repeat(199) + "1",
      "2" + "0".repeat(308),
      "0." + "0".repeat(8189) + "1",
    ]) {
      const value = structuredClone(demo);
      Object.assign(value.windows.today, {
        clientCost: { knownUSD, records: 2, missing: 0, nonAdditive: true },
      });
      expect(
        parseUsageSnapshot(value)?.windows?.today.clientCost?.knownUSD,
      ).toBe(knownUSD);
    }
    const value = structuredClone(demo);
    Object.assign(value.windows.today, {
      clientCost: {
        knownUSD: "0." + "0".repeat(8190) + "1",
        records: 1,
        missing: 0,
        nonAdditive: true,
      },
    });
    expect(parseUsageSnapshot(value)).toBeNull();
  });
});
