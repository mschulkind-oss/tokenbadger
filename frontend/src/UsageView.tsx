import { useState } from "react";
import {
  AlertCircle,
  BarChart3,
  CalendarDays,
  CircleDollarSign,
  Clock3,
  Coins,
  Database,
  Layers3,
  PieChart,
  ShieldAlert,
  Sparkles,
  WifiOff,
} from "lucide-react";
import { subscriptionText } from "./ledgerFormat";
import { dateTimeFormatter, DEFAULT_TIMEZONE } from "./time";
import { useUsage } from "./useUsage";
import type {
  UsageGroup,
  UsageObserved,
  UsageSubscription,
  UsageSnapshot,
  UsageTokens,
  UsageWindow,
  UsageWindowKey,
} from "./usageTypes";

const USAGE_WINDOWS: Array<{ key: UsageWindowKey; label: string }> = [
  { key: "today", label: "Today" },
  { key: "lastHour", label: "Last hour" },
  { key: "monthToDate", label: "Month to date" },
  { key: "allTime", label: "All retained" },
];

const TOKEN_COUNTERS: Array<{ key: keyof UsageTokens; label: string }> = [
  { key: "input", label: "Input" },
  { key: "output", label: "Output" },
  { key: "cacheRead", label: "Cache read" },
  { key: "cacheWrite", label: "Cache write" },
];

function formatCount(value: number): string {
  return new Intl.NumberFormat("en-US", { maximumFractionDigits: 0 }).format(
    value,
  );
}

function formatDateTime(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "Time unavailable";
  return dateTimeFormatter({
    dateStyle: "medium",
    timeStyle: "short",
  }).format(date);
}

function formatAmount(value: string): string {
  return `$${value} USD`;
}

function pluralEvents(value: number): string {
  return `${formatCount(value)} ${value === 1 ? "event" : "events"}`;
}

function observedTokens(observed: UsageObserved): number | null {
  const known = Object.values(observed.tokens).filter(
    (value): value is number => value !== null,
  );
  return known.length === 0 ? null : known.reduce((a, b) => a + b, 0);
}

function SubscriptionNote({ observed }: { observed?: UsageSubscription }) {
  const text =
    observed &&
    subscriptionText(observed.events, observedTokens(observed), {
      knownCostUSD: observed.knownCostUSD,
      costUSD: observed.costUSD,
      priced: observed.pricedEvents,
      unpriced: observed.unpricedEvents,
    });
  if (!text) return null;
  return <small className="usage-subscription">{text}</small>;
}

function CoverageNotes({ pricingScope }: { pricingScope: string }) {
  return (
    <div className="usage-notices">
      <div className="usage-notice coverage-notice">
        <ShieldAlert size={16} />
        <span>
          <strong>Observed local usage only.</strong> This is not complete
          invoice or agent coverage. Usage history is not a signal of current
          activity or liveness.
        </span>
      </div>
      <div className="usage-notice pricing-notice">
        <CircleDollarSign size={16} />
        <span>{pricingScope}</span>
      </div>
    </div>
  );
}

function CounterCard({
  observed,
  counter,
}: {
  observed: UsageObserved;
  counter: (typeof TOKEN_COUNTERS)[number];
}) {
  const value = observed.tokens[counter.key];
  const missing = observed.missing[counter.key];
  return (
    <article
      className="usage-counter-card"
      aria-label={`${counter.label} tokens`}
    >
      <span className="usage-counter-label">{counter.label}</span>
      <strong>{value === null ? "Unknown" : formatCount(value)}</strong>
      {missing > 0 ? (
        <small>
          Known subtotal · {pluralEvents(missing)} missing this counter
        </small>
      ) : value === null ? (
        <small>No value observed; unknown is not zero</small>
      ) : (
        <small>Observed counter value</small>
      )}
    </article>
  );
}

function PricingSummary({
  pricing,
  events,
}: {
  pricing: UsageWindow["pricing"];
  events: number;
}) {
  return (
    <section className="usage-pricing-card" aria-label="Bedrock price estimate">
      <div className="pricing-title-row">
        <span className="pricing-icon">
          <Coins size={18} />
        </span>
        <div>
          <span className="usage-kicker">BEDROCK LIST-PRICE SCOPE</span>
          <h3>Price estimate</h3>
        </div>
        <span
          className={`pricing-badge ${pricing.partial ? "price-partial" : "price-scoped"}`}
        >
          {pricing.partial ? "Partial" : "List price"}
        </span>
      </div>
      <div className="pricing-values">
        <div className="known-price">
          <span>Known Bedrock subtotal</span>
          <strong>{formatAmount(pricing.knownCostUSD)}</strong>
        </div>
        <div className="reported-price">
          <span>Complete observed estimate</span>
          <strong>
            {pricing.costUSD === null
              ? "Unknown"
              : formatAmount(pricing.costUSD)}
          </strong>
        </div>
      </div>
      <p className="price-explanation">
        {pricing.costUSD === null
          ? "The full observed cost is unknown; the known subtotal is not a complete total."
          : "This is a Bedrock list-price estimate of the observed responses, not an invoice."}
      </p>
      <div className="price-event-counts" aria-label="Price coverage counts">
        <span>{pluralEvents(pricing.pricedEvents)} priced</span>
        <span>{pluralEvents(pricing.unpricedEvents)} unpriced</span>
        <span>
          {pluralEvents(pricing.excludedEvents)} other-provider excluded
        </span>
        <span>{pluralEvents(pricing.zeroUsageEvents)} zero-usage</span>
      </div>
      {Object.keys(pricing.reasons).length > 0 && (
        <ul className="pricing-reasons" aria-label="Pricing reason counts">
          {Object.entries(pricing.reasons).map(([reason, count]) => (
            <li key={reason}>
              <span>{reason}</span>
              <span>{pluralEvents(count)}</span>
            </li>
          ))}
        </ul>
      )}
      {events === 0 && (
        <p className="zero-usage-note">
          No recorded usage in this window. This does not mean operation was
          free.
        </p>
      )}
    </section>
  );
}

function GroupBreakdown({
  title,
  icon,
  groups,
  groupLabel,
}: {
  title: string;
  icon: "model" | "agent" | "workspace";
  groups: UsageGroup[];
  groupLabel: string;
}) {
  const Icon =
    icon === "model" ? Layers3 : icon === "agent" ? PieChart : Database;
  return (
    <details className="usage-group" open>
      <summary>
        <Icon size={16} />
        <span>{title}</span>
        <span className="usage-group-count">{groups.length}</span>
      </summary>
      {groups.length === 0 ? (
        <p className="usage-group-empty">
          No {groupLabel.toLocaleLowerCase()} breakdown is available for this
          window.
        </p>
      ) : (
        <div className="usage-table-wrap">
          <table className="usage-table">
            <thead>
              <tr>
                <th scope="col">{groupLabel}</th>
                <th scope="col">Events</th>
                <th scope="col">Input / output</th>
                <th scope="col">Known Bedrock subtotal</th>
              </tr>
            </thead>
            <tbody>
              {groups.map((group) => (
                <tr key={group.key}>
                  <th scope="row">
                    <span className="group-name">{group.name}</span>
                  </th>
                  <td>{formatCount(group.observed.events)}</td>
                  <td>
                    {group.observed.tokens.input === null
                      ? "Unknown"
                      : formatCount(group.observed.tokens.input)}{" "}
                    /{" "}
                    {group.observed.tokens.output === null
                      ? "Unknown"
                      : formatCount(group.observed.tokens.output)}
                  </td>
                  <td>
                    <span className="group-price">
                      {formatAmount(group.pricing.knownCostUSD)}
                    </span>
                    {group.pricing.costUSD === null && (
                      <small className="group-unknown">Full cost unknown</small>
                    )}
                    {group.pricing.excludedEvents > 0 && (
                      <small className="group-unknown">
                        {pluralEvents(group.pricing.excludedEvents)} excluded
                        from price
                      </small>
                    )}
                    <SubscriptionNote observed={group.subscription} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </details>
  );
}

function DailyTrend({ daily }: { daily: UsageWindow[] }) {
  const maxEvents = Math.max(
    1,
    ...daily.map((window) => window.observed.events),
  );
  return (
    <section className="daily-trend" aria-label="Recent daily usage trend">
      <div className="usage-section-heading">
        <div>
          <span className="usage-section-icon">
            <BarChart3 size={16} />
          </span>
          <div>
            <h3>Recent daily trend</h3>
            <p>
              Dated observations only · undated events are listed separately
            </p>
          </div>
        </div>
      </div>
      {daily.length === 0 ? (
        <p className="usage-empty-inline">
          No dated usage in the recent daily bins.
        </p>
      ) : (
        <ol className="daily-list">
          {daily.map((window) => {
            const events = window.observed.events;
            const width =
              events === 0 ? 0 : Math.max(2, (events / maxEvents) * 100);
            return (
              <li key={window.date}>
                <time dateTime={window.date}>{window.date}</time>
                <span className="daily-bar-track" aria-hidden="true">
                  <span className="daily-bar" style={{ width: `${width}%` }} />
                </span>
                <strong>{pluralEvents(events)}</strong>
                <span className="daily-cost">
                  Known subtotal {formatAmount(window.pricing.knownCostUSD)}
                </span>
              </li>
            );
          })}
        </ol>
      )}
    </section>
  );
}

function UsageReady({
  snapshot,
  windowKey,
  onWindowChange,
}: {
  snapshot: UsageSnapshot;
  windowKey: UsageWindowKey;
  onWindowChange: (key: UsageWindowKey) => void;
}) {
  const currentWindow = snapshot.rangeOnly
    ? snapshot.range
    : snapshot.windows?.[windowKey];
  const hasNoRecordedUsage =
    currentWindow?.observed.events === 0 &&
    (currentWindow.subscription?.events ?? 0) === 0;
  return (
    <>
      <CoverageNotes pricingScope={snapshot.pricingScope} />
      {!snapshot.rangeOnly && (
        <div
          className="usage-window-nav"
          role="group"
          aria-label="Usage time window"
        >
          {USAGE_WINDOWS.map(({ key, label }) => (
            <button
              key={key}
              type="button"
              aria-pressed={windowKey === key}
              className={windowKey === key ? "window-selected" : ""}
              onClick={() => onWindowChange(key)}
            >
              {label}
            </button>
          ))}
        </div>
      )}
      <div className="usage-period-meta">
        <span>
          <CalendarDays size={14} />
          {currentWindow
            ? `${formatDateTime(currentWindow.start)} — ${formatDateTime(currentWindow.end)} ${DEFAULT_TIMEZONE}`
            : "Window unavailable"}
        </span>
        {snapshot.generatedAt && (
          <span>
            <Clock3 size={14} />
            Snapshot {formatDateTime(snapshot.generatedAt)} {DEFAULT_TIMEZONE}
          </span>
        )}
      </div>
      {currentWindow?.clientCost && (
        <section aria-label="Client estimate">
          <h3>Client-calculated estimate · non-additive</h3>
          <p>
            ${currentWindow.clientCost.knownUSD} USD known from{" "}
            {currentWindow.clientCost.records} records;{" "}
            {currentWindow.clientCost.missing} missing. Not added to catalog
            estimates; not an invoice. Missing costs are unknown, not free.
          </p>
        </section>
      )}
      {currentWindow?.independentEvidence && (
        <section aria-label="Independent evidence">
          <h3>Independent operations · non-additive</h3>
          <p>
            {currentWindow.independentEvidence.operations} operations;
            overlapping evidence, not additional billed requests.{" "}
            {currentWindow.independentEvidence.summaryRecords} summary records
            and {currentWindow.independentEvidence.diagnosticRecords} diagnostic
            records remain separate.
          </p>
          {TOKEN_COUNTERS.map((counter) => (
            <p key={counter.key}>
              {counter.label}:{" "}
              {currentWindow.independentEvidence!.tokens[counter.key] ??
                "Unknown"}{" "}
              ({currentWindow.independentEvidence!.missing[counter.key]}{" "}
              missing)
            </p>
          ))}
          {currentWindow.independentEvidence.summaryObserved && (
            <p>
              Separate summary counters:{" "}
              {TOKEN_COUNTERS.map(
                (counter) =>
                  `${counter.label} ${currentWindow.independentEvidence!.summaryObserved!.tokens[counter.key] ?? "Unknown"}`,
              ).join(" · ")}
            </p>
          )}
        </section>
      )}
      {hasNoRecordedUsage && (
        <div className="no-usage-banner">
          <AlertCircle size={16} />
          <span>
            <strong>No recorded usage in this window.</strong> Unknown counters
            are not zero, and an empty observation is not proof of free
            operation.
          </span>
        </div>
      )}
      {currentWindow && (
        <>
          <div className="usage-overview">
            <section
              className="token-section"
              aria-label="Observed token counters"
            >
              <div className="usage-section-heading">
                <div>
                  <span className="usage-section-icon">
                    <BarChart3 size={16} />
                  </span>
                  <div>
                    <h3>Observed token counters</h3>
                    <p>
                      {pluralEvents(currentWindow.observed.events)} in this
                      window · missing values are not replaced with zero
                    </p>
                    <SubscriptionNote observed={currentWindow.subscription} />
                  </div>
                </div>
              </div>
              <div className="usage-counters">
                {TOKEN_COUNTERS.map((counter) => (
                  <CounterCard
                    key={counter.key}
                    observed={currentWindow.observed}
                    counter={counter}
                  />
                ))}
              </div>
              {Object.keys(currentWindow.observed.writes).length > 0 && (
                <details className="write-breakdown">
                  <summary>
                    Cache-write duration details{" "}
                    <span>included within cache-write tokens</span>
                  </summary>
                  <ul>
                    {Object.entries(currentWindow.observed.writes).map(
                      ([duration, count]) => (
                        <li key={duration}>
                          <span>{duration}</span>
                          <strong>{formatCount(count)}</strong>
                        </li>
                      ),
                    )}
                  </ul>
                </details>
              )}
            </section>
            <PricingSummary
              pricing={currentWindow.pricing}
              events={
                currentWindow.observed.events +
                (currentWindow.subscription?.events ?? 0)
              }
            />
          </div>
          <div className="usage-groups-heading">
            <h3>Usage breakdown</h3>
            <p>Tokens stay visible for responses that could not be priced.</p>
          </div>
          <div className="usage-groups">
            <GroupBreakdown
              title="By model"
              groupLabel="Model"
              icon="model"
              groups={currentWindow.byModel}
            />
            <GroupBreakdown
              title="By agent"
              groupLabel="Agent"
              icon="agent"
              groups={currentWindow.byAgent}
            />
            <GroupBreakdown
              title="By workspace"
              groupLabel="Workspace"
              icon="workspace"
              groups={currentWindow.byWorkspace}
            />
          </div>
          <DailyTrend daily={snapshot.daily} />
          <div className="undated-note">
            <Clock3 size={15} />
            <span>
              <strong>{pluralEvents(snapshot.undatedEvents)} undated</strong> —
              kept outside all dated window totals, including “All retained”.
            </span>
          </div>
        </>
      )}
      {snapshot.diagnostics.length > 0 && (
        <UsageDiagnostics diagnostics={snapshot.diagnostics} />
      )}
    </>
  );
}

function UsageDiagnostics({
  diagnostics,
}: {
  diagnostics: UsageSnapshot["diagnostics"];
}) {
  return (
    <details className="usage-diagnostics">
      <summary>
        <AlertCircle size={15} />
        {diagnostics.length} usage{" "}
        {diagnostics.length === 1 ? "diagnostic" : "diagnostics"}
      </summary>
      <ul>
        {diagnostics.map(({ code, count }) => (
          <li key={code}>
            <strong>{code}</strong>
            <span>{pluralEvents(count)}</span>
          </li>
        ))}
      </ul>
    </details>
  );
}

function StatusPanel({
  snapshot,
  error,
  connection,
}: {
  snapshot: UsageSnapshot | null;
  error: string | null;
  connection: "connecting" | "connected" | "disconnected";
}) {
  if (connection === "disconnected") {
    return (
      <div className="usage-status-card status-unavailable" role="status">
        <span className="usage-status-icon">
          <WifiOff size={21} />
        </span>
        <h2>Usage service unavailable</h2>
        <p>
          {error ??
            "Usage data could not be loaded. The view will retry automatically."}
        </p>
        <small>
          No usage totals are assumed while the service is unreachable.
        </small>
      </div>
    );
  }
  if (snapshot?.status === "disabled") {
    return (
      <div className="usage-status-card status-disabled">
        <span className="usage-status-icon">
          <Database size={21} />
        </span>
        <h2>Usage history is disabled</h2>
        <p>
          The local service has not enabled usage history. No activity data is
          converted into usage totals.
        </p>
      </div>
    );
  }
  if (snapshot?.status === "unavailable") {
    return (
      <div className="usage-status-card status-unavailable">
        <span className="usage-status-icon">
          <WifiOff size={21} />
        </span>
        <h2>Usage history unavailable</h2>
        <p>
          The usage service responded, but retained usage could not be provided.
          Activity monitoring remains a separate view.
        </p>
        {snapshot.diagnostics.length > 0 && (
          <UsageDiagnostics diagnostics={snapshot.diagnostics} />
        )}
      </div>
    );
  }
  if (
    !snapshot ||
    snapshot.status === "loading" ||
    connection === "connecting"
  ) {
    return (
      <div className="usage-loading-card" role="status">
        <span className="loading-spinner" />
        <span>Loading retained usage observations…</span>
      </div>
    );
  }
  return null;
}

export function UsageView({ active }: { active: boolean }) {
  const { snapshot, connection, error } = useUsage(active);
  const [windowKey, setWindowKey] = useState<UsageWindowKey>("today");
  return (
    <div className="usage-view" hidden={!active}>
      <div className="page-heading usage-page-heading">
        <div>
          <div className="eyebrow">
            <span className="eyebrow-dot" /> HISTORICAL USAGE
          </div>
          <h1>
            Usage overview<span className="heading-period">.</span>
          </h1>
          <p>
            Historical token and bounded cost observations. These totals do not
            describe what is active now.
          </p>
        </div>
        <div className={`usage-connection usage-connection-${connection}`}>
          {connection === "connected" ? (
            <Database size={14} />
          ) : connection === "disconnected" ? (
            <WifiOff size={14} />
          ) : (
            <Clock3 size={14} />
          )}
          {connection === "connected"
            ? "Usage connected"
            : connection === "disconnected"
              ? "Retrying usage"
              : "Loading usage"}
        </div>
      </div>
      {snapshot?.mode === "demo" && (
        <div className="usage-demo-banner">
          <Sparkles size={16} />
          <span>
            <strong>Synthetic demo history.</strong> These usage observations
            are examples only and do not represent real provider activity or
            charges.
          </span>
        </div>
      )}
      {snapshot?.status === "ready" && connection === "disconnected" && (
        <div className="usage-reconnect-banner" role="status">
          <WifiOff size={15} />
          <span>
            {error ?? "Usage updates are disconnected."} The last validated
            historical snapshot remains visible while retrying.
          </span>
        </div>
      )}
      {snapshot && (
        <div aria-label="Cache freshness" className="usage-reconnect-banner">
          <p>
            Report timezone: {snapshot.timezone}. Window boundaries use this
            timezone; timestamps are displayed in {DEFAULT_TIMEZONE}.
          </p>
          {snapshot.status !== "ready" && (
            <p>
              Cache phase: {snapshot.status}. Retained observations may be
              incomplete or stale.
            </p>
          )}
          {snapshot.cache && (
            <div>
              <p>
                {snapshot.cache.filesCompleted} files completed ·{" "}
                {snapshot.cache.filesPending} pending ·{" "}
                {snapshot.cache.bytesCommitted} bytes committed.{" "}
                {snapshot.cache.complete
                  ? "Initialization complete."
                  : "Initialization incomplete."}{" "}
                {snapshot.cache.stale
                  ? "Stale retained data."
                  : "Cache is current."}
              </p>
              <p>
                Last successful ingestion:{" "}
                {snapshot.cache.lastSuccessAt
                  ? `${formatDateTime(snapshot.cache.lastSuccessAt)} ${DEFAULT_TIMEZONE}`
                  : "Not yet successful"}
                . Projection time is not ingestion freshness.
              </p>
              {snapshot.cache.diagnostics.map((diagnostic) => (
                <p key={diagnostic.code}>
                  {diagnostic.code}: {diagnostic.count}
                </p>
              ))}
            </div>
          )}
        </div>
      )}
      {snapshot && (snapshot.windows || snapshot.range) ? (
        <UsageReady
          snapshot={snapshot}
          windowKey={windowKey}
          onWindowChange={setWindowKey}
        />
      ) : (
        <StatusPanel
          snapshot={snapshot}
          error={error}
          connection={connection}
        />
      )}
      <footer className="page-footer usage-footer">
        <span>
          <ShieldAlert size={14} />
          Observed history only · not invoice or liveness data
        </span>
        {snapshot?.generatedAt && (
          <span>
            Updated {formatDateTime(snapshot.generatedAt)} {DEFAULT_TIMEZONE}
          </span>
        )}
      </footer>
    </div>
  );
}
