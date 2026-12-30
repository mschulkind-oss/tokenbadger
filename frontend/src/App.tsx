import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import {
  Activity,
  AlertCircle,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  Clock3,
  Copy,
  Cpu,
  FolderKanban,
  Gauge,
  GitBranch,
  Layers3,
  Network,
  Search,
  ShieldCheck,
  Sparkles,
  Sun,
  UsersRound,
  WifiOff,
} from "lucide-react";
import { parseSnapshot } from "./api";
import {
  ApiV1Error,
  createSupersededFetcher,
  envelopeMeta,
  fetchActivitySnapshotV1,
  fetchCapabilities,
  type ActiveEnvelopeMeta,
  type Capabilities,
  type ServeEnvelope,
} from "./apiV1";
import { CacheView } from "./CacheView";
import { CoordinationView } from "./CoordinationView";
import { ModelsView } from "./ModelsView";
import { ProjectsView } from "./ProjectsView";
import { QuotaView } from "./QuotaView";
import { SessionDetailView } from "./SessionDetailView";
import { TodayView } from "./TodayView";
import {
  FreshnessStrip,
  SurfaceState,
} from "./design-system";
import { takeScroll, wireScrollRestore } from "./scrollRestore";
import { dateTimeFormatter } from "./time";
import type {
  ActivityItem,
  ActivitySnapshot,
  Attention,
  SourceSnapshot,
} from "./types";
import {
  DEFAULT_PAGE,
  encodeScope,
  isConvergedPage,
  legacyRedirect,
  parseScope,
  recordLegacyHit,
  resolveLastSeen,
  type ConvergedPage,
  type Route,
  type Scope,
  emptyScope,
} from "./urlState";
import { useEvents } from "./useEvents";

const NAV_GROUPS: Array<{
  label: string;
  items: Array<{ page: ConvergedPage; label: string; icon: ReactNode }>;
}> = [
  {
    label: "Overview & Live",
    items: [
      { page: "today", label: "Today", icon: <Sun size={15} /> },
      { page: "activity", label: "Activity", icon: <Activity size={15} /> },
      { page: "quota", label: "Quota", icon: <Gauge size={15} /> },
    ],
  },
  {
    label: "Analytics",
    items: [
      {
        page: "projects",
        label: "Projects",
        icon: <FolderKanban size={15} />,
      },
      { page: "models", label: "Models", icon: <Cpu size={15} /> },
      { page: "cache", label: "Cache", icon: <Layers3 size={15} /> },
      {
        page: "coordination",
        label: "Coordination",
        icon: <Network size={15} />,
      },
    ],
  },
];

const RANGE_PRESETS: Array<{ id: string; label: string }> = [
  { id: "last-seen", label: "Since last seen" },
  { id: "today", label: "Today" },
  { id: "8h", label: "8h" },
  { id: "24h", label: "24h" },
  { id: "7d", label: "7d" },
  { id: "30d", label: "30d" },
  { id: "custom", label: "Custom" },
];

const attentionFilters: Array<{ label: string; value: Attention | "all" }> = [
  { label: "All activity", value: "all" },
  { label: "Needs attention", value: "user" },
  { label: "Supervisor", value: "supervisor" },
  { label: "Errors", value: "error" },
];

const terminalStates = new Set(["completed", "failed"]);
const activeStates = new Set(["running", "queued", "paused"]);

function shortTime(value?: string): string {
  if (!value) return "Time not reported";
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "Time not reported";
  return dateTimeFormatter({
    hour: "numeric",
    minute: "2-digit",
  }).format(date);
}

function relativeTime(value?: string): string {
  if (!value) return "Observation time unavailable";
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "Observation time unavailable";
  const seconds = Math.max(0, Math.floor((Date.now() - date.getTime()) / 1000));
  if (seconds < 10) return "Just observed";
  if (seconds < 60) return `Observed ${seconds}s ago`;
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return `Observed ${minutes}m ago`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `Observed ${hours}h ago`;
  return `Observed ${Math.floor(hours / 24)}d ago`;
}

function stateLabel(state: string): string {
  return state === "unknown" ? "State unknown" : state;
}

function attentionLabel(attention: string): string {
  if (attention === "none") return "No attention flagged";
  if (attention === "user") return "Needs your attention";
  if (attention === "supervisor") return "Supervisor attention";
  if (attention === "error") return "Error reported";
  return "Attention unknown";
}

function capabilityLabel(value: string): string {
  if (value === "complete") return "Reported";
  if (value === "partial") return "Partial";
  return "Unsupported";
}

function getItemTree(items: ActivityItem[]): ActivityItem[] {
  const byId = new Map(items.map((item) => [item.id, item]));
  return items.filter(
    (item) =>
      !item.parentId || !byId.has(item.parentId) || item.parentId === item.id,
  );
}

function collectVisibleItems(
  items: ActivityItem[],
  search: string,
  attention: Attention | "all",
  showHistory: boolean,
  sourceMatches: boolean,
): Set<string> {
  const normalized = search.trim().toLocaleLowerCase();
  const byId = new Map(items.map((item) => [item.id, item]));
  const visible = new Set<string>();
  for (const item of items) {
    if (!showHistory && terminalStates.has(item.state)) continue;
    if (attention !== "all" && item.attention !== attention) continue;
    if (
      !sourceMatches &&
      normalized &&
      !item.name.toLocaleLowerCase().includes(normalized)
    )
      continue;
    visible.add(item.id);
    let parentId = item.parentId;
    const seen = new Set([item.id]);
    while (parentId && byId.has(parentId) && !seen.has(parentId)) {
      seen.add(parentId);
      visible.add(parentId);
      parentId = byId.get(parentId)?.parentId ?? null;
    }
  }
  return visible;
}

function ItemRow({
  item,
  children,
  depth,
}: {
  item: ActivityItem;
  children: ReactNode;
  depth: number;
}) {
  return (
    <>
      <div
        className={`activity-row ${item.attention !== "none" ? `attention-${item.attention}` : ""}`}
      >
        <div
          className="tree-branch"
          aria-hidden="true"
          style={{ paddingLeft: `${depth * 24}px` }}
        >
          {depth > 0 && <GitBranch size={14} />}
        </div>
        <div className="activity-main">
          <div className="activity-title-row">
            <span className="kind-tag">{item.kind}</span>
            <span className="item-name">{item.name}</span>
            {item.model && <span className="meta-pill">{item.model}</span>}
            {item.tool && <span className="meta-pill">{item.tool}</span>}
          </div>
          <div className="activity-meta-row">
            <span className={`state-badge state-${item.state}`}>
              {stateLabel(item.state)}
            </span>
            {item.attention !== "none" && (
              <span className={`attention-badge attention-${item.attention}`}>
                {attentionLabel(item.attention)}
              </span>
            )}
            <span className="time-label">{shortTime(item.updatedAt)}</span>
          </div>
        </div>
      </div>
      {children}
    </>
  );
}

function SourceCard({
  source,
  search,
  attention,
  showHistory,
  sourceMatches,
}: {
  source: SourceSnapshot;
  search: string;
  attention: Attention | "all";
  showHistory: boolean;
  sourceMatches: boolean;
}) {
  const visible = useMemo(
    () =>
      collectVisibleItems(
        source.items,
        search,
        attention,
        showHistory,
        sourceMatches,
      ),
    [source.items, search, attention, showHistory, sourceMatches],
  );

  const byParent = useMemo(() => {
    const map = new Map<string, ActivityItem[]>();
    for (const item of source.items) {
      if (!visible.has(item.id) || !item.parentId) continue;
      const group = map.get(item.parentId) ?? [];
      group.push(item);
      map.set(item.parentId, group);
    }
    return map;
  }, [source.items, visible]);

  const roots = useMemo(
    () => getItemTree(source.items).filter((item) => visible.has(item.id)),
    [source.items, visible],
  );

  const renderTree = (
    item: ActivityItem,
    depth: number,
    seen: Set<string>,
  ): ReactNode => {
    if (seen.has(item.id)) return null;
    const nextSeen = new Set(seen);
    nextSeen.add(item.id);
    const childItems = byParent.get(item.id) ?? [];
    return (
      <ItemRow key={item.id} item={item} depth={depth}>
        {childItems.map((child) => renderTree(child, depth + 1, nextSeen))}
      </ItemRow>
    );
  };

  if (roots.length === 0) return null;

  return (
    <article className="source-card">
      <header className="source-header">
        <div>
          <div className="source-eyebrow">
            <span className="harness-tag">{source.harness}</span>
            <span className={`freshness-badge freshness-${source.freshness}`}>
              {source.freshness}
            </span>
          </div>
          <h3>{source.sessionId}</h3>
        </div>
        <div className="source-meta">
          <span>{relativeTime(source.observedAt)}</span>
          <div className="capabilities-row" aria-label="Source capabilities">
            <span>Children: {capabilityLabel(source.capabilities.children)}</span>
            <span>Tasks: {capabilityLabel(source.capabilities.tasks)}</span>
            <span>
              Attention: {capabilityLabel(source.capabilities.attention)}
            </span>
          </div>
        </div>
      </header>
      <div className="tree-list">
        {roots.map((root) => renderTree(root, 0, new Set()))}
      </div>
      {source.omitted > 0 && (
        <p className="omitted-note">
          {source.omitted} activity {source.omitted === 1 ? "row was" : "rows were"}{" "}
          omitted from this snapshot.
        </p>
      )}
    </article>
  );
}

function shellQuote(value: string): string {
  if (/^[a-zA-Z0-9_./:@-]+$/.test(value)) return value;
  return `'${value.replace(/'/g, "'\\''")}'`;
}

function buildCliCommand(route: Route, scope: Scope): string {
  const parts = ["tokenbadger"];
  switch (route.page) {
    case "today":
      parts.push("spend", "today");
      break;
    case "activity":
      parts.push("activity", "snapshot");
      break;
    case "quota":
      parts.push("quota");
      break;
    case "projects":
      parts.push("projects");
      break;
    case "models":
      parts.push("models");
      break;
    case "cache":
      parts.push("cache");
      break;
    case "coordination":
      parts.push("coordination");
      break;
    case "sessions":
      parts.push("session");
      if (route.key) parts.push(shellQuote(route.key));
      break;
    default:
      parts.push("spend", "today");
  }
  if (scope.profile) parts.push("--profile", shellQuote(scope.profile));
  if (scope.range && scope.range !== "24h") {
    parts.push("--range", shellQuote(scope.range));
  }
  if (scope.since) parts.push("--since", shellQuote(scope.since));
  if (scope.as_of) parts.push("--as-of", shellQuote(scope.as_of));
  if (scope.project.length) {
    parts.push("--project", shellQuote(scope.project.join(",")));
  }
  if (scope.model.length) {
    parts.push("--model", shellQuote(scope.model.join(",")));
  }
  if (scope.provider.length) {
    parts.push("--provider", shellQuote(scope.provider.join(",")));
  }
  if (scope.harness.length) {
    parts.push("--harness", shellQuote(scope.harness.join(",")));
  }
  if (scope.tag.length) parts.push("--tag", shellQuote(scope.tag.join(",")));
  parts.push("--json");
  return parts.join(" ");
}

const LAST_SEEN_STORAGE_KEY = "tokenbadger.lastSeenAt";

function readLastSeenAt(): string | undefined {
  try {
    const val = window.localStorage?.getItem(LAST_SEEN_STORAGE_KEY);
    return val || undefined;
  } catch {
    return undefined;
  }
}

function writeLastSeenAt(iso: string): void {
  try {
    window.localStorage?.setItem(LAST_SEEN_STORAGE_KEY, iso);
  } catch {
    // localStorage unavailable in restricted contexts
  }
}

function resolveRouteAndScope(rawHash: string): {
  route: Route;
  scope: Scope;
  redirectNotice: string | null;
  parseError: string | null;
  legacyFrom: string | null;
  canonicalHash: string | null;
} {
  const h = rawHash || "";
  if (!h || h === "#" || h === "#/") {
    return {
      route: { page: DEFAULT_PAGE, key: "" },
      scope: emptyScope(),
      redirectNotice: null,
      parseError: null,
      legacyFrom: null,
      canonicalHash: null,
    };
  }
  const redir = legacyRedirect(h);
  if (redir) {
    const parsed = parseScope(redir.hash);
    if (parsed.ok) {
      return {
        route: parsed.route,
        scope: parsed.scope,
        redirectNotice: redir.notice || null,
        parseError: null,
        legacyFrom: redir.from,
        canonicalHash: redir.hash,
      };
    }
  }
  const parsed = parseScope(h);
  if (parsed.ok && isConvergedPage(parsed.route.page)) {
    return {
      route: parsed.route,
      scope: parsed.scope,
      redirectNotice: null,
      parseError: null,
      legacyFrom: null,
      canonicalHash: null,
    };
  }
  return {
    route: { page: DEFAULT_PAGE, key: "" },
    scope: emptyScope(),
    redirectNotice: null,
    parseError: parsed.ok ? "route_invalid" : parsed.error,
    legacyFrom: null,
    canonicalHash: null,
  };
}

export function App() {
  const initial = useMemo(
    () => resolveRouteAndScope(window.location.hash),
    [],
  );
  const [route, setRoute] = useState<Route>(initial.route);
  const [scope, setScope] = useState<Scope>(initial.scope);
  const [redirectNotice, setRedirectNotice] = useState<string | null>(
    initial.redirectNotice,
  );
  const [urlError, setUrlError] = useState<string | null>(initial.parseError);

  const [capabilitiesEnv, setCapabilitiesEnv] =
    useState<ServeEnvelope<Capabilities> | null>(null);
  const [capsError, setCapsError] = useState<string | null>(null);
  const [capsStale, setCapsStale] = useState(false);

  const [snapshot, setSnapshot] = useState<ActivitySnapshot | null>(null);
  const hasSnapshotRef = useRef(false);
  useEffect(() => {
    hasSnapshotRef.current = snapshot !== null;
  }, [snapshot]);
  const [activityError, setActivityError] = useState<string | null>(null);
  const [activityStale, setActivityStale] = useState(false);

  const [activePreset, setActivePreset] = useState<string>(initial.scope.range);
  const [customMode, setCustomMode] = useState(
    initial.scope.range === "custom",
  );
  const [customSince, setCustomSince] = useState(initial.scope.since);
  const [customAsOf, setCustomAsOf] = useState(initial.scope.as_of);
  const [customError, setCustomError] = useState<string | null>(null);
  const [copiedCli, setCopiedCli] = useState(false);
  const [activeEnvelope, setActiveEnvelope] =
    useState<ActiveEnvelopeMeta | null>(null);
  const [activityEnvelope, setActivityEnvelope] =
    useState<ActiveEnvelopeMeta | null>(null);
  const previousLastSeenRef = useRef<string | undefined>(readLastSeenAt());
  const navDepthRef = useRef(0);
  const recordedInitialLegacyRef = useRef(false);
  const currentCanonicalHashRef = useRef<string>(
    initial.parseError ? "" : encodeScope(initial.route, initial.scope),
  );

  useEffect(() => {
    const recordVisit = () => {
      writeLastSeenAt(new Date().toISOString());
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "hidden") recordVisit();
    };
    window.addEventListener("blur", recordVisit);
    window.addEventListener("beforeunload", recordVisit);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      recordVisit();
      window.removeEventListener("blur", recordVisit);
      window.removeEventListener("beforeunload", recordVisit);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, []);

  useEffect(() => {
    setActiveEnvelope(null);
  }, [route.page, route.key]);

  const [search, setSearch] = useState("");
  const [attention, setAttention] = useState<Attention | "all">("all");
  const [showHistory, setShowHistory] = useState(false);

  const fetcherRef = useRef(createSupersededFetcher());

  const mode: "live" | "offline" = capabilitiesEnv?.data.mode ?? "live";
  const activityEnabled =
    capabilitiesEnv?.data.mode === "live" &&
    Boolean(capabilitiesEnv.data.planes.activity.enabled);
  const eventsMode: "live" | "offline" =
    capabilitiesEnv?.data.mode === "live" ? "live" : "offline";

  // Sync canonical hash and record legacy hit on initial legacy redirect
  useEffect(() => {
    if (initial.legacyFrom && !recordedInitialLegacyRef.current) {
      recordedInitialLegacyRef.current = true;
      recordLegacyHit(initial.legacyFrom);
    }
    if (initial.canonicalHash) {
      currentCanonicalHashRef.current = initial.canonicalHash;
      window.history.replaceState(null, "", initial.canonicalHash);
    } else if (!window.location.hash || window.location.hash === "#") {
      window.history.replaceState(
        null,
        "",
        encodeScope(initial.route, initial.scope),
      );
    }
  }, [initial.canonicalHash, initial.legacyFrom, initial.route, initial.scope]);

  // Wire scroll restoration for in-page links and pushState/replaceState
  useEffect(() => {
    const wired = wireScrollRestore({
      history: window.history,
      location: window.location,
      document,
      scrollY: () => window.scrollY,
    });
    return () => wired.detach();
  }, []);

  // Listen to browser Back/Forward (hashchange) and restore scope + scroll offset
  useEffect(() => {
    const onHashChange = () => {
      const resolved = resolveRouteAndScope(window.location.hash);
      const nextCanonical = encodeScope(resolved.route, resolved.scope);
      if (
        !resolved.legacyFrom &&
        !resolved.parseError &&
        nextCanonical === currentCanonicalHashRef.current
      ) {
        return;
      }
      currentCanonicalHashRef.current = resolved.parseError
        ? ""
        : nextCanonical;
      if (resolved.legacyFrom) {
        recordLegacyHit(resolved.legacyFrom);
      }
      if (resolved.canonicalHash) {
        window.history.replaceState(null, "", resolved.canonicalHash);
      }
      setRoute(resolved.route);
      setScope(resolved.scope);
      setUrlError(resolved.parseError);
      setActivePreset(resolved.scope.range);
      setRedirectNotice(resolved.redirectNotice);
      setCustomMode(resolved.scope.range === "custom");
      setCustomSince(resolved.scope.since);
      setCustomAsOf(resolved.scope.as_of);
      setCustomError(null);
      const savedY = takeScroll(window.location.hash);
      if (savedY !== null && typeof window.scrollTo === "function") {
        window.scrollTo(0, savedY);
      }
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  const navigate = useCallback(
    (
      nextRoute: Route,
      nextScope: Scope,
      presetOverride?: string,
      extraQuery?: Record<string, string>,
    ) => {
      let nextHash = encodeScope(nextRoute, nextScope);
      if (extraQuery) {
        const extra = Object.entries(extraQuery)
          .filter(([, v]) => v !== "")
          .map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`);
        if (extra.length > 0) {
          nextHash += (nextHash.includes("?") ? "&" : "?") + extra.join("&");
        }
      }
      currentCanonicalHashRef.current = nextHash;
      if (nextHash !== window.location.hash) {
        navDepthRef.current += 1;
        window.history.pushState(null, "", nextHash);
      }
      const nextPreset = presetOverride ?? nextScope.range;
      setRoute(nextRoute);
      setScope(nextScope);
      setUrlError(null);
      setRedirectNotice(null);
      setActivePreset(nextPreset);
      setCustomMode(nextPreset === "custom");
      setCustomSince(nextScope.since);
      setCustomAsOf(nextScope.as_of);
      setCustomError(null);
    },
    [],
  );

  const handleSelectProject = useCallback(
    (repo: string) => {
      const nextProjects =
        scope.project.length === 1 && scope.project[0] === repo ? [] : [repo];
      navigate(route, { ...scope, project: nextProjects });
    },
    [navigate, route, scope],
  );

  const loadCapabilities = useCallback(async (profile?: string) => {
    try {
      const env = await fetcherRef.current.run("capabilities", (signal) =>
        fetchCapabilities(profile || undefined, signal),
      );
      setCapabilitiesEnv(env);
      setCapsError(null);
      setCapsStale(false);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (err instanceof ApiV1Error && err.isTimeout) {
        setCapsStale(true);
        setCapsError("Query timed out (504). Showing stale capabilities.");
        return;
      }
      setCapsError(
        err instanceof Error ? err.message : "Could not load capabilities.",
      );
    }
  }, []);

  const loadActivity = useCallback(
    async (profile?: string) => {
      if (!activityEnabled) {
        fetcherRef.current.abort("activity");
        return;
      }
      try {
        const env = await fetcherRef.current.run("activity", (signal) =>
          fetchActivitySnapshotV1(profile || undefined, signal),
        );
        const parsed = parseSnapshot(env.data);
        if (!parsed) {
          throw new Error(
            "The activity snapshot has an unsupported or invalid shape",
          );
        }
        setSnapshot(parsed);
        setActivityEnvelope(envelopeMeta(env));
        setActivityError(null);
        setActivityStale(false);
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
        if (err instanceof ApiV1Error && err.isTimeout) {
          setActivityStale(true);
          setActivityError(
            "Activity query timed out (504). Showing last received snapshot.",
          );
          return;
        }
        setActivityError(
          hasSnapshotRef.current
            ? "Could not refresh the latest activity snapshot. Showing the last received data."
            : "Cannot reach the activity service. Retrying automatically…",
        );
      }
    },
    [activityEnabled],
  );

  useEffect(() => {
    void loadCapabilities(scope.profile);
  }, [loadCapabilities, scope.profile]);

  useEffect(() => {
    if (activityEnabled) {
      void loadActivity(scope.profile);
    } else {
      fetcherRef.current.abort("activity");
    }
  }, [activityEnabled, loadActivity, scope.profile]);

  useEffect(() => {
    const fetcher = fetcherRef.current;
    return () => fetcher.abortAll();
  }, []);

  const [ledgerGeneration, setLedgerGeneration] = useState(0);
  const [exploreGeneration, setExploreGeneration] = useState(0);
  const [quotaGeneration, setQuotaGeneration] = useState(0);

  const { connection, reconnecting } = useEvents({
    mode: eventsMode,
    onActivitySnapshot: (payload) => {
      if (!activityEnabled) return;
      const parsed = parseSnapshot(payload);
      if (parsed) {
        setSnapshot(parsed);
        setActivityError(null);
        setActivityStale(false);
      }
    },
    onLedgerGeneration: () => {
      setLedgerGeneration((n) => n + 1);
    },
    onExploreUpdated: () => {
      setExploreGeneration((n) => n + 1);
    },
    onQuotaUpdated: () => {
      setQuotaGeneration((n) => n + 1);
    },
    onReconnect: () => {
      void loadCapabilities(scope.profile);
      if (activityEnabled) {
        void loadActivity(scope.profile);
      }
    },
    onFallbackPoll: () => {
      if (activityEnabled) {
        void loadActivity(scope.profile);
      }
    },
  });

  const profiles = capabilitiesEnv?.data.profiles ?? [];
  const showProfileSwitcher = profiles.length > 1;
  const activeProfileLabel =
    scope.profile || capabilitiesEnv?.data.default_profile || "default";

  const shellEnvelope =
    route.page === "activity"
      ? activityEnabled
        ? activityEnvelope
        : null
      : activeEnvelope;

  const cliCommand = useMemo(
    () => shellEnvelope?.agent_link?.cli || buildCliCommand(route, scope),
    [shellEnvelope, route, scope],
  );

  const handleCopyCli = async () => {
    try {
      await navigator.clipboard?.writeText(cliCommand);
      setCopiedCli(true);
      setTimeout(() => setCopiedCli(false), 1500);
    } catch {
      // Clipboard unavailable in some test/headless contexts
    }
  };

  const handleRangePreset = (presetId: string) => {
    if (presetId === "custom") {
      setActivePreset("custom");
      setCustomMode(true);
      return;
    }
    if (presetId === "last-seen") {
      const resolved = resolveLastSeen(previousLastSeenRef.current);
      navigate(
        route,
        {
          ...scope,
          range: "custom",
          since: resolved.since,
          as_of: resolved.as_of,
        },
        "last-seen",
      );
      return;
    }
    navigate(route, {
      ...scope,
      range: presetId,
      since: "",
      as_of: "",
    });
  };

  const handleApplyCustomRange = () => {
    const since = customSince.trim();
    const asOf = customAsOf.trim();
    if (!since || !asOf) {
      setCustomError("Both Since and As of timestamps are required.");
      return;
    }
    const nextScope: Scope = {
      ...scope,
      range: "custom",
      since,
      as_of: asOf,
    };
    const parsed = parseScope(encodeScope(route, nextScope));
    if (!parsed.ok) {
      setCustomError(
        parsed.error === "since_not_before_as_of"
          ? "Since must be before As of."
          : "Invalid ISO-8601 timestamp.",
      );
      return;
    }
    setCustomError(null);
    navigate(route, nextScope);
  };

  const removeScopeValue = (
    key: "project" | "model" | "provider" | "harness" | "tag",
    val: string,
  ) => {
    navigate(route, {
      ...scope,
      [key]: scope[key].filter((item) => item !== val),
    });
  };

  const clearAllFilters = () => {
    navigate(route, {
      ...scope,
      project: [],
      model: [],
      provider: [],
      harness: [],
      tag: [],
    });
  };

  const scopeChips: Array<{
    key: "project" | "model" | "provider" | "harness" | "tag";
    value: string;
  }> = [
    ...scope.project.map((value) => ({ key: "project" as const, value })),
    ...scope.model.map((value) => ({ key: "model" as const, value })),
    ...scope.provider.map((value) => ({ key: "provider" as const, value })),
    ...scope.harness.map((value) => ({ key: "harness" as const, value })),
    ...scope.tag.map((value) => ({ key: "tag" as const, value })),
  ];

  // Activity derived values
  const allSources = useMemo(
    () => snapshot?.workspaces.flatMap((w) => w.sources) ?? [],
    [snapshot],
  );
  const allItems = useMemo(
    () => allSources.flatMap((s) => s.items),
    [allSources],
  );
  const activeTotal = useMemo(
    () => allItems.filter((item) => activeStates.has(item.state)).length,
    [allItems],
  );
  const attentionTotal = useMemo(
    () => allItems.filter((item) => item.attention !== "none").length,
    [allItems],
  );
  const omittedTotal = useMemo(
    () => allSources.reduce((total, s) => total + s.omitted, 0),
    [allSources],
  );
  const recentObservations = useMemo(
    () =>
      allSources
        .flatMap((source) => source.items.map((item) => ({ source, item })))
        .filter(({ item }) => Boolean(item.updatedAt))
        .sort((a, b) => {
          const bMs = Date.parse(b.item.updatedAt ?? "");
          const aMs = Date.parse(a.item.updatedAt ?? "");
          return (
            (Number.isFinite(bMs) ? bMs : 0) - (Number.isFinite(aMs) ? aMs : 0)
          );
        })
        .slice(0, 6),
    [allSources],
  );

  const freshnessAsOf =
    capabilitiesEnv?.data.freshness.as_of ??
    capabilitiesEnv?.as_of ??
    snapshot?.generatedAt ??
    null;

  return (
    <div className="tb-shell">
      <aside className="tb-rail" aria-label="Primary navigation">
        <div className="tb-rail-brand">
          <span>TokenBadger</span>
          <span className="tb-pill tb-pill-offline tb-mono">{mode}</span>
        </div>
        {NAV_GROUPS.map((group) => (
          <nav
            key={group.label}
            className="tb-rail-group"
            aria-label={group.label}
          >
            <div className="tb-rail-group-label">{group.label}</div>
            {group.items.map((item) => {
              const targetHash = encodeScope(item.page, scope);
              const isCurrent = route.page === item.page;
              return (
                <a
                  key={item.page}
                  href={targetHash}
                  className="tb-rail-link"
                  aria-current={isCurrent ? "page" : undefined}
                >
                  {item.icon}
                  <span>{item.label}</span>
                </a>
              );
            })}
          </nav>
        ))}
      </aside>

      <div className="tb-main-col">
        <header className="tb-chrome" aria-label="Global controls">
          <div className="tb-chrome-row">
            <div className="tb-chrome-controls">
              {showProfileSwitcher ? (
                <label
                  style={{ display: "inline-flex", alignItems: "center", gap: 4 }}
                >
                  <span style={{ fontSize: 11, color: "var(--tb-ink-muted)" }}>
                    Profile
                  </span>
                  <select
                    aria-label="Profile"
                    className="tb-select"
                    value={scope.profile || capabilitiesEnv?.data.default_profile || ""}
                    onChange={(e) =>
                      navigate(route, { ...scope, profile: e.target.value })
                    }
                  >
                    {profiles.map((p) => (
                      <option key={p.name} value={p.name}>
                        {p.name}
                      </option>
                    ))}
                    <option value="all">all</option>
                  </select>
                </label>
              ) : (
                <span
                  className="tb-chip tb-mono"
                  aria-label="Active profile"
                >
                  profile: {activeProfileLabel}
                </span>
              )}

              <div
                className="tb-range-presets"
                role="group"
                aria-label="Time range"
              >
                {RANGE_PRESETS.map((preset) => {
                  const pressed = preset.id === activePreset;
                  return (
                    <button
                      key={preset.id}
                      type="button"
                      className="tb-btn"
                      aria-pressed={pressed}
                      onClick={() => handleRangePreset(preset.id)}
                    >
                      {preset.label}
                    </button>
                  );
                })}
              </div>

              {customMode && (
                <div className="tb-custom-range">
                  <input
                    type="text"
                    className="tb-input tb-mono"
                    aria-label="Since (ISO)"
                    placeholder="2026-12-01T00:00:00Z"
                    value={customSince}
                    onChange={(e) => {
                      setCustomSince(e.target.value);
                      setCustomError(null);
                    }}
                  />
                  <input
                    type="text"
                    className="tb-input tb-mono"
                    aria-label="As of (ISO)"
                    placeholder="2026-12-08T00:00:00Z"
                    value={customAsOf}
                    onChange={(e) => {
                      setCustomAsOf(e.target.value);
                      setCustomError(null);
                    }}
                  />
                  <button
                    type="button"
                    className="tb-btn"
                    onClick={handleApplyCustomRange}
                  >
                    Apply
                  </button>
                  {customError && (
                    <span
                      role="alert"
                      style={{ fontSize: 11, color: "var(--tb-error)" }}
                    >
                      {customError}
                    </span>
                  )}
                </div>
              )}
            </div>

            <button
              type="button"
              className="tb-btn tb-mono"
              aria-label="Copy CLI JSON command"
              title={cliCommand}
              onClick={() => void handleCopyCli()}
            >
              {copiedCli ? <Check size={13} /> : <Copy size={13} />}
              <span>{copiedCli ? "Copied" : cliCommand}</span>
            </button>
          </div>

          <div className="tb-chrome-row" style={{ justifyContent: "space-between" }}>
            <div className="tb-scope-chips" aria-label="Scope filters">
              {scopeChips.length === 0 ? (
                <span style={{ fontSize: 11, color: "var(--tb-ink-subtle)" }}>
                  Scope: all projects, models, providers, harnesses, tags
                </span>
              ) : (
                <>
                  {scopeChips.map((chip) => (
                    <span
                      key={`${chip.key}:${chip.value}`}
                      className="tb-chip tb-mono"
                    >
                      {chip.key}={chip.value}
                      <button
                        type="button"
                        aria-label={`Remove ${chip.key} ${chip.value}`}
                        onClick={() => removeScopeValue(chip.key, chip.value)}
                      >
                        ×
                      </button>
                    </span>
                  ))}
                  <button
                    type="button"
                    className="tb-btn"
                    onClick={clearAllFilters}
                  >
                    Clear scope
                  </button>
                </>
              )}
            </div>

            <FreshnessStrip
              mode={mode}
              asOf={shellEnvelope?.as_of ?? freshnessAsOf}
              partial={Boolean(
                shellEnvelope?.partial ||
                  capabilitiesEnv?.partial ||
                  capsStale ||
                  activityStale,
              )}
              reconnecting={reconnecting}
              stale={shellEnvelope?.stale ?? capabilitiesEnv?.stale}
              onRetry={
                capsStale || activityStale
                  ? () => {
                      void loadCapabilities(scope.profile);
                      if (activityEnabled) {
                        void loadActivity(scope.profile);
                      }
                    }
                  : undefined
              }
            />
          </div>
        </header>

        <main className="tb-content">
          {redirectNotice && (
            <SurfaceState
              kind="partial"
              message={redirectNotice}
              action={
                <button
                  type="button"
                  className="tb-btn"
                  onClick={() => setRedirectNotice(null)}
                >
                  Dismiss
                </button>
              }
            />
          )}

          {urlError && (
            <SurfaceState
              kind="error"
              title="Invalid URL scope"
              message={`Could not parse URL scope (${urlError}). Showing default view.`}
            />
          )}

          {capsError && (
            <SurfaceState
              kind={capsStale ? "partial" : "error"}
              message={capsError}
              staleData={capsStale}
              onRetry={() => void loadCapabilities(scope.profile)}
            />
          )}

          {route.page === "today" && (
            <TodayView
              scope={scope}
              mode={mode}
              capabilities={capabilitiesEnv?.data ?? null}
              ledgerGeneration={ledgerGeneration}
              onEnvelope={setActiveEnvelope}
              onSelectProject={(project) =>
                navigate(route, {
                  ...scope,
                  project: scope.project.includes(project)
                    ? scope.project
                    : [...scope.project, project],
                })
              }
              onNavigate={(nextRoute, query) =>
                navigate(nextRoute, scope, undefined, query)
              }
            />
          )}

          {route.page === "activity" && (
            <section aria-label="Activity">
              <h1>Activity map</h1>
              {!capabilitiesEnv && !capsError ? (
                <SurfaceState
                  kind="loading"
                  message="Checking local capabilities…"
                />
              ) : mode === "offline" ? (
                <SurfaceState
                  kind="offline"
                  title="Offline mode"
                  message="Offline snapshot — live activity requires the daemon."
                />
              ) : capabilitiesEnv &&
                !capabilitiesEnv.data.planes.activity.enabled ? (
                <SurfaceState
                  kind="empty"
                  title="Activity unavailable"
                  message={
                    capabilitiesEnv.data.planes.activity.unavailable ||
                    "Activity plane is disabled on this server."
                  }
                />
              ) : (
                <>
                  {snapshot?.mode === "demo" && (
                    <div className="demo-banner">
                      <Sparkles size={16} />
                      <span>
                        <strong>Demo mode.</strong> These observations are
                        synthetic and do not represent real agents or
                        workspaces.
                      </span>
                    </div>
                  )}
                  {activityError && (
                    <SurfaceState
                      kind={activityStale ? "partial" : "error"}
                      message={activityError}
                      staleData={activityStale}
                      onRetry={() => void loadActivity(scope.profile)}
                    />
                  )}
                  {!snapshot && connection === "connecting" && (
                    <SurfaceState
                      kind="loading"
                      message="Connecting to the local activity service…"
                    />
                  )}
                  {!snapshot && connection === "disconnected" && (
                    <div className="empty-card unavailable-card">
                      <div className="empty-icon">
                        <WifiOff size={22} />
                      </div>
                      <h2>Activity service unavailable</h2>
                      <p>
                        No activity data could be loaded. The dashboard will
                        reconnect automatically; unavailable is not the same as
                        idle.
                      </p>
                    </div>
                  )}
                  {snapshot && (
                    <>
                      <section
                        className="summary-grid"
                        aria-label="Activity summary"
                      >
                        <div className="summary-card">
                          <span className="summary-icon icon-active">
                            <Activity size={17} />
                          </span>
                          <span className="summary-label">
                            Active observations
                          </span>
                          <strong className="tb-num">{activeTotal}</strong>
                          <small>running, queued, or paused</small>
                        </div>
                        <div className="summary-card">
                          <span className="summary-icon icon-attention">
                            <AlertCircle size={17} />
                          </span>
                          <span className="summary-label">Attention flags</span>
                          <strong className="tb-num">{attentionTotal}</strong>
                          <small>reported by sources</small>
                        </div>
                        <div className="summary-card">
                          <span className="summary-icon icon-sources">
                            <UsersRound size={17} />
                          </span>
                          <span className="summary-label">
                            Connected sources
                          </span>
                          <strong className="tb-num">{allSources.length}</strong>
                          <small>registered observations</small>
                        </div>
                        <div className="summary-card">
                          <span className="summary-icon icon-omitted">
                            <Layers3 size={17} />
                          </span>
                          <span className="summary-label">Omitted rows</span>
                          <strong className="tb-num">{omittedTotal}</strong>
                          <small>coverage is bounded</small>
                        </div>
                      </section>

                      <div className="section-actions">
                        <label className="search-box">
                          <Search size={16} />
                          <input
                            value={search}
                            onChange={(event) => setSearch(event.target.value)}
                            placeholder="Search activity"
                            aria-label="Search activity"
                          />
                        </label>
                      </div>

                      <div className="filter-row" aria-label="Activity filters">
                        <div
                          className="filter-tabs"
                          role="group"
                          aria-label="Filter by attention"
                        >
                          {attentionFilters.map((filter) => (
                            <button
                              type="button"
                              key={filter.value}
                              className={
                                attention === filter.value
                                  ? "filter-active"
                                  : ""
                              }
                              onClick={() => setAttention(filter.value)}
                            >
                              {filter.label}
                              {filter.value !== "all" && (
                                <span className="filter-count">
                                  {
                                    allItems.filter(
                                      (item) =>
                                        item.attention === filter.value,
                                    ).length
                                  }
                                </span>
                              )}
                            </button>
                          ))}
                        </div>
                        <button
                          className="history-toggle"
                          type="button"
                          onClick={() => setShowHistory((value) => !value)}
                          aria-pressed={showHistory}
                        >
                          {showHistory ? (
                            <ChevronDown size={15} />
                          ) : (
                            <ChevronRight size={15} />
                          )}
                          {showHistory ? "Hide history" : "Show history"}
                        </button>
                      </div>

                      {allSources.length === 0 ? (
                        <SurfaceState
                          kind="empty"
                          title="No source observations yet"
                          message="This workspace has no source snapshot to display. That is not evidence that no agents are active."
                        />
                      ) : (
                        <div className="source-stack">
                          {allSources.map((source) => {
                            const query = search.trim().toLocaleLowerCase();
                            const sourceMatches =
                              Boolean(query) &&
                              [source.harness, source.sessionId].some((value) =>
                                value.toLocaleLowerCase().includes(query),
                              );
                            return (
                              <SourceCard
                                key={source.id}
                                source={source}
                                search={search}
                                attention={attention}
                                showHistory={showHistory}
                                sourceMatches={sourceMatches}
                              />
                            );
                          })}
                        </div>
                      )}

                      {recentObservations.length > 0 && (
                        <section
                          className="recent-panel"
                          aria-label="Recent observations"
                        >
                          <div className="recent-heading">
                            <div>
                              <h3>Recent observations</h3>
                              <p>
                                Last-reported item update times—not an event
                                log.
                              </p>
                            </div>
                            <Clock3 size={16} />
                          </div>
                          <ul>
                            {recentObservations.map(({ item, source }) => (
                              <li key={`${source.id}-${item.id}`}>
                                <span
                                  className={`recent-state-dot state-${item.state}`}
                                />
                                <span className="recent-name">{item.name}</span>
                                <span className="recent-source">
                                  {source.sessionId}
                                </span>
                                <span className="recent-time">
                                  {shortTime(item.updatedAt)}
                                </span>
                              </li>
                            ))}
                          </ul>
                        </section>
                      )}

                      {snapshot.diagnostics.length > 0 && (
                        <details className="diagnostics-panel">
                          <summary>
                            <AlertCircle size={15} />
                            {snapshot.diagnostics.length} service{" "}
                            {snapshot.diagnostics.length === 1
                              ? "diagnostic"
                              : "diagnostics"}
                            <ArrowUpRight size={14} />
                          </summary>
                          <ul>
                            {snapshot.diagnostics.map((diagnostic, index) => (
                              <li key={`${diagnostic.code}-${index}`}>
                                <strong>{diagnostic.code}</strong>
                                <span>{diagnostic.message}</span>
                                {diagnostic.source && (
                                  <small>{diagnostic.source}</small>
                                )}
                              </li>
                            ))}
                          </ul>
                        </details>
                      )}
                    </>
                  )}
                </>
              )}
              <footer className="page-footer">
                <span>
                  <ShieldCheck size={14} />
                  Read-only local observations
                </span>
                <span>Freshness is not a work-state signal</span>
              </footer>
            </section>
          )}

          {route.page === "quota" && (
            <QuotaView
              active
              mode={mode}
              profile={scope.profile}
              refreshKey={quotaGeneration}
            />
          )}

          {route.page === "coordination" && (
            <CoordinationView
              scope={scope}
              refreshTick={ledgerGeneration + exploreGeneration}
              onEnvelope={setActiveEnvelope}
            />
          )}

          {route.page === "projects" && (
            <ProjectsView
              scope={scope}
              onSelectProject={handleSelectProject}
              refreshTick={ledgerGeneration + exploreGeneration}
              onEnvelope={setActiveEnvelope}
            />
          )}

          {route.page === "models" && (
            <ModelsView
              scope={scope}
              refreshTick={ledgerGeneration + exploreGeneration}
              onEnvelope={setActiveEnvelope}
            />
          )}

          {route.page === "cache" && (
            <CacheView
              scope={scope}
              refreshTick={ledgerGeneration + exploreGeneration}
              onEnvelope={setActiveEnvelope}
            />
          )}

          {route.page === "sessions" && (
            <SessionDetailView
              sessionKey={route.key || undefined}
              scope={scope}
              onBack={() => {
                if (navDepthRef.current > 0) {
                  navDepthRef.current -= 1;
                  window.history.back();
                } else {
                  navigate({ page: "sessions", key: "" }, scope);
                }
              }}
              refreshTick={ledgerGeneration + exploreGeneration}
              onEnvelope={setActiveEnvelope}
            />
          )}
        </main>
      </div>
    </div>
  );
}

export default App;
