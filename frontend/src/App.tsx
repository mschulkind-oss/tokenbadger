import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import {
  Activity,
  AlertCircle,
  ArrowUpRight,
  Check,
  ChevronDown,
  ChevronRight,
  CircleHelp,
  CircleDollarSign,
  Clock3,
  Command,
  Cpu,
  FolderKanban,
  GitBranch,
  Layers3,
  Network,
  Radio,
  Search,
  ShieldCheck,
  Sparkles,
  UsersRound,
  Wifi,
  WifiOff,
  X,
} from "lucide-react";
import type {
  ActivityItem,
  ActivitySnapshot,
  Attention,
  SourceSnapshot,
} from "./types";
import { useActivity } from "./useActivity";
import { CoordinatorsView } from "./CoordinatorsView";
import { QuotaView } from "./QuotaView";
import { dateTimeFormatter } from "./time";
import { UsageView } from "./UsageView";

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
        <div className={`kind-icon kind-${item.kind}`} aria-hidden="true">
          {item.kind === "session" ? (
            <Command size={16} />
          ) : item.kind === "workflow" ? (
            <Layers3 size={16} />
          ) : item.kind === "task" ? (
            <Check size={16} />
          ) : (
            <Cpu size={16} />
          )}
        </div>
        <div className="item-main">
          <div className="item-title-line">
            <span className="item-name">{item.name}</span>
            {item.attention !== "none" && item.attention !== "unknown" && (
              <span className={`attention-tag tag-${item.attention}`}>
                {attentionLabel(item.attention)}
              </span>
            )}
          </div>
          <div className="item-meta">
            <span>{item.kind}</span>
            {item.model && (
              <>
                <span className="dot-separator">·</span>
                <span>{item.model}</span>
              </>
            )}
            {item.tool && (
              <>
                <span className="dot-separator">·</span>
                <span>{item.tool}</span>
              </>
            )}
          </div>
        </div>
        <span className={`state-pill state-${item.state}`}>
          <span className="state-dot" />
          {stateLabel(item.state)}
        </span>
        <span className="item-time">{shortTime(item.updatedAt)}</span>
      </div>
      {children && <div className="tree-children">{children}</div>}
    </>
  );
}

function ActivityTree({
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
  const visible = collectVisibleItems(
    source.items,
    search,
    attention,
    showHistory,
    sourceMatches,
  );
  if (!visible.size) {
    return <p className="filtered-empty">No activity matches these filters.</p>;
  }
  const byParent = new Map<string | null, ActivityItem[]>();
  for (const item of source.items) {
    const parentId =
      item.parentId &&
      source.items.some((candidate) => candidate.id === item.parentId)
        ? item.parentId
        : null;
    byParent.set(parentId, [...(byParent.get(parentId) ?? []), item]);
  }
  const rendered = new Set<string>();
  const renderItem = (item: ActivityItem, depth: number): React.ReactNode => {
    if (rendered.has(item.id) || !visible.has(item.id)) return null;
    rendered.add(item.id);
    return (
      <div key={item.id} className="tree-node">
        <ItemRow
          item={item}
          depth={depth}
          children={(byParent.get(item.id) ?? [])
            .filter((child) => visible.has(child.id))
            .map((child) => renderItem(child, depth + 1))}
        />
      </div>
    );
  };
  // Render tree structure without trusting source ordering; any cyclic orphan is surfaced as a root.
  const tree = getItemTree(source.items);
  const roots = [
    ...tree,
    ...source.items.filter((item) => !tree.includes(item)),
  ];
  const rows = roots.map((item) => renderItem(item, 0)).filter(Boolean);
  for (const item of source.items) {
    if (!rendered.has(item.id) && visible.has(item.id))
      rows.push(renderItem(item, 0));
  }
  return <div className="activity-tree">{rows}</div>;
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
  const active = source.items.filter((item) =>
    activeStates.has(item.state),
  ).length;
  const attentionCount = source.items.filter(
    (item) => item.attention !== "none",
  ).length;
  const coverage = [
    ["Children", source.capabilities.children],
    ["Tasks", source.capabilities.tasks],
    ["Attention", source.capabilities.attention],
  ] as const;
  return (
    <article className="source-card">
      <div className="source-heading">
        <div className="source-identity">
          <div className="source-mark">
            <Radio size={16} />
          </div>
          <div>
            <div className="source-title-row">
              <h3>{source.harness} session</h3>
              <span className="source-id">{source.sessionId}</span>
            </div>
            <p className="source-observed">
              <Clock3 size={13} />
              {relativeTime(source.observedAt)} <span>·</span>{" "}
              {source.items.length} reported rows
            </p>
          </div>
        </div>
        <div className={`freshness freshness-${source.freshness}`}>
          <span className="freshness-dot" />
          {source.freshness}
        </div>
      </div>
      <div className="source-stats">
        <span>
          <Activity size={13} />
          {active} active
        </span>
        <span>
          <AlertCircle size={13} />
          {attentionCount} flagged
        </span>
        <span>
          <ShieldCheck size={13} />
          {source.capabilities.heartbeat
            ? "Heartbeat reported"
            : "No heartbeat"}
        </span>
      </div>
      <div className="coverage-strip" aria-label="Source coverage">
        {coverage.map(([label, value]) => (
          <span
            key={label}
            className={`coverage coverage-${value}`}
            title={`${label}: ${capabilityLabel(value)}`}
          >
            <span className="coverage-label">{label}</span>
            <span>{capabilityLabel(value)}</span>
          </span>
        ))}
      </div>
      {source.omitted > 0 && (
        <div className="omitted-note">
          <AlertCircle size={14} />
          {source.omitted}{" "}
          {source.omitted === 1 ? "activity row was" : "activity rows were"}{" "}
          omitted from this snapshot.
        </div>
      )}
      <ActivityTree
        source={source}
        search={search}
        attention={attention}
        showHistory={showHistory}
        sourceMatches={sourceMatches}
      />
    </article>
  );
}

function SnapshotEmptyState({ snapshot }: { snapshot: ActivitySnapshot }) {
  const sources = snapshot.workspaces.reduce(
    (count, workspace) => count + workspace.sources.length,
    0,
  );
  if (snapshot.mode === "demo") {
    return (
      <div className="empty-card">
        <div className="empty-icon">
          <Sparkles size={22} />
        </div>
        <h2>Demo observations are not real activity</h2>
        <p>
          This built-in example is synthetic. Normal launch discovers configured
          workspace collections automatically; live observations require
          supported observers.
        </p>
      </div>
    );
  }
  if (sources === 0 && snapshot.diagnostics.length) {
    return (
      <div className="empty-card">
        <div className="empty-icon">
          <WifiOff size={22} />
        </div>
        <h2>No source is available yet</h2>
        <p>
          The service is reachable, but it could not provide a registered
          activity source. Review the diagnostics below. This does not mean
          there is no activity.
        </p>
      </div>
    );
  }
  if (sources === 0) {
    return (
      <div className="empty-card">
        <div className="empty-icon">
          <FolderKanban size={22} />
        </div>
        <h2>No activity sources registered</h2>
        <p>
          When an activity source is registered and publishes an observation,
          its workspace will appear here.
        </p>
      </div>
    );
  }
  return null;
}

function App() {
  const { snapshot, connection, error } = useActivity();
  const [activeView, setActiveView] = useState<
    "activity" | "usage" | "quota" | "coordinators"
  >("activity");
  const [workspaceId, setWorkspaceId] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [attention, setAttention] = useState<Attention | "all">("all");
  const [showHistory, setShowHistory] = useState(false);
  const [showHelp, setShowHelp] = useState(false);

  const workspaces = snapshot?.workspaces ?? [];
  const selectedWorkspace =
    workspaces.find((workspace) => workspace.id === workspaceId) ??
    workspaces[0];
  const visibleSources = useMemo(() => {
    if (!selectedWorkspace) return [];
    const query = search.trim().toLocaleLowerCase();
    return selectedWorkspace.sources.filter((source) => {
      const sourceMatches = [
        source.harness,
        source.sessionId,
        selectedWorkspace.name,
        selectedWorkspace.path,
      ].some((value) => value.toLocaleLowerCase().includes(query));
      const itemMatches = source.items.some((item) =>
        item.name.toLocaleLowerCase().includes(query),
      );
      const attentionMatches =
        attention === "all" ||
        source.items.some((item) => item.attention === attention);
      const historyMatches =
        showHistory ||
        source.items.some((item) => !terminalStates.has(item.state));
      return (
        (!query || sourceMatches || itemMatches) &&
        attentionMatches &&
        historyMatches
      );
    });
  }, [selectedWorkspace, search, attention, showHistory]);

  const recentObservations = useMemo(() => {
    if (!selectedWorkspace) return [];
    const query = search.trim().toLocaleLowerCase();
    return visibleSources
      .flatMap((source) => {
        const sourceMatches = [
          source.harness,
          source.sessionId,
          selectedWorkspace.name,
          selectedWorkspace.path,
        ].some((value) => value.toLocaleLowerCase().includes(query));
        return source.items
          .filter((item) => {
            if (!item.updatedAt || Number.isNaN(Date.parse(item.updatedAt)))
              return false;
            if (!showHistory && terminalStates.has(item.state)) return false;
            if (attention !== "all" && item.attention !== attention)
              return false;
            return (
              !query ||
              sourceMatches ||
              item.name.toLocaleLowerCase().includes(query)
            );
          })
          .map((item) => ({ item, source }));
      })
      .sort(
        (left, right) =>
          Date.parse(right.item.updatedAt!) - Date.parse(left.item.updatedAt!),
      )
      .slice(0, 4);
  }, [selectedWorkspace, visibleSources, search, attention, showHistory]);
  const allItems = workspaces.flatMap((workspace) =>
    workspace.sources.flatMap((source) => source.items),
  );
  const attentionTotal = allItems.filter(
    (item) => item.attention !== "none",
  ).length;
  const activeTotal = allItems.filter((item) =>
    activeStates.has(item.state),
  ).length;
  const sourcesTotal = workspaces.reduce(
    (total, workspace) => total + workspace.sources.length,
    0,
  );
  const omittedTotal = workspaces.reduce(
    (total, workspace) =>
      total +
      workspace.sources.reduce((count, source) => count + source.omitted, 0),
    0,
  );

  return (
    <div className="app-shell">
      <header className="topbar">
        <a className="brand" href="#home" aria-label="Agent activity home">
          <span className="brand-mark">
            <Activity size={18} />
          </span>
          <span className="brand-name">Agent Activity</span>
          <span className="brand-divider" />
          <span className="brand-context">read-only view</span>
        </a>
        <div className="topbar-right">
          {activeView === "activity" && (
            <div className={`connection-chip connection-${connection}`}>
              {connection === "connected" ? (
                <Wifi size={14} />
              ) : connection === "disconnected" ? (
                <WifiOff size={14} />
              ) : (
                <Radio size={14} />
              )}
              <span>
                {connection === "connected"
                  ? "Connected"
                  : connection === "disconnected"
                    ? "Reconnecting"
                    : "Connecting"}
              </span>
            </div>
          )}
          {activeView === "activity" && snapshot?.mode === "demo" && (
            <div className="demo-chip">
              <Sparkles size={13} />
              Synthetic demo
            </div>
          )}
          <button
            className="help-button"
            type="button"
            onClick={() => setShowHelp((value) => !value)}
            aria-expanded={showHelp}
            aria-label="About this dashboard"
          >
            <CircleHelp size={18} />
          </button>
          <div className="avatar" aria-hidden="true">
            A
          </div>
        </div>
      </header>

      {showHelp && (
        <aside className="help-popover" aria-label="About this dashboard">
          <div className="help-popover-heading">
            <ShieldCheck size={16} />
            <strong>Read-only by design</strong>
            <button
              type="button"
              onClick={() => setShowHelp(false)}
              aria-label="Close about panel"
            >
              <X size={16} />
            </button>
          </div>
          <p>
            This dashboard displays bounded observations from registered
            sources. It never starts, stops, or sends instructions to agents.
          </p>
          <p>
            Freshness describes when a source was observed—not whether work is
            still running.
          </p>
        </aside>
      )}

      <div className="layout">
        <aside className="workspace-rail">
          <div className="rail-label">VIEWS</div>
          <nav className="view-nav" aria-label="Dashboard views">
            <button
              type="button"
              className={activeView === "activity" ? "view-nav-selected" : ""}
              aria-current={activeView === "activity" ? "page" : undefined}
              onClick={() => setActiveView("activity")}
            >
              <Activity size={16} />
              Activity
            </button>
            <button
              type="button"
              className={activeView === "usage" ? "view-nav-selected" : ""}
              aria-current={activeView === "usage" ? "page" : undefined}
              onClick={() => setActiveView("usage")}
            >
              <CircleDollarSign size={16} />
              Usage
            </button>
            <button
              type="button"
              className={activeView === "quota" ? "view-nav-selected" : ""}
              aria-current={activeView === "quota" ? "page" : undefined}
              onClick={() => setActiveView("quota")}
            >
              <Clock3 size={16} /> Quota
            </button>
            <button
              type="button"
              className={
                activeView === "coordinators" ? "view-nav-selected" : ""
              }
              aria-current={activeView === "coordinators" ? "page" : undefined}
              onClick={() => setActiveView("coordinators")}
            >
              <Network size={16} /> Coordinators
            </button>
          </nav>
          <div
            className="rail-label workspace-rail-label"
            hidden={activeView !== "activity"}
          >
            YOUR WORKSPACES
          </div>
          <nav
            className="workspace-list"
            aria-label="Workspaces"
            hidden={activeView !== "activity"}
          >
            {workspaces.map((workspace) => {
              const active = workspace.sources
                .flatMap((source) => source.items)
                .filter((item) => activeStates.has(item.state)).length;
              const selected = selectedWorkspace?.id === workspace.id;
              return (
                <button
                  key={workspace.id}
                  className={`workspace-nav-item ${selected ? "selected" : ""}`}
                  onClick={() => setWorkspaceId(workspace.id)}
                  type="button"
                  aria-current={selected ? "page" : undefined}
                >
                  <span className="workspace-glyph">
                    <FolderKanban size={17} />
                  </span>
                  <span className="workspace-nav-copy">
                    <span>{workspace.name}</span>
                    <small>
                      {workspace.sources.length}{" "}
                      {workspace.sources.length === 1 ? "source" : "sources"}
                    </small>
                  </span>
                  {active > 0 && (
                    <span className="workspace-count">{active}</span>
                  )}
                </button>
              );
            })}
          </nav>
          {activeView === "activity" && workspaces.length === 0 && snapshot && (
            <div className="rail-empty">No registered workspace yet</div>
          )}
          {activeView === "usage" && (
            <div className="rail-usage-note">
              Historical totals are grouped by registered workspace; they do not
              indicate current activity.
            </div>
          )}
          <div className="rail-bottom">
            <span className="rail-bottom-icon">
              <ShieldCheck size={16} />
            </span>
            <span>
              <strong>Observation only</strong>
              <small>No agent controls</small>
            </span>
          </div>
        </aside>

        <main className="main-content" hidden={activeView !== "activity"}>
          <div className="page-heading">
            <div>
              <div className="eyebrow">
                <span className="eyebrow-dot" /> LIVE WORKSPACE VIEW
              </div>
              <h1>
                {selectedWorkspace?.name ?? "Activity overview"}
                <span className="heading-period">.</span>
              </h1>
              <p>
                {selectedWorkspace?.path ??
                  "An at-a-glance view of observed agent sessions across your workspaces."}
              </p>
            </div>
            <div className="updated-stamp">
              <Clock3 size={14} />
              <span>
                {snapshot
                  ? `Updated ${shortTime(snapshot.generatedAt)}`
                  : "Waiting for first snapshot"}
              </span>
            </div>
          </div>

          {snapshot?.mode === "demo" && (
            <div className="demo-banner">
              <Sparkles size={16} />
              <span>
                <strong>Demo mode.</strong> These observations are synthetic and
                do not represent real agents or workspaces.
              </span>
            </div>
          )}
          {error && (
            <div
              className={`network-banner ${connection === "disconnected" ? "banner-disconnected" : ""}`}
              role="status"
            >
              <WifiOff size={17} />
              <span>{error}</span>
            </div>
          )}
          {!snapshot && connection === "connecting" && (
            <div className="loading-panel">
              <span className="loading-spinner" />
              Connecting to the local activity service…
            </div>
          )}
          {!snapshot && connection === "disconnected" && (
            <div className="empty-card unavailable-card">
              <div className="empty-icon">
                <WifiOff size={22} />
              </div>
              <h2>Activity service unavailable</h2>
              <p>
                No activity data could be loaded. The dashboard will reconnect
                automatically; unavailable is not the same as idle.
              </p>
            </div>
          )}

          {snapshot && (
            <>
              <section className="summary-grid" aria-label="Activity summary">
                <div className="summary-card">
                  <span className="summary-icon icon-active">
                    <Activity size={17} />
                  </span>
                  <span className="summary-label">Active observations</span>
                  <strong>{activeTotal}</strong>
                  <small>running, queued, or paused</small>
                </div>
                <div className="summary-card">
                  <span className="summary-icon icon-attention">
                    <AlertCircle size={17} />
                  </span>
                  <span className="summary-label">Attention flags</span>
                  <strong>{attentionTotal}</strong>
                  <small>reported by sources</small>
                </div>
                <div className="summary-card">
                  <span className="summary-icon icon-sources">
                    <UsersRound size={17} />
                  </span>
                  <span className="summary-label">Connected sources</span>
                  <strong>{sourcesTotal}</strong>
                  <small>registered observations</small>
                </div>
                <div className="summary-card">
                  <span className="summary-icon icon-omitted">
                    <Layers3 size={17} />
                  </span>
                  <span className="summary-label">Omitted rows</span>
                  <strong>{omittedTotal}</strong>
                  <small>coverage is bounded</small>
                </div>
              </section>

              <section className="activity-section">
                <div className="section-heading">
                  <div>
                    <h2>Activity map</h2>
                    <p>Sessions, child work, and their last reported state.</p>
                  </div>
                  <div className="section-actions">
                    <label className="search-box">
                      <Search size={16} />
                      <input
                        value={search}
                        onChange={(event) => setSearch(event.target.value)}
                        placeholder="Search activity"
                        aria-label="Search activity"
                      />
                      <kbd>⌘ K</kbd>
                    </label>
                  </div>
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
                          attention === filter.value ? "filter-active" : ""
                        }
                        onClick={() => setAttention(filter.value)}
                      >
                        {filter.label}
                        {filter.value !== "all" && (
                          <span className="filter-count">
                            {
                              allItems.filter(
                                (item) => item.attention === filter.value,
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

                {!selectedWorkspace && (
                  <SnapshotEmptyState snapshot={snapshot} />
                )}
                {selectedWorkspace && visibleSources.length === 0 && (
                  <div className="empty-card compact-empty">
                    <div className="empty-icon">
                      <Search size={20} />
                    </div>
                    <h2>
                      {selectedWorkspace.sources.length
                        ? "No matching activity"
                        : "No source observations yet"}
                    </h2>
                    <p>
                      {selectedWorkspace.sources.length
                        ? "Try a different search or attention filter."
                        : "This workspace has no source snapshot to display. That is not evidence that no agents are active."}
                    </p>
                  </div>
                )}
                <div className="source-stack">
                  {visibleSources.map((source) => {
                    const query = search.trim().toLocaleLowerCase();
                    const sourceMatches = [
                      source.harness,
                      source.sessionId,
                      selectedWorkspace?.name ?? "",
                      selectedWorkspace?.path ?? "",
                    ].some((value) =>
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
                {recentObservations.length > 0 && (
                  <section
                    className="recent-panel"
                    aria-label="Recent observations"
                  >
                    <div className="recent-heading">
                      <div>
                        <h3>Recent observations</h3>
                        <p>Last-reported item update times—not an event log.</p>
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
              </section>
            </>
          )}
          <footer className="page-footer">
            <span>
              <ShieldCheck size={14} />
              Read-only local observations
            </span>
            <span>Freshness is not a work-state signal</span>
          </footer>
        </main>
        <main
          className="main-content usage-main"
          hidden={activeView !== "usage"}
        >
          <UsageView active={activeView === "usage"} />
          <QuotaView active={activeView === "quota"} />
        </main>
        <main
          className="main-content usage-main"
          hidden={activeView !== "coordinators"}
        >
          <CoordinatorsView active={activeView === "coordinators"} />
        </main>
      </div>
    </div>
  );
}

export default App;
