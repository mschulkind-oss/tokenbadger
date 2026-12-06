import { useEffect, useState } from "react";
import { parseSnapshot } from "./api";
import type { ActivitySnapshot } from "./types";

export type ConnectionState = "connecting" | "connected" | "disconnected";

export interface ActivityView {
  snapshot: ActivitySnapshot | null;
  connection: ConnectionState;
  error: string | null;
}

export function useActivity(): ActivityView {
  const [view, setView] = useState<ActivityView>({
    snapshot: null,
    connection: "connecting",
    error: null,
  });

  useEffect(() => {
    let active = true;
    let initialRequest: AbortController | undefined;
    const source = new EventSource("/api/events");

    const refreshSnapshot = async () => {
      initialRequest?.abort();
      const request = new AbortController();
      initialRequest = request;
      try {
        const response = await fetch("/api/snapshot", {
          method: "GET",
          headers: { Accept: "application/json" },
          cache: "no-store",
          signal: request.signal,
        });
        if (!response.ok)
          throw new Error(`Snapshot request returned ${response.status}`);
        const snapshot = parseSnapshot(await response.json());
        if (!snapshot)
          throw new Error(
            "The activity snapshot has an unsupported or invalid shape",
          );
        if (active)
          setView((previous) => ({ ...previous, snapshot, error: null }));
      } catch {
        if (!active || request.signal.aborted) return;
        setView((previous) => ({
          ...previous,
          error: previous.snapshot
            ? "Could not refresh the latest activity snapshot. Showing the last received data."
            : "Cannot reach the activity service. Retrying automatically…",
        }));
      }
    };

    void refreshSnapshot();
    source.addEventListener("open", () => {
      if (!active) return;
      setView((previous) => ({
        ...previous,
        connection: "connected",
        error: null,
      }));
      void refreshSnapshot();
    });
    source.addEventListener("snapshot", (event) => {
      if (!active) return;
      try {
        const snapshot = parseSnapshot(
          JSON.parse((event as MessageEvent<string>).data) as unknown,
        );
        if (!snapshot)
          throw new Error(
            "The activity update has an unsupported or invalid shape",
          );
        setView({ snapshot, connection: "connected", error: null });
      } catch (error) {
        const message =
          error instanceof Error
            ? error.message
            : "Could not read activity update";
        setView((previous) => ({ ...previous, error: message }));
      }
    });
    source.addEventListener("error", () => {
      if (!active) return;
      setView((previous) => ({
        ...previous,
        connection: "disconnected",
        error: previous.snapshot
          ? "Live updates are disconnected. The last received snapshot is shown while reconnecting."
          : "Cannot reach the activity service. Retrying automatically…",
      }));
    });

    return () => {
      active = false;
      initialRequest?.abort();
      source.close();
    };
  }, []);

  return view;
}
