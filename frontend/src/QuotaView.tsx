import { useMemo, useState } from "react";
import { AlertCircle, Clock3, ShieldAlert } from "lucide-react";
import {
  KpiStrip,
  ProvenanceLine,
  ShareBar,
  SurfaceState,
  formatCount,
  type KpiItem,
} from "./design-system";
import { dateTimeFormatter, DEFAULT_TIMEZONE } from "./time";
import { useQuota } from "./useQuota";
import type {
  QuotaAccount,
  QuotaExtraUsage,
  QuotaHistory,
  QuotaObservation,
  QuotaWindow,
} from "./quotaTypes";

export interface QuotaViewProps {
  active: boolean;
  mode?: "live" | "offline";
  profile?: string;
  refreshKey?: number;
}

function formatDateTime(value: string | null): string {
  if (!value) return "Unknown";
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "Time unavailable";
  return dateTimeFormatter({
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

function formatResetCountdown(resetsAt: string | null): string | null {
  if (!resetsAt) return null;
  const target = Date.parse(resetsAt);
  if (!Number.isFinite(target)) return null;
  const diffMs = target - Date.now();
  if (diffMs <= 0) return "reset due";
  const totalMinutes = Math.floor(diffMs / 60_000);
  const hours = Math.floor(totalMinutes / 60);
  const minutes = totalMinutes % 60;
  if (hours >= 24) {
    const days = Math.floor(hours / 24);
    const remHours = hours % 24;
    return `resets in ${days}d ${remHours}h`;
  }
  if (hours > 0) return `resets in ${hours}h ${minutes}m`;
  return `resets in ${minutes}m`;
}

function formatNumber(value: number | null): string {
  return value === null
    ? "Unknown"
    : new Intl.NumberFormat("en-US", { maximumFractionDigits: 2 }).format(
        value,
      );
}

function freshnessLabel(account: QuotaAccount): string {
  if (account.latest && account.latest.status !== "ok")
    return "Latest attempt failed";
  switch (account.freshness) {
    case "fresh":
      return "Fresh observation";
    case "stale":
      return "Stale observation";
    case "unavailable":
      return "Latest observation unavailable";
    case "unknown":
      return "Freshness unknown";
  }
}

function coverageLabel(account: QuotaAccount): string {
  switch (account.coverage) {
    case "supported":
      return "Quota source supported";
    case "missing_credentials":
      return "Credentials not found";
    case "unsupported":
      return "Quota source unsupported";
  }
}

function RecentAccountEdges({
  history,
  account,
}: {
  history: QuotaHistory | null;
  account: QuotaAccount;
}) {
  const edges = useMemo(() => {
    if (!history) return [];
    return history.observations
      .filter(
        (observation) =>
          observation.accountKey === account.accountKey &&
          observation.provider === account.provider,
      )
      .slice(-8)
      .reverse()
      .flatMap((observation) =>
        observation.edges.map((edge) => ({ observation, edge })),
      )
      .slice(0, 12);
  }, [history, account.accountKey, account.provider]);

  if (!history)
    return <p className="quota-empty">Quota edge history is loading.</p>;
  if (edges.length === 0)
    return <p className="quota-empty">No recent quota edges.</p>;
  return (
    <ul className="quota-edge-list">
      {edges.map(({ observation, edge }, index) => (
        <li
          key={`${observation.id}-${edge.windowId ?? "account"}-${edge.kind}-${index}`}
        >
          <span>{edge.kind.replaceAll("_", " ")}</span>
          {edge.windowId && <small>{edge.windowId}</small>}
          {edge.utilizationDelta !== null && (
            <small>
              reported change {formatNumber(edge.utilizationDelta)} points
            </small>
          )}
          <small className="tb-num">{formatDateTime(observation.observedAt)}</small>
        </li>
      ))}
    </ul>
  );
}

function WindowCard({ window }: { window: QuotaWindow }) {
  const countdown = formatResetCountdown(window.resetsAt);
  return (
    <article
      className="quota-window"
      aria-label={`${window.label} quota window`}
    >
      <div className="quota-window-heading">
        <div>
          <span className="quota-kicker">ALLOWANCE WINDOW</span>
          <h4>{window.label}</h4>
        </div>
        <strong className="quota-percent tb-num">
          {window.utilizationPercent === null
            ? "Unknown"
            : `${formatNumber(window.utilizationPercent)}%`}
        </strong>
      </div>
      <div style={{ margin: "6px 0" }}>
        <ShareBar
          pct={window.utilizationPercent}
          tone="plan"
          ariaLabel={`${window.label} utilization`}
        />
      </div>
      <dl className="quota-window-values">
        <div>
          <dt>Observed reset</dt>
          <dd className="tb-num">
            {formatDateTime(window.resetsAt)}
            {countdown ? ` (${countdown})` : ""}
          </dd>
        </div>
        <div>
          <dt>Availability</dt>
          <dd>
            {window.available === null
              ? "Unknown"
              : window.available
                ? "Available"
                : "Unavailable"}
          </dd>
        </div>
        <div>
          <dt>Reported limit</dt>
          <dd className="tb-num">
            {window.limit === null
              ? "Unknown"
              : `${formatNumber(window.limit)}${window.unit ? ` ${window.unit}` : ""}`}
          </dd>
        </div>
        <div>
          <dt>Reported remaining</dt>
          <dd className="tb-num">
            {window.remaining === null
              ? "Unknown"
              : `${formatNumber(window.remaining)}${window.unit ? ` ${window.unit}` : ""}`}
          </dd>
        </div>
      </dl>
      {window.reported && (
        <p className="quota-reported-amounts">
          Provider-reported amounts (currency unverified): limit{" "}
          {formatNumber(window.reported.limitDollars)}, used{" "}
          {formatNumber(window.reported.usedDollars)}, remaining{" "}
          {formatNumber(window.reported.remainingDollars)}.
        </p>
      )}
    </article>
  );
}

function policyState(value: boolean | null): string {
  return value === null ? "Unknown" : value ? "Yes" : "No";
}

function ExtraUsageCard({ evidence }: { evidence: QuotaExtraUsage }) {
  return (
    <article
      className="quota-window quota-extra-usage"
      aria-label="Extra usage policy evidence"
    >
      <div className="quota-window-heading">
        <div>
          <span className="quota-kicker">EXTRA-USAGE POLICY EVIDENCE</span>
          <h4>Extra usage</h4>
        </div>
        <strong className="quota-percent tb-num">
          {evidence.utilizationPercent === null
            ? "Unknown"
            : `${formatNumber(evidence.utilizationPercent)}%`}
        </strong>
      </div>
      <div style={{ margin: "6px 0" }}>
        <ShareBar
          pct={evidence.utilizationPercent}
          tone="accent"
          ariaLabel="Extra usage threshold utilization"
        />
      </div>
      <dl className="quota-window-values">
        <div>
          <dt>Enabled</dt>
          <dd>{policyState(evidence.enabled)}</dd>
        </div>
        <div>
          <dt>User disabled</dt>
          <dd>{policyState(evidence.userDisabled)}</dd>
        </div>
        <div>
          <dt>Spend limit reached</dt>
          <dd>{policyState(evidence.spendLimitReached)}</dd>
        </div>
        <div>
          <dt>Monthly limit (unit not inferred)</dt>
          <dd className="tb-num">{formatNumber(evidence.monthlyLimit)}</dd>
        </div>
        <div>
          <dt>Used credits</dt>
          <dd className="tb-num">{formatNumber(evidence.usedCredits)}</dd>
        </div>
        <div>
          <dt>Reported currency</dt>
          <dd>{evidence.currency ?? "Unverified / unknown"}</dd>
        </div>
      </dl>
      <p className="quota-reported-amounts">
        Reported values are shown as provided; credits and limits are not
        converted to money.
        {evidence.decimalPlaces !== null &&
          ` Reported decimal places: ${evidence.decimalPlaces}.`}
      </p>
    </article>
  );
}

function LatestFailure({ observation }: { observation: QuotaObservation }) {
  if (observation.status === "ok") return null;
  const label = observation.status.replaceAll("_", " ");
  return (
    <div className="quota-account-warning">
      <AlertCircle size={16} aria-hidden="true" />
      <span>
        Latest attempt: {label}. The displayed values, if any, are from the last
        successful observation.
      </span>
    </div>
  );
}

function AccountCard({
  account,
  history,
}: {
  account: QuotaAccount;
  history: QuotaHistory | null;
}) {
  const observation = account.current;
  const windows = observation?.windows ?? [];
  return (
    <article className="quota-account-card">
      <header className="quota-account-heading">
        <div>
          <span className="quota-kicker">{account.provider}</span>
          <h3>{account.accountLabel}</h3>
        </div>
        <span className={`quota-badge quota-${account.freshness}`}>
          {freshnessLabel(account)}
        </span>
      </header>
      <p className="quota-coverage">
        <ShieldAlert size={15} aria-hidden="true" />
        {coverageLabel(account)} · account identity unverified
      </p>
      {account.coverage === "unsupported" && (
        <p className="quota-coverage-note">
          No quota adapter is available for this provider. No usage or quota is
          inferred from activity records.
        </p>
      )}
      {account.coverage === "missing_credentials" && (
        <p className="quota-coverage-note">
          No supported credential source was found. Existing quota values are
          unknown, not zero.
        </p>
      )}
      {account.latest && <LatestFailure observation={account.latest} />}
      {!observation && (
        <p className="quota-empty">
          No successful quota observation is available.
        </p>
      )}
      <div className="quota-observation-meta">
        <span>
          <Clock3 size={14} aria-hidden="true" /> Last successful observation:{" "}
          {formatDateTime(observation?.observedAt ?? null)}
        </span>
        <span>
          Previous success:{" "}
          {formatDateTime(account.previous?.observedAt ?? null)}
        </span>
        {account.nextAttemptAt && (
          <span>Next attempt: {formatDateTime(account.nextAttemptAt)}</span>
        )}
      </div>
      {windows.length > 0 || observation?.extraUsage ? (
        <div className="quota-window-grid">
          {windows.map((window) => (
            <WindowCard key={window.id} window={window} />
          ))}
          {observation?.extraUsage && (
            <ExtraUsageCard evidence={observation.extraUsage} />
          )}
        </div>
      ) : observation ? (
        <p className="quota-empty">
          No quota windows were reported; this is not a zero allowance.
        </p>
      ) : null}
      <section
        className="quota-edges"
        aria-label={`${account.provider} recent quota edges`}
      >
        <h4>Recent observed edges</h4>
        <RecentAccountEdges history={history} account={account} />
      </section>
    </article>
  );
}

export function QuotaView({
  active,
  mode = "live",
  profile,
  refreshKey = 0,
}: QuotaViewProps) {
  const [retryTick, setRetryTick] = useState(0);
  const feed = useQuota(active, {
    mode,
    profile,
    useV1: true,
    refreshKey: refreshKey + retryTick,
  });
  const hasData = feed.snapshot !== null;
  const disconnected =
    feed.snapshotConnection === "disconnected" ||
    feed.historyConnection === "disconnected";

  const kpiItems = useMemo<KpiItem[]>(() => {
    const accounts = feed.snapshot?.accounts ?? [];
    const supported = accounts.filter((a) => a.coverage === "supported").length;
    const fresh = accounts.filter((a) => a.freshness === "fresh").length;
    return [
      {
        id: "accounts",
        label: "Accounts",
        value: formatCount(accounts.length),
      },
      {
        id: "supported",
        label: "Supported",
        value: formatCount(supported),
      },
      {
        id: "fresh",
        label: "Fresh",
        value: formatCount(fresh),
        tone: fresh > 0 ? "plan" : "muted",
      },
      {
        id: "mode",
        label: "Mode",
        value: mode === "offline" ? "offline" : "observed",
        tone: mode === "offline" ? "muted" : "default",
      },
    ];
  }, [feed.snapshot, mode]);

  return (
    <section className="quota-view" aria-labelledby="quota-title">
      <header className="quota-view-heading">
        <div>
          <span className="quota-kicker">PROVIDER ALLOWANCE OBSERVATIONS</span>
          <h2 id="quota-title">Quota</h2>
          <p>
            Safe provider-reported allowance windows and observed changes. This
            is not token accounting, an invoice, or proof of account identity.
          </p>
        </div>
        {feed.snapshot?.mode === "demo" && (
          <span className="quota-demo-badge">Synthetic demo data</span>
        )}
      </header>
      <ProvenanceLine
        windowLabel={mode === "offline" ? "snapshot" : "observed"}
        grain="observed"
        n={feed.snapshot?.accounts.length}
        nUnit="accounts"
        partial={mode === "offline"}
      />
      {mode === "offline" && feed.snapshot && (
        <SurfaceState
          kind="offline"
          message={`Offline snapshot — showing retained quota observations as of ${formatDateTime(feed.snapshot.generatedAt)}.`}
        />
      )}
      {disconnected && (
        <SurfaceState
          kind={hasData ? "partial" : "error"}
          staleData={hasData}
          message={
            feed.snapshotError ??
            feed.historyError ??
            "Quota data disconnected."
          }
          onRetry={feed.retry}
        />
      )}
      {feed.snapshotError && feed.historyError && (
        <p className="quota-secondary-error">{feed.historyError}</p>
      )}
      {!hasData ? (
        !disconnected && (
          <SurfaceState
            kind="loading"
            message={
              active ? "Loading quota coverage…" : "Quota panel is inactive."
            }
          />
        )
      ) : (
        <>
          <KpiStrip items={kpiItems} ariaLabel="Quota coverage summary" />
          {feed.snapshot?.status === "loading" && (
            <p className="quota-loading">Quota collection is starting.</p>
          )}
          {feed.snapshot?.diagnostics.map((diagnostic) => (
            <p className="quota-diagnostic" key={diagnostic.code}>
              {diagnostic.code.replaceAll("-", " ")}: {diagnostic.count}
            </p>
          ))}
          {feed.snapshot && feed.snapshot.accounts.length > 0 ? (
            <section
              className="quota-account-list"
              aria-label="Provider quota accounts"
            >
              {feed.snapshot.accounts.map((account) => (
                <AccountCard
                  key={`${account.provider}-${account.accountKey}`}
                  account={account}
                  history={feed.history}
                />
              ))}
            </section>
          ) : feed.snapshot?.status === "disabled" ? (
            <SurfaceState
              kind="empty"
              message="Quota collection is disabled."
            />
          ) : feed.snapshot?.status === "unavailable" ? (
            <SurfaceState
              kind="error"
              message="Quota data is currently unavailable."
              onRetry={() => setRetryTick((t) => t + 1)}
            />
          ) : (
            <SurfaceState
              kind="empty"
              message={
                mode === "offline"
                  ? "No quota observations in snapshot."
                  : "No quota account coverage is available."
              }
            />
          )}
          {feed.snapshot && (
            <footer className="quota-retention">
              Snapshot generated {formatDateTime(feed.snapshot.generatedAt)} ·{" "}
              {DEFAULT_TIMEZONE} · History view bounds:{" "}
              {feed.snapshot.retention.days} days, up to{" "}
              {feed.snapshot.retention.maxObservations.toLocaleString("en-US")}{" "}
              observations
              {feed.snapshot.retention.truncated ? " · view is truncated" : ""}.
            </footer>
          )}
        </>
      )}
    </section>
  );
}
