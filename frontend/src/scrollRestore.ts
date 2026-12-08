export const SCROLL_PREFIX = "tokenbadger.scroll:";

export interface ScrollStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

function keyOf(hash: string): string {
  return SCROLL_PREFIX + (hash || "");
}

function defaultStorage(): ScrollStorage | null {
  try {
    return typeof localStorage !== "undefined" ? localStorage : null;
  } catch {
    return null;
  }
}

export function saveScroll(
  hash: string,
  y: number,
  storage: ScrollStorage | null = defaultStorage(),
): boolean {
  if (!storage || !hash) return false;
  const n = Number(y);
  if (!Number.isFinite(n) || n < 0) return false;
  try {
    storage.setItem(keyOf(hash), String(n));
    return true;
  } catch {
    return false;
  }
}

/**
 * Returns the saved scroll position and consumes it (`null` when absent, never `0`).
 */
export function takeScroll(
  hash: string,
  storage: ScrollStorage | null = defaultStorage(),
): number | null {
  if (!storage || !hash) return null;
  try {
    const raw = storage.getItem(keyOf(hash));
    if (raw === null || raw === undefined || raw === "") return null;
    storage.removeItem(keyOf(hash));
    const n = Number(raw);
    return Number.isFinite(n) && n >= 0 ? n : null;
  } catch {
    return null;
  }
}

export function forgetScroll(
  hash: string,
  storage: ScrollStorage | null = defaultStorage(),
): boolean {
  if (!storage || !hash) return false;
  try {
    storage.removeItem(keyOf(hash));
    return true;
  } catch {
    return false;
  }
}

function anchorOf(node: EventTarget | null): HTMLAnchorElement | null {
  let n = node as Node | null;
  while (n) {
    if (
      n instanceof Element &&
      n.tagName.toUpperCase() === "A" &&
      "getAttribute" in n
    ) {
      return n as HTMLAnchorElement;
    }
    n = n.parentNode;
  }
  return null;
}

export interface ScrollWireEnv {
  history: Pick<History, "pushState" | "replaceState">;
  location: Pick<Location, "hash">;
  document: Pick<Document, "addEventListener" | "removeEventListener">;
  storage?: ScrollStorage | null;
  scrollY?: () => number;
}

/**
 * Installs capture-phase link click + history.pushState/replaceState hooks
 * so leaving any hash view records its scroll offset before navigation.
 */
export function wireScrollRestore(env: ScrollWireEnv): { detach: () => void } {
  const storage = env.storage ?? defaultStorage();
  const hashNow = () => env.location.hash || "";
  const scrollNow = () => (env.scrollY ? env.scrollY() : 0);
  const saveCurrent = () => saveScroll(hashNow(), scrollNow(), storage);

  const origPush = env.history.pushState;
  const origReplace = env.history.replaceState;

  env.history.pushState = function (...args: Parameters<History["pushState"]>) {
    saveCurrent();
    return origPush.apply(env.history, args);
  };
  env.history.replaceState = function (
    ...args: Parameters<History["replaceState"]>
  ) {
    saveCurrent();
    return origReplace.apply(env.history, args);
  };

  const onClick = (event: Event) => {
    const me = event as MouseEvent;
    if (me.defaultPrevented) return;
    if (me.button !== undefined && me.button !== 0) return;
    if (me.metaKey || me.ctrlKey || me.shiftKey || me.altKey) return;
    const a = anchorOf(me.target);
    if (!a) return;
    const href = a.getAttribute("href") ?? "";
    if (!href.startsWith("#") || href === "#") return;
    if (a.hasAttribute("download")) return;
    saveCurrent();
  };

  env.document.addEventListener("click", onClick, true);

  return {
    detach: () => {
      env.history.pushState = origPush;
      env.history.replaceState = origReplace;
      env.document.removeEventListener("click", onClick, true);
    },
  };
}
