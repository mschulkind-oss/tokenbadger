import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const {
  registeredModuleCalls,
  useMock,
  initMock,
  setOptionMock,
  resizeMock,
  disposeMock,
  lineChartToken,
  barChartToken,
  tooltipToken,
  gridToken,
  markAreaToken,
  legendToken,
  canvasRendererToken,
} = vi.hoisted(() => {
  const calls: unknown[][] = [];
  return {
    registeredModuleCalls: calls,
    useMock: vi.fn((mods: unknown[]) => {
      calls.push(mods);
    }),
    initMock: vi.fn(),
    setOptionMock: vi.fn(),
    resizeMock: vi.fn(),
    disposeMock: vi.fn(),
    lineChartToken: { id: "LineChart" },
    barChartToken: { id: "BarChart" },
    tooltipToken: { id: "TooltipComponent" },
    gridToken: { id: "GridComponent" },
    markAreaToken: { id: "MarkAreaComponent" },
    legendToken: { id: "LegendComponent" },
    canvasRendererToken: { id: "CanvasRenderer" },
  };
});

vi.mock("echarts/core", () => ({
  use: useMock,
  init: initMock,
}));

vi.mock("echarts/charts", () => ({
  BarChart: barChartToken,
  LineChart: lineChartToken,
}));

vi.mock("echarts/components", () => ({
  GridComponent: gridToken,
  LegendComponent: legendToken,
  MarkAreaComponent: markAreaToken,
  TooltipComponent: tooltipToken,
}));

vi.mock("echarts/renderers", () => ({
  CanvasRenderer: canvasRendererToken,
}));

import { EChart } from "./EChart";

describe("EChart", () => {
  let resizeCallback: ResizeObserverCallback | null = null;
  const observeMock = vi.fn();
  const disconnectMock = vi.fn();

  beforeEach(() => {
    setOptionMock.mockReset();
    resizeMock.mockReset();
    disposeMock.mockReset();
    initMock.mockReset().mockReturnValue({
      setOption: setOptionMock,
      resize: resizeMock,
      dispose: disposeMock,
    });
    observeMock.mockReset();
    disconnectMock.mockReset();
    resizeCallback = null;

    class FakeResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        resizeCallback = cb;
      }
      observe = observeMock;
      unobserve = vi.fn();
      disconnect = disconnectMock;
    }

    vi.stubGlobal("ResizeObserver", FakeResizeObserver);
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("registers only the tree-shaken ECharts modules", () => {
    expect(registeredModuleCalls).toHaveLength(1);
    expect(registeredModuleCalls[0]).toEqual([
      lineChartToken,
      barChartToken,
      tooltipToken,
      gridToken,
      markAreaToken,
      legendToken,
      canvasRendererToken,
    ]);
  });

  it("skips echarts initialization when 2d canvas context is unavailable", () => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);

    render(
      <EChart
        option={{ series: [] }}
        height={180}
        ariaLabel="Empty canvas probe"
        className="custom-chart"
      />,
    );

    const host = screen.getByRole("img", { name: "Empty canvas probe" });
    expect(host).toHaveAttribute("data-echart", "true");
    expect(host).toHaveClass("tb-echart", "custom-chart");
    expect(host).toHaveStyle({ height: "180px" });
    expect(initMock).not.toHaveBeenCalled();
  });

  it("initializes canvas chart, updates options, resizes via ResizeObserver, and disposes on unmount", () => {
    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(
      {} as CanvasRenderingContext2D,
    );

    const option1 = { series: [{ type: "line", data: [1, 2, 3] }] };
    const option2 = { series: [{ type: "bar", data: [4, 5, 6] }] };

    const { rerender, unmount } = render(
      <EChart option={option1} ariaLabel="Trend chart" />,
    );

    const host = screen.getByRole("img", { name: "Trend chart" });
    expect(initMock).toHaveBeenCalledTimes(1);
    expect(initMock).toHaveBeenCalledWith(host, undefined, {
      renderer: "canvas",
    });
    expect(setOptionMock).toHaveBeenCalledWith(option1, { notMerge: true });
    expect(observeMock).toHaveBeenCalledWith(host);

    expect(resizeCallback).not.toBeNull();
    resizeCallback!([], {} as ResizeObserver);
    expect(resizeMock).toHaveBeenCalledTimes(1);

    rerender(<EChart option={option2} ariaLabel="Trend chart" />);
    expect(disposeMock).toHaveBeenCalledTimes(1);
    expect(disconnectMock).toHaveBeenCalledTimes(1);
    expect(initMock).toHaveBeenCalledTimes(2);
    expect(setOptionMock).toHaveBeenLastCalledWith(option2, { notMerge: true });

    unmount();
    expect(disposeMock).toHaveBeenCalledTimes(2);
    expect(disconnectMock).toHaveBeenCalledTimes(2);
  });
});
