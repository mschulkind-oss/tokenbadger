import { PD } from "./design-system/constants";

export const CONVERGED_PAGES = [
  "today",
  "activity",
  "quota",
  "projects",
  "models",
  "cache",
  "coordination",
  "sessions",
] as const;

export const LEGACY_PAGES = [
  "brief",
  "explore",
  "breakdown",
  "performance",
  "calibration",
  "edges",
  "sources",
] as const;

export type ConvergedPage = (typeof CONVERGED_PAGES)[number];
export type LegacyPage = (typeof LEGACY_PAGES)[number];
export type AnyPage = ConvergedPage | LegacyPage;

export const DEFAULT_PAGE: ConvergedPage = "today";
export const DEFAULT_RANGE = "24h";

export const RANGE_TOKENS = [
  "last-seen",
  "today",
  "8h",
  "24h",
  "7d",
  "30d",
  "custom",
] as const;
export type RangeToken = (typeof RANGE_TOKENS)[number];

export interface Scope {
  profile: string;
  range: string;
  since: string;
  as_of: string;
  project: string[];
  model: string[];
  provider: string[];
  harness: string[];
  tag: string[];
}

export interface Route {
  page: string;
  key: string;
}

export type ParseScopeResult =
  | { ok: true; route: Route; scope: Scope }
  | { ok: false; error: string };

export const SCOPE_ORDER = [
  "profile",
  "range",
  "project",
  "model",
  "provider",
  "harness",
  "tag",
  "since",
  "as_of",
] as const;

const MULTI_KEYS = ["project", "model", "provider", "harness", "tag"] as const;
type MultiKey = (typeof MULTI_KEYS)[number];

const ROUTE_KEY_PAGES = new Set<string>(["sessions"]);
const ROUTE_KEY_SHAPE = /^[0-9a-f]{24}$/;

const VALID_PAGES = new Set<string>([...CONVERGED_PAGES, ...LEGACY_PAGES]);

export function isConvergedPage(page: string): page is ConvergedPage {
  return (CONVERGED_PAGES as readonly string[]).includes(page);
}

/**
 * Read a single non-scope query parameter (e.g. `grain`, `panel`, `at`) from a hash URL.
 */
export function readHashQueryParam(
  key: string,
  hash: string = typeof window !== "undefined" ? window.location.hash : "",
): string {
  const qi = hash.indexOf("?");
  if (qi < 0) return "";
  const params = new URLSearchParams(hash.slice(qi + 1));
  return params.get(key) ?? "";
}

export function emptyScope(): Scope {
  return {
    profile: "",
    range: DEFAULT_RANGE,
    since: "",
    as_of: "",
    project: [],
    model: [],
    provider: [],
    harness: [],
    tag: [],
  };
}

function escapeParam(s: string): string {
  let out = "";
  for (const ch of String(s)) {
    if (ch === " ") out += "%20";
    else if ("&=?#%+".includes(ch)) {
      out += "%" + ch.charCodeAt(0).toString(16).toUpperCase().padStart(2, "0");
    } else {
      out += ch;
    }
  }
  return out;
}

export function normalizeList(values: readonly string[]): string[] {
  const seen = new Set<string>();
  for (const v of values) {
    for (const part of String(v).split(",")) {
      const p = part.trim();
      if (!p || seen.has(p)) continue;
      seen.add(p);
    }
  }
  return Array.from(seen).sort();
}

function isoSeconds(v: string): string {
  const trimmed = v.trim();
  if (!trimmed) return "";
  // Require explicit date-time structure (ISO-8601 / RFC3339)
  if (!/^\d{4}-\d{2}-\d{2}T/.test(trimmed)) return "";
  const d = new Date(trimmed);
  if (Number.isNaN(d.getTime())) return "";
  return d.toISOString().replace(/\.000Z$/, "Z");
}

function isMultiKey(k: string): k is MultiKey {
  return (MULTI_KEYS as readonly string[]).includes(k);
}

/**
 * Parse a browser hash (`#/today?profile=personal&range=today`) into route + canonical scope.
 * Mirrors `internal/uistate.ParseHash` and satisfies every vector in `uistate_vectors.json`.
 */
export function parseScope(hash: string): ParseScopeResult {
  const h = hash || "";
  if (!h.startsWith("#/")) {
    return { ok: false, error: "hash_invalid" };
  }
  const rest = h.slice(2);
  const qi = rest.indexOf("?");
  let pagePart = qi < 0 ? rest : rest.slice(0, qi);
  const rawQuery = qi < 0 ? "" : rest.slice(qi + 1);

  pagePart = pagePart.replace(/\/+$/, "");
  if (!pagePart) {
    return { ok: false, error: "route_invalid" };
  }

  let page = pagePart;
  let key = "";
  const slashIdx = pagePart.indexOf("/");
  if (slashIdx >= 0) {
    page = pagePart.slice(0, slashIdx);
    key = pagePart.slice(slashIdx + 1);
    if (!ROUTE_KEY_PAGES.has(page) || !ROUTE_KEY_SHAPE.test(key)) {
      return { ok: false, error: "route_invalid" };
    }
  }

  if (!VALID_PAGES.has(page)) {
    return { ok: false, error: "route_invalid" };
  }

  const lists: Record<MultiKey, string[]> = {
    project: [],
    model: [],
    provider: [],
    harness: [],
    tag: [],
  };
  const single: Record<string, string> = {};

  for (const kv of rawQuery.split("&")) {
    if (!kv) continue;
    const eq = kv.indexOf("=");
    let k: string;
    let v: string;
    try {
      k = decodeURIComponent(eq >= 0 ? kv.slice(0, eq) : kv);
      v = eq >= 0 ? decodeURIComponent(kv.slice(eq + 1)) : "";
    } catch {
      continue;
    }
    if (isMultiKey(k)) {
      lists[k].push(v);
    } else if (
      k === "profile" ||
      k === "range" ||
      k === "since" ||
      k === "as_of"
    ) {
      if (single[k] === undefined) single[k] = v;
    }
  }

  const scope = emptyScope();
  scope.profile = (single.profile ?? "").trim();
  scope.range = (single.range ?? "").trim() || DEFAULT_RANGE;

  if (!(RANGE_TOKENS as readonly string[]).includes(scope.range)) {
    return { ok: false, error: "range_invalid" };
  }
  if (scope.range === "last-seen") {
    return { ok: false, error: "last_seen_client_only" };
  }

  for (const k of MULTI_KEYS) {
    scope[k] = normalizeList(lists[k]);
  }

  const sinceRaw = (single.since ?? "").trim();
  const asOfRaw = (single.as_of ?? "").trim();

  if (scope.range === "custom") {
    if (!sinceRaw || !asOfRaw) {
      return { ok: false, error: "custom_range_incomplete" };
    }
    const s = isoSeconds(sinceRaw);
    const a = isoSeconds(asOfRaw);
    if (!s || !a) {
      return { ok: false, error: "timestamp_invalid" };
    }
    if (!(Date.parse(s) < Date.parse(a))) {
      return { ok: false, error: "since_not_before_as_of" };
    }
    scope.since = s;
    scope.as_of = a;
    return { ok: true, route: { page, key }, scope };
  }

  if (asOfRaw) {
    const a = isoSeconds(asOfRaw);
    if (!a) {
      return { ok: false, error: "timestamp_invalid" };
    }
    scope.as_of = a;
  }

  return { ok: true, route: { page, key }, scope };
}

/**
 * Serialize a route + canonical scope into a canonical hash string.
 * Order: profile, range, project, model, provider, harness, tag, since, as_of.
 */
export function encodeScope(
  route: string | Route,
  scope: Partial<Scope>,
): string {
  const r: Route =
    typeof route === "string" ? { page: route, key: "" } : route;
  const fields: Record<string, string> = {};

  if (scope.profile && scope.profile.trim()) {
    fields.profile = scope.profile.trim();
  }
  for (const k of MULTI_KEYS) {
    const v = normalizeList(scope[k] ?? []);
    if (v.length > 0) fields[k] = v.join(",");
  }

  const rng = scope.range || DEFAULT_RANGE;
  if (rng !== DEFAULT_RANGE) {
    fields.range = rng;
  }
  if (rng === "custom") {
    if (scope.since) fields.since = scope.since;
    if (scope.as_of) fields.as_of = scope.as_of;
  } else if (scope.as_of) {
    fields.as_of = scope.as_of;
  }

  const parts: string[] = [];
  for (const k of SCOPE_ORDER) {
    const val = fields[k];
    if (val === undefined || val === "") continue;
    parts.push(`${escapeParam(k)}=${escapeParam(val)}`);
  }

  const pagePath =
    r.key && ROUTE_KEY_PAGES.has(r.page) ? `${r.page}/${r.key}` : r.page;
  return `#/${pagePath}${parts.length ? `?${parts.join("&")}` : ""}`;
}

export interface LegacyRedirectResult {
  from: string;
  hash: string;
  notice: string;
}

interface LegacyRule {
  from: string;
  to: ConvergedPage;
  aliases?: Record<string, string>;
  local?: (q: Record<string, string>) => Record<string, string>;
  notice: string;
}

export const LEGACY_NOTICE_RELEASES = 2;

const LEGACY_REDIRECTS: LegacyRule[] = [
  {
    from: "brief",
    to: "today",
    notice: "Brief moved to Today.",
  },
  {
    from: "explore",
    to: "projects",
    aliases: { repo: "project", until: "as_of" },
    notice: "Explore moved to Projects.",
  },
  {
    from: "breakdown",
    to: "today",
    aliases: { repo: "project" },
    notice: "Breakdown moved to Today.",
  },
  {
    from: "performance",
    to: "models",
    aliases: { repo: "project", until: "as_of" },
    local: (q) => {
      const out: Record<string, string> = {};
      if (q.grain && q.grain !== "all") out.grain = q.grain;
      out.panel = q.view === "providers" ? "providers" : "efficiency";
      return out;
    },
    notice:
      "Performance moved to Models; per-grain detail is `tokenbadger performance`.",
  },
  {
    from: "calibration",
    to: "models",
    notice:
      "Calibration economics moved to Models; regressions are `tokenbadger performance` / `compare`.",
  },
  {
    from: "edges",
    to: "today",
    notice: "Edges are internal: `tokenbadger quota`, `tokenbadger doctor`.",
  },
  {
    from: "sources",
    to: "today",
    notice: "Sources are internal: `tokenbadger sources`, `tokenbadger doctor`.",
  },
];

const UNKNOWN_VIEW_NOTICE =
  "That view moved; the retired views are listed in docs/reference/internal-cli.md.";

function queryPairs(hash: string): Record<string, string> {
  const out: Record<string, string> = {};
  const qi = hash.indexOf("?");
  if (qi < 0) return out;
  for (const kv of hash.slice(qi + 1).split("&")) {
    if (!kv) continue;
    const eq = kv.indexOf("=");
    let k: string;
    let v: string;
    try {
      k = decodeURIComponent(eq >= 0 ? kv.slice(0, eq) : kv);
      v = eq >= 0 ? decodeURIComponent(kv.slice(eq + 1)) : "";
    } catch {
      continue;
    }
    if (!k) continue;
    if (out[k] !== undefined && isMultiKey(k)) {
      out[k] += `,${v}`;
    } else {
      out[k] = v;
    }
  }
  return out;
}

/**
 * Rewrite a retired `#/*` or `#tab-*` hash onto its converged target surface.
 * Returns `null` when the hash is already a converged route (or empty).
 */
export function legacyRedirect(
  hash: string,
  releases = LEGACY_NOTICE_RELEASES,
): LegacyRedirectResult | null {
  const h = hash || "";
  if (!h || h === "#" || h === "#/") {
    return null;
  }

  let page = "";
  if (h.startsWith("#/")) {
    page = h.slice(2).split("?")[0]!.split("/")[0] ?? "";
  } else if (h.startsWith("#tab-")) {
    page = h.slice(5).split("?")[0] ?? "";
  } else {
    return null;
  }

  if (!page || isConvergedPage(page)) {
    return null;
  }

  const noticeOn = releases > 0;
  const q = queryPairs(h);
  const rule = LEGACY_REDIRECTS.find((r) => r.from === page);
  if (!rule) {
    return {
      from: page,
      hash: `#/${DEFAULT_PAGE}`,
      notice: noticeOn ? UNKNOWN_VIEW_NOTICE : "",
    };
  }

  const aliases = rule.aliases ?? {};
  const scope = emptyScope();
  const getVal = (canonicalKey: string): string | undefined => {
    if (q[canonicalKey] !== undefined) return q[canonicalKey];
    for (const [alias, target] of Object.entries(aliases)) {
      if (target === canonicalKey && q[alias] !== undefined) {
        return q[alias];
      }
    }
    return undefined;
  };

  scope.profile = (getVal("profile") ?? "").trim();
  const rng = (getVal("range") ?? "").trim();
  if (
    rng &&
    rng !== "last-seen" &&
    (RANGE_TOKENS as readonly string[]).includes(rng)
  ) {
    scope.range = rng;
  }
  for (const k of MULTI_KEYS) {
    const val = getVal(k);
    if (val) scope[k] = normalizeList([val]);
  }
  if (scope.range === "custom") {
    scope.since = getVal("since") ?? "";
    scope.as_of = getVal("as_of") ?? "";
  } else if (getVal("as_of")) {
    scope.as_of = getVal("as_of") ?? "";
  }

  let targetHash = encodeScope(rule.to, scope);
  const local = rule.local ? rule.local(q) : {};
  const localPairs = Object.entries(local).filter(([, v]) => v !== "");
  if (localPairs.length > 0) {
    const sep = targetHash.includes("?") ? "&" : "?";
    targetHash +=
      sep +
      localPairs
        .map(([k, v]) => `${escapeParam(k)}=${escapeParam(v)}`)
        .join("&");
  }

  return {
    from: page,
    hash: targetHash,
    notice: noticeOn ? rule.notice : "",
  };
}

export function recordLegacyHit(
  from: string,
  storage: Pick<Storage, "getItem" | "setItem"> | null = typeof localStorage !==
  "undefined"
    ? localStorage
    : null,
): void {
  if (!storage || !from) return;
  try {
    const raw = storage.getItem("tb.legacyHits");
    const counts = raw ? (JSON.parse(raw) as Record<string, number>) : {};
    counts[from] = (counts[from] ?? 0) + 1;
    storage.setItem("tb.legacyHits", JSON.stringify(counts));
  } catch {
    // Best-effort counter; never blocks a redirect.
  }
}

/**
 * Resolve client-only "Since last seen" into a concrete custom [since, as_of] window
 * enforcing the PD 8-hour minimum floor.
 */
export function resolveLastSeen(
  lastSeenIso?: string | null,
  nowMs = Date.now(),
): { since: string; as_of: string } {
  const floorMs = PD.SINCE_LAST_SEEN_FLOOR_HOURS * 3600 * 1000;
  const floorSince = nowMs - floorMs;
  let sinceMs = floorSince;
  if (lastSeenIso) {
    const parsed = Date.parse(lastSeenIso);
    if (Number.isFinite(parsed) && parsed < nowMs) {
      sinceMs = Math.min(parsed, floorSince);
    }
  }
  return {
    since: new Date(sinceMs).toISOString().replace(/\.\d{3}Z$/, "Z"),
    as_of: new Date(nowMs).toISOString().replace(/\.\d{3}Z$/, "Z"),
  };
}
