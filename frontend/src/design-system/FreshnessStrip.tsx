import { formatPercent, formatShortDate, formatTimeHHMM } from "./constants";

export interface StaleSource {
  source: string;
  newest?: string | null;
  bound_hours?: number;
}

export interface FreshnessStripProps {
  mode: "live" | "offline";
  asOf?: string | null;
  coveragePct?: number | null;
  partial?: boolean;
  reconnecting?: boolean;
  stale?: StaleSource[];
  onRetry?: () => void;
  className?: string;
}

export function FreshnessStrip({
  mode,
  asOf,
  coveragePct,
  partial,
  reconnecting,
  stale,
  onRetry,
  className = "",
}: FreshnessStripProps) {
  return (
    <div
      className={`tb-freshness-strip tb-num ${className}`.trim()}
      role="status"
      aria-label="Freshness"
    >
      {asOf && <span>as of {formatTimeHHMM(asOf)}</span>}
      {typeof coveragePct === "number" && Number.isFinite(coveragePct) && (
        <span>· coverage {formatPercent(coveragePct, 0)}</span>
      )}
      <span
        className={`tb-pill ${mode === "offline" ? "tb-pill-offline" : "tb-pill-live"}`}
      >
        {mode}
      </span>
      {reconnecting && (
        <span className="tb-pill tb-pill-warning">reconnecting</span>
      )}
      {partial && <span className="tb-pill tb-pill-warning">partial</span>}
      {stale &&
        stale.length > 0 &&
        stale.map((item) => (
          <span
            key={item.source}
            className="tb-pill tb-pill-warning"
            title={
              item.newest
                ? `${item.newest}${typeof item.bound_hours === "number" ? ` (>${item.bound_hours}h)` : ""}`
                : undefined
            }
          >
            {item.source}:{" "}
            {item.newest ? formatShortDate(item.newest) : "stale"}
          </span>
        ))}
      {onRetry && (
        <button type="button" className="tb-btn" onClick={onRetry}>
          Retry
        </button>
      )}
    </div>
  );
}
