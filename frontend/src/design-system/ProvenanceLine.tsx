export interface ProvenanceLineProps {
  windowLabel: string;
  tagScope?: string[];
  grain?: string;
  n?: number;
  nUnit?: string;
  rateCardVersion?: string;
  subscriptionModelVersion?: string;
  partial?: boolean;
  warningsCount?: number;
  className?: string;
}

export function ProvenanceLine({
  windowLabel,
  tagScope,
  grain,
  n,
  nUnit,
  rateCardVersion,
  subscriptionModelVersion,
  partial,
  warningsCount,
  className = "",
}: ProvenanceLineProps) {
  const parts: string[] = [windowLabel];
  if (tagScope && tagScope.length > 0) {
    parts.push(`tags: ${tagScope.join(", ")}`);
  } else {
    parts.push("all tags");
  }
  if (grain) {
    parts.push(`grain: ${grain}`);
  }
  if (typeof n === "number" && Number.isFinite(n)) {
    parts.push(nUnit ? `n=${n} ${nUnit}` : `n=${n}`);
  }
  if (rateCardVersion) {
    parts.push(`rates: ${rateCardVersion}`);
  }
  if (subscriptionModelVersion) {
    parts.push(`plan: ${subscriptionModelVersion}`);
  }

  return (
    <div
      className={`tb-provenance-line tb-num ${className}`.trim()}
      aria-label="Provenance"
    >
      <span>{parts.join(" · ")}</span>
      {partial && <span className="tb-pill tb-pill-warning">partial</span>}
      {typeof warningsCount === "number" && warningsCount > 0 && (
        <span className="tb-pill tb-pill-warning">
          {warningsCount} {warningsCount === 1 ? "warning" : "warnings"}
        </span>
      )}
    </div>
  );
}
