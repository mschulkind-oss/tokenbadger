import { describe, expect, it } from "vitest";
import { parseQuotaHistory, parseQuotaSnapshot } from "./quotaApi";

const timestamp = "2026-10-09T12:00:00Z";

function observation(overrides: Record<string, unknown> = {}) {
  return {
    schemaVersion: 1,
    id: "run-1-1",
    runId: "run-1",
    provider: "claude",
    accountKey: "claude-abc123",
    accountLabel: "Claude credential source 1",
    identity: "unverified",
    startedAt: timestamp,
    observedAt: timestamp,
    previousSuccessAt: null,
    status: "ok",
    httpStatus: 200,
    retryAfterSeconds: null,
    nextAttemptAt: "2026-10-09T12:01:00Z",
    durationSeconds: 0.4,
    windows: [
      {
        id: "five_hour",
        label: "5-hour window",
        utilizationPercent: 83.5,
        resetsAt: "2026-10-09T16:00:00Z",
        available: true,
        limit: 100,
        remaining: 16.5,
        unit: "requests",
        reported: {
          limitDollars: 120,
          usedDollars: 32.25,
          remainingDollars: 87.75,
        },
      },
    ],
    edges: [
      { windowId: "five_hour", kind: "reset_changed", utilizationDelta: null },
      {
        windowId: "extra_usage",
        kind: "availability_changed",
        utilizationDelta: null,
      },
    ],
    extraUsage: {
      enabled: true,
      userDisabled: false,
      spendLimitReached: false,
      utilizationPercent: 25,
      monthlyLimit: 150,
      usedCredits: 37.5,
      decimalPlaces: 2,
      currency: "EUR",
    },
    ...overrides,
  };
}

function account(overrides: Record<string, unknown> = {}) {
  const current = observation();
  return {
    provider: "claude",
    accountKey: "claude-abc123",
    accountLabel: "Claude credential source 1",
    identity: "unverified",
    coverage: "supported",
    freshness: "fresh",
    latest: current,
    current,
    previous: null,
    nextAttemptAt: "2026-10-09T12:01:00Z",
    ...overrides,
  };
}

function snapshot(overrides: Record<string, unknown> = {}) {
  return {
    schemaVersion: 1,
    mode: "live",
    status: "ready",
    generatedAt: timestamp,
    accounts: [account()],
    diagnostics: [],
    retention: { days: 7, maxObservations: 10000, truncated: false },
    ...overrides,
  };
}

describe("quota wire parsers", () => {
  it("accepts up to 64 windows with derived labels", () => {
    const windows = Array.from({ length: 64 }, (_, i) => ({
      id: `w_${i}`,
      label: `Window ${i}`,
      utilizationPercent: i,
      resetsAt: null,
      available: null,
      limit: null,
      remaining: null,
      unit: null,
      reported: null,
    }));
    const parsed = parseQuotaSnapshot(
      snapshot({ accounts: [account({ current: observation({ windows }) })] }),
    );
    expect(parsed?.accounts[0].current?.windows).toHaveLength(64);
    const over = parseQuotaSnapshot(
      snapshot({
        accounts: [
          account({
            current: observation({ windows: [...windows, windows[0]] }),
          }),
        ],
      }),
    );
    expect(over).toBeNull();
  });

  it("preserves finite allowance, explicit unit, reported amounts and extra-usage policy evidence", () => {
    const parsed = parseQuotaSnapshot(snapshot());
    expect(parsed?.accounts[0].current?.windows[0]).toMatchObject({
      utilizationPercent: 83.5,
      available: true,
      limit: 100,
      remaining: 16.5,
      unit: "requests",
      reported: {
        limitDollars: 120,
        usedDollars: 32.25,
        remainingDollars: 87.75,
      },
    });
    expect(parsed?.accounts[0].current?.extraUsage).toEqual({
      enabled: true,
      userDisabled: false,
      spendLimitReached: false,
      utilizationPercent: 25,
      monthlyLimit: 150,
      usedCredits: 37.5,
      decimalPlaces: 2,
      currency: "EUR",
    });
    expect(parsed?.accounts[0].current?.edges[1]).toMatchObject({
      windowId: "extra_usage",
      kind: "availability_changed",
    });
  });

  it("preserves unknown window counters and distinguishes missing values from zero", () => {
    const value = snapshot({
      accounts: [
        account({
          latest: null,
          current: observation({
            windows: [
              {
                id: "five_hour",
                label: "5-hour window",
                utilizationPercent: null,
                resetsAt: null,
                available: null,
                limit: null,
                remaining: null,
                unit: null,
                reported: null,
              },
            ],
            extraUsage: null,
          }),
          freshness: "unknown",
          nextAttemptAt: null,
        }),
      ],
    });
    const parsed = parseQuotaSnapshot(value);
    expect(parsed?.accounts[0].current?.windows[0]).toEqual({
      id: "five_hour",
      label: "5-hour window",
      utilizationPercent: null,
      resetsAt: null,
      available: null,
      limit: null,
      remaining: null,
      unit: null,
      reported: null,
    });
  });

  it("rejects unsupported schema versions, nonfinite numbers, and open extra-usage fields", () => {
    expect(parseQuotaSnapshot(snapshot({ schemaVersion: 2 }))).toBeNull();
    expect(
      parseQuotaSnapshot(
        snapshot({
          accounts: [
            account({
              current: observation({
                extraUsage: {
                  ...(observation().extraUsage as object),
                  secret: "not allowed",
                },
              }),
            }),
          ],
        }),
      ),
    ).toBeNull();
    expect(
      parseQuotaSnapshot(
        snapshot({
          accounts: [
            account({
              current: observation({
                windows: [
                  {
                    ...observation().windows[0],
                    utilizationPercent: Number.NaN,
                  },
                ],
              }),
            }),
          ],
        }),
      ),
    ).toBeNull();
  });

  it("validates history observations and keeps exact reported reset timestamps", () => {
    const parsed = parseQuotaHistory({
      schemaVersion: 1,
      mode: "live",
      generatedAt: timestamp,
      observations: [observation()],
      truncated: false,
      diagnostics: [],
    });
    expect(parsed?.observations[0].windows[0].resetsAt).toBe(
      "2026-10-09T16:00:00Z",
    );
    expect(
      parseQuotaHistory({
        schemaVersion: 1,
        mode: "live",
        generatedAt: timestamp,
        observations: [
          observation({ status: "http_error", windows: [], extraUsage: null }),
        ],
        truncated: false,
        diagnostics: [],
      }),
    ).not.toBeNull();
  });

  it("accepts offline mode in quota snapshot and history payloads", () => {
    const offlineSnapshot = parseQuotaSnapshot(snapshot({ mode: "offline" }));
    expect(offlineSnapshot?.mode).toBe("offline");

    const offlineHistory = parseQuotaHistory({
      schemaVersion: 1,
      mode: "offline",
      generatedAt: timestamp,
      observations: [observation()],
      truncated: false,
      diagnostics: [],
    });
    expect(offlineHistory?.mode).toBe("offline");
  });

  it("rejects null or non-finite durationSeconds in observations", () => {
    expect(
      parseQuotaSnapshot(
        snapshot({
          accounts: [
            account({ current: observation({ durationSeconds: null }) }),
          ],
        }),
      ),
    ).toBeNull();
    expect(
      parseQuotaSnapshot(
        snapshot({
          accounts: [
            account({ current: observation({ durationSeconds: -0.1 }) }),
          ],
        }),
      ),
    ).toBeNull();
  });
});
