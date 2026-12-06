import { createHash, randomUUID } from "node:crypto";
import type {
  ExtensionAPI,
  ExtensionContext,
} from "@earendil-works/pi-coding-agent";
import {
  Activity,
  metadata,
  piChildren,
  shellTasks,
} from "../skills/agent-activity/hooks/core.mjs";
import {
  publisher,
  sourceRoot,
  writeSnapshot,
} from "../skills/agent-activity/hooks/persist.mjs";

type ReadOnlyTaskService = {
  version: "v1";
  sessionId?: string;
  isAvailable(): boolean;
  list(): readonly unknown[];
  subscribe(fn: (event: unknown) => void): () => void;
};
type ObserverOptions = {
  env?: Record<string, string | undefined>;
  heartbeatMs?: number;
  rpcTimeoutMs?: number;
  write?: typeof writeSnapshot;
  now?: () => number;
  onError?: (code: string) => void;
};
const GUARD = Symbol.for("agent-activity.pi.observers.v1");
const shared = globalThis as typeof globalThis & {
  [GUARD]?: Map<string, object>;
};
const claims = () => (shared[GUARD] ??= new Map());
const sidHash = (s: string) => createHash("sha256").update(s).digest("hex");
const RPC_REQUEST = "subagents:rpc:v1:request";
const RPC_READY = "subagents:rpc:v1:ready";
const DISCOVER = "pi-background-tasks:v1:discover";
const TASK_SERVICE = "pi-background-tasks:v1:service";

/** No tool registration, prompt submission, task controls, model calls, or transcript reads. */
export function installObserver(
  pi: ExtensionAPI,
  options: ObserverOptions = {},
): void {
  const env = options.env ?? process.env;
  // Parent RPC covers bounded background runs. Child processes must not create duplicate main rows.
  if (env.PI_SUBAGENT_CHILD === "1") return;
  const token = {};
  let current:
    | {
        key: string;
        sid: string;
        activity: Activity;
        publish: ReturnType<typeof publisher>;
        timer: ReturnType<typeof setInterval>;
        off: Array<() => void>;
        service?: ReadOnlyTaskService;
        offTask?: () => void;
        scanning: boolean;
        rescan: boolean;
        stopped: boolean;
        cancelRPC?: () => void;
      }
    | undefined;
  const fail = () => {
    if (options.onError) options.onError("observer-unavailable");
    else console.error("agent-activity: observer-unavailable");
  };
  function requestStatus(c: NonNullable<typeof current>): Promise<unknown> {
    return new Promise((resolve) => {
      const requestId = randomUUID();
      let done = false;
      const finish = (value: unknown) => {
        if (done) return;
        done = true;
        clearTimeout(timeout);
        off();
        c.cancelRPC = undefined;
        resolve(value);
      };
      const off = pi.events.on(
        `subagents:rpc:v1:reply:${requestId}`,
        (reply: any) => {
          if (reply?.version === 1 && reply.requestId === requestId)
            finish(reply.success === true ? reply.data : undefined);
        },
      );
      const timeout = setTimeout(
        () => finish(undefined),
        options.rpcTimeoutMs ?? 1500,
      );
      timeout.unref();
      c.cancelRPC = () => finish(undefined);
      try {
        pi.events.emit(RPC_REQUEST, {
          version: 1,
          requestId,
          method: "status",
          params: {},
        });
      } catch {
        finish(undefined);
      }
    });
  }
  async function scan(c: NonNullable<typeof current>) {
    if (c.stopped) return;
    if (c.scanning) {
      c.rescan = true;
      return;
    }
    c.scanning = true;
    do {
      c.rescan = false;
      // Publish quiet-time observation independently of RPC availability or child work activity.
      c.publish.request();
      try {
        pi.events.emit(DISCOVER, {
          onService: (s: unknown) => adoptService(c, s),
        });
        const s = c.service;
        if (s?.isAvailable() && s.sessionId === c.sid) {
          const tasks = shellTasks(s.list());
          c.activity.capabilities.tasks = tasks ? "partial" : "unsupported";
          if (tasks) c.activity.observe("tasks", tasks.rows, tasks.omitted);
        } else c.activity.capabilities.tasks = "unsupported";
      } catch {
        c.activity.capabilities.tasks = "unsupported";
      }
      const reply = await requestStatus(c);
      if (c.stopped) break;
      const children = piChildren(reply);
      c.activity.capabilities.children = children ? "partial" : "unsupported";
      if (children)
        c.activity.observe("children", children.rows, children.omitted);
      c.publish.request();
    } while (c.rescan && !c.stopped);
    c.scanning = false;
  }
  function adoptService(c: NonNullable<typeof current>, value: unknown) {
    const s = value as ReadOnlyTaskService | undefined;
    if (
      c.stopped ||
      s?.version !== "v1" ||
      s.sessionId !== c.sid ||
      typeof s.isAvailable !== "function" ||
      typeof s.list !== "function" ||
      typeof s.subscribe !== "function"
    )
      return;
    if (c.service === s) return;
    c.offTask?.();
    c.service = s;
    // Inspect only the event discriminant; output commits do not cause scan/write storms.
    c.offTask = s.subscribe((event) => {
      const type = (event as { type?: unknown } | null)?.type;
      if (["started", "finished", "watch-fired"].includes(type as string))
        void scan(c);
    });
  }
  function main(ctx: ExtensionContext, patch: Record<string, unknown>) {
    const c = current;
    if (!c || c.stopped || ctx.sessionManager.getSessionId() !== c.sid) return;
    c.activity.main(patch);
    c.publish.request();
  }
  pi.on("session_start", (_e, ctx) => {
    try {
      const sid = ctx.sessionManager.getSessionId();
      const key = `${sidHash(sid)}:${ctx.cwd}`;
      if (current || claims().has(key)) return;
      const root = sourceRoot(ctx.cwd, env.AGENT_ACTIVITY_ROOT);
      claims().set(key, token);
      const activity = new Activity({
        harness: "pi",
        producerId: `pi-${randomUUID()}`,
        sessionId: sidHash(sid),
        workspace: ctx.cwd,
        heartbeat: true,
        now: options.now,
      });
      activity.main({
        state: ctx.isIdle() ? "idle" : "running",
        model: metadata(ctx.model?.id, 160),
      });
      const publish = publisher(activity, root, {
        write: options.write,
        onError: fail,
      });
      const c = {
        key,
        sid,
        activity,
        publish,
        timer: undefined as unknown as ReturnType<typeof setInterval>,
        off: [] as Array<() => void>,
        scanning: false,
        rescan: false,
        stopped: false,
      };
      current = c;
      c.off.push(
        pi.events.on(RPC_READY, () => {
          void scan(c);
        }),
      );
      c.off.push(
        pi.events.on(TASK_SERVICE, (v: any) => {
          adoptService(c, v?.service);
          void scan(c);
        }),
      );
      c.timer = setInterval(() => {
        void scan(c);
      }, options.heartbeatMs ?? 5000);
      c.timer.unref();
      void scan(c);
    } catch {
      fail();
    }
  });
  pi.on("agent_start", (_e, ctx) =>
    main(ctx, { state: "running", attention: "none", endedAt: undefined }),
  );
  pi.on("agent_settled", (_e, ctx) => {
    main(ctx, { state: "idle", tool: undefined });
    if (current) void scan(current);
  });
  pi.on("agent_before_settle", (e, ctx) => {
    if (e.outcome === "error") main(ctx, { attention: "error" });
    else if (e.outcome === "aborted") main(ctx, { state: "paused" });
  });
  pi.on("ui_prompt_start", (_e, ctx) => main(ctx, { attention: "user" }));
  pi.on("ui_prompt_end", (_e, ctx) => main(ctx, { attention: "none" }));
  pi.on("tool_execution_start", (e, ctx) =>
    main(ctx, { tool: metadata(e.toolName, 80) }),
  );
  pi.on("tool_execution_end", (e, ctx) =>
    main(ctx, {
      tool: undefined,
      ...(e.isError ? { attention: "error" } : {}),
    }),
  );
  pi.on("model_select", (e, ctx) =>
    main(ctx, { model: metadata(e.model.id, 160) }),
  );
  pi.on("session_shutdown", async (_e, ctx) => {
    const c = current;
    if (!c || ctx.sessionManager.getSessionId() !== c.sid) return;
    c.stopped = true;
    clearInterval(c.timer);
    c.cancelRPC?.();
    c.offTask?.();
    for (const off of c.off) off();
    await c.publish.close();
    if (claims().get(c.key) === token) claims().delete(c.key);
    current = undefined;
  });
}
export default function agentActivity(pi: ExtensionAPI): void {
  installObserver(pi);
}
