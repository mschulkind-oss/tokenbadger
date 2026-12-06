import { describe, expect, it } from "vitest";
import {
  coordinatorsUrl,
  parseCoordinators,
  parseCoverageAnswer,
  parseError,
  parseLedgerStatus,
  parseSeries,
  parseSession,
  sessionUrl,
} from "./ledgerApi";
import coordinators from "./testdata/ledger-coordinators.json";
import coverage from "./testdata/ledger-coverage.json";
import errorBody from "./testdata/ledger-error.json";
import series from "./testdata/ledger-series.json";
import session from "./testdata/ledger-session.json";
import status from "./testdata/ledger-status.json";

type Parser = (value: unknown) => unknown;
const golden: Array<[string, Parser, unknown]> = [
  ["status", parseLedgerStatus, status],
  ["coordinators", parseCoordinators, coordinators],
  ["session", parseSession, session],
  ["series", parseSeries, series],
  ["coverage", parseCoverageAnswer, coverage],
];

function mutate(
  source: unknown,
  path: Array<string | number>,
  value: unknown,
): unknown {
  const copy = structuredClone(source) as Record<string | number, unknown>;
  let node = copy;
  for (const step of path.slice(0, -1))
    node = node[step] as Record<string | number, unknown>;
  const last = path[path.length - 1]!;
  if (value === undefined) delete node[last];
  else node[last] = value;
  return copy;
}

describe("ledger golden answers", () => {
  it.each(golden)("parses the %s answer", (_name, parse, body) => {
    expect(parse(body)).not.toBeNull();
  });

  it("parses the error body to its code", () => {
    expect(parseError(errorBody)).toBe("too-many-buckets");
    expect(parseError({ error: "Too Many" })).toBeNull();
    expect(parseError({ error: "x", extra: 1 })).toBeNull();
    expect(parseError(null)).toBeNull();
  });

  it("keeps null costs and the scenario label intact", () => {
    const parsed = parseSession(session)!;
    expect(parsed.scenario?.label).toContain("not a prediction");
    expect(parsed.runs[0]!.role).toBe("coordinator");
    expect(
      parseCoordinators(coordinators)!.sessions[0]!.workers.models,
    ).toEqual(["claude-haiku-5-5", "claude-sonnet-5-5"]);
  });

  it("keeps subscription apart from the priced fields", () => {
    const parsed = parseSession(session)!;
    expect(parsed.totals.sum.subscription.responses).toBe(18);
    expect(parsed.totals.newWorkers.subscription.responses).toBe(0);
    expect(parsed.coverage.responses.subscription).toBe(18);
    expect(parsed.segments[1]!.subscriptionResponses).toBe(18);
    expect(parsed.scenario?.subscriptionExcluded).toBe(18);
    expect(parsed.scenario?.label).toContain(
      "subscription responses are excluded",
    );
  });

  it("accepts an unpriced usage with a null cost", () => {
    const body = mutate(
      mutate(coordinators, ["sessions", 0, "workers", "costUSD"], null),
      ["sessions", 0, "workers", "unpriced"],
      2,
    );
    const parsed = parseCoordinators(body)!;
    expect(parsed.sessions[0]!.workers.costUSD).toBeNull();
    expect(parsed.sessions[0]!.workers.knownCostUSD).toBe("6.1875");
  });
});

// One mutation per field class, applied to every answer it can reach.
const rejected: Array<
  [string, Parser, unknown, Array<string | number>, unknown]
> = [
  [
    "money: not a decimal",
    parseSeries,
    series,
    ["groups", 0, "values", 0, "knownCostUSD"],
    "1e3",
  ],
  [
    "money: negative known cost",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "coordinator", "knownCostUSD"],
    "-1.5",
  ],
  [
    "money: dollar sign",
    parseSession,
    session,
    ["totals", "sum", "knownCostUSD"],
    "$30.63",
  ],
  [
    "money: cost differs from known cost",
    parseSession,
    session,
    ["segments", 0, "costUSD"],
    "12.00",
  ],
  [
    "money: complete cost with unpriced responses",
    parseSession,
    session,
    ["totals", "sum", "unpriced"],
    1,
  ],
  [
    "money: scenario cost not a decimal",
    parseSession,
    session,
    ["scenario", "costUSD"],
    "9,8",
  ],
  [
    "instant: no milliseconds",
    parseSession,
    session,
    ["generatedAt"],
    "2026-11-16T15:04:05Z",
  ],
  [
    "instant: offset instead of Z",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "firstResponseAt"],
    "2026-11-16T09:00:01.000+00:00",
  ],
  [
    "instant: impossible date",
    parseLedgerStatus,
    status,
    ["lastCommitAt"],
    "2026-02-31T00:00:00.000Z",
  ],
  [
    "instant: series bucket",
    parseSeries,
    series,
    ["buckets", 0, "start"],
    "yesterday",
  ],
  [
    "code: collector phase",
    parseLedgerStatus,
    status,
    ["collector", "phase"],
    "Reading",
  ],
  [
    "code: unpriced reason key",
    parseLedgerStatus,
    status,
    ["coverage", "unpricedReasons"],
    { "Not In Catalog": 2 },
  ],
  [
    "code: unknown flag in a run",
    parseSession,
    session,
    ["runs", 1, "flags"],
    ["made-up-flag"],
  ],
  [
    "code: range source",
    parseCoordinators,
    coordinators,
    ["range", "source"],
    "sometime",
  ],
  [
    "code: harness",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "harness"],
    "codex",
  ],
  ["code: session id characters", parseSession, session, ["sessionId"], "a/b"],
  ["label: version", parseLedgerStatus, status, ["version"], "ledger-v2"],
  [
    "label: coverage statement",
    parseCoordinators,
    coordinators,
    ["coverage", "statement"],
    "Coverage is complete.",
  ],
  [
    "label: scenario label",
    parseSession,
    session,
    ["scenario", "label"],
    "Scenario: this is what it would have cost.",
  ],
  ["label: list estimate", parseSeries, series, ["listEstimate"], false],
  [
    "missing: header generation",
    parseLedgerStatus,
    status,
    ["generation"],
    undefined,
  ],
  [
    "missing: a token class",
    parseSession,
    session,
    ["totals", "sum", "tokens", "cacheWrite1h"],
    undefined,
  ],
  [
    "missing: a flag count",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "flags", "request-not-recorded"],
    undefined,
  ],
  [
    "missing: collector block",
    parseLedgerStatus,
    status,
    ["collector"],
    undefined,
  ],
  ["missing: scenario field", parseSession, session, ["scenario"], undefined],
  [
    "missing: unlinked list",
    parseSession,
    session,
    ["concurrentUnlinked"],
    undefined,
  ],
  [
    "missing: series group length",
    parseSeries,
    series,
    ["groups", 0, "values"],
    [],
  ],
  [
    "type: negative count",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "workerCount"],
    -1,
  ],
  [
    "type: revision not text",
    parseLedgerStatus,
    status,
    ["catalog", "revision"],
    5,
  ],
  [
    "type: collector absent but phase set",
    parseLedgerStatus,
    status,
    ["collector", "present"],
    false,
  ],
  [
    "type: coordinator role with a worker scope",
    parseSession,
    session,
    ["runs", 0, "scope"],
    "new",
  ],
  [
    "missing: usage subscription",
    parseSeries,
    series,
    ["groups", 0, "values", 0, "subscription"],
    undefined,
  ],
  [
    "missing: subscription token class",
    parseCoordinators,
    coordinators,
    ["sessions", 0, "coordinator", "subscription", "tokens", "output"],
    undefined,
  ],
  [
    "missing: coverage subscription count",
    parseLedgerStatus,
    status,
    ["coverage", "responses", "subscription"],
    undefined,
  ],
  [
    "missing: coverage model-inferred count",
    parseCoverageAnswer,
    coverage,
    ["coverage", "responses", "modelInferred"],
    undefined,
  ],
  [
    "type: segment subscription above its responses",
    parseSession,
    session,
    ["segments", 1, "subscriptionResponses"],
    311,
  ],
  [
    "missing: scenario subscription excluded",
    parseSession,
    session,
    ["scenario", "subscriptionExcluded"],
    undefined,
  ],
];

describe("ledger parsers reject malformed fields", () => {
  it.each(rejected)("%s", (_name, parse, body, path, value) => {
    expect(parse(body)).not.toBeNull();
    expect(parse(mutate(body, path, value))).toBeNull();
  });

  it.each(golden)("rejects a non-object for %s", (_name, parse) => {
    expect(parse(null)).toBeNull();
    expect(parse([])).toBeNull();
    expect(parse("ledger-v1")).toBeNull();
  });
});

describe("ledger URLs", () => {
  it("builds the coordinators query and omits empty values", () => {
    expect(coordinatorsUrl({})).toBe("/api/ledger/coordinators");
    expect(
      coordinatorsUrl({
        from: "2026-11-15T00:00:00.000Z",
        workspace: "/home/user/code/alpha",
      }),
    ).toBe(
      "/api/ledger/coordinators?from=2026-11-15T00%3A00%3A00.000Z&workspace=%2Fhome%2Fuser%2Fcode%2Falpha",
    );
  });

  it("builds the session path with the id first", () => {
    expect(
      sessionUrl({
        id: "a:b",
        harness: "pi",
        sinceModel: "claude-fable-5-2",
        repriceAs: "",
      }),
    ).toBe("/api/ledger/sessions/a%3Ab?harness=pi&sinceModel=claude-fable-5-2");
  });
});
