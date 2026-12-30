import { useEffect, useRef } from "react";
import * as echarts from "echarts/core";
import type { EChartsCoreOption, EChartsType } from "echarts/core";
import { BarChart, LineChart } from "echarts/charts";
import {
  GridComponent,
  LegendComponent,
  MarkAreaComponent,
  TooltipComponent,
} from "echarts/components";
import { CanvasRenderer } from "echarts/renderers";

echarts.use([
  LineChart,
  BarChart,
  TooltipComponent,
  GridComponent,
  MarkAreaComponent,
  LegendComponent,
  CanvasRenderer,
]);

export interface EChartProps {
  option: EChartsCoreOption;
  height?: number;
  ariaLabel?: string;
  className?: string;
}

export function EChart({
  option,
  height = 240,
  ariaLabel,
  className = "",
}: EChartProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;

    const probe = document.createElement("canvas");
    if (typeof probe.getContext !== "function" || !probe.getContext("2d")) {
      return;
    }

    let chart: EChartsType | null = null;
    try {
      chart = echarts.init(el, undefined, { renderer: "canvas" });
      instanceRef.current = chart;
    } catch {
      instanceRef.current = null;
    }

    let ro: ResizeObserver | null = null;
    if (chart && typeof ResizeObserver !== "undefined") {
      ro = new ResizeObserver(() => {
        chart?.resize();
      });
      ro.observe(el);
    }

    return () => {
      ro?.disconnect();
      if (chart) {
        try {
          chart.dispose();
        } catch {
          // ignore disposal errors in headless environments
        }
      }
      instanceRef.current = null;
    };
  }, []);

  useEffect(() => {
    const chart = instanceRef.current;
    if (!chart) return;
    try {
      chart.setOption(option, { notMerge: true });
    } catch {
      // ignore option errors in headless environments
    }
  }, [option]);

  return (
    <div
      ref={hostRef}
      role="img"
      aria-label={ariaLabel}
      className={`tb-echart ${className}`.trim()}
      data-echart="true"
      style={{ width: "100%", height: `${height}px` }}
    />
  );
}
