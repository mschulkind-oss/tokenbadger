// Wire-contract types for /api/usage/v1 (mirrors internal/ledger/project/usage.go).
// Retained for cross-language golden contract tests against frontend/src/testdata/ and frontend/src/test/fixtures/.

export type UsageMode = "live" | "demo";
export type UsageStatus =
  | "loading"
  | "ready"
  | "unavailable"
  | "disabled"
  | "uninitialized"
  | "initializing"
  | "updating"
  | "failed";
export type UsageWindowKey = "today" | "lastHour" | "monthToDate" | "allTime";

export interface UsageTokens {
  input: number | null;
  output: number | null;
  cacheRead: number | null;
  cacheWrite: number | null;
}

export interface UsageMissing {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
}

export interface UsageObserved {
  events: number;
  tokens: UsageTokens;
  missing: UsageMissing;
  writes: Record<string, number>;
}

// Subscription responses are counted in tokens. Those sent to GitHub Copilot, which bills by token, also carry an
// estimate at Copilot's published rates; it is never part of a pricing block's metered cost. costUSD is null when
// any Copilot response could not be priced or the source is stale.
export interface UsageSubscription extends UsageObserved {
  knownCostUSD: string;
  costUSD: string | null;
  pricedEvents: number;
  unpricedEvents: number;
}

export interface UsagePricing {
  currency: "USD";
  listEstimate: true;
  knownCostUSD: string;
  costUSD: string | null;
  partial: boolean;
  pricedEvents: number;
  unpricedEvents: number;
  excludedEvents: number;
  zeroUsageEvents: number;
  reasons: Record<string, number>;
}

export interface UsageClientCost {
  knownUSD: string;
  records: number;
  missing: number;
  nonAdditive: true;
}

export interface UsageIndependentEvidence {
  nonAdditive: true;
  operations: number;
  tokens: UsageTokens;
  missing: UsageMissing;
  summaryRecords: number;
  diagnosticRecords: number;
  summaryObserved?: UsageObserved;
}

export interface UsageCache {
  phase: string;
  complete: boolean;
  stale: boolean;
  lastSuccessAt: string | null;
  updatedAt: string | null;
  filesCompleted: number;
  filesPending: number;
  bytesCommitted: number;
  diagnostics: UsageDiagnostic[];
}

export interface UsageGroup {
  key: string;
  name: string;
  observed: UsageObserved;
  pricing: UsagePricing;
  clientCost?: UsageClientCost;
  subscription?: UsageSubscription;
}

export interface UsageWindow {
  start: string;
  end: string;
  date?: string;
  observed: UsageObserved;
  pricing: UsagePricing;
  byModel: UsageGroup[];
  byAgent: UsageGroup[];
  byWorkspace: UsageGroup[];
  clientCost?: UsageClientCost;
  independentEvidence?: UsageIndependentEvidence;
  // Subscription responses, counted in tokens, with the GitHub Copilot estimate; observed and pricing cover the rest.
  subscription?: UsageSubscription;
}

export interface UsageWindows {
  today: UsageWindow;
  lastHour: UsageWindow;
  monthToDate: UsageWindow;
  allTime: UsageWindow;
}

export interface UsageDiagnostic {
  code: string;
  count: number;
}

export interface UsageSnapshot {
  version: 1;
  mode: UsageMode;
  status: UsageStatus;
  generatedAt: string | null;
  timezone: string;
  cache?: UsageCache;
  rangeOnly?: boolean;
  range?: UsageWindow;
  coverageComplete: false;
  coverageNote: string;
  pricingScope: string;
  undatedEvents: number;
  diagnostics: UsageDiagnostic[];
  windows: UsageWindows | null;
  daily: UsageWindow[];
}
