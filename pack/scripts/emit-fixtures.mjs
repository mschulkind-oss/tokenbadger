import { writeFile } from "node:fs/promises";
import { syntheticSnapshots } from "./synthetic-snapshots.mjs";
for (const [harness, snapshot] of Object.entries(await syntheticSnapshots())) {
  await writeFile(
    new URL(`../fixtures/synthetic-${harness}.json`, import.meta.url),
    JSON.stringify(snapshot, null, 2) + "\n",
  );
}
console.log(
  "Synthetic Pi and Claude snapshots emitted through the actual adapters and private writer.",
);
