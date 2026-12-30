import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Capabilities, ServeEnvelope } from "./apiV1";
import { TodayView, type TodayPayload } from "./TodayView";
import { emptyScope } from "./urlState";

function makeEnvelope<T>(
  data: T,
  overrides: Partial<ServeEnvelope<T>> = {},
): ServeEnvelope<T> {
  return {
    data,
    coverage: [],
    warnings: [],
    stale: [],
    matched: 42,
    limited: false,
    sdk_limited: false,
    partial: false,
    as_of: "2026-12-08T10:15:00Z",
    profile: "personal",
    scope: {
      range: "today",
      project: [],
      model: [],
      provider: [],
      harness: [],
      tag: [],
    },
    grain: "today",
    n: 42,
    n_unit: "responses",
    rate_card_version: "rc-2026-12",
    subscription_model_version: "sub-2026-12",
    tag_scope: [],
    ...overrides,
  };
}

const liveCapabilities: Capabilities = {
  mode: "live",
  default_profile: "personal",
  profiles: [{ name: "personal", default: true, exists: true }],
  planes: {
    activity: { enabled: true },
    ledger: { enabled: true },
    quota: { enabled: true },
    analytics: { enabled: true },
  },
  freshness: { as_of: "2026-12-08T10:15:00Z" },
};

function makeTodayPayload(): TodayPayload {
  return {
    summary: {
      billed_usd: 12.5,
      last_hour_usd: 2.1,
      metered_usd: 10.5,
      copilot_usd: 2.0,
      plan_weekly_pct: 34.2,
      plan_list_usd: 18.0,
      responses: 120,
      unpriced_responses: 0,
      plan_unpriced_responses: 0,
      active_agents: 3,
      mode: "live",
      ledger_generation: 7,
      generation_settled: true,
    },
    projects: {
      rows: [
        {
          project: "tokenbadger",
          today_usd: 8.5,
          last_hour_usd: 1.5,
          share_pct: 68.0,
          weekly_pct: 22.5,
          plan_list_usd: 12.0,
          responses: 80,
          unpriced_responses: 0,
          hourly_usd: [1, 2, 3, 2.5],
          hourly_weekly_pct: [5, 7, 6, 4.5],
        },
        {
          project: "bright-fox",
          today_usd: 4.0,
          last_hour_usd: 0.6,
          share_pct: 32.0,
          weekly_pct: 11.7,
          plan_list_usd: 6.0,
          responses: 40,
          unpriced_responses: 0,
          hourly_usd: [0.5, 1.5, 1, 1],
          hourly_weekly_pct: [2, 3, 4, 2.7],
        },
      ],
      folded_count: 2,
      more: {
        project: "2 more",
        today_usd: 0.4,
        last_hour_usd: 0.0,
        share_pct: 1.0,
        weekly_pct: 0.5,
        plan_list_usd: 0.2,
        responses: 4,
        unpriced_responses: 0,
        hourly_usd: [],
        hourly_weekly_pct: [],
      },
      total: {
        project: "TOTAL",
        today_usd: 12.5,
        last_hour_usd: 2.1,
        share_pct: 100,
        weekly_pct: 34.2,
        plan_list_usd: 18.0,
        responses: 120,
        unpriced_responses: 0,
        hourly_usd: [],
        hourly_weekly_pct: [],
      },
    },
    billed_models: [
      {
        model: "claude-sonnet-4-6",
        channel: "metered",
        today_usd: 10.5,
        last_hour_usd: 1.8,
        share_pct: 84.0,
        responses: 90,
        unpriced_responses: 0,
        hourly_usd: [2, 3, 3.5, 2],
      },
    ],
    plan_models: [
      {
        model: "claude-opus-4-6",
        weekly_pct: 34.2,
        last_hour_weekly_pct: 4.1,
        last_five_hours_pct: 12.0,
        plan_list_usd: 18.0,
        share_pct: 100.0,
        responses: 30,
        plan_unpriced_responses: 0,
        unweighted_responses: 0,
        hourly_weekly_pct: [8, 10, 9, 7.2],
      },
    ],
    brief: {
      events: [
        {
          type: "spend_spike",
          key: "ev-1",
          time: "2026-12-08T09:45:00Z",
          source: "ledger",
          text: "Spend 2.4x trailing median in tokenbadger",
          link: "#/sessions/sess-99",
          session_key: "sess-99",
        },
      ],
      events_omitted: [],
      peak_concurrency: {
        peak: 5,
        at: "2026-12-08T09:30:00Z",
        source: "session_intervals",
        bins: [1, 3, 5, 2],
      },
    },
    quota: [
      {
        provider: "claude",
        account_label: "personal",
        status: "ok",
        observed_at: "2026-12-08T10:14:00Z",
        windows: [
          {
            id: "five_hour",
            utilization_percent: 42.0,
            resets_at: new Date(Date.now() + 90 * 60_000).toISOString(),
          },
          {
            id: "seven_day",
            utilization_percent: 18.5,
          },
        ],
      },
    ],
  };
}

function jsonResponse(value: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => value,
  } as Response;
}

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => jsonResponse(makeEnvelope(makeTodayPayload()))),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("TodayView", () => {
  it("renders KPI strip with NumberExplain breakdown, inline quota bars, side-by-side tables, and Brief events + peak concurrency", async () => {
    const onSelectProject = vi.fn();
    const onNavigate = vi.fn();

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={onSelectProject}
        onNavigate={onNavigate}
      />,
    );

    // KPI strip & NumberExplain blended actual/shadow breakdown
    const kpiStrip = await screen.findByRole("region", {
      name: "Today KPI summary",
    });
    expect(within(kpiStrip).getByText("$30.50")).toBeInTheDocument();
    expect(within(kpiStrip).getByText("34.2%")).toBeInTheDocument();

    fireEvent.click(within(kpiStrip).getByRole("button", { name: "$30.50" }));
    const dialog = screen.getByRole("dialog", { name: "Number explanation" });
    expect(dialog).toHaveTextContent("Actual billed $12.50 + Plan shadow $18.00");
    expect(dialog).toHaveTextContent("rate card: rc-2026-12");
    expect(dialog).toHaveTextContent("plan model: sub-2026-12");

    // Inline observed quota strip
    const quotaStrip = screen.getByRole("region", {
      name: "Observed quota strip",
    });
    expect(within(quotaStrip).getByText("claude · personal")).toBeInTheDocument();
    expect(within(quotaStrip).getByText(/42\.0%/)).toBeInTheDocument();
    expect(within(quotaStrip).getByText(/18\.5%/)).toBeInTheDocument();

    // Side-by-side By project and Billed & plan by model tables
    const projectSection = screen.getByRole("region", { name: "By project" });
    expect(
      within(projectSection).getByText("tokenbadger"),
    ).toBeInTheDocument();
    expect(within(projectSection).getByText("2 more")).toBeInTheDocument();
    expect(within(projectSection).getByText("TOTAL")).toBeInTheDocument();
    expect(
      within(projectSection).getByRole("img", {
        name: "tokenbadger hourly trend",
      }),
    ).toBeInTheDocument();
    expect(
      within(projectSection).getByRole("img", {
        name: "tokenbadger 68.0% share",
      }),
    ).toBeInTheDocument();

    // Clicking a project row sets global project scope
    fireEvent.click(within(projectSection).getByText("tokenbadger"));
    expect(onSelectProject).toHaveBeenCalledWith("tokenbadger");

    const modelSection = screen.getByRole("region", {
      name: "Billed and plan by model",
    });
    expect(
      within(modelSection).getByText("claude-sonnet-4-6"),
    ).toBeInTheDocument();
    expect(
      within(modelSection).getByText("claude-opus-4-6"),
    ).toBeInTheDocument();
    expect(within(modelSection).getByText("metered")).toBeInTheDocument();
    expect(within(modelSection).getByText("subscription")).toBeInTheDocument();

    // Brief recent events + clickable peak concurrency card
    expect(
      screen.getByText("Spend 2.4x trailing median in tokenbadger"),
    ).toBeInTheDocument();
    fireEvent.click(
      screen.getByRole("button", { name: /5 agents at/i }),
    );
    expect(onNavigate).toHaveBeenCalledWith(
      { page: "sessions", key: "" },
      { at: "2026-12-08T09:30:00Z" },
    );
  });

  it("renders honest empty state and Nothing unusual in this window for empty windows", async () => {
    const emptyPayload: TodayPayload = {
      summary: {
        billed_usd: 0,
        last_hour_usd: 0,
        metered_usd: 0,
        copilot_usd: 0,
        plan_weekly_pct: 0,
        plan_list_usd: 0,
        responses: 0,
        unpriced_responses: 0,
        plan_unpriced_responses: 0,
        active_agents: 0,
        mode: "offline",
        ledger_generation: 1,
        generation_settled: true,
      },
      projects: {
        rows: [],
        total: {
          project: "TOTAL",
          today_usd: 0,
          last_hour_usd: 0,
          share_pct: 0,
          weekly_pct: 0,
          plan_list_usd: 0,
          responses: 0,
          unpriced_responses: 0,
          hourly_usd: [],
          hourly_weekly_pct: [],
        },
      },
      billed_models: [],
      plan_models: [],
      brief: { events: [], events_omitted: [] },
      quota: [],
    };
    vi.mocked(fetch).mockResolvedValueOnce(
      jsonResponse(makeEnvelope(emptyPayload)),
    );

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="offline"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    expect(
      await screen.findAllByText("No activity in window."),
    ).toHaveLength(2);
    expect(
      screen.getAllByText("Nothing unusual in this window.").length,
    ).toBeGreaterThanOrEqual(1);
    expect(screen.getByText("offline")).toBeInTheDocument();
    expect(
      screen.getByText("No quota observations in snapshot."),
    ).toBeInTheDocument();
  });

  it("renders unknown for unpriced models and preserves stale data on 504 timeout", async () => {
    const unpriced = makeTodayPayload();
    unpriced.summary.billed_usd = 0;
    unpriced.summary.plan_list_usd = 0;
    unpriced.summary.unpriced_responses = 5;
    unpriced.billed_models = [
      {
        model: "mystery-model",
        channel: "metered",
        today_usd: 0,
        last_hour_usd: 0,
        share_pct: 100,
        responses: 5,
        unpriced_responses: 5,
        hourly_usd: [5],
      },
    ];

    let callCount = 0;
    vi.mocked(fetch).mockImplementation(async () => {
      callCount += 1;
      if (callCount === 1) return jsonResponse(makeEnvelope(unpriced));
      return jsonResponse({ error: "query-timeout" }, 504);
    });

    const { rerender } = render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    expect(
      await screen.findByText("mystery-model"),
    ).toBeInTheDocument();
    expect(screen.getAllByText("unknown").length).toBeGreaterThanOrEqual(2);

    // Trigger ledgerGeneration bump that hits 504
    rerender(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={1}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    expect(
      await screen.findByText(
        "Today query timed out (504). Showing last received snapshot.",
      ),
    ).toBeInTheDocument();
    expect(screen.getByText("mystery-model")).toBeInTheDocument();
  });

  it("handles null quota windows and null slices from Go encoding/json without crashing", async () => {
    const nullSlicesPayload = {
      ...makeTodayPayload(),
      projects: {
        rows: null as unknown as TodayPayload["projects"]["rows"],
        total: makeTodayPayload().projects.total,
      },
      billed_models: null as unknown as TodayPayload["billed_models"],
      plan_models: null as unknown as TodayPayload["plan_models"],
      brief: {
        events: null as unknown as TodayPayload["brief"]["events"],
        events_omitted: [],
        peak_concurrency: {
          peak: 2,
          at: "2026-12-08T09:00:00Z",
          source: "ledger",
          bins: null as unknown as Array<number | null>,
        },
      },
      quota: [
        {
          provider: "claude",
          account_label: "personal",
          status: "ready",
          observed_at: "2026-12-08T10:15:00Z",
          windows: null as unknown as TodayPayload["quota"][number]["windows"],
        },
      ],
    };
    vi.mocked(fetch).mockResolvedValueOnce(
      jsonResponse(makeEnvelope(nullSlicesPayload)),
    );

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    expect(await screen.findByText(/claude · personal/)).toBeInTheDocument();
    expect(screen.getByText("Nothing unusual in this window.")).toBeInTheDocument();
    expect(screen.getByText(/2 agents at/)).toBeInTheDocument();
  });

  it("renders without crashing when brief is null in a partial response", async () => {
    const partialPayload = {
      ...makeTodayPayload(),
      brief: null as unknown as TodayPayload["brief"],
    };
    vi.mocked(fetch).mockResolvedValueOnce(
      jsonResponse(makeEnvelope(partialPayload)),
    );

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    expect(await screen.findByText("Recent events")).toBeInTheDocument();
    expect(screen.getByText("Peak concurrency")).toBeInTheDocument();
    expect(
      screen.getAllByText("Nothing unusual in this window."),
    ).toHaveLength(2);
  });

  it("keeps loading state active when a superseded request aborts", async () => {
    let resolveSecond!: (res: Response) => void;
    let call = 0;
    vi.mocked(fetch).mockImplementation((_url, init) => {
      call += 1;
      if (call === 1) {
        return new Promise<Response>((_resolve, reject) => {
          init?.signal?.addEventListener("abort", () => {
            reject(new DOMException("Aborted", "AbortError"));
          });
        });
      }
      return new Promise<Response>((resolve) => {
        resolveSecond = resolve;
      });
    });

    const { rerender } = render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    rerender(
      <TodayView
        scope={{ ...emptyScope(), range: "7d" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    await Promise.resolve();
    expect(screen.getByText("Loading Today overview…")).toBeInTheDocument();

    resolveSecond(jsonResponse(makeEnvelope(makeTodayPayload())));
    expect(
      await screen.findByRole("region", { name: "Today KPI summary" }),
    ).toBeInTheDocument();
  });

  it("sorts unknown billed and plan models to the bottom on ascending sort", async () => {
    const payload = makeTodayPayload();
    payload.billed_models = [
      {
        model: "unknown-billed",
        channel: "metered",
        today_usd: 0,
        last_hour_usd: 0,
        share_pct: 10,
        responses: 2,
        unpriced_responses: 2,
        hourly_usd: [0],
      },
      {
        model: "cheap-billed",
        channel: "metered",
        today_usd: 1.5,
        last_hour_usd: 0.5,
        share_pct: 30,
        responses: 4,
        unpriced_responses: 0,
        hourly_usd: [1.5],
      },
    ];
    payload.plan_models = [
      {
        model: "unknown-plan",
        weekly_pct: 0,
        last_five_hours_pct: 0,
        last_hour_weekly_pct: 0,
        plan_list_usd: 0,
        share_pct: 20,
        responses: 3,
        plan_unpriced_responses: 3,
        unweighted_responses: 0,
        hourly_weekly_pct: [0],
      },
    ];
    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(makeEnvelope(payload)));

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={vi.fn()}
      />,
    );

    const byModel = await screen.findByRole("region", {
      name: "Billed and plan by model",
    });
    fireEvent.click(within(byModel).getByRole("button", { name: /Today/ }));
    const rows = within(byModel).getAllByRole("row");
    expect(rows[1]).toHaveTextContent("cheap-billed");
  });

  it("passes ?at= on peak concurrency drill, honors BriefEvent.link, and discloses events_omitted", async () => {
    const payload = makeTodayPayload();
    payload.brief = {
      events: [
        {
          type: "cache_drop",
          key: "window",
          time: "2026-12-08T10:15:00Z",
          source: "window_rollup",
          text: "Cache hit rate dropped 12 pts.",
          link: "#/cache?range=today",
        },
      ],
      events_omitted: [
        { type: "quota_oscillation", reason: "insufficient_samples" },
      ],
      peak_concurrency: {
        peak: 4,
        at: "2026-12-08T10:30:00Z",
        source: "ledger",
        bins: [1, 2, 4, 2],
      },
    };
    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(makeEnvelope(payload)));
    const onNavigate = vi.fn();

    render(
      <TodayView
        scope={{ ...emptyScope(), range: "today" }}
        mode="live"
        capabilities={liveCapabilities}
        ledgerGeneration={0}
        onSelectProject={vi.fn()}
        onNavigate={onNavigate}
      />,
    );

    const link = await screen.findByRole("link", {
      name: "Cache hit rate dropped 12 pts.",
    });
    expect(link).toHaveAttribute("href", "#/cache?range=today");
    expect(
      screen.getByText(/Omitted: quota_oscillation \(insufficient_samples\)/),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /4 agents at/ }));
    expect(onNavigate).toHaveBeenCalledWith(
      { page: "sessions", key: "" },
      { at: "2026-12-08T10:30:00Z" },
    );
  });
});
