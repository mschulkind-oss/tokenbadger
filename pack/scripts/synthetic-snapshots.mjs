import { mkdtemp, rm, readFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { Readable } from "node:stream";
import { AT, piHarness, claudeHarness, until } from "../tests/harness.mjs";
import { writeSnapshot } from "../skills/tokenbadger/hooks/persist.mjs";
import { run } from "../skills/tokenbadger/hooks/write-snapshot.mjs";

/** Exercises both adapters AND their real private persistence paths; never opens an agent CLI. */
export async function syntheticSnapshots() {
  const temp = await mkdtemp(path.join(tmpdir(), "activity-fixtures-"));
  const oldNow = Date.now;
  Date.now = () => AT;
  let pi, claude;
  try {
    const piRoot = path.join(temp, "pi"),
      claudeRoot = path.join(temp, "claude");
    const piPublished = [],
      claudePublished = [];
    pi = piHarness({
      env: { TOKENBADGER_ACTIVITY_ROOT: piRoot },
      write: async (root, snapshot) => {
        const written = await writeSnapshot(root, snapshot);
        piPublished.push(written);
        return written;
      },
    });
    await pi.fire("session_start");
    await until(() =>
      piPublished.some((s) => s.capabilities.children === "partial"),
    );
    await pi.fire("agent_start");
    await until(() => piPublished.at(-1).items[0].state === "running");
    await pi.fire("agent_settled");
    await until(() => piPublished.at(-1).items[0].state === "idle");
    const piSnapshot = JSON.parse(
      await readFile(
        path.join(piRoot, `${piPublished.at(-1).producer.id}.json`),
      ),
    );
    claude = await claudeHarness({
      write: async (snapshot) => {
        const written = await run(
          ["publish"],
          Readable.from([JSON.stringify(snapshot)]),
          { TOKENBADGER_ACTIVITY_ROOT: claudeRoot },
        );
        claudePublished.push(written);
      },
    });
    await claude.fire("session.start");
    await until(() => claudePublished.length > 0);
    await claude.fire("turn.start", { text: "Synthetic unrecorded prompt" });
    await until(() => claudePublished.at(-1).items[0].state === "running");
    await claude.fire("turn.complete", {
      reason: "answer",
      text: "Synthetic unrecorded answer",
    });
    await until(() => claudePublished.at(-1).items[0].state === "idle");
    const claudeSnapshot = JSON.parse(
      await readFile(
        path.join(claudeRoot, `${claudePublished.at(-1).producer.id}.json`),
      ),
    );
    return { pi: piSnapshot, claude: claudeSnapshot };
  } finally {
    await pi?.fire("session_shutdown");
    await claude?.fire("session.end", { reason: "prompt_input_exit" });
    Date.now = oldNow;
    await rm(temp, { recursive: true, force: true });
  }
}
