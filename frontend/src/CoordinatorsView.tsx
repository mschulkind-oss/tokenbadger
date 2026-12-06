import { useMemo, useState } from "react";
import type { ReactNode } from "react";
import {
  AlertCircle,
  ArrowLeft,
  ChevronRight,
  Network,
  ShieldAlert,
  WifiOff,
} from "lucide-react";
import { coordinatorsUrl, sessionUrl } from "./ledgerApi";
import type { LedgerRequest } from "./ledgerApi";
import {
  formatUSD,
  requestedLabel,
  sortRuns,
  subscriptionText,
  subscriptionTokens,
  workersByModel,
} from "./ledgerFormat";
import type { ModelGroup } from "./ledgerFormat";
import { FLAG_CODES } from "./ledgerTypes";
import type {
  CoordinatorSession,
  Coordinators,
  LedgerCoverage,
  LedgerFlag,
  LedgerHarness,
  LedgerRun,
  LedgerSession,
  LedgerStatus,
  LedgerSubscription,
  LedgerTokens,
  LedgerUsage,
} from "./ledgerTypes";
import { useLedger } from "./useLedger";
import type { LedgerFeed } from "./useLedger";
import { dateTimeFormatter } from "./time";
import "./coordinators.css";

export interface CoordinatorsViewProps {
  active: boolean;
}

type Preset = "24h" | "7d" | "custom";

const HOUR_MS = 3_600_000;
const PRESET_MS: Record<Exclude<Preset, "custom">, number> = {
  "24h": 24 * HOUR_MS,
  "7d": 7 * 24 * HOUR_MS,
};

const FLAG_TEXT: Record<LedgerFlag, { label: string; meaning: string }> = {
  "older-than-catalog": {
    label: "Older than catalog",
    meaning:
      "The catalog has a newer model of the same family than the one observed.",
  },
  "request-not-recorded": {
    label: "Request not recorded",
    meaning:
      "No launch record or sidecar was found, so the requested alias is unknown.",
  },
  "resolved-differs-from-observed": {
    label: "Resolved differs from observed",
    meaning:
      "The launch resolved to one model and the responses record another.",
  },
  "several-observed-models": {
    label: "Several observed models",
    meaning: "The run recorded more than one model.",
  },
};

const ERROR_TEXT: Record<string, string> = {
  "ledger-not-created":
    "The usage ledger has not been created yet, so nothing has been collected into it.",
  "ledger-unavailable": "The usage ledger could not be opened.",
  "ledger-state-unsafe":
    "The ledger state directory is not safe to read, so the ledger was not opened.",
  "ledger-schema-newer":
    "The ledger was written by a newer version of this program.",
  "ledger-foreign-file": "The ledger file is not one this program created.",
  "ledger-migration-failed": "The ledger could not be migrated.",
  "catalog-load-failed": "The price catalog could not be loaded.",
  "ledger-read-failed": "The ledger could not be read.",
  "session-not-found": "No such session is recorded in the ledger.",
  "since-model-not-observed":
    "The coordinator never observed that model in this session.",
  "reprice-model-not-in-catalog":
    "That scenario model is not in the price catalog.",
  "invalid-range": "The start of the range must be before its end.",
  "invalid-time": "A range time was not a valid instant.",
  "request-timeout": "The ledger did not answer within 15 seconds.",
  unreachable: "The ledger service could not be reached.",
  "malformed-response": "The ledger answered with data this page cannot read.",
  "request-failed": "The ledger request failed.",
};

function errorText(code: string): string {
  return ERROR_TEXT[code] ?? "The ledger refused the request.";
}

const numberFormat = new Intl.NumberFormat("en-US");

function formatCount(value: number): string {
  return numberFormat.format(value);
}

function formatBytes(value: number): string {
  if (value < 1024) return `${formatCount(value)} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let scaled = value;
  let unit = -1;
  while (scaled >= 1024 && unit < units.length - 1) {
    scaled /= 1024;
    unit += 1;
  }
  return `${scaled.toFixed(1)} ${units[unit]}`;
}

function formatInstant(value: string | null, empty = "Unknown"): string {
  if (!value) return empty;
  const date = new Date(value);
  if (Number.isNaN(date.valueOf())) return "Time unavailable";
  return dateTimeFormatter({
    month: "short",
    day: "numeric",
    year: "numeric",
    hour: "numeric",
    minute: "2-digit",
    timeZoneName: "short",
  }).format(date);
}

function basename(path: string): string {
  return path.split("/").filter(Boolean).at(-1) ?? path;
}

function shortId(id: string): string {
  return id.length > 13 ? `${id.slice(0, 8)}…` : id;
}

function Cost({
  usage,
}: {
  usage: Pick<LedgerUsage, "costUSD" | "knownCostUSD">;
}) {
  if (usage.costUSD !== null)
    return (
      <span className="coord-cost" title={`$${usage.costUSD}`}>
        {formatUSD(usage.costUSD)}
      </span>
    );
  return (
    <span className="coord-cost coord-cost-unpriced">
      <strong>Unpriced</strong>
      <small title={`$${usage.knownCostUSD}`}>
        at least {formatUSD(usage.knownCostUSD)} known
      </small>
    </span>
  );
}

function Chip({
  children,
  title,
  tone = "plain",
}: {
  children: ReactNode;
  title?: string;
  tone?: "plain" | "model" | "warn" | "scope";
}) {
  return (
    <span className={`coord-chip coord-chip-${tone}`} title={title}>
      {children}
    </span>
  );
}

function ModelChips({ models, empty }: { models: string[]; empty: string }) {
  if (models.length === 0) return <span className="coord-faint">{empty}</span>;
  return (
    <span className="coord-chips">
      {models.map((model) => (
        <Chip key={model} tone="model">
          {model}
        </Chip>
      ))}
    </span>
  );
}

function FlagChips({ flags }: { flags: LedgerFlag[] }) {
  if (flags.length === 0) return <span className="coord-faint">None</span>;
  return (
    <span className="coord-chips">
      {flags.map((flag) => (
        <Chip key={flag} tone="warn" title={FLAG_TEXT[flag].meaning}>
          {FLAG_TEXT[flag].label}
        </Chip>
      ))}
    </span>
  );
}

function usageNotes(usage: LedgerUsage): string[] {
  const notes: string[] = [];
  const add = (count: number, text: string) => {
    if (count > 0) notes.push(`${formatCount(count)} ${text}`);
  };
  add(usage.unpriced, "unpriced");
  add(usage.nonTerminal, "non-terminal");
  add(usage.unknownCounter, "with an unknown counter");
  add(usage.routeAssumed, "route assumed");
  add(usage.durationInferred, "cache duration inferred");
  add(usage.providerUnknown, "provider unknown");
  return notes;
}

function UsageNotes({ usage }: { usage: LedgerUsage }) {
  const notes = usageNotes(usage);
  if (notes.length === 0) return null;
  return <small className="coord-notes">Responses: {notes.join(", ")}</small>;
}

function SubscriptionLine({ sub }: { sub: LedgerSubscription }) {
  const text = subscriptionText(sub.responses, subscriptionTokens(sub), sub);
  if (!text) return null;
  return <small className="coord-subscription coord-block">{text}</small>;
}

interface BarPart {
  label: string;
  usage: LedgerUsage;
  tone: "coordinator" | "new" | "continuing" | "workers";
}

function SplitBar({ parts, caption }: { parts: BarPart[]; caption: string }) {
  const values = parts.map((part) => Number(part.usage.knownCostUSD));
  const total = values.reduce((sum, value) => sum + value, 0);
  const percent = (value: number) => (total > 0 ? (value / total) * 100 : 0);
  const summary = parts
    .map(
      (part, index) => `${part.label} ${percent(values[index]!).toFixed(0)}%`,
    )
    .join(", ");
  return (
    <div className="coord-split">
      <div
        className="coord-bar-track"
        role="img"
        aria-label={`${caption}: ${total > 0 ? summary : "no priced usage"}`}
      >
        {parts.map((part, index) => (
          <span
            key={part.label}
            className={`coord-bar-fill coord-tone-${part.tone}`}
            style={{ width: `${percent(values[index]!)}%` }}
          />
        ))}
      </div>
      <ul className="coord-legend">
        {parts.map((part, index) => (
          <li key={part.label}>
            <span className={`coord-swatch coord-tone-${part.tone}`} />
            {part.label}
            <Cost usage={part.usage} />
            <small>{percent(values[index]!).toFixed(0)}% of known cost</small>
          </li>
        ))}
      </ul>
    </div>
  );
}

function Notice({
  tone,
  icon,
  title,
  children,
}: {
  tone: "warn" | "error" | "info";
  icon: ReactNode;
  title: string;
  children: ReactNode;
}) {
  return (
    <div className={`coord-notice coord-notice-${tone}`} role="status">
      {icon}
      <div>
        <strong>{title}</strong>
        <p>{children}</p>
      </div>
    </div>
  );
}

function StatusStrip({ feed }: { feed: LedgerFeed }) {
  const { status, connection, statusError } = feed;
  if (!status) {
    if (connection === "connecting")
      return <p className="coord-status-line">Reading ledger status…</p>;
    return (
      <Notice
        tone="error"
        icon={<WifiOff size={18} />}
        title="Ledger status unavailable"
      >
        {errorText(statusError ?? "unreachable")} Retrying every 5 seconds.
        Nothing is assumed about collection or usage while status is missing.
      </Notice>
    );
  }
  return (
    <section className="coord-status" aria-label="Ledger status">
      {connection === "disconnected" && (
        <Notice
          tone="warn"
          icon={<WifiOff size={18} />}
          title="Status refresh failed"
        >
          {errorText(statusError ?? "unreachable")} Showing the last status read
          at {formatInstant(status.generatedAt)}.
        </Notice>
      )}
      <CollectorLine status={status} />
      <dl className="coord-facts">
        <div>
          <dt>Files</dt>
          <dd>
            {formatCount(status.files.current)} current,{" "}
            {formatCount(status.files.behind)} behind,{" "}
            {formatCount(status.files.error)} in error,{" "}
            {formatCount(status.files.gone)} gone
          </dd>
        </div>
        <div>
          <dt>Unread</dt>
          <dd>{formatBytes(status.bytesBehind)} behind</dd>
        </div>
        <div>
          <dt>Last commit</dt>
          <dd>{formatInstant(status.lastCommitAt, "Nothing committed yet")}</dd>
        </div>
        <div>
          <dt>Price catalog</dt>
          <dd>{status.catalog.revision}</dd>
        </div>
        <div>
          <dt>Skipped lines</dt>
          <dd>
            {formatCount(status.skips.synthetic)} synthetic,{" "}
            {formatCount(status.skips.apiError)} API error,{" "}
            {formatCount(status.skips.malformed)} malformed,{" "}
            {formatCount(status.skips.oversize)} oversize
          </dd>
        </div>
        <div>
          <dt>Cross-run duplicates</dt>
          <dd>{formatCount(status.crossRunDuplicates)}</dd>
        </div>
        <div>
          <dt>Generation</dt>
          <dd>{formatCount(status.generation)}</dd>
        </div>
      </dl>
      {status.catalog.mixedPrices && (
        <Notice
          tone="warn"
          icon={<AlertCircle size={18} />}
          title="Prices are mixed"
        >
          {formatCount(status.catalog.repriceRemaining)} recorded responses
          still carry prices from an earlier catalog revision while repricing
          runs. Costs may change.
        </Notice>
      )}
    </section>
  );
}

function CollectorLine({ status }: { status: LedgerStatus }) {
  const { collector } = status;
  if (!collector.present) {
    return (
      <p className="coord-collector coord-collector-absent">
        <WifiOff size={15} />
        {collector.reason === "collector-elsewhere"
          ? "No collector runs in this process; another process owns the ledger. Its data may be behind."
          : "Collector state cannot be observed from here. Its data may be behind."}
      </p>
    );
  }
  return (
    <p
      className={`coord-collector ${collector.phase === "error" ? "coord-collector-error" : ""}`}
    >
      <Network size={15} />
      Collector {collector.phase}
      {collector.errorCode ? ` (${collector.errorCode})` : ""}; watching{" "}
      {collector.watch}.
    </p>
  );
}

function CoverageBlock({ coverage }: { coverage: LedgerCoverage }) {
  const { responses } = coverage;
  const reasons = Object.entries(coverage.unpricedReasons);
  return (
    <section className="coord-coverage" aria-label="Coverage">
      <h3>
        <ShieldAlert size={16} /> Coverage
      </h3>
      <p className="coord-statement">{coverage.statement}</p>
      <dl className="coord-facts">
        <div>
          <dt>Workspaces read</dt>
          <dd>
            {coverage.workspaces.length === 0
              ? "None"
              : coverage.workspaces.map(basename).join(", ")}
          </dd>
        </div>
        <div>
          <dt>Files behind</dt>
          <dd>
            {formatCount(coverage.filesBehind)} (
            {formatBytes(coverage.bytesBehind)} unread)
          </dd>
        </div>
        <div>
          <dt>Oldest unread file modified</dt>
          <dd>
            {formatInstant(coverage.oldestUnreadModifiedAt, "None behind")}
          </dd>
        </div>
        <div>
          <dt>Files in error / gone</dt>
          <dd>
            {formatCount(coverage.filesError)} /{" "}
            {formatCount(coverage.filesGone)}
          </dd>
        </div>
        <div>
          <dt>Responses unpriced</dt>
          <dd>{formatCount(responses.unpriced)}</dd>
        </div>
        <div>
          <dt>Non-terminal</dt>
          <dd>{formatCount(responses.nonTerminal)}</dd>
        </div>
        <div>
          <dt>Undated (outside any range)</dt>
          <dd>{formatCount(responses.undated)}</dd>
        </div>
        <div>
          <dt>Unknown counter</dt>
          <dd>{formatCount(responses.unknownCounter)}</dd>
        </div>
        <div>
          <dt>Route assumed</dt>
          <dd>{formatCount(responses.routeAssumed)}</dd>
        </div>
        <div>
          <dt>Cache duration inferred</dt>
          <dd>{formatCount(responses.durationInferred)}</dd>
        </div>
        <div>
          <dt>Provider unknown</dt>
          <dd>{formatCount(responses.providerUnknown)}</dd>
        </div>
        <div>
          <dt>Subscription (not metered)</dt>
          <dd>{formatCount(responses.subscription)}</dd>
        </div>
        <div>
          <dt>Model inferred from session</dt>
          <dd>{formatCount(responses.modelInferred)}</dd>
        </div>
      </dl>
      {reasons.length > 0 && (
        <p className="coord-reasons">
          Why responses are unpriced:{" "}
          {reasons
            .map(([code, count]) => `${code} (${formatCount(count)})`)
            .join(", ")}
        </p>
      )}
    </section>
  );
}

function rangeText(range: { from: string | null; to: string | null }): string {
  return `${range.from ? formatInstant(range.from) : "the first recorded response"} to ${range.to ? formatInstant(range.to) : "the latest recorded response"}`;
}

function AnswerState({
  feed,
  hasData,
}: {
  feed: LedgerFeed;
  hasData: boolean;
}) {
  if (feed.answerError && hasData) {
    return (
      <Notice
        tone="warn"
        icon={<AlertCircle size={18} />}
        title="Refresh failed"
      >
        {errorText(feed.answerError)} Showing the last answer; it may be out of
        date.
      </Notice>
    );
  }
  if (feed.answerError) {
    return (
      <Notice
        tone="error"
        icon={<AlertCircle size={18} />}
        title="Ledger answer unavailable"
      >
        {errorText(feed.answerError)} No totals are assumed. Retrying
        automatically.
      </Notice>
    );
  }
  if (!hasData) return <p className="coord-status-line">Loading…</p>;
  return null;
}

function CoordinatorCard({
  entry,
  onOpen,
}: {
  entry: CoordinatorSession;
  onOpen: () => void;
}) {
  const flags = FLAG_CODES.filter((flag) => entry.flags[flag] > 0);
  return (
    <article
      className="coord-card"
      aria-label={`Coordinator session ${entry.sessionId}`}
    >
      <header className="coord-card-head">
        <div>
          <h4>{basename(entry.workspace)}</h4>
          <small className="coord-faint" title={entry.workspace}>
            {entry.workspace}
          </small>
          <small className="coord-faint">
            {entry.harness} · {shortId(entry.sessionId)} ·{" "}
            {formatInstant(entry.firstResponseAt)} to{" "}
            {formatInstant(entry.lastResponseAt)}
          </small>
        </div>
        <button
          type="button"
          className="coord-open"
          aria-label={`Open session ${entry.sessionId}`}
          onClick={onOpen}
        >
          Details <ChevronRight size={15} />
        </button>
      </header>
      <div className="coord-sides">
        <div>
          <span className="coord-kicker">COORDINATOR</span>
          <Cost usage={entry.coordinator} />
          <small>{formatCount(entry.coordinator.responses)} responses</small>
          <ModelChips
            models={entry.coordinator.models}
            empty="No model recorded"
          />
          <UsageNotes usage={entry.coordinator} />
          <SubscriptionLine sub={entry.coordinator.subscription} />
        </div>
        <div>
          <span className="coord-kicker">
            WORKERS ({formatCount(entry.workerCount)})
          </span>
          <Cost usage={entry.workers} />
          <small>{formatCount(entry.workers.responses)} responses</small>
          <ModelChips models={entry.workers.models} empty="No model recorded" />
          <UsageNotes usage={entry.workers} />
          <SubscriptionLine sub={entry.workers.subscription} />
        </div>
      </div>
      <SplitBar
        caption="Known cost, coordinator versus workers"
        parts={[
          {
            label: "Coordinator",
            usage: entry.coordinator,
            tone: "coordinator",
          },
          { label: "Workers", usage: entry.workers, tone: "workers" },
        ]}
      />
      {flags.length > 0 && (
        <div className="coord-flag-row">
          {flags.map((flag) => (
            <Chip key={flag} tone="warn" title={FLAG_TEXT[flag].meaning}>
              {FLAG_TEXT[flag].label}: {formatCount(entry.flags[flag])}{" "}
              {entry.flags[flag] === 1 ? "run" : "runs"}
            </Chip>
          ))}
        </div>
      )}
    </article>
  );
}

function CoordinatorList({
  data,
  onOpen,
}: {
  data: Coordinators;
  onOpen: (entry: CoordinatorSession) => void;
}) {
  return (
    <>
      <p className="coord-range-line">
        Range: {rangeText(data.range)}. Only sessions with at least one linked
        worker and a response in range are listed.
      </p>
      {data.truncated && (
        <Notice
          tone="warn"
          icon={<AlertCircle size={18} />}
          title="List truncated"
        >
          More than 1,000 sessions matched. Only the newest are shown.
        </Notice>
      )}
      {data.sessions.length === 0 ? (
        <p className="coord-empty">
          No coordinator sessions in this range. Missing records are not
          evidence that nothing ran; see the coverage below.
        </p>
      ) : (
        <div className="coord-list">
          {data.sessions.map((entry) => (
            <CoordinatorCard
              key={`${entry.harness}:${entry.sessionId}`}
              entry={entry}
              onOpen={() => onOpen(entry)}
            />
          ))}
        </div>
      )}
      <CoverageBlock coverage={data.coverage} />
    </>
  );
}

const TOKEN_ROWS: Array<[keyof LedgerTokens, string]> = [
  ["input", "Uncached input"],
  ["output", "Output"],
  ["cacheRead", "Cache read"],
  ["cacheWrite5m", "Cache write, 5 minute"],
  ["cacheWrite1h", "Cache write, 1 hour"],
  ["cacheWriteUnsplit", "Cache write, duration unrecorded"],
];

function TotalsSection({ session }: { session: LedgerSession }) {
  const { totals } = session;
  const columns: Array<[string, LedgerUsage]> = [
    ["Coordinator", totals.coordinator],
    ["New workers", totals.newWorkers],
    ["Continuing workers", totals.continuingWorkers],
    ["Sum", totals.sum],
  ];
  const newRuns = session.runs.filter((run) => run.scope === "new").length;
  const continuingRuns = session.runs.filter(
    (run) => run.scope === "continuing",
  ).length;
  const outside = session.runs.filter((run) => run.scope === "outside").length;
  const counts = [
    undefined,
    `${formatCount(newRuns)} ${newRuns === 1 ? "run" : "runs"}`,
    `${formatCount(continuingRuns)} ${continuingRuns === 1 ? "run" : "runs"}`,
    undefined,
  ];
  return (
    <section className="coord-section" aria-label="Totals">
      <h3>Coordinator versus workers</h3>
      <div className="coord-totals">
        {columns.map(([label, usage], index) => (
          <div
            key={label}
            className="coord-total"
            aria-label={`${label} total`}
          >
            <span className="coord-kicker">{label.toUpperCase()}</span>
            <Cost usage={usage} />
            <small>
              {formatCount(usage.responses)} responses
              {counts[index] ? ` · ${counts[index]}` : ""}
            </small>
            <UsageNotes usage={usage} />
            <SubscriptionLine sub={usage.subscription} />
          </div>
        ))}
      </div>
      <SplitBar
        caption="Known cost by group"
        parts={[
          {
            label: "Coordinator",
            usage: totals.coordinator,
            tone: "coordinator",
          },
          { label: "New workers", usage: totals.newWorkers, tone: "new" },
          {
            label: "Continuing workers",
            usage: totals.continuingWorkers,
            tone: "continuing",
          },
        ]}
      />
      <p className="coord-hint">
        New workers first responded inside the range. Continuing workers began
        before it, and only their in-range usage is counted.
        {outside > 0
          ? ` ${formatCount(outside)} ${outside === 1 ? "worker has" : "workers have"} no usage in range and is not counted.`
          : ""}
      </p>
      <div className="coord-table-wrap">
        <table className="coord-table" aria-label="Tokens by class">
          <caption>Tokens by class, in range</caption>
          <thead>
            <tr>
              <th scope="col">Class</th>
              {columns.map(([label]) => (
                <th key={label} scope="col" className="coord-num">
                  {label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {TOKEN_ROWS.map(([key, label]) => (
              <tr key={key}>
                <th scope="row">{label}</th>
                {columns.map(([name, usage]) => (
                  <td key={name} className="coord-num">
                    {formatCount(usage.tokens[key])}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}

function SegmentsSection({ session }: { session: LedgerSession }) {
  const max = Math.max(1, ...session.segments.map((s) => s.responses));
  return (
    <section className="coord-section" aria-label="Model segments">
      <h3>Coordinator model segments</h3>
      {session.segments.length === 0 ? (
        <p className="coord-empty">No coordinator responses are recorded.</p>
      ) : (
        <ol className="coord-segments">
          {session.segments.map((segment, index) => (
            <li key={`${segment.model}-${segment.start}-${index}`}>
              <div className="coord-segment-head">
                <Chip tone="model">{segment.model}</Chip>
                <span>
                  {formatInstant(segment.start)} to {formatInstant(segment.end)}
                </span>
                <span>
                  {formatCount(segment.responses)} responses
                  {segment.subscriptionResponses > 0 &&
                    ` (${formatCount(segment.subscriptionResponses)} subscription, not metered)`}
                </span>
                <Cost usage={segment} />
              </div>
              <div
                className="coord-bar-track coord-bar-thin"
                aria-hidden="true"
              >
                <span
                  className="coord-bar-fill coord-tone-coordinator"
                  style={{ width: `${(segment.responses / max) * 100}%` }}
                />
              </div>
            </li>
          ))}
        </ol>
      )}
    </section>
  );
}

function RunRow({ run }: { run: LedgerRun }) {
  const worker = run.role === "worker";
  const unusual: string[] = [];
  if (worker) {
    if (run.depth === null) unusual.push("depth unknown");
    else if (run.depth > 1) unusual.push(`depth ${run.depth}`);
    if (run.linkEvidence !== "launch-record")
      unusual.push(
        run.linkEvidence ? `linked by ${run.linkEvidence}` : "link unknown",
      );
  }
  return (
    <tr>
      <th scope="row">
        <span className="coord-run-line">
          <Chip tone={worker ? "plain" : "model"}>
            {worker ? "Worker" : "Coordinator"}
          </Chip>
          {worker && run.agentId && (
            <code title={run.agentId}>{shortId(run.agentId)}</code>
          )}
          {worker && (
            <span className="coord-faint">
              {run.agentType ?? "Unknown type"}
            </span>
          )}
        </span>
        {unusual.length > 0 && (
          <small className="coord-block coord-faint">
            {unusual.join(" · ")}
          </small>
        )}
      </th>
      <td className="coord-nowrap">
        {!worker ? (
          <span className="coord-faint">Main thread</span>
        ) : run.requestedAlias ? (
          requestedLabel(run)
        ) : (
          <span className="coord-faint">Not recorded</span>
        )}
      </td>
      <td>
        {run.resolvedModel ? (
          <code>{run.resolvedModel}</code>
        ) : (
          <span className="coord-faint">
            {worker ? "Not recorded" : "Not applicable"}
          </span>
        )}
      </td>
      <td>
        <ModelChips models={run.observedModels} empty="None observed" />
      </td>
      <td>
        <Chip tone="scope">{run.scope}</Chip>
      </td>
      <td className="coord-num">
        <Cost usage={run.inRange} />
        <small className="coord-faint">
          {" "}
          {formatCount(run.inRange.responses)} resp.
        </small>
        <UsageNotes usage={run.inRange} />
        <SubscriptionLine sub={run.inRange.subscription} />
      </td>
      <td className="coord-num">
        {run.beforeRange.responses > 0 ? (
          <>
            <Cost usage={run.beforeRange} />
            <small className="coord-faint">
              {" "}
              {formatCount(run.beforeRange.responses)} resp.
            </small>
          </>
        ) : (
          <span className="coord-faint">&mdash;</span>
        )}
      </td>
      <td>
        <FlagChips flags={run.flags} />
      </td>
    </tr>
  );
}

function RunsSection({ session }: { session: LedgerSession }) {
  const runs = useMemo(() => sortRuns(session.runs), [session.runs]);
  return (
    <section className="coord-section" aria-label="Runs">
      <h3>Runs</h3>
      <p className="coord-hint">
        Requested is what the launch asked for, resolved is what it mapped to,
        and observed is what the responses recorded. They can differ. Workers
        are listed by cost in range, highest first.
      </p>
      <div className="coord-table-wrap">
        <table className="coord-table coord-runs">
          <thead>
            <tr>
              <th scope="col">Run</th>
              <th scope="col">Requested</th>
              <th scope="col">Resolved</th>
              <th scope="col">Observed</th>
              <th scope="col">Scope</th>
              <th scope="col" className="coord-num">
                In range
              </th>
              <th
                scope="col"
                className="coord-num"
                title="A dash means the run recorded no responses before the range."
              >
                Before range
              </th>
              <th scope="col">Flags</th>
            </tr>
          </thead>
          <tbody>
            {runs.map((run, index) => (
              <RunRow key={`${run.agentId ?? "main"}-${index}`} run={run} />
            ))}
          </tbody>
        </table>
      </div>
      {session.launchesWithoutUsage.length > 0 && (
        <div className="coord-launches">
          <h4>Launched, no usage recorded yet</h4>
          <ul>
            {session.launchesWithoutUsage.map((launch, index) => (
              <li key={`${launch.at ?? "unknown"}-${index}`}>
                {launch.agentType ?? "Unknown type"} ·{" "}
                {launch.requestedAlias ?? "alias not recorded"} ·{" "}
                {formatInstant(launch.at)}
              </li>
            ))}
          </ul>
          <p className="coord-hint">
            A launch without recorded usage does not show that the worker is
            running, finished or failed.
          </p>
        </div>
      )}
    </section>
  );
}

function WorkersByModelSection({ session }: { session: LedgerSession }) {
  const rows = useMemo(() => workersByModel(session), [session]);
  const { coordinator } = session.totals;
  const main = session.runs.find((run) => run.role === "coordinator");
  const total = (group: ModelGroup) => (
    <Cost
      usage={{ costUSD: group.costUSD, knownCostUSD: group.knownCostUSD }}
    />
  );
  return (
    <section className="coord-section" aria-label="Workers by model">
      <h3>Workers by model</h3>
      <p className="coord-hint">
        Only workers with usage in range are counted. A worker that recorded
        several models is listed once, under all of them together, because the
        ledger does not split its cost by model. Share is of the workers&apos;
        known cost.
      </p>
      <div className="coord-table-wrap">
        <table className="coord-table coord-by-model">
          <thead>
            <tr>
              <th scope="col">Model</th>
              <th scope="col">Requested as</th>
              <th scope="col" className="coord-num">
                Runs
              </th>
              <th scope="col" className="coord-num">
                Responses
              </th>
              <th scope="col" className="coord-num">
                Output tokens
              </th>
              <th scope="col" className="coord-num">
                Cost in range
              </th>
              <th scope="col" className="coord-num">
                Share of workers
              </th>
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 && (
              <tr>
                <td colSpan={7} className="coord-faint">
                  No worker has usage in this range.
                </td>
              </tr>
            )}
            {rows.map((group) => (
              <tr key={group.label}>
                <th scope="row">
                  <ModelChips models={group.label.split(", ")} empty="" />
                </th>
                <td>{group.requested.join(", ")}</td>
                <td className="coord-num">{formatCount(group.runs)}</td>
                <td className="coord-num">{formatCount(group.responses)}</td>
                <td className="coord-num">{formatCount(group.outputTokens)}</td>
                <td className="coord-num">
                  {total(group)}
                  <SubscriptionLine sub={group.subscription} />
                </td>
                <td className="coord-num">{group.share ?? "—"}</td>
              </tr>
            ))}
            <tr className="coord-compare">
              <th scope="row">
                <span className="coord-faint">Coordinator, for comparison</span>
                <ModelChips
                  models={main?.observedModels ?? []}
                  empty="No model recorded"
                />
              </th>
              <td className="coord-faint">Main thread</td>
              <td className="coord-num">1</td>
              <td className="coord-num">
                {formatCount(coordinator.responses)}
              </td>
              <td className="coord-num">
                {formatCount(coordinator.tokens.output)}
              </td>
              <td className="coord-num">
                <Cost usage={coordinator} />
                <SubscriptionLine sub={coordinator.subscription} />
              </td>
              <td className="coord-num coord-faint">&mdash;</td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
  );
}

function ScenarioSection({ session }: { session: LedgerSession }) {
  const { scenario } = session;
  if (!scenario) return null;
  return (
    <section
      className="coord-section coord-scenario"
      aria-label="Scenario at another model's prices"
    >
      <h3>Scenario at another model&apos;s prices</h3>
      <p className="coord-scenario-label">{scenario.label}</p>
      <div className="coord-scenario-values">
        <div>
          <span className="coord-kicker">RECORDED</span>
          <Cost usage={session.totals.sum} />
          <small>at the models that actually responded</small>
        </div>
        <div>
          <span className="coord-kicker">SCENARIO</span>
          <Cost usage={scenario} />
          <small>
            <Chip tone="model">{scenario.model}</Chip> list rates as of{" "}
            {formatInstant(scenario.at)}
          </small>
        </div>
      </div>
      {scenario.subscriptionExcluded > 0 && (
        <p className="coord-hint">
          {formatCount(scenario.subscriptionExcluded)} subscription{" "}
          {scenario.subscriptionExcluded === 1
            ? "response is"
            : "responses are"}{" "}
          left out of both figures; they are counted in tokens, never priced.
        </p>
      )}
      {scenario.unpriced > 0 && (
        <p className="coord-reasons">
          {formatCount(scenario.unpriced)} responses could not be priced in this
          scenario:{" "}
          {Object.entries(scenario.unpricedReasons)
            .map(([code, count]) => `${code} (${formatCount(count)})`)
            .join(", ")}
        </p>
      )}
    </section>
  );
}

function UnlinkedWorkerCalls({ session }: { session: LedgerSession }) {
  const usage = session.unlinkedWorkerCalls;
  if (usage.responses === 0) return null;
  return (
    <p className="coord-hint" aria-label="Unlinked worker calls">
      Worker calls known only from Claude Code&apos;s usage records, with no
      worker transcript and no link to a run: <Cost usage={usage} /> over{" "}
      {formatCount(usage.responses)} responses. They are not included in any
      total on this page.
    </p>
  );
}

function UnlinkedSection({ session }: { session: LedgerSession }) {
  return (
    <section className="coord-section" aria-label="Unlinked sessions">
      <h3>Concurrent sessions not linked to this one</h3>
      <UnlinkedWorkerCalls session={session} />
      {session.concurrentUnlinked.length === 0 ? (
        <p className="coord-empty">
          No concurrent unlinked sessions are recorded in this range.
        </p>
      ) : (
        <>
          <p className="coord-hint">
            These ran at the same time but are not tied to this coordinator.
            They are not included in any total on this page.
          </p>
          <div className="coord-table-wrap">
            <table className="coord-table">
              <thead>
                <tr>
                  <th scope="col">Session</th>
                  <th scope="col">Harness</th>
                  <th scope="col">Window</th>
                  <th scope="col" className="coord-num">
                    Cost in range
                  </th>
                </tr>
              </thead>
              <tbody>
                {session.concurrentUnlinked.map((entry) => (
                  <tr key={`${entry.harness}:${entry.sessionId}`}>
                    <th scope="row" title={entry.sessionId}>
                      {shortId(entry.sessionId)}
                    </th>
                    <td>{entry.harness}</td>
                    <td>
                      {formatInstant(entry.firstResponseAt)} to{" "}
                      {formatInstant(entry.lastResponseAt)}
                    </td>
                    <td className="coord-num">
                      <Cost usage={entry.inRange} />
                      <small className="coord-block">
                        {formatCount(entry.inRange.responses)} responses
                      </small>
                      <UsageNotes usage={entry.inRange} />
                      <SubscriptionLine sub={entry.inRange.subscription} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  );
}

function SessionDetail({ session }: { session: LedgerSession }) {
  return (
    <>
      <p className="coord-range-line">
        Range: {rangeText(session.range)}
        {session.sinceModel
          ? ` (since the coordinator first used ${session.sinceModel})`
          : ""}
        .
      </p>
      <SegmentsSection session={session} />
      <TotalsSection session={session} />
      <WorkersByModelSection session={session} />
      <ScenarioSection session={session} />
      <RunsSection session={session} />
      <UnlinkedSection session={session} />
      <CoverageBlock coverage={session.coverage} />
    </>
  );
}

interface Selected {
  id: string;
  harness: LedgerHarness;
  workspace: string;
}

type SessionScope = "list" | "whole";

const DATETIME_LOCAL = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/;

function parseLocalUtc(value: string): number | null {
  if (!DATETIME_LOCAL.test(value)) return null;
  const time = Date.parse(`${value}:00.000Z`);
  return Number.isNaN(time) ? null : time;
}

export function CoordinatorsView({ active }: CoordinatorsViewProps) {
  const [preset, setPreset] = useState<Preset>("24h");
  const [customFrom, setCustomFrom] = useState("");
  const [customTo, setCustomTo] = useState("");
  const [workspace, setWorkspace] = useState("");
  const [selected, setSelected] = useState<Selected | null>(null);
  const [scope, setScope] = useState<SessionScope>("list");
  const [sinceModel, setSinceModel] = useState("");
  const [repriceDraft, setRepriceDraft] = useState("");
  const [repriceAs, setRepriceAs] = useState("");

  const fromMs = parseLocalUtc(customFrom);
  const toMs = parseLocalUtc(customTo);
  const customValid = fromMs !== null && toMs !== null && fromMs < toMs;
  const customInvalid = preset === "custom" && !customValid;

  const request = useMemo<LedgerRequest | null>(() => {
    if (preset === "custom" && !customValid) return null;
    const bounds = (): { from?: string; to?: string } => {
      if (preset === "custom")
        return {
          from: new Date(fromMs!).toISOString(),
          to: new Date(toMs!).toISOString(),
        };
      const now = Date.now();
      return {
        from: new Date(now - PRESET_MS[preset]).toISOString(),
        to: new Date(now).toISOString(),
      };
    };
    const rangeKey = `${preset}|${fromMs}|${toMs}`;
    if (!selected) {
      return {
        kind: "coordinators",
        key: `list|${rangeKey}|${workspace}`,
        url: () => coordinatorsUrl({ ...bounds(), workspace }),
      };
    }
    return {
      kind: "session",
      key: `session|${selected.harness}|${selected.id}|${scope}|${rangeKey}|${sinceModel}|${repriceAs}`,
      url: () => {
        const range = scope === "list" ? bounds() : {};
        // An explicit from wins over sinceModel, so drop it when one is chosen.
        if (sinceModel) delete range.from;
        return sessionUrl({
          id: selected.id,
          harness: selected.harness,
          ...range,
          sinceModel,
          repriceAs,
        });
      },
    };
  }, [
    preset,
    customValid,
    fromMs,
    toMs,
    selected,
    scope,
    workspace,
    sinceModel,
    repriceAs,
  ]);

  const feed = useLedger(active, request);

  const workspaceOptions = useMemo(() => {
    const names = new Set<string>(feed.status?.coverage.workspaces ?? []);
    for (const name of feed.coordinators?.coverage.workspaces ?? [])
      names.add(name);
    if (workspace) names.add(workspace);
    return [...names].sort();
  }, [feed.status, feed.coordinators, workspace]);

  const modelOptions = useMemo(() => {
    const names = new Set<string>(
      feed.session?.segments.map((segment) => segment.model) ?? [],
    );
    for (const run of feed.session?.runs ?? [])
      for (const model of run.observedModels) names.add(model);
    if (sinceModel) names.add(sinceModel);
    return [...names].sort();
  }, [feed.session, sinceModel]);

  const unavailable =
    !feed.status &&
    feed.connection !== "connecting" &&
    feed.statusError !== null &&
    feed.answerError !== null &&
    !feed.coordinators &&
    !feed.session;

  const open = (entry: CoordinatorSession) => {
    setSelected({
      id: entry.sessionId,
      harness: entry.harness,
      workspace: entry.workspace,
    });
    setScope("list");
    setSinceModel("");
    setRepriceDraft("");
    setRepriceAs("");
  };

  const rangeControls = (
    <div className="coord-toolbar" role="group" aria-label="Range">
      <div className="coord-segmented" role="group" aria-label="Range preset">
        {(
          [
            ["24h", "24 h"],
            ["7d", "7 d"],
            ["custom", "Custom"],
          ] as const
        ).map(([value, label]) => (
          <button
            key={value}
            type="button"
            className={preset === value ? "coord-selected" : ""}
            aria-pressed={preset === value}
            onClick={() => setPreset(value)}
          >
            {label}
          </button>
        ))}
      </div>
      {preset === "custom" && (
        <>
          <label>
            From (UTC)
            <input
              type="datetime-local"
              value={customFrom}
              onChange={(event) => setCustomFrom(event.target.value)}
            />
          </label>
          <label>
            To (UTC)
            <input
              type="datetime-local"
              value={customTo}
              onChange={(event) => setCustomTo(event.target.value)}
            />
          </label>
        </>
      )}
    </div>
  );

  return (
    <div className="coord-view">
      <header className="coord-heading">
        <div>
          <span className="coord-kicker">COORDINATORS</span>
          <h2>Coordinator sessions</h2>
          <p>
            What each coordinator cost compared with the workers it launched.
            Read-only; amounts are list-price estimates from recorded tokens.
          </p>
        </div>
      </header>
      {unavailable ? (
        <Notice
          tone="error"
          icon={<WifiOff size={18} />}
          title="The usage ledger is not available"
        >
          {errorText(feed.statusError!)} Error code: {feed.statusError}. No
          sessions, costs or totals can be shown, and this is not evidence that
          there are no coordinators. Retrying every 5 seconds.
        </Notice>
      ) : (
        <StatusStrip feed={feed} />
      )}

      {unavailable ? null : selected ? (
        <>
          <div className="coord-session-head">
            <button
              type="button"
              className="coord-back"
              onClick={() => setSelected(null)}
            >
              <ArrowLeft size={15} /> All coordinator sessions
            </button>
            <h3 className="coord-session-title">
              {basename(selected.workspace)}
              <small>
                {selected.harness} · {selected.id}
              </small>
            </h3>
          </div>
          {rangeControls}
          <div className="coord-toolbar" role="group" aria-label="Session view">
            <label>
              Session range
              <select
                value={scope}
                onChange={(event) =>
                  setScope(event.target.value as SessionScope)
                }
              >
                <option value="list">Same range as the list</option>
                <option value="whole">Whole session</option>
              </select>
            </label>
            <label>
              Since coordinator model
              <select
                value={sinceModel}
                onChange={(event) => setSinceModel(event.target.value)}
              >
                <option value="">Whole range</option>
                {modelOptions.map((model) => (
                  <option key={model} value={model}>
                    {model}
                  </option>
                ))}
              </select>
            </label>
            <form
              onSubmit={(event) => {
                event.preventDefault();
                setRepriceAs(repriceDraft.trim());
              }}
            >
              <label>
                Scenario model
                <input
                  type="text"
                  list="coord-scenario-models"
                  value={repriceDraft}
                  placeholder="for example claude-sonnet-5-5"
                  maxLength={200}
                  onChange={(event) => setRepriceDraft(event.target.value)}
                  onBlur={() => setRepriceAs(repriceDraft.trim())}
                />
              </label>
              <datalist id="coord-scenario-models">
                {modelOptions.map((model) => (
                  <option key={model} value={model} />
                ))}
              </datalist>
            </form>
          </div>
          {customInvalid ? (
            <p className="coord-empty">
              Enter a custom start that is before its end.
            </p>
          ) : (
            <>
              <AnswerState feed={feed} hasData={feed.session !== null} />
              {feed.session && <SessionDetail session={feed.session} />}
            </>
          )}
        </>
      ) : (
        <>
          <div className="coord-toolbar-row">
            {rangeControls}
            <div className="coord-toolbar">
              <label>
                Workspace
                <select
                  value={workspace}
                  onChange={(event) => setWorkspace(event.target.value)}
                >
                  <option value="">All workspaces</option>
                  {workspaceOptions.map((name) => (
                    <option key={name} value={name}>
                      {name}
                    </option>
                  ))}
                </select>
              </label>
            </div>
          </div>
          {customInvalid ? (
            <p className="coord-empty">
              Enter a custom start that is before its end.
            </p>
          ) : (
            <>
              <AnswerState feed={feed} hasData={feed.coordinators !== null} />
              {feed.coordinators && (
                <CoordinatorList data={feed.coordinators} onOpen={open} />
              )}
            </>
          )}
        </>
      )}
      {!feed.coordinators && !feed.session && feed.status && (
        <CoverageBlock coverage={feed.status.coverage} />
      )}
    </div>
  );
}
