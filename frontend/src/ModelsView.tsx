import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { EChartsCoreOption } from "echarts/core";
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
  EChart,
  KpiStrip,
  NumberExplain,
  PD,
  ProvenanceLine,
  Sparkline,
  SurfaceState,
  formatCost,
  formatCount,
  formatPercent,
  formatTokens,
  type DataTableColumn,
} from "./design-system";
import { encodeScope, readHashQueryParam, type Scope } from "./urlState";

const GRAIN_OPTIONS = [
  "",
  "sdk",
  "tokstats",
  "legacy_tokrate",
  "core",
  "or-upstream",
] as const;

export interface MixBucket {
  start: string;
  end: string;
  width: string;
  tokens: number | null;
  cost: number | null;
  sessions: number;
}

export interface MixPoint {
  start: string;
  tokens: number | null;
  cost: number | null;
  sessions: number;
  token_share_pct: number | null;
  cost_share_pct: number | null;
  session_share_pct: number | null;
}

export interface MixSeries {
  family: string;
  other: boolean;
  points: MixPoint[];
}

export interface ModelSpeedRow {
  family: string;
  grain: string;
  boundary?: string;
  p50: number | null;
  p90: number | null;
  n: number;
  insufficient_n: boolean;
  caveat?: string;
}

export interface EffectiveRow {
  per_mtok?: number | null;
  null_reason?: string;
  blended_usd?: number | null;
  actual_usd?: number | null;
  shadow_usd?: number | null;
  tokens?: number | null;
  rows?: number;
}

export interface ModelRow {
  family: string;
  tokens: number | null;
  cost: number | null;
  sessions: number;
  rows: number;
  tokens_pct: number | null;
  cost_pct: number | null;
  sessions_pct: number | null;
  effective: EffectiveRow;
  speed: ModelSpeedRow;
  sparkline: Array<number | null>;
}

export interface WasteRow {
  key: string;
  project: string;
  model: string | null;
  start: string;
  output_tokens: number | null;
  cost: number | null;
  cost_per_output: number | null;
  sense: string;
}

export interface ProviderRow {
  provider: string;
  generations: number;
  tokens: number | null;
  generation_share_pct: number | null;
  token_share_pct: number | null;
  effective?: EffectiveRow;
  cost_consequence_usd: number | null;
  null_reason?: string;
  floor_requests?: number;
  adherence_rate: number | null;
}

export interface EndpointHealthRow {
  model_family: string;
  provider: string;
  grain: string;
  n: number;
  uptime_pct: number | null;
  queue_stall_count: number;
  ttft_p50_ms: number | null;
  ttft_p90_ms: number | null;
  decode_ratio: number | null;
  decode_degraded: boolean;
  insufficient_n: boolean;
}

export interface CounterfactualCandidate {
  card_version?: string;
  route?: string;
  provider?: string;
  schedule_kind?: string;
  parity_cache_hit_rate?: number | null;
  total_cost_usd?: number | null;
  active_cost_usd?: number | null;
  cache_cost_usd?: number | null;
  blended_per_m_usd?: number | null;
  active_blended_per_m_usd?: number | null;
  vs_baseline_pct?: number | null;
  active_vs_baseline_pct?: number | null;
  savings_usd?: number | null;
  unpriced_fields?: string[];
  null_reason?: string;
}

export interface ModelsPayload {
  window: { since?: string; as_of?: string };
  bucket_width: string;
  mix: {
    bucket_width: string;
    share_top_n: number;
    buckets: MixBucket[];
    series: MixSeries[];
    empty: boolean;
  };
  ledger: ModelRow[];
  endpoint_health: {
    grain: string;
    status?: string;
    caveat?: string;
    rows: EndpointHealthRow[];
  };
  waste: {
    sense: string;
    floor_tokens: number;
    rows: WasteRow[];
  };
  providers: {
    rows: ProviderRow[];
    generations: number;
    tokens?: number | null;
    precision?: string;
    newest_generation_day?: string;
    caveat?: string;
    floor_requests?: number;
    adherent?: number;
    adherence_rate?: number | null;
    adherence_text: string;
    upstream: boolean;
    omitted?: string;
  };
  counterfactuals?: {
    baseline_card?: string;
    parity_cache_hit_rate?: number | null;
    parity_basis?: string;
    candidates?: CounterfactualCandidate[];
    null_reason?: string;
  };
  window_cost: {
    blended_usd: number | null;
    actual_usd: number | null;
    shadow_usd: number | null;
  };
  known_cost: number;
  cost_unknown_models: string[];
  empty: boolean;
}

export interface RepricePayload {
  totals: {
    cost: {
      blended_usd: number | null;
      actual_usd: number | null;
      shadow_usd: number | null;
      actual_basis?: string;
      shadow_basis?: string;
      actual_null_reason?: string;
      shadow_null_reason?: string;
    };
    rows?: number;
    cost_unknown_n?: number;
    cost_unknown_models?: string[];
    regime_unknown_n?: number;
    matched?: number;
    grain?: string;
  };
  explain?: {
    rate_card_version?: string;
    [key: string]: unknown;
  };
}

export interface ModelsViewProps {
  scope: Scope;
  refreshTick?: number;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

const CHART_PALETTE = [
  "#1d4ed8",
  "#0f766e",
  "#6d28d9",
  "#0369a1",
  "#d97706",
  "#059669",
  "#db2777",
  "#4f46e5",
  "#6b7280",
];

function formatTokS(v: number | null | undefined): string {
  if (v === null || v === undefined || !Number.isFinite(v)) {
    return PD.UNKNOWN_LABEL;
  }
  return `${v.toFixed(1)} tok/s`;
}

export function ModelsView({
  scope,
  refreshTick = 0,
  onEnvelope,
}: ModelsViewProps) {
  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);
  const [grain, setGrain] = useState<string>(() => {
    const initial = readHashQueryParam("grain");
    return (GRAIN_OPTIONS as readonly string[]).includes(initial) ? initial : "";
  });
  const [panel] = useState<string>(() => readHashQueryParam("panel"));
  const providersRef = useRef<HTMLDivElement | null>(null);
  const scrolledPanelRef = useRef(false);
  const [sense, setSense] = useState<"shadow" | "actual">("shadow");
  const [trendMode, setTrendMode] = useState<"pct" | "abs">("pct");
  const [cardInput, setCardInput] = useState<string>("");
  const [repriceResult, setRepriceResult] = useState<{
    scope: Scope;
    cardVersion: string;
    envelope: ServeEnvelope<RepricePayload>;
  } | null>(null);
  const [repriceError, setRepriceError] = useState<{
    scope: Scope;
    message: string;
  } | null>(null);

  const [envelope, setEnvelope] = useState<ServeEnvelope<ModelsPayload> | null>(
    null,
  );
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiV1Error | Error | null>(null);

  const [retryTick, setRetryTick] = useState(0);

  useEffect(() => {
    if (
      panel === "providers" &&
      !scrolledPanelRef.current &&
      envelope?.data?.providers &&
      providersRef.current
    ) {
      scrolledPanelRef.current = true;
      if (typeof providersRef.current.scrollIntoView === "function") {
        providersRef.current.scrollIntoView({ block: "start" });
      }
    }
  }, [panel, envelope]);

  const load = useCallback(() => {
    setRetryTick((c) => c + 1);
  }, []);

  useEffect(() => {
    let active = true;
    void fetcherRef.current
      .run("models", (signal) =>
        fetchV1<ModelsPayload>("/api/v1/models", {
          scope,
          query: {
            grain: grain || undefined,
            sense,
          },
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
  }, [scope, grain, sense, refreshTick, retryTick]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const runCounterfactualReprice = useCallback(
    (cardVersion: string) => {
      const trimmed = cardVersion.trim();
      if (!trimmed) return;
      setRepriceError(null);
      void fetcherRef.current
        .run("reprice", (signal) =>
          fetchV1<RepricePayload>("/api/v1/costs/price", {
            scope,
            query: { card_version: trimmed },
            signal,
          }),
        )
        .then((res) => {
          setRepriceResult({ scope, cardVersion: trimmed, envelope: res });
        })
        .catch((err: unknown) => {
          if (err instanceof DOMException && err.name === "AbortError") return;
          setRepriceError({
            scope,
            message: err instanceof Error ? err.message : String(err),
          });
        });
    },
    [scope],
  );

  const activeRepriceResult =
    repriceResult && repriceResult.scope === scope ? repriceResult : null;
  const activeRepriceError =
    repriceError && repriceError.scope === scope ? repriceError.message : null;

  const data = envelope?.data;

  const mixChartOption = useMemo<EChartsCoreOption | null>(() => {
    if (!data?.mix || data.mix.buckets.length === 0) return null;
    const xLabels = data.mix.buckets.map((b) => b.start.slice(0, 16));
    const series = (data.mix.series ?? []).map((s, idx) => ({
      name: s.family,
      type: "bar" as const,
      stack: "mix",
      itemStyle: {
        color: CHART_PALETTE[idx % CHART_PALETTE.length],
      },
      data: s.points.map((pt) =>
        trendMode === "pct" ? (pt.token_share_pct ?? 0) : (pt.tokens ?? 0),
      ),
    }));

    return {
      tooltip: { trigger: "axis", axisPointer: { type: "shadow" } },
      legend: { type: "scroll", bottom: 0 },
      grid: { left: 48, right: 16, top: 16, bottom: 40 },
      xAxis: { type: "category", data: xLabels },
      yAxis: {
        type: "value",
        max: trendMode === "pct" ? 100 : undefined,
        axisLabel: {
          formatter: trendMode === "pct" ? "{value}%" : "{value}",
        },
      },
      series,
    };
  }, [data, trendMode]);

  const ledgerColumns = useMemo<DataTableColumn<ModelRow>[]>(
    () => [
      {
        key: "family",
        label: "Model",
        sortValue: (r) => r.family,
        render: (r) => r.family,
      },
      {
        key: "tokens",
        label: "Tokens",
        numeric: true,
        sortValue: (r) => r.tokens,
        render: (r) =>
          `${formatTokens(r.tokens)} (${formatPercent(r.tokens_pct)})`,
      },
      {
        key: "cost",
        label: "Cost",
        numeric: true,
        sortValue: (r) => r.cost,
        render: (r) =>
          r.cost === null || r.cost === undefined
            ? PD.UNKNOWN_LABEL
            : `${formatCost(r.cost)} (${formatPercent(r.cost_pct)})`,
      },
      {
        key: "effective",
        label: "Eff. $/Mtok",
        numeric: true,
        sortValue: (r) => r.effective?.per_mtok,
        render: (r) =>
          r.effective?.per_mtok !== null &&
          r.effective?.per_mtok !== undefined
            ? formatCost(r.effective.per_mtok)
            : PD.UNKNOWN_LABEL,
      },
      {
        key: "speed",
        label: "Speed (per-grain p50 / p90)",
        sortValue: (r) => r.speed?.p50,
        render: (r) => {
          const sp = r.speed;
          if (!sp || !sp.grain) return PD.UNKNOWN_LABEL;
          if (sp.insufficient_n || (sp.p50 === null && sp.p90 === null)) {
            return (
              <span
                className="tb-mono"
                style={{ color: "var(--tb-ink-muted)" }}
                title={sp.caveat ?? "Insufficient sample size"}
              >
                [{sp.grain}] {PD.UNKNOWN_LABEL} (n={sp.n})
              </span>
            );
          }
          return (
            <span className="tb-mono">
              [{sp.grain}] {formatTokS(sp.p50)} / {formatTokS(sp.p90)} (n={sp.n}
              )
            </span>
          );
        },
      },
      {
        key: "sparkline",
        label: "$/out",
        render: (r) => (
          <Sparkline
            values={(r.sparkline ?? []).map((v) => v ?? 0)}
            label={`${r.family} cost per output`}
          />
        ),
      },
    ],
    [],
  );

  const counterfactualRows = useMemo(
    () => data?.counterfactuals?.candidates ?? [],
    [data?.counterfactuals],
  );

  const isTimeout = error instanceof ApiV1Error && error.isTimeout;

  return (
    <section
      aria-label="Models"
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
        <h2 style={{ margin: 0, fontSize: "16px", fontWeight: 600 }}>Models</h2>
        <div
          style={{
            display: "flex",
            flexWrap: "wrap",
            alignItems: "center",
            gap: "8px",
          }}
        >
          <label
            style={{
              display: "inline-flex",
              alignItems: "center",
              gap: "4px",
              fontSize: "12px",
            }}
          >
            Grain
            <select
              aria-label="Timing grain"
              className="tb-select"
              value={grain}
              onChange={(e) => setGrain(e.target.value)}
            >
              {GRAIN_OPTIONS.map((g) => (
                <option key={g || "auto"} value={g}>
                  {g || "auto (unpooled)"}
                </option>
              ))}
            </select>
          </label>
          <label
            style={{
              display: "inline-flex",
              alignItems: "center",
              gap: "4px",
              fontSize: "12px",
            }}
          >
            Waste sense
            <select
              aria-label="Waste sense"
              className="tb-select"
              value={sense}
              onChange={(e) =>
                setSense(e.target.value === "actual" ? "actual" : "shadow")
              }
            >
              <option value="shadow">shadow</option>
              <option value="actual">actual</option>
            </select>
          </label>
        </div>
      </div>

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

      {error && (
        <SurfaceState
          kind={isTimeout && envelope ? "partial" : "error"}
          staleData={Boolean(isTimeout && envelope)}
          title={isTimeout ? "Query timed out" : "Failed to load models"}
          message={
            isTimeout && envelope
              ? "Showing last known models data (stale)."
              : error.message
          }
          onRetry={load}
        />
      )}

      {loading && !envelope && (
        <SurfaceState kind="loading" message="Loading models analytics..." />
      )}

      {data && data.empty && (
        <SurfaceState kind="empty" message="No activity in window." />
      )}

      {data && !data.empty && (
        <>
          <KpiStrip
            items={[
              {
                label: "Blended window cost",
                value: (
                  <NumberExplain
                    summary={`Actual ${formatCost(data.window_cost?.actual_usd)} · Shadow ${formatCost(data.window_cost?.shadow_usd)}`}
                  >
                    {formatCost(data.window_cost?.blended_usd)}
                  </NumberExplain>
                ),
              },
              {
                label: "Known cost",
                value: formatCost(data.known_cost),
              },
              {
                label: "Unpriced models",
                value: formatCount(data.cost_unknown_models?.length ?? 0),
                subtext: data.cost_unknown_models?.join(", ") || "none",
              },
            ]}
          />

          {mixChartOption && (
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
                  display: "flex",
                  justifyContent: "space-between",
                  alignItems: "center",
                  marginBottom: "8px",
                }}
              >
                <span style={{ fontSize: "13px", fontWeight: 600 }}>
                  Model mix share trend ({data.mix.bucket_width})
                </span>
                <div style={{ display: "inline-flex", gap: "4px" }}>
                  <button
                    type="button"
                    className="tb-btn"
                    aria-pressed={trendMode === "abs"}
                    onClick={() => setTrendMode("abs")}
                  >
                    Abs
                  </button>
                  <button
                    type="button"
                    className="tb-btn"
                    aria-pressed={trendMode === "pct"}
                    onClick={() => setTrendMode("pct")}
                  >
                    %
                  </button>
                </div>
              </div>
              <EChart
                option={mixChartOption}
                height={240}
                ariaLabel="Model mix stacked share trend"
              />
            </div>
          )}

          <DataTable
            columns={ledgerColumns}
            rows={data.ledger ?? []}
            rowKey={(r) => r.family}
            initialSortKey="cost"
            initialSortDir="desc"
            emptyMessage="No model ledger rows in window."
            ariaLabel="Per-model ledger"
          />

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
            <div
              style={{
                display: "flex",
                justifyContent: "space-between",
                alignItems: "center",
                flexWrap: "wrap",
                gap: "8px",
              }}
            >
              <span style={{ fontSize: "13px", fontWeight: 600 }}>
                Counterfactual reprice
              </span>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  runCounterfactualReprice(cardInput);
                }}
                style={{ display: "inline-flex", gap: "6px" }}
              >
                <input
                  type="text"
                  className="tb-input"
                  aria-label="Counterfactual rate card version"
                  placeholder="card_version (e.g. 2026-12-01)"
                  value={cardInput}
                  onChange={(e) => setCardInput(e.target.value)}
                />
                <button type="submit" className="tb-btn">
                  Reprice
                </button>
              </form>
            </div>
            {activeRepriceError && (
              <div style={{ fontSize: "12px", color: "var(--tb-error)" }}>
                {activeRepriceError}
              </div>
            )}
            {activeRepriceResult && (
              <div className="tb-mono" style={{ fontSize: "12px" }}>
                Card{" "}
                {activeRepriceResult.envelope.rate_card_version ||
                  activeRepriceResult.envelope.data.explain
                    ?.rate_card_version ||
                  activeRepriceResult.cardVersion}
                : blended{" "}
                {formatCost(
                  activeRepriceResult.envelope.data.totals?.cost?.blended_usd,
                )}{" "}
                · actual{" "}
                {formatCost(
                  activeRepriceResult.envelope.data.totals?.cost?.actual_usd,
                )}{" "}
                · shadow{" "}
                {formatCost(
                  activeRepriceResult.envelope.data.totals?.cost?.shadow_usd,
                )}
                {activeRepriceResult.envelope.data.totals
                  ?.cost_unknown_models &&
                  activeRepriceResult.envelope.data.totals.cost_unknown_models
                    .length > 0 && (
                    <span>
                      {" "}
                      (missing rates:{" "}
                      {activeRepriceResult.envelope.data.totals.cost_unknown_models.join(
                        ", ",
                      )}
                      )
                    </span>
                  )}
              </div>
            )}
            {counterfactualRows.length > 0 && (
              <ul
                style={{
                  margin: 0,
                  paddingLeft: "18px",
                  fontSize: "12px",
                  display: "grid",
                  gap: "4px",
                }}
              >
                {counterfactualRows.map((c, idx) => (
                  <li key={c.card_version ?? c.route ?? idx}>
                    <span style={{ fontWeight: 600 }}>
                      {c.route && c.card_version
                        ? `${c.route} (${c.card_version})`
                        : (c.card_version ?? c.route ?? `Candidate ${idx + 1}`)}
                    </span>
                    : total {formatCost(c.total_cost_usd)} · active{" "}
                    {formatCost(c.active_cost_usd)} · cache{" "}
                    {formatCost(c.cache_cost_usd)}
                    {c.blended_per_m_usd !== null &&
                    c.blended_per_m_usd !== undefined
                      ? ` · ${formatCost(c.blended_per_m_usd)}/Mtok`
                      : ""}
                    {c.savings_usd !== null && c.savings_usd !== undefined
                      ? ` · savings ${formatCost(c.savings_usd)}`
                      : ""}
                    {c.unpriced_fields && c.unpriced_fields.length > 0
                      ? ` · unpriced: ${c.unpriced_fields.join(", ")}`
                      : ""}
                    {c.null_reason ? ` (${c.null_reason})` : ""}
                  </li>
                ))}
              </ul>
            )}
          </div>

          {data.waste?.rows && data.waste.rows.length > 0 && (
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
                Waste ranking ({data.waste.sense}, floor{" "}
                {formatCount(data.waste.floor_tokens)} output tokens)
              </div>
              <DataTable
                columns={[
                  {
                    key: "key",
                    label: "Session",
                    render: (r) => (
                      <a href={encodeScope(`sessions/${r.key}`, scope)}>
                        {r.key}
                      </a>
                    ),
                  },
                  {
                    key: "project",
                    label: "Project",
                    render: (r) => r.project || PD.UNKNOWN_LABEL,
                  },
                  {
                    key: "model",
                    label: "Model",
                    render: (r) => r.model ?? PD.UNKNOWN_LABEL,
                  },
                  {
                    key: "output",
                    label: "Output",
                    numeric: true,
                    render: (r) => formatTokens(r.output_tokens),
                  },
                  {
                    key: "cost",
                    label: "Cost",
                    numeric: true,
                    render: (r) => formatCost(r.cost),
                  },
                ]}
                rows={data.waste.rows}
                rowKey={(r) => r.key}
                ariaLabel="Waste ranking"
              />
            </div>
          )}

          {data.providers && (
            <div
              ref={providersRef}
              id="models-panel-providers"
              data-panel="providers"
              data-active-panel={panel === "providers" ? "true" : undefined}
              style={{
                background: "var(--tb-surface)",
                border:
                  panel === "providers"
                    ? "1px solid var(--tb-accent, #1d4ed8)"
                    : "1px solid var(--tb-hairline)",
                borderRadius: "var(--tb-radius-md)",
                padding: "12px",
                display: "flex",
                flexDirection: "column",
                gap: "8px",
              }}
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
                <span style={{ fontSize: "13px", fontWeight: 600 }}>
                  Provider choice
                </span>
                <span
                  className="tb-mono"
                  style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}
                >
                  adherence: {data.providers.adherence_text || "n/a"}
                  {data.providers.precision
                    ? ` · precision: ${data.providers.precision}`
                    : ""}
                  {data.providers.newest_generation_day
                    ? ` · latest: ${data.providers.newest_generation_day}`
                    : ""}
                </span>
              </div>
              {data.providers.rows && data.providers.rows.length > 0 ? (
                <DataTable
                  columns={[
                    {
                      key: "provider",
                      label: "Provider",
                      sortValue: (r) => r.provider,
                      render: (r) => r.provider,
                    },
                    {
                      key: "generations",
                      label: "Generations",
                      numeric: true,
                      sortValue: (r) => r.generation_share_pct,
                      render: (r) =>
                        `${formatPercent(r.generation_share_pct)} (${formatCount(r.generations)})`,
                    },
                    {
                      key: "tokens",
                      label: "Tokens",
                      numeric: true,
                      sortValue: (r) => r.tokens,
                      render: (r) =>
                        `${formatPercent(r.token_share_pct)} (${formatTokens(r.tokens)})`,
                    },
                    {
                      key: "effective",
                      label: "Eff. $/Mtok",
                      numeric: true,
                      sortValue: (r) => r.effective?.per_mtok,
                      render: (r) =>
                        r.effective?.per_mtok !== null &&
                        r.effective?.per_mtok !== undefined
                          ? formatCost(r.effective.per_mtok)
                          : PD.UNKNOWN_LABEL,
                    },
                    {
                      key: "consequence",
                      label: "Cost consequence",
                      numeric: true,
                      sortValue: (r) => r.cost_consequence_usd,
                      render: (r) =>
                        r.cost_consequence_usd !== null &&
                        r.cost_consequence_usd !== undefined
                          ? formatCost(r.cost_consequence_usd)
                          : r.null_reason
                            ? `${PD.UNKNOWN_LABEL} (${r.null_reason})`
                            : PD.UNKNOWN_LABEL,
                    },
                    {
                      key: "adherence",
                      label: "Floor adherence",
                      numeric: true,
                      sortValue: (r) => r.adherence_rate,
                      render: (r) =>
                        r.adherence_rate !== null &&
                        r.adherence_rate !== undefined
                          ? `${(r.adherence_rate * 100).toFixed(1)}% (${formatCount(r.floor_requests ?? 0)} floor)`
                          : `n/a (${formatCount(r.floor_requests ?? 0)} floor)`,
                    },
                  ]}
                  rows={data.providers.rows}
                  rowKey={(r) => r.provider}
                  ariaLabel="Provider choice"
                />
              ) : (
                <div style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}>
                  No provider generations in window
                  {data.providers.omitted ? ` (${data.providers.omitted})` : ""}.
                </div>
              )}
              {data.providers.caveat && (
                <div style={{ fontSize: "11px", color: "var(--tb-ink-muted)" }}>
                  {data.providers.caveat}
                </div>
              )}
            </div>
          )}

          {data.endpoint_health?.rows && data.endpoint_health.rows.length > 0 && (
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
                Endpoint health (grain: {data.endpoint_health.grain || PD.UNKNOWN_LABEL})
              </div>
              <DataTable
                columns={[
                  {
                    key: "endpoint",
                    label: "Model / Provider",
                    render: (r) => `${r.model_family} · ${r.provider}`,
                  },
                  {
                    key: "uptime",
                    label: "Uptime",
                    numeric: true,
                    render: (r) => formatPercent(r.uptime_pct),
                  },
                  {
                    key: "stalls",
                    label: "Queue stalls",
                    numeric: true,
                    render: (r) => formatCount(r.queue_stall_count),
                  },
                  {
                    key: "ttft",
                    label: "TTFT p50 / p90",
                    numeric: true,
                    render: (r) =>
                      r.ttft_p50_ms !== null && r.ttft_p50_ms !== undefined
                        ? `${Math.round(r.ttft_p50_ms)}ms / ${r.ttft_p90_ms !== null && r.ttft_p90_ms !== undefined ? `${Math.round(r.ttft_p90_ms)}ms` : PD.UNKNOWN_LABEL}`
                        : PD.UNKNOWN_LABEL,
                  },
                  {
                    key: "decode",
                    label: "Decode",
                    render: (r) =>
                      r.decode_degraded ? "degraded" : "nominal",
                  },
                ]}
                rows={data.endpoint_health.rows}
                rowKey={(r) => `${r.model_family}:${r.provider}`}
                ariaLabel="Endpoint health"
              />
            </div>
          )}
        </>
      )}
    </section>
  );
}
