import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QuotaView } from "./QuotaView";
import { useQuota } from "./useQuota";
import type { QuotaFeed } from "./useQuota";

vi.mock("./useQuota", () => ({ useQuota: vi.fn() }));

const timestamp = "2026-10-09T12:00:00Z";

function makeFeed(): QuotaFeed {
  const current = {
    schemaVersion: 1 as const,
    id: "run-1-1",
    runId: "run-1",
    provider: "claude",
    accountKey: "claude-redacted-key",
    accountLabel: "Claude credential source 1",
    identity: "unverified" as const,
    startedAt: timestamp,
    observedAt: timestamp,
    previousSuccessAt: null,
    status: "ok" as const,
    httpStatus: 200,
    retryAfterSeconds: null,
    nextAttemptAt: "2026-10-09T12:01:00Z",
    durationSeconds: 0.2,
    windows: [
      {
        id: "five_hour",
        label: "5-hour window",
        utilizationPercent: 42.5,
        resetsAt: "2026-10-10T00:00:00Z",
        available: null,
        limit: 20,
        remaining: null,
        unit: "requests",
        reported: {
          limitDollars: 10,
          usedDollars: null,
          remainingDollars: null,
        },
      },
    ],
    edges: [
      {
        windowId: "five_hour",
        kind: "reset_changed" as const,
        utilizationDelta: null,
      },
      {
        windowId: "extra_usage",
        kind: "limit_changed" as const,
        utilizationDelta: null,
      },
    ],
    extraUsage: {
      enabled: true,
      userDisabled: false,
      spendLimitReached: false,
      utilizationPercent: 10,
      monthlyLimit: 200,
      usedCredits: 20,
      decimalPlaces: 2,
      currency: "EUR",
    },
  };
  return {
    snapshot: {
      schemaVersion: 1,
      mode: "demo",
      status: "ready",
      generatedAt: timestamp,
      accounts: [
        {
          provider: "claude",
          accountKey: current.accountKey,
          accountLabel: current.accountLabel,
          identity: "unverified",
          coverage: "supported",
          freshness: "fresh",
          latest: current,
          current,
          previous: null,
          nextAttemptAt: "2026-10-09T12:01:00Z",
        },
        {
          provider: "claude",
          accountKey: "claude-missing",
          accountLabel: "Claude credential source 2",
          identity: "unverified",
          coverage: "missing_credentials",
          freshness: "unknown",
          latest: null,
          current: null,
          previous: null,
          nextAttemptAt: null,
        },
        {
          provider: "openai",
          accountKey: "openai-unsupported",
          accountLabel: "OpenAI",
          identity: "unverified",
          coverage: "unsupported",
          freshness: "unknown",
          latest: null,
          current: null,
          previous: null,
          nextAttemptAt: null,
        },
      ],
      diagnostics: [],
      retention: { days: 7, maxObservations: 10000, truncated: false },
    },
    history: {
      schemaVersion: 1,
      mode: "demo",
      generatedAt: timestamp,
      observations: [current],
      truncated: false,
      diagnostics: [],
    },
    snapshotConnection: "disconnected",
    historyConnection: "connected",
    snapshotError:
      "Quota refresh failed. Showing the last validated snapshot while retrying.",
    historyError: null,
  };
}

beforeEach(() => {
  vi.mocked(useQuota).mockReturnValue(makeFeed());
});

afterEach(() => {
  cleanup();
});

describe("QuotaView", () => {
  it("renders known values, unknown allowance fields, reset edges, unverified amounts, and coverage gaps", () => {
    render(<QuotaView active />);
    expect(screen.getByText("Synthetic demo data")).toBeInTheDocument();
    expect(screen.getByText("42.5%")).toBeInTheDocument();
    expect(screen.getAllByText("Unknown").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText(/Observed reset/)).toBeInTheDocument();
    expect(screen.getByText("reset changed")).toBeInTheDocument();
    expect(screen.getByText("EUR")).toBeInTheDocument();
    expect(screen.getByText(/currency unverified/i)).toBeInTheDocument();
    expect(screen.getByText(/Credentials not found/)).toBeInTheDocument();
    expect(screen.getByText(/Quota source unsupported/)).toBeInTheDocument();
    expect(screen.getAllByText(/account identity unverified/).length).toBe(3);
    expect(screen.getByText(/last validated snapshot/i)).toBeInTheDocument();

    // Design-system primitives (KpiStrip, ShareBar, ProvenanceLine) & zero speculative projections
    expect(
      screen.getByRole("region", { name: "Quota coverage summary" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "5-hour window utilization" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "Extra usage threshold utilization" }),
    ).toBeInTheDocument();
    expect(screen.queryByText(/burn rate|time to exhaustion|projected/i)).not.toBeInTheDocument();
  });

  it("renders reset countdowns and offline snapshot disclosure without speculative projections", () => {
    const feed = makeFeed();
    feed.snapshot!.accounts[0]!.current!.windows[0]!.resetsAt = new Date(
      Date.now() + 3 * 3600_000 + 15 * 60_000,
    ).toISOString();
    vi.mocked(useQuota).mockReturnValue(feed);

    render(<QuotaView active mode="offline" profile="personal" />);
    expect(screen.getByText(/resets in 3h/i)).toBeInTheDocument();
    expect(
      screen.getByText(/Offline snapshot — showing retained quota observations/i),
    ).toBeInTheDocument();
    expect(screen.queryByText(/burn rate|time to exhaustion|projected/i)).not.toBeInTheDocument();
  });

  it("renders error with retry and no loading state when initial fetch fails", () => {
    const retryMock = vi.fn();
    vi.mocked(useQuota).mockReturnValue({
      snapshot: null,
      history: null,
      snapshotConnection: "disconnected",
      historyConnection: "disconnected",
      snapshotError: "Quota data is unavailable.",
      historyError: null,
      retry: retryMock,
    });

    render(<QuotaView active />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      "Quota data is unavailable.",
    );
    expect(
      screen.queryByText("Loading quota coverage…"),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(retryMock).toHaveBeenCalledTimes(1);
  });

  it("renders explicit status messages for disabled and unavailable snapshots", () => {
    const disabledFeed = makeFeed();
    disabledFeed.snapshot!.accounts = [];
    disabledFeed.snapshot!.status = "disabled";
    disabledFeed.snapshotConnection = "connected";
    disabledFeed.snapshotError = null;
    vi.mocked(useQuota).mockReturnValue(disabledFeed);

    const { rerender } = render(<QuotaView active />);
    expect(
      screen.getByText("Quota collection is disabled."),
    ).toBeInTheDocument();

    const unavailableFeed = makeFeed();
    unavailableFeed.snapshot!.accounts = [];
    unavailableFeed.snapshot!.status = "unavailable";
    unavailableFeed.snapshotConnection = "connected";
    unavailableFeed.snapshotError = null;
    vi.mocked(useQuota).mockReturnValue(unavailableFeed);

    rerender(<QuotaView active />);
    expect(
      screen.getByText("Quota data is currently unavailable."),
    ).toBeInTheDocument();
  });
});
