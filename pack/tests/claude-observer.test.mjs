import test from "node:test";
import assert from "node:assert/strict";
import { claudeHarness, until, SECRET } from "./harness.mjs";

test("actual Claude middleware forwards originals exactly once and observes without raw retention", async () => {
  const h = await claudeHarness();
  h.registerAgain();
  const result = { result: SECRET };
  for (const [event, e] of [
    ["session.start", { cwd: "/synthetic/workspace" }],
    ["turn.start", { text: SECRET }],
    ["tool.call", { tool: "Bash", command: SECRET }],
    ["turn.complete", { reason: "answer", answer: SECRET, text: SECRET }],
  ]) {
    let calls = 0;
    assert.equal(
      await h.fire(event, e, async (v) => {
        calls++;
        assert.equal(v, e);
        return result;
      }),
      result,
    );
    assert.equal(calls, 1);
  }
  await until(() => h.writes.some((s) => s.items[0].state === "idle"));
  const snapshot = h.writes.at(-1);
  assert.equal(snapshot.capabilities.heartbeat, false);
  assert.equal(snapshot.capabilities.children, "partial");
  assert.equal(snapshot.capabilities.tasks, "unsupported");
  assert.equal(snapshot.items[0].state, "idle");
  assert.equal(snapshot.items[1].state, "running");
  assert.equal(snapshot.items[2].parentId, snapshot.items[1].id);
  assert.equal(snapshot.items[2].state, "failed");
  assert.ok(!JSON.stringify(h.writes).includes(SECRET));
  assert.ok(
    h.calls.every(
      (c) =>
        c.argv[0] === "node" &&
        c.argv.length === 3 &&
        c.argv[2] === "publish" &&
        c.init.timeoutMs === 1000,
    ),
  );
  assert.ok(h.calls.every((c) => !c.argv.some((arg) => arg.includes(SECRET))));
  await h.fire("session.end", { reason: "prompt_input_exit" });
  assert.equal(h.writes.at(-1).items[1].state, "running");
});
test("Claude next rejection is propagated once, observer failures never swallow or retry it", async () => {
  const h = await claudeHarness({ failReads: true });
  let calls = 0;
  const error = new Error(SECRET);
  await assert.rejects(
    h.fire("tool.call", { tool: "Bash", command: SECRET }, async () => {
      calls++;
      throw error;
    }),
    (e) => e === error,
  );
  assert.equal(calls, 1);
  assert.ok(h.logs.every((s) => !s.includes(SECRET)));
  assert.equal(h.writes.length, 0);
});
test("Claude writer errors are private diagnostics and never gate tools", async () => {
  const h = await claudeHarness({
    write: async () => {
      throw new Error(SECRET);
    },
  });
  let calls = 0;
  await h.fire("tool.call", { tool: "Bash", command: SECRET }, async () => {
    calls++;
    return { opaque: SECRET };
  });
  await until(() => h.logs.length > 0);
  assert.equal(calls, 1);
  assert.ok(!JSON.stringify(h.logs).includes(SECRET));
  await h.fire("session.end");
});
test("distinct plugin copies are guarded process-locally in the real chained next order", async () => {
  const environment = new Map();
  const a = await claudeHarness({ environment }),
    b = await claudeHarness({ environment });
  await a.fire("session.start", {}, async (e) => b.fire("session.start", e));
  await until(() => a.writes.length > 0);
  assert.equal(b.writes.length, 0);
  await a.fire("tool.call", { tool: "Bash" }, async (e) =>
    b.fire("tool.call", e),
  );
  assert.equal(b.writes.length, 0);
  await a.fire("session.end", {}, async (e) => b.fire("session.end", e));
  assert.equal(b.writes.length, 0);
  assert.equal(environment.size, 0);
});
test("main user attention is visible during AskUserQuestion without retaining questions", async () => {
  const h = await claudeHarness();
  let release;
  const work = h.fire(
    "tool.call",
    { tool: "AskUserQuestion", questions: [SECRET] },
    async () => new Promise((resolve) => (release = resolve)),
  );
  await until(() => h.writes.some((s) => s.items[0].attention === "user"));
  release({ answers: SECRET });
  await work;
  await until(() => h.writes.at(-1).items[0].attention === "none");
  assert.ok(!JSON.stringify(h.writes).includes(SECRET));
  await h.fire("session.end");
});
test("an inherited owner for another Claude session does not suppress recording", async () => {
  const environment = new Map([
    ["AGENT_ACTIVITY_CLAUDE_OWNER", "other-process-module:other-session-hash"],
  ]);
  const h = await claudeHarness({ environment });
  await h.fire("session.start");
  await until(() => h.writes.length > 0);
  assert.equal(h.writes[0].producer.harness, "claude");
  await h.fire("session.end");
});
