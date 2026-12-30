export type Freshness = "fresh" | "stale" | "unavailable";
export type Capability = "complete" | "partial" | "unsupported";
export type ItemState =
  "idle" | "running" | "queued" | "paused" | "completed" | "failed" | "unknown";
export type Attention = "none" | "user" | "supervisor" | "error" | "unknown";
export type ItemKind = "session" | "agent" | "workflow" | "task";

export interface ActivityItem {
  id: string;
  parentId: string | null;
  kind: ItemKind;
  name: string;
  state: ItemState;
  attention: Attention;
  model?: string;
  tool?: string;
  startedAt?: string;
  updatedAt?: string;
  endedAt?: string;
}

export interface Capabilities {
  children: Capability;
  tasks: Capability;
  attention: Capability;
  heartbeat: boolean;
}

export interface SourceSnapshot {
  id: string;
  harness: "pi" | "claude" | "other";
  sessionId: string;
  observedAt: string;
  sequence: number;
  freshness: Freshness;
  capabilities: Capabilities;
  items: ActivityItem[];
  omitted: number;
}

export interface WorkspaceSnapshot {
  id: string;
  path: string;
  name: string;
  sources: SourceSnapshot[];
}

export interface Diagnostic {
  code: string;
  message: string;
  source?: string;
}

export interface ActivitySnapshot {
  version: 1;
  generatedAt: string;
  mode: "live" | "demo" | "offline";
  workspaces: WorkspaceSnapshot[];
  diagnostics: Diagnostic[];
}
