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
});
