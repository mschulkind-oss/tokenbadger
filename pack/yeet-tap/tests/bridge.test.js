import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { LlmTapParser } from "../src/llm_parser.js";
import {
  CLASSIC_TAP,
  DEFAULT_REORDER_HOLD_MS,
  EX_TAP,
  GOTLS_TAP,
  EVENT_PROC_EXEC,
  EVENT_PROC_EXIT,
  EVENT_PROC_FORK,
  RUSTLS_TAP,
  TLS_TAPS,
  attachTaps,
  buildGotlsRetAttachments,
  cleanCString,
  createTapBridge,
  parseBoringsslSpecs,
  parseGotlsSpecs,
  resolveTapArgs,
  sliceEventData,
  validateEventPayload,
} from "../src/bridge.js";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const MAIN_JS_PATH = path.resolve(__dirname, "../src/main.js");
const BRIDGE_JS_PATH = path.resolve(__dirname, "../src/bridge.js");

test("main.js uses only real yeet runtime APIs (no yeet:fs, yeet:os, Buffer, or URL)", () => {
  const src = fs.readFileSync(MAIN_JS_PATH, "utf8");
  assert.doesNotMatch(src, /yeet:fs/);
  assert.doesNotMatch(src, /yeet:os/);
  assert.doesNotMatch(src, /\bnew URL\b/);
  assert.doesNotMatch(src, /\bBuffer\b/);
  assert.doesNotMatch(src, /\bbpf\.open\b/);
  assert.doesNotMatch(src, /\bpath\.join\b/);
  assert.doesNotMatch(src, /\bBIN_DIR\b/);
  assert.match(src, /from\s+["']yeet:bpf["']/);
  assert.match(src, /\bnew BpfObject\b/);
  assert.match(src, /\bnew RingBuf\b/);
  assert.match(src, /\.subscribe\(/);
  assert.match(src, /kind:\s*["']uprobe["']/);

  const bridgeSrc = fs.readFileSync(BRIDGE_JS_PATH, "utf8");
  assert.doesNotMatch(bridgeSrc, /from\s+["']yeet:/);
  assert.match(src, /\battachTaps\b/);
});

test("TLS_TAPS includes split rustls BPF object and attachTaps handles best-effort fallback", async () => {
  assert.deepEqual(
    TLS_TAPS.map((t) => [t.name, t.file]),
    [
      ["classic", "tls_classic.bpf.o"],
      ["ex", "tls_ex.bpf.o"],
      ["rustls", "tls_rustls.bpf.o"],
    ],
  );
  assert.equal(CLASSIC_TAP.file, "tls_classic.bpf.o");
  assert.equal(EX_TAP.file, "tls_ex.bpf.o");
  assert.equal(RUSTLS_TAP.file, "tls_rustls.bpf.o");
  assert.deepEqual(
    RUSTLS_TAP.probes.map(([prog]) => prog),
    ["uprobe_rustls_write", "uretprobe_rustls_write", "uprobe_rustls_read", "uretprobe_rustls_read"],
  );

  // Case 1: OpenSSL target — classic + ex + loopback attach, rustls fails best-effort without breaking them.
  const logs1 = [];
  const res1 = await attachTaps({
    binaries: ["libssl.so.3"],
    loopbackPorts: [8216],
    attachTlsTap: async (spec, binary) => {
      if (spec.name === "rustls") {
        throw new Error(`symbol not found in ${binary}`);
      }
    },
    attachLoopbackTap: async () => {},
    onProcRecord: () => {},
    onTlsRecord: () => {},
    log: (msg) => logs1.push(msg),
  });
  assert.equal(res1.attachedCount, 3);
  assert.deepEqual(res1.attached, ["loopback(8216)", "libssl.so.3/classic", "libssl.so.3/ex"]);
  assert.equal(res1.failures.length, 1);
  assert.match(res1.failures[0], /^libssl\.so\.3\/rustls: symbol not found/);

  // Case 2: Rustls target (e.g. codex) — classic + ex fail, rustls attaches cleanly.
  const res2 = await attachTaps({
    binaries: ["/usr/local/bin/codex"],
    pid: 1234,
    loopbackPorts: [],
    attachTlsTap: async (spec, binary, pid) => {
      assert.equal(pid, 1234);
      if (spec.name !== "rustls") {
        throw new Error(`OpenSSL symbol missing in ${binary}`);
      }
    },
    attachLoopbackTap: async () => {
      throw new Error("should not be called when loopbackPorts is empty");
    },
    onProcRecord: () => {},
    onTlsRecord: () => {},
    log: () => {},
  });
  assert.equal(res2.attachedCount, 1);
  assert.deepEqual(res2.attached, ["/usr/local/bin/codex/rustls"]);
  assert.equal(res2.failures.length, 2);

  // Case 3: All probes fail — attachedCount is 0 and all failures are reported.
  const res3 = await attachTaps({
    binaries: ["missing.so"],
    loopbackPorts: [8216],
    attachTlsTap: async () => {
      throw new Error("no such file");
    },
    attachLoopbackTap: async () => {
      throw new Error("kernel error");
    },
    onProcRecord: () => {},
    onTlsRecord: () => {},
    log: () => {},
  });
  assert.equal(res3.attachedCount, 0);
  assert.equal(res3.attached.length, 0);
  assert.equal(res3.failures.length, 4);
});

test("resolveTapArgs parses defaults, repeatable/csv --binary, --pid, and --agents", () => {
  assert.deepEqual(resolveTapArgs({}), {
    binaries: ["libssl.so.4", "libssl.so.3", "libssl.so.1.1"],
    pid: undefined,
    extraAgents: [],
    loopbackPorts: [8216],
    procTree: false,
    gotlsTargets: [],
    boringsslTargets: [],
  });

  assert.deepEqual(
    resolveTapArgs({
      binary: ["/usr/lib/libssl.so.3", "/usr/bin/node,libssl.so.1.1"],
      pid: "4242",
      agents: "MyAgent,other",
      loopback_port: "8216,9000",
      proc_tree: true,
    }),
    {
      binaries: ["/usr/lib/libssl.so.3", "/usr/bin/node", "libssl.so.1.1"],
      pid: 4242,
      extraAgents: ["myagent", "other"],
      loopbackPorts: [8216, 9000],
      procTree: true,
      gotlsTargets: [],
      boringsslTargets: [],
    },
  );

  assert.deepEqual(resolveTapArgs({ no_loopback: true }).loopbackPorts, []);
  assert.throws(() => resolveTapArgs({ pid: "not-a-pid" }), /invalid --pid/);
  assert.throws(() => resolveTapArgs({ loopback_port: "99999" }), /invalid --loopback-port/);
});

test("bridge captures github-copilot plaintext loopback bridge traffic with agent attribution", () => {
  const parser = new LlmTapParser();
  const lines = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), {
    nowFn: () => 1_750_000_000_000,
    reorderHoldMs: 0,
  });

  const enc = new TextEncoder();
  const reqBytes = enc.encode(
    "POST /provider/github-copilot/chat/completions HTTP/1.1\r\n" +
      "Host: 127.0.0.1:8216\r\n" +
      "Authorization: Bearer ghu_SECRET_COPILOT_CANARY\r\n" +
      "Content-Type: application/json\r\n\r\n" +
      '{"model":"claude-sonnet-4.6","messages":[{"role":"user","content":"SECRET_PROMPT"}]}',
  );
  const respBody = JSON.stringify({
    id: "chatcmpl_copilot_1",
    model: "claude-sonnet-4.6",
    choices: [{ message: { role: "assistant", content: "SECRET_ANSWER" } }],
    usage: { prompt_tokens: 120, completion_tokens: 45 },
  });
  const respBytes = enc.encode(
    "HTTP/1.1 200 OK\r\n" +
      "Content-Type: application/json\r\n" +
      "x-request-id: copilot_req_77\r\n" +
      `Content-Length: ${respBody.length}\r\n\r\n` +
      respBody,
  );

  bridge.onTlsRecord({
    tls_data_event: {
      dir: 0,
      truncated: 0,
      pid: 999,
      ppid: 1,
      len: reqBytes.length,
      ts_ns: 5_000_000_000n,
      conn_id: 0xffff888012340000n,
      comm: "pi\0\0",
      data: reqBytes,
    },
  });
  bridge.onTlsRecord({
    tls_data_event: {
      dir: 1,
      truncated: 0,
      pid: 999,
      ppid: 1,
      len: respBytes.length,
      ts_ns: 5_180_000_000n,
      conn_id: 0xffff888012340000n,
      comm: "pi\0\0",
      data: respBytes,
    },
  });

  assert.equal(lines.length, 1);
  assert.ok(!lines[0].includes("SECRET_COPILOT_CANARY"));
  assert.ok(!lines[0].includes("SECRET_PROMPT"));
  assert.ok(!lines[0].includes("SECRET_ANSWER"));

  const rec = JSON.parse(lines[0]);
  assert.equal(rec.provider, "github-copilot");
  assert.equal(rec.model, "claude-sonnet-4.6");
  assert.equal(rec.request_id, "copilot_req_77");
  assert.equal(rec.input_tokens, 120);
  assert.equal(rec.output_tokens, 45);
  assert.equal(rec.duration_ms, 180);
  assert.equal(rec.agent, "pi");
});

test("bridge reorders out-of-order RingBuf delivery (body-before-headers and shuffled chunks) by ts_ns", () => {
  const parser = new LlmTapParser();
  const lines = [];
  let fakeNow = 1_750_000_000_000;
  const timers = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), {
    nowFn: () => fakeNow,
    reorderHoldMs: 80,
    setTimer: (fn, ms) => {
      const id = timers.length + 1;
      timers.push({ id, fn, due: fakeNow + ms, cleared: false });
      return id;
    },
    clearTimer: (id) => {
      const t = timers.find((x) => x.id === id);
      if (t) t.cleared = true;
    },
  });

  const enc = new TextEncoder();
  const reqBytes = enc.encode(
    "POST /v1/messages HTTP/1.1\r\n" +
      "Host: api.anthropic.com\r\n" +
      "Content-Type: application/json\r\n\r\n" +
      '{"model":"claude-haiku-5-5","messages":[{"role":"user","content":"hi"}]}',
  );
  const respBody = JSON.stringify({
    id: "msg_reordered_1",
    model: "claude-haiku-5-5",
    usage: { input_tokens: 1234, output_tokens: 56, cache_read_input_tokens: 789 },
  });
  const respHeaders = enc.encode(
    "HTTP/1.1 200 OK\r\n" +
      "Content-Type: application/json\r\n" +
      "request-id: req_reordered_01\r\n" +
      `Content-Length: ${respBody.length}\r\n\r\n`,
  );
  const respBodyPart1 = enc.encode(respBody.slice(0, 40));
  const respBodyPart2 = enc.encode(respBody.slice(40));

  // Deliver body chunk 1 BEFORE body chunk 0, and BOTH BEFORE response headers (same conn).
  bridge.onTlsRecord({
    tls_data_event: {
      dir: 1,
      truncated: 0,
      chunk_idx: 1,
      pid: 500,
      ppid: 1,
      len: respBodyPart2.length,
      ts_ns: 20_043_000_000n,
      conn_id: 9999n,
      comm: "curl",
      data: respBodyPart2,
    },
  });
  bridge.onTlsRecord({
    tls_data_event: {
      dir: 1,
      truncated: 0,
      chunk_idx: 0,
      pid: 500,
      ppid: 1,
      len: respBodyPart1.length,
      ts_ns: 20_043_000_000n,
      conn_id: 9999n,
      comm: "curl",
      data: respBodyPart1,
    },
  });
  bridge.onTlsRecord({
    tls_data_event: {
      dir: 0,
      truncated: 0,
      chunk_idx: 0,
      pid: 500,
      ppid: 1,
      len: reqBytes.length,
      ts_ns: 20_000_000_000n,
      conn_id: 9999n,
      comm: "curl",
      data: reqBytes,
    },
  });
  fakeNow += 5;
  bridge.onTlsRecord({
    tls_data_event: {
      dir: 1,
      truncated: 0,
      chunk_idx: 0,
      pid: 500,
      ppid: 1,
      len: respHeaders.length,
      ts_ns: 20_042_000_000n,
      conn_id: 9999n,
      comm: "curl",
      data: respHeaders,
    },
  });

  // Still inside hold window -> nothing emitted yet.
  assert.equal(lines.length, 0);

  // Advance past the 80ms reorder window and run scheduled timer.
  fakeNow += 90;
  for (const t of timers) {
    if (!t.cleared && t.due <= fakeNow) t.fn();
  }

  assert.equal(lines.length, 1);
  const rec = JSON.parse(lines[0]);
  assert.equal(rec.provider, "anthropic");
  assert.equal(rec.model, "claude-haiku-5-5");
  assert.equal(rec.request_id, "req_reordered_01");
  assert.equal(rec.input_tokens, 1234);
  assert.equal(rec.output_tokens, 56);
  assert.equal(rec.cache_read_tokens, 789);
  assert.equal(rec.duration_ms, 43);
});

test("bridge decodes BTF BigInt/Uint8Array records, tracks proc tree, and emits allowlisted JSONL", () => {
  const parser = new LlmTapParser();
  const lines = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), {
    nowFn: () => 1_750_000_000_000,
    reorderHoldMs: 0,
  });

  // Parent agent forks curl child
  bridge.onProcRecord({
    tb_proc_event: { type: EVENT_PROC_EXEC, pid: 100, ppid: 1, ts_ns: 1_000_000_000n, comm: "claude\0\0" },
  });
  bridge.onProcRecord({
    tb_proc_event: { type: EVENT_PROC_FORK, pid: 200, ppid: 100, ts_ns: 2_000_000_000n, comm: "curl\0" },
  });

  const enc = new TextEncoder();
  const reqBytes = enc.encode(
    "POST /v1/messages HTTP/1.1\r\n" +
      "Host: api.anthropic.com\r\n" +
      "x-api-key: sk-ant-SECRET-CANARY-DO-NOT-LEAK\r\n" +
      "Content-Type: application/json\r\n\r\n" +
      '{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"TOP-SECRET-PROMPT"}]}',
  );
  const respBody = JSON.stringify({
    id: "msg_bridge_1",
    model: "claude-sonnet-4-6",
    content: [{ type: "text", text: "TOP-SECRET-COMPLETION" }],
    usage: { input_tokens: 42, output_tokens: 17, cache_read_input_tokens: 10 },
  });
  const respBytes = enc.encode(
    "HTTP/1.1 200 OK\r\n" +
      "Content-Type: application/json\r\n" +
      "request-id: req_bridge_99\r\n" +
      `Content-Length: ${respBody.length}\r\n\r\n` +
      respBody,
  );

  // Pad buffers to simulate fixed-size 4096-byte BTF u8[4096] arrays.
  const reqBuf = new Uint8Array(4096);
  reqBuf.set(reqBytes);
  const respBuf = new Uint8Array(4096);
  respBuf.set(respBytes);

  bridge.onTlsRecord({
    tls_data_event: {
      dir: 0,
      truncated: 0,
      pid: 200,
      ppid: 100,
      len: reqBytes.length,
      ts_ns: 10_000_000_000n,
      conn_id: 0x7f1234567890n,
      comm: "curl\0\0\0",
      data: reqBuf,
    },
  });

  bridge.onTlsRecord({
    tls_data_event: {
      dir: 1,
      truncated: 0,
      pid: 200,
      ppid: 100,
      len: respBytes.length,
      ts_ns: 10_250_000_000n,
      conn_id: 0x7f1234567890n,
      comm: "curl\0\0\0",
      data: respBuf,
    },
  });

  bridge.onProcRecord({
    tb_proc_event: { type: EVENT_PROC_EXIT, pid: 200, ppid: 100, ts_ns: 11_000_000_000n, comm: "curl" },
  });

  assert.equal(lines.length, 1);
  assert.ok(!lines[0].includes("SECRET-CANARY"));
  assert.ok(!lines[0].includes("TOP-SECRET-PROMPT"));
  assert.ok(!lines[0].includes("TOP-SECRET-COMPLETION"));

  const rec = JSON.parse(lines[0]);
  assert.equal(rec.schema_version, 1);
  assert.equal(rec.provider, "anthropic");
  assert.equal(rec.model, "claude-sonnet-4-6");
  assert.equal(rec.request_id, "req_bridge_99");
  assert.equal(rec.input_tokens, 42);
  assert.equal(rec.output_tokens, 17);
  assert.equal(rec.cache_read_tokens, 10);
  assert.equal(rec.duration_ms, 250);
  assert.equal(rec.comm, "curl");
  assert.equal(rec.agent, "claude");
  assert.equal(cleanCString("abc\0def"), "abc");
  assert.equal(sliceEventData(new Uint8Array([1, 2, 3, 4]), 2).length, 2);
});

test("resolveTapArgs deduplicates --binary entries preserving order", () => {
  const res = resolveTapArgs({
    binary: "libssl.so.4,libssl.so.3,/nix/store/abc/lib/libssl.so.3,libssl.so.4,/nix/store/abc/lib/libssl.so.3",
  });
  assert.deepEqual(res.binaries, ["libssl.so.4", "libssl.so.3", "/nix/store/abc/lib/libssl.so.3"]);
});

test("discover-ssl-targets.sh discovers Nix libssl and node binaries and deduplicates inodes", async () => {
  const { execFileSync } = await import("node:child_process");
  const fs = await import("node:fs");
  const os = await import("node:os");
  const path = await import("node:path");
  const { fileURLToPath } = await import("node:url");

  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "yeet-tap-discover-"));
  try {
    const nixLibDir = path.join(tmp, "nix-openssl", "lib");
    const nodeBinDir = path.join(tmp, "host-node", "bin");
    const procRoot = path.join(tmp, "proc");
    fs.mkdirSync(nixLibDir, { recursive: true });
    fs.mkdirSync(nodeBinDir, { recursive: true });
    fs.mkdirSync(path.join(procRoot, "101"), { recursive: true });
    fs.mkdirSync(path.join(procRoot, "102"), { recursive: true });

    const nixLib = path.join(nixLibDir, "libssl.so.3");
    const nixLibLink = path.join(nixLibDir, "libssl.so.3.alias");
    const nodeBin = path.join(nodeBinDir, "node");
    fs.writeFileSync(nixLib, "");
    fs.symlinkSync(nixLib, nixLibLink);
    fs.writeFileSync(nodeBin, "");

    fs.writeFileSync(
      path.join(procRoot, "101", "maps"),
      [
        `7f000000-7f001000 r-xp 00000000 00:01 100 ${nixLib}`,
        `7f002000-7f003000 r-xp 00000000 00:01 100 ${nixLibLink}`,
        `7f004000-7f005000 r-xp 00000000 00:01 101 /nix/store/old/lib/libssl.so.3 (deleted)`,
        `7f006000-7f007000 r-xp 00000000 00:01 102 /usr/lib/libssl.so.3`,
      ].join("\n") + "\n",
    );
    fs.symlinkSync(nodeBin, path.join(procRoot, "102", "exe"));

    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-ssl-targets.sh");
    const out = execFileSync("sh", [script], {
      env: { ...process.env, PROC_ROOT: procRoot, DISCOVER_HOME: path.join(tmp, "empty-home"), NIX_STORE_DIR: path.join(tmp, "empty-nix") },
      encoding: "utf8",
    }).trim();

    const parts = out.split(",");
    assert.deepEqual(parts.slice(0, 3), ["libssl.so.4", "libssl.so.3", "libssl.so.1.1"]);
    assert.ok(parts.includes(nixLib), `expected ${nixLib} in ${out}`);
    assert.ok(!parts.includes(nixLibLink), `expected duplicate inode symlink ${nixLibLink} skipped in ${out}`);
    assert.ok(parts.includes(nodeBin), `expected ${nodeBin} in ${out}`);
    assert.ok(!parts.some((p) => p.includes("deleted")), `expected deleted mapping skipped in ${out}`);

    // Cold-boot static scan (empty /proc): still finds host-floor node, mise node, and Nix OpenSSL/Node.
    const emptyProc = path.join(tmp, "empty-proc");
    const fakeHome = path.join(tmp, "home");
    const fakeNix = path.join(tmp, "nix-store");
    const hostFloorNode = path.join(fakeHome, ".local/share/yolo-jail/host-floor/node/v24.21.0/bin/node");
    const jailMiseNode = path.join(fakeHome, ".local/share/yolo-jail/mise/installs/node/24/bin/node");
    const miseNode = path.join(fakeHome, ".local/share/mise/installs/node/26.13.1/bin/node");
    const nixSsl = path.join(fakeNix, "abc-openssl-3.5.9/lib/libssl.so.3");
    const nixSslDev = path.join(fakeNix, "abc-openssl-3.5.9-dev/lib/libssl.so.3");
    const nixNode = path.join(fakeNix, "def-nodejs-slim-24.22.2/bin/node");
    fs.mkdirSync(emptyProc, { recursive: true });
    for (const p of [hostFloorNode, jailMiseNode, miseNode, nixSsl, nixSslDev, nixNode]) {
      fs.mkdirSync(path.dirname(p), { recursive: true });
      fs.writeFileSync(p, "");
      fs.chmodSync(p, 0o755);
    }
    const bootOut = execFileSync("sh", [script], {
      env: { ...process.env, PROC_ROOT: emptyProc, DISCOVER_HOME: fakeHome, NIX_STORE_DIR: fakeNix },
      encoding: "utf8",
    }).trim();
    const bootParts = bootOut.split(",");
    assert.ok(bootParts.includes(hostFloorNode), `expected ${hostFloorNode} in ${bootOut}`);
    assert.ok(bootParts.includes(jailMiseNode), `expected ${jailMiseNode} in ${bootOut}`);
    assert.ok(bootParts.includes(miseNode), `expected ${miseNode} in ${bootOut}`);
    assert.ok(bootParts.includes(nixSsl), `expected ${nixSsl} in ${bootOut}`);
    assert.ok(bootParts.includes(nixNode), `expected ${nixNode} in ${bootOut}`);
    assert.ok(!bootParts.includes(nixSslDev), `expected -dev output skipped in ${bootOut}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("parseGotlsSpecs, resolveTapArgs, and attachTaps wire Go crypto/tls offset targets", async () => {
  const parsed = resolveTapArgs({
    gotls: "/home/agent/.local/bin/agy@0x9cee020@0x9cef4a0@0x9cef56c:0x9cef58d",
  });
  assert.deepEqual(parsed.gotlsTargets, [
    {
      binary: "/home/agent/.local/bin/agy",
      writeOffset: 0x9cee020,
      readEnterOffset: 0x9cef4a0,
      readRetOffsets: [0x9cef56c, 0x9cef58d],
    },
  ]);
  assert.throws(() => parseGotlsSpecs("/usr/bin/agy@bad@0x1@0x2"), /invalid --gotls spec/);
  assert.throws(() => parseGotlsSpecs("/usr/bin/agy@0x1@0x2"), /invalid --gotls spec/);

  const calls = [];
  const res = await attachTaps({
    binaries: [],
    gotlsTargets: parsed.gotlsTargets,
    attachGotlsTap: async (spec, target, pid) => {
      calls.push({ spec, target, pid });
    },
    onTlsRecord: () => {},
  });
  assert.equal(res.attachedCount, 1);
  assert.deepEqual(res.attached, ["/home/agent/.local/bin/agy/gotls"]);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].spec, GOTLS_TAP);
  assert.equal(calls[0].target.readRetOffsets.length, 2);

  // gotlsTargets attach before slow OpenSSL/node binaries, and errors are logged.
  const order = [];
  const logs = [];
  const res2 = await attachTaps({
    binaries: ["/usr/lib/libssl.so.3"],
    taps: [CLASSIC_TAP],
    gotlsTargets: parsed.gotlsTargets,
    attachGotlsTap: async () => {
      order.push("gotls");
      throw new Error("boom");
    },
    attachTlsTap: async () => {
      order.push("tls");
    },
    onTlsRecord: () => {},
    log: (msg) => logs.push(msg),
  });
  assert.deepEqual(order, ["gotls", "tls"]);
  assert.equal(res2.attachedCount, 1);
  assert.ok(logs.some((l) => l.includes("failed to attach gotls uprobes") && l.includes("boom")));
});

test("discover-gotls-targets.py discovers fresh workspace agy binaries and deduplicates inodes", async () => {
  const { execFileSync } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "gotls-discover-"));
  try {
    const fakeHome = path.join(tmp, "home");
    const fakeProc = path.join(tmp, "proc");
    fs.mkdirSync(fakeProc, { recursive: true });
    const wsFresh = path.join(tmp, "ws-fresh");
    const wsOld = path.join(tmp, "ws-old");
    const wsDup = path.join(fakeHome, "code", "ws-dup");

    const freshAgy = path.join(wsFresh, ".yolo/setups/podman-self/home/local/bin/agy");
    const unifiedAgy = path.join(wsFresh, ".yolo/unified-home/.local/bin/agy");
    const oldAgy = path.join(wsOld, ".yolo/setups/podman-self/home/local/bin/agy");
    const dupAgy = path.join(wsDup, ".yolo/setups/podman-self/home/local/bin/agy");

    for (const p of [freshAgy, unifiedAgy, oldAgy]) {
      fs.mkdirSync(path.dirname(p), { recursive: true });
      fs.writeFileSync(p, `fake-agy-${p}`);
      fs.chmodSync(p, 0o755);
    }
    fs.mkdirSync(path.dirname(dupAgy), { recursive: true });
    fs.linkSync(freshAgy, dupAgy);

    // Backdate oldAgy by 3 days (beyond 1-day default)
    const oldTime = new Date(Date.now() - 3 * 86400 * 1000);
    fs.utimesSync(oldAgy, oldTime, oldTime);

    const discPath = path.join(fakeHome, ".local/state/tokenbadger/discovery.json");
    fs.mkdirSync(path.dirname(discPath), { recursive: true });
    fs.writeFileSync(
      discPath,
      JSON.stringify({
        Collections: [],
        Roots: [{ Workspace: wsFresh }, { Workspace: wsOld }],
      }),
    );

    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-gotls-targets.py");
    const out = execFileSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    }).trim();
    const lines = out.split("\n").filter(Boolean);
    assert.ok(lines.includes(freshAgy), `expected ${freshAgy} in ${out}`);
    assert.ok(lines.includes(unifiedAgy), `expected ${unifiedAgy} in ${out}`);
    assert.ok(!lines.includes(oldAgy), `expected stale ${oldAgy} skipped in ${out}`);
    assert.ok(!lines.includes(dupAgy), `expected hardlink duplicate ${dupAgy} deduplicated in ${out}`);

    const inodeOut = execFileSync("python3", [script, "--list-inodes"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    }).trim();
    const inodes = inodeOut.split("\n").filter(Boolean);
    assert.equal(inodes.length, lines.length);
    const freshStat = fs.statSync(freshAgy);
    const unifiedStat = fs.statSync(unifiedAgy);
    assert.ok(inodes.includes(`${freshStat.dev}:${freshStat.ino}`));
    assert.ok(inodes.includes(`${unifiedStat.dev}:${unifiedStat.ino}`));
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("run-yeet-tap.py hot-attaches new gotls inodes without restarting main yeet", async () => {
  const { spawn } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "yeet-supervisor-"));
  try {
    const mockYeet = path.join(tmp, "mock-yeet.sh");
    const mockSsl = path.join(tmp, "mock-ssl.sh");
    const mockGotls = path.join(tmp, "mock-gotls.py");
    const stateFile = path.join(tmp, "discover-calls.txt");
    const spawnsLog = path.join(tmp, "spawns.log");

    fs.writeFileSync(
      mockYeet,
      `#!/bin/sh
echo "$*" >> ${JSON.stringify(spawnsLog)}
trap 'exit 0' TERM INT
while true; do sleep 0.1; done
`,
    );
    fs.writeFileSync(mockSsl, "#!/bin/sh\necho libssl.so.3\n");
    fs.writeFileSync(
      mockGotls,
      `#!/usr/bin/env python3
import sys
state = ${JSON.stringify(stateFile)}
if "--list-inodes" in sys.argv:
    try:
        n = int(open(state).read().strip())
    except FileNotFoundError:
        n = 0
    n += 1
    open(state, "w").write(str(n))
    if n == 1:
        print("1:100")
    else:
        print("1:100\\n1:200")
elif "--csv" in sys.argv:
    n = int(open(state).read().strip())
    print("/bin/agy1@0x1@0x2@0x3" if n == 1 else "/bin/agy1@0x1@0x2@0x3,/bin/agy2@0x1@0x2@0x3")
`,
    );
    for (const p of [mockYeet, mockSsl, mockGotls]) {
      fs.chmodSync(p, 0o755);
    }

    const supervisor = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/run-yeet-tap.py");
    const proc = spawn("python3", [
      supervisor,
      "--yeet-bin", mockYeet,
      "--install-dir", tmp,
      "--poll-seconds", "0.2",
      "--ssl-discover", mockSsl,
      "--gotls-discover", mockGotls,
      "--main-js", path.join(tmp, "main.js"),
    ]);

    const deadline = Date.now() + 8000;
    while (Date.now() < deadline) {
      if (fs.existsSync(spawnsLog)) {
        const lines = fs.readFileSync(spawnsLog, "utf8").trim().split("\n").filter(Boolean);
        if (lines.length >= 2) break;
      }
      await new Promise((r) => setTimeout(r, 100));
    }

    proc.kill("SIGTERM");
    await new Promise((resolve) => proc.on("exit", resolve));

    const spawns = fs.readFileSync(spawnsLog, "utf8").trim().split("\n").filter(Boolean);
    assert.ok(spawns.length >= 2, `expected hot-attach (>=2 spawns), got ${spawns.length}: ${spawns}`);
    assert.ok(spawns[0].includes("/bin/agy1@0x1@0x2@0x3") && !spawns[0].includes("agy2"), `unexpected first spawn: ${spawns[0]}`);
    assert.ok(spawns[1].includes("--no-loopback"), `expected --no-loopback on companion: ${spawns[1]}`);
    assert.ok(spawns[1].includes("--no-ssl"), `expected --no-ssl on companion: ${spawns[1]}`);
    assert.ok(spawns[1].includes("/bin/agy2@0x1@0x2@0x3") && !spawns[1].includes("agy1"), `expected additive agy2 only on companion: ${spawns[1]}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("resolveTapArgs supports --no-ssl for additive gotls companions", () => {
  const resolved = resolveTapArgs({
    no_ssl: true,
    no_loopback: true,
    gotls: "/bin/agy@0x1@0x2@0x3",
  });
  assert.deepEqual(resolved.binaries, []);
  assert.deepEqual(resolved.loopbackPorts, []);
  assert.equal(resolved.gotlsTargets.length, 1);
  assert.equal(resolved.gotlsTargets[0].binary, "/bin/agy");
});

test("discover-gotls-targets.py discovers running agy.*.old processes via PROC_ROOT", async () => {
  const { execFileSync } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "gotls-old-"));
  try {
    const fakeHome = path.join(tmp, "home");
    const fakeProc = path.join(tmp, "proc");
    const pidDir = path.join(fakeProc, "12345");
    const binDir = path.join(tmp, "bin");
    fs.mkdirSync(fakeHome, { recursive: true });
    fs.mkdirSync(pidDir, { recursive: true });
    fs.mkdirSync(binDir, { recursive: true });

    const oldAgy = path.join(binDir, "agy.1797545617672648033.old");
    fs.writeFileSync(oldAgy, "#!/bin/sh\n");
    fs.chmodSync(oldAgy, 0o755);
    fs.symlinkSync(oldAgy, path.join(pidDir, "exe"));

    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-gotls-targets.py");
    const out = execFileSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    });
    assert.ok(out.includes(oldAgy), `expected ${oldAgy} in output: ${out}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("attachTaps attaches gotlsTargets concurrently before tls taps", async () => {
  const order = [];
  const targets = [1, 2, 3, 4].map((i) => ({
    binary: `/bin/agy-${i}`,
    writeOffset: 1,
    readEnterOffset: 2,
    readRetOffsets: [3],
  }));
  const start = Date.now();
  const res = await attachTaps({
    binaries: ["/lib/libssl.so.3"],
    gotlsTargets: targets,
    taps: [TLS_TAPS[0]],
    attachConcurrency: 4,
    attachGotlsTap: async (_spec, target) => {
      order.push(`gotls-start:${target.binary}`);
      await new Promise((r) => setTimeout(r, 40));
      order.push(`gotls-end:${target.binary}`);
    },
    attachTlsTap: async () => {
      order.push("tls");
    },
  });
  const elapsed = Date.now() - start;
  assert.equal(res.attachedCount, 5);
  assert.ok(elapsed < 130, `expected concurrent gotls attach (<130ms), took ${elapsed}ms`);
  const tlsIdx = order.indexOf("tls");
  assert.ok(tlsIdx > 0);
  for (let i = 0; i < tlsIdx; i++) {
    assert.ok(order[i].startsWith("gotls-"), `expected all gotls before tls, saw ${order[i]}`);
  }
});

test("parseBoringsslSpecs, resolveTapArgs, and attachTaps wire stripped BoringSSL offset targets", async () => {
  const parsed = resolveTapArgs({
    boringssl: "/home/agent/.local/share/claude/versions/2.1.346@0x1c70730@0x1c708e0",
  });
  assert.deepEqual(parsed.boringsslTargets, [
    {
      binary: "/home/agent/.local/share/claude/versions/2.1.346",
      writeOffset: 0x1c70730,
      readOffset: 0x1c708e0,
    },
  ]);
  assert.throws(() => parseBoringsslSpecs("/usr/bin/claude@bad@0x1"), /invalid --boringssl spec/);
  assert.throws(() => parseBoringsslSpecs("/usr/bin/claude@0x1"), /invalid --boringssl spec/);

  const calls = [];
  const res = await attachTaps({
    binaries: [],
    boringsslTargets: parsed.boringsslTargets,
    attachBoringsslTap: async (spec, target, pid) => {
      calls.push({ spec, target, pid });
    },
    onTlsRecord: () => {},
  });
  assert.equal(res.attachedCount, 1);
  assert.deepEqual(res.attached, ["/home/agent/.local/share/claude/versions/2.1.346/boringssl"]);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].spec, CLASSIC_TAP);
  assert.equal(calls[0].target.writeOffset, 0x1c70730);
  assert.equal(calls[0].target.readOffset, 0x1c708e0);
});

test("discover-boringssl-targets.py locates SSL_write and SSL_read (ignoring SSL_peek) in ELF64 x86-64", async () => {
  const { execFileSync } = await import("node:child_process");
  const os = await import("node:os");
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "yeet-tap-bssl-"));
  try {
    const fakeBin = path.join(tmp, "claude-fake");
    const roOff = 0x1000;
    const roVaddr = 0x401000;
    const txtOff = 0x2000;
    const txtVaddr = 0x402000;
    const strVaddr = roVaddr + 0x10;
    const totalSize = 0x102000; // >1 MiB threshold
    const buf = Buffer.alloc(totalSize, 0xcc);

    // Minimal ELF64 x86-64 header with 2 PT_LOAD program headers
    buf.write("\x7fELF", 0, "binary");
    buf[4] = 2; // ELFCLASS64
    buf[5] = 1; // ELFDATA2LSB
    buf.writeUInt16LE(62, 18); // EM_X86_64
    buf.writeBigUInt64LE(64n, 32); // e_phoff
    buf.writeUInt16LE(56, 54); // e_phentsize
    buf.writeUInt16LE(2, 56); // e_phnum

    // PT_LOAD #0: rodata (flags=4)
    buf.writeUInt32LE(1, 64);
    buf.writeUInt32LE(4, 68);
    buf.writeBigUInt64LE(BigInt(roOff), 72);
    buf.writeBigUInt64LE(BigInt(roVaddr), 80);
    buf.writeBigUInt64LE(BigInt(roVaddr), 88);
    buf.writeBigUInt64LE(0x1000n, 96);
    buf.writeBigUInt64LE(0x1000n, 104);

    // PT_LOAD #1: text (flags=5 = RX)
    const ph1 = 64 + 56;
    buf.writeUInt32LE(1, ph1);
    buf.writeUInt32LE(5, ph1 + 4);
    buf.writeBigUInt64LE(BigInt(txtOff), ph1 + 8);
    buf.writeBigUInt64LE(BigInt(txtVaddr), ph1 + 16);
    buf.writeBigUInt64LE(BigInt(txtVaddr), ph1 + 24);
    buf.writeBigUInt64LE(0x1000n, ph1 + 32);
    buf.writeBigUInt64LE(0x1000n, ph1 + 40);

    // Embed BoringSSL source path in rodata
    buf.write("../../vendor/boringssl/ssl/ssl_lib.cc\0", roOff + 0x10, "ascii");

    const emitMovReason = (pos, reason) => {
      buf[pos] = 0xb9; // mov $strVaddr, %ecx
      buf.writeUInt32LE(strVaddr, pos + 1);
      buf[pos + 5] = 0xba; // mov $reason, %edx
      buf.writeUInt32LE(reason, pos + 6);
      return pos + 12;
    };

    // Function 1: SSL_write at txtOff + 0x100
    const writeOff = txtOff + 0x100;
    Buffer.from([0x55, 0x48, 0x89, 0xe5]).copy(buf, writeOff);
    let p = writeOff + 8;
    for (const r of [0x42, 0xe2, 0xd7, 0x6f]) p = emitMovReason(p, r);

    // Function 2: ssl_read_impl at txtOff + 0x300 (reasons 0xe2 + 0xd7)
    const readImplOff = txtOff + 0x300;
    const readImplVaddr = txtVaddr + 0x300;
    Buffer.from([0x55, 0x48, 0x89, 0xe5]).copy(buf, readImplOff);
    p = readImplOff + 8;
    for (const r of [0xe2, 0xd7]) p = emitMovReason(p, r);

    // Function 3: SSL_peek at txtOff + 0x400 (reason 0x42 + calls ssl_read_impl, NO sub/add)
    const peekOff = txtOff + 0x400;
    Buffer.from([0x55, 0x48, 0x89, 0xe5]).copy(buf, peekOff);
    p = emitMovReason(peekOff + 8, 0x42);
    buf[p] = 0xe8;
    buf.writeInt32LE(readImplVaddr - (txtVaddr + (p - txtOff) + 5), p + 1);

    // Function 4: SSL_read at txtOff + 0x500 (reason 0x42 + calls ssl_read_impl + sub/add)
    const readOff = txtOff + 0x500;
    buf.fill(0x90, readOff, readOff + 64);
    Buffer.from([0x55, 0x48, 0x89, 0xe5]).copy(buf, readOff);
    p = emitMovReason(readOff + 8, 0x42);
    buf[p] = 0xe8;
    buf.writeInt32LE(readImplVaddr - (txtVaddr + (p - txtOff) + 5), p + 1);
    buf[p + 8] = 0x48;
    buf[p + 9] = 0x29; // sub r64, r64
    buf[p + 12] = 0x48;
    buf[p + 13] = 0x01; // add r64, r64

    fs.writeFileSync(fakeBin, buf);
    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-boringssl-targets.py");
    const out = execFileSync("python3", [script, fakeBin], {
      env: { ...process.env, XDG_CACHE_HOME: path.join(tmp, "cache") },
      encoding: "utf8",
    }).trim();
    assert.equal(out, `${fs.realpathSync(fakeBin)}@0x${writeOff.toString(16)}@0x${readOff.toString(16)}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("tls_common.h C layout and bucketed reserves (256/1024/4096) pass host-compiled unit test", async () => {
  const { execFileSync } = await import("node:child_process");
  const os = await import("node:os");
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "tb-tls-common-"));
  try {
    const cSrc = path.resolve(__dirname, "tls_common_bucket_test.c");
    const stubsDir = path.resolve(__dirname, "bpf_stubs");
    const bpfDir = path.resolve(__dirname, "../bpf");
    const outBin = path.join(tmp, "tls_common_bucket_test");
    execFileSync("cc", ["-Wall", "-Wextra", "-Werror", "-I", stubsDir, "-I", bpfDir, cSrc, "-o", outBin], {
      encoding: "utf8",
    });
    const out = execFileSync(outBin, [], { encoding: "utf8" }).trim();
    assert.match(out, /all assertions passed/);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("buildGotlsRetAttachments attaches only target.readRetOffsets.length probes (no duplicate slot 0 fan-out)", () => {
  const attachments = buildGotlsRetAttachments(
    GOTLS_TAP,
    { binary: "/usr/local/bin/agy", readRetOffsets: [0x1000, 0x2000] },
    4321,
  );
  assert.equal(attachments.length, 2);
  assert.deepEqual(
    attachments.map((a) => [a.prog, a.opts.offset, a.opts.pid]),
    [
      ["uprobe_gotls_read_ret_0", 0x1000, 4321],
      ["uprobe_gotls_read_ret_1", 0x2000, 4321],
    ],
  );
  assert.throws(
    () =>
      buildGotlsRetAttachments(
        GOTLS_TAP,
        { binary: "/usr/local/bin/agy", readRetOffsets: new Array(GOTLS_TAP.maxRetProbes + 1).fill(0x10) },
      ),
    /ret offsets \(max/,
  );
  const mainSrc = fs.readFileSync(MAIN_JS_PATH, "utf8");
  assert.match(mainSrc, /\bbuildGotlsRetAttachments\b/);
  assert.doesNotMatch(mainSrc, /target\.readRetOffsets\[i\]\s*\?\?\s*target\.readRetOffsets\[0\]/);
});

test("discover-gotls-targets.py enforces *.old exclusion, active-PID preference, content-hash dedup, and max-targets cap", async () => {
  const { spawnSync } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "gotls-bounds-"));
  try {
    const fakeHome = path.join(tmp, "home");
    const fakeProc = path.join(tmp, "proc");
    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-gotls-targets.py");

    const ws1 = path.join(fakeHome, "code", "ws-1");
    const ws2 = path.join(fakeHome, "code", "ws-2");
    const ws3 = path.join(fakeHome, "code", "ws-3");

    const agy1 = path.join(ws1, ".yolo/setups/podman-self/home/local/bin/agy");
    const agy2 = path.join(ws2, ".yolo/setups/podman-self/home/local/bin/agy");
    const agy3 = path.join(ws3, ".yolo/setups/podman-self/home/local/bin/agy");
    const unrefOld = path.join(ws1, ".yolo/setups/podman-self/home/local/bin/agy.12345.old");
    const activeOld = path.join(ws2, ".yolo/setups/podman-self/home/local/bin/agy.99999.old");

    for (const p of [agy1, agy2, unrefOld, activeOld]) {
      fs.mkdirSync(path.dirname(p), { recursive: true });
      fs.writeFileSync(p, "identical-agy-binary-content");
      fs.chmodSync(p, 0o755);
    }
    fs.mkdirSync(path.dirname(agy3), { recursive: true });
    fs.writeFileSync(agy3, "distinct-agy-binary-content");
    fs.chmodSync(agy3, 0o755);
    fs.mkdirSync(fakeProc, { recursive: true });

    // 1. Cold start (no active PIDs): unreferenced *.old excluded, identical ws copies deduped to 1, distinct ws copy kept.
    const coldRes = spawnSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    });
    assert.equal(coldRes.status, 0, coldRes.stderr);
    const coldLines = coldRes.stdout.trim().split("\n").filter(Boolean);
    assert.ok(!coldLines.includes(unrefOld), `unreferenced *.old must be excluded: ${coldLines}`);
    assert.ok(!coldLines.includes(activeOld), `unreferenced *.old must be excluded: ${coldLines}`);
    assert.equal(coldLines.length, 2, `expected 1 deduped identical + 1 distinct workspace binary, got: ${coldLines}`);
    assert.ok(coldLines.includes(agy3));

    // 2. Active PIDs: active /proc/<pid>/exe preferred (including active *.old); unreferenced workspace copies skipped;
    //    distinct active inodes with identical content are both preserved.
    const pid1 = path.join(fakeProc, "101");
    const pid2 = path.join(fakeProc, "102");
    fs.mkdirSync(pid1, { recursive: true });
    fs.mkdirSync(pid2, { recursive: true });
    fs.symlinkSync(agy1, path.join(pid1, "exe"));
    fs.symlinkSync(activeOld, path.join(pid2, "exe"));

    const activeRes = spawnSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    });
    assert.equal(activeRes.status, 0, activeRes.stderr);
    const activeLines = activeRes.stdout.trim().split("\n").filter(Boolean);
    assert.deepEqual(new Set(activeLines), new Set([agy1, activeOld]));
    assert.ok(!activeLines.includes(agy2), "unreferenced ws copy should be skipped when active PIDs exist");
    assert.ok(!activeLines.includes(agy3), "unreferenced ws copy should be skipped when active PIDs exist");
    assert.ok(!activeLines.includes(unrefOld), "unreferenced *.old must stay excluded");

    // 3. Target count bounding with --max-targets and stderr warning.
    const pid3 = path.join(fakeProc, "103");
    fs.mkdirSync(pid3, { recursive: true });
    fs.symlinkSync(agy3, path.join(pid3, "exe"));

    const capRes = spawnSync("python3", [script, "--list-candidates", "--max-targets", "2"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc, PATH: "/usr/bin:/bin" },
      encoding: "utf8",
    });
    assert.equal(capRes.status, 0, capRes.stderr);
    const capLines = capRes.stdout.trim().split("\n").filter(Boolean);
    assert.equal(capLines.length, 2, `expected truncation to 2, got ${capLines.length}`);
    assert.match(capRes.stderr, /truncating 3 candidate targets to max_targets=2/);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("discover-boringssl-targets.py enforces *.old exclusion, active-PID preference, content-hash dedup, and max-targets cap", async () => {
  const { spawnSync } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "bssl-bounds-"));
  try {
    const fakeHome = path.join(tmp, "home");
    const fakeProc = path.join(tmp, "proc");
    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-boringssl-targets.py");

    const vdir1 = path.join(fakeHome, "code", "ws-1", ".yolo/setups/podman-self/home/local/share/claude/versions");
    const vdir2 = path.join(fakeHome, "code", "ws-2", ".yolo/setups/podman-self/home/local/share/claude/versions");
    const vdir3 = path.join(fakeHome, "code", "ws-3", ".yolo/setups/podman-self/home/local/share/claude/versions");
    for (const d of [vdir1, vdir2, vdir3]) fs.mkdirSync(d, { recursive: true });
    fs.mkdirSync(fakeProc, { recursive: true });

    const pad = Buffer.alloc(1_050_000, 0x41);
    const c1 = path.join(vdir1, "2.1.1");
    const c2 = path.join(vdir2, "2.1.1");
    const c3 = path.join(vdir3, "2.1.2");
    const unrefOld = path.join(vdir1, "2.1.0.old");
    const activeOld = path.join(vdir2, "claude.999.old");

    fs.writeFileSync(c1, pad);
    fs.writeFileSync(c2, pad);
    fs.writeFileSync(unrefOld, pad);
    fs.writeFileSync(activeOld, pad);
    const padDistinct = Buffer.alloc(1_050_000, 0x42);
    fs.writeFileSync(c3, padDistinct);

    // 1. Cold start: *.old excluded, identical c1/c2 deduped to 1, distinct c3 kept.
    const coldRes = spawnSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc },
      encoding: "utf8",
    });
    assert.equal(coldRes.status, 0, coldRes.stderr);
    const coldLines = coldRes.stdout.trim().split("\n").filter(Boolean);
    assert.ok(!coldLines.includes(unrefOld), "unreferenced *.old must be excluded");
    assert.ok(!coldLines.includes(activeOld), "unreferenced *.old must be excluded");
    assert.equal(coldLines.length, 2, `expected 2 deduped cold targets, got: ${coldLines}`);
    assert.ok(coldLines.includes(c3));

    // 2. Active PIDs: active /proc/<pid>/exe preferred (including active *.old); unreferenced ws copies skipped.
    const pid1 = path.join(fakeProc, "201");
    const pid2 = path.join(fakeProc, "202");
    fs.mkdirSync(pid1, { recursive: true });
    fs.mkdirSync(pid2, { recursive: true });
    fs.symlinkSync(c1, path.join(pid1, "exe"));
    fs.symlinkSync(activeOld, path.join(pid2, "exe"));

    const activeRes = spawnSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc },
      encoding: "utf8",
    });
    assert.equal(activeRes.status, 0, activeRes.stderr);
    const activeLines = activeRes.stdout.trim().split("\n").filter(Boolean);
    assert.deepEqual(new Set(activeLines), new Set([c1, activeOld]));
    assert.ok(!activeLines.includes(c3), "unreferenced ws copy should be skipped when active PIDs exist");

    // 3. Target count bounding with --max-targets and stderr warning.
    const pid3 = path.join(fakeProc, "203");
    fs.mkdirSync(pid3, { recursive: true });
    fs.symlinkSync(c3, path.join(pid3, "exe"));

    const capRes = spawnSync("python3", [script, "--list-candidates", "--max-targets", "2"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc },
      encoding: "utf8",
    });
    assert.equal(capRes.status, 0, capRes.stderr);
    const capLines = capRes.stdout.trim().split("\n").filter(Boolean);
    assert.equal(capLines.length, 2);
    assert.match(capRes.stderr, /truncating 3 candidate targets to max_targets=2/);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("discover-boringssl-targets.py discovers discovery.json, ~/projects/*, unified-home, and .yolo/home layouts", async () => {
  const { spawnSync } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "bssl-ws-"));
  try {
    const fakeHome = path.join(tmp, "home");
    const fakeProc = path.join(tmp, "proc");
    const regWs = path.join(tmp, "registered-ws");
    const script = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/discover-boringssl-targets.py");

    const discDir = path.join(fakeHome, ".local/state/tokenbadger");
    fs.mkdirSync(discDir, { recursive: true });
    fs.mkdirSync(fakeProc, { recursive: true });

    // 1. Registered workspace via discovery.json using unified-home layout
    const vdirUnified = path.join(regWs, ".yolo/unified-home/.local/share/claude/versions");
    fs.mkdirSync(vdirUnified, { recursive: true });
    const binUnified = path.join(vdirUnified, "2.1.10");
    fs.writeFileSync(binUnified, Buffer.alloc(1_050_000, 0x51));
    fs.writeFileSync(path.join(discDir, "discovery.json"), JSON.stringify({
      Roots: [{ Workspace: regWs }],
      Collections: [],
    }));

    // 2. ~/projects/* using .yolo/home layout
    const vdirProj = path.join(fakeHome, "projects", "demo", ".yolo/home/local/share/claude/versions");
    fs.mkdirSync(vdirProj, { recursive: true });
    const binProj = path.join(vdirProj, "2.1.11");
    fs.writeFileSync(binProj, Buffer.alloc(1_050_000, 0x52));

    const res = spawnSync("python3", [script, "--list-candidates"], {
      env: { ...process.env, DISCOVER_HOME: fakeHome, PROC_ROOT: fakeProc },
      encoding: "utf8",
    });
    assert.equal(res.status, 0, res.stderr);
    const lines = res.stdout.trim().split("\n").filter(Boolean);
    assert.ok(lines.includes(binUnified), `expected unified-home binary in ${lines}`);
    assert.ok(lines.includes(binProj), `expected ~/projects/* .yolo/home binary in ${lines}`);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("run-yeet-tap.py polls --active-only and enforces --max-targets cap without hot-attaching stale targets", async () => {
  const { spawn } = await import("node:child_process");
  const baseDir = process.env.YOLO_DURABLE_DIR || path.dirname(fileURLToPath(import.meta.url));
  const tmp = fs.mkdtempSync(path.join(baseDir, "yeet-cap-"));
  try {
    const mockYeet = path.join(tmp, "mock-yeet.sh");
    const mockSsl = path.join(tmp, "mock-ssl.sh");
    const mockGotls = path.join(tmp, "mock-gotls.py");
    const spawnsLog = path.join(tmp, "spawns.log");
    const pollFlagsLog = path.join(tmp, "poll-flags.log");

    fs.writeFileSync(
      mockYeet,
      `#!/bin/sh
echo "$*" >> ${JSON.stringify(spawnsLog)}
trap 'exit 0' TERM INT
while true; do sleep 0.1; done
`,
    );
    fs.writeFileSync(mockSsl, "#!/bin/sh\necho libssl.so.3\n");
    fs.writeFileSync(
      mockGotls,
      `#!/usr/bin/env python3
import sys
if "--list-inode-paths" in sys.argv:
    with open(${JSON.stringify(pollFlagsLog)}, "a") as fp:
        fp.write(" ".join(sys.argv[1:]) + "\\n")
    if "--active-only" in sys.argv:
        # Simulate 2 new active targets when cap is 2 (already 1 at startup -> only 1 allowed)
        print("1:100\\t/bin/agy1")
        print("1:200\\t/bin/agy2")
        print("1:300\\t/bin/agy3")
    else:
        print("1:100\\t/bin/agy1")
elif "--csv" in sys.argv:
    paths = [a for a in sys.argv[1:] if not a.startswith("-")]
    if paths:
        print(",".join(f"{p}@0x1@0x2@0x3" for p in paths))
    else:
        print("/bin/agy1@0x1@0x2@0x3")
`,
    );
    for (const p of [mockYeet, mockSsl, mockGotls]) {
      fs.chmodSync(p, 0o755);
    }

    const supervisor = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../scripts/run-yeet-tap.py");
    const proc = spawn("python3", [
      supervisor,
      "--yeet-bin", mockYeet,
      "--install-dir", tmp,
      "--poll-seconds", "0.2",
      "--max-targets", "2",
      "--ssl-discover", mockSsl,
      "--gotls-discover", mockGotls,
      "--main-js", path.join(tmp, "main.js"),
    ]);

    let stderr = "";
    proc.stderr.on("data", (chunk) => {
      stderr += chunk.toString("utf8");
    });

    const deadline = Date.now() + 8000;
    while (Date.now() < deadline) {
      if (fs.existsSync(spawnsLog)) {
        const lines = fs.readFileSync(spawnsLog, "utf8").trim().split("\n").filter(Boolean);
        if (lines.length >= 2) break;
      }
      await new Promise((r) => setTimeout(r, 100));
    }

    proc.kill("SIGTERM");
    await new Promise((resolve) => proc.on("exit", resolve));

    const spawns = fs.readFileSync(spawnsLog, "utf8").trim().split("\n").filter(Boolean);
    assert.equal(spawns.length, 2, `expected main + 1 capped companion, got ${spawns.length}: ${spawns}`);
    assert.ok(spawns[1].includes("/bin/agy2@0x1@0x2@0x3") && !spawns[1].includes("agy3"), `expected agy3 truncated by cap: ${spawns[1]}`);

    const pollFlags = fs.readFileSync(pollFlagsLog, "utf8").trim().split("\n").filter(Boolean);
    assert.ok(pollFlags.length >= 2);
    assert.ok(!pollFlags[0].includes("--active-only"), "initial startup scan should not force --active-only");
    assert.ok(pollFlags.slice(1).every((line) => line.includes("--active-only")), `polling must pass --active-only: ${pollFlags}`);
    assert.match(stderr, /truncating 2 new gotls target\(s\) to remaining cap 1 \(max_targets=2\)/);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("validateEventPayload and sliceEventData enforce bucket cap boundaries (1/256/257/1024/1025/4096), views, and zero padding leakage", () => {
  assert.equal(DEFAULT_REORDER_HOLD_MS, 80);

  const buckets = [
    { len: 1, cap: 256 },
    { len: 256, cap: 256 },
    { len: 257, cap: 1024 },
    { len: 1024, cap: 1024 },
    { len: 1025, cap: 4096 },
    { len: 4096, cap: 4096 },
  ];

  for (const { len, cap } of buckets) {
    // Fill bucket with 0xFF padding sentinel; only [0, len) holds valid bytes.
    const raw = new Uint8Array(cap);
    raw.fill(0xff);
    for (let i = 0; i < len; i++) {
      raw[i] = (i * 7 + 3) & 0x7f;
    }
    const sliced = validateEventPayload(raw, len);
    assert.ok(sliced instanceof Uint8Array, `expected Uint8Array for len=${len}`);
    assert.equal(sliced.length, len);
    assert.equal(sliced.byteOffset, 0);
    assert.equal(sliced.byteLength, len);
    for (let i = 0; i < len; i++) {
      assert.equal(sliced[i], (i * 7 + 3) & 0x7f);
    }
    // Mutating the source bucket afterwards must not affect the returned copy.
    raw[0] = 0xfe;
    assert.equal(sliced[0], 3);
  }

  // Typed-array views with non-zero byteOffset into a larger ArrayBuffer.
  const backing = new ArrayBuffer(512);
  const full = new Uint8Array(backing);
  full.fill(0xee);
  const payloadText = new TextEncoder().encode("HELLO_VIEW");
  full.set(payloadText, 64);

  const subU8 = new Uint8Array(backing, 64, 256);
  assert.deepEqual(validateEventPayload(subU8, payloadText.length), payloadText);

  const subI8 = new Int8Array(backing, 64, 256);
  assert.deepEqual(validateEventPayload(subI8, payloadText.length), payloadText);

  const subClamped = new Uint8ClampedArray(backing, 64, 256);
  assert.deepEqual(validateEventPayload(subClamped, payloadText.length), payloadText);

  const subDv = new DataView(backing, 64, 256);
  assert.deepEqual(validateEventPayload(subDv, payloadText.length), payloadText);

  // BigInt length from BTF u32 decoding.
  assert.deepEqual(validateEventPayload(subU8, BigInt(payloadText.length)), payloadText);

  // Malformed lengths and payloads must return null (and empty Uint8Array via sliceEventData).
  const validBuf = new Uint8Array(256);
  const badCases = [
    [validBuf, 0],
    [validBuf, -1],
    [validBuf, 12.5],
    [validBuf, Number.NaN],
    [validBuf, Number.POSITIVE_INFINITY],
    [validBuf, Number.NEGATIVE_INFINITY],
    [validBuf, 257], // short buffer (data.length < len)
    [new Uint8Array(8192), 4097], // oversized (> MAX_TLS_CHUNK_SIZE)
    [validBuf, "10"],
    [validBuf, null],
    [validBuf, undefined],
    [null, 10],
    [undefined, 10],
    ["not-bytes", 4],
    [{}, 4],
    [new Uint8Array(0), 1],
  ];
  for (const [data, len] of badCases) {
    assert.equal(validateEventPayload(data, len), null, `expected null for len=${String(len)}`);
    assert.equal(sliceEventData(data, len).length, 0);
  }
});

test("bridge rejects malformed/short records without corrupting valid accounting and strips bucket padding", () => {
  const parser = new LlmTapParser();
  const lines = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), {
    nowFn: () => 1_750_000_000_000,
    reorderHoldMs: 0,
  });

  const enc = new TextEncoder();
  const reqBytes = enc.encode(
    "POST /provider/github-copilot/chat/completions HTTP/1.1\r\n" +
      "Host: 127.0.0.1:8216\r\n" +
      "Content-Type: application/json\r\n\r\n" +
      '{"model":"claude-sonnet-4.6"}',
  );
  // Place request in a 256-byte bucket padded with hostile sentinel text.
  const reqBucket = new Uint8Array(256);
  reqBucket.set(enc.encode("PADDING_LEAK_CANARY_".repeat(12)).subarray(0, 256));
  reqBucket.set(reqBytes, 0);

  const respBody = JSON.stringify({
    id: "chatcmpl_bucket_1",
    model: "claude-sonnet-4.6",
    usage: { prompt_tokens: 333, completion_tokens: 77 },
  });
  const respBytes = enc.encode(
    "HTTP/1.1 200 OK\r\n" +
      "Content-Type: application/json\r\n" +
      "x-request-id: req_bucket_77\r\n" +
      `Content-Length: ${respBody.length}\r\n\r\n` +
      respBody,
  );
  // Place response in a 1024-byte bucket padded with garbage JSON that would corrupt parsing if leaked.
  const respBucket = new Uint8Array(1024);
  respBucket.set(enc.encode('{"usage":{"prompt_tokens":999999}}'.repeat(30)).subarray(0, 1024));
  respBucket.set(respBytes, 0);

  // Inject malformed records before, between, and after valid records on the same connection.
  const malformed = [
    { dir: 0, len: 0, data: reqBucket },
    { dir: 0, len: -5, data: reqBucket },
    { dir: 1, len: Number.NaN, data: respBucket },
    { dir: 1, len: 12.5, data: respBucket },
    { dir: 1, len: 500, data: new Uint8Array(256) }, // short
    { dir: 1, len: 4097, data: new Uint8Array(4097) }, // oversized
    { dir: 1, len: 16, data: null },
    { dir: 1, len: 16, data: undefined },
  ];

  const baseEv = {
    truncated: 0,
    pid: 1001,
    ppid: 1,
    conn_id: 0xabcd0001n,
    comm: "pi\0",
  };

  for (let i = 0; i < 4; i++) {
    bridge.onTlsRecord({ tls_data_event: { ...baseEv, ts_ns: BigInt(1_000_000_000 + i), ...malformed[i] } });
  }
  bridge.onTlsRecord({
    tls_data_event: { ...baseEv, dir: 0, len: reqBytes.length, ts_ns: 2_000_000_000n, data: reqBucket },
  });
  for (let i = 4; i < malformed.length; i++) {
    bridge.onTlsRecord({ tls_data_event: { ...baseEv, ts_ns: BigInt(2_500_000_000 + i), ...malformed[i] } });
  }
  bridge.onTlsRecord({
    tls_data_event: { ...baseEv, dir: 1, len: respBytes.length, ts_ns: 3_000_000_000n, data: respBucket },
  });

  assert.equal(lines.length, 1);
  assert.ok(!lines[0].includes("PADDING_LEAK_CANARY"));
  const rec = JSON.parse(lines[0]);
  assert.equal(rec.provider, "github-copilot");
  assert.equal(rec.model, "claude-sonnet-4.6");
  assert.equal(rec.request_id, "req_bucket_77");
  assert.equal(rec.input_tokens, 333);
  assert.equal(rec.output_tokens, 77);
});

test("BPF connection and call-tracking maps use BPF_MAP_TYPE_LRU_HASH", () => {
  const bpfDir = path.resolve(__dirname, "../bpf");
  const tlsCommon = fs.readFileSync(path.join(bpfDir, "tls_common.h"), "utf8");
  const tlsGotls = fs.readFileSync(path.join(bpfDir, "tls_gotls.bpf.c"), "utf8");
  const loopbackTap = fs.readFileSync(path.join(bpfDir, "loopback_tap.bpf.c"), "utf8");

  const assertLruMap = (src, mapName) => {
    const re = new RegExp(`struct\\s*\\{[^}]*__uint\\(type,\\s*BPF_MAP_TYPE_LRU_HASH\\)[^}]*\\}\\s*${mapName}\\s+SEC\\("\\.maps"\\)`);
    assert.match(src, re, `${mapName} must use BPF_MAP_TYPE_LRU_HASH`);
  };

  assertLruMap(tlsCommon, "active_reads");
  assertLruMap(tlsCommon, "active_writes");
  assertLruMap(tlsCommon, "conn_req_state");
  assertLruMap(tlsGotls, "gotls_active_calls");
  assertLruMap(loopbackTap, "active_tcp_reads");
});

test("loopback_tap.bpf.c multi-segment ITER_IOVEC tcp_recvmsg bounds each emit_tls_chunks call to segment length", async () => {
  const { execFileSync } = await import("node:child_process");
  const os = await import("node:os");
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "tb-loopback-recvmsg-"));
  try {
    const cSrc = path.resolve(__dirname, "loopback_recvmsg_test.c");
    const stubsDir = path.resolve(__dirname, "bpf_stubs");
    const bpfDir = path.resolve(__dirname, "../bpf");
    const outBin = path.join(tmp, "loopback_recvmsg_test");
    execFileSync(
      "cc",
      ["-Wall", "-Wextra", "-Werror", "-Wno-unknown-pragmas", "-I", stubsDir, "-I", bpfDir, cSrc, "-o", outBin],
      { encoding: "utf8" },
    );
    const out = execFileSync(outBin, [], { encoding: "utf8" }).trim();
    assert.match(out, /all assertions passed/);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("buildGotlsRetAttachments attaches only target.readRetOffsets.length probes (no duplicate slot 0 fan-out)", () => {
  const attachments = buildGotlsRetAttachments(
    GOTLS_TAP,
    { binary: "/usr/local/bin/agy", readRetOffsets: [0x1000, 0x2000] },
    4321,
  );
  assert.equal(attachments.length, 2);
  assert.deepEqual(
    attachments.map((a) => [a.prog, a.opts.offset, a.opts.pid]),
    [
      ["uprobe_gotls_read_ret_0", 0x1000, 4321],
      ["uprobe_gotls_read_ret_1", 0x2000, 4321],
    ],
  );
  assert.throws(
    () =>
      buildGotlsRetAttachments(
        GOTLS_TAP,
        { binary: "/usr/local/bin/agy", readRetOffsets: new Array(GOTLS_TAP.maxRetProbes + 1).fill(0x10) },
      ),
    /ret offsets \(max/,
  );
  const mainSrc = fs.readFileSync(MAIN_JS_PATH, "utf8");
  assert.match(mainSrc, /\bbuildGotlsRetAttachments\b/);
  assert.doesNotMatch(mainSrc, /target\.readRetOffsets\[i\]\s*\?\?\s*target\.readRetOffsets\[0\]/);
});
