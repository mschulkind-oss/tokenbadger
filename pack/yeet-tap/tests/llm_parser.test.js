import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  ALLOWLIST_KEYS,
  LlmTapParser,
  parseAgentsList,
} from "../src/llm_parser.js";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const PARSER_PATH = path.resolve(__dirname, "../src/llm_parser.js");
const AGENTS_PATH = path.resolve(__dirname, "../src/agents.txt");

const FORBIDDEN_KEYS = new Set([
  "authorization",
  "x-api-key",
  "api_key",
  "apikey",
  "cookie",
  "set-cookie",
  "headers",
  "prompt",
  "messages",
  "body",
  "request_body",
  "response_body",
  "completion",
  "content",
  "text",
  "input_text",
  "output_text",
]);

function encodeChunked(chunks) {
  let out = "";
  for (const c of chunks) {
    out += `${c.length.toString(16)}\r\n${c}\r\n`;
  }
  out += "0\r\n\r\n";
  return out;
}

function assertAllowlistOnly(record) {
  const keys = Object.keys(record);
  const allow = new Set(ALLOWLIST_KEYS);
  for (const k of keys) {
    assert.ok(allow.has(k), `unexpected non-allowlisted key: ${k}`);
    assert.ok(!FORBIDDEN_KEYS.has(k.toLowerCase()), `forbidden key emitted: ${k}`);
  }
  assert.equal(record.schema_version, 1);
}

test("llm_parser.js is a pure ES module with zero yeet:* imports", () => {
  const src = fs.readFileSync(PARSER_PATH, "utf8");
  assert.doesNotMatch(src, /from\s+["']yeet:/);
  assert.doesNotMatch(src, /import\s+["']yeet:/);
});

test("anthropic SSE streaming extracts usage, cache tokens, request_id, and TTFT", () => {
  const agents = parseAgentsList(fs.readFileSync(AGENTS_PATH, "utf8"));
  const parser = new LlmTapParser({ agents });
  parser.onProcessExec({ pid: 100, ppid: 1, comm: "claude" });
  parser.onProcessFork({ pid: 101, ppid: 100, comm: "claude" });
  parser.onProcessExec({ pid: 101, ppid: 100, comm: "node" });

  const t0 = 1_765_000_000_000;
  const reqBody = JSON.stringify({ model: "claude-sonnet-4-5", messages: [{ role: "user", content: "hi" }] });
  const reqRaw =
    `POST /v1/messages?beta=true HTTP/1.1\r\n` +
    `Host: api.anthropic.com\r\n` +
    `x-api-key: sk-ant-secret\r\n` +
    `Content-Length: ${reqBody.length}\r\n\r\n` +
    reqBody;

  assert.equal(parser.onTlsData({ dir: "write", pid: 101, connId: 1, data: reqRaw, tsMs: t0, cwd: "/repo" }).length, 0);

  const respHeaders =
    `HTTP/1.1 200 OK\r\n` +
    `Content-Type: text/event-stream\r\n` +
    `Transfer-Encoding: chunked\r\n` +
    `request-id: req_ant_123\r\n\r\n`;

  assert.equal(parser.onTlsData({ dir: "read", pid: 101, connId: 1, data: respHeaders, tsMs: t0 + 50 }).length, 0);

  const sse1 =
    `event: message_start\n` +
    `data: ${JSON.stringify({
      type: "message_start",
      message: {
        model: "claude-sonnet-4-5",
        usage: { input_tokens: 120, cache_read_input_tokens: 500, cache_creation_input_tokens: 64 },
      },
    })}\n\n`;
  const sse2 =
    `event: message_delta\n` +
    `data: ${JSON.stringify({
      type: "message_delta",
      usage: { output_tokens: 42 },
    })}\n\n` +
    `event: message_stop\ndata: {"type":"message_stop"}\n\n`;

  const chunked1 = `${sse1.length.toString(16)}\r\n${sse1}\r\n`;
  assert.equal(parser.onTlsData({ dir: "read", pid: 101, connId: 1, data: chunked1, tsMs: t0 + 180 }).length, 0);

  const chunked2 = `${sse2.length.toString(16)}\r\n${sse2}\r\n0\r\n\r\n`;
  const emitted = parser.onTlsData({ dir: "read", pid: 101, connId: 1, data: chunked2, tsMs: t0 + 420 });

  assert.equal(emitted.length, 1);
  const rec = emitted[0];
  assertAllowlistOnly(rec);
  assert.equal(rec.provider, "anthropic");
  assert.equal(rec.model, "claude-sonnet-4-5");
  assert.equal(rec.request_id, "req_ant_123");
  assert.equal(rec.input_tokens, 120);
  assert.equal(rec.output_tokens, 42);
  assert.equal(rec.cache_read_tokens, 500);
  assert.equal(rec.cache_write_tokens, 64);
  assert.equal(rec.reasoning_tokens, 0);
  assert.equal(rec.ttft_ms, 180);
  assert.equal(rec.duration_ms, 420);
  assert.equal(rec.http_status, 200);
  assert.equal(rec.host, "api.anthropic.com");
  assert.equal(rec.path, "/v1/messages");
  assert.equal(rec.agent, "claude");
  assert.equal(rec.comm, "node");
  assert.equal(rec.cwd, "/repo");
  assert.equal(rec.truncated, false);
});

test("openai non-streaming and responses SSE extract cached and reasoning tokens", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_100_000;

  // Non-streaming /v1/chat/completions
  const reqRaw = `POST /v1/chat/completions HTTP/1.1\r\nHost: api.openai.com:443\r\nContent-Length: 2\r\n\r\n{}`;
  parser.onTlsData({ dir: 0, pid: 200, connId: 2, data: reqRaw, tsMs: t0, comm: "codex" });

  const body = JSON.stringify({
    model: "o3-mini",
    usage: {
      prompt_tokens: 210,
      completion_tokens: 95,
      prompt_tokens_details: { cached_tokens: 80 },
      completion_tokens_details: { reasoning_tokens: 60 },
    },
  });
  const respRaw =
    `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nx-request-id: req_oai_1\r\nContent-Length: ${body.length}\r\n\r\n${body}`;

  const out1 = parser.onTlsData({ dir: 1, pid: 200, connId: 2, data: respRaw, tsMs: t0 + 300 });
  assert.equal(out1.length, 1);
  assertAllowlistOnly(out1[0]);
  assert.equal(out1[0].provider, "openai");
  assert.equal(out1[0].model, "o3-mini");
  assert.equal(out1[0].input_tokens, 210);
  assert.equal(out1[0].output_tokens, 95);
  assert.equal(out1[0].cache_read_tokens, 80);
  assert.equal(out1[0].reasoning_tokens, 60);
  assert.equal(out1[0].ttft_ms, null);
  assert.equal(out1[0].duration_ms, 300);
  assert.equal(out1[0].host, "api.openai.com");
  assert.equal(out1[0].agent, "codex");

  // Streaming /v1/responses on same keep-alive connection
  const req2 = `POST /v1/responses HTTP/1.1\r\nHost: api.openai.com\r\nContent-Length: 2\r\n\r\n{}`;
  parser.onTlsData({ dir: 0, pid: 200, connId: 2, data: req2, tsMs: t0 + 1000 });
  const sseBody =
    `data: {"type":"response.output_text.delta","delta":"ok"}\n\n` +
    `data: ${JSON.stringify({
      type: "response.completed",
      response: {
        model: "gpt-5",
        usage: {
          input_tokens: 50,
          output_tokens: 25,
          input_tokens_details: { cached_tokens: 10 },
          output_tokens_details: { reasoning_tokens: 5 },
        },
      },
    })}\n\n`;
  const resp2 =
    `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\nx-request-id: req_oai_2\r\n\r\n` +
    encodeChunked([sseBody]);
  const out2 = parser.onTlsData({ dir: 1, pid: 200, connId: 2, data: resp2, tsMs: t0 + 1250 });
  assert.equal(out2.length, 1);
  assertAllowlistOnly(out2[0]);
  assert.equal(out2[0].model, "gpt-5");
  assert.equal(out2[0].ttft_ms, 250);
  assert.equal(out2[0].reasoning_tokens, 5);
});

test("all remaining 5 providers (bedrock, gemini, openrouter, deepseek, metamuse) parse accurately", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_200_000;

  const cases = [
    {
      name: "bedrock",
      host: "bedrock-runtime.us-east-1.amazonaws.com",
      path: "/model/anthropic.claude-3-7-sonnet-20250219-v1%3A0/converse",
      reqIdHeader: "x-amzn-requestid: amzn-req-1",
      body: {
        usage: { inputTokens: 300, outputTokens: 110, cacheReadInputTokens: 40, cacheWriteInputTokens: 20 },
      },
      expect: {
        provider: "bedrock",
        model: "anthropic.claude-3-7-sonnet-20250219-v1:0",
        request_id: "amzn-req-1",
        input_tokens: 300,
        output_tokens: 110,
        cache_read_tokens: 40,
        cache_write_tokens: 20,
      },
    },
    {
      name: "gemini",
      host: "generativelanguage.googleapis.com",
      path: "/v1beta/models/gemini-2.5-pro:generateContent?key=AIzaCANARY",
      reqIdHeader: "x-goog-request-id: goog-req-1",
      body: {
        usageMetadata: {
          promptTokenCount: 400,
          candidatesTokenCount: 150,
          cachedContentTokenCount: 100,
          thoughtsTokenCount: 75,
        },
      },
      expect: {
        provider: "gemini",
        model: "gemini-2.5-pro",
        request_id: "goog-req-1",
        input_tokens: 400,
        output_tokens: 150,
        cache_read_tokens: 100,
        reasoning_tokens: 75,
      },
    },
    {
      name: "openrouter",
      host: "openrouter.ai",
      path: "/api/v1/chat/completions",
      reqIdHeader: "x-openrouter-request-id: or-req-1",
      body: {
        model: "anthropic/claude-sonnet-4",
        usage: { prompt_tokens: 90, completion_tokens: 30, completion_tokens_details: { reasoning_tokens: 12 } },
      },
      expect: {
        provider: "openrouter",
        model: "anthropic/claude-sonnet-4",
        request_id: "or-req-1",
        input_tokens: 90,
        output_tokens: 30,
        reasoning_tokens: 12,
      },
    },
    {
      name: "deepseek",
      host: "api.deepseek.com",
      path: "/v1/chat/completions",
      reqIdHeader: "x-request-id: ds-req-1",
      body: {
        model: "deepseek-reasoner",
        usage: {
          prompt_tokens: 140,
          completion_tokens: 88,
          prompt_cache_hit_tokens: 64,
          completion_tokens_details: { reasoning_tokens: 55 },
        },
      },
      expect: {
        provider: "deepseek",
        model: "deepseek-reasoner",
        request_id: "ds-req-1",
        input_tokens: 140,
        output_tokens: 88,
        cache_read_tokens: 64,
        reasoning_tokens: 55,
      },
    },
    {
      name: "metamuse",
      host: "api.metamuse.ai",
      path: "/v1/chat/completions",
      reqIdHeader: "x-request-id: mm-req-1",
      body: {
        model: "muse-1",
        usage: { prompt_tokens: 70, completion_tokens: 25 },
      },
      expect: {
        provider: "metamuse",
        model: "muse-1",
        request_id: "mm-req-1",
        input_tokens: 70,
        output_tokens: 25,
      },
    },
  ];

  cases.forEach((tc, idx) => {
    const connId = 10 + idx;
    const req = `POST ${tc.path} HTTP/1.1\r\nHost: ${tc.host}\r\nContent-Length: 2\r\n\r\n{}`;
    parser.onTlsData({ dir: "write", pid: 300 + idx, connId, data: req, tsMs: t0 });

    const bodyStr = JSON.stringify(tc.body);
    const resp =
      `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${tc.reqIdHeader}\r\nContent-Length: ${bodyStr.length}\r\n\r\n${bodyStr}`;
    const out = parser.onTlsData({ dir: "read", pid: 300 + idx, connId, data: resp, tsMs: t0 + 100 });
    assert.equal(out.length, 1, `${tc.name} should emit 1 record`);
    assertAllowlistOnly(out[0]);
    for (const [k, v] of Object.entries(tc.expect)) {
      assert.equal(out[0][k], v, `${tc.name}.${k}`);
    }
    assert.ok(!out[0].path.includes("?"), `${tc.name} path must strip query string`);
  });
});

test("partial frames split across arbitrary byte slices reassemble cleanly", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_300_000;

  const req = `POST /v1/chat/completions HTTP/1.1\r\nHost: api.openai.com\r\nContent-Length: 2\r\n\r\n{}`;
  for (let i = 0; i < req.length; i += 7) {
    parser.onTlsData({ dir: 0, pid: 400, connId: 99, data: req.slice(i, i + 7), tsMs: t0 });
  }

  const sse =
    `data: {"choices":[{"delta":{"content":"hel"}}]}\n\n` +
    `data: {"model":"gpt-4o","usage":{"prompt_tokens":15,"completion_tokens":8}}\n\n` +
    `data: [DONE]\n\n`;
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n` +
    encodeChunked([sse.slice(0, 25), sse.slice(25, 70), sse.slice(70)]);

  const emitted = [];
  for (let i = 0; i < resp.length; i += 11) {
    emitted.push(
      ...parser.onTlsData({
        dir: 1,
        pid: 400,
        connId: 99,
        data: resp.slice(i, i + 11),
        tsMs: t0 + 50 + i,
      })
    );
  }

  assert.equal(emitted.length, 1);
  assertAllowlistOnly(emitted[0]);
  assert.equal(emitted[0].provider, "openai");
  assert.equal(emitted[0].model, "gpt-4o");
  assert.equal(emitted[0].input_tokens, 15);
  assert.equal(emitted[0].output_tokens, 8);
});

test("truncation flagging from BPF event and from 256 KiB cap", () => {
  const parser = new LlmTapParser({ maxConnBufferBytes: 1024 });
  const t0 = 1_765_000_400_000;

  // 1. BPF truncated flag
  parser.onTlsData({
    dir: 0,
    pid: 500,
    connId: 1,
    data: `POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 2\r\n\r\n{}`,
    tsMs: t0,
    truncated: true,
  });
  const sse = `data: {"type":"message_start","message":{"model":"claude-haiku-4-5","usage":{"input_tokens":10,"output_tokens":5}}}\n\ndata: [DONE]\n\n`;
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 500,
    connId: 1,
    data: `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n${encodeChunked([sse])}`,
    tsMs: t0 + 20,
  });
  assert.equal(out1.length, 1);
  assert.equal(out1[0].truncated, true);

  // 2. SSE line exceeding maxConnBufferBytes sets truncated: true while retaining tail usage frame
  parser.onTlsData({
    dir: 0,
    pid: 501,
    connId: 2,
    data: `POST /v1/chat/completions HTTP/1.1\r\nHost: api.openai.com\r\nContent-Length: 2\r\n\r\n{}`,
    tsMs: t0,
  });
  const giantDelta = `data: {"choices":[{"delta":{"content":"${"x".repeat(2000)}"}}]}\n\n`;
  const tailUsage = `data: {"model":"gpt-4o","usage":{"prompt_tokens":12,"completion_tokens":34}}\n\ndata: [DONE]\n\n`;
  const out2 = parser.onTlsData({
    dir: 1,
    pid: 501,
    connId: 2,
    data:
      `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n` +
      encodeChunked([giantDelta.slice(0, 1500), giantDelta.slice(1500) + tailUsage]),
    tsMs: t0 + 30,
  });
  assert.equal(out2.length, 1);
  assertAllowlistOnly(out2[0]);
  assert.equal(out2[0].truncated, true);
  assert.equal(out2[0].model, "gpt-4o");
  assert.equal(out2[0].input_tokens, 12);
  assert.equal(out2[0].output_tokens, 34);
});

test("secret-canary non-leakage: auth headers, cookies, prompts, and completions never appear in JSONL", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_500_000;

  const canaries = [
    "sk-ant-CANARY-API-KEY-999",
    "Bearer CANARY_BEARER_SECRET",
    "session=CANARY_COOKIE_VALUE",
    "PROMPT_CANARY_DO_NOT_LEAK",
    "COMPLETION_CANARY_DO_NOT_LEAK",
  ];

  const reqBody = JSON.stringify({
    model: "claude-sonnet-4-5",
    messages: [{ role: "user", content: canaries[3] }],
  });
  const reqRaw =
    `POST /v1/messages HTTP/1.1\r\n` +
    `Host: api.anthropic.com\r\n` +
    `Authorization: ${canaries[1]}\r\n` +
    `x-api-key: ${canaries[0]}\r\n` +
    `Cookie: ${canaries[2]}\r\n` +
    `Content-Length: ${reqBody.length}\r\n\r\n` +
    reqBody;

  parser.onTlsData({ dir: 0, pid: 600, connId: 7, data: reqRaw, tsMs: t0 });

  const respBody = JSON.stringify({
    model: "claude-sonnet-4-5",
    content: [{ type: "text", text: canaries[4] }],
    usage: { input_tokens: 33, output_tokens: 17 },
  });
  const respRaw =
    `HTTP/1.1 200 OK\r\n` +
    `Content-Type: application/json\r\n` +
    `Set-Cookie: ${canaries[2]}\r\n` +
    `request-id: req_safe_1\r\n` +
    `Content-Length: ${respBody.length}\r\n\r\n` +
    respBody;

  const emitted = parser.onTlsData({ dir: 1, pid: 600, connId: 7, data: respRaw, tsMs: t0 + 100 });
  assert.equal(emitted.length, 1);
  assertAllowlistOnly(emitted[0]);

  const jsonl = JSON.stringify(emitted[0]);
  for (const canary of canaries) {
    assert.ok(!jsonl.includes(canary), `canary leaked into JSONL: ${canary}`);
  }
});

test("empty 200 OK control frames are skipped and idle connections are evicted", () => {
  const parser = new LlmTapParser({ idleEvictMs: 1000 });
  const t0 = 1_765_000_600_000;

  parser.onTlsData({
    dir: 0,
    pid: 700,
    connId: 1,
    data: `GET /v1/models HTTP/1.1\r\nHost: api.openai.com\r\n\r\n`,
    tsMs: t0,
  });
  const out = parser.onTlsData({
    dir: 1,
    pid: 700,
    connId: 1,
    data: `HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}`,
    tsMs: t0 + 10,
  });
  assert.equal(out.length, 0);

  // Open another connection, then advance time past idleEvictMs
  parser.onTlsData({
    dir: 0,
    pid: 701,
    connId: 2,
    data: `POST /v1/messages HTTP/1.1\r\nHost: api.anthropic.com\r\n`,
    tsMs: t0 + 100,
  });
  assert.equal(parser.evictIdle(t0 + 2000), 2);
});

test("truncated 300 KiB request body preserves provider/host/path/timing and resyncs keep-alive", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_500_000;

  // Request 1 declares Content-Length: 300000, but BPF caps the write at 32 KiB (truncated: true).
  const req1Hdr =
    "POST /provider/github-copilot/chat/completions HTTP/1.1\r\n" +
    "Host: 127.0.0.1:8216\r\n" +
    "Content-Length: 300000\r\n\r\n" +
    "x".repeat(4096);
  parser.onTlsData({
    dir: 0,
    truncated: true,
    pid: 800,
    connId: 55,
    comm: "pi",
    data: req1Hdr,
    tsMs: t0,
  });

  const resp1Body = JSON.stringify({
    id: "chatcmpl_trunc_1",
    model: "gemini-4-neon",
    usage: { prompt_tokens: 95000, completion_tokens: 320 },
  });
  const resp1 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: application/json\r\n" +
    "x-request-id: copilot_trunc_1\r\n" +
    `Content-Length: ${resp1Body.length}\r\n\r\n` +
    resp1Body;
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 800,
    connId: 55,
    comm: "pi",
    data: resp1,
    tsMs: t0 + 420,
  });

  assert.equal(out1.length, 1);
  assert.equal(out1[0].provider, "github-copilot");
  assert.equal(out1[0].host, "127.0.0.1");
  assert.equal(out1[0].path, "/provider/github-copilot/chat/completions");
  assert.equal(out1[0].duration_ms, 420);
  assert.equal(out1[0].agent, "pi");

  // Request 2 on the SAME keep-alive connection must resync cleanly out of req1's truncated body.
  const req2 =
    "POST /provider/github-copilot/chat/completions HTTP/1.1\r\n" +
    "Host: 127.0.0.1:8216\r\n" +
    "Content-Length: 100000\r\n\r\n" +
    "y".repeat(2048);
  parser.onTlsData({
    dir: 0,
    truncated: true,
    pid: 800,
    connId: 55,
    comm: "pi",
    data: req2,
    tsMs: t0 + 1000,
  });

  const resp2Body = JSON.stringify({
    id: "chatcmpl_trunc_2",
    model: "gemini-4-hydrogen",
    usage: { prompt_tokens: 12000, completion_tokens: 90 },
  });
  const resp2 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: application/json\r\n" +
    "x-request-id: copilot_trunc_2\r\n" +
    `Content-Length: ${resp2Body.length}\r\n\r\n` +
    resp2Body;
  const out2 = parser.onTlsData({
    dir: 1,
    pid: 800,
    connId: 55,
    comm: "pi",
    data: resp2,
    tsMs: t0 + 1310,
  });

  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "github-copilot");
  assert.equal(out2[0].host, "127.0.0.1");
  assert.equal(out2[0].path, "/provider/github-copilot/chat/completions");
  assert.equal(out2[0].duration_ms, 310);
  assert.equal(out2[0].agent, "pi");
});

test("resolveProcess prefers live group-leader comm over stale exec-time comm (node -> pi)", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_600_000;

  // Process initially execs as "node", then renames itself via process.title to "pi".
  parser.onProcessExec({ pid: 900, ppid: 50, comm: "node" });

  const req =
    "POST /provider/github-copilot/chat/completions HTTP/1.1\r\n" +
    "Host: 127.0.0.1:8216\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 900, ppid: 50, comm: "pi", connId: 77, data: req, tsMs: t0 });

  const body = JSON.stringify({
    id: "chatcmpl_rename_1",
    model: "gemini-4-neon",
    usage: { prompt_tokens: 100, completion_tokens: 20 },
  });
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${body.length}\r\n\r\n${body}`;
  const out = parser.onTlsData({ dir: 1, pid: 900, ppid: 50, comm: "pi", connId: 77, data: resp, tsMs: t0 + 90 });

  assert.equal(out.length, 1);
  assert.equal(out[0].comm, "pi");
  assert.equal(out[0].agent, "pi");

  // Child forked after rename inherits refreshed parent comm "pi".
  parser.onProcessFork({ pid: 901, ppid: 900, comm: "curl" });
  assert.equal(parser.resolveProcess(901, 900, "curl").agent, "pi");

  // Parent started BEFORE tap attach (never seen in proc_tree): its first TLS event
  // seeds proc_tree so short-lived child "MainThread" inherits agent "pi".
  assert.equal(parser.resolveProcess(1348550, 1, "pi").agent, "pi");
  assert.equal(parser.resolveProcess(1348999, 1348550, "MainThread").agent, "pi");
});
