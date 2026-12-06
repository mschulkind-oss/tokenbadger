import test from "node:test";
import assert from "node:assert/strict";
import {
  mkdtemp,
  mkdir,
  stat,
  readFile,
  readdir,
  symlink,
  link,
  chmod,
  rm,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { Readable } from "node:stream";
import { spawn } from "node:child_process";
import { Activity, MAX_BYTES } from "../skills/agent-activity/hooks/core.mjs";
import {
  publisher,
  sourceRoot,
  writeSnapshot,
} from "../skills/agent-activity/hooks/persist.mjs";
import {
  readInput,
  run,
} from "../skills/agent-activity/hooks/write-snapshot.mjs";
import { AT, SECRET } from "./harness.mjs";
const activity = (id = "pi-test") =>
  new Activity({
    harness: "pi",
    producerId: id,
    sessionId: "opaque",
    workspace: "/synthetic",
    now: () => AT,
  });
async function temp(t) {
  const dir = await mkdtemp(path.join(tmpdir(), "activity-test-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  return dir;
}

test("publisher writes atomically with private modes and actual observation time, isolated per producer", async (t) => {
  const dir = await temp(t),
    root = path.join(dir, "source"),
    a = activity();
  await writeSnapshot(root, a.snapshot(), { now: () => AT + 1000 });
  await writeSnapshot(root, a.snapshot(), { now: () => AT + 2000 });
  await writeSnapshot(root, activity("pi-other").snapshot(), { now: () => AT });
  const file = path.join(root, "pi-test.json"),
    snapshot = JSON.parse(await readFile(file));
  assert.equal(snapshot.sequence, 2);
  assert.equal(snapshot.observedAt, new Date(AT + 2000).toISOString());
  assert.equal((await stat(file)).mode & 0o777, 0o600);
  assert.equal((await stat(root)).mode & 0o777, 0o700);
  assert.deepEqual((await readdir(root)).sort(), [
    "pi-other.json",
    "pi-test.json",
  ]);
});
test("unsafe source links, linked files, hard links and public source roots are refused", async (t) => {
  const dir = await temp(t),
    target = path.join(dir, "target");
  await mkdir(target, { mode: 0o700 });
  await symlink(target, path.join(dir, "linked"));
  await assert.rejects(
    writeSnapshot(path.join(dir, "linked/v1"), activity().snapshot()),
    /root-unsafe/,
  );
  await writeSnapshot(target, activity().snapshot());
  await link(path.join(target, "pi-test.json"), path.join(dir, "hard"));
  await assert.rejects(
    writeSnapshot(target, activity().snapshot()),
    /file-unsafe/,
  );
  await rm(path.join(target, "pi-test.json"));
  await symlink(path.join(dir, "hard"), path.join(target, "pi-test.json"));
  await assert.rejects(
    writeSnapshot(target, activity().snapshot()),
    /file-unsafe/,
  );
  const publicRoot = path.join(dir, "public");
  await mkdir(publicRoot);
  await chmod(publicRoot, 0o755);
  await assert.rejects(
    writeSnapshot(publicRoot, activity().snapshot()),
    /root-unsafe/,
  );
  await assert.rejects(
    writeSnapshot(target, activity("../../escape").snapshot()),
    /producer-invalid/,
  );
});
test("root override is absolute, never interpreted as a command", async (t) => {
  const dir = await temp(t);
  assert.equal(
    sourceRoot("/workspace", undefined),
    "/workspace/.yolo/agent-activity/v1",
  );
  assert.throws(() => sourceRoot("/workspace", "relative"), /root-invalid/);
  assert.throws(() => sourceRoot("relative", undefined), /root-invalid/);
  const root = path.join(dir, "space ' ; $(touch canary)");
  await run(
    ["publish"],
    Readable.from([JSON.stringify(activity().snapshot())]),
    { AGENT_ACTIVITY_ROOT: root },
  );
  assert.equal((await readdir(root)).length, 1);
  await assert.rejects(
    run(["publish", SECRET], Readable.from([]), {}),
    /argv-invalid/,
  );
});
test("safe stdin parser drops unknown fields and rejects malformed UTF-8, nonobjects, oversize", async () => {
  const s = activity().snapshot();
  s.task = SECRET;
  s.items[0].error = SECRET;
  assert.ok(
    !JSON.stringify(
      await readInput(Readable.from([JSON.stringify(s)])),
    ).includes(SECRET),
  );
  for (const bytes of [
    Buffer.from("null"),
    Buffer.from("{"),
    Buffer.from([0xff]),
    Buffer.alloc(MAX_BYTES + 1),
  ])
    await assert.rejects(readInput(Readable.from([bytes])));
});
test("classic process helper is stdin-only, emits no payload or raw errors", async (t) => {
  const dir = await temp(t),
    root = path.join(dir, "source");
  const helper = new URL(
    "../skills/agent-activity/hooks/write-snapshot.mjs",
    import.meta.url,
  ).pathname;
  async function call(input) {
    const child = spawn(process.execPath, [helper, "publish"], {
      env: { ...process.env, AGENT_ACTIVITY_ROOT: root },
      stdio: ["pipe", "pipe", "pipe"],
    });
    let stdout = "",
      stderr = "";
    child.stdout.on("data", (b) => (stdout += b));
    child.stderr.on("data", (b) => (stderr += b));
    child.stdin.end(input);
    const code = await new Promise((resolve) => child.on("close", resolve));
    return { code, stdout, stderr };
  }
  assert.deepEqual(await call(JSON.stringify(activity().snapshot())), {
    code: 0,
    stdout: "",
    stderr: "",
  });
  assert.deepEqual(await call(SECRET), {
    code: 1,
    stdout: "",
    stderr: "agent-activity: snapshot-write-failed\n",
  });
});
test("coalesced publisher never overlaps writes and shutdown preserves running children", async () => {
  const a = activity();
  a.observe("children", [{ key: "child", state: "running" }]);
  let release,
    active = 0,
    max = 0;
  const snapshots = [];
  const p = publisher(a, "/unused", {
    write: async (_root, s) => {
      active++;
      max = Math.max(max, active);
      snapshots.push(s);
      if (snapshots.length === 1)
        await new Promise((resolve) => (release = resolve));
      active--;
      return s;
    },
  });
  p.request();
  await Promise.resolve();
  p.request();
  p.request();
  a.main({ state: "running" });
  release();
  await p.flush();
  await p.close();
  assert.equal(max, 1);
  assert.equal(snapshots.length, 3);
  assert.equal(snapshots.at(-1).items[0].state, "completed");
  assert.equal(snapshots.at(-1).items[1].state, "running");
});
