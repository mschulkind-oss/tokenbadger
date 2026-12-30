import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const { setOptionMock } = vi.hoisted(() => ({
  setOptionMock: vi.fn(),
}));

vi.mock("echarts/core", () => ({
  use: vi.fn(),
  init: vi.fn(() => ({
    setOption: setOptionMock,
    resize: vi.fn(),
    dispose: vi.fn(),
  })),
}));

import { CacheView } from "./CacheView";
import { emptyScope } from "./urlState";

function mockEnvelope(data: unknown) {
  return {
    data,
    coverage: [],
    warnings: [],
    stale: [],
    matched: 3,
    limited: false,
    sdk_limited: false,
    partial: false,
    as_of: "2026-12-08T12:00:00Z",
    profile: "default",
    scope: {
      range: "24h",
      project: [],
      model: [],
      provider: [],
      harness: [],
      tag: [],
    },
    grain: "transcript",
    n: 3,
    n_unit: "rows",
    rate_card_version: "2026-12-01",
    subscription_model_version: "sub-v1",
    tag_scope: [],
  };
}

describe("CacheView", () => {
  afterEach(() => {
    cleanup();
    setOptionMock.mockReset();
    vi.restoreAllMocks();
  });

  it("renders hit-rate trend with tag bands, total-vs-uncached split, and separates provider flapping from compaction prefix-break events", async () => {
    const cachePayload = {
      window: {
        pct: 78.4,
        cached: 78400,
        input: 21600,
        denominator: "cached/(input+cached)",
        units: 12,
        units_unavailable: 0,
      },
      buckets: [
        {
          start: "2026-12-08T10:00:00Z",
          end: "2026-12-08T11:00:00Z",
          hit_rate_pct: 80.0,
          cached_input_tokens: 40000,
          uncached_input_tokens: 10000,
        },
        {
          start: "2026-12-08T11:00:00Z",
          end: "2026-12-08T12:00:00Z",
          hit_rate_pct: 76.8,
          cached_input_tokens: 38400,
          uncached_input_tokens: 11600,
        },
      ],
      bands: [
        {
          slug: "pinned-v1",
          label: "Pinned v1",
          since: "2026-12-08T10:00:00Z",
          until: "2026-12-08T12:00:00Z",
        },
      ],
      savings: {
        savings_actual_usd: 1.42,
        savings_shadow_usd: null,
        shadow_null_reason: "capacity_model_has_no_cache_rate",
        rate_card_version: "2026-12-01",
        cached_tokens: 78400,
        excluded_models: [],
        caption: "savings caption",
      },
      flapping: {
        sessions_total: 10,
        sessions_multi_provider: 2,
        multi_ratio_pct: 20.0,
        switches_lower_bound: 3,
        switches_per_session: 0.3,
        switches_label: "lower bound — generations log is day-precision",
        first_seen: [],
        cold_heavy: {
          rows: [
            {
              key: "0123456789abcdef01234567",
              project: "alpha",
              provider: "anthropic",
              providers: ["anthropic", "bedrock"],
              start: "2026-12-08T10:00:00Z",
              hit_rate_pct: 12.5,
              cached_input_tokens: 1000,
              uncached_input_tokens: 7000,
              output_tokens: 2000,
            },
          ],
          floor_tokens: 1000,
        },
        failover_traps: [],
        candidates_note: "Correlation candidates — not causal.",
      },
      compaction_prefix_breaks: [
        {
          time: "2026-12-08T11:15:00Z",
          session_key: "fedcba9876543210fedcba98",
          provider: "anthropic",
          model: "claude-sonnet-4-5",
          grain: "transcript",
          classification: "architectural_prefix_break",
          prior_cached_tokens: 120000,
          cold_prefill_tokens: 18000,
        },
      ],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(cachePayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("78.4%")).toBeInTheDocument();
    });

    expect(
      screen.getByLabelText("Cache hit-rate trend with tag bands"),
    ).toBeInTheDocument();
    expect(
      screen.getByLabelText("Total vs uncached input token split"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Provider flapping" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Compaction prefix-break events" }),
    ).toBeInTheDocument();
    expect(screen.getByText("0123456789abcdef01234567")).toBeInTheDocument();
    expect(screen.getByText("fedcba9876543210fedcba98")).toBeInTheDocument();
    expect(
      screen.getByText("architectural_prefix_break"),
    ).toBeInTheDocument();
    expect(screen.getByText("120.0k → 18.0k")).toBeInTheDocument();
  });

  it("renders unblended per-tag hit rates using rate.pct and multi_tag_scope null_reason", async () => {
    const multiTagPayload = {
      window: {
        pct: null,
        denominator: "cached/(input+cached)",
        units: 10,
        units_unavailable: 0,
        null_reason: "multi_tag_scope",
      },
      per_tag: [
        {
          slug: "pinned-v1",
          label: "Pinned v1",
          rate: {
            pct: 84.2,
            cached: 42100,
            input: 7900,
            denominator: "cached/(input+cached)",
            units: 5,
            units_unavailable: 0,
          },
        },
        {
          slug: "canary-v2",
          label: "Canary v2",
          rate: {
            pct: 61.5,
            cached: 30750,
            input: 19250,
            denominator: "cached/(input+cached)",
            units: 5,
            units_unavailable: 0,
          },
        },
      ],
      buckets: [],
      bands: [],
      savings: {
        savings_actual_usd: null,
        savings_shadow_usd: null,
        actual_null_reason: "no_metered_rows_with_known_cache",
        shadow_null_reason: "capacity_model_has_no_cache_rate",
        rate_card_version: "2026-12-01",
        cached_tokens: 0,
        excluded_models: [],
        caption: "savings caption",
      },
      flapping: {
        sessions_total: 4,
        sessions_multi_provider: 0,
        multi_ratio_pct: 0,
        switches_lower_bound: 0,
        switches_per_session: 0,
        switches_label: "lower bound — generations log is day-precision",
        first_seen: [],
        cold_heavy: { rows: [], floor_tokens: 1000 },
        failover_traps: [],
        candidates_note: "Correlation candidates — not causal.",
      },
      compaction_prefix_breaks: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(multiTagPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={{ ...emptyScope(), tag: ["pinned-v1", "canary-v2"] }} />);

    await waitFor(() => {
      expect(screen.getByText("multi_tag_scope")).toBeInTheDocument();
    });

    expect(
      screen.getByText(/Pinned v1: 84\.2% · Canary v2: 61\.5%/),
    ).toBeInTheDocument();
  });

  it("renders No activity in window with provenance line intact when empty is true", async () => {
    const emptyPayload = {
      empty: true,
      window: {
        pct: null,
        denominator: "cached/(input+cached)",
        units: 0,
        units_unavailable: 0,
        null_reason: "no_units_with_token_fields",
      },
      buckets: [],
      bands: [],
      savings: {
        savings_actual_usd: null,
        savings_shadow_usd: null,
        actual_null_reason: "no_metered_rows_with_known_cache",
        shadow_null_reason: "no_metered_rows_with_known_cache",
        rate_card_version: "2026-12-01",
        cached_tokens: 0,
        excluded_models: [],
        caption: "savings caption",
      },
      flapping: {
        sessions_total: 0,
        sessions_multi_provider: 0,
        multi_ratio_pct: null,
        null_reason: "no_sessions",
        switches_lower_bound: 0,
        switches_per_session: null,
        switches_label: "lower bound — generations log is day-precision",
        first_seen: [],
        cold_heavy: { rows: [], floor_tokens: 1000 },
        failover_traps: [],
        candidates_note: "Correlation candidates — not causal.",
      },
      compaction_prefix_breaks: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(emptyPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("No activity in window.")).toBeInTheDocument();
    });

    expect(screen.getByText(/24h/)).toBeInTheDocument();
    expect(screen.queryByText("Multi-provider sessions")).not.toBeInTheDocument();
    expect(screen.queryByText(/Switches \(lower bound\)/)).not.toBeInTheDocument();
  });

  it("renders without crashing when flapping is null or omitted in a partial response", async () => {
    const partialPayload = {
      window: {
        pct: 50.0,
        cached: 1000,
        input: 1000,
        denominator: "cached/(input+cached)",
        units: 1,
        units_unavailable: 0,
      },
      buckets: [
        {
          start: "2026-12-08T10:00:00Z",
          end: "2026-12-08T11:00:00Z",
          hit_rate_pct: 50.0,
          cached_input_tokens: 1000,
          uncached_input_tokens: 1000,
        },
      ],
      bands: [],
      savings: {
        savings_actual_usd: 0.1,
        savings_shadow_usd: null,
        rate_card_version: "2026-12-01",
        cached_tokens: 1000,
        excluded_models: [],
        caption: "savings caption",
      },
      flapping: null,
      compaction_prefix_breaks: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(partialPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={emptyScope()} />);

    expect(
      await screen.findByText("Provider flapping data unavailable."),
    ).toBeInTheDocument();
  });

  it("compares tag-band timestamps numerically across mixed timezone offsets", async () => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(
      {} as RenderingContext,
    );
    const mixedTzPayload = {
      window: {
        pct: 80,
        denominator: "cached/(input+cached)",
        units: 2,
        units_unavailable: 0,
      },
      per_tag: [],
      buckets: [
        {
          start: "2026-12-08T14:00:00Z",
          end: "2026-12-08T15:00:00Z",
          width: "1h",
          hit_rate_pct: 80,
          total_input: 1000,
          uncached_input: 200,
        },
      ],
      bands: [
        {
          slug: "tz-band",
          label: "TZ Band",
          since: "2026-12-08T10:00:00-04:00",
          until: "2026-12-08T11:00:00-04:00",
        },
      ],
      savings: {
        savings_actual_usd: 1,
        savings_shadow_usd: 0,
        rate_card_version: "2026-12-01",
        cached_tokens: 800,
        excluded_models: [],
        caption: "savings",
      },
      flapping: {
        sessions_total: 1,
        sessions_multi_provider: 0,
        multi_ratio_pct: 0,
        switches_lower_bound: 0,
        switches_per_session: 0,
        switches_label: "lower bound",
        first_seen: [],
        cold_heavy: { rows: [], floor_tokens: 1000 },
        failover_traps: [],
        candidates_note: "note",
      },
      compaction_prefix_breaks: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(mixedTzPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={emptyScope()} />);
    expect(
      await screen.findByLabelText("Cache hit-rate trend with tag bands"),
    ).toBeInTheDocument();

    const trendOption = setOptionMock.mock.calls
      .map((call) => call[0] as { series?: Array<{ markArea?: { data?: unknown[] } }> })
      .find((opt) => Array.isArray(opt.series) && opt.series[0]?.markArea);
    expect(trendOption?.series?.[0]?.markArea?.data).toEqual([
      [
        { name: "TZ Band", xAxis: "2026-12-08T14:00" },
        { xAxis: "2026-12-08T14:00" },
      ],
    ]);
  });

  it("renders excluded_models, switches_caveat, first_seen, and failover_traps", async () => {
    const diagPayload = {
      window: {
        pct: 60.0,
        cached: 6000,
        input: 10000,
        denominator: "input_plus_cache_read",
      },
      per_tag: [],
      buckets: [],
      bands: [],
      savings: {
        savings_actual_usd: 1.5,
        savings_shadow_usd: 1.5,
        rate_card_version: "2026-12-01",
        cached_tokens: 6000,
        excluded_models: ["local-test-model"],
        caption: "saved",
      },
      flapping: {
        sessions_total: 4,
        sessions_multi_provider: 2,
        multi_ratio_pct: 50.0,
        switches_lower_bound: 3,
        switches_per_session: 0.75,
        switches_label: "lower bound",
        switches_caveat: "Sticky routing may hide upstream failovers.",
        first_seen: [
          {
            provider: "openrouter",
            model: "claude-sonnet-4-5",
            day: "2026-12-08",
          },
        ],
        cold_heavy: { rows: [], floor_tokens: 50000 },
        failover_traps: [
          {
            time: "2026-12-08T11:00:00Z",
            session_key: "sess-trap-1",
            provider_from: "anthropic",
            provider_to: "bedrock",
            reason: "rate_limit",
          },
        ],
        candidates_note: "Detected across 2 sessions.",
      },
      compaction_prefix_breaks: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(diagPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<CacheView scope={emptyScope()} />);

    expect(
      await screen.findByText(/local-test-model/),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Sticky routing may hide upstream failovers."),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/openrouter \(claude-sonnet-4-5, 2026-12-08\)/),
    ).toBeInTheDocument();
    expect(screen.getByText("sess-trap-1")).toBeInTheDocument();
    expect(screen.getByText("anthropic → bedrock")).toBeInTheDocument();
    expect(screen.getByText("rate_limit")).toBeInTheDocument();
  });
});
