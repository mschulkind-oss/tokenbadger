import { useId, useState } from "react";
import type { ReactNode } from "react";

export interface ExplainInput {
  label: string;
  value: string;
}

export interface NumberExplainProps {
  children: ReactNode;
  /** One-line hover/focus summary (e.g. actual vs shadow or denominator). */
  summary: string;
  /** Detailed inputs shown when clicked/expanded. */
  inputs?: ExplainInput[];
  rateCardVersion?: string;
  subscriptionModelVersion?: string;
  onExplore?: () => void;
  exploreLabel?: string;
}

export function NumberExplain({
  children,
  summary,
  inputs,
  rateCardVersion,
  subscriptionModelVersion,
  onExplore,
  exploreLabel = "Explore",
}: NumberExplainProps) {
  const [open, setOpen] = useState(false);
  const [hovered, setHovered] = useState(false);
  const popoverId = useId();

  return (
    <span
      className="tb-number-explain"
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
    >
      <button
        type="button"
        className="tb-number-explain-trigger tb-num"
        aria-expanded={open}
        aria-controls={open ? popoverId : undefined}
        title={summary}
        onClick={() => setOpen((prev) => !prev)}
      >
        {children}
      </button>
      {(open || hovered) && (
        <div
          id={popoverId}
          role={open ? "dialog" : "tooltip"}
          aria-label="Number explanation"
          className="tb-number-explain-popover"
        >
          <div className="tb-number-explain-summary">{summary}</div>
          {open && inputs && inputs.length > 0 && (
            <dl style={{ margin: "6px 0 0", display: "grid", gap: "2px" }}>
              {inputs.map((inp) => (
                <div
                  key={inp.label}
                  style={{
                    display: "flex",
                    justifyContent: "space-between",
                    gap: "12px",
                  }}
                >
                  <dt style={{ color: "var(--tb-ink-muted)" }}>{inp.label}</dt>
                  <dd className="tb-num" style={{ margin: 0 }}>
                    {inp.value}
                  </dd>
                </div>
              ))}
            </dl>
          )}
          {open && (rateCardVersion || subscriptionModelVersion) && (
            <div
              style={{
                marginTop: "6px",
                fontSize: "11px",
                color: "var(--tb-ink-subtle)",
              }}
            >
              {rateCardVersion && <span>rate card: {rateCardVersion}</span>}
              {rateCardVersion && subscriptionModelVersion && <span> · </span>}
              {subscriptionModelVersion && (
                <span>plan model: {subscriptionModelVersion}</span>
              )}
            </div>
          )}
          {open && onExplore && (
            <div style={{ marginTop: "6px" }}>
              <button type="button" className="tb-btn" onClick={onExplore}>
                {exploreLabel}
              </button>
            </div>
          )}
        </div>
      )}
    </span>
  );
}
