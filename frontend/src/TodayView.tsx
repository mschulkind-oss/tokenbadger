import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  ApiV1Error,
  createSupersededFetcher,
  envelopeMeta,
  fetchV1,
  type ActiveEnvelopeMeta,
  type Capabilities,
  type ServeEnvelope,
} from "./apiV1";
import {
  DataTable,
  KpiStrip,
  NumberExplain,
  PD,
  ProvenanceLine,
  ShareBar,
  Sparkline,
  SurfaceState,
  formatCost,
  formatCount,
  formatPercent,
  formatTimeHHMM,
  type DataTableColumn,
  type KpiItem,
} from "./design-system";
import { encodeScope, type Route, type Scope } from "./urlState";

export interface TodaySummary {
  billed_usd: number;
  last_hour_usd: number;
  metered_usd: number;
  copilot_usd: number;
  plan_weekly_pct: number;
  plan_list_usd: number;
  responses: number;
  unpriced_responses: number;
  plan_unpriced_responses: number;
  active_agents: number;
  mode: string;
  ledger_generation: number;
  generation_settled: boolean;
}

export interface TodayProjectRow {
  project: string;
  today_usd: number;
  last_hour_usd: number;
  share_pct: number;
  weekly_pct: number;
  plan_list_usd: number;
  responses: number;
  unpriced_responses: number;
  hourly_usd: number[];
  hourly_weekly_pct: number[];
}

export interface TodayProjectTable {
  rows: TodayProjectRow[];
  folded_count?: number;
  more?: TodayProjectRow;
  total: TodayProjectRow;
}

export interface TodayModelRow {
  model: string;
  channel: string;
  today_usd: number;
  last_hour_usd: number;
  share_pct: number;
  responses: number;
  unpriced_responses: number;
  hourly_usd: number[];
}

export interface TodayPlanModelRow {
  model: string;
  weekly_pct: number;
  last_hour_weekly_pct: number;
  last_five_hours_pct: number;
  plan_list_usd: number;
  share_pct: number;
  responses: number;
  plan_unpriced_responses: number;
  unweighted_responses: number;
  hourly_weekly_pct: number[];
}

export interface TodayQuotaWindow {
  id: string;
  utilization_percent: number | null;
  resets_at?: string;
}

export interface TodayQuotaAccount {
  provider: string;
  account_label?: string;
  status: string;
  observed_at: string;
  windows: TodayQuotaWindow[];
}

export interface BriefEvent {
  type: string;
  key: string;
  time: string;
  day_precision?: boolean;
  source: string;
  text: string;
  link: string;
  session_key?: string;
}

export interface BriefOmission {
  type: string;
  reason: string;
}

export interface PeakConcurrency {
  peak: number;
  at?: string;
  source: string;
  bins: Array<number | null>;
}

export interface TodayBriefData {
  events: BriefEvent[];
  events_omitted: BriefOmission[];
  peak_concurrency?: PeakConcurrency;
}

export interface TodayPayload {
  summary: TodaySummary;
  projects: TodayProjectTable;
  billed_models: TodayModelRow[];
  plan_models: TodayPlanModelRow[];
  brief: TodayBriefData;
  quota: TodayQuotaAccount[];
}

export interface TodayViewProps {
  scope: Scope;
  mode: "live" | "offline";
  capabilities: Capabilities | null;
  ledgerGeneration: number;
  onSelectProject: (project: string) => void;
  onNavigate: (route: Route, query?: Record<string, string>) => void;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

interface CombinedModelRow {
  id: string;
  model: string;
  channel: string;
  isPlan: boolean;
  todayLabel: string;
  todaySort: number | null;
  lastHourLabel: string;
  sharePct: number;
  responses: number;
  hourly: number[];
}

function formatResetCountdown(resetsAt?: string): string | null {
  if (!resetsAt) return null;
  const target = Date.parse(resetsAt);
  if (!Number.isFinite(target)) return null;
  const diffMs = target - Date.now();
  if (diffMs <= 0) return "reset due";
  const totalMinutes = Math.floor(diffMs / 60_000);
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  if (hours >= 24) {
    const days = Math.floor(hours / 24);
    const remHours = hours % 24;
    return `resets in ${days}d ${remHours}h`;
  }
  if (hours > 0) return `resets in ${hours}h ${minutes}m`;
  return `resets in ${minutes}m`;
}

function shortWindowLabel(id: string): string {
  if (id === "five_hour" || id === "5h") return "5h";
  if (id === "seven_day" || id === "weekly") return "weekly";
  return id.replaceAll("_", " ");
}

function projectTodayCell(row: TodayProjectRow): string {
  if (row.unpriced_responses > 0 && row.today_usd === 0 && row.plan_list_usd === 0) {
    return PD.UNKNOWN_LABEL;
  }
  return formatCost(row.today_usd);
}

export function TodayView({
  scope,
  mode,
  capabilities,
  ledgerGeneration,
  onSelectProject,
  onNavigate,
  onEnvelope,
}: TodayViewProps) {
  const [envelope, setEnvelope] = useState<ServeEnvelope<TodayPayload> | null>(
    null,
  );
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [stale, setStale] = useState(false);

  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);

  const ledgerDisabled = capabilities?.planes.ledger.enabled === false;

  const loadToday = useCallback(async () => {
    if (ledgerDisabled) {
      fetcherRef.current.abort("today");
      return;
    }
    try {
      const res = await fetcherRef.current.run("today", (signal) =>
        fetchV1<TodayPayload>("/api/v1/today", { scope, signal }),
      );
      setEnvelope(res);
      onEnvelopeRef.current?.(envelopeMeta(res));
      setError(null);
      setStale(false);
      setLoading(false);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiV1Error && err.isTimeout) {
        setStale(true);
        setError(
          "Today query timed out (504). Showing last received snapshot.",
        );
        setLoading(false);
        return;
      }
      setError(
        err instanceof Error ? err.message : "Could not load Today overview.",
      );
      setLoading(false);
    }
  }, [ledgerDisabled, scope]);

  useEffect(() => {
    void loadToday();
  }, [loadToday, ledgerGeneration]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const payload = envelope?.data ?? null;

  const combinedModels = useMemo<CombinedModelRow[]>(() => {
    if (!payload) return [];
    const billed: CombinedModelRow[] = (payload.billed_models ?? []).map(
      (m, idx) => {
        const isUnknown = m.unpriced_responses > 0 && m.today_usd === 0;
        return {
          id: `billed-${m.model}-${m.channel}-${idx}`,
          model: m.model,
          channel: m.channel || "metered",
          isPlan: false,
          todayLabel: isUnknown ? PD.UNKNOWN_LABEL : formatCost(m.today_usd),
          todaySort: isUnknown ? null : m.today_usd,
          lastHourLabel: isUnknown
            ? PD.UNKNOWN_LABEL
            : formatCost(m.last_hour_usd),
          sharePct: m.share_pct,
          responses: m.responses,
          hourly: m.hourly_usd ?? [],
        };
      },
    );
    const plan: CombinedModelRow[] = (payload.plan_models ?? []).map(
      (m, idx) => {
        const isUnknown = m.plan_unpriced_responses > 0 && m.plan_list_usd === 0;
        return {
          id: `plan-${m.model}-${idx}`,
          model: m.model,
          channel: "subscription",
          isPlan: true,
          todayLabel: isUnknown
            ? PD.UNKNOWN_LABEL
            : `${formatPercent(m.weekly_pct)} (${formatCost(m.plan_list_usd)})`,
          todaySort: isUnknown ? null : m.plan_list_usd,
          lastHourLabel: formatPercent(m.last_hour_weekly_pct),
          sharePct: m.share_pct,
          responses: m.responses,
          hourly: m.hourly_weekly_pct ?? [],
        };
      },
    );
    return [...billed, ...plan];
  }, [payload]);

  const kpiItems = useMemo<KpiItem[]>(() => {
    if (!payload) return [];
    const s = payload.summary;
    const blended = s.billed_usd + s.plan_list_usd;
    const allUnpriced =
      s.unpriced_responses > 0 && s.billed_usd === 0 && s.plan_list_usd === 0;
    const blendedLabel = allUnpriced ? PD.UNKNOWN_LABEL : formatCost(blended);
    const explainSummary = allUnpriced
      ? `${s.unpriced_responses} unpriced responses (rate unknown)`
      : `Actual billed ${formatCost(s.billed_usd)} + Plan shadow ${formatCost(s.plan_list_usd)}`;

    const explainInputs = [
      { label: "Actual billed", value: formatCost(s.billed_usd) },
      { label: "Plan shadow (list)", value: formatCost(s.plan_list_usd) },
      { label: "Metered", value: formatCost(s.metered_usd) },
      { label: "Copilot", value: formatCost(s.copilot_usd) },
      {
        label: "Unpriced responses",
        value: formatCount(s.unpriced_responses),
      },
      {
        label: "Plan unpriced responses",
        value: formatCount(s.plan_unpriced_responses),
      },
    ];

    return [
      {
        id: "blended",
        label: "Blended total",
        value: (
          <NumberExplain
            summary={explainSummary}
            inputs={explainInputs}
            rateCardVersion={envelope?.rate_card_version}
            subscriptionModelVersion={envelope?.subscription_model_version}
            onExplore={() => onNavigate({ page: "models", key: "" })}
            exploreLabel="Explore models"
          >
            {blendedLabel}
          </NumberExplain>
        ),
        subtext:
          s.unpriced_responses > 0
            ? `${formatCount(s.unpriced_responses)} unpriced`
            : "actual + shadow",
      },
      {
        id: "metered",
        label: "Metered",
        value: formatCost(s.metered_usd),
        subtext:
          s.copilot_usd > 0
            ? `Copilot ${formatCost(s.copilot_usd)}`
            : undefined,
        tone: "metered",
      },
      {
        id: "last-hour",
        label: "Last hour",
        value: formatCost(s.last_hour_usd),
      },
      {
        id: "plan-weekly",
        label: "Plan weekly",
        value: formatPercent(s.plan_weekly_pct),
        subtext: `shadow ${formatCost(s.plan_list_usd)}`,
        tone: "plan",
      },
      {
        id: "responses",
        label: "Responses",
        value: formatCount(s.responses),
      },
      {
        id: "active-agents",
        label: "Active agents",
        value:
          mode === "offline" || s.mode === "offline"
            ? "offline"
            : formatCount(s.active_agents),
        tone:
          mode === "offline" || s.mode === "offline" ? "muted" : "default",
      },
    ];
  }, [payload, envelope, mode, onNavigate]);

  const projectColumns = useMemo<DataTableColumn<TodayProjectRow>[]>(
    () => [
      {
        key: "project",
        label: "Project",
        sortValue: (r) => r.project,
        render: (r) => <strong>{r.project}</strong>,
      },
      {
        key: "today_usd",
        label: "Today",
        numeric: true,
        sortValue: (r) => r.today_usd,
        render: (r) => projectTodayCell(r),
      },
      {
        key: "last_hour_usd",
        label: "1h",
        numeric: true,
        sortValue: (r) => r.last_hour_usd,
        render: (r) => formatCost(r.last_hour_usd),
      },
      {
        key: "share_pct",
        label: "Share",
        numeric: true,
        sortValue: (r) => r.share_pct,
        render: (r) => (
          <div style={{ display: "flex", alignItems: "center", gap: "6px" }}>
            <div style={{ width: "48px" }}>
              <ShareBar
                pct={r.share_pct}
                ariaLabel={`${r.project} ${formatPercent(r.share_pct)} share`}
              />
            </div>
            <span>{formatPercent(r.share_pct)}</span>
          </div>
        ),
      },
      {
        key: "weekly_pct",
        label: "Weekly %",
        numeric: true,
        sortValue: (r) => r.weekly_pct,
        render: (r) => formatPercent(r.weekly_pct),
      },
      {
        key: "responses",
        label: "Resp",
        numeric: true,
        sortValue: (r) => r.responses,
        render: (r) => formatCount(r.responses),
      },
      {
        key: "hourly",
        label: "By hour",
        render: (r) => (
          <Sparkline
            values={r.hourly_usd ?? []}
            width={72}
            height={18}
            label={`${r.project} hourly trend`}
          />
        ),
      },
    ],
    [],
  );

  const modelColumns = useMemo<DataTableColumn<CombinedModelRow>[]>(
    () => [
      {
        key: "model",
        label: "Model",
        sortValue: (r) => r.model,
        render: (r) => <span>{r.model}</span>,
      },
      {
        key: "channel",
        label: "Channel",
        sortValue: (r) => r.channel,
        render: (r) => (
          <span className="tb-channel-badge" data-channel={r.channel}>
            {r.channel}
          </span>
        ),
      },
      {
        key: "today",
        label: "Today",
        numeric: true,
        sortValue: (r) => r.todaySort,
        render: (r) => r.todayLabel,
      },
      {
        key: "last_hour",
        label: "1h",
        numeric: true,
        render: (r) => r.lastHourLabel,
      },
      {
        key: "share",
        label: "Share",
        numeric: true,
        sortValue: (r) => r.sharePct,
        render: (r) => (
          <div style={{ display: "flex", alignItems: "center", gap: "6px" }}>
            <div style={{ width: "44px" }}>
              <ShareBar
                pct={r.sharePct}
                tone={r.isPlan ? "plan" : "metered"}
                ariaLabel={`${r.model} ${formatPercent(r.sharePct)} share`}
              />
            </div>
            <span>{formatPercent(r.sharePct)}</span>
          </div>
        ),
      },
      {
        key: "responses",
        label: "Resp",
        numeric: true,
        sortValue: (r) => r.responses,
        render: (r) => formatCount(r.responses),
      },
      {
        key: "hourly",
        label: "By hour",
        render: (r) => (
          <Sparkline
            values={r.hourly}
            width={72}
            height={18}
            tone={r.isPlan ? "plan" : "metered"}
            label={`${r.model} hourly trend`}
          />
        ),
      },
    ],
    [],
  );

  if (ledgerDisabled) {
    return (
      <section aria-label="Today overview" className="tb-today-stack">
        <h1>Today</h1>
        <ProvenanceLine
          windowLabel={scope.range}
          tagScope={scope.tag}
          grain="today"
        />
        <SurfaceState
          kind="empty"
          title="Ledger unavailable"
          message="No SQLite ledger is available. Start the daemon or pass --snapshot / --ledger to inspect Today spend."
        />
      </section>
    );
  }

  return (
    <section aria-label="Today overview" className="tb-today-stack">
      <h1>Today</h1>
      <ProvenanceLine
        windowLabel={scope.range}
        tagScope={scope.tag}
        grain={envelope?.grain ?? "today"}
        n={envelope?.n}
        nUnit={envelope?.n_unit}
        partial={envelope?.partial}
        warningsCount={envelope?.warnings?.length}
      />

      {error && (
        <SurfaceState
          kind={stale ? "partial" : "error"}
          message={error}
          staleData={stale}
          onRetry={() => void loadToday()}
        />
      )}

      {loading && !payload && (
        <SurfaceState kind="loading" message="Loading Today overview…" />
      )}

      {payload && (
        <>
          <KpiStrip items={kpiItems} ariaLabel="Today KPI summary" />

          <section
            className="tb-today-quota-strip"
            aria-label="Observed quota strip"
          >
            {(payload.quota ?? []).length === 0 ? (
              <div className="tb-surface-state" style={{ width: "100%" }}>
                {mode === "offline"
                  ? "No quota observations in snapshot."
                  : "No quota observations."}
              </div>
            ) : (
              (payload.quota ?? []).map((acct, idx) => (
                <a
                  key={`${acct.provider}-${acct.account_label ?? idx}`}
                  href={encodeScope({ page: "quota", key: "" }, scope)}
                  className="tb-today-quota-card"
                >
                  <div className="tb-panel-header">
                    <strong>
                      {acct.provider}
                      {acct.account_label ? ` · ${acct.account_label}` : ""}
                    </strong>
                    <span
                      className="tb-num"
                      style={{ fontSize: "11px", color: "var(--tb-ink-subtle)" }}
                    >
                      observed {formatTimeHHMM(acct.observed_at)}
                    </span>
                  </div>
                  {(acct.windows ?? []).map((w) => {
                    const countdown = formatResetCountdown(w.resets_at);
                    return (
                      <div key={w.id} className="tb-today-quota-window">
                        <span style={{ color: "var(--tb-ink-muted)" }}>
                          {shortWindowLabel(w.id)}
                        </span>
                        <ShareBar
                          pct={w.utilization_percent}
                          tone="plan"
                          ariaLabel={`${acct.provider} ${shortWindowLabel(w.id)} ${formatPercent(w.utilization_percent)}`}
                        />
                        <span className="tb-num">
                          {formatPercent(w.utilization_percent)}
                          {countdown ? ` · ${countdown}` : ""}
                        </span>
                      </div>
                    );
                  })}
                </a>
              ))
            )}
          </section>

          <div className="tb-today-tables">
            <section className="tb-panel" aria-label="By project">
              <div className="tb-panel-header">
                <h2 className="tb-panel-title">By project</h2>
                <span style={{ fontSize: "11px", color: "var(--tb-ink-subtle)" }}>
                  Click row to filter
                </span>
              </div>
              <DataTable
                columns={projectColumns}
                rows={payload.projects?.rows ?? []}
                rowKey={(r) => r.project}
                initialSortKey="today_usd"
                onRowClick={(r) => onSelectProject(r.project)}
                emptyMessage="No activity in window."
                ariaLabel="By project"
              />
              {(payload.projects?.folded_count ?? 0) > 0 && payload.projects?.more && (
                <div
                  className="tb-num"
                  style={{
                    fontSize: "12px",
                    color: "var(--tb-ink-muted)",
                    display: "flex",
                    justifyContent: "space-between",
                  }}
                >
                  <span>{payload.projects.folded_count} more</span>
                  <span>
                    {projectTodayCell(payload.projects.more)} ·{" "}
                    {formatCount(payload.projects.more.responses)} resp
                  </span>
                </div>
              )}
              {(payload.projects?.rows ?? []).length > 0 && payload.projects?.total && (
                <div
                  className="tb-num"
                  style={{
                    fontSize: "12px",
                    fontWeight: 600,
                    borderTop: "1px solid var(--tb-hairline)",
                    paddingTop: "6px",
                    display: "flex",
                    justifyContent: "space-between",
                  }}
                >
                  <span>TOTAL</span>
                  <span>
                    {projectTodayCell(payload.projects.total)} ·{" "}
                    {formatPercent(payload.projects.total.weekly_pct)} weekly ·{" "}
                    {formatCount(payload.projects.total.responses)} resp
                  </span>
                </div>
              )}
            </section>

            <section className="tb-panel" aria-label="Billed and plan by model">
              <div className="tb-panel-header">
                <h2 className="tb-panel-title">Billed &amp; plan by model</h2>
              </div>
              <DataTable
                columns={modelColumns}
                rows={combinedModels}
                rowKey={(r) => r.id}
                initialSortKey="today"
                emptyMessage="No activity in window."
                ariaLabel="Billed and plan by model"
              />
            </section>
          </div>

          <div className="tb-today-brief-grid">
            <section className="tb-panel" aria-label="Brief recent events">
              <div className="tb-panel-header">
                <h2 className="tb-panel-title">Recent events</h2>
              </div>
              {(payload.brief?.events ?? []).length === 0 ? (
                <div style={{ fontSize: "13px", color: "var(--tb-ink-muted)" }}>
                  Nothing unusual in this window.
                </div>
              ) : (
                <ul className="tb-events-list">
                  {(payload.brief?.events ?? []).map((ev, idx) => {
                    const targetSession = ev.session_key;
                    const timeLabel = ev.day_precision
                      ? ev.time.slice(0, 10)
                      : formatTimeHHMM(ev.time);
                    return (
                      <li
                        key={`${ev.key}-${idx}`}
                        className="tb-event-row"
                      >
                        <div style={{ display: "flex", gap: "8px", alignItems: "baseline" }}>
                          <span className="tb-channel-badge">{ev.type}</span>
                          {targetSession ? (
                            <button
                              type="button"
                              className="tb-btn"
                              style={{ border: "none", padding: 0, background: "none", textAlign: "left" }}
                              onClick={() =>
                                onNavigate({ page: "sessions", key: targetSession })
                              }
                            >
                              {ev.text}
                            </button>
                          ) : ev.link ? (
                            <a
                              href={
                                ev.link.startsWith("#") ||
                                ev.link.startsWith("http")
                                  ? ev.link
                                  : `#${ev.link}`
                              }
                              className="tb-link"
                            >
                              {ev.text}
                            </a>
                          ) : (
                            <span>{ev.text}</span>
                          )}
                        </div>
                        <span
                          className="tb-num"
                          style={{ color: "var(--tb-ink-subtle)", flexShrink: 0 }}
                        >
                          {timeLabel}
                        </span>
                      </li>
                    );
                  })}
                </ul>
              )}
              {(payload.brief?.events_omitted ?? []).length > 0 && (
                <div
                  style={{
                    fontSize: "12px",
                    color: "var(--tb-ink-muted)",
                    marginTop: "8px",
                  }}
                >
                  Omitted:{" "}
                  {(payload.brief?.events_omitted ?? [])
                    .map((o) => `${o.type} (${o.reason})`)
                    .join(" · ")}
                </div>
              )}
            </section>

            <section className="tb-panel" aria-label="Peak concurrency">
              <div className="tb-panel-header">
                <h2 className="tb-panel-title">Peak concurrency</h2>
              </div>
              {payload.brief?.peak_concurrency &&
              payload.brief.peak_concurrency.peak > 0 ? (
                <button
                  type="button"
                  className="tb-peak-card"
                  onClick={() =>
                    onNavigate(
                      { page: "sessions", key: "" },
                      payload.brief?.peak_concurrency?.at
                        ? { at: payload.brief.peak_concurrency.at }
                        : undefined,
                    )
                  }
                >
                  <strong className="tb-num">
                    {payload.brief.peak_concurrency.peak} agents at{" "}
                    {formatTimeHHMM(payload.brief.peak_concurrency.at)}
                  </strong>
                  <Sparkline
                    values={(payload.brief.peak_concurrency.bins ?? []).map(
                      (b) => b ?? 0,
                    )}
                    width={180}
                    height={24}
                    label="Concurrency bins"
                  />
                  <span style={{ fontSize: "11px", color: "var(--tb-ink-muted)" }}>
                    Click to inspect sessions
                  </span>
                </button>
              ) : (
                <div style={{ fontSize: "13px", color: "var(--tb-ink-muted)" }}>
                  Nothing unusual in this window.
                </div>
              )}
            </section>
          </div>
        </>
      )}
    </section>
  );
}
