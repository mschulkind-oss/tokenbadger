import { mkdtemp, writeFile, rm, access } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";
const pack = fileURLToPath(new URL("../", import.meta.url));
const api =
  process.env.PI_AGENT_MODULE ??
  path.join(
    process.env.HOME,
    ".local/share/pi-fork/node_modules/@earendil-works/pi-coding-agent",
  );
await access(path.join(api, "dist/index.d.ts"));
const temp = await mkdtemp(path.join(tmpdir(), "activity-types-"));
try {
  const config = path.join(temp, "tsconfig.json");
  await writeFile(
    config,
    JSON.stringify({
      compilerOptions: {
        target: "ES2023",
        module: "NodeNext",
        moduleResolution: "NodeNext",
        strict: true,
        noEmit: true,
        skipLibCheck: true,
        allowJs: true,
        allowImportingTsExtensions: true,
        types: ["node"],
        typeRoots: [path.join(pack, "node_modules/@types")],
        paths: {
          "@earendil-works/pi-coding-agent": [
            path.join(api, "dist/index.d.ts"),
          ],
        },
      },
      files: [path.join(pack, "pi/observer.ts")],
    }),
  );
  const result = spawnSync(
    process.execPath,
    [path.join(pack, "node_modules/typescript/bin/tsc"), "-p", config],
    { stdio: "inherit" },
  );
  process.exitCode = result.status ?? 1;
} finally {
  await rm(temp, { recursive: true, force: true });
}
