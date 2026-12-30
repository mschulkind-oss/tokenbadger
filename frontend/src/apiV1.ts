import type { Scope } from "./urlState";

export interface CoverageItem {
  status: string;
  sdk_evidence_views?: number;
  workflow_units?: number;
  agent: string;
  root: string;
  stores: number;
  files: number;
  read: number;
  rejected: number;
  units: number;
  first?: string | null;
  last?: string | null;
  scanned_roots?: string[];
  absent_roots?: string[];
}

export interface WarningItem {
  code: string;
  source: string;
  count: number;
}

export interface StaleItem {
  source: string;
  newest?: string | null;
  bound_hours: number;
}

export interface AgentLink {
  cli: string;
  endpoint: string;
}

export interface ActiveEnvelopeMeta {
  agent_link?: AgentLink;
  stale: StaleItem[];
  warnings: WarningItem[];
  partial: boolean;
  as_of: string;
}

export function envelopeMeta<T>(env: ServeEnvelope<T>): ActiveEnvelopeMeta {
  return {
    agent_link: env.agent_link,
    stale: env.stale ?? [],
    warnings: env.warnings ?? [],
    partial: env.partial,
    as_of: env.as_of,
  };
}

export interface ScopeView {
  profile?: string;
  range: string;
  since?: string;
  as_of?: string;
  project: string[];
  model: string[];
  provider: string[];
  harness: string[];
  tag: string[];
}

export interface ServeEnvelope<T> {
  data: T;
  coverage: CoverageItem[];
  warnings: WarningItem[];
  stale: StaleItem[];
  matched: number;
  limited: boolean;
  sdk_limited: boolean;
  partial: boolean;
  as_of: string;
  profile: string;
  scope: ScopeView;
  grain: string;
  n: number;
  n_unit: string;
  rate_card_version: string;
  subscription_model_version: string;
  tag_scope: string[];
  agent_link?: AgentLink;
}

export interface ProfileCapability {
  name: string;
  default: boolean;
  exists: boolean;
  timezone?: string;
}

export interface PlaneCapability {
  enabled: boolean;
  unavailable?: string;
}

export interface CapabilitiesPlanes {
  activity: PlaneCapability;
  ledger: PlaneCapability;
  quota: PlaneCapability;
  analytics: PlaneCapability;
}

export interface CapabilitiesFreshness {
  as_of?: string;
  activity_at?: string;
  quota_at?: string;
  ledger_at?: string;
}

export interface Capabilities {
  mode: "live" | "offline";
  default_profile: string;
  profiles: ProfileCapability[];
  planes: CapabilitiesPlanes;
  build?: {
    version?: string;
    commit?: string;
    date?: string;
  };
  freshness: CapabilitiesFreshness;
}

export class ApiV1Error extends Error {
  readonly status: number;
  readonly code: string;
  readonly isTimeout: boolean;

  constructor(status: number, code: string, message?: string) {
    super(message ?? `API error ${status}: ${code}`);
    this.name = "ApiV1Error";
    this.status = status;
    this.code = code;
    this.isTimeout = status === 504 || code === "query-timeout";
  }
}

export function buildScopeQuery(
  scope?: Partial<Scope>,
  extra?: Record<string, string | undefined>,
): string {
  const params = new URLSearchParams();
  if (scope?.profile) params.set("profile", scope.profile);
  if (scope?.range && scope.range !== "24h") params.set("range", scope.range);
  if (scope?.project?.length) params.set("repo", scope.project.join(","));
  if (scope?.model?.length) params.set("model", scope.model.join(","));
  if (scope?.provider?.length)
    params.set("provider", scope.provider.join(","));
  if (scope?.harness?.length) params.set("harness", scope.harness.join(","));
  if (scope?.tag?.length) params.set("tag", scope.tag.join(","));
  if (scope?.range === "custom") {
    if (scope.since) params.set("since", scope.since);
    if (scope.as_of) params.set("as_of", scope.as_of);
  } else if (scope?.as_of) {
    params.set("as_of", scope.as_of);
  }

  if (extra) {
    for (const [k, v] of Object.entries(extra)) {
      if (v !== undefined && v !== "") {
        params.set(k, v);
      }
    }
  }
  const str = params.toString();
  return str ? `?${str}` : "";
}

export interface FetchV1Options {
  scope?: Partial<Scope>;
  query?: Record<string, string | undefined>;
  signal?: AbortSignal;
}

export async function fetchV1<T>(
  endpoint: string,
  options: FetchV1Options = {},
): Promise<ServeEnvelope<T>> {
  const qs = buildScopeQuery(options.scope, options.query);
  const url = `${endpoint}${qs}`;
  const response = await fetch(url, {
    method: "GET",
    headers: { Accept: "application/json" },
    cache: "no-store",
    signal: options.signal,
  });

  if (!response.ok) {
    let code = `http-${response.status}`;
    try {
      const errBody = (await response.json()) as { error?: unknown };
      if (errBody && typeof errBody.error === "string") {
        code = errBody.error;
      }
    } catch {
      // Non-JSON error body
    }
    throw new ApiV1Error(response.status, code);
  }

  const body = (await response.json()) as unknown;
  if (
    typeof body !== "object" ||
    body === null ||
    Array.isArray(body) ||
    !("data" in body)
  ) {
    throw new ApiV1Error(500, "invalid-envelope", "Response missing envelope");
  }
  return body as ServeEnvelope<T>;
}

export function fetchCapabilities(
  profile?: string,
  signal?: AbortSignal,
): Promise<ServeEnvelope<Capabilities>> {
  return fetchV1<Capabilities>("/api/v1/capabilities", {
    query: profile ? { profile } : undefined,
    signal,
  });
}

export function fetchActivitySnapshotV1<T = unknown>(
  profile?: string,
  signal?: AbortSignal,
): Promise<ServeEnvelope<T>> {
  return fetchV1<T>("/api/v1/activity/snapshot", {
    query: profile ? { profile } : undefined,
    signal,
  });
}

/**
 * Cancels superseded in-flight requests per key using AbortController
 * so out-of-order responses never overwrite newer filter state.
 */
export function createSupersededFetcher() {
  const controllers = new Map<string, AbortController>();

  return {
    async run<T>(
      key: string,
      task: (signal: AbortSignal) => Promise<T>,
    ): Promise<T> {
      controllers.get(key)?.abort();
      const controller = new AbortController();
      controllers.set(key, controller);
      try {
        return await task(controller.signal);
      } finally {
        if (controllers.get(key) === controller) {
          controllers.delete(key);
        }
      }
    },
    abort(key: string) {
      controllers.get(key)?.abort();
      controllers.delete(key);
    },
    abortAll() {
      for (const c of controllers.values()) c.abort();
      controllers.clear();
    },
  };
}
