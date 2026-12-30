import type {
  QuotaAccount,
  QuotaDiagnostic,
  QuotaEdge,
  QuotaEdgeKind,
  QuotaExtraUsage,
  QuotaHistory,
  QuotaMode,
  QuotaObservation,
  QuotaObservationStatus,
  QuotaReportedAmount,
  QuotaSnapshot,
  QuotaStatus,
  QuotaWindow,
} from "./quotaTypes";

const IDENTIFIER = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/;
const EDGE_KINDS: QuotaEdgeKind[] = [
  "baseline",
  "usage_changed",
  "reset_changed",
  "limit_changed",
  "availability_changed",
  "window_added",
  "window_removed",
  "gap_started",
  "gap_recovered",
];
const OBSERVATION_STATUSES: QuotaObservationStatus[] = [
  "ok",
  "credentials_missing",
  "credentials_invalid",
  "credentials_expired",
  "http_error",
  "transport_error",
  "invalid_response",
];
const SNAPSHOT_STATUSES: QuotaStatus[] = [
  "loading",
  "ready",
  "disabled",
  "unavailable",
];

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isText(value: unknown, max = 256): value is string {
  if (typeof value !== "string" || value.length === 0 || value.length > max) {
    return false;
  }
  for (const character of value) {
    const codePoint = character.codePointAt(0)!;
    if (codePoint <= 31 || codePoint === 127) return false;
  }
  return true;
}

function isIdentifier(value: unknown): value is string {
  return typeof value === "string" && IDENTIFIER.test(value);
}

function isUtcTimestamp(value: unknown): value is string {
  if (
    typeof value !== "string" ||
    !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/.test(value)
  ) {
    return false;
  }
  const parsed = Date.parse(value);
  if (!Number.isFinite(parsed)) return false;
  const date = new Date(parsed);
  return (
    date.toISOString().slice(0, 19) === value.slice(0, 19) &&
    value.slice(0, 10) === date.toISOString().slice(0, 10)
  );
}

function isNullableNumber(value: unknown): value is number | null {
  return (
    value === null || (typeof value === "number" && Number.isFinite(value))
  );
}

function parseDiagnostic(value: unknown): QuotaDiagnostic | null {
  if (
    !isRecord(value) ||
    !isIdentifier(value.code) ||
    !Number.isSafeInteger(value.count) ||
    (value.count as number) < 0
  ) {
    return null;
  }
  return { code: value.code, count: value.count as number };
}

function parseDiagnostics(value: unknown): QuotaDiagnostic[] | null {
  if (!Array.isArray(value) || value.length > 500) return null;
  const parsed = value.map(parseDiagnostic);
  return parsed.some((item) => item === null)
    ? null
    : (parsed as QuotaDiagnostic[]);
}

function hasOnlyKeys(value: Record<string, unknown>, keys: string[]): boolean {
  return Object.keys(value).every((key) => keys.includes(key));
}

function parseReportedAmount(value: unknown): QuotaReportedAmount | null {
  if (
    !isRecord(value) ||
    !hasOnlyKeys(value, ["limitDollars", "usedDollars", "remainingDollars"]) ||
    !isNullableNumber(value.limitDollars) ||
    !isNullableNumber(value.usedDollars) ||
    !isNullableNumber(value.remainingDollars) ||
    [value.limitDollars, value.usedDollars, value.remainingDollars].some(
      (amount) => amount !== null && amount < 0,
    )
  ) {
    return null;
  }
  return {
    limitDollars: value.limitDollars,
    usedDollars: value.usedDollars,
    remainingDollars: value.remainingDollars,
  };
}

function parseExtraUsage(value: unknown): QuotaExtraUsage | null {
  if (
    !isRecord(value) ||
    !hasOnlyKeys(value, [
      "enabled",
      "userDisabled",
      "spendLimitReached",
      "utilizationPercent",
      "monthlyLimit",
      "usedCredits",
      "decimalPlaces",
      "currency",
    ]) ||
    (value.enabled !== null && typeof value.enabled !== "boolean") ||
    (value.userDisabled !== null && typeof value.userDisabled !== "boolean") ||
    (value.spendLimitReached !== null &&
      typeof value.spendLimitReached !== "boolean") ||
    !isNullableNumber(value.utilizationPercent) ||
    (value.utilizationPercent !== null && value.utilizationPercent < 0) ||
    !isNullableNumber(value.monthlyLimit) ||
    !isNullableNumber(value.usedCredits) ||
    [value.monthlyLimit, value.usedCredits].some(
      (amount) => amount !== null && amount < 0,
    ) ||
    (value.decimalPlaces !== null &&
      (!Number.isInteger(value.decimalPlaces) ||
        (value.decimalPlaces as number) < 0 ||
        (value.decimalPlaces as number) > 9)) ||
    (value.currency !== null &&
      (typeof value.currency !== "string" ||
        !/^[A-Z]{3}$/.test(value.currency)))
  ) {
    return null;
  }
  return {
    enabled: value.enabled as boolean | null,
    userDisabled: value.userDisabled as boolean | null,
    spendLimitReached: value.spendLimitReached as boolean | null,
    utilizationPercent: value.utilizationPercent,
    monthlyLimit: value.monthlyLimit,
    usedCredits: value.usedCredits,
    decimalPlaces: value.decimalPlaces as number | null,
    currency: value.currency as string | null,
  };
}

function parseWindow(value: unknown): QuotaWindow | null {
  if (
    !isRecord(value) ||
    !isIdentifier(value.id) ||
    !isText(value.label, 120) ||
    !isNullableNumber(value.utilizationPercent) ||
    (value.resetsAt !== null && !isUtcTimestamp(value.resetsAt)) ||
    (value.available !== null && typeof value.available !== "boolean") ||
    !isNullableNumber(value.limit) ||
    !isNullableNumber(value.remaining) ||
    (value.unit !== null && !isText(value.unit, 40)) ||
    ("reported" in value &&
      value.reported !== null &&
      !parseReportedAmount(value.reported))
  ) {
    return null;
  }
  return {
    id: value.id,
    label: value.label,
    utilizationPercent: value.utilizationPercent,
    resetsAt: value.resetsAt,
    available: value.available,
    limit: value.limit,
    remaining: value.remaining,
    unit: value.unit,
    ...("reported" in value
      ? {
          reported:
            value.reported === null
              ? null
              : parseReportedAmount(value.reported)!,
        }
      : {}),
  };
}

function parseEdge(value: unknown): QuotaEdge | null {
  if (
    !isRecord(value) ||
    (value.windowId !== null && !isIdentifier(value.windowId)) ||
    !EDGE_KINDS.includes(value.kind as QuotaEdgeKind) ||
    !isNullableNumber(value.utilizationDelta)
  ) {
    return null;
  }
  return {
    windowId: value.windowId,
    kind: value.kind as QuotaEdgeKind,
    utilizationDelta: value.utilizationDelta,
  };
}

function parseObservation(value: unknown): QuotaObservation | null {
  if (
    !isRecord(value) ||
    value.schemaVersion !== 1 ||
    !isText(value.id, 160) ||
    !isText(value.runId, 100) ||
    !isIdentifier(value.provider) ||
    !isText(value.accountKey, 160) ||
    !isText(value.accountLabel, 120) ||
    value.identity !== "unverified" ||
    !isUtcTimestamp(value.startedAt) ||
    !isUtcTimestamp(value.observedAt) ||
    (value.previousSuccessAt !== null &&
      !isUtcTimestamp(value.previousSuccessAt)) ||
    !OBSERVATION_STATUSES.includes(value.status as QuotaObservationStatus) ||
    !isNullableNumber(value.httpStatus) ||
    !isNullableNumber(value.retryAfterSeconds) ||
    !isUtcTimestamp(value.nextAttemptAt) ||
    typeof value.durationSeconds !== "number" ||
    !Number.isFinite(value.durationSeconds) ||
    value.durationSeconds < 0 ||
    !Array.isArray(value.windows) ||
    value.windows.length > 64 ||
    !Array.isArray(value.edges) ||
    value.edges.length > 128
  ) {
    return null;
  }
  if (
    (value.status !== "ok" && value.windows.length !== 0) ||
    (value.httpStatus !== null &&
      (!Number.isInteger(value.httpStatus) ||
        (value.httpStatus as number) < 100 ||
        (value.httpStatus as number) > 599)) ||
    (value.retryAfterSeconds !== null &&
      (value.retryAfterSeconds as number) < 0)
  ) {
    return null;
  }
  const windows = value.windows.map(parseWindow);
  const edges = value.edges.map(parseEdge);
  const extraUsage =
    value.extraUsage === undefined || value.extraUsage === null
      ? value.extraUsage
      : parseExtraUsage(value.extraUsage);
  if (
    windows.some((item) => item === null) ||
    edges.some((item) => item === null) ||
    (value.extraUsage !== undefined &&
      value.extraUsage !== null &&
      !extraUsage) ||
    (value.status !== "ok" && extraUsage !== null && extraUsage !== undefined)
  ) {
    return null;
  }
  return {
    schemaVersion: 1,
    id: value.id,
    runId: value.runId,
    provider: value.provider,
    accountKey: value.accountKey,
    accountLabel: value.accountLabel,
    identity: "unverified",
    startedAt: value.startedAt,
    observedAt: value.observedAt,
    previousSuccessAt: value.previousSuccessAt,
    status: value.status as QuotaObservationStatus,
    httpStatus: value.httpStatus,
    retryAfterSeconds: value.retryAfterSeconds,
    nextAttemptAt: value.nextAttemptAt,
    durationSeconds: value.durationSeconds as number,
    windows: windows as QuotaWindow[],
    edges: edges as QuotaEdge[],
    ...(value.extraUsage !== undefined
      ? { extraUsage: extraUsage as QuotaExtraUsage | null }
      : {}),
  };
}

function parseAccount(value: unknown): QuotaAccount | null {
  if (
    !isRecord(value) ||
    !isIdentifier(value.provider) ||
    !isText(value.accountKey, 160) ||
    !isText(value.accountLabel, 120) ||
    value.identity !== "unverified" ||
    !["supported", "missing_credentials", "unsupported"].includes(
      value.coverage as string,
    ) ||
    !["fresh", "stale", "unavailable", "unknown"].includes(
      value.freshness as string,
    ) ||
    (value.nextAttemptAt !== null && !isUtcTimestamp(value.nextAttemptAt))
  ) {
    return null;
  }
  const latest = value.latest === null ? null : parseObservation(value.latest);
  const current =
    value.current === null ? null : parseObservation(value.current);
  const previous =
    value.previous === null ? null : parseObservation(value.previous);
  if (
    (value.latest !== null && !latest) ||
    (value.current !== null && !current) ||
    (value.previous !== null && !previous)
  ) {
    return null;
  }
  return {
    provider: value.provider,
    accountKey: value.accountKey,
    accountLabel: value.accountLabel,
    identity: "unverified",
    coverage: value.coverage as QuotaAccount["coverage"],
    freshness: value.freshness as QuotaAccount["freshness"],
    latest,
    current,
    previous,
    nextAttemptAt: value.nextAttemptAt,
  };
}

function parseObservationList(value: unknown): QuotaObservation[] | null {
  if (!Array.isArray(value) || value.length > 10000) return null;
  const parsed = value.map(parseObservation);
  return parsed.some((item) => item === null)
    ? null
    : (parsed as QuotaObservation[]);
}

const QUOTA_MODES: readonly QuotaMode[] = ["live", "demo", "offline"];

export function parseQuotaSnapshot(value: unknown): QuotaSnapshot | null {
  if (
    !isRecord(value) ||
    value.schemaVersion !== 1 ||
    !QUOTA_MODES.includes(value.mode as QuotaMode) ||
    !SNAPSHOT_STATUSES.includes(value.status as QuotaStatus) ||
    !isUtcTimestamp(value.generatedAt) ||
    !Array.isArray(value.accounts) ||
    value.accounts.length > 256 ||
    !isRecord(value.retention) ||
    value.retention.days !== 7 ||
    value.retention.maxObservations !== 10000 ||
    typeof value.retention.truncated !== "boolean"
  ) {
    return null;
  }
  const diagnostics = parseDiagnostics(value.diagnostics);
  const accounts = value.accounts.map(parseAccount);
  if (
    !diagnostics ||
    accounts.some((item) => item === null) ||
    new Set((accounts as QuotaAccount[]).map((account) => account.accountKey))
      .size !== accounts.length
  ) {
    return null;
  }
  return {
    schemaVersion: 1,
    mode: value.mode as QuotaMode,
    status: value.status as QuotaStatus,
    generatedAt: value.generatedAt,
    accounts: accounts as QuotaAccount[],
    diagnostics,
    retention: {
      days: 7,
      maxObservations: 10000,
      truncated: value.retention.truncated,
    },
  };
}

export function parseQuotaHistory(value: unknown): QuotaHistory | null {
  if (
    !isRecord(value) ||
    value.schemaVersion !== 1 ||
    !QUOTA_MODES.includes(value.mode as QuotaMode) ||
    !isUtcTimestamp(value.generatedAt) ||
    typeof value.truncated !== "boolean"
  ) {
    return null;
  }
  const observations = parseObservationList(value.observations);
  const diagnostics = parseDiagnostics(value.diagnostics);
  if (!observations || !diagnostics) return null;
  return {
    schemaVersion: 1,
    mode: value.mode as QuotaMode,
    generatedAt: value.generatedAt,
    observations,
    truncated: value.truncated,
    diagnostics,
  };
}
