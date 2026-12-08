import { describe, expect, it, vi } from "vitest";
import {
  forgetScroll,
  saveScroll,
  takeScroll,
  wireScrollRestore,
  type ScrollStorage,
} from "./scrollRestore";

function makeMemoryStorage(): ScrollStorage {
  const map = new Map<string, string>();
  return {
    getItem: (k) => map.get(k) ?? null,
    setItem: (k, v) => {
      map.set(k, v);
    },
    removeItem: (k) => {
      map.delete(k);
    },
  };
}

describe("scrollRestore", () => {
  it("saves, consumes once on take, and returns null when absent", () => {
    const storage = makeMemoryStorage();
    expect(takeScroll("#/projects", storage)).toBeNull();

    expect(saveScroll("#/projects?range=7d", 420, storage)).toBe(true);
    expect(takeScroll("#/projects?range=7d", storage)).toBe(420);
    // Consumed on take
    expect(takeScroll("#/projects?range=7d", storage)).toBeNull();

    // 0 is a valid scroll offset
    expect(saveScroll("#/today", 0, storage)).toBe(true);
    expect(takeScroll("#/today", storage)).toBe(0);

    expect(saveScroll("#/models", 150, storage)).toBe(true);
    expect(forgetScroll("#/models", storage)).toBe(true);
    expect(takeScroll("#/models", storage)).toBeNull();
  });

  it("saves scroll position before pushState and in-page hash link clicks", () => {
    const storage = makeMemoryStorage();
    let currentHash = "#/projects?range=7d";
    let currentScroll = 340;
    const origPush = vi.fn((_data: unknown, _title: string, url?: string | URL | null) => {
      if (typeof url === "string") currentHash = url;
    });

    const fakeHistory = {
      pushState: origPush,
      replaceState: vi.fn(),
    };

    const wired = wireScrollRestore({
      history: fakeHistory,
      location: {
        get hash() {
          return currentHash;
        },
      },
      document,
      storage,
      scrollY: () => currentScroll,
    });

    // Click an in-page link to session detail
    const anchor = document.createElement("a");
    anchor.setAttribute("href", "#/sessions/0123456789abcdef01234567");
    document.body.appendChild(anchor);
    anchor.click();
    expect(takeScroll("#/projects?range=7d", storage)).toBe(340);
    document.body.removeChild(anchor);

    // Navigate via pushState
    currentScroll = 510;
    fakeHistory.pushState(null, "", "#/models");
    expect(takeScroll("#/projects?range=7d", storage)).toBe(510);

    wired.detach();
  });
});
