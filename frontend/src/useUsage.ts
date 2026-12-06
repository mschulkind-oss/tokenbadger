import { useEffect, useState } from "react";
import { parseUsageSnapshot } from "./usageApi";
import type { UsageSnapshot } from "./usageTypes";

export const USAGE_POLL_INTERVAL_MS = 30_000;
const REQUEST_TIMEOUT_MS = 15_000;

export type UsageConnection = "connecting" | "connected" | "disconnected";

export interface UsageFeed {
  snapshot: UsageSnapshot | null;
  connection: UsageConnection;
  error: string | null;
}

const INITIAL_FEED: UsageFeed = {
  snapshot: null,
  connection: "connecting",
  error: null,
};

export function useUsage(active: boolean): UsageFeed {
  const [feed, setFeed] = useState<UsageFeed>(INITIAL_FEED);

  useEffect(() => {
    if (!active) return;
    let running = true;
    let pollTimer: ReturnType<typeof setTimeout> | undefined;
    let requestTimer: ReturnType<typeof setTimeout> | undefined;
    let requestController: AbortController | undefined;
    let disabled = false;

    const poll = async () => {
      if (!running) return;
      const controller = new AbortController();
      requestController = controller;
      let timedOut = false;
      requestTimer = setTimeout(() => {
        timedOut = true;
        controller.abort();
      }, REQUEST_TIMEOUT_MS);
      try {
        const response = await fetch("/api/usage", {
          method: "GET",
          headers: { Accept: "application/json" },
          cache: "no-store",
          signal: controller.signal,
        });
        if (!response.ok) throw new Error("Usage request failed");
        const snapshot = parseUsageSnapshot(await response.json());
        if (!snapshot) throw new Error("Usage response was malformed");
        if (!running) return;
        disabled = snapshot.status === "disabled";
        setFeed({
          snapshot,
          connection: "connected",
          error: null,
        });
      } catch {
        if (!running || (controller.signal.aborted && !timedOut)) return;
        setFeed((previous) => ({
          ...previous,
          connection: "disconnected",
          error: previous.snapshot
            ? "Usage refresh failed. Showing the last validated usage snapshot while retrying."
            : "Usage data is unavailable. Retrying automatically; no usage totals are assumed.",
        }));
      } finally {
        if (requestTimer !== undefined) clearTimeout(requestTimer);
        requestTimer = undefined;
        requestController = undefined;
        if (running && !disabled) {
          pollTimer = setTimeout(() => void poll(), USAGE_POLL_INTERVAL_MS);
        }
      }
    };

    void poll();
    return () => {
      running = false;
      if (pollTimer !== undefined) clearTimeout(pollTimer);
      if (requestTimer !== undefined) clearTimeout(requestTimer);
      requestController?.abort();
    };
  }, [active]);

  return feed;
}
