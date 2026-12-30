import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  ALLOWLIST_KEYS,
  DEFAULT_AGENTS,
  LlmTapParser,
  detectProvider,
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

test("DEFAULT_AGENTS matches src/agents.txt", () => {
  const fromFile = parseAgentsList(fs.readFileSync(AGENTS_PATH, "utf8"));
  assert.deepEqual([...fromFile], [...DEFAULT_AGENTS]);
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

const OR_HOST = "openrouter.ai";
const OR_PATH = "/api/v1/chat/completions";
const OR_GEN_ID = "gen-1765000000-AbCdEf0123456789GhIjKlMnOpQrSt";
const OR_GEN_ID_2 = "gen-1765000100-ZyXwVu9876543210TsRqPoNmLkJiHg";
const OR_GEN_ID_3 = "gen-1765000200-MnOpQrStUvWxYz0123456789AbCdEf";
const OR_HISTORICAL_ULID = "gen_01M32Q1FWH86W71VR8YDEKDCRX";

function orReq(path = OR_PATH) {
  return `POST ${path} HTTP/1.1\r\nHost: ${OR_HOST}\r\nContent-Length: 2\r\n\r\n{}`;
}

function jsonBody(obj) {
  const str = JSON.stringify(obj);
  return `Content-Length: ${Buffer.byteLength(str)}\r\n\r\n${str}`;
}

function sseChunked(frames, extraHeaders = "") {
  const sse = frames
    .map((f) => `data: ${typeof f === "string" ? f : JSON.stringify(f)}\n\n`)
    .join("");
  return (
    `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n` +
    `${extraHeaders}\r\n${encodeChunked([sse])}`
  );
}

test("OpenRouter HTTP/1.1 SSE body generation ID is captured without request-id headers", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_700_000;
  parser.onTlsData({ dir: 0, pid: 1000, connId: 1, data: orReq(), tsMs: t0 });

  const headers = `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n`;
  assert.equal(parser.onTlsData({ dir: 1, pid: 1000, connId: 1, data: headers, tsMs: t0 + 50 }).length, 0);

  const frames = [
    {
      id: OR_GEN_ID,
      model: "deepseek/deepseek-v4.1-flash-1214",
      choices: [{ delta: { content: "hi" } }],
    },
    {
      model: "deepseek/deepseek-v4.1-flash-1214",
      usage: { prompt_tokens: 90, completion_tokens: 30, completion_tokens_details: { reasoning_tokens: 12 } },
    },
    "[DONE]",
  ];
  const sse = frames.map((f) => `data: ${typeof f === "string" ? f : JSON.stringify(f)}\n\n`).join("");
  const out = parser.onTlsData({
    dir: 1,
    pid: 1000,
    connId: 1,
    data: encodeChunked([sse]),
    tsMs: t0 + 180,
  });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].provider, "openrouter");
  assert.equal(out[0].model, "deepseek/deepseek-v4.1-flash-1214");
  assert.equal(out[0].request_id, OR_GEN_ID);
  assert.equal(out[0].input_tokens, 90);
  assert.equal(out[0].output_tokens, 30);
  assert.equal(out[0].reasoning_tokens, 12);
  assert.equal(out[0].ttft_ms, 180);
  assert.equal(out[0].duration_ms, 180);
  assert.equal(out[0].path, OR_PATH);
});

test("OpenRouter SSE body ID survives arbitrary splits and a later id frame", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_710_000;
  parser.onTlsData({ dir: 0, pid: 1001, connId: 2, data: orReq(), tsMs: t0 });

  const splitSse =
    `data: ${JSON.stringify({ id: OR_GEN_ID, model: "m-split", choices: [{ delta: { content: "x" } }] })}\n\n` +
    `data: ${JSON.stringify({ model: "m-split", usage: { prompt_tokens: 11, completion_tokens: 4 } })}\n\n` +
    `data: [DONE]\n\n`;
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n` +
    encodeChunked([splitSse]);
  const emitted = [];
  for (let i = 0; i < resp.length; i += 9) {
    emitted.push(...parser.onTlsData({ dir: 1, pid: 1001, connId: 2, data: resp.slice(i, i + 9), tsMs: t0 + 10 + i }));
  }
  assert.equal(emitted.length, 1);
  assertAllowlistOnly(emitted[0]);
  assert.equal(emitted[0].request_id, OR_GEN_ID);
  assert.equal(emitted[0].input_tokens, 11);
  assert.equal(emitted[0].output_tokens, 4);

  // Same keep-alive connection: the id appears only in a later SSE frame.
  parser.onTlsData({ dir: 0, pid: 1001, connId: 2, data: orReq(), tsMs: t0 + 5000 });
  const lateId =
    `data: ${JSON.stringify({ model: "m-late", choices: [{ delta: {} }] })}\n\n` +
    `data: ${JSON.stringify({ id: OR_GEN_ID_2, model: "m-late", usage: { prompt_tokens: 21, completion_tokens: 6 } })}\n\n` +
    `data: [DONE]\n\n`;
  const out = parser.onTlsData({
    dir: 1,
    pid: 1001,
    connId: 2,
    data:
      `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n` +
      encodeChunked([lateId]),
    tsMs: t0 + 5100,
  });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].request_id, OR_GEN_ID_2);
  assert.equal(out[0].input_tokens, 21);
});

test("OpenRouter HTTP/1.1 keep-alive responses keep request ID state per response", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_720_000;
  const cases = [
    {
      name: "body wins over header",
      body: { id: OR_GEN_ID, model: "m-a", usage: { prompt_tokens: 10, completion_tokens: 2 } },
      header: "x-request-id: hdr-1\r\n",
      want: OR_GEN_ID,
    },
    {
      name: "no id and no header",
      body: { model: "m-b", usage: { prompt_tokens: 11, completion_tokens: 3 } },
      header: "",
      want: "",
    },
    {
      name: "second response body id",
      body: { id: OR_GEN_ID_2, model: "m-c", usage: { prompt_tokens: 12, completion_tokens: 4 } },
      header: "x-request-id: hdr-3\r\n",
      want: OR_GEN_ID_2,
    },
    {
      name: "header fallback when body id absent",
      body: { model: "m-d", usage: { prompt_tokens: 13, completion_tokens: 5 } },
      header: "x-request-id: hdr-4\r\n",
      want: "hdr-4",
    },
  ];
  for (let i = 0; i < cases.length; i++) {
    const tc = cases[i];
    const ts = t0 + i * 1000;
    parser.onTlsData({ dir: 0, pid: 1002, connId: 3, data: orReq(), tsMs: ts });
    const resp =
      `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${tc.header}` +
      jsonBody(tc.body);
    const out = parser.onTlsData({ dir: 1, pid: 1002, connId: 3, data: resp, tsMs: ts + 100 });
    assert.equal(out.length, 1, tc.name);
    assertAllowlistOnly(out[0]);
    assert.equal(out[0].request_id, tc.want, tc.name);
    assert.equal(out[0].model, tc.body.model, tc.name);
  }
});

test("OpenRouter non-streaming body id and header+body fallback precedence", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_730_000;

  // No request-id header, body id present.
  parser.onTlsData({ dir: 0, pid: 1003, connId: 4, data: orReq(), tsMs: t0 });
  const body1 = { id: OR_GEN_ID_3, model: "m-nonstream", usage: { prompt_tokens: 40, completion_tokens: 8 } };
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 1003,
    connId: 4,
    data: `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${jsonBody(body1)}`,
    tsMs: t0 + 120,
  });
  assert.equal(out1.length, 1);
  assertAllowlistOnly(out1[0]);
  assert.equal(out1[0].request_id, OR_GEN_ID_3);
  assert.equal(out1[0].model, "m-nonstream");

  // OpenRouter body wins over header; malformed body falls back to header; other providers ignore body.
  const combos = [
    {
      name: "openrouter body wins",
      host: OR_HOST,
      path: OR_PATH,
      header: "x-request-id: hdr-or-1\r\n",
      id: OR_HISTORICAL_ULID,
      want: OR_HISTORICAL_ULID,
    },
    {
      name: "openrouter invalid body falls back to header",
      host: OR_HOST,
      path: OR_PATH,
      header: "x-request-id: hdr-or-2\r\n",
      id: "gen_bad_underscore",
      want: "hdr-or-2",
    },
    {
      name: "non-openrouter header only",
      host: "api.deepseek.com",
      path: "/v1/chat/completions",
      header: "x-request-id: hdr-ds-1\r\n",
      id: OR_GEN_ID,
      want: "hdr-ds-1",
    },
    {
      name: "non-openrouter body without header ignored",
      host: "api.deepseek.com",
      path: "/v1/chat/completions",
      header: "",
      id: OR_GEN_ID,
      want: "",
    },
  ];
  for (let i = 0; i < combos.length; i++) {
    const tc = combos[i];
    const ts = t0 + 1000 + i * 500;
    parser.onTlsData({
      dir: 0,
      pid: 1004,
      connId: 5,
      data: `POST ${tc.path} HTTP/1.1\r\nHost: ${tc.host}\r\nContent-Length: 2\r\n\r\n{}`,
      tsMs: ts,
    });
    const body = { id: tc.id, model: "m-combo", usage: { prompt_tokens: 5, completion_tokens: 2 } };
    const resp = `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${tc.header}${jsonBody(body)}`;
    const out = parser.onTlsData({ dir: 1, pid: 1004, connId: 5, data: resp, tsMs: ts + 50 });
    assert.equal(out.length, 1, tc.name);
    assert.equal(out[0].request_id, tc.want, tc.name);
  }
});

test("nested IDs are never captured and OpenRouter non-chat paths stay header-only", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_740_000;
  const cases = [
    {
      name: "anthropic message_start.message.id",
      host: "api.anthropic.com",
      path: "/v1/messages",
      sse: [
        { type: "message_start", message: { id: OR_GEN_ID, model: "claude-x", usage: { input_tokens: 10 } } },
        { type: "message_delta", usage: { output_tokens: 2 } },
        { type: "message_stop" },
      ],
      want: "",
    },
    {
      name: "openai responses response.id",
      host: "api.openai.com",
      path: "/v1/responses",
      sse: [
        {
          type: "response.completed",
          response: { id: OR_GEN_ID, model: "gpt-x", usage: { prompt_tokens: 10, completion_tokens: 2 } },
        },
      ],
      want: "",
    },
    {
      name: "openrouter choices/message/tool nested ids",
      host: OR_HOST,
      path: OR_PATH,
      json: {
        model: "m-nested",
        choices: [
          {
            id: OR_GEN_ID,
            message: { id: OR_GEN_ID, tool_calls: [{ id: OR_GEN_ID }] },
          },
        ],
        usage: { prompt_tokens: 10, completion_tokens: 2 },
      },
      want: "",
    },
    {
      name: "openrouter non-chat endpoint gated",
      host: OR_HOST,
      path: "/api/v1/responses",
      json: { id: OR_GEN_ID, model: "m-resp", usage: { prompt_tokens: 10, completion_tokens: 2 } },
      want: "",
    },
    {
      name: "openrouter non-chat endpoint header fallback",
      host: OR_HOST,
      path: "/api/v1/responses",
      header: "x-request-id: hdr-nonchat\r\n",
      json: { id: OR_GEN_ID, model: "m-resp2", usage: { prompt_tokens: 10, completion_tokens: 2 } },
      want: "hdr-nonchat",
    },
    {
      name: "openrouter chat path with query accepts body id",
      host: OR_HOST,
      path: `${OR_PATH}?provider=abc`,
      json: { id: OR_GEN_ID, model: "m-query", usage: { prompt_tokens: 10, completion_tokens: 2 } },
      want: OR_GEN_ID,
    },
  ];
  for (let i = 0; i < cases.length; i++) {
    const tc = cases[i];
    const ts = t0 + i * 500;
    parser.onTlsData({
      dir: 0,
      pid: 1005,
      connId: 6,
      data: `POST ${tc.path} HTTP/1.1\r\nHost: ${tc.host}\r\nContent-Length: 2\r\n\r\n{}`,
      tsMs: ts,
    });
    let resp;
    if (tc.sse) {
      resp = sseChunked(tc.sse, tc.header || "");
    } else {
      resp = `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${tc.header || ""}${jsonBody(tc.json)}`;
    }
    const out = parser.onTlsData({ dir: 1, pid: 1005, connId: 6, data: resp, tsMs: ts + 50 });
    assert.equal(out.length, 1, tc.name);
    assertAllowlistOnly(out[0]);
    assert.equal(out[0].request_id, tc.want, tc.name);
    if (tc.name.includes("query accepts")) {
      assert.equal(out[0].path, OR_PATH, "query string must be stripped from path");
    }
  }
});

test("OpenRouter body generation ID rejects malformed and overlong values", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_750_000;
  const cases = [
    { name: "empty", id: "", want: "" },
    { name: "number", id: 123, want: "" },
    { name: "null", id: null, want: "" },
    { name: "boolean", id: true, want: "" },
    { name: "object", id: { id: OR_GEN_ID }, want: "" },
    { name: "array", id: [OR_GEN_ID], want: "" },
    { name: "missing", omit: true, want: "" },
    { name: "wrong prefix", id: "req-abc123", want: "" },
    { name: "uppercase prefix", id: "GEN-abc123", want: "" },
    { name: "no suffix", id: "gen-", want: "" },
    { name: "underscore empty suffix", id: "gen_", want: "" },
    { name: "leading whitespace", id: ` ${OR_GEN_ID}`, want: "" },
    { name: "trailing whitespace", id: `${OR_GEN_ID} `, want: "" },
    { name: "inner whitespace", id: "gen-abc 123", want: "" },
    { name: "trailing newline", id: `${OR_GEN_ID}\n`, want: "" },
    { name: "punctuation", id: "gen-abc.123", want: "" },
    { name: "slash", id: "gen-abc/123", want: "" },
    { name: "underscore in underscore suffix", id: "gen_abc_def", want: "" },
    { name: "underscore in hyphen suffix", id: "gen-abc_def", want: "" },
    { name: "double underscore prefix", id: "gen__abc", want: "" },
    { name: "129 chars", id: "gen-" + "a".repeat(125), want: "" },
    { name: "128 chars accepted", id: "gen-" + "a".repeat(124), want: "gen-" + "a".repeat(124) },
    { name: "historical gen_<ULID>", id: OR_HISTORICAL_ULID, want: OR_HISTORICAL_ULID },
  ];
  for (let i = 0; i < cases.length; i++) {
    const tc = cases[i];
    const ts = t0 + i * 500;
    parser.onTlsData({ dir: 0, pid: 1006, connId: 7, data: orReq(), tsMs: ts });
    const body = { model: "m-bad", usage: { prompt_tokens: 7, completion_tokens: 3 } };
    if (!tc.omit) body.id = tc.id;
    const out = parser.onTlsData({
      dir: 1,
      pid: 1006,
      connId: 7,
      data: `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${jsonBody(body)}`,
      tsMs: ts + 50,
    });
    assert.equal(out.length, 1, tc.name);
    assertAllowlistOnly(out[0]);
    assert.equal(out[0].request_id, tc.want, tc.name);
  }
});

test("OpenRouter truncation before and after a valid body id is observed", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_760_000;

  parser.onTlsData({ dir: 0, pid: 1007, connId: 8, data: orReq(), tsMs: t0, truncated: true });
  const noId = [
    { model: "m-trunc-1", usage: { prompt_tokens: 9, completion_tokens: 2 } },
    "[DONE]",
  ];
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 1007,
    connId: 8,
    data: sseChunked(noId),
    tsMs: t0 + 50,
  });
  assert.equal(out1.length, 1);
  assert.equal(out1[0].request_id, "");
  assert.equal(out1[0].truncated, true);

  parser.onTlsData({ dir: 0, pid: 1008, connId: 9, data: orReq(), tsMs: t0 + 1000, truncated: true });
  const withId = [
    { id: OR_GEN_ID, model: "m-trunc-2", usage: { prompt_tokens: 9, completion_tokens: 2 } },
    "[DONE]",
  ];
  const out2 = parser.onTlsData({
    dir: 1,
    pid: 1008,
    connId: 9,
    data: sseChunked(withId),
    tsMs: t0 + 1050,
  });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].request_id, OR_GEN_ID);
  assert.equal(out2[0].truncated, true);
});

test("OpenRouter content canary: prompts, completions, nested IDs, auth and cookies never leak", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_770_000;
  const canaries = [
    "sk-or-CANARY-API-KEY",
    "Bearer CANARY_OR_BEARER",
    "session=CANARY_OR_COOKIE",
    "CANARY_OR_PROMPT",
    "CANARY_OR_COMPLETION",
    "CANARY_OR_CHOICE_ID",
    "CANARY_OR_MESSAGE_ID",
    "CANARY_OR_TOOL_CALL_ID",
  ];
  const reqBody = JSON.stringify({ model: "m-canary", messages: [{ role: "user", content: canaries[3] }] });
  const req =
    `POST ${OR_PATH} HTTP/1.1\r\nHost: ${OR_HOST}\r\n` +
    `Authorization: ${canaries[1]}\r\nx-api-key: ${canaries[0]}\r\nCookie: ${canaries[2]}\r\n` +
    `Content-Length: ${Buffer.byteLength(reqBody)}\r\n\r\n${reqBody}`;
  parser.onTlsData({ dir: 0, pid: 1009, connId: 10, data: req, tsMs: t0 });

  const body = {
    id: OR_GEN_ID,
    model: "m-canary",
    choices: [
      {
        id: canaries[5],
        message: { id: canaries[6], content: canaries[4], tool_calls: [{ id: canaries[7] }] },
      },
    ],
    usage: { prompt_tokens: 15, completion_tokens: 6 },
  };
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nSet-Cookie: ${canaries[2]}\r\n` +
    `Authorization: ${canaries[1]}\r\n${jsonBody(body)}`;
  const out = parser.onTlsData({ dir: 1, pid: 1009, connId: 10, data: resp, tsMs: t0 + 80 });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].request_id, OR_GEN_ID);
  const jsonl = JSON.stringify(out[0]);
  for (const canary of canaries) {
    assert.ok(!jsonl.includes(canary), `canary leaked into JSONL: ${canary}`);
  }
});

test("non-SSE body over the buffer cap emits no record (no usage or id)", () => {
  const parser = new LlmTapParser({ maxConnBufferBytes: 1024 });
  const t0 = 1_765_000_780_000;
  parser.onTlsData({ dir: 0, pid: 1010, connId: 11, data: orReq(), tsMs: t0 });
  const body = {
    id: OR_GEN_ID,
    model: "m-oversize",
    pad: "x".repeat(2000),
    usage: { prompt_tokens: 10, completion_tokens: 2 },
  };
  const out = parser.onTlsData({
    dir: 1,
    pid: 1010,
    connId: 11,
    data: `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n${jsonBody(body)}`,
    tsMs: t0 + 90,
  });
  assert.equal(out.length, 0);
});

test("multibyte UTF-8 HTTP/1.1 Content-Length and chunked SSE framing parse cleanly across keep-alive", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_790_000;

  // 1. Non-streaming Content-Length with multibyte UTF-8 body
  parser.onTlsData({ dir: 0, pid: 1011, connId: 12, data: orReq(), tsMs: t0 });
  const body = JSON.stringify({
    id: OR_GEN_ID,
    model: "m-multibyte",
    choices: [{ message: { content: "héllo—世界→✓🚀" } }],
    usage: { prompt_tokens: 5, completion_tokens: 3 },
  });
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n` +
    `Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`;
  const out1 = parser.onTlsData({ dir: 1, pid: 1011, connId: 12, data: resp, tsMs: t0 + 50 });
  assert.equal(out1.length, 1);
  assertAllowlistOnly(out1[0]);
  assert.equal(out1[0].request_id, OR_GEN_ID);
  assert.equal(out1[0].input_tokens, 5);
  assert.equal(out1[0].output_tokens, 3);

  // 2. Chunked SSE with multibyte UTF-8 across 2 back-to-back keep-alive Copilot requests
  const copilotReqBody = JSON.stringify({ messages: [{ role: "user", content: "fix — arrow → ✓" }] });
  const copilotReq =
    `POST /chat/completions HTTP/1.1\r\nHost: api.githubcopilot.com\r\n` +
    `Content-Length: ${Buffer.byteLength(copilotReqBody)}\r\n\r\n${copilotReqBody}`;

  for (let i = 0; i < 2; i++) {
    const ts = t0 + i * 1000;
    parser.onTlsData({ dir: 0, pid: 1012, connId: 13, data: Buffer.from(copilotReq, "utf8"), tsMs: ts, comm: "pi" });
    const c1 = `data: ${JSON.stringify({ model: "gemini-4-neon", choices: [{ delta: { content: "héllo—世界→✓" } }] })}\n\n`;
    const c2 = `data: ${JSON.stringify({ model: "gemini-4-neon", usage: { prompt_tokens: 100 + i, completion_tokens: 20 + i } })}\n\ndata: [DONE]\n\n`;
    const b1 = Buffer.from(c1, "utf8");
    const b2 = Buffer.from(c2, "utf8");
    const wireResp = Buffer.concat([
      Buffer.from(`HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\nx-request-id: req-ka-${i}\r\n\r\n`, "latin1"),
      Buffer.from(`${b1.length.toString(16)}\r\n`, "latin1"), b1, Buffer.from("\r\n", "latin1"),
      Buffer.from(`${b2.length.toString(16)}\r\n`, "latin1"), b2, Buffer.from("\r\n0\r\n\r\n", "latin1"),
    ]);
    // Split mid-UTF-8 multibyte sequence to verify cross-packet reassembly too
    const splitAt = wireResp.indexOf(0xe2) + 1;
    assert.equal(parser.onTlsData({ dir: 1, pid: 1012, connId: 13, data: wireResp.subarray(0, splitAt), tsMs: ts + 30, comm: "pi" }).length, 0);
    const out = parser.onTlsData({ dir: 1, pid: 1012, connId: 13, data: wireResp.subarray(splitAt), tsMs: ts + 80, comm: "pi" });
    assert.equal(out.length, 1);
    assertAllowlistOnly(out[0]);
    assert.equal(out[0].provider, "github-copilot");
    assert.equal(out[0].http_status, 200);
    assert.equal(out[0].request_id, `req-ka-${i}`);
    assert.equal(out[0].input_tokens, 100 + i);
    assert.equal(out[0].output_tokens, 20 + i);
  }
});

test("HTTP/1.1 keep-alive resyncs cleanly to next HTTP/1.1 200 OK after mid-body truncation", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_795_000;
  const req = "POST /chat/completions HTTP/1.1\r\nHost: api.githubcopilot.com\r\nContent-Length: 2\r\n\r\n{}";

  // Request 1 arrives, response 1 is truncated mid-chunked body (e.g. RingBuf drop)
  parser.onTlsData({ dir: 0, pid: 1015, connId: 20, data: req, tsMs: t0, comm: "pi" });
  parser.onTlsData({
    dir: 1, pid: 1015, connId: 20,
    data: "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\nx-request-id: req-drop-1\r\n\r\n20\r\ndata: {\"partial\":true}",
    tsMs: t0 + 20, comm: "pi",
  });

  // Request 2 arrives on same keep-alive socket, followed by clean Response 2
  parser.onTlsData({ dir: 0, pid: 1015, connId: 20, data: req, tsMs: t0 + 500, comm: "pi" });
  const c = `data: ${JSON.stringify({ model: "mai-code-2-flash", usage: { prompt_tokens: 77, completion_tokens: 11 } })}\n\ndata: [DONE]\n\n`;
  const resp2 =
    `HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\nx-request-id: req-recover-2\r\n\r\n` +
    `${Buffer.byteLength(c).toString(16)}\r\n${c}\r\n0\r\n\r\n`;
  const out = parser.onTlsData({ dir: 1, pid: 1015, connId: 20, data: resp2, tsMs: t0 + 560, comm: "pi" });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].http_status, 200);
  assert.equal(out[0].request_id, "req-recover-2");
  assert.equal(out[0].model, "mai-code-2-flash");
  assert.equal(out[0].input_tokens, 77);
});

test("OpenRouter SSE keeps the first valid body generation ID and validates later candidates", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_800_000;
  parser.onTlsData({ dir: 0, pid: 1013, connId: 14, data: orReq(), tsMs: t0 });

  const frames = [
    { id: "not-a-generation-id", model: "m-first", choices: [{ delta: {} }] },
    { id: OR_GEN_ID, model: "m-first", choices: [{ delta: {} }] },
    { id: OR_GEN_ID_2, model: "m-first", usage: { prompt_tokens: 13, completion_tokens: 4 } },
    "[DONE]",
  ];
  const out = parser.onTlsData({
    dir: 1,
    pid: 1013,
    connId: 14,
    data: sseChunked(frames),
    tsMs: t0 + 40,
  });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].request_id, OR_GEN_ID, "first validated ID must win and never be overwritten");
  assert.equal(out[0].input_tokens, 13);
});

function buildAwsEventStreamFrame(payloadObj, eventType = "metadata") {
  const payload = Buffer.from(JSON.stringify(payloadObj), "utf8");
  const name = Buffer.from(":event-type", "utf8");
  const val = Buffer.from(eventType, "utf8");
  // Header: [1B nameLen][name][1B type=7 string][2B valLen BE][val]
  const headers = Buffer.alloc(1 + name.length + 1 + 2 + val.length);
  let p = 0;
  headers.writeUInt8(name.length, p++);
  name.copy(headers, p); p += name.length;
  headers.writeUInt8(7, p++);
  headers.writeUInt16BE(val.length, p); p += 2;
  val.copy(headers, p);

  const totalLen = 12 + headers.length + payload.length + 4;
  const frame = Buffer.alloc(totalLen);
  frame.writeUInt32BE(totalLen, 0);
  frame.writeUInt32BE(headers.length, 4);
  frame.writeUInt32BE(0, 8); // prelude CRC (not validated by tap parser)
  headers.copy(frame, 12);
  payload.copy(frame, 12 + headers.length);
  frame.writeUInt32BE(0, totalLen - 4); // message CRC
  return frame;
}

test("Bedrock InvokeModelWithResponseStream HTTP/1.1 chunked EventStream decodes base64 bytes & invocationMetrics", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_950_000;

  const req =
    "POST /model/global.anthropic.claude-opus-5-5/invoke-with-response-stream HTTP/1.1\r\n" +
    "Host: bedrock-runtime.us-west-2.amazonaws.com\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 4002, connId: 8, data: req, tsMs: t0, comm: "claude" });

  const innerStart = Buffer.from(JSON.stringify({
    type: "message_start",
    message: { usage: { input_tokens: 450, cache_read_input_tokens: 90000, cache_creation_input_tokens: 200 } },
  })).toString("base64");
  const innerDelta = Buffer.from(JSON.stringify({
    type: "message_delta",
    usage: { output_tokens: 215 },
    "amazon-bedrock-invocationMetrics": { inputTokenCount: 450, outputTokenCount: 215 },
  })).toString("base64");

  const payload = Buffer.concat([
    buildAwsEventStreamFrame({ bytes: innerStart }, "chunk"),
    buildAwsEventStreamFrame({ bytes: innerDelta }, "chunk"),
  ]);
  const hdrs = Buffer.from(
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: application/vnd.amazon.eventstream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-amzn-requestid: amzn-req-invoke-2\r\n\r\n",
    "latin1",
  );
  const chunked = Buffer.concat([
    hdrs,
    Buffer.from(`${payload.length.toString(16)}\r\n`, "latin1"),
    payload,
    Buffer.from("\r\n0\r\n\r\n", "latin1"),
  ]);

  const out = parser.onTlsData({ dir: 1, pid: 4002, connId: 8, data: new Uint8Array(chunked), tsMs: t0 + 400, comm: "claude" });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].model, "global.anthropic.claude-opus-5-5");
  assert.equal(out[0].request_id, "amzn-req-invoke-2");
  assert.equal(out[0].input_tokens, 450);
  assert.equal(out[0].output_tokens, 215);
  assert.equal(out[0].cache_read_tokens, 90000);
  assert.equal(out[0].cache_write_tokens, 200);
});

test("mid-chunk eBPF truncation on chunked SSE recovers trailing usage frame and preserves keep-alive", () => {
  const parser = new LlmTapParser();
  const t0 = 1765865000000;

  // Request 1 on keep-alive socket
  const enc = (s) => new TextEncoder().encode(s);
  const req1 = "POST /chat/completions HTTP/1.1\r\nHost: api.githubcopilot.com\r\nContent-Length: 10\r\n\r\n0123456789";
  parser.onTlsData({ dir: 0, pid: 5001, connId: 99, data: enc(req1), tsMs: t0, comm: "pi" });

  // Response 1: chunked SSE where a huge mid-response chunk (>32 KiB) is truncated by eBPF,
  // dropping the tail of the chunk + its \r\n before the next chunk containing usage + [DONE].
  const hdrs1 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-request-id: 00000-trunc-sse-1\r\n\r\n";
  // Declare a 0x1000 (4096-byte) chunk, but only deliver 60 bytes (simulating BPF truncation).
  const truncatedChunk = "1000\r\n" + 'data: {"model":"gemini-4-neon","choices":[{"delta":{"content":"hi"}}]}\n\n';
  let out = parser.onTlsData({
    dir: 1,
    pid: 5001,
    connId: 99,
    data: enc(hdrs1 + truncatedChunk),
    tsMs: t0 + 100,
    comm: "pi",
    truncated: true,
  });
  assert.equal(out.length, 0);

  // Next SSL_read arrives after the dropped bytes: starts mid-JSON (not a hex size!),
  // followed by the real trailing usage SSE event and data: [DONE].
  const tail1 =
    'opaque_garbage_from_mid_chunk"}\n\n' +
    '85\r\n' +
    'data: {"model":"gemini-4-neon","choices":[],"usage":{"prompt_tokens":12000,"completion_tokens":450,"prompt_tokens_details":{"cached_tokens":9000}}}\n\n' +
    '10\r\n' +
    'data: [DONE]\n\n';
  out = parser.onTlsData({
    dir: 1,
    pid: 5001,
    connId: 99,
    data: enc(tail1),
    tsMs: t0 + 500,
    comm: "pi",
  });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].provider, "github-copilot");
  assert.equal(out[0].model, "gemini-4-neon");
  assert.equal(out[0].request_id, "00000-trunc-sse-1");
  assert.equal(out[0].input_tokens, 12000);
  assert.equal(out[0].output_tokens, 450);
  assert.equal(out[0].cache_read_tokens, 9000);
  assert.equal(out[0].truncated, true);

  // Stray terminal chunk "0\r\n\r\n" arrives right after [DONE] — must NOT create a status=0
  // phantom response or pop Request 2 from reqQueue!
  const req2 = "POST /chat/completions HTTP/1.1\r\nHost: api.githubcopilot.com\r\nContent-Length: 10\r\n\r\n0123456789";
  parser.onTlsData({ dir: 0, pid: 5001, connId: 99, data: enc(req2), tsMs: t0 + 600, comm: "pi" });
  out = parser.onTlsData({ dir: 1, pid: 5001, connId: 99, data: enc("0\r\n\r\n"), tsMs: t0 + 610, comm: "pi" });
  assert.equal(out.length, 0);

  // Request 2's normal response must match Request 2 cleanly with status 200 and exact request_id.
  const body2 = 'data: {"model":"gemini-4-neon","usage":{"prompt_tokens":500,"completion_tokens":40}}\n\ndata: [DONE]\n\n';
  const resp2 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-request-id: 00000-keepalive-2\r\n\r\n" +
    `${Buffer.byteLength(body2, "utf8").toString(16)}\r\n${body2}\r\n0\r\n\r\n`;
  out = parser.onTlsData({ dir: 1, pid: 5001, connId: 99, data: enc(resp2), tsMs: t0 + 800, comm: "pi" });
  assert.equal(out.length, 1);
  assert.equal(out[0].http_status, 200);
  assert.equal(out[0].request_id, "00000-keepalive-2");
  assert.equal(out[0].input_tokens, 500);
  assert.equal(out[0].output_tokens, 40);
});

test("single SSE data line over 256 KiB (e.g. reasoning_opaque blob) parses cleanly up to 1 MiB", () => {
  const parser = new LlmTapParser();
  const enc = (s) => new TextEncoder().encode(s);
  const t0 = 1765865100000;

  const req = "POST /provider/github-copilot/chat/completions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 5002, connId: 101, data: enc(req), tsMs: t0, comm: "pi" });

  const giantOpaque = "A".repeat(320 * 1024);
  const sseBody =
    `data: {"model":"gemini-4-neon","choices":[{"delta":{"reasoning_opaque":"${giantOpaque}"}}]}\n\n` +
    'data: {"model":"gemini-4-neon","choices":[],"usage":{"prompt_tokens":150000,"completion_tokens":800,"prompt_tokens_details":{"cached_tokens":140000}}}\n\n' +
    "data: [DONE]\n\n";
  const resp =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-request-id: 00000-giant-sse-1\r\n\r\n" +
    `${Buffer.byteLength(sseBody, "utf8").toString(16)}\r\n${sseBody}\r\n0\r\n\r\n`;

  const out = parser.onTlsData({ dir: 1, pid: 5002, connId: 101, data: enc(resp), tsMs: t0 + 300, comm: "pi" });
  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].model, "gemini-4-neon");
  assert.equal(out[0].request_id, "00000-giant-sse-1");
  assert.equal(out[0].input_tokens, 150000);
  assert.equal(out[0].output_tokens, 800);
  assert.equal(out[0].cache_read_tokens, 140000);
  assert.equal(out[0].truncated, false);
  assert.equal(parser.stats.sseLineTruncated, 0);
});

test("local Go *.test / 15-char *.tes binaries talking to loopback mock servers are dropped", () => {
  const parser = new LlmTapParser();
  const enc = (s) => new TextEncoder().encode(s);
  const t0 = 1765865200000;

  for (const [idx, comm] of ["cli.test", "wirebridged.tes"].entries()) {
    const pid = 6100 + idx;
    const req = "POST /provider/anthropic/v1/messages HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
    const body = JSON.stringify({ model: "m", usage: { input_tokens: 12, output_tokens: 4 } });
    const resp = `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${body.length}\r\n\r\n${body}`;
    parser.onTlsData({ dir: 0, pid, connId: 1, data: enc(req), tsMs: t0, comm });
    const out = parser.onTlsData({ dir: 1, pid, connId: 1, data: enc(resp), tsMs: t0 + 10, comm });
    assert.equal(out.length, 0, `${comm} on 127.0.0.1 should be dropped`);
  }

  // Real agent (pi) on 127.0.0.1 is still captured normally.
  const req = "POST /provider/github-copilot/chat/completions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
  const body = JSON.stringify({ model: "gemini-4-neon", usage: { prompt_tokens: 100, completion_tokens: 20 } });
  const resp = `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${body.length}\r\n\r\n${body}`;
  parser.onTlsData({ dir: 0, pid: 6200, connId: 2, data: enc(req), tsMs: t0, comm: "pi" });
  const out = parser.onTlsData({ dir: 1, pid: 6200, connId: 2, data: enc(resp), tsMs: t0 + 10, comm: "pi" });
  assert.equal(out.length, 1);
  assert.equal(out[0].model, "gemini-4-neon");
});

test("chunked SSE emits immediately on data: [DONE] without waiting for 0\\r\\n\\r\\n and preserves keep-alive", () => {
  const parser = new LlmTapParser();
  const enc = (s) => new TextEncoder().encode(s);
  const t0 = 1765865300000;

  const req1 = "POST /provider/github-copilot/chat/completions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 6300, connId: 3, data: enc(req1), tsMs: t0, comm: "pi" });

  const sse1 =
    'data: {"model":"gemini-4-neon","choices":[],"usage":{"prompt_tokens":120000,"completion_tokens":500,"prompt_tokens_details":{"cached_tokens":110000}}}\n\n' +
    "data: [DONE]\n\n";
  // Notice: NO trailing `0\r\n\r\n` chunk terminator yet!
  const resp1 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-request-id: 00000-done-immediate-1\r\n\r\n" +
    `${Buffer.byteLength(sse1, "utf8").toString(16)}\r\n${sse1}\r\n`;

  const out1 = parser.onTlsData({ dir: 1, pid: 6300, connId: 3, data: enc(resp1), tsMs: t0 + 200, comm: "pi" });
  assert.equal(out1.length, 1, "should emit immediately on data: [DONE] without waiting for idle eviction");
  assert.equal(out1[0].request_id, "00000-done-immediate-1");
  assert.equal(out1[0].input_tokens, 120000);
  assert.equal(out1[0].output_tokens, 500);
  assert.equal(out1[0].cache_read_tokens, 110000);

  // Follow-up keep-alive request where stray `0\r\n\r\n` from resp1 precedes resp2.
  const req2 = "POST /provider/github-copilot/chat/completions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 6300, connId: 3, data: enc(req2), tsMs: t0 + 500, comm: "pi" });
  const sse2 =
    'data: {"model":"gemini-4-neon","choices":[],"usage":{"prompt_tokens":125000,"completion_tokens":250,"prompt_tokens_details":{"cached_tokens":120000}}}\n\n' +
    "data: [DONE]\n\n";
  const resp2 =
    "0\r\n\r\n" +
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "x-request-id: 00000-done-immediate-2\r\n\r\n" +
    `${Buffer.byteLength(sse2, "utf8").toString(16)}\r\n${sse2}\r\n0\r\n\r\n`;

  const out2 = parser.onTlsData({ dir: 1, pid: 6300, connId: 3, data: enc(resp2), tsMs: t0 + 700, comm: "pi" });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].request_id, "00000-done-immediate-2");
  assert.equal(out2[0].input_tokens, 125000);
  assert.equal(out2[0].output_tokens, 250);
  assert.equal(parser.stats.idleEvictedInBody, 0);
});

test("detectProvider and LlmTapParser classify agy cloudcode-pa.googleapis.com as antigravity", () => {
  assert.equal(
    detectProvider("cloudcode-pa.googleapis.com", "/v1internal:streamGenerateContent"),
    "antigravity",
  );

  const parser = new LlmTapParser();
  const enc = (s) => new TextEncoder().encode(s);
  const t0 = 1765865400000;

  const req =
    "POST /v1internal:streamGenerateContent?alt=sse HTTP/1.1\r\n" +
    "Host: cloudcode-pa.googleapis.com\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  const sse =
    'data: {"response":{"modelVersion":"gemini-3.5-pro","usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":340,"cachedContentTokenCount":800,"thoughtsTokenCount":90}}}\n\n';
  const resp =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "x-goog-request-id: req-agy-123\r\n" +
    `Content-Length: ${Buffer.byteLength(sse, "utf8")}\r\n\r\n` +
    sse;

  parser.onTlsData({ dir: 0, pid: 7100, connId: 9, data: enc(req), tsMs: t0, comm: "agy" });
  const out = parser.onTlsData({ dir: 1, pid: 7100, connId: 9, data: enc(resp), tsMs: t0 + 150, comm: "agy" });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].agent, "agy");
  assert.equal(out[0].model, "gemini-3.5-pro");
  assert.equal(out[0].request_id, "req-agy-123");
  assert.equal(out[0].input_tokens, 1200);
  assert.equal(out[0].output_tokens, 340);
  assert.equal(out[0].cache_read_tokens, 800);
  assert.equal(out[0].reasoning_tokens, 90);
});

test("suppresses loopback mock Bedrock calls while keeping real AWS Bedrock endpoints", () => {
  const parser = new LlmTapParser();
  const enc = (s) => new TextEncoder().encode(s);
  const t0 = 1765865500000;
  const body = JSON.stringify({ usage: { inputTokens: 100, outputTokens: 20 } });

  const mockReq =
    "POST /model/us.anthropic.fake-worker-v1%3A0/converse-stream HTTP/1.1\r\n" +
    "Host: 127.0.0.1\r\nContent-Length: 2\r\n\r\n{}";
  const resp =
    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n" +
    `Content-Length: ${Buffer.byteLength(body, "utf8")}\r\n\r\n${body}`;

  parser.onTlsData({ dir: 0, pid: 7200, connId: 1, data: enc(mockReq), tsMs: t0, comm: "tillr-run" });
  const mockOut = parser.onTlsData({ dir: 1, pid: 7200, connId: 1, data: enc(resp), tsMs: t0 + 10, comm: "tillr-run" });
  assert.equal(mockOut.length, 0);

  const realReq =
    "POST /model/global.openai.gpt-6.2-sol/converse-stream HTTP/1.1\r\n" +
    "Host: bedrock-runtime.us-east-1.amazonaws.com\r\nContent-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 7201, connId: 2, data: enc(realReq), tsMs: t0 + 20, comm: "pi" });
  const realOut = parser.onTlsData({ dir: 1, pid: 7201, connId: 2, data: enc(resp), tsMs: t0 + 30, comm: "pi" });
  assert.equal(realOut.length, 1);
  assert.equal(realOut[0].provider, "bedrock");
  assert.equal(realOut[0].model, "global.openai.gpt-6.2-sol");
});

test("StreamingInflate and LlmTapParser decode gzipped Anthropic SSE streams split across arbitrary chunks", async () => {
  const zlib = await import("node:zlib");
  const { StreamingInflate } = await import("../src/inflate.js");

  // Exercise 1-byte streaming splits across gzip, zlib deflate, and raw deflate.
  const payload =
    "event: message_start\n" +
    'data: {"type":"message_start","message":{"id":"msg_gz1","model":"claude-opus-5-5","usage":{"input_tokens":1234,"cache_read_input_tokens":50000,"cache_creation_input_tokens":200}}}\n\n' +
    "event: content_block_delta\n" +
    `data: {"type":"content_block_delta","delta":{"text":"${"repeated text for dynamic huffman ".repeat(40)}"}}\n\n` +
    "event: message_delta\n" +
    'data: {"type":"message_delta","usage":{"output_tokens":321}}\n\n' +
    "event: message_stop\n" +
    'data: {"type":"message_stop"}\n\n';

  for (const [mode, comp] of [
    ["gzip", zlib.gzipSync(Buffer.from(payload, "utf8"))],
    ["deflate", zlib.deflateSync(Buffer.from(payload, "utf8"))],
    ["raw", zlib.deflateRawSync(Buffer.from(payload, "utf8"))],
  ]) {
    const inf = new StreamingInflate(mode);
    const parts = [];
    for (let i = 0; i < comp.length; i += 7) {
      const out = inf.push(comp.subarray(i, i + 7));
      if (out.length > 0) parts.push(Buffer.from(out));
    }
    assert.equal(Buffer.concat(parts).toString("utf8"), payload, `mismatch for mode=${mode}`);
  }

  // End-to-end HTTP/1.1 chunked Content-Encoding: gzip Anthropic SSE response.
  const parser = new LlmTapParser();
  const t0 = 1_765_000_990_000;
  const req =
    "POST /v1/messages?beta=true HTTP/1.1\r\n" +
    "Host: api.anthropic.com\r\n" +
    "Accept-Encoding: gzip, deflate, br, zstd\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  parser.onTlsData({ dir: 0, pid: 8100, connId: 42, data: Buffer.from(req, "utf8"), tsMs: t0, comm: "claude" });

  const gz = zlib.gzipSync(Buffer.from(payload, "utf8"));
  const hdr =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream; charset=utf-8\r\n" +
    "Content-Encoding: gzip\r\n" +
    "Transfer-Encoding: chunked\r\n" +
    "request-id: req_gz_claude_01\r\n\r\n";
  const mid = Math.floor(gz.length / 2);
  const c1 = gz.subarray(0, mid);
  const c2 = gz.subarray(mid);
  const respBuf = Buffer.concat([
    Buffer.from(hdr, "utf8"),
    Buffer.from(`${c1.length.toString(16)}\r\n`, "utf8"),
    c1,
    Buffer.from("\r\n", "utf8"),
    Buffer.from(`${c2.length.toString(16)}\r\n`, "utf8"),
    c2,
    Buffer.from("\r\n0\r\n\r\n", "utf8"),
  ]);

  const out = [];
  for (let i = 0; i < respBuf.length; i += 29) {
    out.push(
      ...parser.onTlsData({
        dir: 1,
        pid: 8100,
        connId: 42,
        data: respBuf.subarray(i, i + 29),
        tsMs: t0 + 100 + i,
        comm: "claude",
      }),
    );
  }
  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "anthropic");
  assert.equal(out[0].model, "claude-opus-5-5");
  assert.equal(out[0].request_id, "req_gz_claude_01");
  assert.equal(out[0].input_tokens, 1234);
  assert.equal(out[0].cache_read_tokens, 50000);
  assert.equal(out[0].cache_write_tokens, 200);
  assert.equal(out[0].output_tokens, 321);
});

test("standalone Go *.test binary with spoofed Host: api.openai.com and no x-request-id is dropped, while real x-request-id calls are kept", () => {
  const parser = new LlmTapParser();
  const t0 = 1797800000000;

  // Fake unit test transport (e.g. forms-auto-qa/wharf pkg.test): spoofed Host: api.openai.com, no x-request-id.
  const fakeReq = Buffer.from("POST /v1/chat/completions HTTP/1.1\r\nHost: api.openai.com\r\nContent-Type: application/json\r\n\r\n{}", "utf8");
  const fakeBody = JSON.stringify({ model: "gpt-x", usage: { prompt_tokens: 128, completion_tokens: 64 } });
  const fakeResp = Buffer.from(`HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: ${fakeBody.length}\r\n\r\n${fakeBody}`, "utf8");
  parser.onTlsData({ dir: 0, pid: 2623764, connId: 101, data: fakeReq, tsMs: t0, comm: "pkg.test" });
  const fakeOut = parser.onTlsData({ dir: 1, pid: 2623764, connId: 101, data: fakeResp, tsMs: t0 + 10, comm: "pkg.test" });
  assert.equal(fakeOut.length, 0, "fake pkg.test response without x-request-id should be dropped");

  // Real OpenAI call from a Go test binary (has real x-request-id header) MUST still be captured.
  const realReq = Buffer.from("POST /v1/chat/completions HTTP/1.1\r\nHost: api.openai.com\r\nContent-Type: application/json\r\n\r\n{}", "utf8");
  const realBody = JSON.stringify({ model: "gpt-6.1-sol", usage: { prompt_tokens: 500, completion_tokens: 100 } });
  const realResp = Buffer.from(`HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nx-request-id: req_real_openai_123\r\nContent-Length: ${realBody.length}\r\n\r\n${realBody}`, "utf8");
  parser.onTlsData({ dir: 0, pid: 2623765, connId: 102, data: realReq, tsMs: t0 + 100, comm: "pkg.test" });
  const realOut = parser.onTlsData({ dir: 1, pid: 2623765, connId: 102, data: realResp, tsMs: t0 + 120, comm: "pkg.test" });
  assert.equal(realOut.length, 1, "real OpenAI call with x-request-id must be preserved");
  assert.equal(realOut[0].request_id, "req_real_openai_123");
});

test("StreamingInflate preserves >32-bit shift boundaries on long-distance codes and waits on partial dynamic Huffman tables", async () => {
  const zlib = await import("node:zlib");
  const { StreamingInflate } = await import("../src/inflate.js");

  // 1) Long-distance (>24 KiB, dExtra=13) dynamic Huffman payload fed 1 byte and 3 bytes at a time
  // so bitCnt=1,2,3 before 26..28-bit code+extra sequences are exercised.
  const chunks = [];
  const pattern = Buffer.from("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_-", "utf8");
  for (let i = 0; i < 450; i++) {
    chunks.push(Buffer.from(`line-${i.toString().padStart(4, "0")}:`, "utf8"), pattern, Buffer.from("\n", "utf8"));
  }
  // Repeat an earlier block >25 KiB later to force distance codes with dExtra=13.
  const prefix = Buffer.concat(chunks);
  const full = Buffer.concat([prefix, Buffer.alloc(1024, 0x41), prefix.subarray(0, 4096)]);
  const gz = zlib.gzipSync(full);

  for (const step of [1, 3, 7]) {
    const inf = new StreamingInflate("gzip");
    const outParts = [];
    for (let i = 0; i < gz.length; i += step) {
      const piece = inf.push(gz.subarray(i, i + step));
      assert.equal(inf.error, false, `unexpected inflate error at offset ${i} (step=${step})`);
      if (piece.length > 0) outParts.push(Buffer.from(piece));
    }
    assert.equal(inf.error, false);
    assert.deepEqual(Buffer.concat(outParts), full);
  }

  // 1b) Crafted dynamic DEFLATE block that forces bitCnt in {1, 2, 3} immediately before
  // a 15-bit distance code (dSym=29) + 13 extra bits (dLen + dExtra = 28 bits), so the 4th
  // byte is shifted << 25..27 and bit 32 (first bit of trailing EOB) would be dropped by 32-bit
  // bitwise ops in _needBits(dLen + dExtra).
  const buildCanon = (lengths) => {
    let maxBits = 0;
    const blCount = new Int32Array(16);
    for (const l of lengths) {
      if (l > 0) {
        blCount[l]++;
        if (l > maxBits) maxBits = l;
      }
    }
    const nextCode = new Int32Array(16);
    let code = 0;
    for (let bits = 1; bits <= maxBits; bits++) {
      code = (code + blCount[bits - 1]) << 1;
      nextCode[bits] = code;
    }
    return lengths.map((l) => (l > 0 ? nextCode[l]++ : 0));
  };
  const makeBitWriter = () => {
    const bytes = [];
    let cur = 0;
    let cnt = 0;
    let totalBits = 0;
    const writeBits = (val, n) => {
      for (let i = 0; i < n; i++) {
        cur |= ((val >>> i) & 1) << cnt;
        cnt++;
        totalBits++;
        if (cnt === 8) {
          bytes.push(cur);
          cur = 0;
          cnt = 0;
        }
      }
    };
    const writeSym = (code, len) => {
      for (let i = len - 1; i >= 0; i--) {
        writeBits((code >>> i) & 1, 1);
      }
    };
    const finish = () => {
      if (cnt > 0) bytes.push(cur);
      return Uint8Array.from(bytes);
    };
    return { writeBits, writeSym, finish, getTotalBits: () => totalBits };
  };

  // Code-length alphabet: all 16 lengths (0..15) have 4-bit codes.
  const clenOrder = [16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15];
  const clenLengths = new Array(19).fill(0);
  for (let i = 0; i <= 15; i++) clenLengths[i] = 4;
  const clenCodes = buildCanon(clenLengths);

  // Literal/length alphabet (286 symbols): 65('A'):2, 66('B'):2, 90('Z'):3, 257(len=3):3, 285(len=258):3, 256(EOB):3 (code 111 -> bit0=1).
  const litLengths = new Array(286).fill(0);
  litLengths[65] = 2;
  litLengths[66] = 2;
  litLengths[90] = 3;
  litLengths[257] = 3;
  litLengths[285] = 3;
  litLengths[256] = 3;
  const litCodes = buildCanon(litLengths);

  // Distance alphabet (30 symbols): 0..13 have len 1..14, 14 has len 15, 29 (dExtra=13) has len 15.
  const distLengths = new Array(30).fill(0);
  for (let i = 0; i <= 13; i++) distLengths[i] = i + 1;
  distLengths[14] = 15;
  distLengths[29] = 15;
  const distCodes = buildCanon(distLengths);

  for (const targetBitCnt of [1, 2, 3]) {
    const bw = makeBitWriter();
    bw.writeBits(1, 1); // bfinal = 1
    bw.writeBits(2, 2); // btype = 2 (dynamic)
    bw.writeBits(286 - 257, 5); // hlit
    bw.writeBits(30 - 1, 5); // hdist
    bw.writeBits(19 - 4, 4); // hclen = 19
    for (const sym of clenOrder) bw.writeBits(clenLengths[sym], 3);
    for (const l of litLengths) bw.writeSym(clenCodes[l], 4);
    for (const l of distLengths) bw.writeSym(clenCodes[l], 4);

    // Emit 1 'A' + 95 * 258 'A' + 66 'A' = 24577 'A's so distance 24577 (dSym=29, extra=0) is valid.
    bw.writeSym(litCodes[65], litLengths[65]); // 'A'
    for (let i = 0; i < 95; i++) {
      bw.writeSym(litCodes[285], litLengths[285]); // len=258
      bw.writeSym(distCodes[0], distLengths[0]); // dist=1
    }
    for (let i = 0; i < 66; i++) {
      bw.writeSym(litCodes[65], litLengths[65]);
    }
    // Pad with at most one 3-bit 'B' (to match parity) and up to three 2-bit 'A's so that
    // after consuming the 3-bit len=3 symbol, bitCnt === targetBitCnt before the 28-bit dist.
    let extraSyms = 0;
    if ((((8 - ((bw.getTotalBits() + 3) % 8)) % 8) & 1) !== (targetBitCnt & 1)) {
      bw.writeSym(litCodes[90], litLengths[90]);
      extraSyms++;
    }
    while (((8 - ((bw.getTotalBits() + 3) % 8)) % 8) !== targetBitCnt) {
      bw.writeSym(litCodes[65], litLengths[65]);
      extraSyms++;
    }
    const totalPrefixBytes = 24577 + extraSyms;
    // Emit len=3 (3 bits) so right after len=3 is consumed, bitCnt === targetBitCnt!
    bw.writeSym(litCodes[257], litLengths[257]);
    const splitByteIdx = Math.floor(bw.getTotalBits() / 8);
    // Now emit 15-bit dSym=29 + 13-bit extra=0 (28 bits total), then two 2-bit 'A's (bits 28..31),
    // then EOB (256, rev=0b111) starting at bit 32 so 32-bit truncation drops bit 32 to 0!
    bw.writeSym(distCodes[29], distLengths[29]);
    bw.writeBits(0, 13);
    bw.writeSym(litCodes[65], litLengths[65]);
    bw.writeSym(litCodes[65], litLengths[65]);
    bw.writeSym(litCodes[256], litLengths[256]);
    const rawDeflate = bw.finish();

    const inf = new StreamingInflate("raw");
    const p1 = inf.push(rawDeflate.subarray(0, splitByteIdx + 1));
    assert.equal(inf.error, false);
    const p2 = inf.push(rawDeflate.subarray(splitByteIdx + 1));
    assert.equal(inf.error, false, `inflate failed for targetBitCnt=${targetBitCnt}`);
    const out = Buffer.concat([Buffer.from(p1), Buffer.from(p2)]);
    assert.equal(out.length, totalPrefixBytes + 5, `unexpected output length for targetBitCnt=${targetBitCnt}`);
  }

  // 2) Incomplete dynamic Huffman table where 0 < bitCnt < tree.maxBits and zero-padded high bits
  // index an unassigned -1 slot: _peekTree must return -1 (wait for more bytes) instead of ST_ERROR.
  // Construct a minimal dynamic block (bfinal=1, btype=2) with a 2-bit and 3-bit code where
  // code 111 (3 bits) is unassigned (-1 in table) and only 1 bit is available at chunk boundary.
  const rawInf = new StreamingInflate("raw");
  // Verify _peekTree directly with an incomplete 3-bit table: sym 0 len 1 (code 0), sym 1 len 2 (code 10),
  // leaving rev=3 (011) and rev=7 (111) as -1.
  const incompleteTree = { maxBits: 3, table: new Int32Array([1, 2, 1, -1, 1, (1 << 5) | 2, 1, -1]) };
  rawInf.buf = new Uint8Array([0x07]); // bits: 1, 1, 1 (rev=7 -> -1 if bitCnt<3, valid test when split)
  rawInf.pos = 0;
  // Feed 1 bit (value 1) with bitCnt=1 < maxBits=3: zero-padded bitBuf&7 == 1 (or if bitBuf=3, bitCnt=2 -> &7 == 3 -> -1!).
  rawInf.bitBuf = 3; // 0b011 in 2 bits -> table[3] === -1
  rawInf.bitCnt = 2;
  rawInf.buf = new Uint8Array(0);
  assert.equal(rawInf._peekTree(incompleteTree), -1);
  assert.equal(rawInf.error, false);
});

test("HTTP/2 _finalizeHttp2Stream preserves non-model req.path and snapshotStats counts null-protocol conns", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_995_000;
  const conn = parser._getOrCreateConn(9001, 1, t0, 0, "node", "/tmp");
  conn.protocol = "http2";
  conn.lastHost = "api.anthropic.com";
  conn.lastModelPath = "/models/claude-sonnet-4:streamGenerateContent";

  // 1. Valid non-model path must NOT be overwritten by lastModelPath.
  const emitted = [];
  conn.h2Streams.set(1, {
    req: {
      method: "POST",
      host: "api.anthropic.com",
      path: "/v1/messages",
      startedAtMs: t0,
    },
    resp: {
      status: 200,
      contentType: "application/json",
      isSse: false,
      isEventStream: false,
      bodyBuf: JSON.stringify({ model: "claude-sonnet-4", usage: { input_tokens: 10, output_tokens: 5 } }),
      lastByteAtMs: t0 + 10,
      firstSseDataAtMs: null,
      model: "",
      headerRequestId: "",
      bodyGenerationId: "",
      inputTokens: 0,
      outputTokens: 0,
      cacheReadTokens: 0,
      cacheWriteTokens: 0,
      reasoningTokens: 0,
      _headersForDetect: {},
    },
    lastActivityMs: t0 + 10,
  });
  parser._finalizeHttp2Stream(conn, 1, emitted);
  assert.equal(emitted.length, 1);
  assert.equal(emitted[0].path, "/v1/messages");

  // 2. Empty or "/" path falls back to lastModelPath.
  conn.h2Streams.set(3, {
    req: {
      method: "POST",
      host: "generativelanguage.googleapis.com",
      path: "/",
      startedAtMs: t0 + 20,
    },
    resp: {
      status: 200,
      contentType: "application/json",
      isSse: false,
      isEventStream: false,
      bodyBuf: JSON.stringify({ usageMetadata: { promptTokenCount: 12, candidatesTokenCount: 4 } }),
      lastByteAtMs: t0 + 30,
      firstSseDataAtMs: null,
      model: "",
      headerRequestId: "",
      bodyGenerationId: "",
      inputTokens: 0,
      outputTokens: 0,
      cacheReadTokens: 0,
      cacheWriteTokens: 0,
      reasoningTokens: 0,
      _headersForDetect: {},
    },
    lastActivityMs: t0 + 30,
  });
  parser._finalizeHttp2Stream(conn, 3, emitted);
  assert.equal(emitted.length, 2);
  assert.equal(emitted[1].path, "/models/claude-sonnet-4:streamGenerateContent");

  // 3. Unclassified connection (protocol === null) increments unknownProtoConns.
  parser._getOrCreateConn(9002, 2, t0 + 40, 0, "node", "/tmp");
  const stats = parser.snapshotStats();
  assert.equal(stats.unknownProtoConns, 1);
});
