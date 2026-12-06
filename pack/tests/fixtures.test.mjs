import test from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { syntheticSnapshots } from "../scripts/synthetic-snapshots.mjs";
import { projectSnapshot } from "../skills/agent-activity/hooks/core.mjs";
import { SECRET } from "./harness.mjs";
function canonical(snapshot) {
  const s = structuredClone(snapshot);
  s.producer.id = `${s.producer.harness}-startup-nonce`;
  // Coalescing determines the observation count, not the observed state or activity time.
  s.sequence = 1;
  return s;
}
test("committed synthetic source fixtures match actual offline adapter + helper emissions", async () => {
  for (const [harness, emitted] of Object.entries(await syntheticSnapshots())) {
    const fixture = JSON.parse(
      await readFile(
        new URL(`../fixtures/synthetic-${harness}.json`, import.meta.url),
      ),
    );
    assert.deepEqual(canonical(projectSnapshot(fixture)), canonical(emitted));
    assert.ok(!JSON.stringify(fixture).includes(SECRET));
    assert.equal(
      fixture.producer.workspace,
      "/synthetic/agent-activity-fixture",
    );
  }
});
