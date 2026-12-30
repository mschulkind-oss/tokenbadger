import type {
  ActivityItem,
  ActivitySnapshot,
  Attention,
  Capability,
  Diagnostic,
  Freshness,
  ItemKind,
  ItemState,
  SourceSnapshot,
  WorkspaceSnapshot,
} from "./types";

const labels = {
  attention: ["none", "user", "supervisor", "error", "unknown"],
  capability: ["complete", "partial", "unsupported"],
  freshness: ["fresh", "stale", "unavailable"],
  kind: ["session", "agent", "workflow", "task"],
  state: [
    "idle",
    "running",
    "queued",
    "paused",
    "completed",
    "failed",
    "unknown",
  ],
} as const;

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function boundedString(value: unknown, maximum = 4096): value is string {
  return typeof value === "string" && value.length <= maximum;
}

function member<T extends string>(
  values: readonly T[],
  value: unknown,
): value is T {
  return typeof value === "string" && values.includes(value as T);
}

function parseItem(value: unknown): ActivityItem | null {
  if (!isRecord(value)) return null;
  if (
    !boundedString(value.id, 128) ||
    !(value.parentId === null || boundedString(value.parentId, 128)) ||
    !member(labels.kind, value.kind) ||
    !boundedString(value.name, 160) ||
    !member(labels.state, value.state) ||
    !member(labels.attention, value.attention)
  ) {
    return null;
  }
  for (const key of [
    "model",
    "tool",
    "startedAt",
    "updatedAt",
    "endedAt",
  ] as const) {
    if (
      value[key] !== undefined &&
      !boundedString(value[key], key === "tool" ? 80 : 160)
    )
      return null;
  }
  return {
    id: value.id,
    parentId: value.parentId,
    kind: value.kind as ItemKind,
    name: value.name,
    state: value.state as ItemState,
    attention: value.attention as Attention,
    ...(typeof value.model === "string" ? { model: value.model } : {}),
    ...(typeof value.tool === "string" ? { tool: value.tool } : {}),
    ...(typeof value.startedAt === "string"
      ? { startedAt: value.startedAt }
      : {}),
    ...(typeof value.updatedAt === "string"
      ? { updatedAt: value.updatedAt }
      : {}),
    ...(typeof value.endedAt === "string" ? { endedAt: value.endedAt } : {}),
  };
}

function parseCapabilities(
  value: unknown,
): SourceSnapshot["capabilities"] | null {
  if (!isRecord(value)) return null;
  if (
    !member(labels.capability, value.children) ||
    !member(labels.capability, value.tasks) ||
    !member(labels.capability, value.attention) ||
    typeof value.heartbeat !== "boolean"
  ) {
    return null;
  }
  return {
    children: value.children as Capability,
    tasks: value.tasks as Capability,
    attention: value.attention as Capability,
    heartbeat: value.heartbeat,
  };
}

function parseSource(value: unknown): SourceSnapshot | null {
  if (!isRecord(value)) return null;
  const capabilities = parseCapabilities(value.capabilities);
  if (
    !capabilities ||
    !boundedString(value.id, 128) ||
    !member(["pi", "claude", "other"], value.harness) ||
    !boundedString(value.sessionId, 128) ||
    !boundedString(value.observedAt, 160) ||
    typeof value.sequence !== "number" ||
    !Number.isSafeInteger(value.sequence) ||
    !member(labels.freshness, value.freshness) ||
    !Array.isArray(value.items) ||
    value.items.length > 500 ||
    typeof value.omitted !== "number" ||
    !Number.isSafeInteger(value.omitted) ||
    value.omitted < 0
  ) {
    return null;
  }
  const items = value.items.map(parseItem);
  if (items.some((item) => item === null)) return null;
  return {
    id: value.id,
    harness: value.harness,
    sessionId: value.sessionId,
    observedAt: value.observedAt,
    sequence: value.sequence,
    freshness: value.freshness as Freshness,
    capabilities,
    items: items as ActivityItem[],
    omitted: value.omitted,
  };
}

function parseWorkspace(value: unknown): WorkspaceSnapshot | null {
  if (!isRecord(value) || !Array.isArray(value.sources)) return null;
  if (
    !boundedString(value.id, 4096) ||
    !boundedString(value.path, 4096) ||
    !boundedString(value.name, 160) ||
    value.sources.length > 500
  ) {
    return null;
  }
  const sources = value.sources.map(parseSource);
  if (sources.some((source) => source === null)) return null;
  return {
    id: value.id,
    path: value.path,
    name: value.name,
    sources: sources as SourceSnapshot[],
  };
}

function parseDiagnostic(value: unknown): Diagnostic | null {
  if (
    !isRecord(value) ||
    !boundedString(value.code, 80) ||
    !boundedString(value.message, 500)
  ) {
    return null;
  }
  if (value.source !== undefined && !boundedString(value.source, 160))
    return null;
  return {
    code: value.code,
    message: value.message,
    ...(typeof value.source === "string" ? { source: value.source } : {}),
  };
}

export function parseSnapshot(value: unknown): ActivitySnapshot | null {
  if (
    !isRecord(value) ||
    value.version !== 1 ||
    !boundedString(value.generatedAt, 160)
  )
    return null;
  if (
    !member(["live", "demo", "offline"], value.mode) ||
    !Array.isArray(value.workspaces) ||
    value.workspaces.length > 500 ||
    !Array.isArray(value.diagnostics) ||
    value.diagnostics.length > 500
  ) {
    return null;
  }
  const workspaces = value.workspaces.map(parseWorkspace);
  const diagnostics = value.diagnostics.map(parseDiagnostic);
  if (
    workspaces.some((workspace) => workspace === null) ||
    diagnostics.some((item) => item === null)
  ) {
    return null;
  }
  return {
    version: 1,
    generatedAt: value.generatedAt,
    mode: value.mode,
    workspaces: workspaces as WorkspaceSnapshot[],
    diagnostics: diagnostics as Diagnostic[],
  };
}
