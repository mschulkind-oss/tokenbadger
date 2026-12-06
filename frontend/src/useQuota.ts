import { useEffect, useState } from "react";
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
}

const INITIAL_FEED: QuotaFeed = {
  snapshot: null,
  history: null,
  snapshotConnection: "connecting",
  historyConnection: "connecting",
  snapshotError: null,
  historyError: null,
};

export function useQuota(active: boolean): QuotaFeed {
  const [feed, setFeed] = useState<QuotaFeed>(INITIAL_FEED);

  useEffect(() => {
    if (!active) return;
    let running = true;
    let snapshotTimer: ReturnType<typeof setTimeout> | undefined;
    let historyTimer: ReturnType<typeof setTimeout> | undefined;
    let snapshotController: AbortController | undefined;
    let historyController: AbortController | undefined;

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
        const value = parse(await response.json());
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
        "/api/quota",
        parseQuotaSnapshot,
        (snapshot) =>
          setFeed((previous) => ({
            ...previous,
            snapshot,
            snapshotConnection: "connected",
            snapshotError: null,
          })),
        () =>
          setFeed((previous) => ({
            ...previous,
            snapshotConnection: "disconnected",
            snapshotError: previous.snapshot
              ? "Quota refresh failed. Showing the last validated snapshot while retrying."
              : "Quota data is unavailable. Retrying automatically; unknown is not zero.",
          })),
        (controller) => {
          snapshotController = controller;
        },
      );
      if (running) {
        snapshotTimer = setTimeout(
          () => void loadSnapshot(),
          QUOTA_POLL_INTERVAL_MS,
        );
      }
    };

    const loadHistory = async () => {
      if (!running) return;
      await request(
        "/api/quota/history",
        parseQuotaHistory,
        (history) =>
          setFeed((previous) => ({
            ...previous,
            history,
            historyConnection: "connected",
            historyError: null,
          })),
        () =>
          setFeed((previous) => ({
            ...previous,
            historyConnection: "disconnected",
            historyError: previous.history
              ? "Quota history refresh failed. Showing the last validated history."
              : "Quota history is unavailable; retrying automatically.",
          })),
        (controller) => {
          historyController = controller;
        },
      );
      if (running) {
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
  }, [active]);

  return feed;
}
