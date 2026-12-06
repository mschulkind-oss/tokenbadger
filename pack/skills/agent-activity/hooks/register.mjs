import { Activity, claudeChildren, metadata } from "./core.mjs";

let registered = false,
  moduleId,
  current,
  booting;
async function initialize($) {
  if (current) return current;
  if (booting) return booting;
  booting = (async () => {
    const sid = await $.session.id();
    const digest = await crypto.subtle.digest(
      "SHA-256",
      new TextEncoder().encode(sid),
    );
    const sessionId = [...new Uint8Array(digest)]
      .map((b) => b.toString(16).padStart(2, "0"))
      .join("");
    const previous = await $.env.get("AGENT_ACTIVITY_CLAUDE_OWNER");
    if (
      previous?.endsWith(":" + sessionId) &&
      !previous.startsWith(moduleId + ":")
    )
      return undefined;
    const workspace = await $.session.cwd();
    const model = metadata(await $.session.model(), 160);
    const root = await $.env.get("AGENT_ACTIVITY_ROOT");
    // All downstream copies in the hook chain see this process-local owner before next is called.
    const owner = `${moduleId}:${sessionId}`;
    await $.env.set("AGENT_ACTIVITY_CLAUDE_OWNER", owner);
    const activity = new Activity({
      harness: "claude",
      producerId: `claude-${crypto.randomUUID()}`,
      sessionId,
      workspace,
      heartbeat: false,
    });
    activity.main({ model });
    const c = {
      activity,
      root,
      owner,
      dirty: false,
      pending: undefined,
      ended: false,
    };
    current = c;
    return c;
  })();
  try {
    return await booting;
  } finally {
    booting = undefined;
  }
}
function schedule($, c) {
  if (!c) return;
  c.dirty = true;
  if (c.pending) return;
  c.pending = Promise.resolve()
    .then(async () => {
      while (c.dirty) {
        c.dirty = false;
        try {
          if (!c.ended) {
            const children = claudeChildren(await $.agent.list());
            c.activity.capabilities.children = children
              ? "partial"
              : "unsupported";
            if (children)
              c.activity.observe("children", children.rows, children.omitted);
            c.activity.main({ model: metadata(await $.session.model(), 160) });
          }
          const snapshot = c.activity.snapshot();
          const result = await $.process.run(
            ["node", `${$.plugin.root}/hooks/write-snapshot.mjs`, "publish"],
            {
              stdin: JSON.stringify(snapshot),
              timeoutMs: 1000,
              ...(c.root === undefined
                ? {}
                : { env: { AGENT_ACTIVITY_ROOT: c.root } }),
            },
          );
          if (result.exitCode !== 0) report($);
        } catch {
          report($);
        }
      }
    })
    .finally(() => {
      c.pending = undefined;
      if (c.dirty) schedule($, c);
    });
}
function report($) {
  // Only a fixed diagnostic, never an OS message, payload, path, or helper stderr.
  try {
    $.ui.log("agent-activity: observer-unavailable", { to: "debug" });
  } catch {}
}
async function before($, event, e) {
  try {
    const c = await initialize($);
    if (!c) return;
    if (event === "turn.start")
      c.activity.main({
        state: "running",
        attention: "none",
        endedAt: undefined,
      });
    if (event === "tool.call" && e.agentId === undefined)
      c.activity.main({
        tool: metadata(e.tool, 80),
        ...(e.tool === "AskUserQuestion" ? { attention: "user" } : {}),
      });
    if (event === "turn.complete" && e.agentId === undefined)
      c.activity.main({
        state: e.reason === "aborted" ? "paused" : "idle",
        attention: ["error", "refusal"].includes(e.reason) ? "error" : "none",
        tool: undefined,
      });
    if (event === "session.end") {
      c.ended = true;
      c.activity.end();
    }
    schedule($, c);
  } catch {
    report($);
  }
}
function failed($, e) {
  try {
    if (current && e.agentId === undefined) {
      current.activity.main({ attention: "error", tool: undefined });
      schedule($, current);
    }
  } catch {
    report($);
  }
}
async function after($, event, e) {
  const c = current;
  try {
    if (c && event === "tool.call" && e.agentId === undefined) {
      c.activity.main({
        tool: undefined,
        ...(e.tool === "AskUserQuestion" ? { attention: "none" } : {}),
      });
      schedule($, c);
    }
    if (c && event === "session.end") {
      // End is bounded by the engine. This drain may be cut by its short end budget.
      while (c.pending) await c.pending;
      if ((await $.env.get("AGENT_ACTIVITY_CLAUDE_OWNER")) === c.owner)
        await $.env.set("AGENT_ACTIVITY_CLAUDE_OWNER", undefined);
      current = undefined;
    }
  } catch {
    report($);
  }
}

/** Every hook forwards its original event/result; observer I/O never retries next. */
export function register(on) {
  if (registered) return;
  registered = true;
  moduleId = crypto.randomUUID();
  on("session.start", async ($, e, next) => {
    await before($, "session.start", e);
    try {
      return await next(e);
    } catch (error) {
      failed($, e);
      throw error;
    } finally {
      await after($, "session.start", e);
    }
  });
  on("turn.start", async ($, e, next) => {
    await before($, "turn.start", e);
    try {
      return await next(e);
    } catch (error) {
      failed($, e);
      throw error;
    } finally {
      await after($, "turn.start", e);
    }
  });
  on("tool.call", async ($, e, next) => {
    await before($, "tool.call", e);
    try {
      return await next(e);
    } catch (error) {
      failed($, e);
      throw error;
    } finally {
      await after($, "tool.call", e);
    }
  });
  on("turn.complete", async ($, e, next) => {
    await before($, "turn.complete", e);
    try {
      return await next(e);
    } catch (error) {
      failed($, e);
      throw error;
    } finally {
      await after($, "turn.complete", e);
    }
  });
  on("session.end", async ($, e, next) => {
    await before($, "session.end", e);
    try {
      return await next(e);
    } catch (error) {
      failed($, e);
      throw error;
    } finally {
      await after($, "session.end", e);
    }
  });
}
