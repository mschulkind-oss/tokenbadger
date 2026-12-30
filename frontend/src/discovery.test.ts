import { describe, expect, it } from "vitest";
import { parseSnapshot } from "./api";
import fixture from "./testdata/discovery-40.json";

describe("automatic discovery Go wire", () => {
  it("accepts forty actual emitted workspaces without synthesizing sessions", () => {
    const snapshot = parseSnapshot(fixture);
    expect(snapshot?.workspaces).toHaveLength(40);
    expect(
      snapshot?.workspaces.flatMap((w) => w.sources.flatMap((s) => s.items)),
    ).toHaveLength(0);
  });
  it("preserves partial discovery coverage diagnostics", () => {
    const snapshot = parseSnapshot({
      ...fixture,
      diagnostics: [
        {
          code: "discovery-incomplete",
          message:
            "Discovery partial; retained membership is not live observer evidence.",
        },
      ],
    });
    expect(snapshot?.diagnostics[0]?.code).toBe("discovery-incomplete");
  });
  it("accepts offline mode in activity snapshots", () => {
    const snapshot = parseSnapshot({
      ...fixture,
      mode: "offline",
    });
    expect(snapshot?.mode).toBe("offline");
  });
});
