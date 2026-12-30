// Wire-contract parser for /api/ledger/* (mirrors internal/ledger/wire/types.go).
// Retained for cross-language golden contract tests against frontend/src/testdata/ledger-*.json.

import {
  COVERAGE_STATEMENT,
  FLAG_CODES,
  LEDGER_VERSION,
  SCENARIO_LABEL,
} from "./ledgerTypes";
import type {
  CoordinatorSession,
  Coordinators,
  LedgerCollector,
  LedgerCoverage,
  LedgerCoverageAnswer,
  LedgerCoverageCounts,
  LedgerFlag,
  LedgerHarness,
  LedgerHeader,
  LedgerRange,
  LedgerRun,
  LedgerScenario,
  LedgerSegment,
  LedgerSeries,
  LedgerSession,
  LedgerSideUsage,
  LedgerStatus,
  LedgerSubscription,
  LedgerTokens,
  LedgerTotals,
  LedgerUsage,
  PendingLaunch,
  UnlinkedSession,
} from "./ledgerTypes";

const CODE = /^[a-z][a-z0-9_.:-]{0,79}$/;
const DECIMAL = /^(?:0|[1-9]\d*)(?:\.\d+)?$/;
const INSTANT = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/;
const SESSION_ID = /^[A-Za-z0-9._:-]{1,128}$/;
const MAX_ROWS = 10_000;

type Dict = Record<string, unknown>;

function isRecord(value: unknown): value is Dict {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function safeText(
  value: unknown,
  maximum: number,
  allowEmpty = false,
): value is string {
  if (typeof value !== "string" || value.length > maximum) return false;
  if (value.length === 0) return allowEmpty;
  for (const character of value) {
    const codePoint = character.codePointAt(0)!;
    if (codePoint <= 31 || codePoint === 127) return false;
  }
  return true;
}

function isCount(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0;
}

function isMoney(value: unknown): value is string {
  return typeof value === "string" && value.length <= 64 && DECIMAL.test(value);
}

function isInstant(value: unknown): value is string {
  if (typeof value !== "string" || !INSTANT.test(value)) return false;
  const parsed = new Date(value);
  return !Number.isNaN(parsed.valueOf()) && parsed.toISOString() === value;
}

function isCode(value: unknown): value is string {
  return typeof value === "string" && CODE.test(value);
}

function nullable<T>(value: unknown, check: (v: unknown) => v is T): boolean {
  return value === null || check(value);
}

function oneOf<T extends string>(
  value: unknown,
  allowed: readonly T[],
): value is T {
  return (
    typeof value === "string" && (allowed as readonly string[]).includes(value)
  );
}

function isLabel(value: unknown): value is string {
  return safeText(value, 256);
}

function isModel(value: unknown): value is string {
  return safeText(value, 200);
}

function isPath(value: unknown): value is string {
  return safeText(value, 4096);
}

function isSessionId(value: unknown): value is string {
  return typeof value === "string" && SESSION_ID.test(value);
}

function array<T>(
  value: unknown,
  parse: (item: unknown) => T | null,
): T[] | null {
  if (!Array.isArray(value) || value.length > MAX_ROWS) return null;
  const parsed: T[] = [];
  for (const item of value) {
    const result = parse(item);
    if (result === null) return null;
    parsed.push(result);
  }
  return parsed;
}

function countMap(value: unknown): Record<string, number> | null {
  if (!isRecord(value)) return null;
  const entries = Object.entries(value);
  if (entries.length > 100) return null;
  const result: Record<string, number> = {};
  for (const [key, count] of entries) {
    if (!isCode(key) || !isCount(count)) return null;
    result[key] = count;
  }
  return result;
}

const TOKEN_KEYS = [
  "input",
  "output",
  "cacheRead",
  "cacheWrite5m",
  "cacheWrite1h",
  "cacheWriteUnsplit",
] as const;

function parseTokens(value: unknown): LedgerTokens | null {
  if (!isRecord(value)) return null;
  const tokens = {} as LedgerTokens;
  for (const key of TOKEN_KEYS) {
    const count = value[key];
    if (!isCount(count)) return null;
    tokens[key] = count;
  }
  return tokens;
}

const USAGE_COUNTS = [
  "nonTerminal",
  "unknownCounter",
  "routeAssumed",
  "durationInferred",
  "providerUnknown",
] as const;

// A cost may be complete only when nothing was unpriced; otherwise it is null.
function parseCostPair(value: Dict): boolean {
  if (!isMoney(value.knownCostUSD)) return false;
  if (value.costUSD === null) return true;
  return isMoney(value.costUSD) && value.costUSD === value.knownCostUSD;
}

function parseSubscription(value: unknown): LedgerSubscription | null {
  if (!isRecord(value)) return null;
  const tokens = parseTokens(value.tokens);
  if (
    !tokens ||
    !isCount(value.responses) ||
    !isCount(value.nonTerminal) ||
    !isCount(value.unknownCounter) ||
    !isCount(value.priced) ||
    !isCount(value.unpriced) ||
    value.priced + value.unpriced > value.responses
  )
    return null;
  if (!parseCostPair(value) || (value.costUSD !== null && value.unpriced > 0))
    return null;
  return {
    responses: value.responses,
    tokens,
    nonTerminal: value.nonTerminal,
    unknownCounter: value.unknownCounter,
    knownCostUSD: value.knownCostUSD as string,
    costUSD: value.costUSD as string | null,
    priced: value.priced,
    unpriced: value.unpriced,
  };
}

function parseUsage(value: unknown): LedgerUsage | null {
  if (!isRecord(value)) return null;
  const tokens = parseTokens(value.tokens);
  const subscription = parseSubscription(value.subscription);
  if (
    !tokens ||
    !subscription ||
    !isCount(value.responses) ||
    !isCount(value.unpriced)
  )
    return null;
  if (!parseCostPair(value) || (value.costUSD !== null && value.unpriced > 0))
    return null;
  for (const key of USAGE_COUNTS) if (!isCount(value[key])) return null;
  return {
    responses: value.responses,
    tokens,
    knownCostUSD: value.knownCostUSD as string,
    costUSD: value.costUSD as string | null,
    unpriced: value.unpriced,
    nonTerminal: value.nonTerminal as number,
    unknownCounter: value.unknownCounter as number,
    routeAssumed: value.routeAssumed as number,
    durationInferred: value.durationInferred as number,
    providerUnknown: value.providerUnknown as number,
    subscription,
  };
}

function parseSideUsage(value: unknown): LedgerSideUsage | null {
  const usage = parseUsage(value);
  if (!usage || !isRecord(value)) return null;
  const models = array(value.models, (m) => (isModel(m) ? m : null));
  return models ? { ...usage, models } : null;
}

const RANGE_SOURCES = [
  "explicit",
  "default",
  "sinceModel",
  "session",
  "none",
] as const;

function parseRange(value: unknown): LedgerRange | null {
  if (
    !isRecord(value) ||
    !nullable(value.from, isInstant) ||
    !nullable(value.to, isInstant) ||
    !oneOf(value.source, RANGE_SOURCES)
  )
    return null;
  return {
    from: value.from as string | null,
    to: value.to as string | null,
    source: value.source,
  };
}

const COVERAGE_COUNT_KEYS = [
  "nonTerminal",
  "undated",
  "unknownCounter",
  "unpriced",
  "routeAssumed",
  "durationInferred",
  "providerUnknown",
  "subscription",
  "modelInferred",
] as const;

function parseCoverage(value: unknown): LedgerCoverage | null {
  if (!isRecord(value) || !isRecord(value.responses)) return null;
  const workspaces = array(value.workspaces, (w) => (isPath(w) ? w : null));
  const reasons = countMap(value.unpricedReasons);
  if (
    !workspaces ||
    !reasons ||
    !isCount(value.filesBehind) ||
    !isCount(value.bytesBehind) ||
    !isCount(value.filesError) ||
    !isCount(value.filesGone) ||
    !nullable(value.oldestUnreadModifiedAt, isInstant) ||
    value.statement !== COVERAGE_STATEMENT
  )
    return null;
  const responses = {} as LedgerCoverageCounts;
  for (const key of COVERAGE_COUNT_KEYS) {
    const count = value.responses[key];
    if (!isCount(count)) return null;
    responses[key] = count;
  }
  return {
    workspaces,
    filesBehind: value.filesBehind,
    bytesBehind: value.bytesBehind,
    filesError: value.filesError,
    filesGone: value.filesGone,
    oldestUnreadModifiedAt: value.oldestUnreadModifiedAt as string | null,
    responses,
    unpricedReasons: reasons,
    statement: COVERAGE_STATEMENT,
  };
}

function parseHeader(value: unknown): LedgerHeader | null {
  if (!isRecord(value)) return null;
  const range = parseRange(value.range);
  const coverage = parseCoverage(value.coverage);
  if (
    value.version !== LEDGER_VERSION ||
    !isCount(value.generation) ||
    !isInstant(value.generatedAt) ||
    value.listEstimate !== true ||
    !range ||
    !coverage
  )
    return null;
  return {
    version: LEDGER_VERSION,
    generation: value.generation,
    generatedAt: value.generatedAt,
    listEstimate: true,
    range,
    coverage,
  };
}

const PHASES = ["reading", "idle", "repricing", "error"] as const;
const REASONS = ["collector-elsewhere", "not-observable"] as const;
const WATCHES = ["on", "off"] as const;

function parseCollector(value: unknown): LedgerCollector | null {
  if (!isRecord(value) || typeof value.present !== "boolean") return null;
  const { reason, phase, watch, errorCode } = value;
  if (
    !(reason === null || oneOf(reason, REASONS)) ||
    !(phase === null || oneOf(phase, PHASES)) ||
    !(watch === null || oneOf(watch, WATCHES)) ||
    !nullable(errorCode, isCode)
  )
    return null;
  if (value.present && reason !== null) return null;
  if (!value.present && (phase !== null || watch !== null)) return null;
  return {
    present: value.present,
    reason: reason as LedgerCollector["reason"],
    phase: phase as LedgerCollector["phase"],
    watch: watch as LedgerCollector["watch"],
    errorCode: errorCode as string | null,
  };
}

function parseCounts<K extends string>(
  value: unknown,
  keys: readonly K[],
): Record<K, number> | null {
  if (!isRecord(value)) return null;
  const result = {} as Record<K, number>;
  for (const key of keys) {
    const count = value[key];
    if (!isCount(count)) return null;
    result[key] = count;
  }
  return result;
}

export function parseLedgerStatus(value: unknown): LedgerStatus | null {
  const header = parseHeader(value);
  if (!header || !isRecord(value)) return null;
  const collector = parseCollector(value.collector);
  const files = parseCounts(value.files, [
    "behind",
    "current",
    "error",
    "gone",
  ] as const);
  const skips = parseCounts(value.skips, [
    "synthetic",
    "apiError",
    "malformed",
    "oversize",
  ] as const);
  const catalog = value.catalog;
  if (
    !collector ||
    !files ||
    !skips ||
    !nullable(value.lastCommitAt, isInstant) ||
    !isCount(value.bytesBehind) ||
    !isCount(value.crossRunDuplicates) ||
    !isRecord(catalog) ||
    !safeText(catalog.revision, 128) ||
    !isCount(catalog.repriceRemaining) ||
    typeof catalog.mixedPrices !== "boolean"
  )
    return null;
  return {
    ...header,
    collector,
    lastCommitAt: value.lastCommitAt as string | null,
    files,
    bytesBehind: value.bytesBehind,
    catalog: {
      revision: catalog.revision,
      repriceRemaining: catalog.repriceRemaining,
      mixedPrices: catalog.mixedPrices,
    },
    skips,
    crossRunDuplicates: value.crossRunDuplicates,
  };
}

const HARNESSES = ["claude", "pi"] as const;

function parseFlagCounts(value: unknown): Record<LedgerFlag, number> | null {
  if (!isRecord(value) || Object.keys(value).length !== FLAG_CODES.length)
    return null;
  return parseCounts(value, FLAG_CODES);
}

function parseCoordinatorSession(value: unknown): CoordinatorSession | null {
  if (!isRecord(value)) return null;
  const coordinator = parseSideUsage(value.coordinator);
  const workers = parseSideUsage(value.workers);
  const flags = parseFlagCounts(value.flags);
  if (
    !isSessionId(value.sessionId) ||
    !oneOf(value.harness, HARNESSES) ||
    !isPath(value.workspace) ||
    !nullable(value.firstResponseAt, isInstant) ||
    !nullable(value.lastResponseAt, isInstant) ||
    !coordinator ||
    !workers ||
    !isCount(value.workerCount) ||
    !flags
  )
    return null;
  return {
    sessionId: value.sessionId,
    harness: value.harness,
    workspace: value.workspace,
    firstResponseAt: value.firstResponseAt as string | null,
    lastResponseAt: value.lastResponseAt as string | null,
    coordinator,
    workers,
    workerCount: value.workerCount,
    flags,
  };
}

export function parseCoordinators(value: unknown): Coordinators | null {
  const header = parseHeader(value);
  if (!header || !isRecord(value)) return null;
  const sessions = array(value.sessions, parseCoordinatorSession);
  if (
    !sessions ||
    sessions.length > 1000 ||
    !nullable(value.workspace, isPath) ||
    typeof value.truncated !== "boolean"
  )
    return null;
  return {
    ...header,
    workspace: value.workspace as string | null,
    truncated: value.truncated,
    sessions,
  };
}

function parseSegment(value: unknown): LedgerSegment | null {
  if (
    !isRecord(value) ||
    !isModel(value.model) ||
    !isInstant(value.start) ||
    !isInstant(value.end) ||
    !isCount(value.responses) ||
    !isCount(value.subscriptionResponses) ||
    value.subscriptionResponses > value.responses ||
    !parseCostPair(value)
  )
    return null;
  return {
    model: value.model,
    start: value.start,
    end: value.end,
    responses: value.responses,
    subscriptionResponses: value.subscriptionResponses,
    knownCostUSD: value.knownCostUSD as string,
    costUSD: value.costUSD as string | null,
  };
}

const ROLES = ["coordinator", "worker"] as const;
const EVIDENCE = ["launch-record", "path", "session-header"] as const;
const SCOPES = ["coordinator", "new", "continuing", "outside"] as const;

function parseRun(value: unknown): LedgerRun | null {
  if (!isRecord(value)) return null;
  const inRange = parseUsage(value.inRange);
  const beforeRange = parseUsage(value.beforeRange);
  const observed = array(value.observedModels, (m) => (isModel(m) ? m : null));
  const flags = array(value.flags, (f) =>
    oneOf(f, FLAG_CODES) ? (f as LedgerFlag) : null,
  );
  if (
    !oneOf(value.role, ROLES) ||
    !isSessionId(value.sessionId) ||
    !nullable(value.agentId, isLabel) ||
    !nullable(value.parentAgentId, isLabel) ||
    !nullable(value.agentType, isLabel) ||
    !nullable(value.depth, isCount) ||
    !(value.linkEvidence === null || oneOf(value.linkEvidence, EVIDENCE)) ||
    !nullable(value.requestedAlias, isLabel) ||
    !nullable(value.requestedEffort, isLabel) ||
    !nullable(value.resolvedModel, isModel) ||
    !observed ||
    !nullable(value.firstResponseAt, isInstant) ||
    !nullable(value.lastResponseAt, isInstant) ||
    !oneOf(value.scope, SCOPES) ||
    !inRange ||
    !beforeRange ||
    !flags ||
    new Set(flags).size !== flags.length ||
    (value.role === "coordinator") !== (value.scope === "coordinator")
  )
    return null;
  return {
    role: value.role,
    sessionId: value.sessionId,
    agentId: value.agentId as string | null,
    parentAgentId: value.parentAgentId as string | null,
    agentType: value.agentType as string | null,
    depth: value.depth as number | null,
    linkEvidence: value.linkEvidence as LedgerRun["linkEvidence"],
    requestedAlias: value.requestedAlias as string | null,
    requestedEffort: value.requestedEffort as string | null,
    resolvedModel: value.resolvedModel as string | null,
    observedModels: observed,
    firstResponseAt: value.firstResponseAt as string | null,
    lastResponseAt: value.lastResponseAt as string | null,
    scope: value.scope,
    inRange,
    beforeRange,
    flags,
  };
}

function parseTotals(value: unknown): LedgerTotals | null {
  if (!isRecord(value)) return null;
  const coordinator = parseUsage(value.coordinator);
  const newWorkers = parseUsage(value.newWorkers);
  const continuingWorkers = parseUsage(value.continuingWorkers);
  const sum = parseUsage(value.sum);
  if (!coordinator || !newWorkers || !continuingWorkers || !sum) return null;
  return { coordinator, newWorkers, continuingWorkers, sum };
}

function parseLaunch(value: unknown): PendingLaunch | null {
  if (
    !isRecord(value) ||
    !nullable(value.at, isInstant) ||
    !nullable(value.requestedAlias, isLabel) ||
    !nullable(value.agentType, isLabel)
  )
    return null;
  return {
    at: value.at as string | null,
    requestedAlias: value.requestedAlias as string | null,
    agentType: value.agentType as string | null,
  };
}

function parseScenario(value: unknown): LedgerScenario | null {
  if (!isRecord(value)) return null;
  const reasons = countMap(value.unpricedReasons);
  if (
    value.label !== SCENARIO_LABEL ||
    !isModel(value.model) ||
    !isInstant(value.at) ||
    !parseCostPair(value) ||
    !isCount(value.unpriced) ||
    !isCount(value.subscriptionExcluded) ||
    !reasons ||
    (value.costUSD !== null && value.unpriced > 0)
  )
    return null;
  return {
    label: SCENARIO_LABEL,
    model: value.model,
    at: value.at,
    knownCostUSD: value.knownCostUSD as string,
    costUSD: value.costUSD as string | null,
    unpriced: value.unpriced,
    unpricedReasons: reasons,
    subscriptionExcluded: value.subscriptionExcluded,
  };
}

function parseUnlinked(value: unknown): UnlinkedSession | null {
  if (!isRecord(value)) return null;
  const inRange = parseUsage(value.inRange);
  if (
    !isSessionId(value.sessionId) ||
    !oneOf(value.harness, HARNESSES) ||
    !nullable(value.firstResponseAt, isInstant) ||
    !nullable(value.lastResponseAt, isInstant) ||
    !inRange
  )
    return null;
  return {
    sessionId: value.sessionId,
    harness: value.harness as LedgerHarness,
    firstResponseAt: value.firstResponseAt as string | null,
    lastResponseAt: value.lastResponseAt as string | null,
    inRange,
  };
}

export function parseSession(value: unknown): LedgerSession | null {
  const header = parseHeader(value);
  if (!header || !isRecord(value)) return null;
  const segments = array(value.segments, parseSegment);
  const runs = array(value.runs, parseRun);
  const totals = parseTotals(value.totals);
  const launches = array(value.launchesWithoutUsage, parseLaunch);
  const unlinked = array(value.concurrentUnlinked, parseUnlinked);
  const unlinkedWorkers = parseUsage(value.unlinkedWorkerCalls);
  const scenario =
    value.scenario === null ? null : parseScenario(value.scenario);
  if (
    !isSessionId(value.sessionId) ||
    !oneOf(value.harness, HARNESSES) ||
    !isPath(value.workspace) ||
    !nullable(value.sinceModel, isModel) ||
    !segments ||
    !runs ||
    !totals ||
    !launches ||
    !unlinked ||
    !unlinkedWorkers ||
    (value.scenario !== null && !scenario)
  )
    return null;
  return {
    ...header,
    sessionId: value.sessionId,
    harness: value.harness,
    workspace: value.workspace,
    sinceModel: value.sinceModel as string | null,
    segments,
    runs,
    totals,
    launchesWithoutUsage: launches,
    scenario,
    concurrentUnlinked: unlinked,
    unlinkedWorkerCalls: unlinkedWorkers,
  };
}

function parseBucket(value: unknown): { start: string; end: string } | null {
  if (!isRecord(value) || !isInstant(value.start) || !isInstant(value.end))
    return null;
  return { start: value.start, end: value.end };
}

export function parseSeries(value: unknown): LedgerSeries | null {
  const header = parseHeader(value);
  if (!header || !isRecord(value)) return null;
  const buckets = array(value.buckets, parseBucket);
  if (
    !buckets ||
    buckets.length > 400 ||
    !oneOf(value.bucket, ["hour", "day"] as const) ||
    !safeText(value.timezone, 100) ||
    !oneOf(value.groupBy, ["model", "workspace", "role"] as const)
  )
    return null;
  const groups = array(value.groups, (group) => {
    if (!isRecord(group) || !safeText(group.key, 4096, true)) return null;
    const values = array(group.values, parseUsage);
    if (!values || values.length !== buckets.length) return null;
    return { key: group.key as string, values };
  });
  if (!groups) return null;
  return {
    ...header,
    bucket: value.bucket,
    timezone: value.timezone,
    groupBy: value.groupBy,
    buckets,
    groups,
  };
}

export function parseCoverageAnswer(
  value: unknown,
): LedgerCoverageAnswer | null {
  const header = parseHeader(value);
  if (!header || !isRecord(value)) return null;
  const byWorkspace = array(value.byWorkspace, (entry) => {
    if (!isRecord(entry) || !isPath(entry.workspace)) return null;
    const coverage = parseCoverage(entry.coverage);
    return coverage ? { workspace: entry.workspace, coverage } : null;
  });
  return byWorkspace ? { ...header, byWorkspace } : null;
}

// Returns the refusal code from {"error":"<code>"}, else null.
export function parseError(value: unknown): string | null {
  if (!isRecord(value) || Object.keys(value).length !== 1) return null;
  return isCode(value.error) ? value.error : null;
}

export type LedgerRequestKind = "coordinators" | "session";

export interface LedgerRequest {
  kind: LedgerRequestKind;
  // Identity of the query; the URL is built at fetch time so relative ranges slide.
  key: string;
  url: () => string;
}

export interface CoordinatorsParams {
  from?: string;
  to?: string;
  workspace?: string;
}

export interface SessionParams {
  id: string;
  harness: LedgerHarness;
  from?: string;
  to?: string;
  sinceModel?: string;
  repriceAs?: string;
}

function withQuery(path: string, params: Record<string, string | undefined>) {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value) query.set(key, value);
  }
  const text = query.toString();
  return text ? `${path}?${text}` : path;
}

export const LEDGER_STATUS_URL = "/api/ledger/status";

export function coordinatorsUrl(params: CoordinatorsParams): string {
  return withQuery("/api/ledger/coordinators", { ...params });
}

export function sessionUrl(params: SessionParams): string {
  const { id, ...rest } = params;
  return withQuery(`/api/ledger/sessions/${encodeURIComponent(id)}`, rest);
}

export function parseAnswer(
  kind: LedgerRequestKind,
  value: unknown,
): Coordinators | LedgerSession | null {
  return kind === "coordinators"
    ? parseCoordinators(value)
    : parseSession(value);
}
