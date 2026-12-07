import { constants } from "node:fs";
import { lstat, mkdir, open, rename, unlink } from "node:fs/promises";
import { randomUUID } from "node:crypto";
import path from "node:path";
import { MAX_BYTES, projectSnapshot } from "./core.mjs";

export function sourceRoot(cwd, override = process.env.TOKENBADGER_ACTIVITY_ROOT) {
  if (typeof cwd !== "string" || !path.isAbsolute(cwd))
    throw new Error("root-invalid");
  const root = override ?? path.join(cwd, ".yolo", "tokenbadger", "v1");
  if (
    !path.isAbsolute(root) ||
    root.includes("\0") ||
    root.length > 4096 ||
    path.parse(root).root === root
  )
    throw new Error("root-invalid");
  return path.resolve(root);
}
const uid = () => process.getuid?.();
function owner(stat, ancestor = false) {
  return (
    uid() === undefined || stat.uid === uid() || (ancestor && stat.uid === 0)
  );
}
/** No links, foreign-owned directories, or non-sticky shared ancestors; created directories are 0700. */
export async function privateRoot(root) {
  if (!path.isAbsolute(root) || root === path.parse(root).root)
    throw new Error("root-invalid");
  let current = path.parse(root).root;
  const parts = path.relative(current, root).split(path.sep);
  for (let i = 0; i < parts.length; i++) {
    current = path.join(current, parts[i]);
    try {
      await mkdir(current, { mode: 0o700 });
    } catch (e) {
      if (e.code !== "EEXIST") throw e;
    }
    const stat = await lstat(current);
    const leaf = i === parts.length - 1;
    if (
      !stat.isDirectory() ||
      stat.isSymbolicLink() ||
      !owner(stat, !leaf) ||
      (leaf && (stat.mode & 0o077) !== 0) ||
      (!leaf && (stat.mode & 0o022) !== 0 && (stat.mode & 0o1000) === 0)
    )
      throw new Error("root-unsafe");
  }
}
async function safeDestination(file) {
  try {
    const stat = await lstat(file);
    if (
      !stat.isFile() ||
      stat.isSymbolicLink() ||
      stat.nlink !== 1 ||
      !owner(stat) ||
      (stat.mode & 0o077) !== 0
    )
      throw new Error("file-unsafe");
  } catch (e) {
    if (e.code !== "ENOENT") throw e;
  }
}
/** Atomic replacement inside a deliberately chosen source root; the publisher stamps observation time. */
export async function writeSnapshot(
  root,
  input,
  { now = () => Date.now() } = {},
) {
  const snapshot = projectSnapshot(input);
  if (!/^[a-z][a-z0-9-]{0,127}$/.test(snapshot.producer.id))
    throw new Error("producer-invalid");
  snapshot.observedAt = new Date(now()).toISOString();
  const text = JSON.stringify(snapshot) + "\n";
  if (Buffer.byteLength(text) > MAX_BYTES)
    throw new Error("snapshot-too-large");
  await privateRoot(root);
  const file = path.join(root, `${snapshot.producer.id}.json`);
  await safeDestination(file);
  const temp = path.join(root, `.${snapshot.producer.id}-${randomUUID()}.tmp`);
  let handle;
  try {
    handle = await open(
      temp,
      constants.O_CREAT |
        constants.O_EXCL |
        constants.O_WRONLY |
        (constants.O_NOFOLLOW ?? 0),
      0o600,
    );
    await handle.writeFile(text);
    await handle.sync();
    await handle.close();
    handle = undefined;
    await safeDestination(file);
    await rename(temp, file);
  } finally {
    await handle?.close();
    await unlink(temp).catch(() => {});
  }
  return snapshot;
}

/** One in-flight write and one coalesced follow-up; execution hooks never await this I/O. */
export function publisher(
  activity,
  root,
  { write = writeSnapshot, onError = () => {} } = {},
) {
  let pending,
    dirty = false,
    closed = false;
  function start() {
    pending = Promise.resolve()
      .then(async () => {
        while (dirty) {
          dirty = false;
          try {
            await write(root, activity.snapshot());
          } catch {
            onError("snapshot-write-failed");
          }
        }
      })
      .finally(() => {
        pending = undefined;
        if (dirty) start();
      });
  }
  function request() {
    if (closed) return;
    dirty = true;
    if (!pending) start();
  }
  async function drain() {
    while (pending) await pending;
  }
  return {
    request,
    async flush() {
      request();
      await drain();
    },
    async close() {
      if (closed) return;
      activity.end();
      request();
      closed = true;
      await drain();
    },
  };
}
