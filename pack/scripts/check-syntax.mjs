import { readdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
import path from "node:path";
const pack = fileURLToPath(new URL("../", import.meta.url));
async function check(dir) {
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const file = path.join(dir, entry.name);
    if (entry.isDirectory()) await check(file);
    else if (/\.(mjs|ts)$/.test(entry.name)) {
      const result = spawnSync(process.execPath, ["--check", file], {
        stdio: "inherit",
      });
      if (result.status !== 0) throw new Error("source-syntax-invalid");
    }
  }
}
for (const dir of ["pi", "skills", "scripts", "tests"])
  await check(path.join(pack, dir));
console.log(
  "Node syntax checks passed for recorder source, helpers, scripts and tests.",
);
