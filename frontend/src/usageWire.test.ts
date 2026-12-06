import { describe, expect, it } from "vitest";
import emittedDemo from "./test/fixtures/usage-demo.json";
import { parseUsageSnapshot } from "./usageApi";

describe("actual backend usage wire interoperability", () => {
  it("accepts the synthetic response emitted by the Go HTTP endpoint", () => {
    expect(parseUsageSnapshot(emittedDemo)).not.toBeNull();
  });

  it("accepts documented unknown groups, model lengths and engine reason codes", () => {
    const response = structuredClone(emittedDemo);
    response.windows.today.byModel[0].key = "(unknown)";
    response.windows.today.byAgent[0].key = "(unknown)";
    response.windows.today.byModel[0].name = "Unknown model";
    response.windows.monthToDate.byModel[0].key = "m".repeat(160);
    Object.assign(response.windows.today.pricing.reasons, {
      "history:snapshot-metadata-conflict": 1,
    });
    expect(parseUsageSnapshot(response)).not.toBeNull();
  });
});
