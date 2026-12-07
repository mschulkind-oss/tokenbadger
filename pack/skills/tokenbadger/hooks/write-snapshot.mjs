// Fixed argv helper for Claude's no-Node hooks environment. Stdin contains only the projected DTO.
import { pathToFileURL } from "node:url";
import { MAX_BYTES, projectSnapshot } from "./core.mjs";
import { sourceRoot, writeSnapshot } from "./persist.mjs";

export async function readInput(stream) {
  const chunks = [];
  let size = 0;
  for await (const chunk of stream) {
    const bytes = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    size += bytes.length;
    if (size > MAX_BYTES) throw new Error("input-too-large");
    chunks.push(bytes);
  }
  return projectSnapshot(
    JSON.parse(
      new TextDecoder("utf-8", { fatal: true }).decode(Buffer.concat(chunks)),
    ),
  );
}
export async function run(argv, stream, env = process.env) {
  if (argv.length !== 1 || argv[0] !== "publish")
    throw new Error("argv-invalid");
  const snapshot = await readInput(stream);
  // Root is resolved in Node, never through shell interpolation. Relative overrides are errors.
  const root = sourceRoot(snapshot.producer.workspace, env.TOKENBADGER_ACTIVITY_ROOT);
  return writeSnapshot(root, snapshot);
}
if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  try {
    await run(process.argv.slice(2), process.stdin);
  } catch {
    process.stderr.write("tokenbadger: snapshot-write-failed\n");
    process.exitCode = 1;
  }
}
