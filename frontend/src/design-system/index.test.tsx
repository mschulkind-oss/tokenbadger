import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  DataTable,
  FreshnessStrip,
  KpiStrip,
  NumberExplain,
  PD,
  ProvenanceLine,
  ShareBar,
  Sparkline,
  SurfaceState,
  foldShareSegments,
  formatCost,
  formatPercent,
  formatShortDate,
  formatTimeHHMM,
  formatTokens,
} from "./index";

afterEach(() => {
  cleanup();
});

describe("design-system constants and honest formatters", () => {
  it("exposes settled PD constants and renders unknown instead of $0 or 0%", () => {
    expect(PD.SINCE_LAST_SEEN_FLOOR_HOURS).toBe(8);
    expect(PD.SMALL_SESSION_OUTPUT_FLOOR).toBe(1000);
    expect(PD.SHARE_BAR_TOP_N).toBe(8);
    expect(PD.TODAY_TABLE_TOP_N).toBe(12);
    expect(PD.UNKNOWN_LABEL).toBe("unknown");

    expect(formatCost(null)).toBe("unknown");
    expect(formatCost(undefined)).toBe("unknown");
    expect(formatCost(Number.NaN)).toBe("unknown");
    expect(formatCost(0)).toBe("$0.00");
    expect(formatCost(12.345)).toBe("$12.35");
    expect(formatCost(-12.5)).toBe("-$12.50");
    expect(formatCost(-125.4)).toBe("-$125");
    expect(formatCost(-0.0042)).toBe("-$0.0042");
    expect(formatCost(-0)).toBe("$0.00");

    // Timestamps use America/New_York by default (EDT = UTC-4 in Oct, EST = UTC-5 in Dec)
    expect(formatTimeHHMM("2026-10-13T14:30:00Z")).toBe("10:30");
    expect(formatTimeHHMM("2026-12-08T04:15:00Z")).toBe("23:15");
    expect(formatShortDate("2026-12-08T04:15:00Z")).toBe("Dec 7");

    expect(formatPercent(null)).toBe("unknown");
    expect(formatPercent(42.34)).toBe("42.3%");

    expect(formatTokens(undefined)).toBe("unknown");
    expect(formatTokens(1_500_000)).toBe("1.50M");
  });
});

describe("KpiStrip and NumberExplain", () => {
  it("renders tabular-nums KPI figures and NumberExplain hover/click breakdown", () => {
    const onExplore = vi.fn();
    render(
      <KpiStrip
        items={[
          {
            id: "blended",
            label: "Blended total",
            value: (
              <NumberExplain
                summary="Actual $4.20 + shadow $8.10"
                inputs={[
                  { label: "Actual billed", value: "$4.20" },
                  { label: "Plan shadow", value: "$8.10" },
                ]}
                rateCardVersion="2026-11"
                subscriptionModelVersion="claude-max-v2"
                onExplore={onExplore}
              >
                $12.30
              </NumberExplain>
            ),
            subtext: "blended",
          },
          {
            id: "responses",
            label: "Responses",
            value: "42",
          },
        ]}
      />,
    );

    const trigger = screen.getByRole("button", { name: "$12.30" });
    expect(trigger).toHaveClass("tb-num");
    expect(trigger).toHaveAttribute("aria-expanded", "false");

    fireEvent.mouseEnter(trigger.parentElement!);
    expect(screen.getByRole("tooltip")).toHaveTextContent(
      "Actual $4.20 + shadow $8.10",
    );

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const dialog = screen.getByRole("dialog", { name: "Number explanation" });
    expect(dialog).toHaveTextContent("Actual billed");
    expect(dialog).toHaveTextContent("$4.20");
    expect(dialog).toHaveTextContent("rate card: 2026-11");
    expect(dialog).toHaveTextContent("plan model: claude-max-v2");

    fireEvent.click(screen.getByRole("button", { name: "Explore" }));
    expect(onExplore).toHaveBeenCalledTimes(1);
  });
});

describe("ProvenanceLine and FreshnessStrip", () => {
  it("renders window, tag scope, grain, n, partial, and stale sources", () => {
    render(
      <>
        <ProvenanceLine
          windowLabel="24h"
          tagScope={["prod"]}
          grain="sdk"
          n={18}
          nUnit="sessions"
          partial
          warningsCount={2}
        />
        <FreshnessStrip
          mode="offline"
          asOf="2026-10-13T14:30:00Z"
          coveragePct={85}
          partial
          reconnecting
          stale={[
            {
              source: "generations",
              newest: "2026-10-13T12:00:00Z",
              bound_hours: 2,
            },
          ]}
        />
      </>,
    );

    const prov = screen.getByLabelText("Provenance");
    expect(prov).toHaveTextContent(
      "24h · tags: prod · grain: sdk · n=18 sessions",
    );
    expect(prov).toHaveTextContent("partial");
    expect(prov).toHaveTextContent("2 warnings");

    const fresh = screen.getByRole("status", { name: "Freshness" });
    expect(fresh).toHaveTextContent("offline");
    expect(fresh).toHaveTextContent("coverage 85%");
    expect(fresh).toHaveTextContent("reconnecting");
    expect(fresh).toHaveTextContent("generations:");
  });
});

describe("ShareBar and Sparkline", () => {
  it("folds segments beyond top-8 into Other and renders inline SVG sparkline", () => {
    const segments = Array.from({ length: 10 }, (_, idx) => ({
      key: `p${idx}`,
      label: `Project ${idx}`,
      value: 100 - idx * 5,
    }));
    const folded = foldShareSegments(segments);
    expect(folded).toHaveLength(9);
    expect(folded[8]?.label).toBe("Other");

    const { container } = render(
      <>
        <ShareBar segments={segments} ariaLabel="Project shares" />
        <Sparkline values={[0, 2, 5, 10, 4]} label="Hourly spend" />
      </>,
    );
    expect(
      screen.getByRole("img", { name: "Project shares" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "Hourly spend" }),
    ).toBeInTheDocument();
    expect(container.querySelectorAll("svg")).toHaveLength(2);
  });

  it("renders unknown share label and empty bar when pct is null", () => {
    const { container } = render(<ShareBar pct={null} />);
    const img = screen.getByRole("img", { name: "unknown share" });
    expect(img).toBeInTheDocument();
    expect(container.querySelectorAll("rect")).toHaveLength(1);
  });
});

describe("DataTable and SurfaceState", () => {
  interface Row {
    name: string;
    cost: number | null;
  }

  it("sorts columns, renders unknown for null cells, and supports row click", () => {
    const onRowClick = vi.fn();
    render(
      <DataTable<Row>
        rows={[
          { name: "alpha", cost: 2.5 },
          { name: "beta", cost: null },
          { name: "gamma", cost: 10 },
        ]}
        rowKey={(r) => r.name}
        initialSortKey="cost"
        initialSortDir="desc"
        onRowClick={onRowClick}
        columns={[
          {
            key: "name",
            label: "Name",
            sortValue: (r) => r.name,
            render: (r) => r.name,
          },
          {
            key: "cost",
            label: "Cost",
            numeric: true,
            sortValue: (r) => r.cost,
            render: (r) => (r.cost === null ? null : `$${r.cost.toFixed(2)}`),
          },
        ]}
      />,
    );

    const rows = screen.getAllByRole("row");
    expect(rows[1]).toHaveTextContent("gamma");
    expect(rows[1]).toHaveTextContent("$10.00");
    expect(rows[3]).toHaveTextContent("beta");
    expect(rows[3]).toHaveTextContent("unknown");

    fireEvent.click(rows[1]!);
    expect(onRowClick).toHaveBeenCalledWith({ name: "gamma", cost: 10 });

    fireEvent.click(screen.getByRole("button", { name: /Cost/ }));
    const ascRows = screen.getAllByRole("row");
    expect(ascRows[1]).toHaveTextContent("alpha");
  });

  it("ignores Enter and Space on interactive children inside clickable rows", () => {
    const onRowClick = vi.fn();
    const onChildClick = vi.fn();
    render(
      <DataTable<{ id: string }>
        rows={[{ id: "row-1" }]}
        rowKey={(r) => r.id}
        onRowClick={onRowClick}
        columns={[
          {
            key: "action",
            label: "Action",
            render: (r) => (
              <button type="button" onClick={onChildClick}>
                Inspect {r.id}
              </button>
            ),
          },
        ]}
      />,
    );

    const childBtn = screen.getByRole("button", { name: "Inspect row-1" });
    fireEvent.keyDown(childBtn, { key: "Enter" });
    fireEvent.keyDown(childBtn, { key: " " });
    expect(onRowClick).not.toHaveBeenCalled();

    const row = screen.getAllByRole("row")[1]!;
    fireEvent.keyDown(row, { key: "Enter" });
    expect(onRowClick).toHaveBeenCalledTimes(1);
  });

  it("renders SurfaceState error with retry button", () => {
    const onRetry = vi.fn();
    render(
      <SurfaceState
        kind="error"
        title="Query timed out"
        message="Showing stale data from 10:00."
        staleData
        onRetry={onRetry}
      />,
    );

    expect(screen.getByRole("alert")).toHaveTextContent("Query timed out");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});
