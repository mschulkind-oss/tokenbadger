export type QuotaMode = "live" | "demo" | "offline";
export type QuotaStatus = "loading" | "ready" | "disabled" | "unavailable";
export type QuotaCoverage = "supported" | "missing_credentials" | "unsupported";
export type QuotaFreshness = "fresh" | "stale" | "unavailable" | "unknown";

export type QuotaReportedAmount = {
  limitDollars: number | null;
  usedDollars: number | null;
  remainingDollars: number | null;
};

export type QuotaWindow = {
  id: string;
  label: string;
  utilizationPercent: number | null;
  resetsAt: string | null;
  available: boolean | null;
  limit: number | null;
  remaining: number | null;
  unit: string | null;
  reported?: QuotaReportedAmount | null;
};

export type QuotaEdgeKind =
  | "baseline"
  | "usage_changed"
  | "reset_changed"
  | "limit_changed"
  | "availability_changed"
  | "window_added"
  | "window_removed"
  | "gap_started"
  | "gap_recovered";

export type QuotaEdge = {
  windowId: string | null;
  kind: QuotaEdgeKind;
  utilizationDelta: number | null;
};

export type QuotaExtraUsage = {
  enabled: boolean | null;
  userDisabled: boolean | null;
  spendLimitReached: boolean | null;
  utilizationPercent: number | null;
  monthlyLimit: number | null;
  usedCredits: number | null;
  decimalPlaces: number | null;
  currency: string | null;
};

export type QuotaObservationStatus =
  | "ok"
  | "credentials_missing"
  | "credentials_invalid"
  | "credentials_expired"
  | "http_error"
  | "transport_error"
  | "invalid_response";

export type QuotaObservation = {
  schemaVersion: 1;
  id: string;
  runId: string;
  provider: string;
  accountKey: string;
  accountLabel: string;
  identity: "unverified";
  startedAt: string;
  observedAt: string;
  previousSuccessAt: string | null;
  status: QuotaObservationStatus;
  httpStatus: number | null;
  retryAfterSeconds: number | null;
  nextAttemptAt: string;
  durationSeconds: number;
  windows: QuotaWindow[];
  edges: QuotaEdge[];
  extraUsage?: QuotaExtraUsage | null;
};

export type QuotaAccount = {
  provider: string;
  accountKey: string;
  accountLabel: string;
  identity: "unverified";
  coverage: QuotaCoverage;
  freshness: QuotaFreshness;
  latest: QuotaObservation | null;
  current: QuotaObservation | null;
  previous: QuotaObservation | null;
  nextAttemptAt: string | null;
};

export type QuotaDiagnostic = { code: string; count: number };

export type QuotaSnapshot = {
  schemaVersion: 1;
  mode: QuotaMode;
  status: QuotaStatus;
  generatedAt: string;
  accounts: QuotaAccount[];
  diagnostics: QuotaDiagnostic[];
  retention: { days: 7; maxObservations: 10000; truncated: boolean };
};

export type QuotaHistory = {
  schemaVersion: 1;
  mode: QuotaMode;
  generatedAt: string;
  observations: QuotaObservation[];
  truncated: boolean;
  diagnostics: QuotaDiagnostic[];
};
