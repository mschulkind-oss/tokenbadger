import { setTimeout as delay } from "node:timers/promises";
import { installObserver } from "../pi/observer.ts";
import { projectSnapshot } from "../skills/agent-activity/hooks/core.mjs";
export const AT = Date.parse("2026-10-09T05:00:00Z");
export const SECRET = "PRIVATE_PROMPT_RESULT_COMMAND_ERROR_SENTINEL";
// until waits for predicate to hold. The timeout only guards against a hang: no test asserts speed, and a loaded
// host can stretch an async file write well past a few seconds.
export async function until(predicate, timeout = 30000) {
  const start = performance.now();
  while (!predicate()) {
    if (performance.now() - start > timeout) throw new Error("test timed out");
    await delay(2);
  }
}
export function eventBus() {
  const listeners = new Map();
  return {
    emit(channel, value) {
      for (const fn of [...(listeners.get(channel) ?? [])]) fn(value);
    },
    on(channel, fn) {
      const set = listeners.get(channel) ?? new Set();
      listeners.set(channel, set);
      set.add(fn);
      return () => {
        set.delete(fn);
        if (!set.size) listeners.delete(channel);
      };
    },
    count(prefix) {
      return [...listeners]
        .filter(([k]) => k.startsWith(prefix))
        .reduce((n, [, s]) => n + s.size, 0);
    },
  };
}
export const piStatus = () => ({
  text: SECRET,
  details: { task: SECRET, errors: [SECRET] },
  fleet: {
    version: 1,
    entries: [{ key: "duplicate-fleet", agent: SECRET, goal: SECRET }],
  },
  asyncSnapshot: {
    kind: "pi-subagents.async-status-snapshot",
    version: 1,
    omitted: { runs: 1, children: 2, byteLimitExceeded: false },
    runs: [
      {
        id: "workflow-id",
        kind: "workflow",
        label: SECRET,
        state: "running",
        startedAt: AT - 60000,
        children: [
          {
            id: "worker-id",
            kind: "subagent",
            label: SECRET,
            state: "running",
            activity: {
              currentTool: "read",
              state: "needs_attention",
              currentPath: SECRET,
            },
            startedAt: AT - 30000,
          },
          { id: "queued-id", kind: "step", label: SECRET, state: "queued" },
        ],
      },
    ],
  },
});
export function piHarness({
  status = piStatus,
  withTasks = true,
  write,
  env = {},
  heartbeatMs = 60000,
  rpcTimeoutMs = 30,
  now = () => AT,
} = {}) {
  const events = eventBus(),
    handlers = new Map(),
    writes = [],
    requests = [];
  const ctx = {
    cwd: "/synthetic/agent-activity-fixture",
    model: { id: "synthetic-model" },
    isIdle: () => true,
    sessionManager: { getSessionId: () => "synthetic-session" },
  };
  const api = {
    events,
    on(event, fn) {
      const set = handlers.get(event) ?? new Set();
      handlers.set(event, set);
      set.add(fn);
      return () => set.delete(fn);
    },
  };
  const service = {
    version: "v1",
    sessionId: "synthetic-session",
    isAvailable: () => true,
    list: () => [
      {
        id: "shell-id",
        status: "running",
        name: SECRET,
        command: SECRET,
        error: SECRET,
        output: SECRET,
        pid: 99999,
        startedAt: AT - 20000,
      },
    ],
    subscribe(fn) {
      service.callback = fn;
      return () => {
        service.callback = undefined;
      };
    },
    start() {
      throw new Error("observer called a control");
    },
    stop() {
      throw new Error("observer called a control");
    },
    logs() {
      throw new Error("observer read task logs");
    },
  };
  if (withTasks)
    events.on("pi-background-tasks:v1:discover", (request) =>
      request.onService(service),
    );
  events.on("subagents:rpc:v1:request", (request) => {
    requests.push(request);
    if (status !== undefined && status !== null)
      events.emit(`subagents:rpc:v1:reply:${request.requestId}`, {
        version: 1,
        requestId: request.requestId,
        success: true,
        data: status(),
      });
  });
  const options = {
    env,
    heartbeatMs,
    rpcTimeoutMs,
    now,
    write: async (root, snapshot) => {
      const projected = projectSnapshot(snapshot);
      writes.push(projected);
      return write ? write(root, projected) : projected;
    },
  };
  installObserver(api, options);
  return {
    api,
    ctx,
    events,
    writes,
    requests,
    service,
    duplicate() {
      installObserver(api, options);
    },
    async fire(event, value = {}) {
      for (const fn of [...(handlers.get(event) ?? [])]) await fn(value, ctx);
    },
  };
}
export async function claudeHarness({
  write,
  environment = new Map(),
  failReads = false,
} = {}) {
  const module = await import(
    `../skills/agent-activity/hooks/register.mjs?test=${crypto.randomUUID()}`
  );
  const handlers = new Map(),
    writes = [],
    calls = [],
    logs = [];
  const agents = [
    {
      id: "agent-a",
      type: "worker",
      description: SECRET,
      name: SECRET,
      status: "running",
    },
    {
      id: "agent-b",
      type: "worker",
      description: SECRET,
      status: "failed",
      parentId: "agent-a",
    },
  ];
  const $ = {
    plugin: {
      root: new URL("../skills/agent-activity", import.meta.url).pathname,
    },
    env: {
      async get(key) {
        return environment.get(key);
      },
      async set(key, v) {
        if (v === undefined) environment.delete(key);
        else environment.set(key, v);
      },
    },
    session: {
      async id() {
        if (failReads) throw new Error(SECRET);
        return "claude-synthetic-session";
      },
      async cwd() {
        return "/synthetic/agent-activity-fixture";
      },
      async model() {
        return "synthetic-claude-model";
      },
      messages() {
        throw new Error("observer read transcript");
      },
    },
    agent: {
      async list() {
        return agents;
      },
      spawn() {
        throw new Error("observer spawned an agent");
      },
    },
    ui: {
      log(text) {
        logs.push(text);
      },
    },
    process: {
      async run(argv, init) {
        calls.push({ argv, init });
        const snapshot = projectSnapshot(JSON.parse(init.stdin));
        writes.push(snapshot);
        if (write) await write(snapshot);
        return { exitCode: 0, stdout: SECRET, stderr: SECRET };
      },
    },
  };
  module.register((event, fn) => handlers.set(event, fn));
  return {
    $,
    handlers,
    writes,
    calls,
    logs,
    agents,
    registerAgain() {
      module.register(() => {
        throw new Error("duplicate registration");
      });
    },
    async fire(
      event,
      value = {},
      next = async () => ({ opaqueResult: SECRET }),
    ) {
      return handlers.get(event)($, value, next);
    },
  };
}
