export interface SparklineProps {
  values: number[];
  width?: number;
  height?: number;
  label?: string;
  tone?: "accent" | "metered" | "plan" | "cache";
}

export function Sparkline({
  values,
  width = 96,
  height = 20,
  label = "Hourly trend",
  tone = "accent",
}: SparklineProps) {
  const clean = values.map((v) => (Number.isFinite(v) && v > 0 ? v : 0));
  const max = clean.length > 0 ? Math.max(...clean) : 0;
  const stroke =
    tone === "metered"
      ? "var(--tb-metered)"
      : tone === "plan"
        ? "var(--tb-plan)"
        : tone === "cache"
          ? "var(--tb-cache)"
          : "var(--tb-accent)";

  if (clean.length === 0 || max === 0) {
    const y = height - 2;
    return (
      <svg
        width={width}
        height={height}
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label={label}
      >
        <line
          x1={0}
          y1={y}
          x2={width}
          y2={y}
          stroke="var(--tb-border)"
          strokeWidth={1}
        />
      </svg>
    );
  }

  const barGap = 1;
  const barWidth = Math.max(
    1,
    (width - barGap * Math.max(0, clean.length - 1)) / clean.length,
  );

  return (
    <svg
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      role="img"
      aria-label={label}
    >
      {clean.map((val, idx) => {
        const ratio = val / max;
        // 8-level quantization matching spend today density
        const level = val === 0 ? 0 : Math.max(1, Math.ceil(ratio * 8));
        const barH = level === 0 ? 1 : Math.max(2, (level / 8) * (height - 2));
        const x = idx * (barWidth + barGap);
        const y = height - barH;
        return (
          <rect
            key={idx}
            x={x}
            y={y}
            width={barWidth}
            height={barH}
            fill={val === 0 ? "var(--tb-hairline)" : stroke}
            rx={0.5}
          />
        );
      })}
    </svg>
  );
}
