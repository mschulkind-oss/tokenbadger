import { act, cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { UsageView } from "./UsageView";
import { parseUsageSnapshot } from "./usageApi";
import type { UsageSnapshot } from "./usageTypes";
import { emptyUsageSnapshot, usageSnapshotFixture } from "./test/usageFixture";

function jsonResponse(value: unknown) {
  return { ok: true, status: 200, json: async () => value } as Response;
}

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => jsonResponse(usageSnapshotFixture)),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

describe("historical usage view", () => {
  it("displays timestamps in New York regardless of browser timezone", async () => {
    render(<UsageView active />);
    const generatedAt = usageSnapshotFixture.generatedAt;
    if (!generatedAt) throw new Error("fixture must have a timestamp");
    const stamp = new Intl.DateTimeFormat("en-US", {
      timeZone: "America/New_York",
      dateStyle: "medium",
      timeStyle: "short",
    }).format(new Date(generatedAt));
    expect(
      await screen.findByText(`Updated ${stamp} America/New_York`),
    ).toBeInTheDocument();
  });
  it("renders failed cached progress and distinct supplementary evidence", async () => {
    const value = structuredClone(usageSnapshotFixture);
    value.status = "failed";
    value.timezone = "US/Eastern";
    value.cache = {
      phase: "failed",
      complete: false,
      stale: true,
      lastSuccessAt: null,
      updatedAt: value.generatedAt,
      filesCompleted: 2,
      filesPending: 3,
      bytesCommitted: 4096,
      diagnostics: [{ code: "source-read-failed", count: 1 }],
    };
    value.windows!.today.clientCost = {
      knownUSD: "1.234",
      records: 2,
      missing: 1,
      nonAdditive: true,
    };
    value.windows!.today.independentEvidence = {
      nonAdditive: true,
      operations: 2,
      tokens: value.windows!.today.observed.tokens,
      missing: value.windows!.today.observed.missing,
      summaryRecords: 1,
      diagnosticRecords: 1,
    };
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => jsonResponse(value)),
    );
    render(<UsageView active />);
    expect(
      await screen.findByText(/Report timezone: US\/Eastern/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/2 files completed.*3 pending/),
    ).toBeInTheDocument();
    expect(screen.getByText(/Client-calculated estimate/)).toBeInTheDocument();
    expect(screen.getByText(/Independent operations/)).toBeInTheDocument();
    expect(screen.getByLabelText("Input tokens")).toBeInTheDocument();
  });
  it("renders exact-window token counters, known Bedrock subtotal, unknown full cost, groups, and dated trend", async () => {
    render(<UsageView active />);

    expect(
      await screen.findByRole("heading", { name: /Usage overview/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("group", { name: "Usage time window" }),
    ).toBeInTheDocument();
    for (const label of [
      "Today",
      "Last hour",
      "Month to date",
      "All retained",
    ]) {
      expect(screen.getByRole("button", { name: label })).toBeInTheDocument();
    }
    expect(screen.getByText("Observed local usage only.")).toBeInTheDocument();
    expect(
      screen.getByText(/not complete invoice or agent coverage/i),
    ).toBeInTheDocument();
    expect(
      screen.getByText(
        "Bedrock list-price estimates only; other provider tokens remain visible.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/is excluded from this price/i),
    ).not.toBeInTheDocument();

    const inputCard = screen.getByLabelText("Input tokens");
    expect(within(inputCard).getByText("1,200")).toBeInTheDocument();
    expect(
      within(inputCard).getByText(/2 events missing this counter/),
    ).toBeInTheDocument();
    const cacheReadCard = screen.getByLabelText("Cache read tokens");
    expect(within(cacheReadCard).getByText("Unknown")).toBeInTheDocument();
    expect(
      within(cacheReadCard).getByText(/3 events missing this counter/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/included within cache-write tokens/),
    ).toBeInTheDocument();

    const priceCard = screen.getByLabelText("Bedrock price estimate");
    expect(
      within(priceCard).getByText("Known Bedrock subtotal"),
    ).toBeInTheDocument();
    expect(within(priceCard).getByText("$0.0042 USD")).toBeInTheDocument();
    expect(within(priceCard).getByText("Unknown")).toBeInTheDocument();
    expect(
      within(priceCard).getByText(/full observed cost is unknown/i),
    ).toBeInTheDocument();

    const modelGroup = screen.getByText("By model").closest("details");
    expect(modelGroup).not.toBeNull();
    expect(
      within(modelGroup as HTMLElement).getByText("OpenAI GPT-4.1"),
    ).toBeInTheDocument();
    expect(
      within(modelGroup as HTMLElement).getByText("500 / 120"),
    ).toBeInTheDocument();
    expect(
      within(modelGroup as HTMLElement).getByText(
        "1 event excluded from price",
      ),
    ).toBeInTheDocument();
    expect(
      within(modelGroup as HTMLElement).getByText("Full cost unknown"),
    ).toBeInTheDocument();
    expect(screen.getByText("Recent daily trend")).toBeInTheDocument();
    expect(screen.getByText("1 event undated")).toBeInTheDocument();
    expect(screen.queryByText("/work/usage-demo")).not.toBeInTheDocument();

    const requests = vi.mocked(fetch).mock.calls;
    expect(
      requests.every(
        ([input, init]) =>
          input === "/api/usage" && (init?.method ?? "GET") === "GET",
      ),
    ).toBe(true);
  });

  it("keeps an excluded-only provider's tokens visible while its full cost stays unknown, not free", async () => {
    const excludedOnly = structuredClone(usageSnapshotFixture);
    const pricing = {
      currency: "USD" as const,
      listEstimate: true as const,
      knownCostUSD: "0",
      costUSD: null,
      partial: true,
      pricedEvents: 0,
      unpricedEvents: 0,
      excludedEvents: 1,
      zeroUsageEvents: 0,
      reasons: { "non-bedrock-provider": 1 },
    };
    const tokens = {
      events: 1,
      tokens: { input: 500, output: 120, cacheRead: null, cacheWrite: null },
      missing: { input: 0, output: 0, cacheRead: 1, cacheWrite: 1 },
      writes: {},
    };
    excludedOnly.windows!.today = {
      ...excludedOnly.windows!.today,
      observed: tokens,
      pricing,
      byModel: [
        {
          key: "openai.gpt-4.1",
          name: "OpenAI GPT-4.1",
          observed: tokens,
          pricing,
        },
      ],
      byAgent: [],
      byWorkspace: [],
    };
    vi.mocked(fetch).mockResolvedValue(jsonResponse(excludedOnly));
    render(<UsageView active />);

    expect(await screen.findByText("OpenAI GPT-4.1")).toBeInTheDocument();
    const priceCard = screen.getByLabelText("Bedrock price estimate");
    expect(within(priceCard).getByText("$0 USD")).toBeInTheDocument();
    expect(within(priceCard).getByText("Unknown")).toBeInTheDocument();
    expect(
      within(priceCard).getByText(/known subtotal is not a complete total/i),
    ).toBeInTheDocument();
    expect(screen.getByText("500 / 120")).toBeInTheDocument();
    expect(screen.getByText("1 event excluded from price")).toBeInTheDocument();
    expect(screen.queryByText(/free service/i)).not.toBeInTheDocument();
  });

  it("switches between retained windows without treating history as current activity", async () => {
    render(<UsageView active />);
    await screen.findByRole("heading", { name: /Usage overview/ });
    expect(
      screen.getByText(/These totals do not describe what is active now/),
    ).toBeInTheDocument();

    await act(async () => {
      screen.getByRole("button", { name: "Month to date" }).click();
    });
    expect(
      screen.getByRole("button", { name: "Month to date" }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText(/Sep 30, 2026/)).toBeInTheDocument();
    await act(async () => {
      screen.getByRole("button", { name: "All retained" }).click();
    });
    expect(screen.getByText(/Dec 31, 1969/)).toBeInTheDocument();
  });

  it("renders empty ready history as no recorded usage, with unknown counters rather than measured zero", async () => {
    vi.mocked(fetch).mockResolvedValue(jsonResponse(emptyUsageSnapshot()));
    render(<UsageView active />);

    expect(
      await screen.findByText("No recorded usage in this window."),
    ).toBeInTheDocument();
    expect(screen.getAllByText("Unknown").length).toBeGreaterThanOrEqual(4);
    expect(
      screen.getByText(/This does not mean operation was free/),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/No dated usage in the recent daily bins/),
    ).toBeInTheDocument();
  });

  it("keeps loading status distinct from empty usage and does not fabricate an initial total", async () => {
    const loading = structuredClone(usageSnapshotFixture);
    loading.status = "loading";
    loading.generatedAt = null;
    loading.windows = null;
    loading.daily = [];
    vi.mocked(fetch).mockResolvedValue(jsonResponse(loading));
    render(<UsageView active />);

    expect(
      await screen.findByText("Loading retained usage observations…"),
    ).toBeInTheDocument();
    expect(screen.queryByText("$0 USD")).not.toBeInTheDocument();
    expect(
      screen.queryByText("No recorded usage in this window"),
    ).not.toBeInTheDocument();
  });

  it("shows server unavailable and disabled states without inventing totals", async () => {
    const unavailable = emptyUsageSnapshot();
    unavailable.status = "unavailable";
    unavailable.generatedAt = null;
    unavailable.windows = null;
    unavailable.daily = [];
    unavailable.diagnostics = [{ code: "history-unavailable", count: 1 }];
    vi.mocked(fetch).mockResolvedValue(jsonResponse(unavailable));
    const { rerender } = render(<UsageView active />);
    expect(
      await screen.findByText("Usage history unavailable"),
    ).toBeInTheDocument();
    expect(screen.queryByText("$0 USD")).not.toBeInTheDocument();

    const disabled = {
      ...unavailable,
      status: "disabled" as const,
      diagnostics: [],
    };
    vi.mocked(fetch).mockResolvedValue(jsonResponse(disabled));
    rerender(<UsageView active={false} />);
    rerender(<UsageView active />);
    expect(
      await screen.findByText("Usage history is disabled"),
    ).toBeInTheDocument();
    expect(screen.queryByText("$0 USD")).not.toBeInTheDocument();
  });

  it("rejects malformed response fields and never renders diagnostic paths or raw response text", async () => {
    const malformed = structuredClone(usageSnapshotFixture) as UsageSnapshot & {
      internalPath?: string;
    };
    malformed.internalPath = "/private/customer/transcript.json";
    malformed.windows!.today.pricing.knownCostUSD =
      "raw-error: /private/customer/transcript.json";
    expect(parseUsageSnapshot(malformed)).toBeNull();
    const inconsistentExcluded = structuredClone(usageSnapshotFixture);
    inconsistentExcluded.windows!.today.pricing.costUSD = "0.0042";
    expect(parseUsageSnapshot(inconsistentExcluded)).toBeNull();
    vi.mocked(fetch).mockResolvedValue(jsonResponse(malformed));
    render(<UsageView active />);

    expect(
      await screen.findByText("Usage service unavailable"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("status")).getByText(
        "No usage totals are assumed while the service is unreachable.",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(/private\/customer/)).not.toBeInTheDocument();
    expect(screen.queryByText(/raw-error/)).not.toBeInTheDocument();
  });

  it("discards private unknown fields in safe diagnostics and marks demo totals synthetic", async () => {
    const demo = structuredClone(usageSnapshotFixture) as UsageSnapshot & {
      diagnostics: Array<
        UsageSnapshot["diagnostics"][number] & { sourcePath?: string }
      >;
    };
    demo.mode = "demo";
    demo.diagnostics[0]!.sourcePath = "/private/host/workspace";
    vi.mocked(fetch).mockResolvedValue(jsonResponse(demo));
    render(<UsageView active />);

    expect(
      await screen.findByText(/Synthetic demo history/),
    ).toBeInTheDocument();
    expect(screen.getByText("history-partial")).toBeInTheDocument();
    expect(screen.queryByText(/private\/host/)).not.toBeInTheDocument();
  });

  it("keeps the last validated window visible with a disconnected warning after a poll failure", async () => {
    vi.useFakeTimers();
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(usageSnapshotFixture))
      .mockRejectedValueOnce(new Error("private transport detail"));
    render(<UsageView active />);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      screen.getByRole("heading", { name: /Usage overview/ }),
    ).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(screen.getByRole("status")).toHaveTextContent(
      "The last validated historical snapshot remains visible while retrying.",
    );
    expect(
      screen.getByRole("heading", { name: /Usage overview/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(/private transport detail/),
    ).not.toBeInTheDocument();
  });

  it("polls only while active and stops its timer when leaving the Usage view", async () => {
    vi.useFakeTimers();
    const { rerender } = render(<UsageView active={false} />);
    expect(fetch).not.toHaveBeenCalled();

    rerender(<UsageView active />);
    expect(fetch).toHaveBeenCalledTimes(1);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      screen.getByRole("heading", { name: /Usage overview/ }),
    ).toBeInTheDocument();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(30_000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    });
    rerender(<UsageView active={false} />);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000);
    });
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("aborts a pending usage request when the view is deactivated", () => {
    const signals: AbortSignal[] = [];
    vi.mocked(fetch).mockImplementation((_input, init) => {
      if (init?.signal) signals.push(init.signal);
      return new Promise<Response>(() => {});
    });
    const { rerender } = render(<UsageView active />);
    expect(signals).toHaveLength(1);
    rerender(<UsageView active={false} />);
    expect(signals[0]?.aborted).toBe(true);
  });
});

describe("subscription responses on the Usage view", () => {
  const sub = (events: number, output: number) => ({
    events,
    tokens: { input: 0, output, cacheRead: 0, cacheWrite: 0 },
    missing: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
    writes: {},
    knownCostUSD: "0",
    costUSD: "0" as string | null,
    pricedEvents: 0,
    unpricedEvents: 0,
  });

  function withSubscription(events: number): UsageSnapshot {
    const snapshot = structuredClone(usageSnapshotFixture);
    for (const window of Object.values(snapshot.windows!)) {
      window.subscription = sub(events, 500 * events);
      window.byModel[0]!.subscription = sub(events, 500 * events);
      window.byModel[1]!.subscription = sub(0, 0);
    }
    return snapshot;
  }

  it("counts subscription in tokens for the window and its model group, with no dollar figure", async () => {
    const snapshot = withSubscription(4);
    expect(parseUsageSnapshot(snapshot)).not.toBeNull();
    vi.mocked(fetch).mockResolvedValue(jsonResponse(snapshot));
    render(<UsageView active />);
    const lines = await screen.findAllByText(/^Subscription \(not priced\):/);
    expect(lines.map((el) => el.textContent)).toEqual([
      "Subscription (not priced): 4 responses, 2,000 tokens",
      "Subscription (not priced): 4 responses, 2,000 tokens",
    ]);
    for (const el of lines) expect(el.textContent).not.toContain("$");
  });

  it("hides the line at zero and when the service omits it", async () => {
    vi.mocked(fetch).mockResolvedValue(jsonResponse(withSubscription(0)));
    const { unmount } = render(<UsageView active />);
    await screen.findByRole("heading", { name: /Usage overview/ });
    expect(screen.queryByText(/Subscription \(not priced\)/)).toBeNull();
    unmount();
    vi.mocked(fetch).mockResolvedValue(jsonResponse(usageSnapshotFixture));
    render(<UsageView active />);
    await screen.findByRole("heading", { name: /Usage overview/ });
    expect(screen.queryByText(/Subscription \(not priced\)/)).toBeNull();
  });

  it("shows the GitHub Copilot estimate beside subscription tokens, apart from the metered cost", async () => {
    const snapshot = withSubscription(4);
    const metered = snapshot.windows!.today.pricing.knownCostUSD;
    for (const window of Object.values(snapshot.windows!)) {
      window.subscription = {
        ...sub(4, 2000),
        knownCostUSD: "0.0213",
        costUSD: null,
        pricedEvents: 2,
        unpricedEvents: 1,
      };
      window.byModel[0]!.subscription = {
        ...sub(2, 1000),
        knownCostUSD: "0.0213",
        costUSD: "0.0213",
        pricedEvents: 2,
      };
    }
    expect(parseUsageSnapshot(snapshot)).not.toBeNull();
    expect(snapshot.windows!.today.pricing.knownCostUSD).toBe(metered);
    vi.mocked(fetch).mockResolvedValue(jsonResponse(snapshot));
    render(<UsageView active />);
    const lines = await screen.findAllByText(/^Subscription:/);
    expect(lines.map((el) => el.textContent)).toEqual([
      "Subscription: 4 responses, 2,000 tokens; GitHub Copilot estimate $0.0213 (partial: 1 unpriced), not in the metered cost",
      "Subscription: 2 responses, 1,000 tokens; GitHub Copilot estimate $0.0213, not in the metered cost",
    ]);
  });

  it("rejects a subscription estimate that claims completeness with an unpriced response", () => {
    const snapshot = withSubscription(4);
    snapshot.windows!.today.subscription = {
      ...sub(4, 2000),
      knownCostUSD: "0.01",
      costUSD: "0.01",
      pricedEvents: 2,
      unpricedEvents: 1,
    };
    expect(parseUsageSnapshot(snapshot)).toBeNull();
    snapshot.windows!.today.subscription = {
      ...sub(4, 2000),
      knownCostUSD: "0.01",
      costUSD: "0.02",
      pricedEvents: 2,
    };
    expect(parseUsageSnapshot(snapshot)).toBeNull();
    snapshot.windows!.today.subscription = { ...sub(1, 10), pricedEvents: 2 };
    expect(parseUsageSnapshot(snapshot)).toBeNull();
  });

  it("does not call a window with only subscription responses empty", async () => {
    const snapshot = emptyUsageSnapshot();
    snapshot.windows!.today.subscription = sub(2, 10);
    vi.mocked(fetch).mockResolvedValue(jsonResponse(snapshot));
    render(<UsageView active />);
    expect(
      await screen.findByText(
        "Subscription (not priced): 2 responses, 10 tokens",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText("No recorded usage in this window.")).toBeNull();
  });
});
