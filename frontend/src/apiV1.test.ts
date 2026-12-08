import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ApiV1Error,
  buildScopeQuery,
  createSupersededFetcher,
  fetchCapabilities,
  fetchV1,
} from "./apiV1";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("apiV1", () => {
  it("builds query strings with repo mapping and omits default 24h range", () => {
    const qs = buildScopeQuery({
      profile: "personal",
      range: "24h",
      project: ["alpha", "beta"],
      harness: ["pi"],
    });
    expect(qs).toBe("?profile=personal&repo=alpha%2Cbeta&harness=pi");
  });

  it("sends GET-only requests and parses serve.Envelope", async () => {
    const mockFetch = vi.fn(async () => ({
      ok: true,
      status: 200,
      json: async () => ({
        data: {
          mode: "live",
          default_profile: "default",
          profiles: [],
          planes: {
            activity: { enabled: true },
            ledger: { enabled: true },
            quota: { enabled: true },
            analytics: { enabled: true },
          },
          freshness: {},
        },
        coverage: [],
        warnings: [],
        stale: [],
        matched: 1,
        limited: false,
        sdk_limited: false,
        partial: false,
        as_of: "2026-12-08T10:00:00Z",
        profile: "default",
        scope: {
          range: "24h",
          project: [],
          model: [],
          provider: [],
          harness: [],
          tag: [],
        },
        grain: "capabilities",
        n: 0,
        n_unit: "profiles",
        rate_card_version: "",
        subscription_model_version: "",
        tag_scope: [],
      }),
    }));
    vi.stubGlobal("fetch", mockFetch);

    const env = await fetchCapabilities("personal");
    expect(env.data.mode).toBe("live");
    expect(mockFetch).toHaveBeenCalledWith(
      "/api/v1/capabilities?profile=personal",
      expect.objectContaining({ method: "GET", cache: "no-store" }),
    );
  });

  it("throws ApiV1Error with isTimeout=true on 504 query-timeout", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: false,
        status: 504,
        json: async () => ({ error: "query-timeout" }),
      })),
    );

    await expect(fetchV1("/api/v1/today")).rejects.toMatchObject({
      name: "ApiV1Error",
      status: 504,
      code: "query-timeout",
      isTimeout: true,
    } satisfies Partial<ApiV1Error>);
  });

  it("cancels superseded in-flight requests via AbortController", async () => {
    const signals: AbortSignal[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((_url: string, init?: RequestInit) => {
        if (init?.signal) signals.push(init.signal);
        return new Promise(() => {
          // never resolves
        });
      }),
    );

    const fetcher = createSupersededFetcher();
    void fetcher.run("today", (signal) => fetchV1("/api/v1/today", { signal }));
    void fetcher.run("today", (signal) =>
      fetchV1("/api/v1/today?range=7d", { signal }),
    );

    expect(signals).toHaveLength(2);
    expect(signals[0]?.aborted).toBe(true);
    expect(signals[1]?.aborted).toBe(false);
    fetcher.abortAll();
    expect(signals[1]?.aborted).toBe(true);
  });
});
