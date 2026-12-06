import type {
  UsageGroup,
  UsageObserved,
  UsagePricing,
  UsageSnapshot,
  UsageWindow,
} from "../usageTypes";

export const emptyObserved: UsageObserved = {
  events: 0,
  tokens: { input: null, output: null, cacheRead: null, cacheWrite: null },
  missing: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
  writes: {},
};

const completePrice: UsagePricing = {
  currency: "USD",
  listEstimate: true,
  knownCostUSD: "0.0042",
  costUSD: "0.0042",
  partial: false,
  pricedEvents: 1,
  unpricedEvents: 0,
  excludedEvents: 0,
  zeroUsageEvents: 0,
  reasons: {},
};

const unknownFullPrice: UsagePricing = {
  currency: "USD",
  listEstimate: true,
  knownCostUSD: "0.0042",
  costUSD: null,
  partial: true,
  pricedEvents: 1,
  unpricedEvents: 1,
  excludedEvents: 1,
  zeroUsageEvents: 0,
  reasons: { "missing-rate": 1, "non-bedrock-provider": 1 },
};

const observed: UsageObserved = {
  events: 3,
  tokens: { input: 1200, output: 320, cacheRead: null, cacheWrite: 22 },
  missing: { input: 2, output: 0, cacheRead: 3, cacheWrite: 0 },
  writes: { "under-1s": 4, "1-5s": 18 },
};

const bedrockModel: UsageGroup = {
  key: "anthropic.claude-3.7-sonnet",
  name: "Claude 3.7 Sonnet",
  observed: {
    events: 1,
    tokens: { input: 700, output: 200, cacheRead: 40, cacheWrite: 8 },
    missing: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
    writes: {},
  },
  pricing: completePrice,
};

const excludedModel: UsageGroup = {
  key: "openai.gpt-4.1",
  name: "OpenAI GPT-4.1",
  observed: {
    events: 1,
    tokens: { input: 500, output: 120, cacheRead: null, cacheWrite: null },
    missing: { input: 0, output: 0, cacheRead: 1, cacheWrite: 1 },
    writes: {},
  },
  pricing: {
    currency: "USD",
    listEstimate: true,
    knownCostUSD: "0",
    costUSD: null,
    partial: true,
    pricedEvents: 0,
    unpricedEvents: 0,
    excludedEvents: 1,
    zeroUsageEvents: 0,
    reasons: { "non-bedrock-provider": 1 },
  },
};

function makeWindow(start: string, end: string, date?: string): UsageWindow {
  return {
    start,
    end,
    ...(date ? { date } : {}),
    observed,
    pricing: unknownFullPrice,
    byModel: [bedrockModel, excludedModel],
    byAgent: [
      {
        key: "pi:session-42",
        name: "Primary session",
        observed,
        pricing: unknownFullPrice,
      },
    ],
    byWorkspace: [
      {
        key: "/work/usage-demo",
        name: "usage-demo",
        observed,
        pricing: unknownFullPrice,
      },
    ],
  };
}

const today = makeWindow("2026-10-09T00:00:00Z", "2026-10-09T05:05:00Z");
const allTime = makeWindow("1970-01-01T00:00:00Z", "2026-10-09T05:05:00Z");

export const usageSnapshotFixture: UsageSnapshot = {
  version: 1,
  mode: "live",
  status: "ready",
  generatedAt: "2026-10-09T05:05:00Z",
  timezone: "UTC",
  coverageComplete: false,
  coverageNote:
    "Observed local usage; history is incomplete and does not establish liveness.",
  pricingScope:
    "Bedrock list-price estimates only; other provider tokens remain visible.",
  undatedEvents: 1,
  diagnostics: [{ code: "history-partial", count: 1 }],
  windows: {
    today,
    lastHour: makeWindow("2026-10-09T04:05:00Z", "2026-10-09T05:05:00Z"),
    monthToDate: makeWindow("2026-10-01T00:00:00Z", "2026-10-09T05:05:00Z"),
    allTime,
  },
  daily: [
    makeWindow("2026-10-08T00:00:00Z", "2026-10-08T23:59:59Z", "2026-10-08"),
    makeWindow("2026-10-09T00:00:00Z", "2026-10-09T23:59:59Z", "2026-10-09"),
  ],
};

export function emptyUsageSnapshot(): UsageSnapshot {
  const emptyWindow = (start: string, end: string): UsageWindow => ({
    start,
    end,
    observed: emptyObserved,
    pricing: {
      currency: "USD",
      listEstimate: true,
      knownCostUSD: "0",
      costUSD: "0",
      partial: false,
      pricedEvents: 0,
      unpricedEvents: 0,
      excludedEvents: 0,
      zeroUsageEvents: 0,
      reasons: {},
    },
    byModel: [],
    byAgent: [],
    byWorkspace: [],
  });
  return {
    version: 1,
    mode: "live",
    status: "ready",
    generatedAt: "2026-10-09T05:05:00Z",
    timezone: "UTC",
    coverageComplete: false,
    coverageNote: "Observed local usage only.",
    pricingScope: "Bedrock list-price estimates only.",
    undatedEvents: 0,
    diagnostics: [],
    windows: {
      today: emptyWindow("2026-10-09T00:00:00Z", "2026-10-09T05:05:00Z"),
      lastHour: emptyWindow("2026-10-09T04:05:00Z", "2026-10-09T05:05:00Z"),
      monthToDate: emptyWindow("2026-10-01T00:00:00Z", "2026-10-09T05:05:00Z"),
      allTime: emptyWindow("1970-01-01T00:00:00Z", "2026-10-09T05:05:00Z"),
    },
    daily: [],
  };
}
