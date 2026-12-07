import assert from "node:assert/strict";
import { mkdtemp, mkdir, cp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { pathToFileURL, fileURLToPath } from "node:url";
const pack = fileURLToPath(new URL("../", import.meta.url));
const api =
  process.env.PI_AGENT_MODULE ??
  path.join(
    process.env.HOME,
    ".local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent",
  );
const { loadExtensions } = await import(
  pathToFileURL(path.join(api, "dist/core/extensions/loader.js")).href
);
// Only this offline check process: do not mistake an inherited worker flag for the main loader.
delete process.env.PI_SUBAGENT_CHILD;
async function check(entry, cwd) {
  const loaded = await loadExtensions([entry], cwd);
  assert.deepEqual(loaded.errors, []);
  assert.equal(loaded.extensions.length, 1);
  const extension = loaded.extensions[0];
  assert.ok(extension.handlers.has("session_start"));
  assert.ok(extension.handlers.has("session_shutdown"));
  assert.equal(extension.tools.size, 0);
  assert.equal(extension.commands.size, 0);
}
await check(path.join(pack, "pi/observer.ts"), pack);
const temp = await mkdtemp(path.join(tmpdir(), "activity-pack-layout-"));
try {
  const extensionDir = path.join(temp, ".pi/agent/extensions");
  const runtime = path.join(temp, ".local/share/tokenbadger");
  await mkdir(extensionDir, { recursive: true });
  await cp(
    path.join(pack, "pi-entry.ts"),
    path.join(extensionDir, "tokenbadger-observer.ts"),
  );
  await cp(path.join(pack, "pi"), path.join(runtime, "pi"), {
    recursive: true,
  });
  await cp(
    path.join(pack, "skills/tokenbadger/hooks"),
    path.join(runtime, "skills/tokenbadger/hooks"),
    { recursive: true },
  );
  await check(path.join(extensionDir, "tokenbadger-observer.ts"), temp);
} finally {
  await rm(temp, { recursive: true, force: true });
}
console.log(
  "Current Pi loader accepted standalone and temporary pack layouts; no session/model started.",
);
