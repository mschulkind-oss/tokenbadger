import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CoordinationView } from "./CoordinationView";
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
    grain: "workflow_agent",
    n: 1,
    n_unit: "lanes",
    rate_card_version: "2026-12-01",
    subscription_model_version: "sub-v1",
    tag_scope: [],
  };
}

describe("CoordinationView", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders unified rollups, unlinked worker disclosure, and expands run lane trees in place", async () => {
    const rollupsPayload = {
      window: {},
      rollups: {
        runs: 2,
        agents_median: 3.0,
        agents_p90: 4.0,
        agents_n: 2,
        peak: 4,
        peak_at: "2026-12-08T10:30:00Z",
        peak_source: "run_lane_intervals_v2",
        coordinator_pct: 25.0,
        worker_pct: 75.0,
        split_tokens: 40000,
        role_unknown_tokens: 2000,
        role_unknown_runs: 1,
        role_source: "sdk_root_vs_child_frame",
        retry_rate_pct: 5.0,
        retries: 1,
        retry_unknown: 0,
        eligible_calls: 20,
        excluded_conflicts: 1,
        excluded_replays: 0,
        outcome_ok: 18,
        outcome_error: 1,
        outcome_abandoned: 1,
        outcome_unknown: 0,
        outcome_ok_pct: 90,
        outcome_error_pct: 5,
        outcome_abandoned_pct: 5,
        outcome_unknown_pct: 0,
        outcome_basis: "closed_without_error",
        denominator_split: "sdk_frame_ancestry",
        denominator_retry: "paired_distinct_invocations",
        denominator_outcome: "paired_observations",
        denominator_runs: "runs_in_window",
      },
      projects: [
        {
          project: "alpha",
          runs: 2,
          tokens: 42000,
          blended_cost: 2.4,
          share_pct: 100,
          retry_rate_pct: 5.0,
        },
      ],
      empty: false,
    };

    const runsPayload = {
      window: {},
      runs: [
        {
          run_key: "run-alpha-1",
          project: "alpha",
          started: "2026-12-08T10:00:00Z",
          agents: 3,
          tokens: {
            input: 30000,
            output: 10000,
            cache_read: 5000,
            cache_write: 1000,
            reasoning: 0,
            total: 40000,
          },
          cost: { blended_usd: 2.4, actual_usd: 2.4, shadow_usd: 0 },
          retries: 1,
          outcome: "ok",
          unattributed_lanes: 2,
          partial: true,
          lanes: [
            {
              agent_key: "agent-worker-1",
              agent_index: 1,
              session_key: "0123456789abcdef01234567",
              model: "claude-sonnet-4-5",
              tokens: {
                input: 15000,
                output: 5000,
                cache_read: 2000,
                cache_write: 0,
                reasoning: 0,
                total: 20000,
              },
              cost: { blended_usd: null, actual_usd: null, shadow_usd: null, null_reason: "rate_unknown" },
              retries: 0,
              outcome: "ok",
              sdk_crosscheck_tokens: 19800,
            },
          ],
        },
      ],
      empty: false,
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("/api/v1/coordination/runs")) {
          return Promise.resolve(
            new Response(JSON.stringify(mockEnvelope(runsPayload)), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            }),
          );
        }
        return Promise.resolve(
          new Response(JSON.stringify(mockEnvelope(rollupsPayload)), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }),
    );

    render(<CoordinationView scope={emptyScope()} />);

    await waitFor(() => {
      expect(screen.getByText("run-alpha-1")).toBeInTheDocument();
    });

    expect(screen.getByText(/Unlinked worker disclosure/)).toBeInTheDocument();
    expect(
      screen.getByText(/2 unattributed worker lane\(s\)/),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByText("run-alpha-1"));
    expect(screen.getByText("agent-worker-1")).toBeInTheDocument();
    expect(screen.getByText("0123456789abcdef01234567")).toBeInTheDocument();
    expect(screen.getByText("unknown (rate_unknown)")).toBeInTheDocument();

    fireEvent.click(screen.getByText("run-alpha-1"));
    expect(screen.queryByText("agent-worker-1")).not.toBeInTheDocument();

    // Keyboard accessibility on expandable run row
    const runRow = screen.getByText("run-alpha-1").closest("tr")!;
    expect(runRow).toHaveAttribute("tabIndex", "0");
    fireEvent.keyDown(runRow, { key: "Enter" });
    expect(screen.getByText("agent-worker-1")).toBeInTheDocument();
  });

  it("handles undefined agents_median and agents_p90 without crashing", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string) => {
        if (url.includes("/api/v1/coordination/runs")) {
          return Promise.resolve(
            new Response(
              JSON.stringify(mockEnvelope({ runs: [], empty: true })),
              { status: 200, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify(
              mockEnvelope({
                rollups: {
                  runs: 1,
                  agents_median: undefined,
                  agents_p90: undefined,
                  agents_n: 0,
                  peak: 1,
                  peak_at: "2026-12-08T10:00:00Z",
                  peak_source: "session_intervals",
                  coordinator_pct: 100,
                  worker_pct: 0,
                  role_unknown_runs: 0,
                  role_source: "metadata",
                  retries: 0,
                  eligible_calls: 1,
                  retry_rate_pct: 0,
                  excluded_conflicts: 0,
                  outcome_ok: 1,
                  outcome_error: 0,
                  outcome_abandoned: 0,
                  outcome_basis: "session_end",
                  denominator_runs: "runs_with_intervals",
                },
                projects: [],
                empty: false,
              }),
            ),
            { status: 200, headers: { "Content-Type": "application/json" } },
          ),
        );
      }),
    );

    render(<CoordinationView scope={emptyScope()} />);
    expect(await screen.findByText("Agents / run")).toBeInTheDocument();
  });

  it("fetches lanes with AbortSignal, shows loading and error+retry, and clears on scope change", async () => {
    const rollupsPayload = {
      window: {},
      rollups: {
        runs: 1,
        agents_median: 2.0,
        agents_p90: 2.0,
        agents_n: 1,
        peak: 2,
        peak_at: "2026-12-08T10:30:00Z",
        peak_source: "run_lane_intervals_v2",
        coordinator_pct: 50,
        worker_pct: 50,
        split_tokens: 1000,
        role_unknown_tokens: 0,
        role_unknown_runs: 0,
        role_source: "sdk_root_vs_child_frame",
        retry_rate_pct: 0,
        retries: 0,
        retry_unknown: 0,
        eligible_calls: 2,
        excluded_conflicts: 0,
        excluded_replays: 0,
        outcome_ok: 1,
        outcome_error: 0,
        outcome_abandoned: 0,
        outcome_unknown: 0,
        outcome_ok_pct: 100,
        outcome_error_pct: 0,
        outcome_abandoned_pct: 0,
        outcome_unknown_pct: 0,
        outcome_basis: "closed_without_error",
        denominator_split: "sdk_frame_ancestry",
        denominator_retry: "paired_distinct_invocations",
        denominator_outcome: "paired_observations",
        denominator_runs: "runs_in_window",
      },
      projects: [],
      empty: false,
    };

    const runsPayload = {
      window: {},
      runs: [
        {
          run_key: "run-lazy-1",
          project: "alpha",
          started: "2026-12-08T10:00:00Z",
          agents: 2,
          tokens: {
            input: 1000,
            output: 200,
            cache_read: 0,
            cache_write: 0,
            reasoning: 0,
            total: 1200,
          },
          cost: { blended_usd: 0.5, actual_usd: 0.5, shadow_usd: 0 },
          retries: 0,
          outcome: "ok",
          unattributed_lanes: 0,
          partial: false,
          lanes: [],
        },
      ],
      empty: false,
    };

    let laneAttempts = 0;
    const laneSignals: AbortSignal[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation((url: string, init?: RequestInit) => {
        if (url.includes("/lanes")) {
          laneAttempts += 1;
          if (init?.signal) laneSignals.push(init.signal);
          if (laneAttempts === 1) {
            return Promise.resolve(
              new Response(JSON.stringify({ error: "boom" }), {
                status: 500,
                headers: { "Content-Type": "application/json" },
              }),
            );
          }
          return Promise.resolve(
            new Response(
              JSON.stringify(
                mockEnvelope({
                  lanes: [
                    {
                      agent_key: "agent-lazy-worker",
                      agent_index: 1,
                      session_key: "0123456789abcdef01234567",
                      model: "claude-sonnet-4-5",
                      tokens: {
                        input: 500,
                        output: 100,
                        cache_read: 0,
                        cache_write: 0,
                        reasoning: 0,
                        total: 600,
                      },
                      cost: { blended_usd: 0.25, actual_usd: 0.25, shadow_usd: 0 },
                      retries: 0,
                      outcome: "ok",
                    },
                  ],
                }),
              ),
              { status: 200, headers: { "Content-Type": "application/json" } },
            ),
          );
        }
        if (url.includes("/api/v1/coordination/runs")) {
          return Promise.resolve(
            new Response(JSON.stringify(mockEnvelope(runsPayload)), {
              status: 200,
              headers: { "Content-Type": "application/json" },
            }),
          );
        }
        return Promise.resolve(
          new Response(JSON.stringify(mockEnvelope(rollupsPayload)), {
            status: 200,
            headers: { "Content-Type": "application/json" },
          }),
        );
      }),
    );

    const { rerender } = render(<CoordinationView scope={emptyScope()} />);
    expect(await screen.findByText("run-lazy-1")).toBeInTheDocument();

    fireEvent.click(screen.getByText("run-lazy-1"));
    expect(await screen.findByText(/Failed to load lanes/)).toBeInTheDocument();
    expect(laneSignals).toHaveLength(1);

    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("agent-lazy-worker")).toBeInTheDocument();

    rerender(
      <CoordinationView scope={{ ...emptyScope(), range: "7d" }} />,
    );
    await waitFor(() => {
      expect(screen.queryByText("agent-lazy-worker")).not.toBeInTheDocument();
    });
  });
});
