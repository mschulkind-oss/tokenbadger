// Wire-contract parser for /api/usage/v1 (mirrors internal/ledger/project/usage.go).
// Retained for cross-language golden contract tests against frontend/src/testdata/ and frontend/src/test/fixtures/.

import type {
  UsageCache,
  UsageClientCost,
  UsageIndependentEvidence,
  UsageDiagnostic,
  UsageGroup,
  UsageMissing,
  UsageObserved,
  UsagePricing,
  UsageSnapshot,
  UsageSubscription,
  UsageTokens,
  UsageWindow,
  UsageWindows,
} from "./usageTypes";

const TOKEN_KEYS = ["input", "output", "cacheRead", "cacheWrite"] as const;
const WINDOW_KEYS = ["today", "lastHour", "monthToDate", "allTime"] as const;
const TECHNICAL_KEY = /^[A-Za-z0-9_./:@+-]{1,160}$/;
const CODE = /^[a-z][a-z0-9_.:-]{0,79}$/;
const WRITE_KEY = /^[\p{L}\p{N}][\p{L}\p{N} _./:+<>=%()-]{0,79}$/u;
const DECIMAL = /^(?:0|[1-9]\d*)(?:\.\d+)?$/;
const RFC3339 =
  /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function hasNoControls(value: string): boolean {
  for (const character of value) {
    const codePoint = character.codePointAt(0)!;
    if (codePoint <= 31 || codePoint === 127) return false;
  }
  return true;
}

function safeText(
  value: unknown,
  maximum: number,
  allowEmpty = false,
): value is string {
  return (
    typeof value === "string" &&
    value.length <= maximum &&
    (allowEmpty || value.length > 0) &&
    hasNoControls(value)
  );
}

function isCount(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function hasValidTimestamp(value: unknown): value is string {
  if (typeof value !== "string" || !RFC3339.test(value)) return false;
  if (!isDate(value.slice(0, 10))) return false;
  const hour = Number(value.slice(11, 13));
  const minute = Number(value.slice(14, 16));
  const second = Number(value.slice(17, 19));
  if (hour > 23 || minute > 59 || second > 59) return false;
  const zone = value.endsWith("Z") ? null : value.slice(-6);
  if (zone && (Number(zone.slice(1, 3)) > 23 || Number(zone.slice(4, 6)) > 59))
    return false;
  return Number.isFinite(Date.parse(value));
}

function isUtcTimestamp(value: unknown): value is string {
  return (
    hasValidTimestamp(value) &&
    (value.endsWith("Z") || value.endsWith("+00:00"))
  );
}

function isTimestamp(value: unknown): value is string {
  return hasValidTimestamp(value);
}

function isDate(value: unknown): value is string {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(value))
    return false;
  const parsed = new Date(`${value}T00:00:00Z`);
  return (
    Number.isFinite(parsed.valueOf()) &&
    parsed.toISOString().slice(0, 10) === value
  );
}

function parseTokens(value: unknown): UsageTokens | null {
  if (!isRecord(value)) return null;
  const parsed = {} as UsageTokens;
  for (const key of TOKEN_KEYS) {
    const count = value[key];
    if (count !== null && !isCount(count)) return null;
    parsed[key] = count as number | null;
  }
  return parsed;
}

function parseMissing(value: unknown): UsageMissing | null {
  if (!isRecord(value)) return null;
  const parsed = {} as UsageMissing;
  for (const key of TOKEN_KEYS) {
    if (!isCount(value[key])) return null;
    parsed[key] = value[key];
  }
  return parsed;
}

function parseCountMap(
  value: unknown,
  keyPattern: RegExp,
): Record<string, number> | null {
  if (!isRecord(value)) return null;
  const entries = Object.entries(value);
  if (entries.length > 100) return null;
  const result: Record<string, number> = {};
  for (const [key, count] of entries) {
    if (!keyPattern.test(key) || !isCount(count)) return null;
    result[key] = count;
  }
  return result;
}

function parseObserved(value: unknown): UsageObserved | null {
  if (!isRecord(value) || !isCount(value.events)) return null;
  const tokens = parseTokens(value.tokens);
  const missing = parseMissing(value.missing);
  const writes = parseCountMap(value.writes, WRITE_KEY);
  if (!tokens || !missing || !writes) return null;
  return { events: value.events, tokens, missing, writes };
}

function parseSubscription(value: unknown): UsageSubscription | null {
  const observed = parseObserved(value);
  if (!observed || !isRecord(value)) return null;
  if (
    !safeText(value.knownCostUSD, 128) ||
    !DECIMAL.test(value.knownCostUSD) ||
    (value.costUSD !== null &&
      (value.costUSD !== value.knownCostUSD || value.unpricedEvents !== 0)) ||
    !isCount(value.pricedEvents) ||
    !isCount(value.unpricedEvents) ||
    value.pricedEvents + value.unpricedEvents > observed.events
  )
    return null;
  return {
    ...observed,
    knownCostUSD: value.knownCostUSD,
    costUSD: value.costUSD,
    pricedEvents: value.pricedEvents,
    unpricedEvents: value.unpricedEvents,
  };
}

function parsePricing(value: unknown): UsagePricing | null {
  if (!isRecord(value)) return null;
  const reasons = parseCountMap(value.reasons, CODE);
  if (
    value.currency !== "USD" ||
    value.listEstimate !== true ||
    !safeText(value.knownCostUSD, 128) ||
    !DECIMAL.test(value.knownCostUSD) ||
    (value.costUSD !== null &&
      (!safeText(value.costUSD, 128) || !DECIMAL.test(value.costUSD))) ||
    typeof value.partial !== "boolean" ||
    !isCount(value.pricedEvents) ||
    !isCount(value.unpricedEvents) ||
    !isCount(value.excludedEvents) ||
    !isCount(value.zeroUsageEvents) ||
    !reasons
  ) {
    return null;
  }
  if (
    value.excludedEvents > 0 &&
    (value.costUSD !== null ||
      value.partial !== true ||
      reasons?.["non-bedrock-provider"] !== value.excludedEvents)
  ) {
    return null;
  }
  return {
    currency: "USD",
    listEstimate: true,
    knownCostUSD: value.knownCostUSD,
    costUSD: value.costUSD,
    partial: value.partial,
    pricedEvents: value.pricedEvents,
    unpricedEvents: value.unpricedEvents,
    excludedEvents: value.excludedEvents,
    zeroUsageEvents: value.zeroUsageEvents,
    reasons,
  };
}

function parseClientCost(value: unknown): UsageClientCost | null {
  if (
    !isRecord(value) ||
    value.nonAdditive !== true ||
    !isCount(value.records) ||
    !isCount(value.missing) ||
    // Match the Go exact-decimal accumulator, including bounded engine
    // exponent expansion. Aggregates need not fit a JavaScript float.
    !safeText(value.knownUSD, 8192) ||
    !DECIMAL.test(value.knownUSD)
  )
    return null;
  return {
    knownUSD: value.knownUSD,
    records: value.records,
    missing: value.missing,
    nonAdditive: true,
  };
}

function parseIndependent(value: unknown): UsageIndependentEvidence | null {
  if (
    !isRecord(value) ||
    value.nonAdditive !== true ||
    !isCount(value.operations) ||
    !isCount(value.summaryRecords) ||
    !isCount(value.diagnosticRecords)
  )
    return null;
  const tokens = parseTokens(value.tokens),
    missing = parseMissing(value.missing);
  const summaryObserved =
    value.summaryObserved === undefined
      ? undefined
      : parseObserved(value.summaryObserved);
  if (!tokens || !missing || summaryObserved === null) return null;
  return {
    nonAdditive: true,
    operations: value.operations,
    tokens,
    missing,
    summaryRecords: value.summaryRecords,
    diagnosticRecords: value.diagnosticRecords,
    ...(summaryObserved ? { summaryObserved } : {}),
  };
}

function parseCache(value: unknown): UsageCache | null {
  if (
    !isRecord(value) ||
    typeof value.phase !== "string" ||
    !CODE.test(value.phase) ||
    typeof value.complete !== "boolean" ||
    typeof value.stale !== "boolean" ||
    !(value.lastSuccessAt === null || isTimestamp(value.lastSuccessAt)) ||
    !(value.updatedAt === null || isTimestamp(value.updatedAt)) ||
    !isCount(value.filesCompleted) ||
    !isCount(value.filesPending) ||
    !isCount(value.bytesCommitted)
  )
    return null;
  const diagnostics = parseDiagnostics(value.diagnostics);
  if (!diagnostics) return null;
  return {
    phase: value.phase,
    complete: value.complete,
    stale: value.stale,
    lastSuccessAt: value.lastSuccessAt,
    updatedAt: value.updatedAt,
    filesCompleted: value.filesCompleted,
    filesPending: value.filesPending,
    bytesCommitted: value.bytesCommitted,
    diagnostics,
  };
}

function validTimezone(value: unknown): value is string {
  if (value === "Local" || value === "UTC") return true;
  if (
    typeof value !== "string" ||
    value.length > 100 ||
    !/^[A-Za-z0-9_+-]+(?:\/[A-Za-z0-9_+-]+)*$/.test(value)
  )
    return false;
  try {
    new Intl.DateTimeFormat("en", { timeZone: value });
    return true;
  } catch {
    return false;
  }
}

function parseGroup(
  value: unknown,
  kind: "model" | "agent" | "workspace",
): UsageGroup | null {
  if (!isRecord(value)) return null;
  if (!safeText(value.key, kind === "workspace" ? 4096 : 160)) return null;
  const key = value.key;
  const keyIsValid =
    key === "(unknown)" ||
    (kind === "workspace"
      ? key === "unknown" ||
        key === "synthetic-workspace" ||
        key.startsWith("/")
      : TECHNICAL_KEY.test(key));
  if (!keyIsValid || !safeText(value.name, 160)) return null;
  const name = value.name;
  const observed = parseObserved(value.observed);
  const pricing = parsePricing(value.pricing);
  const clientCost =
    value.clientCost === undefined
      ? undefined
      : parseClientCost(value.clientCost);
  const subscription =
    value.subscription === undefined
      ? undefined
      : parseSubscription(value.subscription);
  if (!observed || !pricing || clientCost === null || subscription === null)
    return null;
  return {
    key,
    name,
    observed,
    pricing,
    ...(clientCost ? { clientCost } : {}),
    ...(subscription ? { subscription } : {}),
  };
}

function parseGroups(
  value: unknown,
  kind: "model" | "agent" | "workspace",
): UsageGroup[] | null {
  if (!Array.isArray(value) || value.length > 500) return null;
  const groups = value.map((group) => parseGroup(group, kind));
  if (groups.some((group) => group === null)) return null;
  return groups as UsageGroup[];
}

function parseWindow(value: unknown, daily = false): UsageWindow | null {
  if (!isRecord(value) || !isTimestamp(value.start) || !isTimestamp(value.end))
    return null;
  if (Date.parse(value.start) > Date.parse(value.end)) return null;
  if (value.date !== undefined && !isDate(value.date)) return null;
  if (daily && !isDate(value.date)) return null;
  const observed = parseObserved(value.observed);
  const pricing = parsePricing(value.pricing);
  const byModel = parseGroups(value.byModel, "model");
  const byAgent = parseGroups(value.byAgent, "agent");
  const byWorkspace = parseGroups(value.byWorkspace, "workspace");
  const clientCost =
    value.clientCost === undefined
      ? undefined
      : parseClientCost(value.clientCost);
  const independentEvidence =
    value.independentEvidence === undefined
      ? undefined
      : parseIndependent(value.independentEvidence);
  const subscription =
    value.subscription === undefined
      ? undefined
      : parseSubscription(value.subscription);
  if (
    clientCost === null ||
    independentEvidence === null ||
    subscription === null
  )
    return null;
  if (!observed || !pricing || !byModel || !byAgent || !byWorkspace)
    return null;
  return {
    start: value.start,
    end: value.end,
    ...(typeof value.date === "string" ? { date: value.date } : {}),
    observed,
    pricing,
    byModel,
    byAgent,
    byWorkspace,
    ...(clientCost ? { clientCost } : {}),
    ...(independentEvidence ? { independentEvidence } : {}),
    ...(subscription ? { subscription } : {}),
  };
}

function parseWindows(value: unknown): UsageWindows | null {
  if (!isRecord(value)) return null;
  const parsed = {} as UsageWindows;
  for (const key of WINDOW_KEYS) {
    const window = parseWindow(value[key]);
    if (!window) return null;
    parsed[key] = window;
  }
  return parsed;
}

function parseDiagnostics(value: unknown): UsageDiagnostic[] | null {
  if (!Array.isArray(value) || value.length > 500) return null;
  const diagnostics: UsageDiagnostic[] = [];
  for (const entry of value) {
    if (
      !isRecord(entry) ||
      !safeText(entry.code, 80) ||
      !CODE.test(entry.code) ||
      !isCount(entry.count)
    )
      return null;
    diagnostics.push({ code: entry.code, count: entry.count });
  }
  return diagnostics;
}

export function parseUsageSnapshot(value: unknown): UsageSnapshot | null {
  if (
    !isRecord(value) ||
    value.version !== 1 ||
    !["live", "demo"].includes(value.mode as string) ||
    ![
      "loading",
      "ready",
      "unavailable",
      "disabled",
      "uninitialized",
      "initializing",
      "updating",
      "failed",
    ].includes(value.status as string) ||
    !validTimezone(value.timezone) ||
    value.coverageComplete !== false ||
    !(value.generatedAt === null || isUtcTimestamp(value.generatedAt)) ||
    !safeText(value.coverageNote, 500) ||
    !safeText(value.pricingScope, 500) ||
    !isCount(value.undatedEvents)
  ) {
    return null;
  }
  const diagnostics = parseDiagnostics(value.diagnostics);
  if (!diagnostics || !Array.isArray(value.daily) || value.daily.length > 400)
    return null;
  const daily = value.daily.map((window) => parseWindow(window, true));
  if (daily.some((window) => window === null)) return null;
  for (let index = 1; index < daily.length; index += 1) {
    if (Date.parse(daily[index - 1]!.start) > Date.parse(daily[index]!.start))
      return null;
  }

  const cache = value.cache === undefined ? undefined : parseCache(value.cache);
  if (
    cache === null ||
    (value.rangeOnly !== undefined && typeof value.rangeOnly !== "boolean")
  )
    return null;
  const range =
    value.range === undefined ? undefined : parseWindow(value.range);
  if (range === null) return null;
  const windows = value.windows === null ? null : parseWindows(value.windows);
  if (value.windows !== null && !windows) return null;
  if (value.rangeOnly === true) {
    if (!range || windows !== null || daily.length !== 0) return null;
  } else if (value.status === "ready" && !windows) return null;
  if (
    (windows || range || value.status === "ready") &&
    !isUtcTimestamp(value.generatedAt)
  )
    return null;
  return {
    version: 1,
    mode: value.mode as UsageSnapshot["mode"],
    status: value.status as UsageSnapshot["status"],
    generatedAt: value.generatedAt,
    timezone: value.timezone,
    coverageComplete: false,
    coverageNote: value.coverageNote,
    pricingScope: value.pricingScope,
    undatedEvents: value.undatedEvents,
    diagnostics,
    windows,
    daily: daily as UsageWindow[],
    ...(cache ? { cache } : {}),
    ...(range ? { range } : {}),
    ...(typeof value.rangeOnly === "boolean"
      ? { rangeOnly: value.rangeOnly }
      : {}),
  };
}
