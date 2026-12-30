import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SessionDetailView } from "./SessionDetailView";
import { emptyScope } from "./urlState";

function mockEnvelope(data: unknown) {
  return {
    data,
    coverage: [],
    warnings: [],
    stale: [],
    matched: 1,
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
    grain: "sdk",
    n: 1,
    n_unit: "rows",
    rate_card_version: "2026-12-01",
    subscription_model_version: "sub-v1",
    tag_scope: [],
  };
}

describe("SessionDetailView", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders vitals-only session detail and invokes onBack to preserve prior scope and scroll", async () => {
    const detailPayload = {
      header: {
        session_key: "0123456789abcdef01234567",
        project: "alpha",
        models: ["claude-sonnet-4-5"],
        started: "2026-12-08T10:00:00Z",
        ended: "2026-12-08T10:15:00Z",
        tokens: {
          input: 10000,
          output: 2000,
          cache_read: 4000,
          cache_write: 500,
          reasoning: 0,
          total: 12000,
        },
        cache: { pct: 40.0 },
        cost: { blended_usd: 0.42, actual_usd: 0.42, shadow_usd: 0 },
        grain: "sdk",
        rows: 2,
      },
      requests: [
        {
          time: "2026-12-08T10:05:00Z",
          model: "claude-sonnet-4-5",
          provider: "anthropic",
          tokens: 6000,
          cache_read: 2000,
          completed_ms: 1200,
          decode_rate_tok_s: 48.5,
          grain: "sdk",
        },
        {
          time: "2026-12-08T10:10:00Z",
          model: "claude-sonnet-4-5",
          provider: "anthropic",
          tokens: 6000,
          cache_read: 2000,
          completed_ms: null,
          grain: "sdk",
          timing_na_reason: "grain",
        },
      ],
      lanes: [],
      unattributed_lanes: [
        {
          agent_key: "agent-unlinked",
          agent_index: 2,
          run_key: "run-1",
          model: "claude-sonnet-4-5",
          tokens: {
            input: 1000,
            output: 200,
            cache_read: 0,
            cache_write: 0,
            reasoning: 0,
            total: 1200,
          },
          cost: { blended_usd: null, actual_usd: null, shadow_usd: null },
          outcome: "ok",
          attributed: false,
          label: "unattributed",
        },
      ],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(detailPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    const onBack = vi.fn();
    render(
      <SessionDetailView
        sessionKey="0123456789abcdef01234567"
        scope={emptyScope()}
        onBack={onBack}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("alpha")).toBeInTheDocument();
    });

    expect(screen.getByText("$0.42")).toBeInTheDocument();
    expect(screen.getByText("40.0%")).toBeInTheDocument();
    expect(screen.getByText(/\[sdk\] 48\.5 tok\/s/)).toBeInTheDocument();
    expect(screen.getByText(/timing n\/a \(grain\)/)).toBeInTheDocument();
    expect(
      screen.getByText(/agent-unlinked \(unattributed\)/),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Back/ }));
    expect(onBack).toHaveBeenCalledTimes(1);
  });

  it("clears previous session detail and error when sessionKey changes", async () => {
    const detailA = {
      header: {
        session_key: "aaaa1111bbbb2222cccc3333",
        project: "project-alpha",
        models: ["claude-sonnet-4-5"],
        started: "2026-12-08T10:00:00Z",
        ended: "2026-12-08T10:15:00Z",
        tokens: {
          input: 1000,
          output: 200,
          cache_read: 0,
          cache_write: 0,
          reasoning: 0,
          total: 1200,
        },
        cache: { pct: 0 },
        cost: { blended_usd: 0.12, actual_usd: 0.12, shadow_usd: 0 },
        grain: "sdk",
        rows: 1,
      },
      requests: [],
      lanes: [],
      unattributed_lanes: [],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("aaaa1111bbbb2222cccc3333")) {
          return Promise.resolve(
            new Response(JSON.stringify(mockEnvelope(detailA)), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            }),
          );
        }
        return Promise.resolve(
          new Response(JSON.stringify({ error: "not_found" }), {
            status: 404,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }),
    );

    const { rerender } = render(
      <SessionDetailView
        sessionKey="aaaa1111bbbb2222cccc3333"
        scope={emptyScope()}
        onBack={vi.fn()}
      />,
    );

    expect(await screen.findByText("project-alpha")).toBeInTheDocument();

    rerender(
      <SessionDetailView
        sessionKey="dddd4444eeee5555ffff6666"
        scope={emptyScope()}
        onBack={vi.fn()}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText("Failed to load session vitals"),
      ).toBeInTheDocument();
    });
    expect(screen.queryByText("project-alpha")).not.toBeInTheDocument();
    expect(screen.queryByText("$0.12")).not.toBeInTheDocument();
  });

  it("renders list mode, forwards ?at= from hash, and discloses rows_without_session", async () => {
    window.location.hash = "#/sessions?at=2026-12-08T10:30:00Z";
    const listPayload = {
      window: { since: "2026-12-08T00:00:00Z", as_of: "2026-12-08T12:00:00Z" },
      at: "2026-12-08T10:30:00Z",
      rows: [
        {
          session_key: "0123456789abcdef01234567",
          project: "alpha",
          models: ["claude-sonnet-4-5"],
          tokens: 12000,
          cost: { blended_usd: 0.42, actual_usd: 0.42, shadow_usd: 0 },
          outcome: "ok",
        },
      ],
      rows_without_session: 7,
      empty: false,
    };

    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify(mockEnvelope(listPayload)), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(<SessionDetailView scope={emptyScope()} onBack={vi.fn()} />);

    expect(
      await screen.findByText("0123456789abcdef01234567"),
    ).toBeInTheDocument();
    expect(
      screen.getByText("7 rows without a session key excluded."),
    ).toBeInTheDocument();
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining("at=2026-12-08T10%3A30%3A00Z"),
      expect.anything(),
    );
    window.location.hash = "";
  });

  it("renders ttft_ms, queue_stall, compaction_prefix_break, queue_stalls, and formatted request time", async () => {
    const detailPayload = {
      header: {
        session_key: "0123456789abcdef01234567",
        project: "alpha",
        models: ["claude-sonnet-4-5"],
        tokens: {
          input: 1000,
          output: 200,
          cache_read: 0,
          cache_write: 0,
          reasoning: 0,
          total: 1200,
        },
        cache: { pct: null, null_reason: "no_cache" },
        cost: { blended_usd: 0.1, actual_usd: 0.1, shadow_usd: 0 },
        grain: "sdk",
        rows: 1,
      },
      requests: [
        {
          time: "2026-12-08T15:05:09Z",
          model: "claude-sonnet-4-5",
          provider: "anthropic",
          tokens: 1200,
          cache_read: 0,
          completed_ms: 900,
          ttft_ms: 342,
          queue_stall: true,
          compaction_prefix_break: true,
          grain: "sdk",
        },
      ],
      lanes: [],
      unattributed_lanes: [],
      queue_stalls: 2,
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(detailPayload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    render(
      <SessionDetailView
        sessionKey="0123456789abcdef01234567"
        scope={emptyScope()}
        onBack={vi.fn()}
      />,
    );

    expect(await screen.findByText(/2 queue stall\(s\)/)).toBeInTheDocument();
    expect(screen.getByText("342 ms")).toBeInTheDocument();
    expect(screen.getByText("queue stall · prefix break")).toBeInTheDocument();
    expect(
      screen.queryByText("2026-12-08T15:05:09Z"),
    ).not.toBeInTheDocument();
  });
});
