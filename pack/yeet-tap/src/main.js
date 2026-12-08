// Effectful signed-out yeetd entrypoint for TokenBadger pack/yeet-tap.
// Zero network listeners, zero cloud credentials, zero prompt/auth persistence.

import * as bpf from "yeet:bpf";
import * as fs from "yeet:fs";
import * as os from "yeet:os";
import { LlmTapParser, parseAgentsList } from "./llm_parser.js";

const EVENT_TLS_DATA = 1;
const EVENT_PROC_FORK = 2;
const EVENT_PROC_EXEC = 3;
const EVENT_PROC_EXIT = 4;

function resolveStateDir() {
  const xdg = os.getenv("XDG_STATE_HOME");
  if (xdg && xdg.trim()) {
    return `${xdg.replace(/\/+$/, "")}/tokenbadger`;
  }
  const home = os.getenv("HOME") || "/tmp";
  return `${home.replace(/\/+$/, "")}/.local/state/tokenbadger`;
}

function bestEffortCwd(pid) {
  if (!(pid > 0)) return "";
  try {
    return fs.readlink(`/proc/${pid}/cwd`) || "";
  } catch {
    return "";
  }
}

function loadAgents() {
  try {
    const raw = fs.readFileSync(new URL("./agents.txt", import.meta.url).pathname, "utf8");
    return parseAgentsList(raw);
  } catch {
    return undefined;
  }
}

function main() {
  const stateDir = resolveStateDir();
  const outPath = `${stateDir}/wire-usage.jsonl`;
  fs.mkdirSync(stateDir, { recursive: true, mode: 0o700 });

  const parser = new LlmTapParser({ agents: loadAgents() });
  const bootOffsetMs = Date.now() - Math.floor(os.uptimeNs() / 1_000_000);
  const nsToEpochMs = (tsNs) => bootOffsetMs + Math.floor(Number(tsNs) / 1_000_000);

  const obj = bpf.load(new URL("../bin/tls_tap.bpf.o", import.meta.url).pathname);
  obj.attachAll();

  const rb = obj.ringbuf("rb");
  for (const raw of rb.events()) {
    const type = raw.readUInt8(0);
    if (type === EVENT_PROC_FORK) {
      const pid = raw.readUInt32LE(4);
      const ppid = raw.readUInt32LE(8);
      const comm = raw.toString("utf8", 20, 36).replace(/\0.*$/, "");
      parser.onProcessFork({ pid, ppid, comm });
      continue;
    }
    if (type === EVENT_PROC_EXEC) {
      const pid = raw.readUInt32LE(4);
      const ppid = raw.readUInt32LE(8);
      const comm = raw.toString("utf8", 20, 36).replace(/\0.*$/, "");
      parser.onProcessExec({ pid, ppid, comm });
      continue;
    }
    if (type === EVENT_PROC_EXIT) {
      const pid = raw.readUInt32LE(4);
      parser.onProcessExit({ pid });
      continue;
    }
    if (type === EVENT_TLS_DATA) {
      const dir = raw.readUInt8(1);
      const truncated = raw.readUInt8(2) !== 0;
      const pid = raw.readUInt32LE(4);
      const ppid = raw.readUInt32LE(8);
      const len = raw.readUInt32LE(16);
      const tsNs = raw.readBigUInt64LE(24);
      const connId = raw.readBigUInt64LE(32).toString();
      const comm = raw.toString("utf8", 40, 56).replace(/\0.*$/, "");
      const payload = raw.subarray(56, 56 + Math.min(len, 4096));

      const records = parser.onTlsData({
        dir,
        truncated,
        pid,
        ppid,
        comm,
        connId,
        cwd: bestEffortCwd(pid),
        tsMs: nsToEpochMs(tsNs),
        data: payload,
      });

      if (records.length > 0) {
        const lines = records.map((r) => JSON.stringify(r)).join("\n") + "\n";
        fs.appendFileSync(outPath, lines, { mode: 0o600 });
      }
    }
  }
}

main();
