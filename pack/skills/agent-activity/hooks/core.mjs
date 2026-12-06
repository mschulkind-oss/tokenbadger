// Portable projection only: this module is also loaded in Claude's no-Node mod sandbox.
export const MAX_ITEMS = 500;
export const MAX_BYTES = 1024 * 1024;
const states = new Set([
  "idle",
  "running",
  "queued",
  "paused",
  "completed",
  "failed",
  "unknown",
]);
const attention = new Set(["none", "user", "supervisor", "error", "unknown"]);
const kinds = new Set(["session", "agent", "workflow", "task"]);
const coverage = new Set(["complete", "partial", "unsupported"]);
const object = (v) => v !== null && typeof v === "object" && !Array.isArray(v);
export function metadata(value, max) {
  return typeof value === "string" &&
    value.length <= max &&
    /^[A-Za-z0-9_.:/-]+$/.test(value)
    ? value
    : undefined;
}
export function iso(value) {
  if (typeof value !== "string" && typeof value !== "number") return undefined;
  const n = typeof value === "number" ? value : Date.parse(value);
  return Number.isFinite(n) && n >= 0 && n <= 8640000000000000
    ? new Date(n).toISOString()
    : undefined;
}
export function state(value) {
  if (states.has(value)) return value;
  const aliases = {
    pending: "queued",
    complete: "completed",
    stopping: "paused",
    stopped: "paused",
    killed: "paused",
    rejected: "failed",
    partial: "unknown",
  };
  return Object.hasOwn(aliases, value) ? aliases[value] : "unknown";
}
const count = (n) => (Number.isSafeInteger(n) && n >= 0 ? n : 0);
function requiredString(v, max) {
  if (
    typeof v !== "string" ||
    v.length === 0 ||
    v.length > max ||
    /[\u0000-\u001f\u007f]/.test(v)
  )
    throw new Error("snapshot-invalid");
  return v;
}
function date(v) {
  if (typeof v !== "string" || !/^\d{4}-\d\d-\d\dT/.test(v) || !iso(v))
    throw new Error("snapshot-invalid");
  return iso(v);
}
/** The persistence boundary always constructs this allowlisted DTO, never serializes an input event. */
export function projectSnapshot(v) {
  if (
    !object(v) ||
    v.version !== 1 ||
    !object(v.producer) ||
    !object(v.capabilities) ||
    !Array.isArray(v.items) ||
    v.items.length > MAX_ITEMS ||
    !Number.isSafeInteger(v.sequence) ||
    v.sequence < 1 ||
    !Number.isSafeInteger(v.omitted) ||
    v.omitted < 0
  )
    throw new Error("snapshot-invalid");
  const p = v.producer,
    c = v.capabilities;
  if (
    !["pi", "claude", "other"].includes(p.harness) ||
    !coverage.has(c.children) ||
    !coverage.has(c.tasks) ||
    !coverage.has(c.attention) ||
    typeof c.heartbeat !== "boolean"
  )
    throw new Error("snapshot-invalid");
  const ids = new Set();
  const items = v.items.map((r) => {
    if (
      !object(r) ||
      !kinds.has(r.kind) ||
      !states.has(r.state) ||
      !attention.has(r.attention) ||
      !(r.parentId === null || typeof r.parentId === "string")
    )
      throw new Error("snapshot-invalid");
    const item = {
      id: requiredString(r.id, 128),
      parentId: r.parentId === null ? null : requiredString(r.parentId, 128),
      kind: r.kind,
      name: requiredString(r.name, 160),
      state: r.state,
      attention: r.attention,
      updatedAt: date(r.updatedAt),
    };
    if (ids.has(item.id)) throw new Error("snapshot-invalid");
    ids.add(item.id);
    for (const [field, max] of [
      ["model", 160],
      ["tool", 80],
    ])
      if (r[field] !== undefined) item[field] = requiredString(r[field], max);
    for (const field of ["startedAt", "endedAt"])
      if (r[field] !== undefined) item[field] = date(r[field]);
    return item;
  });
  const byId = new Map(items.map((item) => [item.id, item]));
  for (const item of items) {
    if (item.parentId !== null && !ids.has(item.parentId))
      throw new Error("snapshot-invalid");
    const seen = new Set([item.id]);
    let parent = item.parentId;
    while (parent !== null) {
      if (seen.has(parent)) throw new Error("snapshot-invalid");
      seen.add(parent);
      parent = byId.get(parent).parentId;
    }
  }
  return {
    version: 1,
    producer: {
      id: requiredString(p.id, 128),
      harness: p.harness,
      sessionId: requiredString(p.sessionId, 128),
      workspace: requiredString(p.workspace, 4096),
      name: requiredString(p.name, 160),
    },
    observedAt: date(v.observedAt),
    sequence: v.sequence,
    capabilities: {
      children: c.children,
      tasks: c.tasks,
      attention: c.attention,
      heartbeat: c.heartbeat,
    },
    items,
    omitted: v.omitted,
  };
}

/** Bounded last-known observations; disappearance is never translated to completion. */
export class Activity {
  constructor({
    harness,
    producerId,
    sessionId,
    workspace,
    heartbeat = false,
    now = () => Date.now(),
  }) {
    this.now = now;
    this.producer = {
      id: producerId,
      harness,
      sessionId,
      workspace,
      name: "Workspace",
    };
    this.sequence = 0;
    this.nextId = 0;
    this.rows = new Map();
    this.capabilities = {
      children: "unsupported",
      tasks: "unsupported",
      attention: "partial",
      heartbeat,
    };
    this.omissions = { children: 0, tasks: 0 };
    const at = iso(now());
    this.rows.set("main", {
      id: "main",
      parentId: null,
      kind: "session",
      name: "Main session",
      state: "idle",
      attention: "none",
      startedAt: at,
      updatedAt: at,
    });
  }
  main(patch) {
    const r = this.rows.get("main");
    const next = { ...r, ...patch };
    if (JSON.stringify(r) !== JSON.stringify(next))
      next.updatedAt = iso(this.now());
    this.rows.set("main", next);
  }
  observe(group, descriptors, omitted = 0) {
    let lost = count(omitted);
    for (const d of descriptors) {
      const key = `${group}:${d.key}`;
      let prior = this.rows.get(key);
      // Retain the first 499 identities for this producer; no recycled IDs or invented terminal state.
      if (!prior && this.rows.size >= MAX_ITEMS) {
        lost++;
        continue;
      }
      const id = prior?.id ?? `item-${++this.nextId}`;
      const parentId = d.parentKey
        ? this.rows.get(`${group}:${d.parentKey}`)?.id
        : "main";
      if (!parentId) {
        lost++;
        continue;
      }
      const kind = kinds.has(d.kind) ? d.kind : "agent";
      const r = {
        id,
        parentId,
        kind,
        name:
          prior?.name ??
          `${kind[0].toUpperCase() + kind.slice(1)} ${this.nextId}`,
        state: state(d.state),
        attention: attention.has(d.attention) ? d.attention : "unknown",
        updatedAt: prior?.updatedAt ?? iso(this.now()),
      };
      for (const [f, max] of [
        ["model", 160],
        ["tool", 80],
      ]) {
        const s = metadata(d[f], max);
        if (s) r[f] = s;
      }
      for (const f of ["startedAt", "endedAt"]) {
        const t = iso(d[f]);
        if (t) r[f] = t;
        else if (prior?.[f]) r[f] = prior[f];
      }
      if (
        !prior ||
        JSON.stringify({ ...r, updatedAt: null }) !==
          JSON.stringify({ ...prior, updatedAt: null })
      )
        r.updatedAt = iso(this.now());
      this.rows.set(key, r);
    }
    this.omissions[group] = lost;
  }
  snapshot() {
    return projectSnapshot({
      version: 1,
      producer: this.producer,
      observedAt: iso(this.now()),
      sequence: ++this.sequence,
      capabilities: this.capabilities,
      items: [...this.rows.values()],
      omitted: Object.values(this.omissions).reduce((a, b) => a + b, 0),
    });
  }
  end() {
    const r = this.rows.get("main");
    this.main({
      state: r.state === "failed" ? "failed" : "completed",
      attention: r.attention === "error" ? "error" : "none",
      tool: undefined,
      endedAt: iso(this.now()),
    });
  }
}

export function piChildren(data) {
  const s = data?.asyncSnapshot;
  if (
    !object(s) ||
    s.version !== 1 ||
    s.kind !== "pi-subagents.async-status-snapshot" ||
    !Array.isArray(s.runs)
  )
    return null;
  const rows = [];
  let omitted =
    count(s.omitted?.runs) +
    count(s.omitted?.children) +
    (s.omitted?.byteLimitExceeded === true ? 1 : 0);
  function walk(nodes, parentKey, depth) {
    for (const n of nodes) {
      if (
        !object(n) ||
        typeof n.id !== "string" ||
        !n.id ||
        n.id.length > 4096
      ) {
        omitted++;
        continue;
      }
      if (rows.length >= MAX_ITEMS || depth > 6) {
        omitted++;
        continue;
      }
      const key = `${parentKey ?? "root"}/${n.id.length}:${n.id}`;
      rows.push({
        key,
        parentKey,
        kind:
          n.kind === "workflow"
            ? "workflow"
            : ["step", "host-step"].includes(n.kind)
              ? "task"
              : "agent",
        state: state(n.state),
        attention:
          n.state === "failed"
            ? "error"
            : n.activity?.state === "needs_attention"
              ? "unknown"
              : "none",
        tool: metadata(n.activity?.currentTool, 80),
        startedAt: iso(n.startedAt),
        endedAt: iso(n.endedAt),
      });
      if (Array.isArray(n.children)) walk(n.children, key, depth + 1);
    }
  }
  walk(s.runs, undefined, 0);
  return { rows, omitted };
}
export function shellTasks(tasks) {
  if (!Array.isArray(tasks)) return null;
  const rows = [];
  let omitted = Math.max(0, tasks.length - MAX_ITEMS);
  for (const t of tasks.slice(0, MAX_ITEMS)) {
    if (!object(t) || typeof t.id !== "string" || !t.id || t.id.length > 4096) {
      omitted++;
      continue;
    }
    rows.push({
      key: t.id,
      kind: "task",
      state: state(t.status),
      attention: t.status === "failed" ? "error" : "none",
      startedAt: iso(t.startedAt),
      endedAt: iso(t.endedAt),
    });
  }
  return { rows, omitted };
}
export function claudeChildren(agents) {
  if (!Array.isArray(agents)) return null;
  const valid = agents
    .slice(0, MAX_ITEMS)
    .filter(
      (a) =>
        object(a) && typeof a.id === "string" && a.id && a.id.length <= 4096,
    );
  let omitted = agents.length - valid.length;
  const rows = [],
    done = new Set();
  for (let pass = 0; pass <= valid.length; pass++) {
    let progressed = false;
    for (const a of valid) {
      if (done.has(a.id)) continue;
      if (a.parentId && !done.has(a.parentId)) continue;
      rows.push({
        key: a.id,
        parentKey: a.parentId,
        kind: "agent",
        state: state(a.status),
        attention: a.status === "failed" ? "error" : "unknown",
      });
      done.add(a.id);
      progressed = true;
    }
    if (!progressed) break;
  }
  omitted += valid.length - done.size;
  return { rows, omitted };
}
