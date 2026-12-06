/// <reference types="node" />
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { describe, expect, it } from "vitest";
import demo from "./test/fixtures/usage-demo.json";
import { parseUsageSnapshot } from "./usageApi";

describe("client decimal wire bounds", () => {
  it("accepts actual Go response and compaction aggregates without rounding", () => {
    const dir = mkdtempSync(join(tmpdir(), "activity-decimal-wire-"));
    const fixture = join(dir, "report.json");
    try {
      execFileSync(
        "go",
        [
          "test",
          "./internal/usage",
          "-run",
          "^TestFocusedDecimalProducerWire$",
          "-count=1",
        ],
        {
          cwd: resolve(process.cwd(), ".."),
          env: { ...process.env, ACTIVITY_DECIMAL_WIRE_FIXTURE: fixture },
          timeout: 60000,
        },
      );
      const value = JSON.parse(readFileSync(fixture, "utf8"));
      const parsed = parseUsageSnapshot(value);
      expect(parsed).not.toBeNull();
      expect(parsed?.windows?.today.clientCost).toEqual(
        value.windows.today.clientCost,
      );
      expect(parsed?.windows?.today.clientCost?.knownUSD.length).toBe(4098);
      expect(parsed?.windows?.today.clientCost?.records).toBe(4);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  }, 70000);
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
