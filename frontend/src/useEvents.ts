import { useEffect, useRef, useState } from "react";

export type EventsConnectionState =
  | "connecting"
  | "connected"
  | "disconnected"
  | "offline";

export interface UseEventsOptions {
  mode: "live" | "offline";
  onActivitySnapshot?: (payload: unknown) => void;
  onLedgerGeneration?: (payload: unknown) => void;
  onQuotaUpdated?: (payload: unknown) => void;
  onExploreUpdated?: (payload: unknown) => void;
  onReconnect?: () => void;
  onFallbackPoll?: () => void;
  reconnectGraceMs?: number;
  fallbackPollMs?: number;
}

export interface UseEventsResult {
  connection: EventsConnectionState;
  reconnecting: boolean;
}

function parseEventData(raw: string): unknown {
  try {
    return JSON.parse(raw) as unknown;
  } catch {
    return raw;
  }
}

export function useEvents(options: UseEventsOptions): UseEventsResult {
  const {
    mode,
    reconnectGraceMs = 5000,
    fallbackPollMs = 15000,
  } = options;

  const [liveConnection, setLiveConnection] = useState<
    Exclude<EventsConnectionState, "offline">
  >("connecting");
  const [liveReconnecting, setLiveReconnecting] = useState(false);

  const callbacksRef = useRef(options);
  useEffect(() => {
    callbacksRef.current = options;
  });

  useEffect(() => {
    if (mode === "offline") {
      return;
    }

    let active = true;
    let hadDisconnect = false;
    let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
    let pollTimer: ReturnType<typeof setInterval> | undefined;

    const stopFallbackPoll = () => {
      if (pollTimer !== undefined) {
        clearInterval(pollTimer);
        pollTimer = undefined;
      }
    };

    const startFallbackPoll = () => {
      if (pollTimer !== undefined) return;
      pollTimer = setInterval(() => {
        if (!active) return;
        if (
          typeof document !== "undefined" &&
          document.visibilityState !== "visible"
        ) {
          return;
        }
        callbacksRef.current.onFallbackPoll?.();
      }, fallbackPollMs);
    };

    const source = new EventSource("/api/v1/events");

    source.addEventListener("open", () => {
      if (!active) return;
      if (reconnectTimer !== undefined) {
        clearTimeout(reconnectTimer);
        reconnectTimer = undefined;
      }
      stopFallbackPoll();
      setLiveConnection("connected");
      setLiveReconnecting(false);
      if (hadDisconnect) {
        hadDisconnect = false;
        callbacksRef.current.onReconnect?.();
      }
    });

    source.addEventListener("activity_snapshot", (event) => {
      if (!active) return;
      const data = parseEventData((event as MessageEvent<string>).data);
      callbacksRef.current.onActivitySnapshot?.(data);
    });

    source.addEventListener("ledger_generation", (event) => {
      if (!active) return;
      const data = parseEventData((event as MessageEvent<string>).data);
      callbacksRef.current.onLedgerGeneration?.(data);
    });

    source.addEventListener("quota_updated", (event) => {
      if (!active) return;
      const data = parseEventData((event as MessageEvent<string>).data);
      callbacksRef.current.onQuotaUpdated?.(data);
    });

    source.addEventListener("explore_updated", (event) => {
      if (!active) return;
      const data = parseEventData((event as MessageEvent<string>).data);
      callbacksRef.current.onExploreUpdated?.(data);
    });

    source.addEventListener("error", () => {
      if (!active) return;
      hadDisconnect = true;
      setLiveConnection("disconnected");
      if (reconnectTimer === undefined) {
        reconnectTimer = setTimeout(() => {
          if (active) setLiveReconnecting(true);
        }, reconnectGraceMs);
      }
      startFallbackPoll();
    });

    return () => {
      active = false;
      if (reconnectTimer !== undefined) clearTimeout(reconnectTimer);
      stopFallbackPoll();
      source.close();
    };
  }, [mode, reconnectGraceMs, fallbackPollMs]);

  return {
    connection: mode === "offline" ? "offline" : liveConnection,
    reconnecting: mode === "offline" ? false : liveReconnecting,
  };
}
