import type { ReactNode } from "react";

export type SurfaceStateKind =
  "loading" | "empty" | "error" | "partial" | "offline";

export interface SurfaceStateProps {
  kind: SurfaceStateKind;
  title?: string;
  message: string;
  staleData?: boolean;
  onRetry?: () => void;
  action?: ReactNode;
  className?: string;
}

export function SurfaceState({
  kind,
  title,
  message,
  staleData,
  onRetry,
  action,
  className = "",
}: SurfaceStateProps) {
  const toneClass =
    kind === "error"
      ? "tb-surface-state-error"
      : kind === "partial" || staleData
        ? "tb-surface-state-warning"
        : "";

  return (
    <div
      className={`tb-surface-state ${toneClass} ${className}`.trim()}
      role={kind === "error" ? "alert" : "status"}
      data-surface-state={kind}
    >
      {title && (
        <div style={{ fontWeight: 600, marginBottom: "4px" }}>{title}</div>
      )}
      <div>{message}</div>
      {(onRetry || action) && (
        <div style={{ marginTop: "8px", display: "flex", gap: "8px" }}>
          {onRetry && (
            <button type="button" className="tb-btn" onClick={onRetry}>
              Retry
            </button>
          )}
          {action}
        </div>
      )}
    </div>
  );
}
