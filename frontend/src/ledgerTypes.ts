// Wire-contract types for /api/ledger/*; mirrors internal/ledger/wire/types.go (ledger v1).
// Retained for cross-language golden contract tests against frontend/src/testdata/ledger-*.json.

export const LEDGER_VERSION = "ledger-v1";
export const COVERAGE_STATEMENT =
  "Headless and other-client usage may be absent. No answer claims complete coverage.";
export const SCENARIO_LABEL =
  "Scenario: the recorded in-range metered tokens priced at this model's list rates as of the range end; subscription responses are excluded. Arithmetic on recorded tokens, not a prediction of what this model would have consumed.";

export const FLAG_CODES = [
  "older-than-catalog",
  "request-not-recorded",
  "resolved-differs-from-observed",
  "several-observed-models",
] as const;
export type LedgerFlag = (typeof FLAG_CODES)[number];

export type LedgerHarness = "claude" | "pi";
export type RangeSource =
  "explicit" | "default" | "sinceModel" | "session" | "none";

export interface LedgerRange {
  from: string | null;
  to: string | null;
  source: RangeSource;
}

export interface LedgerTokens {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite5m: number;
  cacheWrite1h: number;
  cacheWriteUnsplit: number;
}

// Subscription responses are counted in tokens. Those sent to GitHub Copilot, which bills by token, are also
// priced at Copilot's published rates: knownCostUSD sums the priced ones, costUSD is null when any is unpriced, and
// neither is ever part of the metered cost beside it.
export interface LedgerSubscription {
  responses: number;
  tokens: LedgerTokens;
  nonTerminal: number;
  unknownCounter: number;
  knownCostUSD: string;
  costUSD: string | null;
  priced: number;
  unpriced: number;
}

// Tokens, cost and quality counts describe metered responses only.
export interface LedgerUsage {
  responses: number;
  tokens: LedgerTokens;
  knownCostUSD: string;
  costUSD: string | null;
  unpriced: number;
  nonTerminal: number;
  unknownCounter: number;
  routeAssumed: number;
  durationInferred: number;
  providerUnknown: number;
  subscription: LedgerSubscription;
}

export interface LedgerCoverageCounts {
  nonTerminal: number;
  undated: number;
  unknownCounter: number;
  unpriced: number;
  routeAssumed: number;
  durationInferred: number;
  providerUnknown: number;
  subscription: number;
  // Both billing channels: pi responses whose model was taken from the session's carried model.
  modelInferred: number;
}

export interface LedgerCoverage {
  workspaces: string[];
  filesBehind: number;
  bytesBehind: number;
  filesError: number;
  filesGone: number;
  oldestUnreadModifiedAt: string | null;
  responses: LedgerCoverageCounts;
  unpricedReasons: Record<string, number>;
  statement: string;
}

export interface LedgerHeader {
  version: string;
  generation: number;
  generatedAt: string;
  listEstimate: true;
  range: LedgerRange;
  coverage: LedgerCoverage;
}

export interface LedgerCollector {
  present: boolean;
  reason: "collector-elsewhere" | "not-observable" | null;
  phase: "reading" | "idle" | "repricing" | "error" | null;
  watch: "on" | "off" | null;
  errorCode: string | null;
}

export interface LedgerStatus extends LedgerHeader {
  collector: LedgerCollector;
  lastCommitAt: string | null;
  files: { behind: number; current: number; error: number; gone: number };
  bytesBehind: number;
  catalog: {
    revision: string;
    repriceRemaining: number;
    mixedPrices: boolean;
  };
  skips: {
    synthetic: number;
    apiError: number;
    malformed: number;
    oversize: number;
  };
  crossRunDuplicates: number;
}

export interface LedgerSideUsage extends LedgerUsage {
  models: string[];
}

export interface CoordinatorSession {
  sessionId: string;
  harness: LedgerHarness;
  workspace: string;
  firstResponseAt: string | null;
  lastResponseAt: string | null;
  coordinator: LedgerSideUsage;
  workers: LedgerSideUsage;
  workerCount: number;
  flags: Record<LedgerFlag, number>;
}

export interface Coordinators extends LedgerHeader {
  workspace: string | null;
  truncated: boolean;
  sessions: CoordinatorSession[];
}

export interface LedgerSegment {
  model: string;
  start: string;
  end: string;
  responses: number;
  subscriptionResponses: number;
  knownCostUSD: string;
  costUSD: string | null;
}

export type RunScope = "coordinator" | "new" | "continuing" | "outside";

export interface LedgerRun {
  role: "coordinator" | "worker";
  sessionId: string;
  agentId: string | null;
  parentAgentId: string | null;
  agentType: string | null;
  depth: number | null;
  linkEvidence: "launch-record" | "path" | "session-header" | null;
  requestedAlias: string | null;
  requestedEffort: string | null;
  resolvedModel: string | null;
  observedModels: string[];
  firstResponseAt: string | null;
  lastResponseAt: string | null;
  scope: RunScope;
  inRange: LedgerUsage;
  beforeRange: LedgerUsage;
  flags: LedgerFlag[];
}

export interface LedgerTotals {
  coordinator: LedgerUsage;
  newWorkers: LedgerUsage;
  continuingWorkers: LedgerUsage;
  sum: LedgerUsage;
}

export interface PendingLaunch {
  at: string | null;
  requestedAlias: string | null;
  agentType: string | null;
}

export interface LedgerScenario {
  label: string;
  model: string;
  at: string;
  knownCostUSD: string;
  costUSD: string | null;
  unpriced: number;
  unpricedReasons: Record<string, number>;
  subscriptionExcluded: number;
}

export interface UnlinkedSession {
  sessionId: string;
  harness: LedgerHarness;
  firstResponseAt: string | null;
  lastResponseAt: string | null;
  inRange: LedgerUsage;
}

export interface LedgerSession extends LedgerHeader {
  sessionId: string;
  harness: LedgerHarness;
  workspace: string;
  sinceModel: string | null;
  segments: LedgerSegment[];
  runs: LedgerRun[];
  totals: LedgerTotals;
  launchesWithoutUsage: PendingLaunch[];
  scenario: LedgerScenario | null;
  concurrentUnlinked: UnlinkedSession[];
  /** Worker calls known only from cloud-usage records, linked to no run; in no total. */
  unlinkedWorkerCalls: LedgerUsage;
}

/**
 * The dashboard asks only for hour or day buckets grouped by one of these three
 * dimensions in the objects layout. The endpoint also offers shorter buckets,
 * the harness and channel dimensions, combined dimensions, a single total,
 * filters and a columns layout
 * (docs/reference/ledger-v1.md); parseSeries refuses those answers.
 */
export interface LedgerSeries extends LedgerHeader {
  bucket: "hour" | "day";
  timezone: string;
  groupBy: "model" | "workspace" | "role";
  buckets: Array<{ start: string; end: string }>;
  groups: Array<{ key: string; values: LedgerUsage[] }>;
}

export interface LedgerCoverageAnswer extends LedgerHeader {
  byWorkspace: Array<{ workspace: string; coverage: LedgerCoverage }>;
}
