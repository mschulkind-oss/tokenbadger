import { StrictMode } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { Capabilities } from "./apiV1";
import { saveScroll } from "./scrollRestore";
import type { ActivitySnapshot } from "./types";

const snapshotFixture: ActivitySnapshot = {
  version: 1,
  generatedAt: "2026-10-09T05:01:00Z",
  mode: "live",
  workspaces: [
    {
      id: "workspace-one",
      path: "/work/bright-fox",
      name: "bright-fox",
      sources: [
        {
          id: "producer-a",
          harness: "pi",
          sessionId: "session-01",
          observedAt: "2026-10-09T05:00:55Z",
          sequence: 4,
          freshness: "fresh",
          capabilities: {
            children: "partial",
            tasks: "complete",
            attention: "partial",
            heartbeat: true,
          },
          omitted: 2,
          items: [
            {
              id: "main",
              parentId: null,
              kind: "session",
              name: "Main session",
              state: "idle",
              attention: "none",
              updatedAt: "2026-10-09T05:00:54Z",
            },
            {
              id: "worker",
              parentId: "main",
              kind: "agent",
              name: "Feature worker",
              state: "running",
              attention: "none",
              model: "sonnet",
              updatedAt: "2026-10-09T05:00:50Z",
            },
            {
              id: "approval",
              parentId: "worker",
              kind: "task",
              name: "Waiting for review",
              state: "paused",
              attention: "user",
              tool: "review",
              updatedAt: "2026-10-09T05:00:49Z",
            },
            {
              id: "failed",
              parentId: "main",
              kind: "task",
              name: "Old failed job",
              state: "failed",
              attention: "error",
              updatedAt: "2026-10-09T04:59:00Z",
            },
          ],
        },
      ],
    },
  ],
  diagnostics: [],
};

const liveCapabilities: Capabilities = {
  mode: "live",
  default_profile: "personal",
  profiles: [
    { name: "personal", default: true, exists: true },
    { name: "work", default: false, exists: true },
  ],
  planes: {
    activity: { enabled: true },
    ledger: { enabled: true },
    quota: { enabled: true },
    analytics: { enabled: true },
  },
  freshness: {
    as_of: "2026-12-08T10:15:00Z",
  },
};

const offlineCapabilities: Capabilities = {
  mode: "offline",
  default_profile: "default",
  profiles: [{ name: "default", default: true, exists: true }],
  planes: {
    activity: { enabled: false, unavailable: "offline" },
    ledger: { enabled: true },
    quota: { enabled: true },
    analytics: { enabled: true },
  },
  freshness: {
    as_of: "2026-12-08T09:00:00Z",
  },
};

function envelope(data: unknown, partial = false) {
  return {
    data,
    coverage: [],
    warnings: [],
    stale: [],
    matched: 1,
    limited: false,
    sdk_limited: false,
    partial,
    as_of: "2026-12-08T10:15:00Z",
    profile: "personal",
    scope: {
      range: "24h",
      project: [],
      model: [],
      provider: [],
      harness: [],
      tag: [],
    },
    grain: "live",
    n: 1,
    n_unit: "items",
    rate_card_version: "",
    subscription_model_version: "",
    tag_scope: [],
  };
}

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  closed = false;
  private listeners = new Map<
    string,
    Array<(event: Event | MessageEvent<string>) => void>
  >();

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(
    type: string,
    listener: (event: Event | MessageEvent<string>) => void,
  ) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }

  close() {
    this.closed = true;
  }

  emit(type: string, data?: string) {
    const event =
      data === undefined ? new Event(type) : new MessageEvent(type, { data });
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }
}

function jsonResponse(value: unknown, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => value,
  } as Response;
}

const todayFixture = {
  summary: {
    billed_usd: 4.5,
    last_hour_usd: 1.2,
    metered_usd: 4.5,
    copilot_usd: 0,
    plan_weekly_pct: 12.0,
    plan_list_usd: 6.0,
    responses: 25,
    unpriced_responses: 0,
    plan_unpriced_responses: 0,
    active_agents: 2,
    mode: "live",
    ledger_generation: 3,
    generation_settled: true,
  },
  projects: {
    rows: [
      {
        project: "beta",
        today_usd: 4.5,
        last_hour_usd: 1.2,
        share_pct: 100,
        weekly_pct: 12.0,
        plan_list_usd: 6.0,
        responses: 25,
        unpriced_responses: 0,
        hourly_usd: [1, 2, 1.5],
        hourly_weekly_pct: [4, 4, 4],
      },
    ],
    total: {
      project: "TOTAL",
      today_usd: 4.5,
      last_hour_usd: 1.2,
      share_pct: 100,
      weekly_pct: 12.0,
      plan_list_usd: 6.0,
      responses: 25,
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

beforeEach(() => {
  window.location.hash = "";
  localStorage.clear();
  FakeEventSource.instances = [];
  vi.stubGlobal("EventSource", FakeEventSource);
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(liveCapabilities));
      }
      if (url.startsWith("/api/v1/activity/snapshot")) {
        return jsonResponse(envelope(snapshotFixture));
      }
      if (url.startsWith("/api/v1/today")) {
        return jsonResponse(envelope(todayFixture));
      }
      return jsonResponse(envelope({}));
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("converged global shell and capability-driven chrome", () => {
  it("renders the 7-link left rail, Profile selector, Range presets + Custom ISO, Scope chips, Freshness strip, and copyable CLI link", async () => {
    window.location.hash = "#/today?profile=personal&project=alpha&harness=pi";
    render(<App />);

    const nav = screen.getByRole("complementary", {
      name: "Primary navigation",
    });
    const links = within(nav).getAllByRole("link");
    expect(links.map((l) => l.textContent)).toEqual([
      "Today",
      "Activity",
      "Quota",
      "Projects",
      "Models",
      "Cache",
      "Coordination",
    ]);
    expect(within(nav).getByRole("link", { name: "Today" })).toHaveAttribute(
      "aria-current",
      "page",
    );

    // Profile selector populated from /api/v1/capabilities
    const header = screen.getByRole("banner", { name: "Global controls" });
    const profileSelect = await within(header).findByLabelText("Profile");
    expect(profileSelect).toHaveValue("personal");
    fireEvent.change(profileSelect, { target: { value: "work" } });
    expect(window.location.hash).toContain("profile=work");

    // Scope chips
    expect(within(header).getByText("project=alpha")).toBeInTheDocument();
    expect(within(header).getByText("harness=pi")).toBeInTheDocument();
    fireEvent.click(
      within(header).getByRole("button", { name: "Remove project alpha" }),
    );
    expect(within(header).queryByText("project=alpha")).not.toBeInTheDocument();

    // Range presets + Custom ISO inputs
    fireEvent.click(within(header).getByRole("button", { name: "7d" }));
    expect(window.location.hash).toContain("range=7d");

    fireEvent.click(within(header).getByRole("button", { name: "Custom" }));
    fireEvent.change(within(header).getByLabelText("Since (ISO)"), {
      target: { value: "2026-12-01T00:00:00Z" },
    });
    fireEvent.change(within(header).getByLabelText("As of (ISO)"), {
      target: { value: "2026-12-08T00:00:00Z" },
    });
    fireEvent.click(within(header).getByRole("button", { name: "Apply" }));
    expect(window.location.hash).toContain("range=custom");
    expect(window.location.hash).toContain("since=2026-12-01T00:00:00Z");

    // Freshness strip & CLI/JSON button
    expect(
      within(header).getByRole("status", { name: "Freshness" }),
    ).toHaveTextContent("live");
    const cliBtn = within(header).getByRole("button", {
      name: "Copy CLI JSON command",
    });
    expect(cliBtn).toHaveTextContent("tokenbadger spend today");
    expect(cliBtn).toHaveTextContent("--json");
  });

  it("skips SSE in offline mode and shows explicit offline disclosure on Activity", async () => {
    window.location.hash = "#/activity";
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(offlineCapabilities));
      }
      return jsonResponse(envelope({}));
    });

    render(<App />);
    expect(
      await screen.findByText(
        "Offline snapshot — live activity requires the daemon.",
      ),
    ).toBeInTheDocument();
    expect(FakeEventSource.instances).toHaveLength(0);
    expect(
      vi
        .mocked(fetch)
        .mock.calls.some(([input]) =>
          String(input).startsWith("/api/v1/activity/snapshot"),
        ),
    ).toBe(false);
    expect(screen.getByRole("status", { name: "Freshness" })).toHaveTextContent(
      "offline",
    );
    // Single profile hides switching chrome
    expect(screen.queryByLabelText("Profile")).not.toBeInTheDocument();
    expect(screen.getByLabelText("Active profile")).toHaveTextContent(
      "profile: default",
    );
  });

  it("redirects legacy #/* routes and restores scope + scroll offset on Back/Forward", async () => {
    window.location.hash = "#/brief?range=8h&project=alpha";
    const scrollToSpy = vi.fn();
    vi.stubGlobal("scrollTo", scrollToSpy);

    render(<App />);
    expect(
      await screen.findByText("Brief moved to Today."),
    ).toBeInTheDocument();
    expect(window.location.hash).toBe("#/today?range=8h&project=alpha");

    // Simulate Back navigation to a hash with saved scroll position
    saveScroll("#/projects?range=7d", 480);
    act(() => {
      window.location.hash = "#/projects?range=7d";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });

    await waitFor(() => {
      expect(scrollToSpy).toHaveBeenCalledWith(0, 480);
    });
    expect(
      screen.getByRole("heading", { name: /projects/i }),
    ).toBeInTheDocument();
  });

  it("preserves stale views on 504 query-timeout and offers retry", async () => {
    window.location.hash = "#/activity";
    let failActivity = false;
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(liveCapabilities));
      }
      if (url.startsWith("/api/v1/activity/snapshot")) {
        if (failActivity) {
          return jsonResponse({ error: "query-timeout" }, 504);
        }
        return jsonResponse(envelope(snapshotFixture));
      }
      return jsonResponse(envelope({}));
    });

    render(<App />);
    const sourceCard = await screen.findByRole("article");
    expect(within(sourceCard).getByText("Main session")).toBeInTheDocument();

    failActivity = true;
    const es = FakeEventSource.instances[0]!;
    act(() => es.emit("error"));
    act(() => es.emit("open"));

    expect(
      await screen.findByText(
        "Activity query timed out (504). Showing last received snapshot.",
      ),
    ).toBeInTheDocument();
    // Stale snapshot is preserved on screen
    expect(within(sourceCard).getByText("Main session")).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Freshness" })).toHaveTextContent(
      "partial",
    );
  });

  it("renders Activity hierarchy and filters by attention, search, and history", async () => {
    window.location.hash = "#/activity";
    render(<App />);

    const sourceCard = await screen.findByRole("article");
    const sourceView = within(sourceCard);
    expect(await sourceView.findByText("Main session")).toBeInTheDocument();
    expect(sourceView.getByText("Feature worker")).toBeInTheDocument();
    expect(sourceView.queryByText("Old failed job")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Errors/ }));
    fireEvent.click(screen.getByRole("button", { name: "Show history" }));
    const filteredView = within(screen.getByRole("article"));
    expect(filteredView.getByText("Old failed job")).toBeInTheDocument();
    expect(filteredView.queryByText("Feature worker")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /All activity/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "Search activity" }), {
      target: { value: "review" },
    });
    const searchedView = within(screen.getByRole("article"));
    expect(searchedView.getByText("Waiting for review")).toBeInTheDocument();

    const es = FakeEventSource.instances[0]!;
    expect(es.url).toBe("/api/v1/events");
  });

  it("waits for capabilities before fetching activity snapshot and skips when activity plane is disabled", async () => {
    window.location.hash = "#/activity";
    let resolveCaps!: (res: Response) => void;
    vi.mocked(fetch).mockImplementation((input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return new Promise<Response>((resolve) => {
          resolveCaps = resolve;
        });
      }
      return Promise.resolve(jsonResponse(envelope({})));
    });

    render(<App />);
    // While capabilities are still pending, activity snapshot must not be fetched.
    expect(
      vi
        .mocked(fetch)
        .mock.calls.some(([input]) =>
          String(input).startsWith("/api/v1/activity/snapshot"),
        ),
    ).toBe(false);

    const disabledActivityCaps: Capabilities = {
      ...liveCapabilities,
      planes: {
        ...liveCapabilities.planes,
        activity: {
          enabled: false,
          unavailable: "activity collector disabled",
        },
      },
    };
    await act(async () => {
      resolveCaps(jsonResponse(envelope(disabledActivityCaps)));
    });

    expect(
      await screen.findByText("activity collector disabled"),
    ).toBeInTheDocument();
    expect(
      vi
        .mocked(fetch)
        .mock.calls.some(([input]) =>
          String(input).startsWith("/api/v1/activity/snapshot"),
        ),
    ).toBe(false);
  });

  it("aborts in-flight activity snapshot fetch when capabilities resolve to offline", async () => {
    window.location.hash = "#/activity?profile=personal";
    let activitySignal: AbortSignal | undefined;
    vi.mocked(fetch).mockImplementation((input, init) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        if (url.includes("profile=work")) {
          return Promise.resolve(jsonResponse(envelope(offlineCapabilities)));
        }
        return Promise.resolve(jsonResponse(envelope(liveCapabilities)));
      }
      if (url.startsWith("/api/v1/activity/snapshot")) {
        activitySignal = init?.signal ?? undefined;
        return new Promise<Response>(() => {
          // Keep pending to verify abort on transition to offline
        });
      }
      return Promise.resolve(jsonResponse(envelope({})));
    });

    render(<App />);
    await waitFor(() => {
      expect(activitySignal).toBeDefined();
    });
    expect(activitySignal?.aborted).toBe(false);

    const profileSelect = await screen.findByLabelText("Profile");
    fireEvent.change(profileSelect, { target: { value: "work" } });

    await waitFor(() => {
      expect(activitySignal?.aborted).toBe(true);
    });
    expect(
      await screen.findByText(
        "Offline snapshot — live activity requires the daemon.",
      ),
    ).toBeInTheDocument();
  });

  it("renders TodayView as default landing, sets project scope on row click, and revalidates on ledger_generation SSE", async () => {
    window.location.hash = "#/today?profile=personal";
    render(<App />);

    const projectTable = await screen.findByRole("region", {
      name: "By project",
    });
    const betaCell = await within(projectTable).findByText("beta");
    fireEvent.click(betaCell);
    expect(window.location.hash).toContain("project=beta");

    const todayCallsBefore = vi
      .mocked(fetch)
      .mock.calls.filter(([input]) =>
        String(input).startsWith("/api/v1/today"),
      ).length;

    const es = FakeEventSource.instances[0]!;
    act(() => es.emit("ledger_generation", JSON.stringify({ generation: 4 })));

    await waitFor(() => {
      const todayCallsAfter = vi
        .mocked(fetch)
        .mock.calls.filter(([input]) =>
          String(input).startsWith("/api/v1/today"),
        ).length;
      expect(todayCallsAfter).toBeGreaterThan(todayCallsBefore);
    });
  });

  it("threads envelope agent_link.cli and stale sources, uses real CLI subcommand fallback, and refreshes analytics views on explore_updated SSE", async () => {
    window.location.hash = "#/projects?profile=personal&project=my%20repo";
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(liveCapabilities));
      }
      if (url.startsWith("/api/v1/projects/summary")) {
        return jsonResponse({
          ...envelope({ window: {}, rows: [], empty: true }),
          stale: [
            {
              source: "generations",
              newest: "2026-12-08T01:00:00Z",
              bound_hours: 2,
            },
          ],
          agent_link: {
            cli: "tokenbadger projects --profile personal --repo 'my repo' --json",
            endpoint: "/api/v1/projects/summary",
          },
        });
      }
      return jsonResponse(envelope({}));
    });

    render(<App />);

    const cliBtn = screen.getByRole("button", {
      name: "Copy CLI JSON command",
    });
    expect(cliBtn).toHaveTextContent("tokenbadger projects");
    expect(cliBtn).toHaveTextContent("--project 'my repo'");

    await waitFor(() => {
      expect(cliBtn).toHaveTextContent(
        "tokenbadger projects --profile personal --repo 'my repo' --json",
      );
    });
    expect(screen.getByRole("status", { name: "Freshness" })).toHaveTextContent(
      "generations:",
    );

    const projectCallsBefore = vi
      .mocked(fetch)
      .mock.calls.filter(([input]) =>
        String(input).startsWith("/api/v1/projects/summary"),
      ).length;

    await waitFor(() => {
      expect(FakeEventSource.instances.length).toBeGreaterThan(0);
    });
    const es = FakeEventSource.instances[0]!;
    act(() => es.emit("explore_updated", JSON.stringify({ seq: 2 })));

    await waitFor(() => {
      const projectCallsAfter = vi
        .mocked(fetch)
        .mock.calls.filter(([input]) =>
          String(input).startsWith("/api/v1/projects/summary"),
        ).length;
      expect(projectCallsAfter).toBeGreaterThan(projectCallsBefore);
    });
  });

  it("uses persisted localStorage lastSeenAt for Since last seen and highlights Since last seen instead of Custom", async () => {
    const prevVisit = new Date(Date.now() - 36 * 60 * 60 * 1000).toISOString();
    window.localStorage.setItem("tokenbadger.lastSeenAt", prevVisit);
    window.location.hash = "#/today";

    render(<App />);
    await screen.findByLabelText("Profile");

    const lastSeenBtn = screen.getByRole("button", {
      name: "Since last seen",
    });
    const customBtn = screen.getByRole("button", { name: "Custom" });
    fireEvent.click(lastSeenBtn);

    expect(lastSeenBtn).toHaveAttribute("aria-pressed", "true");
    expect(customBtn).toHaveAttribute("aria-pressed", "false");
    expect(screen.queryByLabelText("Since (ISO)")).not.toBeInTheDocument();
    expect(window.location.hash).toContain(`since=${prevVisit.slice(0, 19)}Z`);

    window.localStorage.removeItem("tokenbadger.lastSeenAt");
  });

  it("does not let background loadActivity overwrite non-Activity route envelope and retains #/activity envelope on route return", async () => {
    window.location.hash = "#/projects?profile=personal";
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(liveCapabilities));
      }
      if (url.startsWith("/api/v1/projects/summary")) {
        return jsonResponse({
          ...envelope({ window: {}, rows: [], empty: true }),
          stale: [
            {
              source: "generations",
              newest: "2026-12-08T01:00:00Z",
              bound_hours: 2,
            },
          ],
          agent_link: {
            cli: "tokenbadger projects --profile personal --json",
            endpoint: "/api/v1/projects/summary",
          },
        });
      }
      if (url.startsWith("/api/v1/activity")) {
        return jsonResponse({
          ...envelope(snapshotFixture),
          stale: [
            {
              source: "activity",
              newest: "2026-12-08T00:00:00Z",
              bound_hours: 1,
            },
          ],
          agent_link: {
            cli: "tokenbadger activity --profile personal --json",
            endpoint: "/api/v1/activity",
          },
        });
      }
      return jsonResponse(envelope({}));
    });

    render(<App />);

    const cliBtn = screen.getByRole("button", {
      name: "Copy CLI JSON command",
    });

    await waitFor(() => {
      expect(
        vi
          .mocked(fetch)
          .mock.calls.some(([input]) =>
            String(input).startsWith("/api/v1/activity"),
          ),
      ).toBe(true);
      expect(cliBtn).toHaveTextContent(
        "tokenbadger projects --profile personal --json",
      );
    });

    const freshness = screen.getByRole("status", { name: "Freshness" });
    expect(freshness).toHaveTextContent("generations:");
    expect(freshness).not.toHaveTextContent("activity:");

    fireEvent.click(screen.getByRole("link", { name: "Activity" }));

    await waitFor(() => {
      expect(cliBtn).toHaveTextContent(
        "tokenbadger activity --profile personal --json",
      );
    });
    expect(freshness).toHaveTextContent("activity:");
  });

  it("records legacy hits once in StrictMode, canonicalizes on hashchange, and clears redirectNotice", async () => {
    window.location.hash = "#/brief";
    const replaceSpy = vi.spyOn(window.history, "replaceState");

    render(
      <StrictMode>
        <App />
      </StrictMode>,
    );

    expect(await screen.findByText("Brief moved to Today.")).toBeInTheDocument();
    const hits = JSON.parse(localStorage.getItem("tb.legacyHits") ?? "{}") as Record<
      string,
      number
    >;
    expect(hits.brief).toBe(1);

    // Navigating via hashchange to another legacy route canonicalizes URL bar
    act(() => {
      window.location.hash = "#/explore";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(replaceSpy).toHaveBeenCalledWith(null, "", "#/projects");
    expect(screen.getByText("Explore moved to Projects.")).toBeInTheDocument();

    // Navigating via hashchange to a converged route clears redirectNotice
    act(() => {
      window.location.hash = "#/models";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });
    expect(
      screen.queryByText("Explore moved to Projects."),
    ).not.toBeInTheDocument();
  });

  it("clears urlError when recovering from an invalid hash to #/today", async () => {
    window.location.hash = "#/today?range=bogus";
    render(<App />);

    expect(
      await screen.findByText(/Could not parse URL scope/),
    ).toBeInTheDocument();

    act(() => {
      window.location.hash = "#/today";
      window.dispatchEvent(new HashChangeEvent("hashchange"));
    });

    expect(
      screen.queryByText(/Could not parse URL scope/),
    ).not.toBeInTheDocument();
  });

  it("validates custom range inputs before navigating and shows inline error", async () => {
    window.location.hash = "#/today";
    render(<App />);
    await screen.findByLabelText("Profile");

    fireEvent.click(screen.getByRole("button", { name: "Custom" }));
    fireEvent.change(screen.getByLabelText("Since (ISO)"), {
      target: { value: "not-a-date" },
    });
    fireEvent.change(screen.getByLabelText("As of (ISO)"), {
      target: { value: "2026-12-08T00:00:00Z" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Invalid ISO-8601 timestamp.",
    );
    expect(window.location.hash).toBe("#/today");
  });

  it("shows loading state on Activity while capabilities are in flight", () => {
    window.location.hash = "#/activity";
    vi.mocked(fetch).mockImplementation(
      () => new Promise<Response>(() => {}),
    );

    render(<App />);
    expect(
      screen.getByText("Checking local capabilities…"),
    ).toBeInTheDocument();
  });

  it("falls back to #/sessions when SessionDetailView onBack is clicked after direct open", async () => {
    const sessionKey = "0123456789abcdef01234567";
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url.startsWith("/api/v1/capabilities")) {
        return jsonResponse(envelope(liveCapabilities));
      }
      if (url.startsWith(`/api/v1/sessions/${sessionKey}`)) {
        return jsonResponse(
          envelope({
            header: {
              session_key: sessionKey,
              project: "alpha",
              models: ["claude-sonnet-4-5"],
              started: "2026-12-08T10:00:00Z",
              ended: "2026-12-08T10:15:00Z",
              tokens: {
                input: 10,
                output: 5,
                cache_read: 0,
                cache_write: 0,
                reasoning: 0,
                total: 15,
              },
              cache: { pct: 0 },
              cost: { blended_usd: 0.01, actual_usd: 0.01, shadow_usd: 0 },
              grain: "sdk",
              rows: 1,
            },
            requests: [],
          }),
        );
      }
      return jsonResponse(envelope({}));
    });
    window.history.replaceState(null, "", `#/sessions/${sessionKey}`);
    render(<App />);

    const backBtn = await screen.findByRole("button", { name: /Back/i });
    fireEvent.click(backBtn);
    expect(window.location.hash).toBe("#/sessions");
  });
});
