import { describe, expect, it } from "vitest";
import fixture from "./testdata/integration-usage.json";
import { parseUsageSnapshot } from "./usageApi";
describe("actual Go producer compatibility", () => {
  it("accepts named timezone and committed cached data", () => {
    const parsed = parseUsageSnapshot(fixture);
    expect(parsed).not.toBeNull();
    expect(parsed?.timezone).toBe("Asia/Kolkata");
    expect(parsed?.cache?.complete).toBe(true);
  });
  it("retains useful Go windows on failure with safe progress", () => {
    const parsed = parseUsageSnapshot({
      ...fixture,
      status: "failed",
      cache: {
        ...fixture.cache,
        phase: "failed",
        complete: false,
        stale: true,
        diagnostics: [{ code: "unreadable-source", count: 9 }],
      },
    });
    expect(parsed?.windows).not.toBeNull();
    expect(parsed?.cache?.diagnostics[0].count).toBe(9);
  });
});
