import { describe, expect, it } from "vitest";
import vitestConfig from "../vitest.config";
import viteConfig from "../vite.config";
import vectors from "../../internal/uistate/uistate_vectors.json";
import {
  encodeScope,
  legacyRedirect,
  parseScope,
  resolveLastSeen,
} from "./urlState";

describe("urlState golden vectors (internal/uistate/uistate_vectors.json)", () => {
  for (const tc of vectors.cases) {
    it(tc.name, () => {
      const res = parseScope(tc.hash);
      if ("error" in tc && tc.error) {
        expect(res.ok).toBe(false);
        if (!res.ok) {
          expect(res.error).toBe(tc.error);
        }
        return;
      }
      expect(res.ok).toBe(true);
      if (res.ok && "scope" in tc && tc.scope) {
        expect(res.scope).toEqual(tc.scope);
        const canonical = encodeScope(res.route, res.scope);
        expect(canonical).toBe(tc.canonical);
      }
    });
  }
});

describe("legacyRedirect", () => {
  it("redirects #/brief to #/today while preserving canonical scope", () => {
    const redir = legacyRedirect("#/brief?range=8h&project=alpha,beta");
    expect(redir).toEqual({
      from: "brief",
      hash: "#/today?range=8h&project=alpha,beta",
      notice: "Brief moved to Today.",
    });
  });

  it("redirects #/explore with repo/until aliases to #/projects", () => {
    const redir = legacyRedirect(
      "#/explore?repo=web&until=2026-10-21T00:00:00Z",
    );
    expect(redir).toEqual({
      from: "explore",
      hash: "#/projects?project=web&as_of=2026-10-21T00:00:00Z",
      notice: "Explore moved to Projects.",
    });
  });

  it("redirects #/performance to #/models with grain and panel", () => {
    const redir = legacyRedirect("#/performance?grain=sdk&view=providers");
    expect(redir).toEqual({
      from: "performance",
      hash: "#/models?grain=sdk&panel=providers",
      notice:
        "Performance moved to Models; per-grain detail is `tokenbadger performance`.",
    });
  });

  it("does not redirect converged routes like #/quota or #/today", () => {
    expect(legacyRedirect("#/quota?profile=personal")).toBeNull();
    expect(legacyRedirect("#/today?range=today")).toBeNull();
  });

  it("supports silent redirects when release window expires", () => {
    const redir = legacyRedirect("#/brief", 0);
    expect(redir).toEqual({
      from: "brief",
      hash: "#/today",
      notice: "",
    });
  });

  it("drops client-only range=last-seen so the target hash parses cleanly", () => {
    const redir = legacyRedirect("#/brief?range=last-seen&project=alpha");
    expect(redir?.hash).toBe("#/today?project=alpha");
    const parsed = parseScope(redir!.hash);
    expect(parsed.ok).toBe(true);
  });
});

describe("vitest config", () => {
  it("pins maxWorkers in vitest.config.ts without a shadowed test block in vite.config.ts", () => {
    expect(vitestConfig.test?.maxWorkers).toBe(4);
    expect("test" in viteConfig).toBe(false);
  });
});

describe("resolveLastSeen", () => {
  it("enforces the 8h floor even when lastSeen is 1h ago", () => {
    const now = Date.parse("2026-12-08T12:00:00Z");
    const oneHourAgo = "2026-12-08T11:00:00Z";
    const resolved = resolveLastSeen(oneHourAgo, now);
    expect(resolved).toEqual({
      since: "2026-12-08T04:00:00Z",
      as_of: "2026-12-08T12:00:00Z",
    });
  });
});
