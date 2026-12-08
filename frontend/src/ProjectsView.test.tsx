import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ProjectsView } from "./ProjectsView";
import { emptyScope } from "./urlState";

function mockEnvelope(data: unknown) {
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
    grain: "transcript",
    n: 2,
    n_unit: "rows",
    rate_card_version: "2026-12-01",
    subscription_model_version: "sub-v1",
    tag_scope: [],
  };
}

describe("ProjectsView", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("renders canonical project totals, unknown cost as 'unknown', and toggles project scope on row click", async () => {
    const payload = {
      window: { since: "2026-12-07T12:00:00Z", as_of: "2026-12-08T12:00:00Z" },
      total_blended_cost: 12.5,
      known_cost: 12.5,
      unknown_rows: 1,
      sessions: 4,
      rows_without_session: 0,
      delta_basis: "previous_equal_window",
      rows: [
        {
          repo: "alpha",
          blended_cost: 12.5,
          actual_cost: 10.0,
          shadow_cost: 2.5,
          tokens_in: 50000,
          tokens_out: 10000,
          sessions: 3,
          share_pct: 100,
          delta_pct: 15.2,
          dominant_model: "claude-sonnet-4-5",
        },
        {
          repo: "beta",
          blended_cost: null,
          actual_cost: null,
          shadow_cost: null,
          tokens_in: 2000,
          tokens_out: 500,
          sessions: 1,
          share_pct: null,
          delta_pct: null,
          delta_null_reason: "unknown_cost",
          dominant_model: "unpriced-model",
        },
      ],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(payload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    const onSelectProject = vi.fn();
    render(
      <ProjectsView scope={emptyScope()} onSelectProject={onSelectProject} />,
    );

    await waitFor(() => {
      expect(screen.getByText("alpha")).toBeInTheDocument();
    });

    expect(screen.getAllByText("$12.50").length).toBeGreaterThanOrEqual(2);
    expect(screen.getAllByText("unknown").length).toBeGreaterThanOrEqual(2);
    expect(screen.getByText(/Unpriced projects/)).toHaveTextContent("beta");

    fireEvent.click(screen.getByText("alpha"));
    expect(onSelectProject).toHaveBeenCalledWith("alpha");
  });

  it("does not trigger project selection when clicking NumberExplain in the blended cost column", async () => {
    const payload = {
      window: { since: "2026-12-07T12:00:00Z", as_of: "2026-12-08T12:00:00Z" },
      total_blended_cost: 12.5,
      known_cost: 12.5,
      unknown_rows: 0,
      sessions: 3,
      rows_without_session: 0,
      delta_basis: "previous_equal_window",
      rows: [
        {
          repo: "alpha",
          blended_cost: 12.5,
          actual_cost: 10.0,
          shadow_cost: 2.5,
          tokens_in: 50000,
          tokens_out: 10000,
          sessions: 3,
          share_pct: 100,
          delta_pct: 15.2,
          dominant_model: "claude-sonnet-4-5",
        },
      ],
    };

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify(mockEnvelope(payload)), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    const onSelectProject = vi.fn();
    render(
      <ProjectsView scope={emptyScope()} onSelectProject={onSelectProject} />,
    );

    await waitFor(() => {
      expect(screen.getByText("alpha")).toBeInTheDocument();
    });

    const tableCellButton = screen
      .getByRole("table", { name: "Projects ranking" })
      .querySelector("button.tb-number-explain-trigger");
    expect(tableCellButton).toBeTruthy();

    fireEvent.click(tableCellButton!);
    expect(onSelectProject).not.toHaveBeenCalled();
    expect(tableCellButton).toHaveAttribute("aria-expanded", "true");
  });

  it("renders empty state with provenance line intact and no all-zero KPI cards when there are no rows in window", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify(
            mockEnvelope({
              window: {},
              total_blended_cost: null,
              known_cost: 0,
              unknown_rows: 0,
              sessions: 0,
              rows_without_session: 0,
              delta_basis: "previous_equal_window",
              rows: [],
            }),
          ),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      ),
    );

    render(<ProjectsView scope={emptyScope()} onSelectProject={vi.fn()} />);

    await waitFor(() => {
      expect(screen.getByText("No activity in window.")).toBeInTheDocument();
    });

    expect(screen.queryByText("Total blended cost")).not.toBeInTheDocument();
    expect(screen.queryByText("Known cost")).not.toBeInTheDocument();
    expect(screen.queryByText("0 sessions")).not.toBeInTheDocument();
    expect(screen.getByText(/transcript/)).toBeInTheDocument();
  });
});
