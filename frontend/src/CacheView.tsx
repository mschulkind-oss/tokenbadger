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

export interface CacheBucket {
  start: string;
  end: string;
  hit_rate_pct: number | null;
  cached_input_tokens: number | null;
  uncached_input_tokens: number | null;
  total_input_tokens?: number | null;
}

export interface TagBand {
  slug: string;
  label: string;
  since?: string;
  until?: string;
}

export interface CompactionPrefixBreakEvent {
  session_key: string;
  time: string;
  provider: string;
  model: string;
  grain: string;
  classification: string;
  cold_prefill_tokens: number;
  prior_cached_tokens: number;
  reasoning_tokens?: number | null;
  cold_prefill_ms?: number | null;
  warm_continuation_ms?: number | null;
  latency_cost_ms?: number | null;
  link?: string;
}

export interface ColdHeavyRow {
  key: string;
  project: string;
  provider: string | null;
  providers: string[];
  start: string;
  hit_rate_pct: number | null;
  cached_input_tokens: number | null;
  uncached_input_tokens: number | null;
  output_tokens: number | null;
}

export interface FailoverTrapEvent {
  time?: string;
  session_key?: string;
  provider_from?: string;
  provider_to?: string;
  reason?: string;
}

export interface CacheHitRate {
  pct: number | null;
  cached?: number | null;
  input?: number | null;
  denominator: string;
  units?: number;
  units_unavailable?: number;
  null_reason?: string;
}

export interface TagAggregate {
  slug: string;
  label?: string;
  since?: string;
  until?: string;
  rate: CacheHitRate;
}

export interface CachePayload {
  window: CacheHitRate;
  per_tag?: TagAggregate[];
  buckets: CacheBucket[];
  bands: TagBand[];
  savings: {
    savings_actual_usd: number | null;
    savings_shadow_usd: number | null;
    actual_null_reason?: string;
    shadow_null_reason?: string;
    rate_card_version: string;
    cached_tokens: number;
    excluded_models: string[];
    caption: string;
  };
  flapping: {
    sessions_total: number;
    sessions_multi_provider: number;
    multi_ratio_pct: number | null;
    null_reason?: string;
    switches_lower_bound: number;
    switches_per_session: number | null;
    switches_label: string;
    switches_caveat?: string;
    omitted?: string;
    first_seen: Array<{ provider: string; model: string; day: string }>;
    cold_heavy: {
      rows: ColdHeavyRow[];
      floor_tokens: number;
    };
    failover_traps: FailoverTrapEvent[];
    candidates_note: string;
  };
  compaction_prefix_breaks: CompactionPrefixBreakEvent[];
  empty?: boolean;
}

export interface CacheViewProps {
  scope: Scope;
  refreshTick?: number;
  onEnvelope?: (meta: ActiveEnvelopeMeta | null) => void;
}

export function CacheView({
  scope,
  refreshTick = 0,
  onEnvelope,
}: CacheViewProps) {
  const fetcherRef = useRef(createSupersededFetcher());
  const onEnvelopeRef = useRef(onEnvelope);
  useEffect(() => {
    onEnvelopeRef.current = onEnvelope;
  }, [onEnvelope]);
  const [envelope, setEnvelope] = useState<ServeEnvelope<CachePayload> | null>(
    null,
  );
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<ApiV1Error | Error | null>(null);

  const [retryTick, setRetryTick] = useState(0);

  const load = useCallback(() => {
    setRetryTick((c) => c + 1);
  }, []);

  useEffect(() => {
    let active = true;
    void fetcherRef.current
      .run("cache", (signal) =>
        fetchV1<CachePayload>("/api/v1/cache", {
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

  const hitTrendOption = useMemo<EChartsCoreOption | null>(() => {
    if (!data?.buckets || data.buckets.length === 0) return null;
    const labels = data.buckets.map((b) => b.start.slice(0, 16));
    const markAreaData = (data.bands ?? [])
      .map((band) => {
        const sinceMs = band.since ? Date.parse(band.since) : NaN;
        const untilMs = band.until ? Date.parse(band.until) : NaN;
        const startIdx = Number.isFinite(sinceMs)
          ? data.buckets.findIndex((b) => Date.parse(b.end) >= sinceMs)
          : 0;
        let endIdx = data.buckets.length - 1;
        if (Number.isFinite(untilMs)) {
          endIdx = -1;
          for (let i = data.buckets.length - 1; i >= 0; i--) {
            if (Date.parse(data.buckets[i].start) <= untilMs) {
              endIdx = i;
              break;
            }
          }
        }
        if (startIdx < 0 || endIdx < startIdx) return null;
        return [
          { name: band.label || band.slug, xAxis: labels[startIdx] },
          { xAxis: labels[endIdx] },
        ];
      })
      .filter((x): x is [{ name: string; xAxis: string }, { xAxis: string }] =>
        Boolean(x),
      );

    return {
      tooltip: { trigger: "axis" },
      legend: { bottom: 0 },
      grid: { left: 48, right: 16, top: 16, bottom: 36 },
      xAxis: { type: "category", data: labels },
      yAxis: {
        type: "value",
        min: 0,
        max: 100,
        axisLabel: { formatter: "{value}%" },
      },
      series: [
        {
          name: "Cache hit rate %",
          type: "line",
          smooth: false,
          data: data.buckets.map((b) => b.hit_rate_pct),
          itemStyle: { color: "#0369a1" },
          markArea:
            markAreaData.length > 0
              ? {
                  itemStyle: { color: "rgba(3, 105, 161, 0.12)" },
                  data: markAreaData,
                }
              : undefined,
        },
      ],
    };
  }, [data]);

  const splitOption = useMemo<EChartsCoreOption | null>(() => {
    if (!data?.buckets || data.buckets.length === 0) return null;
    const labels = data.buckets.map((b) => b.start.slice(0, 16));
    return {
      tooltip: { trigger: "axis", axisPointer: { type: "shadow" } },
      legend: { bottom: 0 },
      grid: { left: 56, right: 16, top: 16, bottom: 36 },
      xAxis: { type: "category", data: labels },
      yAxis: { type: "value" },
      series: [
        {
          name: "Cached input",
          type: "bar",
          stack: "input",
          itemStyle: { color: "#0369a1" },
          data: data.buckets.map((b) => b.cached_input_tokens ?? 0),
        },
        {
          name: "Uncached input",
          type: "bar",
          stack: "input",
          itemStyle: { color: "#9ca3af" },
          data: data.buckets.map((b) => b.uncached_input_tokens ?? 0),
        },
      ],
    };
  }, [data]);

  const isTimeout = error instanceof ApiV1Error && error.isTimeout;

  return (
    <section
      aria-label="Cache"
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
        <h2 style={{ margin: 0, fontSize: "16px", fontWeight: 600 }}>Cache</h2>
        {envelope && (
          <ProvenanceLine
            windowLabel={scope.range}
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
          title={isTimeout ? "Query timed out" : "Failed to load cache"}
          message={
            isTimeout && envelope
              ? "Showing last known cache data (stale)."
              : error.message
          }
          onRetry={load}
        />
      )}

      {loading && !envelope && (
        <SurfaceState kind="loading" message="Loading cache analytics..." />
      )}

      {data && data.empty && (
        <SurfaceState kind="empty" message="No activity in window." />
      )}

      {data && !data.empty && (
        <>
          <KpiStrip
            items={[
              {
                label: "Hit rate",
                value: formatPercent(data.window?.pct),
                subtext:
                  data.window?.null_reason ??
                  data.window?.denominator ??
                  "single denominator",
              },
              {
                label: "Savings (actual)",
                value: formatCost(data.savings?.savings_actual_usd),
                subtext:
                  data.savings?.actual_null_reason ??
                  `${formatTokens(data.savings?.cached_tokens)} cached`,
              },
              {
                label: "Savings (shadow)",
                value: formatCost(data.savings?.savings_shadow_usd),
                subtext: data.savings?.shadow_null_reason ?? "capacity model",
              },
              {
                label: "Multi-provider sessions",
                value: formatPercent(data.flapping?.multi_ratio_pct),
                subtext: `${formatCount(data.flapping?.sessions_multi_provider)} / ${formatCount(data.flapping?.sessions_total)}`,
              },
            ]}
          />

          {data.savings?.excluded_models &&
            data.savings.excluded_models.length > 0 && (
              <div
                style={{
                  background: "var(--tb-surface)",
                  border: "1px solid var(--tb-hairline)",
                  borderRadius: "var(--tb-radius-md)",
                  padding: "10px 12px",
                  fontSize: "12px",
                  color: "var(--tb-ink-muted)",
                }}
              >
                <strong>Excluded from savings: </strong>
                {data.savings.excluded_models.join(", ")}
              </div>
            )}

          {data.per_tag && data.per_tag.length > 0 && (
            <div
              style={{
                background: "var(--tb-surface)",
                border: "1px solid var(--tb-hairline)",
                borderRadius: "var(--tb-radius-md)",
                padding: "10px 12px",
                fontSize: "12px",
              }}
            >
              <strong>Per-tag hit rates (unblended): </strong>
              {data.per_tag
                .map(
                  (t) =>
                    `${t.label || t.slug}: ${formatPercent(t.rate?.pct)}${t.rate?.null_reason ? ` (${t.rate.null_reason})` : ""}`,
                )
                .join(" · ")}
            </div>
          )}

          {hitTrendOption && (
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
                Cache hit-rate trend
                {data.bands?.length > 0
                  ? ` (${data.bands.length} tag band(s))`
                  : ""}
              </div>
              <EChart
                option={hitTrendOption}
                height={220}
                ariaLabel="Cache hit-rate trend with tag bands"
              />
            </div>
          )}

          {splitOption && (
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
                Total vs uncached input tokens
              </div>
              <EChart
                option={splitOption}
                height={200}
                ariaLabel="Total vs uncached input token split"
              />
            </div>
          )}

          <div
            style={{
              display: "grid",
              gridTemplateColumns: "repeat(auto-fit, minmax(320px, 1fr))",
              gap: "12px",
            }}
          >
            <section
              aria-label="Provider flapping"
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
              <h3 style={{ margin: 0, fontSize: "13px", fontWeight: 600 }}>
                Provider flapping
              </h3>
              {!data.flapping ? (
                <div style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}>
                  Provider flapping data unavailable.
                </div>
              ) : data.flapping.omitted ? (
                <div style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}>
                  Omitted: {data.flapping.omitted}
                </div>
              ) : (
                <>
                  <div className="tb-mono" style={{ fontSize: "12px" }}>
                    Switches (lower bound):{" "}
                    {formatCount(data.flapping.switches_lower_bound)} ·{" "}
                    {data.flapping.switches_label}
                  </div>
                  {data.flapping.switches_caveat && (
                    <div
                      style={{
                        fontSize: "11px",
                        color: "var(--tb-ink-muted)",
                      }}
                    >
                      {data.flapping.switches_caveat}
                    </div>
                  )}
                  <div style={{ fontSize: "11px", color: "var(--tb-ink-muted)" }}>
                    {data.flapping.candidates_note}
                  </div>
                  {data.flapping.first_seen &&
                    data.flapping.first_seen.length > 0 && (
                      <div
                        style={{
                          fontSize: "11px",
                          color: "var(--tb-ink-muted)",
                        }}
                      >
                        <strong>First seen: </strong>
                        {data.flapping.first_seen
                          .map((fs) => `${fs.provider} (${fs.model}, ${fs.day})`)
                          .join(" · ")}
                      </div>
                    )}
                  {data.flapping.failover_traps &&
                    data.flapping.failover_traps.length > 0 && (
                      <DataTable
                        columns={[
                          {
                            key: "time",
                            label: "Time",
                            render: (r) =>
                              r.time ? formatTimeHHMM(r.time) : PD.UNKNOWN_LABEL,
                          },
                          {
                            key: "session",
                            label: "Session",
                            render: (r) =>
                              r.session_key ? (
                                <a
                                  href={encodeScope(
                                    `sessions/${r.session_key}`,
                                    scope,
                                  )}
                                >
                                  {r.session_key}
                                </a>
                              ) : (
                                PD.UNKNOWN_LABEL
                              ),
                          },
                          {
                            key: "switch",
                            label: "Switch",
                            render: (r) =>
                              `${r.provider_from ?? PD.UNKNOWN_LABEL} → ${r.provider_to ?? PD.UNKNOWN_LABEL}`,
                          },
                          {
                            key: "reason",
                            label: "Reason",
                            render: (r) => r.reason || PD.UNKNOWN_LABEL,
                          },
                        ]}
                        rows={data.flapping.failover_traps}
                        rowKey={(r, i) =>
                          `${r.session_key ?? "trap"}-${r.time ?? i}-${i}`
                        }
                        ariaLabel="Failover traps"
                      />
                    )}
                  {data.flapping.cold_heavy?.rows?.length > 0 && (
                    <DataTable
                      columns={[
                        {
                          key: "key",
                          label: "Coldest sessions",
                          render: (r) => (
                            <a href={encodeScope(`sessions/${r.key}`, scope)}>
                              {r.key}
                            </a>
                          ),
                        },
                        {
                          key: "hit",
                          label: "Hit %",
                          numeric: true,
                          render: (r) => formatPercent(r.hit_rate_pct),
                        },
                        {
                          key: "providers",
                          label: "Providers",
                          render: (r) =>
                            r.providers?.join(", ") ||
                            r.provider ||
                            PD.UNKNOWN_LABEL,
                        },
                      ]}
                      rows={data.flapping.cold_heavy.rows}
                      rowKey={(r) => r.key}
                      ariaLabel="Coldest cache sessions"
                    />
                  )}
                </>
              )}
            </section>

            <section
              aria-label="Compaction prefix-break events"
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
              <h3 style={{ margin: 0, fontSize: "13px", fontWeight: 600 }}>
                Compaction prefix-break events
              </h3>
              {data.compaction_prefix_breaks?.length > 0 ? (
                <DataTable
                  columns={[
                    {
                      key: "session",
                      label: "Session",
                      render: (r) =>
                        r.session_key ? (
                          <a
                            href={encodeScope(
                              `sessions/${r.session_key}`,
                              scope,
                            )}
                          >
                            {r.session_key}
                          </a>
                        ) : (
                          PD.UNKNOWN_LABEL
                        ),
                    },
                    {
                      key: "model",
                      label: "Model",
                      render: (r) => r.model ?? PD.UNKNOWN_LABEL,
                    },
                    {
                      key: "tokens",
                      label: "Prior cached → Cold prefill",
                      numeric: true,
                      render: (r) =>
                        `${formatTokens(r.prior_cached_tokens)} → ${formatTokens(r.cold_prefill_tokens)}`,
                    },
                    {
                      key: "classification",
                      label: "Classification",
                      render: (r) => r.classification || PD.UNKNOWN_LABEL,
                    },
                  ]}
                  rows={data.compaction_prefix_breaks}
                  rowKey={(r, i) => `${r.session_key ?? "brk"}-${i}`}
                  ariaLabel="Compaction prefix-break events"
                />
              ) : (
                <div style={{ fontSize: "12px", color: "var(--tb-ink-muted)" }}>
                  No compaction prefix-break events in window.
                </div>
              )}
            </section>
          </div>
        </>
      )}
    </section>
  );
}
