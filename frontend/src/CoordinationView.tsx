import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";
import {
  ApiV1Error,
  createSupersededFetcher,
  envelopeMeta,
  fetchV1,
  type ActiveEnvelopeMeta,
  type ServeEnvelope,
} from "./apiV1";
import {
  KpiStrip,
  PD,
  ProvenanceLine,
  SurfaceState,
  formatCost,
  formatCount,
  formatPercent,
  formatTimeHHMM,
  formatTokens,
} from "./design-system";
import { encodeScope, type Scope } from "./urlState";

export interface TokenSums {
  input: number | null;
  output: number | null;
  cache_read: number | null;
  cache_write: number | null;
  reasoning: number | null;
  total: number | null;
}

export interface BlendedCost {
  blended_usd: number | null;
  actual_usd: number | null;
  shadow_usd: number | null;
  null_reason?: string;
}

export interface CoordinationRollups {
  runs: number;
  agents_median: number | null;
  agents_p90: number | null;
  agents_n: number;
  peak: number;
  peak_at?: string;
  peak_source: string;
  coordinator_pct: number | null;
  worker_pct: number | null;
  split_tokens: number | null;
  role_unknown_tokens: number | null;
  role_unknown_runs: number;
  role_source: string;
  retry_rate_pct: number | null;
  retries: number;
  retry_unknown: number;
  eligible_calls: number;
  excluded_conflicts: number;
  excluded_replays: number;
  outcome_ok: number;
  outcome_error: number;
  outcome_abandoned: number;
  outcome_unknown: number;
  outcome_ok_pct: number | null;
  outcome_error_pct: number | null;
  outcome_abandoned_pct: number | null;
  outcome_unknown_pct: number | null;
  outcome_basis: string;
  denominator_split: string;
  denominator_retry: string;
  denominator_outcome: string;
  denominator_runs: string;
}

export interface CoordinationShare {
  project: string;
  runs: number;
  tokens: number | null;
  blended_cost: number | null;
  share_pct: number | null;
  retry_rate_pct: number | null;
  null_reason?: string;
}

export interface CoordinationLane {
  agent_key: string;
  agent_index: number;
  session_key?: string;
  model: string;
  tokens: TokenSums;
  cost: BlendedCost;
  retries: number;
  outcome: string;
  sdk_crosscheck_tokens: number | null;
}

export interface CoordinationRun {
  run_key: string;
  project: string;
  started?: string;
  agents: number;
  tokens: TokenSums;
  cost: BlendedCost;
  retries: number;
  outcome: string;
  lanes: CoordinationLane[];
  unattributed_lanes: number;
  partial: boolean;
}

export interface CoordinationRollupsPayload {
  window: { since?: string; as_of?: string };
  rollups: CoordinationRollups;
  projects: CoordinationShare[];
  empty: boolean;
}

export interface CoordinationRunsPayload {
  window: { since?: string; as_of?: string };
  runs: CoordinationRun[];
  empty: boolean;
}

export interface CoordinationViewProps {
  scope: Scope;
  refreshTick?: number;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

function formatBlended(cost: BlendedCost | undefined): string {
  if (!cost) return PD.UNKNOWN_LABEL;
  if (cost.blended_usd !== null && cost.blended_usd !== undefined) {
    return formatCost(cost.blended_usd);
  }
  return cost.null_reason
    ? `${PD.UNKNOWN_LABEL} (${cost.null_reason})`
    : PD.UNKNOWN_LABEL;
}

export function CoordinationView({
  scope,
  refreshTick = 0,
  onEnvelope,
}: CoordinationViewProps) {
  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);
  const [rollupsEnv, setRollupsEnv] =
    useState<ServeEnvelope<CoordinationRollupsPayload> | null>(null);
  const [runsEnv, setRunsEnv] =
    useState<ServeEnvelope<CoordinationRunsPayload> | null>(null);
  const [expandedRuns, setExpandedRuns] = useState<Record<string, boolean>>({});
  const [fetchedLanes, setFetchedLanes] = useState<
    Record<string, CoordinationLane[]>
  >({});
  const [laneLoading, setLaneLoading] = useState<Record<string, boolean>>({});
  const [laneError, setLaneError] = useState<Record<string, string | null>>({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiV1Error | Error | null>(null);

  const [retryTick, setRetryTick] = useState(0);

  const load = useCallback(() => {
    setRetryTick((c) => c + 1);
  }, []);

  useEffect(() => {
    setExpandedRuns({});
    setFetchedLanes({});
    setLaneLoading({});
    setLaneError({});
    fetcherRef.current.abortAll();
  }, [scope]);

  useEffect(() => {
    let active = true;
    void fetcherRef.current
      .run("coordination", (signal) =>
        Promise.all([
          fetchV1<CoordinationRollupsPayload>("/api/v1/coordination/rollups", {
            scope,
            signal,
          }),
          fetchV1<CoordinationRunsPayload>("/api/v1/coordination/runs", {
            scope,
            signal,
          }),
        ]),
      )
      .then(([rollRes, runsRes]) => {
        if (!active) return;
        setRollupsEnv(rollRes);
        setRunsEnv(runsRes);
        onEnvelopeRef.current?.(envelopeMeta(rollRes));
        setError(null);
        setLoading(false);
      })
      .catch((err: unknown) => {
        if (!active) return;
        if (err instanceof DOMException && err.name === "AbortError") return;
        setError(err instanceof Error ? err : new Error(String(err)));
        setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [scope, refreshTick, retryTick]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const fetchRunLanes = useCallback(
    (runKey: string) => {
      setLaneLoading((prev) => ({ ...prev, [runKey]: true }));
      setLaneError((prev) => ({ ...prev, [runKey]: null }));
      void fetcherRef.current
        .run(`lanes:${runKey}`, (signal) =>
          fetchV1<{ lanes: CoordinationLane[] }>(
            `/api/v1/coordination/runs/${encodeURIComponent(runKey)}/lanes`,
            { scope, signal },
          ),
        )
        .then((res) => {
          setFetchedLanes((prev) => ({
            ...prev,
            [runKey]: res.data.lanes ?? [],
          }));
          setLaneLoading((prev) => ({ ...prev, [runKey]: false }));
        })
        .catch((err: unknown) => {
          if (err instanceof DOMException && err.name === "AbortError") return;
          setLaneError((prev) => ({
            ...prev,
            [runKey]:
              err instanceof Error ? err.message : "Failed to load lanes.",
          }));
          setLaneLoading((prev) => ({ ...prev, [runKey]: false }));
        });
    },
    [scope],
  );

  const toggleRun = useCallback(
    (run: CoordinationRun) => {
      const next = !expandedRuns[run.run_key];
      setExpandedRuns((prev) => ({ ...prev, [run.run_key]: next }));
      if (
        next &&
        (!run.lanes || run.lanes.length === 0) &&
        !fetchedLanes[run.run_key] &&
        !laneLoading[run.run_key]
      ) {
        fetchRunLanes(run.run_key);
      }
    },
    [expandedRuns, fetchedLanes, laneLoading, fetchRunLanes],
  );

  const rollups = rollupsEnv?.data?.rollups;
  const projects = rollupsEnv?.data?.projects ?? [];
  const runs = runsEnv?.data?.runs ?? [];
  const totalUnlinkedWorkers = runs.reduce(
    (sum, r) => sum + (r.unattributed_lanes ?? 0),
    0,
  );
  const isTimeout = error instanceof ApiV1Error && error.isTimeout;

  return (
    <section
      aria-label="Coordination"
      style={{ display: "flex", flexDirection: "column", gap: "14px" }}
    >
      <div
        style={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "baseline",
          flexWrap: "wrap",
          gap: "8px",
        }}
      >
        <h2 style={{ margin: 0, fontSize: "16px", fontWeight: 600 }}>
          Coordination
        </h2>
        {rollupsEnv && (
          <ProvenanceLine
            windowLabel={scope.range}
            grain={rollupsEnv.grain}
            n={rollupsEnv.n}
            nUnit={rollupsEnv.n_unit}
            rateCardVersion={rollupsEnv.rate_card_version}
            subscriptionModelVersion={rollupsEnv.subscription_model_version}
            tagScope={rollupsEnv.tag_scope}
            partial={rollupsEnv.partial}
            warningsCount={rollupsEnv.warnings?.length}
          />
        )}
      </div>

      {error && (
        <SurfaceState
          kind={isTimeout && rollupsEnv ? "partial" : "error"}
          staleData={Boolean(isTimeout && rollupsEnv)}
          title={isTimeout ? "Query timed out" : "Failed to load coordination"}
          message={
            isTimeout && rollupsEnv
              ? "Showing last known coordination data (stale)."
              : error.message
          }
          onRetry={load}
        />
      )}

      {loading && !rollupsEnv && (
        <SurfaceState kind="loading" message="Loading coordination rollups..." />
      )}

      {rollups && runs.length === 0 && rollups.runs === 0 && (
        <SurfaceState kind="empty" message="No coordinated runs in window." />
      )}

      {rollups && (rollups.runs > 0 || runs.length > 0) && (
        <>
          <KpiStrip
            items={[
              {
                label: "Runs",
                value: formatCount(rollups.runs),
                subtext: rollups.denominator_runs,
              },
              {
                label: "Agents / run",
                value:
                  typeof rollups.agents_median === "number" &&
                  Number.isFinite(rollups.agents_median)
                    ? `${rollups.agents_median.toFixed(1)} med · ${typeof rollups.agents_p90 === "number" && Number.isFinite(rollups.agents_p90) ? rollups.agents_p90.toFixed(1) : PD.UNKNOWN_LABEL} p90`
                    : PD.UNKNOWN_LABEL,
                subtext: `n=${formatCount(rollups.agents_n)} runs`,
              },
              {
                label: "Peak concurrency",
                value: `${formatCount(rollups.peak)} at ${formatTimeHHMM(rollups.peak_at)}`,
                subtext: rollups.peak_source,
              },
              {
                label: "Coordinator / Worker",
                value: `${formatPercent(rollups.coordinator_pct)} / ${formatPercent(rollups.worker_pct)}`,
                subtext:
                  rollups.role_unknown_runs > 0
                    ? `role unknown: ${rollups.role_unknown_runs}/${rollups.runs} runs`
                    : rollups.role_source,
              },
              {
                label: "Retry rate",
                value: formatPercent(rollups.retry_rate_pct),
                subtext: `${formatCount(rollups.retries)}/${formatCount(rollups.eligible_calls)} · excl. ${rollups.excluded_conflicts} conflicts`,
              },
              {
                label: "Outcome mix",
                value: `ok ${rollups.outcome_ok} · err ${rollups.outcome_error} · abnd ${rollups.outcome_abandoned}`,
                subtext: `basis: ${rollups.outcome_basis}`,
              },
            ]}
          />

          {(totalUnlinkedWorkers > 0 || rollups.role_unknown_runs > 0) && (
            <SurfaceState
              kind="partial"
              title="Unlinked worker disclosure"
              message={`${formatCount(totalUnlinkedWorkers)} unattributed worker lane(s) and ${formatCount(rollups.role_unknown_runs)} role-unknown run(s) are disclosed separately and never folded into coordinator totals.`}
            />
          )}

          {projects.length > 0 && (
            <div className="tb-table-wrap">
              <table
                className="tb-table"
                aria-label="Project coordination shares"
              >
                <thead>
                  <tr>
                    <th>Project</th>
                    <th data-align="right">Runs</th>
                    <th data-align="right">Tokens</th>
                    <th data-align="right">Blended cost</th>
                    <th data-align="right">Share</th>
                    <th data-align="right">Retry rate</th>
                  </tr>
                </thead>
                <tbody>
                  {projects.map((p) => (
                    <tr key={p.project}>
                      <td>{p.project || PD.UNKNOWN_LABEL}</td>
                      <td className="tb-num" data-align="right">
                        {formatCount(p.runs)}
                      </td>
                      <td className="tb-num" data-align="right">
                        {formatTokens(p.tokens)}
                      </td>
                      <td className="tb-num" data-align="right">
                        {formatCost(p.blended_cost)}
                      </td>
                      <td className="tb-num" data-align="right">
                        {formatPercent(p.share_pct)}
                      </td>
                      <td className="tb-num" data-align="right">
                        {formatPercent(p.retry_rate_pct)}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <div className="tb-table-wrap">
            <table className="tb-table" aria-label="Coordinated runs">
              <thead>
                <tr>
                  <th>Run</th>
                  <th>Project</th>
                  <th data-align="right">Agents</th>
                  <th data-align="right">Tokens</th>
                  <th data-align="right">Blended cost</th>
                  <th data-align="right">Retries</th>
                  <th>Outcome</th>
                  <th data-align="right">Unlinked workers</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((run) => {
                  const isOpen = Boolean(expandedRuns[run.run_key]);
                  const lanes =
                    (run.lanes?.length ?? 0) > 0
                      ? run.lanes
                      : (fetchedLanes[run.run_key] ?? []);
                  return (
                    <Fragment key={run.run_key}>
                      <tr
                        data-clickable="true"
                        tabIndex={0}
                        aria-expanded={isOpen}
                        onClick={() => toggleRun(run)}
                        onKeyDown={(e) => {
                          if (
                            e.target !== e.currentTarget &&
                            e.target instanceof Element &&
                            e.target.closest("a,button,input,select,textarea")
                          ) {
                            return;
                          }
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            toggleRun(run);
                          }
                        }}
                      >
                        <td className="tb-mono">
                          <span
                            style={{
                              display: "inline-flex",
                              alignItems: "center",
                              gap: "4px",
                            }}
                          >
                            {isOpen ? (
                              <ChevronDown size={14} />
                            ) : (
                              <ChevronRight size={14} />
                            )}
                            {run.run_key}
                          </span>
                        </td>
                        <td>{run.project || PD.UNKNOWN_LABEL}</td>
                        <td className="tb-num" data-align="right">
                          {formatCount(run.agents)}
                        </td>
                        <td className="tb-num" data-align="right">
                          {formatTokens(run.tokens?.total)}
                        </td>
                        <td className="tb-num" data-align="right">
                          {formatBlended(run.cost)}
                        </td>
                        <td className="tb-num" data-align="right">
                          {formatCount(run.retries)}
                        </td>
                        <td>{run.outcome || PD.UNKNOWN_LABEL}</td>
                        <td className="tb-num" data-align="right">
                          {formatCount(run.unattributed_lanes)}
                        </td>
                      </tr>
                      {isOpen && (
                        <tr className="coord-lanes">
                          <td
                            colSpan={8}
                            style={{
                              padding: "8px 16px",
                              background: "var(--tb-surface-subtle)",
                            }}
                          >
                            {laneLoading[run.run_key] ? (
                              <span
                                style={{
                                  fontSize: "12px",
                                  color: "var(--tb-ink-muted)",
                                }}
                              >
                                Loading lanes...
                              </span>
                            ) : laneError[run.run_key] ? (
                              <div
                                style={{
                                  display: "flex",
                                  alignItems: "center",
                                  gap: "8px",
                                  fontSize: "12px",
                                  color: "var(--tb-error)",
                                }}
                              >
                                <span>
                                  Failed to load lanes:{" "}
                                  {laneError[run.run_key]}
                                </span>
                                <button
                                  type="button"
                                  className="tb-btn"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    fetchRunLanes(run.run_key);
                                  }}
                                >
                                  Retry
                                </button>
                              </div>
                            ) : lanes.length === 0 ? (
                              <span
                                style={{
                                  fontSize: "12px",
                                  color: "var(--tb-ink-muted)",
                                }}
                              >
                                No lane rows in window.
                              </span>
                            ) : (
                              <table
                                className="tb-table"
                                aria-label={`Lanes for ${run.run_key}`}
                              >
                                <thead>
                                  <tr>
                                    <th>Lane</th>
                                    <th>Session</th>
                                    <th>Model</th>
                                    <th data-align="right">Tokens</th>
                                    <th data-align="right">SDK cross-check</th>
                                    <th data-align="right">Cost</th>
                                    <th data-align="right">Retries</th>
                                    <th>Outcome</th>
                                  </tr>
                                </thead>
                                <tbody>
                                  {lanes.map((lane) => (
                                    <tr key={lane.agent_key}>
                                      <td className="tb-mono">
                                        {lane.agent_key}
                                      </td>
                                      <td className="tb-mono">
                                        {lane.session_key ? (
                                          <a
                                            href={encodeScope(
                                              `sessions/${lane.session_key}`,
                                              scope,
                                            )}
                                            onClick={(e) => e.stopPropagation()}
                                          >
                                            {lane.session_key}
                                          </a>
                                        ) : (
                                          PD.UNKNOWN_LABEL
                                        )}
                                      </td>
                                      <td>{lane.model || PD.UNKNOWN_LABEL}</td>
                                      <td className="tb-num" data-align="right">
                                        {formatTokens(lane.tokens?.total)}
                                      </td>
                                      <td className="tb-num" data-align="right">
                                        {formatTokens(
                                          lane.sdk_crosscheck_tokens,
                                        )}
                                      </td>
                                      <td className="tb-num" data-align="right">
                                        {formatBlended(lane.cost)}
                                      </td>
                                      <td className="tb-num" data-align="right">
                                        {formatCount(lane.retries)}
                                      </td>
                                      <td>
                                        {lane.outcome || PD.UNKNOWN_LABEL}
                                      </td>
                                    </tr>
                                  ))}
                                </tbody>
                              </table>
                            )}
                          </td>
                        </tr>
                      )}
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  );
}
