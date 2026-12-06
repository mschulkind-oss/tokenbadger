import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import {
  LEDGER_STATUS_URL,
  parseAnswer,
  parseError,
  parseLedgerStatus,
} from "./ledgerApi";
import type { LedgerRequest } from "./ledgerApi";
import type { Coordinators, LedgerSession, LedgerStatus } from "./ledgerTypes";

export const LEDGER_POLL_INTERVAL_MS = 5_000;
export const LEDGER_REQUEST_TIMEOUT_MS = 15_000;

export type LedgerConnection = "connecting" | "connected" | "disconnected";

export interface LedgerFeed {
  status: LedgerStatus | null;
  connection: LedgerConnection;
  // A ledger refusal code, or a client-side code such as request-timeout.
  statusError: string | null;
  coordinators: Coordinators | null;
  session: LedgerSession | null;
  // True until the current request has produced an answer or an error.
  loading: boolean;
  answerError: string | null;
}

type Outcome<T> =
  | { kind: "ok"; value: T }
  | { kind: "failed"; code: string }
  | { kind: "aborted" };

async function requestJson<T>(
  url: string,
  parse: (value: unknown) => T | null,
  controller: AbortController,
): Promise<Outcome<T>> {
  let timedOut = false;
  const timer = setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, LEDGER_REQUEST_TIMEOUT_MS);
  try {
    const response = await fetch(url, {
      method: "GET",
      headers: { Accept: "application/json" },
      cache: "no-store",
      signal: controller.signal,
    });
    let body: unknown = null;
    try {
      body = await response.json();
    } catch {
      body = null;
    }
    if (!response.ok) {
      return { kind: "failed", code: parseError(body) ?? "request-failed" };
    }
    const value = parse(body);
    return value
      ? { kind: "ok", value }
      : { kind: "failed", code: "malformed-response" };
  } catch {
    if (controller.signal.aborted && !timedOut) return { kind: "aborted" };
    return {
      kind: "failed",
      code: timedOut ? "request-timeout" : "unreachable",
    };
  } finally {
    clearTimeout(timer);
  }
}

function subscribeVisibility(notify: () => void) {
  document.addEventListener("visibilitychange", notify);
  return () => document.removeEventListener("visibilitychange", notify);
}

function documentVisible() {
  return document.visibilityState !== "hidden";
}

interface AnswerState {
  key: string;
  data: Coordinators | LedgerSession | null;
  error: string | null;
}

export function useLedger(
  active: boolean,
  request: LedgerRequest | null,
): LedgerFeed {
  const visible = useSyncExternalStore(
    subscribeVisibility,
    documentVisible,
    () => true,
  );
  const [status, setStatus] = useState<LedgerStatus | null>(null);
  const [connection, setConnection] = useState<LedgerConnection>("connecting");
  const [statusError, setStatusError] = useState<string | null>(null);
  const [tick, setTick] = useState(0);
  const [answer, setAnswer] = useState<AnswerState | null>(null);

  const statusGeneration = useRef<number | null>(null);
  const loadedGeneration = useRef<number | null>(null);
  const inflight = useRef(false);
  const refetch = useRef<(() => void) | null>(null);
  const latestRequest = useRef(request);
  useEffect(() => {
    latestRequest.current = request;
  });

  const enabled = active && visible;
  useEffect(() => {
    if (!enabled) return;
    let running = true;
    let pollTimer: ReturnType<typeof setTimeout> | undefined;
    let controller: AbortController | undefined;

    const poll = async () => {
      if (!running) return;
      const current = new AbortController();
      controller = current;
      const outcome = await requestJson(
        LEDGER_STATUS_URL,
        parseLedgerStatus,
        current,
      );
      if (!running || outcome.kind === "aborted") return;
      if (outcome.kind === "ok") {
        statusGeneration.current = outcome.value.generation;
        setStatus(outcome.value);
        setConnection("connected");
        setStatusError(null);
      } else {
        setConnection("disconnected");
        setStatusError(outcome.code);
      }
      setTick((value) => value + 1);
      pollTimer = setTimeout(() => void poll(), LEDGER_POLL_INTERVAL_MS);
    };

    void poll();
    return () => {
      running = false;
      if (pollTimer !== undefined) clearTimeout(pollTimer);
      controller?.abort();
    };
  }, [enabled]);

  const key = request?.key ?? null;
  useEffect(() => {
    if (!active || key === null) return;
    let running = true;
    let controller: AbortController | undefined;
    loadedGeneration.current = null;

    const run = () => {
      const target = latestRequest.current;
      if (!target) return;
      controller?.abort();
      const current = new AbortController();
      controller = current;
      inflight.current = true;
      void requestJson(
        target.url(),
        (value) => parseAnswer(target.kind, value),
        current,
      ).then((outcome) => {
        if (!running || controller !== current || outcome.kind === "aborted")
          return;
        inflight.current = false;
        if (outcome.kind === "ok") {
          loadedGeneration.current = outcome.value.generation;
          setAnswer({ key: target.key, data: outcome.value, error: null });
        } else {
          loadedGeneration.current = null;
          setAnswer((previous) => ({
            key: target.key,
            data: previous?.key === target.key ? previous.data : null,
            error: outcome.code,
          }));
        }
      });
    };

    refetch.current = run;
    run();
    return () => {
      running = false;
      refetch.current = null;
      inflight.current = false;
      controller?.abort();
    };
  }, [active, key]);

  // Each status poll decides whether the view's answer is stale.
  useEffect(() => {
    if (!active || !refetch.current || inflight.current) return;
    const generation = statusGeneration.current;
    const loaded = loadedGeneration.current;
    if (loaded !== null && (generation === null || generation === loaded))
      return;
    refetch.current();
  }, [active, tick]);

  const current = answer && answer.key === key ? answer : null;
  return {
    status,
    connection,
    statusError,
    coordinators:
      request?.kind === "coordinators"
        ? ((current?.data as Coordinators | null) ?? null)
        : null,
    session:
      request?.kind === "session"
        ? ((current?.data as LedgerSession | null) ?? null)
        : null,
    loading: request !== null && current === null,
    answerError: current?.error ?? null,
  };
}
