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
  });
});
