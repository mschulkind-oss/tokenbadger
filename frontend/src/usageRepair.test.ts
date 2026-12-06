import { describe, expect, it } from "vitest";
import demo from "./test/fixtures/usage-demo.json";
import { parseUsageSnapshot } from "./usageApi";

function producer() {
  return {
    ...structuredClone(demo),
    timezone: "US/Eastern",
    status: "updating",
    cache: {
      phase: "updating",
      complete: false,
      stale: true,
      lastSuccessAt: null,
      updatedAt: demo.generatedAt,
      filesCompleted: 2,
      filesPending: 3,
      bytesCommitted: 4096,
      diagnostics: [{ code: "source-read-failed", count: 1 }],
    },
  };
}
describe("corrective producer compatibility", () => {
  it.each(["Local", "US/Eastern", "Asia/Kolkata"])(
    "accepts %s progress and cached failure",
    (timezone) => {
      for (const status of [
        "initializing",
        "updating",
        "unavailable",
        "failed",
        "ready",
      ]) {
        const value = { ...producer(), timezone, status };
        expect(parseUsageSnapshot(value)).not.toBeNull();
        expect(parseUsageSnapshot(value)?.cache).toEqual(value.cache);
      }
    },
  );
  it("preserves bounded range-only projections", () => {
    const value = {
      ...producer(),
      status: "ready",
      rangeOnly: true,
      range: demo.windows.today,
      windows: null,
      daily: [],
    };
    expect(parseUsageSnapshot(value)?.range).toEqual(value.range);
    expect(parseUsageSnapshot({ ...value, windows: demo.windows })).toBeNull();
    expect(parseUsageSnapshot({ ...value, range: undefined })).toBeNull();
  });
  it("keeps distinct non-additive evidence", () => {
    const value = producer();
    Object.assign(value.windows.today, {
      clientCost: {
        knownUSD: "1.234",
        records: 2,
        missing: 1,
        nonAdditive: true,
      },
      independentEvidence: {
        nonAdditive: true,
        operations: 2,
        tokens: value.windows.today.observed.tokens,
        missing: value.windows.today.observed.missing,
        summaryRecords: 1,
        diagnosticRecords: 1,
        summaryObserved: value.windows.today.observed,
      },
    });
    expect(parseUsageSnapshot(value)?.windows?.today).toEqual(
      value.windows.today,
    );
  });
  it("rejects invalid independent evidence and cache metadata", () => {
    for (const operations of [-1, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
      const value = producer();
      Object.assign(value.windows.today, {
        independentEvidence: {
          nonAdditive: true,
          operations,
          tokens: value.windows.today.observed.tokens,
          missing: value.windows.today.observed.missing,
          summaryRecords: 0,
          diagnosticRecords: 0,
        },
      });
      expect(parseUsageSnapshot(value)).toBeNull();
    }
    expect(
      parseUsageSnapshot({
        ...producer(),
        cache: { ...producer().cache, phase: "<script>" },
      }),
    ).toBeNull();
    expect(
      parseUsageSnapshot({
        ...producer(),
        cache: { ...producer().cache, lastSuccessAt: "bad" },
      }),
    ).toBeNull();
    expect(
      parseUsageSnapshot({
        ...producer(),
        cache: {
          ...producer().cache,
          diagnostics: [{ code: "/private/source", count: 1 }],
        },
      }),
    ).toBeNull();
    const value = producer();
    Object.assign(value.windows.today, {
      clientCost: { knownUSD: "1", records: 1, missing: 0, nonAdditive: false },
    });
    expect(parseUsageSnapshot(value)).toBeNull();
  });
  it("rejects malicious additive fields", () => {
    for (const timezone of [
      "<script>",
      "UTC\n",
      "../../secret",
      "Imaginary/Zone",
    ])
      expect(parseUsageSnapshot({ ...producer(), timezone })).toBeNull();
    for (const knownUSD of ["NaN", "Infinity", "-1", "1e309", "<script>"]) {
      const value = producer();
      Object.assign(value.windows.today, {
        clientCost: { knownUSD, records: 1, missing: 0, nonAdditive: true },
      });
      expect(parseUsageSnapshot(value)).toBeNull();
    }
    for (const filesPending of [-1, 1.5, Number.MAX_SAFE_INTEGER + 1])
      expect(
        parseUsageSnapshot({
          ...producer(),
          cache: { ...producer().cache, filesPending },
        }),
      ).toBeNull();
  });
});
