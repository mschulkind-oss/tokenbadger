import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { CoordinatorsView } from "./CoordinatorsView";
import { SCENARIO_LABEL } from "./ledgerTypes";
import coordinators from "./testdata/ledger-coordinators.json";
import session from "./testdata/ledger-session.json";
import status from "./testdata/ledger-status.json";

function json(value: unknown, ok = true, code = 200) {
  return { ok, status: code, json: async () => value } as Response;
}

type Body = Record<string, unknown>;

function route(
  overrides: {
    status?: Body;
    coordinators?: Body;
    session?: Body;
    refuse?: string;
  } = {},
) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (overrides.refuse) return json({ error: overrides.refuse }, false, 503);
    if (url.startsWith("/api/ledger/status"))
      return json(overrides.status ?? status);
    if (url.startsWith("/api/ledger/coordinators"))
      return json(overrides.coordinators ?? coordinators);
    if (url.startsWith("/api/ledger/sessions/"))
      return json(overrides.session ?? session);
    return json({ error: "not-found" }, false, 404);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const urls = (mock: ReturnType<typeof route>) =>
  mock.mock.calls.map(([input]) => String(input));

function clone<T>(value: T): T {
  return structuredClone(value);
}

beforeEach(() => route());

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function openSession(body?: Body) {
  if (body) route({ session: body });
  render(<CoordinatorsView active />);
  fireEvent.click(await screen.findByRole("button", { name: /Open session/ }));
  return screen.findByRole("region", { name: "Totals" });
}

describe("coordinator list", () => {
  it("shows coordinator versus worker cost, models, flags and coverage", async () => {
    render(<CoordinatorsView active />);
    const card = await screen.findByRole("article", {
      name: /Coordinator session 0f3c9a52/,
    });
    const view = within(card);
    expect(view.getByText("alpha")).toBeInTheDocument();
    expect(view.getAllByText("$38.45").length).toBeGreaterThan(0);
    expect(view.getAllByText("$6.19").length).toBeGreaterThan(0);
    expect(view.getByText("claude-fable-5-2")).toBeInTheDocument();
    expect(view.getByText("claude-haiku-5-5")).toBeInTheDocument();
    expect(view.getByText("claude-sonnet-5-5")).toBeInTheDocument();
    expect(view.getByText(/WORKERS \(4\)/)).toBeInTheDocument();
    expect(
      view.getByText("Resolved differs from observed: 1 run"),
    ).toBeInTheDocument();
    expect(view.queryByText(/Older than catalog/)).not.toBeInTheDocument();
    expect(
      view.getByRole("img", { name: /Coordinator 86%/ }),
    ).toBeInTheDocument();

    const coverage = screen.getByRole("region", { name: "Coverage" });
    expect(
      within(coverage).getByText(status.coverage.statement),
    ).toBeInTheDocument();
    expect(within(coverage).getByText("Files behind")).toBeInTheDocument();
    expect(
      within(coverage).getByText(/model-not-in-catalog \(2\)/),
    ).toBeInTheDocument();
  });

  it("shows unpriced costs as unpriced with a known lower bound, never as zero", async () => {
    const body = clone(coordinators);
    const workers = body.sessions[0]!.workers;
    (workers as { costUSD: string | null }).costUSD = null;
    workers.unpriced = 3;
    route({ coordinators: body });
    render(<CoordinatorsView active />);
    const card = await screen.findByRole("article", {
      name: /Coordinator session/,
    });
    const view = within(card);
    expect(view.getAllByText("Unpriced").length).toBeGreaterThan(0);
    expect(view.getAllByText("at least $6.19 known").length).toBeGreaterThan(0);
    expect(view.getByText(/3 unpriced/)).toBeInTheDocument();
    expect(card.textContent).not.toContain("$0.0000");
  });

  it("explains an empty list without implying nothing ran", async () => {
    const body = clone(coordinators);
    body.sessions = [];
    route({ coordinators: body });
    render(<CoordinatorsView active />);
    expect(
      await screen.findByText(
        /Missing records are not evidence that nothing ran/,
      ),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Coverage" }),
    ).toBeInTheDocument();
  });

  it("changes the query for the range picker and workspace filter", async () => {
    const mock = route();
    render(<CoordinatorsView active />);
    await screen.findByRole("article", { name: /Coordinator session/ });
    const first = urls(mock).find((url) => url.includes("/coordinators"))!;
    const from = new URL(first, "http://x").searchParams.get("from")!;
    const to = new URL(first, "http://x").searchParams.get("to")!;
    expect(Date.parse(to) - Date.parse(from)).toBe(24 * 3_600_000);

    fireEvent.click(screen.getByRole("button", { name: "7 d" }));
    await waitFor(() => {
      const last = urls(mock)
        .filter((url) => url.includes("/coordinators"))
        .at(-1)!;
      const params = new URL(last, "http://x").searchParams;
      expect(
        Date.parse(params.get("to")!) - Date.parse(params.get("from")!),
      ).toBe(7 * 24 * 3_600_000);
    });

    await screen.findByRole("option", { name: "/home/user/code/beta" });
    fireEvent.change(screen.getByLabelText("Workspace"), {
      target: { value: "/home/user/code/beta" },
    });
    await waitFor(() =>
      expect(urls(mock).at(-1)).toContain(
        "workspace=%2Fhome%2Fuser%2Fcode%2Fbeta",
      ),
    );
  });

  it("queries an explicit custom range only when it is valid", async () => {
    const mock = route();
    render(<CoordinatorsView active />);
    await screen.findByRole("article", { name: /Coordinator session/ });
    fireEvent.click(screen.getByRole("button", { name: "Custom" }));
    expect(
      screen.getByText("Enter a custom start that is before its end."),
    ).toBeInTheDocument();
    const before = urls(mock).length;
    fireEvent.change(screen.getByLabelText("From (UTC)"), {
      target: { value: "2026-11-16T10:00" },
    });
    fireEvent.change(screen.getByLabelText("To (UTC)"), {
      target: { value: "2026-11-16T09:00" },
    });
    expect(
      urls(mock)
        .slice(before)
        .some((url) => url.includes("/coordinators")),
    ).toBe(false);
    fireEvent.change(screen.getByLabelText("To (UTC)"), {
      target: { value: "2026-11-16T12:00" },
    });
    await waitFor(() =>
      expect(urls(mock).at(-1)).toContain(
        "from=2026-11-16T10%3A00%3A00.000Z&to=2026-11-16T12%3A00%3A00.000Z",
      ),
    );
  });

  it("has no control that acts on agents", async () => {
    render(<CoordinatorsView active />);
    await screen.findByRole("article", { name: /Coordinator session/ });
    const names = screen
      .getAllByRole("button")
      .map((button) => button.textContent?.trim());
    expect(names.sort()).toEqual(["24 h", "7 d", "Custom", "Details"].sort());
  });
});

describe("ledger status and failures", () => {
  it("shows collector state, backlog and the catalog revision", async () => {
    render(<CoordinatorsView active />);
    const strip = await screen.findByRole("region", { name: "Ledger status" });
    expect(
      within(strip).getByText(/Collector reading; watching on/),
    ).toBeInTheDocument();
    expect(within(strip).getByText(/2 behind/)).toBeInTheDocument();
    expect(
      within(strip).getByText("aws-list-2026-11-16-v1"),
    ).toBeInTheDocument();
    expect(within(strip).getByText("4,182")).toBeInTheDocument();
  });

  it("shows an absent collector as absent and mixed prices as a warning", async () => {
    const body = clone(status) as typeof status;
    body.collector = {
      present: false,
      reason: "collector-elsewhere",
      phase: null,
      watch: null,
      errorCode: null,
    } as unknown as typeof status.collector;
    body.catalog = { ...body.catalog, repriceRemaining: 12, mixedPrices: true };
    route({ status: body });
    render(<CoordinatorsView active />);
    expect(
      await screen.findByText(/another process owns the ledger/),
    ).toBeInTheDocument();
    expect(screen.getByText("Prices are mixed")).toBeInTheDocument();
  });

  it("says plainly that the ledger is not available, with the error code", async () => {
    route({ refuse: "ledger-unavailable" });
    render(<CoordinatorsView active />);
    expect(
      await screen.findByText("The usage ledger is not available"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Error code: ledger-unavailable\./),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/not evidence that there are no/),
    ).toBeInTheDocument();
    expect(screen.queryByRole("article")).not.toBeInTheDocument();
    expect(
      screen.queryByText(/No coordinator sessions/),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/\$0\./)).not.toBeInTheDocument();
    expect(
      screen.queryByRole("group", { name: "Range" }),
    ).not.toBeInTheDocument();
  });

  it("fetches nothing while inactive", () => {
    const mock = route();
    render(<CoordinatorsView active={false} />);
    expect(mock).not.toHaveBeenCalled();
  });
});

describe("session detail", () => {
  it("shows the coordinator, new and continuing split with token classes", async () => {
    const totals = await openSession();
    const view = within(totals);
    expect(view.getByLabelText("Coordinator total")).toHaveTextContent(
      "$27.43",
    );
    expect(view.getByLabelText("New workers total")).toHaveTextContent("$3.20");
    expect(view.getByLabelText("New workers total")).toHaveTextContent("1 run");
    expect(view.getByLabelText("Continuing workers total")).toHaveTextContent(
      "$0.00",
    );
    expect(view.getByLabelText("Sum total")).toHaveTextContent("$30.63");
    expect(
      view.getByRole("img", { name: /Coordinator 90%/ }),
    ).toBeInTheDocument();
    const tokens = view.getByRole("table", { name: "Tokens by class" });
    expect(
      within(tokens).getByText("Cache write, 5 minute"),
    ).toBeInTheDocument();
    expect(within(tokens).getByText("36,200,000")).toBeInTheDocument();
    expect(
      within(tokens).getByText("Cache write, duration unrecorded"),
    ).toBeInTheDocument();
  });

  it("requests the session on its own path with harness and range", async () => {
    const mock = route();
    render(<CoordinatorsView active />);
    fireEvent.click(
      await screen.findByRole("button", { name: /Open session/ }),
    );
    await screen.findByRole("region", { name: "Totals" });
    const sessionCall = urls(mock).find((url) => url.includes("/sessions/"))!;
    expect(sessionCall).toMatch(
      /^\/api\/ledger\/sessions\/0f3c9a52-1d2e-4b7a-9c11-5e6f7a8b9c0d\?harness=claude&from=.+&to=/,
    );

    fireEvent.change(screen.getByLabelText("Since coordinator model"), {
      target: { value: "claude-fable-5-2" },
    });
    await waitFor(() => {
      const last = urls(mock).at(-1)!;
      expect(last).toContain("sinceModel=claude-fable-5-2");
      expect(last).not.toContain("from=");
    });

    fireEvent.change(screen.getByLabelText("Scenario model"), {
      target: { value: "claude-sonnet-5-5" },
    });
    fireEvent.blur(screen.getByLabelText("Scenario model"));
    await waitFor(() =>
      expect(urls(mock).at(-1)).toContain("repriceAs=claude-sonnet-5-5"),
    );
  });

  it("shows segments, requested, resolved and observed models, and flag chips", async () => {
    await openSession();
    const segments = screen.getByRole("region", { name: "Model segments" });
    expect(within(segments).getByText("claude-opus-5-5")).toBeInTheDocument();
    expect(within(segments).getByText("$11.02")).toBeInTheDocument();

    const runs = screen.getByRole("region", { name: "Runs" });
    const rows = within(runs).getAllByRole("row");
    const worker = within(rows[2]!);
    expect(worker.getByText("sonnet")).toBeInTheDocument();
    expect(
      worker.getByText("global.anthropic.claude-sonnet-4-5-20250929-v1:0"),
    ).toBeInTheDocument();
    expect(worker.getByText("claude-sonnet-4-5-20250929")).toBeInTheDocument();
    expect(worker.getByText("Older than catalog")).toBeInTheDocument();
    expect(worker.getByText("new")).toBeInTheDocument();
    expect(worker.queryByText(/launch-record/)).not.toBeInTheDocument();
    expect(worker.getByText("a91f04c2")).toHaveAttribute("title", "a91f04c2");
    const coordinator = within(rows[1]!);
    expect(
      coordinator.getByText("Several observed models"),
    ).toBeInTheDocument();
    expect(coordinator.getByText("claude-opus-5-5")).toBeInTheDocument();
    expect(
      within(runs).getByText(/does not show that the worker is running/),
    ).toBeInTheDocument();
  });

  it("marks an unrecorded request instead of leaving it blank", async () => {
    const body = clone(session);
    const worker = body.runs[1]! as unknown as Record<string, unknown>;
    worker.requestedAlias = null;
    worker.resolvedModel = null;
    worker.flags = ["request-not-recorded"];
    await openSession(body);
    const row = within(
      within(screen.getByRole("region", { name: "Runs" })).getAllByRole(
        "row",
      )[2]!,
    );
    expect(row.getAllByText("Not recorded")).toHaveLength(2);
    expect(row.getByText("Request not recorded")).toBeInTheDocument();
  });

  it("shows the scenario under its full label, apart from recorded cost", async () => {
    await openSession();
    const scenario = screen.getByRole("region", {
      name: "Scenario at another model's prices",
    });
    expect(within(scenario).getByText(SCENARIO_LABEL)).toBeInTheDocument();
    expect(within(scenario).getByText("$9.80")).toBeInTheDocument();
    expect(within(scenario).getByText("claude-sonnet-5-5")).toBeInTheDocument();
    expect(within(scenario).getByText("$30.63")).toBeInTheDocument();
  });

  it("omits the scenario section when none was requested", async () => {
    const body = clone(session) as Body;
    body.scenario = null;
    await openSession(body);
    expect(
      screen.queryByRole("region", {
        name: "Scenario at another model's prices",
      }),
    ).not.toBeInTheDocument();
  });

  it("shows an unpriced worker and scenario as unpriced with known amounts", async () => {
    const body = clone(session);
    const run = body.runs[1]! as unknown as {
      inRange: Record<string, unknown>;
    };
    run.inRange.costUSD = null;
    run.inRange.unpriced = 5;
    const newWorkers = body.totals.newWorkers as unknown as Record<
      string,
      unknown
    >;
    newWorkers.costUSD = null;
    newWorkers.unpriced = 5;
    const scenario = body.scenario as unknown as Record<string, unknown>;
    scenario.costUSD = null;
    scenario.unpriced = 5;
    scenario.unpricedReasons = { "model-not-in-catalog": 5 };
    await openSession(body as Body);
    const totals = screen.getByLabelText("New workers total");
    expect(totals).toHaveTextContent("Unpriced");
    expect(totals).toHaveTextContent("at least $3.20 known");
    expect(totals).toHaveTextContent("5 unpriced");
    const scenarioRegion = screen.getByRole("region", {
      name: "Scenario at another model's prices",
    });
    expect(scenarioRegion).toHaveTextContent("at least $9.80 known");
    expect(scenarioRegion).toHaveTextContent("model-not-in-catalog (5)");
  });

  it("lists unlinked sessions apart from the totals and shows coverage", async () => {
    await openSession();
    const unlinked = screen.getByRole("region", { name: "Unlinked sessions" });
    expect(within(unlinked).getByText("7a1b2c3d…")).toBeInTheDocument();
    expect(within(unlinked).getByText("$0.9000")).toBeInTheDocument();
    expect(
      within(unlinked).getByText(/These ran at the same time/),
    ).toHaveTextContent(/not included in any total/);
    expect(
      within(unlinked).getByLabelText("Unlinked worker calls"),
    ).toHaveTextContent(
      /known only from Claude Code's usage records.*2 responses.*not included in any total/,
    );
    const totals = screen.getByRole("region", { name: "Totals" });
    expect(within(totals).queryByText("$0.9000")).not.toBeInTheDocument();
    expect(
      screen.getByRole("region", { name: "Coverage" }),
    ).toBeInTheDocument();
  });

  it("returns to the list", async () => {
    await openSession();
    fireEvent.click(
      screen.getByRole("button", { name: /All coordinator sessions/ }),
    );
    expect(
      await screen.findByRole("article", { name: /Coordinator session/ }),
    ).toBeInTheDocument();
  });

  it("reports a missing session", async () => {
    const mock = route();
    render(<CoordinatorsView active />);
    fireEvent.click(
      await screen.findByRole("button", { name: /Open session/ }),
    );
    await screen.findByRole("region", { name: "Totals" });
    mock.mockImplementation(async (input) =>
      String(input).includes("/sessions/")
        ? json({ error: "session-not-found" }, false, 404)
        : json(String(input).includes("status") ? status : coordinators),
    );
    fireEvent.change(screen.getByLabelText("Session range"), {
      target: { value: "whole" },
    });
    expect(
      await screen.findByText("Ledger answer unavailable"),
    ).toBeInTheDocument();
    expect(screen.getByText(/No such session is recorded/)).toBeInTheDocument();
  });

  it("keeps the exact amount in the title of a rounded cost", async () => {
    const totals = await openSession();
    const coordinator = within(
      within(totals).getByLabelText("Coordinator total"),
    ).getByText("$27.43");
    expect(coordinator).toHaveAttribute("title", "$27.4312");
  });

  it("summarizes workers by model with the coordinator for comparison", async () => {
    await openSession();
    const region = screen.getByRole("region", { name: "Workers by model" });
    const rows = within(region).getAllByRole("row");
    expect(rows).toHaveLength(3);
    const worker = within(rows[1]!);
    expect(worker.getByText("claude-sonnet-4-5-20250929")).toBeInTheDocument();
    expect(worker.getByText("sonnet")).toBeInTheDocument();
    expect(worker.getByText("$3.20")).toHaveAttribute("title", "$3.2");
    expect(worker.getByText("100.0%")).toBeInTheDocument();
    const main = within(rows[2]!);
    expect(main.getByText(/Coordinator, for comparison/)).toBeInTheDocument();
    expect(main.getByText("$27.43")).toBeInTheDocument();
  });

  it("marks a worker model group with a null cost as not fully priced", async () => {
    const body = clone(session);
    const run = body.runs[1]!;
    run.inRange.costUSD = null as unknown as string;
    run.inRange.unpriced = 1;
    await openSession(body);
    const region = screen.getByRole("region", { name: "Workers by model" });
    expect(
      within(region).getByText("at least $3.20 known"),
    ).toBeInTheDocument();
    expect(within(region).getByText("Unpriced")).toBeInTheDocument();
  });

  it("lists workers by in-range cost, highest first, below the coordinator", async () => {
    const body = clone(session);
    const cheap = clone(body.runs[1]!);
    cheap.agentId = "cheap0001";
    cheap.inRange.knownCostUSD = "0.5";
    cheap.inRange.costUSD = "0.5";
    const dear = clone(body.runs[1]!);
    dear.agentId = "dear00001";
    dear.inRange.knownCostUSD = "9";
    dear.inRange.costUSD = "9";
    body.runs.splice(1, 0, cheap, dear);
    await openSession(body);
    const runs = screen.getByRole("region", { name: "Runs" });
    const ids = within(runs)
      .getAllByRole("row")
      .slice(1)
      .map((row) => row.querySelector("code[title]")?.textContent ?? "main");
    expect(ids).toEqual(["main", "dear00001", "a91f04c2", "cheap0001"]);
  });
});

describe("subscription responses", () => {
  const line = /^Subscription \(not priced\):/;
  const zero = {
    responses: 0,
    tokens: {
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite5m: 0,
      cacheWrite1h: 0,
      cacheWriteUnsplit: 0,
    },
    nonTerminal: 0,
    unknownCounter: 0,
    knownCostUSD: "0",
    costUSD: "0",
    priced: 0,
    unpriced: 0,
  };

  it("counts the coordinator's subscription responses in tokens, with no dollar figure", async () => {
    render(<CoordinatorsView active />);
    const card = await screen.findByRole("article", {
      name: /Coordinator session 0f3c9a52/,
    });
    const shown = within(card).getAllByText(line);
    expect(shown.map((el) => el.textContent)).toEqual([
      "Subscription (not priced): 37 responses, 262,600 tokens",
    ]);
    expect(shown[0]!.textContent).not.toContain("$");
    const coverage = screen.getByRole("region", { name: "Coverage" });
    expect(
      within(coverage).getByText("Subscription (not metered)").nextSibling
        ?.textContent,
    ).toBe("37");
  });

  it("shows a GitHub Copilot estimate beside the tokens and leaves the metered cost alone", async () => {
    const body = clone(coordinators);
    const usage = body.sessions[0]!.coordinator;
    const metered = usage.knownCostUSD;
    usage.subscription = {
      ...clone(zero),
      responses: 3,
      tokens: { ...zero.tokens, output: 1000 },
      knownCostUSD: "0.01128",
      costUSD: null as unknown as string,
      priced: 1,
      unpriced: 1,
    };
    route({ coordinators: body });
    render(<CoordinatorsView active />);
    const card = await screen.findByRole("article", {
      name: /Coordinator session 0f3c9a52/,
    });
    expect(
      within(card).getByText(
        "Subscription: 3 responses, 1,000 tokens; GitHub Copilot estimate $0.0113 (partial: 1 unpriced), not in the metered cost",
      ),
    ).toBeInTheDocument();
    expect(usage.knownCostUSD).toBe(metered);
  });

  it("hides the line when there are no subscription responses", async () => {
    const body = clone(coordinators);
    body.sessions[0]!.coordinator.subscription = clone(zero);
    route({ coordinators: body });
    render(<CoordinatorsView active />);
    await screen.findByRole("article", { name: /Coordinator session/ });
    expect(screen.queryByText(line)).toBeNull();
  });

  it("shows subscription for the coordinator, each worker row and model group, and the scenario", async () => {
    const body = clone(session);
    body.runs[1]!.inRange.subscription = {
      ...clone(zero),
      responses: 1,
      tokens: { ...zero.tokens, output: 40 },
    };
    await openSession(body);
    const totals = screen.getByRole("region", { name: "Totals" });
    expect(
      within(within(totals).getByLabelText("Coordinator total")).getByText(
        "Subscription (not priced): 18 responses, 147,700 tokens",
      ),
    ).toBeInTheDocument();
    expect(
      within(within(totals).getByLabelText("New workers total")).queryByText(
        line,
      ),
    ).toBeNull();
    const runs = screen.getByRole("region", { name: "Runs" });
    expect(
      within(runs).getByText(
        "Subscription (not priced): 1 response, 40 tokens",
      ),
    ).toBeInTheDocument();
    const byModel = screen.getByRole("region", { name: "Workers by model" });
    const rows = within(byModel).getAllByRole("row");
    expect(
      within(rows[1]!).getByText(
        "Subscription (not priced): 1 response, 40 tokens",
      ),
    ).toBeInTheDocument();
    expect(within(rows[2]!).getByText(/18 responses/)).toBeInTheDocument();
    expect(
      screen.getByText(/310 responses \(18 subscription, not metered\)/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/18 subscription responses are left out/),
    ).toBeInTheDocument();
  });
});
