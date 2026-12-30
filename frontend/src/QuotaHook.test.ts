import { act, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { QUOTA_POLL_INTERVAL_MS, useQuota } from "./useQuota";

const timestamp = "2026-10-09T12:00:00Z";

function snapshot() {
  return {
    schemaVersion: 1,
    mode: "live",
    status: "ready",
    generatedAt: timestamp,
    accounts: [],
    diagnostics: [],
    retention: { days: 7, maxObservations: 10000, truncated: false },
  };
}

function history() {
  return {
    schemaVersion: 1,
    mode: "live",
    generatedAt: timestamp,
    observations: [],
    truncated: false,
    diagnostics: [],
  };
}

async function flushPromises() {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();
  });
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("useQuota", () => {
  it("loads immediately and retains the last validated snapshot after a failed refresh", async () => {
    vi.useFakeTimers();
    let snapshotCalls = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/quota") {
        snapshotCalls += 1;
        if (snapshotCalls > 1)
          return { ok: false, status: 503, json: async () => null } as Response;
        return {
          ok: true,
          status: 200,
          json: async () => snapshot(),
        } as Response;
      }
      return { ok: true, status: 200, json: async () => history() } as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useQuota(true));
    expect(result.current.snapshot).toBeNull();
    expect(result.current.snapshotConnection).toBe("connecting");
    await flushPromises();
    expect(result.current.snapshot?.status).toBe("ready");
    expect(result.current.history?.observations).toEqual([]);
    expect(result.current.snapshotConnection).toBe("connected");
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/quota",
      expect.objectContaining({ cache: "no-store", method: "GET" }),
    );
    const lastGood = result.current.snapshot;

    await act(async () => {
      await vi.advanceTimersByTimeAsync(QUOTA_POLL_INTERVAL_MS);
    });
    expect(result.current.snapshot).toBe(lastGood);
    expect(result.current.snapshotConnection).toBe("disconnected");
    expect(result.current.snapshotError).toMatch(/last validated snapshot/i);
  });

  it("does not poll while inactive", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderHook(() => useQuota(false));
    await flushPromises();
    expect(result.current.snapshot).toBeNull();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("routes through /api/v1 with profile param and unwraps serve.Envelope when useV1 is true", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.startsWith("/api/v1/quota/history")) {
        return {
          ok: true,
          status: 200,
          json: async () => ({ schemaVersion: 1, data: history() }),
        } as Response;
      }
      if (url.startsWith("/api/v1/quota")) {
        return {
          ok: true,
          status: 200,
          json: async () => ({ schemaVersion: 1, data: snapshot() }),
        } as Response;
      }
      return { ok: false, status: 404, json: async () => null } as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() =>
      useQuota(true, { useV1: true, profile: "work team" }),
    );
    await flushPromises();

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/quota?profile=work%20team",
      expect.objectContaining({ cache: "no-store", method: "GET" }),
    );
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/v1/quota/history?profile=work%20team",
      expect.objectContaining({ cache: "no-store", method: "GET" }),
    );
    expect(result.current.snapshot?.status).toBe("ready");
    expect(result.current.history?.observations).toEqual([]);
    expect(result.current.snapshotConnection).toBe("connected");
    expect(result.current.historyConnection).toBe("connected");
  });

  it("suppresses polling timers in offline mode", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/v1/quota/history") {
        return {
          ok: true,
          status: 200,
          json: async () => ({ data: history() }),
        } as Response;
      }
      return {
        ok: true,
        status: 200,
        json: async () => ({ data: snapshot() }),
      } as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() =>
      useQuota(true, { useV1: true, mode: "offline" }),
    );
    await flushPromises();

    expect(result.current.snapshot?.status).toBe("ready");
    expect(fetchMock).toHaveBeenCalledTimes(2);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(QUOTA_POLL_INTERVAL_MS * 5);
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("revalidates snapshot and history when refreshKey increments", async () => {
    vi.useFakeTimers();
    let callCount = 0;
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      callCount += 1;
      const url = String(input);
      if (url === "/api/v1/quota/history") {
        return {
          ok: true,
          status: 200,
          json: async () => ({ data: history() }),
        } as Response;
      }
      return {
        ok: true,
        status: 200,
        json: async () => ({
          data: {
            ...snapshot(),
            generatedAt:
              callCount > 2 ? "2026-10-09T12:05:00Z" : timestamp,
          },
        }),
      } as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const { result, rerender } = renderHook(
      ({ refreshKey }) =>
        useQuota(true, { useV1: true, mode: "offline", refreshKey }),
      { initialProps: { refreshKey: 0 } },
    );
    await flushPromises();
    expect(result.current.snapshot?.generatedAt).toBe(timestamp);
    expect(fetchMock).toHaveBeenCalledTimes(2);

    rerender({ refreshKey: 1 });
    await flushPromises();
    expect(fetchMock).toHaveBeenCalledTimes(4);
    expect(result.current.snapshot?.generatedAt).toBe("2026-10-09T12:05:00Z");
  });

  it("resets feed when profile changes and omits retrying copy in offline mode", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url.includes("profile=personal")) {
        if (url.startsWith("/api/v1/quota/history")) {
          return {
            ok: true,
            status: 200,
            json: async () => ({ data: history() }),
          } as Response;
        }
        return {
          ok: true,
          status: 200,
          json: async () => ({ data: snapshot() }),
        } as Response;
      }
      return {
        ok: false,
        status: 503,
        json: async () => null,
      } as Response;
    });
    vi.stubGlobal("fetch", fetchMock);

    const { result, rerender } = renderHook(
      ({ profile }) =>
        useQuota(true, { useV1: true, mode: "offline", profile }),
      { initialProps: { profile: "personal" } },
    );
    await flushPromises();
    expect(result.current.snapshot?.status).toBe("ready");

    rerender({ profile: "work" });
    expect(result.current.snapshot).toBeNull();
    expect(result.current.history).toBeNull();
    await flushPromises();
    expect(result.current.snapshot).toBeNull();
    expect(result.current.snapshotConnection).toBe("disconnected");
    expect(result.current.snapshotError).not.toMatch(/retrying/i);
    expect(result.current.historyError).not.toMatch(/retrying/i);
  });
});
