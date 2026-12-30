import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft } from "lucide-react";
import {
  ApiV1Error,
  createSupersededFetcher,
  envelopeMeta,
  fetchV1,
  type ActiveEnvelopeMeta,
  type ServeEnvelope,
} from "./apiV1";
import {
  DataTable,
  KpiStrip,
  NumberExplain,
  PD,
  ProvenanceLine,
  SurfaceState,
  formatCost,
  formatCount,
  formatPercent,
  formatTokens,
} from "./design-system";
import type { BlendedCost, TokenSums } from "./CoordinationView";
import { dateTimeFormatter } from "./time";
import { encodeScope, readHashQueryParam, type Scope } from "./urlState";

export interface SessionListRow {
  session_key: string;
  project: string;
  models: string[];
  started?: string;
  tokens: number | null;
  cost: BlendedCost;
  outcome: string;
}

export interface SessionsListPayload {
  window: { since?: string; as_of?: string };
  at?: string;
  rows: SessionListRow[];
  rows_without_session: number;
  empty: boolean;
}

export interface SessionHeader {
  session_key: string;
  project: string;
  models: string[];
  started?: string;
  ended?: string;
  tokens: TokenSums;
  cache: {
    pct: number | null;
    null_reason?: string;
  };
  cost: BlendedCost;
  grain: string;
  rows: number;
}

export interface SessionRequestRow {
  time: string;
  model: string;
  provider: string;
  tokens: number | null;
  cache_read: number | null;
  completed_ms: number | null;
  ttft_ms?: number | null;
  decode_rate_tok_s?: number | null;
  queue_stall?: boolean;
  grain: string;
  timing_na_reason?: string;
  compaction_prefix_break?: boolean;
}

export interface SessionLane {
  agent_key: string;
  agent_index: number;
  run_key: string;
  model: string;
  tokens: TokenSums;
  cost: BlendedCost;
  outcome: string;
  attributed: boolean;
  label?: string;
}

export interface SessionDetailPayload {
  header: SessionHeader;
  requests: SessionRequestRow[];
  lanes: SessionLane[];
  unattributed_lanes: SessionLane[];
  queue_stalls?: number;
}

export interface SessionDetailViewProps {
  sessionKey?: string;
  scope: Scope;
  onBack: () => void;
  refreshTick?: number;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

function formatRequestTime(iso?: string | null): string {
  if (!iso) return PD.UNKNOWN_LABEL;
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return dateTimeFormatter({
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
  }).format(d);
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

export function SessionDetailView({
  sessionKey,
  scope,
  onBack,
  refreshTick = 0,
  onEnvelope,
}: SessionDetailViewProps) {
  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);
  const [listEnv, setListEnv] =
    useState<ServeEnvelope<SessionsListPayload> | null>(null);
  const [detailEnv, setDetailEnv] =
    useState<ServeEnvelope<SessionDetailPayload> | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiV1Error | Error | null>(null);

  const [retryTick, setRetryTick] = useState(0);
  const atParam = readHashQueryParam("at");

  const load = useCallback(() => {
    setRetryTick((c) => c + 1);
  }, []);

  useEffect(() => {
    let active = true;
    setError(null);
    setLoading(true);
    if (!sessionKey) {
      setDetailEnv(null);
      void fetcherRef.current
        .run("sessions-list", (signal) =>
          fetchV1<SessionsListPayload>("/api/v1/sessions", {
            scope,
            query: { at: atParam || undefined },
            signal,
          }),
        )
        .then((res) => {
          if (!active) return;
          setListEnv(res);
          onEnvelopeRef.current?.(envelopeMeta(res));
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
    }

    setDetailEnv((prev) =>
      prev && prev.data?.header?.session_key === sessionKey ? prev : null,
    );
    void fetcherRef.current
      .run("session-detail", (signal) =>
        fetchV1<SessionDetailPayload>(
          `/api/v1/sessions/${encodeURIComponent(sessionKey)}`,
          { scope, signal },
        ),
      )
      .then((res) => {
        if (!active) return;
        setDetailEnv(res);
        onEnvelopeRef.current?.(envelopeMeta(res));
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
  }, [sessionKey, scope, atParam, refreshTick, retryTick]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const isTimeout = error instanceof ApiV1Error && error.isTimeout;

  if (!sessionKey) {
    const rows = listEnv?.data?.rows ?? [];
    return (
      <section
        aria-label="Sessions"
        style={{ display: "flex", flexDirection: "column", gap: "12px" }}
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
            Sessions
            {(listEnv?.data?.at || atParam) && (
              <span
                className="tb-mono"
                style={{
                  fontSize: "12px",
                  fontWeight: 400,
                  color: "var(--tb-ink-muted)",
                  marginLeft: "8px",
                }}
              >
                at {formatRequestTime(listEnv?.data?.at || atParam)}
              </span>
            )}
          </h2>
          {listEnv && (
            <ProvenanceLine
              windowLabel={scope.range}
              grain={listEnv.grain}
              n={listEnv.n}
              nUnit={listEnv.n_unit}
              rateCardVersion={listEnv.rate_card_version}
              subscriptionModelVersion={listEnv.subscription_model_version}
              tagScope={listEnv.tag_scope}
              partial={listEnv.partial}
              warningsCount={listEnv.warnings?.length}
            />
          )}
        </div>
        {error && (
          <SurfaceState
            kind={isTimeout && listEnv ? "partial" : "error"}
            staleData={Boolean(isTimeout && listEnv)}
            title={isTimeout ? "Query timed out" : "Failed to load sessions"}
            message={error.message}
            onRetry={load}
          />
        )}
        {loading && !listEnv && (
          <SurfaceState kind="loading" message="Loading sessions..." />
        )}
        {listEnv && (
          <>
            {(listEnv.data?.rows_without_session ?? 0) > 0 && (
              <div style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}>
                {formatCount(listEnv.data.rows_without_session)} rows without a
                session key excluded.
              </div>
            )}
            <DataTable
              columns={[
              {
                key: "key",
                label: "Session",
                sortValue: (r) => r.session_key,
                render: (r) => (
                  <a
                    href={encodeScope(`sessions/${r.session_key}`, scope)}
                    className="tb-mono"
                  >
                    {r.session_key}
                  </a>
                ),
              },
              {
                key: "project",
                label: "Project",
                sortValue: (r) => r.project,
                render: (r) => r.project || PD.UNKNOWN_LABEL,
              },
              {
                key: "models",
                label: "Model(s)",
                render: (r) =>
                  r.models?.length ? r.models.join(", ") : PD.UNKNOWN_LABEL,
              },
              {
                key: "tokens",
                label: "Tokens",
                numeric: true,
                sortValue: (r) => r.tokens,
                render: (r) => formatTokens(r.tokens),
              },
              {
                key: "cost",
                label: "Blended cost",
                numeric: true,
                sortValue: (r) => r.cost?.blended_usd,
                render: (r) => formatBlended(r.cost),
              },
              {
                key: "outcome",
                label: "Outcome",
                render: (r) => r.outcome || PD.UNKNOWN_LABEL,
              },
            ]}
              rows={rows}
              rowKey={(r) => r.session_key}
              emptyMessage="No sessions in window."
              ariaLabel="Sessions list"
            />
          </>
        )}
      </section>
    );
  }

  const matchingDetailEnv =
    detailEnv && detailEnv.data?.header?.session_key === sessionKey
      ? detailEnv
      : null;
  const detail = matchingDetailEnv?.data;
  const header = detail?.header;

  return (
    <section
      aria-label="Session detail"
      style={{ display: "flex", flexDirection: "column", gap: "14px" }}
    >
      <div
        style={{
          display: "flex",
          justifyContent: "space-between",
          alignItems: "center",
          flexWrap: "wrap",
          gap: "8px",
        }}
      >
        <div style={{ display: "flex", alignItems: "center", gap: "10px" }}>
          <button type="button" className="tb-btn" onClick={onBack}>
            <ArrowLeft size={14} />
            Back
          </button>
          <h2 style={{ margin: 0, fontSize: "16px", fontWeight: 600 }}>
            Session <span className="tb-mono">{sessionKey}</span>
          </h2>
        </div>
        {matchingDetailEnv && (
          <ProvenanceLine
            windowLabel={scope.range}
            grain={matchingDetailEnv.grain}
            n={matchingDetailEnv.n}
            nUnit={matchingDetailEnv.n_unit}
            rateCardVersion={matchingDetailEnv.rate_card_version}
            subscriptionModelVersion={
              matchingDetailEnv.subscription_model_version
            }
            tagScope={matchingDetailEnv.tag_scope}
            partial={matchingDetailEnv.partial}
            warningsCount={matchingDetailEnv.warnings?.length}
          />
        )}
      </div>

      {error && (
        <SurfaceState
          kind={isTimeout && matchingDetailEnv ? "partial" : "error"}
          staleData={Boolean(isTimeout && matchingDetailEnv)}
          title={
            isTimeout ? "Query timed out" : "Failed to load session vitals"
          }
          message={error.message}
          onRetry={load}
        />
      )}

      {loading && !matchingDetailEnv && (
        <SurfaceState kind="loading" message="Loading session vitals..." />
      )}

      {header && (
        <>
          <KpiStrip
            items={[
              {
                label: "Project",
                value: header.project || PD.UNKNOWN_LABEL,
                subtext: header.models?.join(", ") || PD.UNKNOWN_LABEL,
              },
              {
                label: "Blended cost",
                value: (
                  <NumberExplain
                    summary={`Actual ${formatCost(header.cost?.actual_usd)} · Shadow ${formatCost(header.cost?.shadow_usd)}`}
                  >
                    {formatBlended(header.cost)}
                  </NumberExplain>
                ),
              },
              {
                label: "Tokens (total)",
                value: formatTokens(header.tokens?.total),
                subtext: `in ${formatTokens(header.tokens?.input)} · out ${formatTokens(header.tokens?.output)}`,
              },
              {
                label: "Cache hit rate",
                value: formatPercent(header.cache?.pct),
                subtext:
                  header.cache?.null_reason ??
                  `grain: ${header.grain || PD.UNKNOWN_LABEL}`,
              },
            ]}
          />

          <div
            style={{
              background: "var(--tb-surface)",
              border: "1px solid var(--tb-hairline)",
              borderRadius: "var(--tb-radius-md)",
              padding: "12px",
            }}
          >
            <div
              style={{
                fontSize: "13px",
                fontWeight: 600,
                marginBottom: "8px",
              }}
            >
              Request timeline (vitals only · grain:{" "}
              {header.grain || PD.UNKNOWN_LABEL}
              {detail?.queue_stalls !== undefined && detail.queue_stalls > 0
                ? ` · ${formatCount(detail.queue_stalls)} queue stall(s)`
                : ""}
              )
            </div>
            <DataTable
              columns={[
                {
                  key: "time",
                  label: "Time",
                  render: (r) => (
                    <span className="tb-mono">{formatRequestTime(r.time)}</span>
                  ),
                },
                {
                  key: "model",
                  label: "Model",
                  render: (r) => r.model || PD.UNKNOWN_LABEL,
                },
                {
                  key: "provider",
                  label: "Provider",
                  render: (r) => r.provider || PD.UNKNOWN_LABEL,
                },
                {
                  key: "tokens",
                  label: "Tokens",
                  numeric: true,
                  render: (r) => formatTokens(r.tokens),
                },
                {
                  key: "cache",
                  label: "Cache read",
                  numeric: true,
                  render: (r) => formatTokens(r.cache_read),
                },
                {
                  key: "ttft",
                  label: "TTFT",
                  numeric: true,
                  render: (r) =>
                    r.ttft_ms !== null && r.ttft_ms !== undefined ? (
                      <span className="tb-mono">
                        {Math.round(r.ttft_ms)} ms
                      </span>
                    ) : (
                      PD.UNKNOWN_LABEL
                    ),
                },
                {
                  key: "timing",
                  label: "Timing",
                  render: (r) => {
                    if (r.timing_na_reason) {
                      return (
                        <span style={{ color: "var(--tb-ink-muted)" }}>
                          timing n/a ({r.timing_na_reason})
                        </span>
                      );
                    }
                    if (
                      r.decode_rate_tok_s !== null &&
                      r.decode_rate_tok_s !== undefined
                    ) {
                      return (
                        <span className="tb-mono">
                          [{r.grain}] {r.decode_rate_tok_s.toFixed(1)} tok/s
                        </span>
                      );
                    }
                    if (
                      r.completed_ms !== null &&
                      r.completed_ms !== undefined
                    ) {
                      return (
                        <span className="tb-mono">
                          [{r.grain}] {Math.round(r.completed_ms)} ms
                        </span>
                      );
                    }
                    return PD.UNKNOWN_LABEL;
                  },
                },
                {
                  key: "signals",
                  label: "Signals",
                  render: (r) => {
                    const flags: string[] = [];
                    if (r.queue_stall) flags.push("queue stall");
                    if (r.compaction_prefix_break) flags.push("prefix break");
                    return flags.length > 0 ? (
                      <span className="tb-mono" style={{ fontSize: "11px" }}>
                        {flags.join(" · ")}
                      </span>
                    ) : (
                      "—"
                    );
                  },
                },
              ]}
              rows={detail.requests ?? []}
              rowKey={(r, i) => `${r.time}-${i}`}
              emptyMessage="No per-request vitals on this grain in window."
              ariaLabel="Session request vitals"
            />
          </div>

          {((detail.lanes?.length ?? 0) > 0 ||
            (detail.unattributed_lanes?.length ?? 0) > 0) && (
            <div
              style={{
                background: "var(--tb-surface)",
                border: "1px solid var(--tb-hairline)",
                borderRadius: "var(--tb-radius-md)",
                padding: "12px",
                display: "flex",
                flexDirection: "column",
                gap: "8px",
              }}
            >
              <div style={{ fontSize: "13px", fontWeight: 600 }}>
                Lane tree
              </div>
              <DataTable
                columns={[
                  {
                    key: "agent",
                    label: "Lane",
                    render: (l) => (
                      <span className="tb-mono">
                        {l.agent_key}
                        {!l.attributed ? ` (${l.label || "unattributed"})` : ""}
                      </span>
                    ),
                  },
                  {
                    key: "run",
                    label: "Run",
                    render: (l) => (
                      <span className="tb-mono">{l.run_key}</span>
                    ),
                  },
                  {
                    key: "model",
                    label: "Model",
                    render: (l) => l.model || PD.UNKNOWN_LABEL,
                  },
                  {
                    key: "tokens",
                    label: "Tokens",
                    numeric: true,
                    render: (l) => formatTokens(l.tokens?.total),
                  },
                  {
                    key: "cost",
                    label: "Cost",
                    numeric: true,
                    render: (l) => formatBlended(l.cost),
                  },
                ]}
                rows={[
                  ...(detail.lanes ?? []),
                  ...(detail.unattributed_lanes ?? []),
                ]}
                rowKey={(l, i) => `${l.run_key}:${l.agent_key}:${i}`}
                ariaLabel="Session lane tree"
              />
            </div>
          )}
        </>
      )}
    </section>
  );
}
