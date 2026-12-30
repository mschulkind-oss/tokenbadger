import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ModelsView } from "./ModelsView";
import { emptyScope } from "./urlState";

function mockEnvelope(data: unknown, grain = "sdk") {
  return {
    data,
    coverage: [],
    warnings: [],
    stale: [],
    matched: 2,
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
    grain,
    n: 2,
    n_unit: "rows",
    rate_card_version: "2026-12-01",
    subscription_model_version: "sub-v1",
    tag_scope: [],
  };
}

describe("ModelsView", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders per-grain tok/s p50/p90 without pooling grains, stacked share trend, and counterfactual reprice with 'unknown' for missing rates", async () => {
    const modelsPayload = {
      window: { since: "2026-12-07T12:00:00Z", as_of: "2026-12-08T12:00:00Z" },
      bucket_width: "1h",
      mix: {
        bucket_width: "1h",
        share_top_n: 8,
        buckets: [
          {
            start: "2026-12-08T10:00:00Z",
            end: "2026-12-08T11:00:00Z",
            width: "1h",
            tokens: 15000,
            cost: 1.5,
            sessions: 2,
          },
        ],
        series: [
          {
            family: "claude-sonnet-4-5",
            other: false,
            points: [
              {
                start: "2026-12-08T10:00:00Z",
                tokens: 15000,
                cost: 1.5,
                sessions: 2,
                token_share_pct: 100,
                cost_share_pct: 100,
                session_share_pct: 100,
              },
            ],
          },
        ],
        empty: false,
      },
      ledger: [
        {
          family: "claude-sonnet-4-5",
          tokens: 15000,
          cost: 1.5,
          sessions: 2,
          rows: 5,
          tokens_pct: 100,
          cost_pct: 100,
          sessions_pct: 100,
          effective: { per_mtok: 12.5 },
          speed: {
            family: "claude-sonnet-4-5",
            grain: "sdk",
            p50: 42.3,
            p90: 68.1,
            n: 5,
            insufficient_n: false,
          },
          sparkline: [0.1, 0.2, 0.15],
        },
        {
          family: "unpriced-model",
          tokens: 2000,
          cost: null,
          sessions: 1,
          rows: 1,
          tokens_pct: 10,
          cost_pct: null,
          sessions_pct: 20,
          effective: { per_mtok: null, null_reason: "rate_unknown" },
          speed: {
            family: "unpriced-model",
            grain: "tokstats",
            p50: null,
            p90: null,
            n: 1,
            insufficient_n: true,
          },
          sparkline: [],
        },
      ],
      endpoint_health: {
        grain: "sdk",
        rows: [
          {
            model_family: "claude-sonnet-4-5",
            provider: "anthropic",
            grain: "sdk",
            n: 5,
            uptime_pct: 99.5,
            queue_stall_count: 0,
            ttft_p50_ms: 420,
            ttft_p90_ms: 890,
            decode_ratio: 1.0,
            decode_degraded: false,
            insufficient_n: false,
          },
        ],
      },
      waste: { sense: "shadow", floor_tokens: 1000, rows: [] },
      providers: {
        rows: [
          {
            provider: "streamlake",
            generations: 12,
            tokens: 15000,
            generation_share_pct: 75,
            token_share_pct: 88.2,
            effective: { per_mtok: 12.5 },
            cost_consequence_usd: 0.45,
            floor_requests: 4,
            adherence_rate: 0.75,
          },
          {
            provider: "kilo",
            generations: 4,
            tokens: 2000,
            generation_share_pct: 25,
            token_share_pct: 11.8,
            effective: { per_mtok: null, null_reason: "rate_unknown" },
            cost_consequence_usd: null,
            null_reason: "rate_unknown",
            floor_requests: 0,
            adherence_rate: null,
          },
        ],
        generations: 16,
        tokens: 17000,
        precision: "day",
        newest_generation_day: "2026-12-08",
        caveat: "Day-precision provider attribution.",
        floor_requests: 4,
        adherent: 3,
        adherence_rate: 0.75,
        adherence_text: "75.0% (3/4)",
        upstream: true,
      },
      counterfactuals: {
        baseline_card: "2026-12-01",
        parity_cache_hit_rate: 0.8,
        parity_basis: "observed",
        candidates: [
          {
            card_version: "streamlake-floor@2026-10-21",
            route: "streamlake-floor",
            provider: "streamlake",
            total_cost_usd: 1.35,
            active_cost_usd: 1.2,
            cache_cost_usd: 0.15,
            blended_per_m_usd: 9.5,
            savings_usd: 0.15,
          },
          {
            card_version: "custom-incomplete@2026-11-01",
            route: "custom-incomplete",
            total_cost_usd: null,
            active_cost_usd: null,
            cache_cost_usd: null,
            blended_per_m_usd: null,
            savings_usd: null,
            unpriced_fields: ["cache_read_per_m"],
            null_reason: "rate_unknown",
          },
        ],
      },
      window_cost: { blended_usd: 1.5, actual_usd: 1.5, shadow_usd: 0 },
      known_cost: 1.5,
      cost_unknown_models: ["unpriced-model"],
      empty: false,
    };

    const fetchMock = vi.fn().mockImplementation((url: string) => {
      if (url.includes("/api/v1/costs/price")) {
        return Promise.resolve(
          new Response(
            JSON.stringify(
              mockEnvelope({
                totals: {
                  cost: {
                    blended_usd: null,
                    actual_usd: 1.1,
                    shadow_usd: 0.4,
                  },
                  rows: 6,
                  cost_unknown_n: 1,
                  cost_unknown_models: ["unpriced-model"],
                  regime_unknown_n: 0,
                  matched: 6,
                  grain: "sdk",
                },
                explain: {
                  rate_card_version: "2026-10-01",
                },
              }),
            ),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
        );
      }
      return Promise.resolve(
        new Response(JSON.stringify(mockEnvelope(modelsPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      );
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<ModelsView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("claude-sonnet-4-5")).toBeInTheDocument();
    });

    // Per-grain tok/s p50/p90 without pooling
    expect(
      screen.getByText(/\[sdk\] 42\.3 tok\/s \/ 68\.1 tok\/s \(n=5\)/),
    ).toBeInTheDocument();
    expect(screen.getByText(/\[tokstats\] unknown \(n=1\)/)).toBeInTheDocument();

    // Per-model ledger Eff. $/Mtok reads effective.per_mtok (12.5 -> $12.50) and renders unknown when null
    expect(screen.getAllByText("$12.50").length).toBeGreaterThanOrEqual(1);

    // ECharts stacked share trend + Abs/% toggle
    expect(
      screen.getByLabelText("Model mix stacked share trend"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Abs" }));
    expect(screen.getByRole("button", { name: "Abs" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );

    // Provider choice panel rendered alongside Endpoint health
    expect(screen.getByLabelText("Provider choice")).toBeInTheDocument();
    expect(screen.getByText("streamlake")).toBeInTheDocument();
    expect(screen.getByText("$0.45")).toBeInTheDocument();
    expect(screen.getByText("75.0% (4 floor)")).toBeInTheDocument();
    expect(screen.getByText("kilo")).toBeInTheDocument();
    expect(screen.getByText("unknown (rate_unknown)")).toBeInTheDocument();
    expect(screen.getByLabelText("Endpoint health")).toBeInTheDocument();
    expect(
      screen.getByText("claude-sonnet-4-5 · anthropic"),
    ).toBeInTheDocument();

    // Counterfactual candidates read real CounterfactualResult fields
    expect(
      screen.getByText(/streamlake-floor \(streamlake-floor@2026-10-21\)/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/total \$1\.35 · active \$1\.20 · cache \$0\.15/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        /total unknown · active unknown · cache unknown · unpriced: cache_read_per_m \(rate_unknown\)/,
      ),
    ).toBeInTheDocument();

    // Counterfactual reprice reads real GET /api/v1/costs/price payload
    const cardInput = screen.getByLabelText("Counterfactual rate card version");
    fireEvent.change(cardInput, { target: { value: "2026-10-01" } });
    fireEvent.click(screen.getByRole("button", { name: "Reprice" }));

    await waitFor(() => {
      expect(
        screen.getByText(/blended unknown · actual \$1\.10 · shadow \$0\.40/),
      ).toBeInTheDocument();
      expect(screen.getByText(/missing rates: unpriced-model/)).toBeInTheDocument();
    });
  });

  it("renders honest empty provider choice disclosure when no provider generations exist", async () => {
    const modelsPayload = {
      window: { since: "2026-12-07T12:00:00Z", as_of: "2026-12-08T12:00:00Z" },
      bucket_width: "1h",
      mix: {
        bucket_width: "1h",
        share_top_n: 8,
        buckets: [
          {
            start: "2026-12-08T10:00:00Z",
            end: "2026-12-08T11:00:00Z",
            width: "1h",
            tokens: 1000,
            cost: 0.1,
            sessions: 1,
          },
        ],
        series: [],
        empty: false,
      },
      ledger: [],
      endpoint_health: { grain: "sdk", rows: [] },
      waste: { sense: "shadow", floor_tokens: 1000, rows: [] },
      providers: {
        rows: [],
        generations: 0,
        adherence_text: "n/a",
        upstream: false,
        omitted: "generations_log_unreadable",
      },
      window_cost: { blended_usd: 0.1, actual_usd: 0.1, shadow_usd: 0 },
      known_cost: 0.1,
      cost_unknown_models: [],
      empty: false,
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(modelsPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(<ModelsView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("Provider choice")).toBeInTheDocument();
    });
    expect(
      screen.getByText(
        "No provider generations in window (generations_log_unreadable).",
      ),
    ).toBeInTheDocument();
  });

  it("clears counterfactual reprice result on scope change and keeps submitted card label", async () => {
    const repriceFetch = vi.fn().mockImplementation((url: string) => {
      if (url.includes("/api/v1/costs/price")) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              ...mockEnvelope({
                totals: {
                  cost: { blended_usd: 2.5, actual_usd: 2.0, shadow_usd: 0.5 },
                },
              }),
              rate_card_version: "",
            }),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
        );
      }
      return Promise.resolve(
        new Response(
          JSON.stringify(
            mockEnvelope({
              mix: {
                dimension: "family",
                families: [],
                buckets: [],
                series: [],
                empty: false,
              },
              ledger: [],
              endpoint_health: { grain: "sdk", rows: [] },
              waste: { sense: "shadow", floor_tokens: 1000, rows: [] },
              providers: {
                rows: [],
                generations: 0,
                adherence_text: "n/a",
                upstream: false,
              },
              window_cost: { blended_usd: 1, actual_usd: 1, shadow_usd: 0 },
              known_cost: 1,
              cost_unknown_models: [],
              empty: false,
            }),
          ),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      );
    });
    vi.stubGlobal("fetch", repriceFetch);

    const { rerender } = render(<ModelsView scope={emptyScope()} />);
    const input = await screen.findByLabelText(
      "Counterfactual rate card version",
    );
    fireEvent.change(input, { target: { value: "card-v1" } });
    fireEvent.click(screen.getByRole("button", { name: "Reprice" }));

    expect(await screen.findByText(/Card card-v1:/)).toBeInTheDocument();
    fireEvent.change(input, { target: { value: "card-draft" } });
    expect(screen.getByText(/Card card-v1:/)).toBeInTheDocument();

    rerender(<ModelsView scope={{ ...emptyScope(), range: "7d" }} />);
    expect(screen.queryByText(/Card card-v1:/)).not.toBeInTheDocument();
  });

  it("initializes grain and panel from window.location.hash query parameters", async () => {
    window.location.hash = "#/models?grain=sdk&panel=providers";
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify(
          mockEnvelope({
            mix: {
              dimension: "family",
              families: [],
              buckets: [],
              series: [],
              empty: false,
            },
            ledger: [],
            endpoint_health: { grain: "sdk", rows: [] },
            waste: { sense: "shadow", floor_tokens: 1000, rows: [] },
            providers: {
              rows: [],
              generations: 0,
              adherence_text: "n/a",
              upstream: false,
            },
            window_cost: { blended_usd: 1, actual_usd: 1, shadow_usd: 0 },
            known_cost: 1,
            cost_unknown_models: [],
            empty: false,
          }),
        ),
        { status: 200, headers: { "Content-Type": "application/json" } },
      ),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<ModelsView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("Provider choice")).toBeInTheDocument();
    });

    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining("grain=sdk"),
      expect.anything(),
    );
    expect(
      (screen.getByLabelText("Timing grain") as HTMLSelectElement).value,
    ).toBe("sdk");
    expect(
      document.getElementById("models-panel-providers")?.getAttribute("data-active-panel"),
    ).toBe("true");
    window.location.hash = "";
  });
});
