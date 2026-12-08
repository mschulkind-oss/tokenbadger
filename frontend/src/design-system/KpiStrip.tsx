import type { ReactNode } from "react";

export type KpiTone =
  "default" | "metered" | "plan" | "warning" | "error" | "muted";

export interface KpiItem {
  id?: string;
  label: string;
  value: ReactNode;
  subtext?: string;
  tone?: KpiTone;
}

export interface KpiStripProps {
  items: KpiItem[];
  ariaLabel?: string;
  className?: string;
}

export function KpiStrip({
  items,
  ariaLabel = "Key metrics",
  className = "",
}: KpiStripProps) {
  return (
    <section
      className={`tb-kpi-strip ${className}`.trim()}
      aria-label={ariaLabel}
    >
      {items.map((item, idx) => (
        <div
          key={item.id ?? `${item.label}-${idx}`}
          className="tb-kpi-item"
          data-tone={item.tone ?? "default"}
        >
          <span className="tb-kpi-label">{item.label}</span>
          <span className="tb-kpi-value tb-num">{item.value}</span>
          {item.subtext && (
            <span className="tb-kpi-subtext tb-num">{item.subtext}</span>
          )}
        </div>
      ))}
    </section>
  );
}
