import test from "node:test";
import assert from "node:assert/strict";
import { piHarness, until, SECRET, AT } from "./harness.mjs";

test("actual Pi lifecycle, read-only RPC and shell discovery emit private bounded observations", async () => {
  const h = piHarness();
  await h.fire("session_start");
  await until(() =>
    h.writes.some((s) => s.capabilities.children === "partial"),
  );
  await h.fire("agent_start");
  await h.fire("tool_execution_start", {
    toolName: "bash",
    args: { command: SECRET },
  });
  await h.fire("ui_prompt_start", { title: SECRET });
  await until(() => h.writes.at(-1).items[0].attention === "user");
  await h.fire("ui_prompt_end");
  await h.fire("tool_execution_end", {
    toolName: "bash",
    isError: true,
    result: { error: SECRET },
  });
  await h.fire("agent_settled", { messages: [SECRET] });
  await until(() => h.writes.at(-1).items[0].state === "idle");
  const before = h.writes.at(-1);
  assert.equal(before.items.length, 5);
  assert.equal(before.omitted, 3);
  assert.equal(before.items[0].state, "idle");
  assert.ok(
    before.items.some((r) => r.kind === "agent" && r.state === "running"),
  );
  assert.deepEqual(before.capabilities, {
    children: "partial",
    tasks: "partial",
    attention: "partial",
    heartbeat: true,
  });
  assert.ok(
    h.requests.every(
      (r) => r.method === "status" && Object.keys(r.params).length === 0,
    ),
  );
  assert.ok(!JSON.stringify(h.writes).includes(SECRET));
  await h.fire("session_shutdown");
  assert.equal(h.writes.at(-1).items[0].state, "completed");
  assert.ok(
    h.writes
      .at(-1)
      .items.some((r) => r.kind === "agent" && r.state === "running"),
  );
  assert.equal(h.events.count("subagents:rpc:v1:reply:"), 0);
  assert.equal(h.service.callback, undefined);
});
test("quiet-time publication is real and activity timestamp does not move on heartbeat", async () => {
  let now = AT;
  const h = piHarness({ heartbeatMs: 15, now: () => now });
  await h.fire("session_start");
  await until(() =>
    h.writes.some((s) => s.capabilities.children === "partial"),
  );
  const s = h.writes.at(-1);
  now += 5000;
  await until(() =>
    h.writes.some((r) => r.observedAt === new Date(now).toISOString()),
  );
  assert.equal(h.writes.at(-1).items[0].updatedAt, s.items[0].updatedAt);
  assert.ok(h.writes.at(-1).sequence > s.sequence);
  await h.fire("session_shutdown");
});
test("missing services truthfully report unsupported and timeout subscriptions are disposed", async () => {
  const h = piHarness({ status: null, withTasks: false });
  await h.fire("session_start");
  await until(() => h.writes.length >= 2);
  const s = h.writes.at(-1);
  assert.equal(s.capabilities.children, "unsupported");
  assert.equal(s.capabilities.tasks, "unsupported");
  assert.equal(h.events.count("subagents:rpc:v1:reply:"), 0);
  await h.fire("session_shutdown");
});
test("duplicate loaders produce exactly one observer and session restart gets a new producer", async () => {
  const h = piHarness();
  h.duplicate();
  await h.fire("session_start");
  await until(() =>
    h.writes.some((s) => s.capabilities.children === "partial"),
  );
  const producer = h.writes[0].producer.id;
  assert.equal(new Set(h.writes.map((s) => s.producer.id)).size, 1);
  await h.fire("session_shutdown");
  const mark = h.writes.length;
  await h.fire("session_start");
  await until(() => h.writes.length > mark);
  assert.notEqual(h.writes.at(-1).producer.id, producer);
  await h.fire("session_shutdown");
});
test("background child processes do not duplicate parent-tracked main producers", async () => {
  const h = piHarness({ env: { PI_SUBAGENT_CHILD: "1" } });
  await h.fire("session_start");
  assert.equal(h.writes.length, 0);
  assert.equal(h.requests.length, 0);
});
test("shell output commits do not storm read-only scans, terminal lifecycle does refresh", async () => {
  const h = piHarness();
  await h.fire("session_start");
  await until(() =>
    h.writes.some((s) => s.capabilities.children === "partial"),
  );
  const reads = h.requests.length;
  for (let i = 0; i < 100; i++)
    h.service.callback({ type: "output-committed", output: SECRET });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(h.requests.length, reads);
  h.service.list = () => [{ id: "shell-id", status: "completed", endedAt: AT }];
  h.service.callback({ type: "finished", output: SECRET });
  await until(() =>
    h.writes
      .at(-1)
      .items.some((r) => r.kind === "task" && r.state === "completed"),
  );
  assert.ok(!JSON.stringify(h.writes).includes(SECRET));
  await h.fire("session_shutdown");
});
test("failed session_start initialization does not leak claim and allows subsequent retry", async () => {
  const h = piHarness();
  const origOn = h.events.on.bind(h.events);
  let failOnce = true;
  h.events.on = (event, fn) => {
    if (failOnce) {
      failOnce = false;
      throw new Error("transient event bus error");
    }
    return origOn(event, fn);
  };
  await h.fire("session_start");
  assert.equal(h.writes.length, 0);

  await h.fire("session_start");
  await until(() =>
    h.writes.some((s) => s.capabilities.children === "partial"),
  );
  assert.ok(h.writes.length >= 1);
  await h.fire("session_shutdown");
});
