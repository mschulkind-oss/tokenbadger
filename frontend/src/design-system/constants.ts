/**
 * Global design-system constants (PD) and honest formatting helpers.
 * Defined once here — never invented per view.
 */

import { DEFAULT_TIMEZONE, dateTimeFormatter } from "../time";

export const PD = {
  /** Minimum lookback window in hours for "Since last seen". */
  SINCE_LAST_SEEN_FLOOR_HOURS: 8,
  /** Minimum output tokens for small-session noise filtering. */
  SMALL_SESSION_OUTPUT_FLOOR: 1000,
  /** Maximum named segments in a ShareBar before folding into "Other". */
  SHARE_BAR_TOP_N: 8,
  /** Maximum rows in Today tables before folding into "<N> more". */
  TODAY_TABLE_TOP_N: 12,
  /** Canonical label for unknown/unpriced values (never "$0" or "0%"). */
  UNKNOWN_LABEL: "unknown",
} as const;

export function isUnknownNumber(
  value: number | null | undefined,
): value is null | undefined {
  return (
    value === null ||
    value === undefined ||
    typeof value !== "number" ||
    !Number.isFinite(value)
  );
}

export function formatCost(value: number | null | undefined): string {
  if (isUnknownNumber(value)) return PD.UNKNOWN_LABEL;
  const sign = value < 0 ? "-" : "";
  const abs = Math.abs(value);
  if (abs >= 100) return `${sign}$${abs.toFixed(0)}`;
  if (abs >= 10) return `${sign}$${abs.toFixed(2)}`;
  if (abs >= 0.01 || abs === 0) return `${sign}$${abs.toFixed(2)}`;
  return `${sign}$${abs.toFixed(4)}`;
}

export function formatPercent(
  value: number | null | undefined,
  decimals = 1,
): string {
  if (isUnknownNumber(value)) return PD.UNKNOWN_LABEL;
  return `${value.toFixed(decimals)}%`;
}

export function formatTokens(value: number | null | undefined): string {
  if (isUnknownNumber(value)) return PD.UNKNOWN_LABEL;
  const abs = Math.abs(value);
  if (abs >= 1_000_000_000) return `${(value / 1_000_000_000).toFixed(2)}B`;
  if (abs >= 1_000_000) return `${(value / 1_000_000).toFixed(2)}M`;
  if (abs >= 1_000) return `${(value / 1_000).toFixed(1)}k`;
  return String(Math.round(value));
}

export function formatCount(value: number | null | undefined): string {
  if (isUnknownNumber(value)) return PD.UNKNOWN_LABEL;
  return Math.round(value).toLocaleString("en-US");
}

export function formatTimeHHMM(
  iso?: string | null,
  timeZone: string = DEFAULT_TIMEZONE,
): string {
  if (!iso) return PD.UNKNOWN_LABEL;
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return PD.UNKNOWN_LABEL;
  return dateTimeFormatter({
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
    timeZone,
  }).format(d);
}

export function formatShortDate(
  iso?: string | null,
  timeZone: string = DEFAULT_TIMEZONE,
): string {
  if (!iso) return PD.UNKNOWN_LABEL;
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return PD.UNKNOWN_LABEL;
  return dateTimeFormatter({
    month: "short",
    day: "numeric",
    timeZone,
  }).format(d);
}

export interface ShareSegment {
  key: string;
  label: string;
  value: number;
  color?: string;
}

export function foldShareSegments(
  segments: ShareSegment[],
  topN: number = PD.SHARE_BAR_TOP_N,
): ShareSegment[] {
  const positive = segments
    .filter((s) => Number.isFinite(s.value) && s.value > 0)
    .sort((a, b) => b.value - a.value);
  if (positive.length <= topN) return positive;
  const head = positive.slice(0, topN);
  const otherValue = positive
    .slice(topN)
    .reduce((acc, item) => acc + item.value, 0);
  if (otherValue > 0) {
    head.push({
      key: "__other__",
      label: "Other",
      value: otherValue,
      color: "var(--tb-ink-subtle)",
    });
  }
  return head;
}
