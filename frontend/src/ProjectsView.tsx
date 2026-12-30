import { useCallback, useEffect, useMemo, useRef, useState } from "react";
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
  ShareBar,
  SurfaceState,
  formatCost,
  formatCount,
  formatPercent,
  formatTokens,
  type DataTableColumn,
  type ShareSegment,
} from "./design-system";
import { encodeScope, type Scope } from "./urlState";

export interface ExplainBlock {
  total_usd?: number | null;
  actual_usd?: number | null;
  shadow_usd?: number | null;
  rate_card_version?: string;
  subscription_model_version?: string;
  reproducing_url?: string;
  unknown_reasons?: string[];
}

export interface ProjectRow {
  repo: string;
  blended_cost: number | null;
  actual_cost: number | null;
  shadow_cost: number | null;
  tokens_in: number | null;
  tokens_uncached?: number | null;
  tokens_cached?: number | null;
  tokens_out: number | null;
  sessions: number;
  rows_without_session?: number;
  share_pct: number | null;
  delta_pct: number | null;
  delta_null_reason?: string;
  dominant_model: string | null;
  explain?: ExplainBlock;
}

export interface ProjectRankingPayload {
  window: { since?: string; as_of?: string };
  total_blended_cost: number | null;
  known_cost: number;
  unknown_rows: number;
  sessions: number;
  rows_without_session: number;
  delta_basis: string;
  rows: ProjectRow[];
}

export interface ProjectsViewProps {
  scope: Scope;
  onSelectProject: (repo: string) => void;
  refreshTick?: number;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

function rowTokens(row: ProjectRow): number | null {
  if (row.tokens_in === null || row.tokens_in === undefined) return null;
  if (row.tokens_out === null || row.tokens_out === undefined) return null;
  return row.tokens_in + row.tokens_out;
}

export function ProjectsView({
  scope,
  onSelectProject,
  refreshTick = 0,
  onEnvelope,
}: ProjectsViewProps) {
  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);
  const [envelope, setEnvelope] =
    useState<ServeEnvelope<ProjectRankingPayload> | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiV1Error | Error | null>(null);

  const [retryTick, setRetryTick] = useState(0);

  const load = useCallback(() => {
    setRetryTick((c) => c + 1);
  }, []);

  useEffect(() => {
    let active = true;
    void fetcherRef.current
      .run("projects", (signal) =>
        fetchV1<ProjectRankingPayload>("/api/v1/projects/summary", {
          scope,
          signal,
        }),
      )
      .then((res) => {
        if (!active) return;
        setEnvelope(res);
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
  }, [scope, refreshTick, retryTick]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const data = envelope?.data;
  const rows = useMemo(() => data?.rows ?? [], [data?.rows]);

  const shareSegments = useMemo<ShareSegment[]>(() => {
    return rows
      .filter(
        (r) =>
          typeof r.blended_cost === "number" &&
          Number.isFinite(r.blended_cost) &&
          r.blended_cost > 0,
      )
      .map((r) => ({
        key: r.repo,
        label: r.repo,
        value: r.blended_cost ?? 0,
      }));
  }, [rows]);

  const unknownRowsList = useMemo(
    () =>
      rows.filter(
        (r) => r.blended_cost === null || r.blended_cost === undefined,
      ),
    [rows],
  );

  const columns = useMemo<DataTableColumn<ProjectRow>[]>(
    () => [
      {
        key: "repo",
        label: "Project",
        sortValue: (r) => r.repo,
        render: (r) => {
          const selected =
            scope.project.length === 1 && scope.project[0] === r.repo;
          return (
            <span style={{ fontWeight: selected ? 700 : 500 }}>
              {r.repo || PD.UNKNOWN_LABEL}
              {selected ? " (scoped)" : ""}
            </span>
          );
        },
      },
      {
        key: "sessions",
        label: "Sessions",
        numeric: true,
        sortValue: (r) => r.sessions,
        render: (r) => formatCount(r.sessions),
      },
      {
        key: "tokens",
        label: "Tokens (in+out)",
        numeric: true,
        sortValue: (r) => rowTokens(r),
        render: (r) => formatTokens(rowTokens(r)),
      },
      {
        key: "cost",
        label: "Blended cost",
        numeric: true,
        sortValue: (r) => r.blended_cost,
        render: (r) => {
          const costText = formatCost(r.blended_cost);
          if (r.actual_cost !== null || r.shadow_cost !== null) {
            return (
              <span
                onClick={(e) => e.stopPropagation()}
                style={{ display: "inline-block" }}
              >
                <NumberExplain
                  summary={`Actual ${formatCost(r.actual_cost)} · Shadow ${formatCost(r.shadow_cost)}`}
                  inputs={[
                    { label: "Actual", value: formatCost(r.actual_cost) },
                    { label: "Shadow", value: formatCost(r.shadow_cost) },
                  ]}
                  rateCardVersion={envelope?.rate_card_version}
                  subscriptionModelVersion={envelope?.subscription_model_version}
                >
                  {costText}
                </NumberExplain>
              </span>
            );
          }
          return costText;
        },
      },
      {
        key: "share",
        label: "Share",
        numeric: true,
        sortValue: (r) => r.share_pct,
        render: (r) => (
          <div
            style={{
              display: "inline-flex",
              alignItems: "center",
              gap: "8px",
              minWidth: "100px",
              justifyContent: "flex-end",
            }}
          >
            <span style={{ width: "48px" }}>
              <ShareBar pct={r.share_pct} ariaLabel={`${r.repo} share`} />
            </span>
            <span>{formatPercent(r.share_pct)}</span>
          </div>
        ),
      },
      {
        key: "delta",
        label: "Delta",
        numeric: true,
        sortValue: (r) => r.delta_pct,
        render: (r) =>
          r.delta_pct === null || r.delta_pct === undefined ? (
            <span
              title={r.delta_null_reason ?? "delta unavailable"}
              style={{ color: "var(--tb-ink-muted)" }}
            >
              {PD.UNKNOWN_LABEL}
            </span>
          ) : (
            `${r.delta_pct >= 0 ? "+" : ""}${r.delta_pct.toFixed(1)}%`
          ),
      },
      {
        key: "model",
        label: "Dominant model",
        sortValue: (r) => r.dominant_model,
        render: (r) => r.dominant_model ?? PD.UNKNOWN_LABEL,
      },
      {
        key: "drill",
        label: "Drill",
        render: (r) => (
          <a
            href={encodeScope("sessions", { ...scope, project: [r.repo] })}
            className="tb-btn"
            style={{ textDecoration: "none" }}
            onClick={(e) => e.stopPropagation()}
          >
            Sessions
          </a>
        ),
      },
    ],
    [scope, envelope?.rate_card_version, envelope?.subscription_model_version],
  );

  const isTimeout = error instanceof ApiV1Error && error.isTimeout;

  return (
    <section
      aria-label="Projects"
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
          Projects
        </h2>
        {envelope && (
          <ProvenanceLine
            windowLabel={
              data?.window?.since || data?.window?.as_of
                ? `${data.window.since ?? "open"} → ${data.window.as_of ?? "now"}`
                : scope.range
            }
            grain={envelope.grain}
            n={envelope.n}
            nUnit={envelope.n_unit}
            rateCardVersion={envelope.rate_card_version}
            subscriptionModelVersion={envelope.subscription_model_version}
            tagScope={envelope.tag_scope}
            partial={envelope.partial}
            warningsCount={envelope.warnings?.length}
          />
        )}
      </div>

      {error && (
        <SurfaceState
          kind={isTimeout && envelope ? "partial" : "error"}
          staleData={Boolean(isTimeout && envelope)}
          title={
            isTimeout ? "Query timed out" : "Failed to load projects ranking"
          }
          message={
            isTimeout && envelope
              ? "Showing last known project ranking (stale)."
              : error.message
          }
          onRetry={load}
        />
      )}

      {loading && !envelope && (
        <SurfaceState kind="loading" message="Loading projects ranking..." />
      )}

      {data && rows.length === 0 && (
        <SurfaceState kind="empty" message="No activity in window." />
      )}

      {data && rows.length > 0 && (
        <>
          <KpiStrip
            items={[
              {
                label: "Total blended cost",
                value: (
                  <NumberExplain
                    summary={`Known cost ${formatCost(data.known_cost)} across ${formatCount(data.sessions)} sessions (${data.unknown_rows} unknown-cost row(s))`}
                  >
                    {formatCost(data.total_blended_cost)}
                  </NumberExplain>
                ),
                subtext: `${formatCount(data.sessions)} sessions`,
              },
              {
                label: "Known cost",
                value: formatCost(data.known_cost),
                subtext: "share denominator",
              },
              {
                label: "Unknown-cost rows",
                value: formatCount(data.unknown_rows),
                subtext:
                  data.unknown_rows > 0
                    ? "excluded from cost share"
                    : "all rows priced",
              },
            ]}
          />

          {shareSegments.length > 0 && (
            <div
              style={{
                background: "var(--tb-surface)",
                border: "1px solid var(--tb-hairline)",
                borderRadius: "var(--tb-radius-md)",
                padding: "10px 12px",
                display: "flex",
                flexDirection: "column",
                gap: "6px",
              }}
            >
              <div
                style={{
                  fontSize: "11px",
                  color: "var(--tb-ink-muted)",
                  fontWeight: 600,
                }}
              >
                Cost share (top {PD.SHARE_BAR_TOP_N} + Other over known cost)
              </div>
              <ShareBar
                segments={shareSegments}
                topN={PD.SHARE_BAR_TOP_N}
                ariaLabel="Project cost share"
              />
              {unknownRowsList.length > 0 && (
                <div
                  style={{ fontSize: "11px", color: "var(--tb-ink-muted)" }}
                >
                  Unpriced projects (outside cost bar):{" "}
                  {unknownRowsList.map((r) => r.repo).join(", ")}
                </div>
              )}
            </div>
          )}

          <DataTable
            columns={columns}
            rows={rows}
            rowKey={(r) => r.repo}
            initialSortKey="cost"
            initialSortDir="desc"
            onRowClick={(r) => onSelectProject(r.repo)}
            emptyMessage="No activity in window."
            ariaLabel="Projects ranking"
          />
        </>
      )}
    </section>
  );
}
