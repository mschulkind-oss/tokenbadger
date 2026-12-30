import { useCallback, useEffect, useState } from "react";
import { parseQuotaHistory, parseQuotaSnapshot } from "./quotaApi";
import type { QuotaHistory, QuotaSnapshot } from "./quotaTypes";

export const QUOTA_POLL_INTERVAL_MS = 15_000;
export const QUOTA_HISTORY_POLL_INTERVAL_MS = 60_000;
const REQUEST_TIMEOUT_MS = 10_000;

export type QuotaConnection = "connecting" | "connected" | "disconnected";

export interface QuotaFeed {
  snapshot: QuotaSnapshot | null;
  history: QuotaHistory | null;
  snapshotConnection: QuotaConnection;
  historyConnection: QuotaConnection;
  snapshotError: string | null;
  historyError: string | null;
  retry?: () => void;
}

type QuotaFeedState = Omit<QuotaFeed, "retry">;

const INITIAL_FEED: QuotaFeedState = {
  snapshot: null,
  history: null,
  snapshotConnection: "connecting",
  historyConnection: "connecting",
  snapshotError: null,
  historyError: null,
};

export interface UseQuotaOptions {
  mode?: "live" | "offline";
  profile?: string;
  useV1?: boolean;
  refreshKey?: number;
}

function unwrapEnvelope(body: unknown): unknown {
  if (
    typeof body === "object" &&
    body !== null &&
    !Array.isArray(body) &&
    "data" in body
  ) {
    return (body as { data: unknown }).data;
  }
  return body;
}

export function useQuota(
  active: boolean,
  options?: UseQuotaOptions,
): QuotaFeed {
  const mode = options?.mode ?? "live";
  const profile = options?.profile ?? "";
  const useV1 = options?.useV1 ?? false;
  const refreshKey = options?.refreshKey ?? 0;
  const [manualRetryKey, setManualRetryKey] = useState(0);
  const sourceKey = `${useV1 ? "v1" : "legacy"}:${profile}`;

  const [feedState, setFeedState] = useState<{
    key: string;
    feed: QuotaFeedState;
  }>({
    key: sourceKey,
    feed: INITIAL_FEED,
  });

  const retry = useCallback(() => {
    setManualRetryKey((k) => k + 1);
  }, []);

  useEffect(() => {
    if (!active) return;
    let running = true;
    let snapshotTimer: ReturnType<typeof setTimeout> | undefined;
    let historyTimer: ReturnType<typeof setTimeout> | undefined;
    let snapshotController: AbortController | undefined;
    let historyController: AbortController | undefined;

    const updateFeed = (
      updater: (previous: QuotaFeedState) => QuotaFeedState,
    ) => {
      setFeedState((prev) => ({
        key: sourceKey,
        feed: updater(prev.key === sourceKey ? prev.feed : INITIAL_FEED),
      }));
    };

    const suffix =
      useV1 && profile ? `?profile=${encodeURIComponent(profile)}` : "";
    const snapshotPath = useV1 ? `/api/v1/quota${suffix}` : "/api/quota";
    const historyPath = useV1
      ? `/api/v1/quota/history${suffix}`
      : "/api/quota/history";

    const request = async <T>(
      path: string,
      parse: (value: unknown) => T | null,
      onSuccess: (value: T) => void,
      onFailure: () => void,
      setController: (controller: AbortController | undefined) => void,
    ) => {
      const controller = new AbortController();
      setController(controller);
      let timedOut = false;
      const timeout = setTimeout(() => {
        timedOut = true;
        controller.abort();
      }, REQUEST_TIMEOUT_MS);
      try {
        const response = await fetch(path, {
          method: "GET",
          headers: { Accept: "application/json" },
          cache: "no-store",
          signal: controller.signal,
        });
        if (!response.ok) throw new Error("Quota request failed");
        const raw = await response.json();
        const value = parse(useV1 ? unwrapEnvelope(raw) : raw);
        if (!value) throw new Error("Quota response was malformed");
        if (running) onSuccess(value);
      } catch {
        if (running && (!controller.signal.aborted || timedOut)) onFailure();
      } finally {
        clearTimeout(timeout);
        setController(undefined);
      }
    };

    const loadSnapshot = async () => {
      if (!running) return;
      await request(
        snapshotPath,
        parseQuotaSnapshot,
        (snapshot) =>
          updateFeed((previous) => ({
            ...previous,
            snapshot,
            snapshotConnection: "connected",
            snapshotError: null,
          })),
        () =>
          updateFeed((previous) => ({
            ...previous,
            snapshotConnection: "disconnected",
            snapshotError: previous.snapshot
              ? mode === "offline"
                ? "Quota refresh failed. Showing the last validated snapshot."
                : "Quota refresh failed. Showing the last validated snapshot while retrying."
              : mode === "offline"
                ? "Quota data is unavailable; unknown is not zero."
                : "Quota data is unavailable. Retrying automatically; unknown is not zero.",
          })),
        (controller) => {
          snapshotController = controller;
        },
      );
      if (running && mode !== "offline") {
        snapshotTimer = setTimeout(
          () => void loadSnapshot(),
          QUOTA_POLL_INTERVAL_MS,
        );
      }
    };

    const loadHistory = async () => {
      if (!running) return;
      await request(
        historyPath,
        parseQuotaHistory,
        (history) =>
          updateFeed((previous) => ({
            ...previous,
            history,
            historyConnection: "connected",
            historyError: null,
          })),
        () =>
          updateFeed((previous) => ({
            ...previous,
            historyConnection: "disconnected",
            historyError: previous.history
              ? "Quota history refresh failed. Showing the last validated history."
              : mode === "offline"
                ? "Quota history is unavailable."
                : "Quota history is unavailable; retrying automatically.",
          })),
        (controller) => {
          historyController = controller;
        },
      );
      if (running && mode !== "offline") {
        historyTimer = setTimeout(
          () => void loadHistory(),
          QUOTA_HISTORY_POLL_INTERVAL_MS,
        );
      }
    };

    void loadSnapshot();
    void loadHistory();
    return () => {
      running = false;
      if (snapshotTimer !== undefined) clearTimeout(snapshotTimer);
      if (historyTimer !== undefined) clearTimeout(historyTimer);
      snapshotController?.abort();
      historyController?.abort();
    };
  }, [active, mode, profile, useV1, refreshKey, manualRetryKey, sourceKey]);

  const activeFeed = feedState.key === sourceKey ? feedState.feed : INITIAL_FEED;
  return { ...activeFeed, retry };
}
