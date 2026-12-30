import { foldShareSegments, type ShareSegment } from "./constants";

export type { ShareSegment };

export type ShareBarProps =
  | {
      segments: ShareSegment[];
      topN?: number;
      height?: number;
      ariaLabel?: string;
      pct?: never;
      tone?: never;
    }
  | {
      pct: number | null | undefined;
      height?: number;
      ariaLabel?: string;
      tone?: "accent" | "metered" | "plan" | "cache";
      segments?: never;
      topN?: never;
    };

const DEFAULT_PALETTE = [
  "var(--tb-accent)",
  "var(--tb-metered)",
  "var(--tb-plan)",
  "var(--tb-cache)",
  "#d97706",
  "#059669",
  "#db2777",
  "#4f46e5",
];

const OTHER_COLOR = "var(--tb-ink-subtle)";

export function ShareBar(props: ShareBarProps) {
  const height = props.height ?? 8;

  if ("pct" in props && props.pct !== undefined) {
    const raw = props.pct;
    const isKnown = typeof raw === "number" && Number.isFinite(raw);
    const clamped = isKnown ? Math.max(0, Math.min(100, raw)) : 0;
    const fillVar =
      props.tone === "metered"
        ? "var(--tb-metered)"
        : props.tone === "plan"
          ? "var(--tb-plan)"
          : props.tone === "cache"
            ? "var(--tb-cache)"
            : "var(--tb-accent)";
    return (
      <svg
        width="100%"
        height={height}
        viewBox={`0 0 100 ${height}`}
        preserveAspectRatio="none"
        role="img"
        aria-label={
          props.ariaLabel ??
          (isKnown ? `${clamped.toFixed(1)}% share` : "unknown share")
        }
        style={{ display: "block", borderRadius: "2px", overflow: "hidden" }}
      >
        <rect
          x={0}
          y={0}
          width={100}
          height={height}
          fill="var(--tb-surface-subtle)"
        />
        {clamped > 0 && (
          <rect x={0} y={0} width={clamped} height={height} fill={fillVar} />
        )}
      </svg>
    );
  }

  const folded = foldShareSegments(props.segments ?? [], props.topN);
  const total = folded.reduce((acc, s) => acc + s.value, 0);
  if (total <= 0) {
    return (
      <svg
        width="100%"
        height={height}
        viewBox={`0 0 100 ${height}`}
        preserveAspectRatio="none"
        role="img"
        aria-label={props.ariaLabel ?? "Empty share bar"}
        style={{ display: "block", borderRadius: "2px" }}
      >
        <rect
          x={0}
          y={0}
          width={100}
          height={height}
          fill="var(--tb-surface-subtle)"
        />
      </svg>
    );
  }

  const rects = folded.reduce<
    Array<{ seg: ShareSegment; x: number; width: number; color: string }>
  >((acc, seg, idx) => {
    const prev = acc[acc.length - 1];
    const x = prev ? prev.x + prev.width : 0;
    const width = (seg.value / total) * 100;
    const color =
      seg.color ?? DEFAULT_PALETTE[idx % DEFAULT_PALETTE.length] ?? OTHER_COLOR;
    acc.push({ seg, x, width, color });
    return acc;
  }, []);

  return (
    <svg
      width="100%"
      height={height}
      viewBox={`0 0 100 ${height}`}
      preserveAspectRatio="none"
      role="img"
      aria-label={
        props.ariaLabel ??
        folded.map((s) => `${s.label}: ${s.value}`).join(", ")
      }
      style={{ display: "block", borderRadius: "2px", overflow: "hidden" }}
    >
      {rects.map(({ seg, x, width, color }) => (
        <rect
          key={seg.key}
          x={x}
          y={0}
          width={width}
          height={height}
          fill={color}
        >
          <title>
            {seg.label} ({((seg.value / total) * 100).toFixed(1)}%)
          </title>
        </rect>
      ))}
    </svg>
  );
}
