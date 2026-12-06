import test from "node:test";
import assert from "node:assert/strict";
import {
  Activity,
  claudeChildren,
  piChildren,
  projectSnapshot,
  shellTasks,
  state,
} from "../skills/agent-activity/hooks/core.mjs";
import { AT, SECRET, piStatus } from "./harness.mjs";
function activity() {
  return new Activity({
    harness: "pi",
    producerId: "pi-test",
    sessionId: "opaque",
    workspace: "/synthetic",
    now: () => AT,
  });
}

test("projection strips all unknown fields and rejects invalid types, bounds, duplicates and parent cycles", () => {
  const s = activity().snapshot();
  s.prompt = SECRET;
  s.producer.task = SECRET;
  s.items[0].args = SECRET;
  s.capabilities.raw = SECRET;
  assert.ok(!JSON.stringify(projectSnapshot(s)).includes(SECRET));
  for (const alter of [
    (v) => (v.version = "1"),
    (v) => (v.sequence = -1),
    (v) => (v.sequence = 1.5),
    (v) => (v.observedAt = "not-date"),
    (v) => (v.omitted = -1),
    (v) => (v.producer.id = "x".repeat(129)),
    (v) => (v.producer.name = "x".repeat(161)),
    (v) => (v.producer.workspace = "x".repeat(4097)),
    (v) => (v.producer.sessionId = null),
    (v) => (v.capabilities.heartbeat = "false"),
    (v) => (v.capabilities.children = "yes"),
    (v) => (v.items[0].state = "done"),
    (v) => (v.items[0].parentId = "missing"),
    (v) => (v.items[0].parentId = "main"),
    (v) => (v.items[0].model = "x".repeat(161)),
    (v) => (v.items[0].tool = "x".repeat(81)),
    (v) => (v.items[0].updatedAt = 4),
    (v) => v.items.push(v.items[0]),
    (v) => (v.items = Array(501).fill(v.items[0])),
  ]) {
    const input = structuredClone(s);
    alter(input);
    assert.throws(() => projectSnapshot(input), /snapshot-invalid/);
  }
});
test("Pi public async status creates hierarchy, ignores text/fleet duplicates and all raw labels", () => {
  const p = piChildren(piStatus());
  const a = activity();
  a.observe("children", p.rows, p.omitted);
  const s = a.snapshot();
  assert.equal(s.items.length, 4);
  assert.equal(s.omitted, 3);
  assert.equal(s.items[0].state, "idle");
  assert.equal(s.items[1].state, "running");
  assert.equal(s.items[2].parentId, s.items[1].id);
  assert.equal(s.items[2].attention, "unknown");
  assert.equal(s.items[2].tool, "read");
  assert.ok(!JSON.stringify(s).includes(SECRET));
  assert.equal(piChildren({ fleet: piStatus().fleet }), null);
});
test("task projection never retains commands, output, error, PID, or freeform name", () => {
  const p = shellTasks([
    {
      id: "task",
      status: "failed",
      command: SECRET,
      error: SECRET,
      name: SECRET,
      pid: 42,
      startedAt: AT,
      endedAt: AT + 10,
    },
  ]);
  const a = activity();
  a.observe("tasks", p.rows, p.omitted);
  const s = a.snapshot();
  assert.equal(s.items[1].attention, "error");
  assert.equal(s.items[1].state, "failed");
  assert.ok(!JSON.stringify(s).includes(SECRET));
  assert.equal(shellTasks({}), null);
});
test("last-known rows stay honest when omitted/disappeared and main ends independently", () => {
  const a = activity();
  a.observe("children", [{ key: "a", state: "running", attention: "none" }]);
  const first = a.snapshot();
  a.observe("children", []);
  a.end();
  const last = a.snapshot();
  assert.equal(last.items[0].state, "completed");
  assert.equal(last.items[1].state, "running");
  assert.equal(last.items[1].id, first.items[1].id);
  assert.equal(last.items[1].updatedAt, first.items[1].updatedAt);
  assert.equal(last.sequence, 2);
});
test("bounded 500-row retention reports overflow and handles nested/malformed status", () => {
  const a = activity();
  a.observe(
    "children",
    Array.from({ length: 520 }, (_, i) => ({
      key: `a-${i}`,
      state: "running",
    })),
  );
  const s = a.snapshot();
  assert.equal(s.items.length, 500);
  assert.equal(s.omitted, 21);
  const cycle = { id: "cycle", kind: "subagent", state: "running" };
  cycle.children = [cycle];
  const p = piChildren({
    asyncSnapshot: {
      version: 1,
      kind: "pi-subagents.async-status-snapshot",
      runs: [cycle],
    },
  });
  assert.equal(p.rows.length, 7);
  assert.equal(p.omitted, 1);
  assert.equal(state("partial"), "unknown");
  assert.equal(state("stopped"), "paused");
  assert.equal(state("__proto__"), "unknown");
  assert.equal(state("constructor"), "unknown");
});
test("Claude parent IDs are topologically resolved without inferring missing parent relationships", () => {
  const p = claudeChildren([
    { id: "b", parentId: "a", status: "running", description: SECRET },
    { id: "a", status: "completed", description: SECRET },
    { id: "orphan", parentId: "missing", status: "running" },
  ]);
  const a = activity();
  a.observe("children", p.rows, p.omitted);
  const s = a.snapshot();
  assert.equal(s.items[1].state, "completed");
  assert.equal(s.items[2].state, "running");
  assert.equal(s.items[2].parentId, s.items[1].id);
  assert.equal(s.omitted, 1);
});
test("slash-containing public IDs do not alias explicit parent edges", () => {
  const p = piChildren({
    asyncSnapshot: {
      version: 1,
      kind: "pi-subagents.async-status-snapshot",
      runs: [
        { id: "a/b", state: "completed" },
        {
          id: "a",
          state: "running",
          children: [{ id: "b", state: "running" }],
        },
      ],
    },
  });
  const a = activity();
  a.observe("children", p.rows, p.omitted);
  const s = a.snapshot();
  assert.equal(s.items.length, 4);
  assert.equal(s.items[1].state, "completed");
  assert.equal(s.items[3].parentId, s.items[2].id);
});
test("terminal identity retention is bounded without recycling IDs", () => {
  const a = activity();
  const rows = Array.from({ length: 499 }, (_, i) => ({
    key: `a-${i}`,
    state: "completed",
  }));
  a.observe("children", rows);
  const first = a.snapshot();
  a.observe("children", [...rows, { key: "new", state: "running" }]);
  const second = a.snapshot();
  assert.equal(second.items.length, 500);
  assert.equal(second.omitted, 1);
  assert.deepEqual(
    second.items.map((r) => r.id),
    first.items.map((r) => r.id),
  );
});
