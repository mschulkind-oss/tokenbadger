import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { LlmTapParser } from "../src/llm_parser.js";
import {
  EVENT_PROC_EXEC,
  EVENT_PROC_EXIT,
  EVENT_PROC_FORK,
  cleanCString,
  createTapBridge,
  resolveTapArgs,
  sliceEventData,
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
  assert.match(src, /from\s+["']yeet:bpf["']/);
  assert.match(src, /\bnew BpfObject\b/);
  assert.match(src, /\bnew RingBuf\b/);
  assert.match(src, /\.subscribe\(/);
  assert.match(src, /kind:\s*["']uprobe["']/);

  const bridgeSrc = fs.readFileSync(BRIDGE_JS_PATH, "utf8");
  assert.doesNotMatch(bridgeSrc, /from\s+["']yeet:/);
});

test("resolveTapArgs parses defaults, repeatable/csv --binary, --pid, and --agents", () => {
  assert.deepEqual(resolveTapArgs({}), {
    binaries: ["libssl.so.4", "libssl.so.3", "libssl.so.1.1"],
    pid: undefined,
    extraAgents: [],
    loopbackPorts: [8216],
  });

  assert.deepEqual(
    resolveTapArgs({
      binary: ["/usr/lib/libssl.so.3", "/usr/bin/node,libssl.so.1.1"],
      pid: "4242",
      agents: "MyAgent,other",
      loopback_port: "8216,9000",
    }),
    {
      binaries: ["/usr/lib/libssl.so.3", "/usr/bin/node", "libssl.so.1.1"],
      pid: 4242,
      extraAgents: ["myagent", "other"],
      loopbackPorts: [8216, 9000],
    },
  );

  assert.deepEqual(resolveTapArgs({ no_loopback: true }).loopbackPorts, []);
  assert.throws(() => resolveTapArgs({ pid: "not-a-pid" }), /invalid --pid/);
  assert.throws(() => resolveTapArgs({ loopback_port: "99999" }), /invalid --loopback-port/);
});

test("bridge captures github-copilot plaintext loopback bridge traffic with agent attribution", () => {
  const parser = new LlmTapParser();
  const lines = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), () => 1_750_000_000_000);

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

test("bridge decodes BTF BigInt/Uint8Array records, tracks proc tree, and emits allowlisted JSONL", () => {
  const parser = new LlmTapParser();
  const lines = [];
  const bridge = createTapBridge(parser, (line) => lines.push(line), () => 1_750_000_000_000);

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
