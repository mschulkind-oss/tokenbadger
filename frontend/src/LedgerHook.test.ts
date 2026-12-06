import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { coordinatorsUrl, sessionUrl } from "./ledgerApi";
import type { LedgerRequest } from "./ledgerApi";
import {
  LEDGER_POLL_INTERVAL_MS,
  LEDGER_REQUEST_TIMEOUT_MS,
  useLedger,
} from "./useLedger";
import coordinators from "./testdata/ledger-coordinators.json";
import session from "./testdata/ledger-session.json";
import status from "./testdata/ledger-status.json";

function json(value: unknown, ok = true, code = 200) {
  return { ok, status: code, json: async () => value } as Response;
}

const listRequest = (key = "list"): LedgerRequest => ({
  kind: "coordinators",
  key,
  url: () => coordinatorsUrl({ workspace: key }),
});

const sessionRequest: LedgerRequest = {
  kind: "session",
  key: "session",
  url: () => sessionUrl({ id: "s1", harness: "claude" }),
};

interface Server {
  generation: number;
  calls: string[];
}

function install(server: Server, overrides?: (url: string) => Response | null) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    server.calls.push(url);
    const override = overrides?.(url);
    if (override) return override;
    const generation = server.generation;
    if (url === "/api/ledger/status") return json({ ...status, generation });
    if (url.startsWith("/api/ledger/coordinators"))
      return json({ ...coordinators, generation });
    return json({ ...session, generation });
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const count = (server: Server, prefix: string) =>
  server.calls.filter((url) => url.startsWith(prefix)).length;

async function settle() {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(0);
  });
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

function setVisibility(state: "visible" | "hidden") {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => state,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  setVisibility("visible");
});

describe("useLedger", () => {
  it("polls status every 5 s and fetches the list once while the generation holds", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server);
    const { result } = renderHook(() => useLedger(true, listRequest()));
    await settle();
    expect(result.current.status?.generation).toBe(10);
    expect(result.current.coordinators?.sessions).toHaveLength(1);
    expect(result.current.connection).toBe("connected");
    expect(count(server, "/api/ledger/status")).toBe(1);

    await advance(LEDGER_POLL_INTERVAL_MS);
    await advance(LEDGER_POLL_INTERVAL_MS);
    expect(count(server, "/api/ledger/status")).toBe(3);
    expect(count(server, "/api/ledger/coordinators")).toBe(1);
  });

  it("refetches the list only after the generation changes", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server);
    const { result } = renderHook(() => useLedger(true, listRequest()));
    await settle();
    await advance(LEDGER_POLL_INTERVAL_MS);
    expect(count(server, "/api/ledger/coordinators")).toBe(1);

    server.generation = 11;
    await advance(LEDGER_POLL_INTERVAL_MS);
    expect(count(server, "/api/ledger/coordinators")).toBe(2);
    expect(result.current.coordinators?.generation).toBe(11);
    await advance(LEDGER_POLL_INTERVAL_MS);
    expect(count(server, "/api/ledger/coordinators")).toBe(2);
  });

  it("refetches immediately on a query change and drops the old answer", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server);
    const { result, rerender } = renderHook(
      ({ request }) => useLedger(true, request),
      { initialProps: { request: listRequest("a") } },
    );
    await settle();
    expect(result.current.coordinators).not.toBeNull();

    rerender({ request: listRequest("b") });
    expect(result.current.coordinators).toBeNull();
    expect(result.current.loading).toBe(true);
    await settle();
    expect(result.current.coordinators).not.toBeNull();
    expect(count(server, "/api/ledger/coordinators")).toBe(2);
    expect(server.calls.at(-1)).toContain("workspace=b");
  });

  it("fetches a session on the session path", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server);
    const { result } = renderHook(() => useLedger(true, sessionRequest));
    await settle();
    expect(result.current.session?.sessionId).toBe(session.sessionId);
    expect(result.current.coordinators).toBeNull();
    expect(server.calls).toContain("/api/ledger/sessions/s1?harness=claude");
  });

  it("does nothing while inactive and while the document is hidden", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server);
    const { rerender } = renderHook(
      ({ active }) => useLedger(active, listRequest()),
      { initialProps: { active: false } },
    );
    await advance(20_000);
    expect(server.calls).toHaveLength(0);

    rerender({ active: true });
    await settle();
    expect(count(server, "/api/ledger/status")).toBe(1);

    act(() => setVisibility("hidden"));
    await advance(30_000);
    expect(count(server, "/api/ledger/status")).toBe(1);

    act(() => setVisibility("visible"));
    await settle();
    expect(count(server, "/api/ledger/status")).toBe(2);
    expect(count(server, "/api/ledger/coordinators")).toBe(1);

    rerender({ active: false });
    await advance(20_000);
    expect(count(server, "/api/ledger/status")).toBe(2);
  });

  it("aborts in-flight requests on unmount", async () => {
    vi.useFakeTimers();
    const signals: AbortSignal[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: unknown, init?: RequestInit) => {
        signals.push(init!.signal!);
        return new Promise<Response>(() => {});
      }),
    );
    const { unmount } = renderHook(() => useLedger(true, listRequest()));
    await settle();
    expect(signals).toHaveLength(2);
    expect(signals.every((signal) => !signal.aborted)).toBe(true);
    unmount();
    expect(signals.every((signal) => signal.aborted)).toBe(true);
  });

  it("times out a hung request after 15 s and reports it without clearing data", async () => {
    vi.useFakeTimers();
    vi.stubGlobal(
      "fetch",
      vi.fn(
        (_url: unknown, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init!.signal!.addEventListener("abort", () =>
              reject(new DOMException("aborted", "AbortError")),
            );
          }),
      ),
    );
    const { result } = renderHook(() => useLedger(true, listRequest()));
    await advance(LEDGER_REQUEST_TIMEOUT_MS - 1);
    expect(result.current.connection).toBe("connecting");
    await advance(1);
    expect(result.current.connection).toBe("disconnected");
    expect(result.current.statusError).toBe("request-timeout");
    expect(result.current.answerError).toBe("request-timeout");
    expect(result.current.coordinators).toBeNull();
  });

  it("surfaces a ledger refusal code and retries until the ledger answers", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    let refuse = true;
    install(server, () =>
      refuse ? json({ error: "ledger-not-created" }, false, 503) : null,
    );
    const { result } = renderHook(() => useLedger(true, listRequest()));
    await settle();
    expect(result.current.statusError).toBe("ledger-not-created");
    expect(result.current.answerError).toBe("ledger-not-created");
    expect(result.current.status).toBeNull();

    refuse = false;
    await advance(LEDGER_POLL_INTERVAL_MS);
    expect(result.current.answerError).toBeNull();
    expect(result.current.coordinators).not.toBeNull();
    expect(result.current.statusError).toBeNull();
  });

  it("treats a malformed answer as a failure, not as data", async () => {
    vi.useFakeTimers();
    const server: Server = { generation: 10, calls: [] };
    install(server, (url) =>
      url.startsWith("/api/ledger/coordinators")
        ? json({ version: "x" })
        : null,
    );
    const { result } = renderHook(() => useLedger(true, listRequest()));
    await settle();
    expect(result.current.coordinators).toBeNull();
    expect(result.current.answerError).toBe("malformed-response");
  });
});
