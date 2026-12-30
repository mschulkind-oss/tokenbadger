import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import {
  FLAG_END_HEADERS,
  FLAG_END_STREAM,
  FLAG_PADDED,
  FLAG_PRIORITY,
  FRAME_CONTINUATION,
  FRAME_DATA,
  FRAME_HEADERS,
  FRAME_PING,
  FRAME_RST_STREAM,
  FRAME_SETTINGS,
  FRAME_WINDOW_UPDATE,
  HTTP2_PREFACE,
  HpackDecoder,
  Http2Connection,
  decodeHuffman,
  looksLikeHttp2Frame,
} from "../src/http2.js";
import { ALLOWLIST_KEYS, LlmTapParser } from "../src/llm_parser.js";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const HTTP2_PATH = path.resolve(__dirname, "../src/http2.js");

const textEncoder = new TextEncoder();

function encodeHpackInt(value, prefixBits, firstBytePrefix = 0) {
  const mask = (1 << prefixBits) - 1;
  if (value < mask) {
    return [firstBytePrefix | value];
  }
  const out = [firstBytePrefix | mask];
  let rem = value - mask;
  while (rem >= 128) {
    out.push((rem & 0x7f) | 0x80);
    rem = Math.floor(rem / 128);
  }
  out.push(rem);
  return out;
}

function encodeHpackPlainString(str) {
  const bytes = textEncoder.encode(str);
  return [...encodeHpackInt(bytes.length, 7, 0x00), ...bytes];
}

function encodeHpackLiteralInc(name, value, nameIndex = 0) {
  const out = encodeHpackInt(nameIndex, 6, 0x40);
  if (nameIndex === 0) {
    out.push(...encodeHpackPlainString(name));
  }
  out.push(...encodeHpackPlainString(value));
  return Uint8Array.from(out);
}

function encodeHpackNeverIndexed(name, value, nameIndex = 0) {
  const out = encodeHpackInt(nameIndex, 4, 0x10);
  if (nameIndex === 0) {
    out.push(...encodeHpackPlainString(name));
  }
  out.push(...encodeHpackPlainString(value));
  return Uint8Array.from(out);
}

function encodeHpackIndexed(index) {
  return Uint8Array.from(encodeHpackInt(index, 7, 0x80));
}

function concatBytes(...arrays) {
  let total = 0;
  for (const a of arrays) total += a.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const a of arrays) {
    out.set(a, off);
    off += a.length;
  }
  return out;
}

function makeFrame(type, flags, streamId, payload = new Uint8Array(0)) {
  const len = payload.length;
  const hdr = new Uint8Array(9);
  hdr[0] = (len >>> 16) & 0xff;
  hdr[1] = (len >>> 8) & 0xff;
  hdr[2] = len & 0xff;
  hdr[3] = type & 0xff;
  hdr[4] = flags & 0xff;
  hdr[5] = (streamId >>> 24) & 0x7f;
  hdr[6] = (streamId >>> 16) & 0xff;
  hdr[7] = (streamId >>> 8) & 0xff;
  hdr[8] = streamId & 0xff;
  return concatBytes(hdr, payload);
}

function assertAllowlistOnly(record) {
  const allow = new Set(ALLOWLIST_KEYS);
  for (const k of Object.keys(record)) {
    assert.ok(allow.has(k), `unexpected non-allowlisted key: ${k}`);
  }
  assert.equal(record.schema_version, 1);
}

test("http2.js is a pure ES module with zero yeet:* imports and no Buffer/URL", () => {
  const src = fs.readFileSync(HTTP2_PATH, "utf8");
  assert.doesNotMatch(src, /from\s+["']yeet:/);
  assert.doesNotMatch(src, /import\s+["']yeet:/);
  assert.doesNotMatch(src, /\bBuffer\b/);
  assert.doesNotMatch(src, /\bnew URL\b/);
});

test("HpackDecoder decodes static, dynamic, size-update, and RFC 7541 Huffman vectors", () => {
  // RFC 7541 Appendix C.4.1 Huffman-encoded "www.example.com"
  const huffHost = Uint8Array.from([0xf1, 0xe3, 0xc2, 0xe5, 0xf2, 0x3a, 0x6b, 0xa0, 0xab, 0x90, 0xf4, 0xff]);
  assert.equal(decodeHuffman(huffHost), "www.example.com");

  const dec = new HpackDecoder();
  // Indexed :method: POST (3), :scheme: https (7), literal :authority with Huffman, never-indexed authorization
  const block1 = concatBytes(
    encodeHpackIndexed(3),
    encodeHpackIndexed(7),
    Uint8Array.from([0x41, 0x80 | huffHost.length, ...huffHost]), // :authority (idx 1) incremental indexing
    encodeHpackNeverIndexed("", "Bearer secret-tok", 23), // authorization (idx 23)
  );
  const hdrs1 = dec.decode(block1);
  assert.deepEqual(hdrs1, [
    [":method", "POST"],
    [":scheme", "https"],
    [":authority", "www.example.com"],
    ["authorization", "Bearer secret-tok"],
  ]);

  // Dynamic table index 62 now holds [:authority, "www.example.com"]
  const block2 = encodeHpackIndexed(62);
  assert.deepEqual(dec.decode(block2), [[":authority", "www.example.com"]]);

  // Dynamic table size update to 0 evicts dynamic entries
  const sizeZero = Uint8Array.from([0x20]);
  dec.decode(sizeZero);
  assert.equal(dec.dynamicTable.length, 0);
});

test("Http2Connection handles PADDED, PRIORITY, CONTINUATION, and arbitrary byte splits", () => {
  const conn = new Http2Connection();
  const hpackBlock = concatBytes(
    encodeHpackIndexed(3), // :method: POST
    encodeHpackLiteralInc("", "/v1/messages", 4), // :path
    encodeHpackLiteralInc("", "api.anthropic.com", 1), // :authority
  );
  const splitAt = Math.floor(hpackBlock.length / 2);
  const frag1 = hpackBlock.subarray(0, splitAt);
  const frag2 = hpackBlock.subarray(splitAt);

  // HEADERS with PADDED (padLen=2) + PRIORITY (5 bytes) and no END_HEADERS
  const priorityBytes = Uint8Array.from([0x00, 0x00, 0x00, 0x00, 15]);
  const headersPayload = concatBytes(Uint8Array.from([2]), priorityBytes, frag1, Uint8Array.from([0, 0]));
  const fSettings = makeFrame(FRAME_SETTINGS, 0, 0);
  const fHeaders = makeFrame(FRAME_HEADERS, FLAG_PADDED | FLAG_PRIORITY, 1, headersPayload);
  const fCont = makeFrame(FRAME_CONTINUATION, FLAG_END_HEADERS, 1, frag2);
  const fData = makeFrame(FRAME_DATA, FLAG_END_STREAM | FLAG_PADDED, 1, concatBytes(Uint8Array.from([1]), textEncoder.encode("secret"), Uint8Array.from([0])));

  const wire = concatBytes(fSettings, fHeaders, fCont, fData);
  const events = [];
  for (let i = 0; i < wire.length; i += 7) {
    events.push(...conn.feedWrite(wire.subarray(i, i + 7), 1000 + i));
  }

  assert.equal(events.length, 2);
  assert.equal(events[0].kind, "headers");
  assert.equal(events[0].streamId, 1);
  assert.deepEqual(events[0].headers, [
    [":method", "POST"],
    [":path", "/v1/messages"],
    [":authority", "api.anthropic.com"],
  ]);
  assert.equal(events[1].kind, "data");
  assert.equal(events[1].endStream, true);
  assert.equal(events[1].payload, undefined); // Write DATA bodies are never retained
});

test("LlmTapParser decodes Anthropic, OpenAI, and Copilot HTTP/2 streams with multiplexing", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_500_000_000;

  // Stream 1: Anthropic SSE
  const req1Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(3),
      encodeHpackLiteralInc("", "/v1/messages", 4),
      encodeHpackLiteralInc("", "api.anthropic.com", 1),
    ),
  );
  const req1Body = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    1,
    textEncoder.encode(JSON.stringify({ model: "claude-sonnet-4-5", messages: [{ role: "user", content: "CANARY_PROMPT_1" }] })),
  );

  // Stream 3: OpenAI non-streaming JSON (multiplexed on same connection)
  const req3Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    3,
    concatBytes(
      encodeHpackIndexed(3),
      encodeHpackLiteralInc("", "/v1/chat/completions", 4),
      encodeHpackLiteralInc("", "api.openai.com:443", 1),
    ),
  );
  const req3Body = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    3,
    textEncoder.encode(JSON.stringify({ model: "o3-mini", messages: [{ role: "user", content: "CANARY_PROMPT_2" }] })),
  );

  // Split HTTP/2 preface across two writes
  const writePart1 = HTTP2_PREFACE.subarray(0, 10);
  const writePart2 = concatBytes(
    HTTP2_PREFACE.subarray(10),
    makeFrame(FRAME_SETTINGS, 0, 0),
    makeFrame(FRAME_WINDOW_UPDATE, 0, 0, Uint8Array.from([0, 0, 0x10, 0])),
    req1Hdrs,
    req1Body,
    req3Hdrs,
    req3Body,
  );
  assert.equal(parser.onTlsData({ dir: "write", pid: 500, connId: 10, data: writePart1, tsMs: t0, comm: "claude" }).length, 0);
  assert.equal(parser.onTlsData({ dir: "write", pid: 500, connId: 10, data: writePart2, tsMs: t0 }).length, 0);

  // Server responses
  const resp1Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(8), // :status: 200
      encodeHpackLiteralInc("content-type", "text/event-stream", 31),
      encodeHpackLiteralInc("request-id", "req_h2_ant_1"),
    ),
  );
  const resp3Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    3,
    concatBytes(
      encodeHpackIndexed(8), // :status: 200
      encodeHpackLiteralInc("content-type", "application/json", 31),
      encodeHpackLiteralInc("x-request-id", "req_h2_oai_3"),
    ),
  );
  const resp1Sse1 = makeFrame(
    FRAME_DATA,
    0,
    1,
    textEncoder.encode(
      `event: message_start\ndata: ${JSON.stringify({
        type: "message_start",
        message: { model: "claude-sonnet-4-5", usage: { input_tokens: 90, cache_read_input_tokens: 400 } },
      })}\n\n`,
    ),
  );
  const resp3Body = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    3,
    textEncoder.encode(
      JSON.stringify({
        model: "o3-mini",
        usage: {
          prompt_tokens: 150,
          completion_tokens: 45,
          prompt_tokens_details: { cached_tokens: 30 },
          completion_tokens_details: { reasoning_tokens: 20 },
        },
      }),
    ),
  );
  const resp1Sse2 = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    1,
    textEncoder.encode(
      `event: message_delta\ndata: ${JSON.stringify({ type: "message_delta", usage: { output_tokens: 33 } })}\n\nevent: message_stop\ndata: {"type":"message_stop"}\n\n`,
    ),
  );

  assert.equal(
    parser.onTlsData({
      dir: "read",
      pid: 500,
      connId: 10,
      data: concatBytes(makeFrame(FRAME_SETTINGS, 0, 0), resp1Hdrs, resp3Hdrs),
      tsMs: t0 + 40,
    }).length,
    0,
  );

  const emitted1 = parser.onTlsData({ dir: "read", pid: 500, connId: 10, data: resp1Sse1, tsMs: t0 + 120 });
  assert.equal(emitted1.length, 0);

  const emitted3 = parser.onTlsData({ dir: "read", pid: 500, connId: 10, data: resp3Body, tsMs: t0 + 200 });
  assert.equal(emitted3.length, 1);
  assertAllowlistOnly(emitted3[0]);
  assert.equal(emitted3[0].provider, "openai");
  assert.equal(emitted3[0].model, "o3-mini");
  assert.equal(emitted3[0].request_id, "req_h2_oai_3");
  assert.equal(emitted3[0].input_tokens, 150);
  assert.equal(emitted3[0].output_tokens, 45);
  assert.equal(emitted3[0].cache_read_tokens, 30);
  assert.equal(emitted3[0].reasoning_tokens, 20);
  assert.equal(emitted3[0].duration_ms, 200);
  assert.equal(emitted3[0].host, "api.openai.com");
  assert.equal(emitted3[0].path, "/v1/chat/completions");

  const emittedFinal = parser.onTlsData({ dir: "read", pid: 500, connId: 10, data: resp1Sse2, tsMs: t0 + 350 });
  assert.equal(emittedFinal.length, 1);
  assertAllowlistOnly(emittedFinal[0]);
  assert.equal(emittedFinal[0].provider, "anthropic");
  assert.equal(emittedFinal[0].model, "claude-sonnet-4-5");
  assert.equal(emittedFinal[0].request_id, "req_h2_ant_1");
  assert.equal(emittedFinal[0].input_tokens, 90);
  assert.equal(emittedFinal[0].output_tokens, 33);
  assert.equal(emittedFinal[0].cache_read_tokens, 400);
  assert.equal(emittedFinal[0].ttft_ms, 120);
  assert.equal(emittedFinal[0].duration_ms, 350);
  assert.equal(emittedFinal[0].agent, "claude");

  // Separate connection: Copilot HTTP/2 SSE
  const copilotWrite = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackLiteralInc("", "/chat/completions", 4),
        encodeHpackLiteralInc("", "api.githubcopilot.com", 1),
      ),
    ),
  );
  const copilotRead = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("content-type", "text/event-stream", 31),
        encodeHpackLiteralInc("x-request-id", "req_h2_cop_1"),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(
        `data: ${JSON.stringify({ model: "gpt-4.1", usage: { prompt_tokens: 88, completion_tokens: 19 } })}\n\ndata: [DONE]\n\n`,
      ),
    ),
  );
  parser.onTlsData({ dir: 0, pid: 501, connId: 1, data: copilotWrite, tsMs: t0 + 500, comm: "pi" });
  const copilotOut = parser.onTlsData({ dir: 1, pid: 501, connId: 1, data: copilotRead, tsMs: t0 + 610 });
  assert.equal(copilotOut.length, 1);
  assertAllowlistOnly(copilotOut[0]);
  assert.equal(copilotOut[0].provider, "github-copilot");
  assert.equal(copilotOut[0].model, "gpt-4.1");
  assert.equal(copilotOut[0].host, "api.githubcopilot.com");
  assert.equal(copilotOut[0].path, "/chat/completions");
  assert.equal(copilotOut[0].input_tokens, 88);
  assert.equal(copilotOut[0].output_tokens, 19);
  assert.equal(copilotOut[0].agent, "pi");
});

test("HTTP/2 + HPACK secret-canary non-leakage: auth, cookies, prompts, and completions never appear in JSONL", () => {
  const canaries = [
    "CANARY_H2_BEARER_TOKEN",
    "CANARY_H2_X_API_KEY",
    "CANARY_H2_REQ_COOKIE",
    "CANARY_H2_SET_COOKIE",
    "CANARY_H2_PROMPT_SECRET",
    "CANARY_H2_COMPLETION_SECRET",
  ];

  const parser = new LlmTapParser();
  const t0 = 1_765_600_000_000;

  const reqWire = concatBytes(
    HTTP2_PREFACE,
    makeFrame(FRAME_SETTINGS, 0, 0),
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackLiteralInc("", "/v1/messages", 4),
        encodeHpackLiteralInc("", "api.anthropic.com", 1),
        encodeHpackNeverIndexed("", `Bearer ${canaries[0]}`, 23), // authorization
        encodeHpackLiteralInc("x-api-key", canaries[1]),
        encodeHpackNeverIndexed("", `session=${canaries[2]}`, 32), // cookie
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(JSON.stringify({ model: "claude-sonnet-4-5", messages: [{ role: "user", content: canaries[4] }] })),
    ),
  );

  const respWire = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("content-type", "text/event-stream", 31),
        encodeHpackLiteralInc("", `sid=${canaries[3]}`, 55), // set-cookie
        encodeHpackLiteralInc("request-id", "req_h2_canary"),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(
        `data: ${JSON.stringify({ type: "content_block_delta", delta: { text: canaries[5] } })}\n\n` +
          `data: ${JSON.stringify({
            type: "message_start",
            message: { model: "claude-sonnet-4-5", usage: { input_tokens: 12, output_tokens: 7 } },
          })}\n\n` +
          `data: {"type":"message_stop"}\n\n`,
      ),
    ),
    makeFrame(FRAME_PING, 0, 0, new Uint8Array(8)),
    makeFrame(FRAME_RST_STREAM, 0, 99, new Uint8Array(4)),
  );

  parser.onTlsData({ dir: "write", pid: 600, connId: 1, data: reqWire, tsMs: t0, comm: "codex" });
  const records = parser.onTlsData({ dir: "read", pid: 600, connId: 1, data: respWire, tsMs: t0 + 90 });

  assert.equal(records.length, 1);
  assertAllowlistOnly(records[0]);
  const serialized = JSON.stringify(records[0]);
  for (const canary of canaries) {
    assert.ok(!serialized.includes(canary), `secret canary leaked into JSONL: ${canary}`);
  }
});

test("HTTP/2 multiplexed OpenRouter streams keep body generation IDs isolated", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_800_000_000;
  const id1 = "gen-1765000300-AbCdEf0123456789GhIjKlMnOpQrSt";
  const id3 = "gen-1765000400-ZyXwVu9876543210TsRqPoNmLkJiHg";

  const reqHdrs = (streamId) =>
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      streamId,
      concatBytes(
        encodeHpackIndexed(3), // :method POST
        encodeHpackLiteralInc("", "/api/v1/chat/completions", 4),
        encodeHpackLiteralInc("", "openrouter.ai:443", 1),
      ),
    );
  const write = concatBytes(
    HTTP2_PREFACE,
    makeFrame(FRAME_SETTINGS, 0, 0),
    reqHdrs(1),
    reqHdrs(3),
    reqHdrs(5),
  );
  assert.equal(parser.onTlsData({ dir: 0, pid: 700, connId: 1, data: write, tsMs: t0, comm: "pi" }).length, 0);

  const respHdrs = (streamId, contentType, extra = []) =>
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      streamId,
      concatBytes(
        encodeHpackIndexed(8), // :status 200
        encodeHpackLiteralInc("content-type", contentType, 31),
        ...extra,
      ),
    );

  const headersFrame = concatBytes(
    respHdrs(1, "text/event-stream"),
    respHdrs(3, "application/json", [encodeHpackLiteralInc("x-request-id", "hdr-h2-loses")]),
    respHdrs(5, "application/json", [encodeHpackLiteralInc("x-request-id", "hdr-h2-fallback")]),
  );
  assert.equal(parser.onTlsData({ dir: 1, pid: 700, connId: 1, data: headersFrame, tsMs: t0 + 20 }).length, 0);

  // Stream 3 finishes first, non-streaming, with both body ID and a header: body must win.
  const out3 = parser.onTlsData({
    dir: 1,
    pid: 700,
    connId: 1,
    data: makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      3,
      textEncoder.encode(
        JSON.stringify({
          id: id3,
          model: "deepseek/deepseek-v4.1-flash-1214",
          usage: { prompt_tokens: 40, completion_tokens: 8 },
        }),
      ),
    ),
    tsMs: t0 + 120,
  });
  assert.equal(out3.length, 1);
  assertAllowlistOnly(out3[0]);
  assert.equal(out3[0].provider, "openrouter");
  assert.equal(out3[0].request_id, id3);
  assert.equal(out3[0].input_tokens, 40);
  assert.equal(out3[0].path, "/api/v1/chat/completions");

  // Stream 5 has no body ID: falls back to its own header.
  const out5 = parser.onTlsData({
    dir: 1,
    pid: 700,
    connId: 1,
    data: makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      5,
      textEncoder.encode(
        JSON.stringify({
          model: "deepseek/deepseek-v4.1-flash-1214",
          usage: { prompt_tokens: 41, completion_tokens: 9 },
        }),
      ),
    ),
    tsMs: t0 + 160,
  });
  assert.equal(out5.length, 1);
  assertAllowlistOnly(out5[0]);
  assert.equal(out5[0].request_id, "hdr-h2-fallback");
  assert.equal(out5[0].input_tokens, 41);

  // Stream 1 is SSE; its first frame carries a different body ID, split across DATA frames.
  const sse =
    `data: ${JSON.stringify({ id: id1, model: "deepseek/deepseek-v4.1-flash-1214", choices: [{ delta: { content: "x" } }] })}\n\n` +
    `data: ${JSON.stringify({ model: "deepseek/deepseek-v4.1-flash-1214", usage: { prompt_tokens: 42, completion_tokens: 10 } })}\n\n` +
    `data: [DONE]\n\n`;
  const cut = Math.floor(sse.length / 2);
  assert.equal(
    parser.onTlsData({ dir: 1, pid: 700, connId: 1, data: makeFrame(FRAME_DATA, 0, 1, textEncoder.encode(sse.slice(0, cut))), tsMs: t0 + 200 }).length,
    0,
  );
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 700,
    connId: 1,
    data: makeFrame(FRAME_DATA, FLAG_END_STREAM, 1, textEncoder.encode(sse.slice(cut))),
    tsMs: t0 + 240,
  });
  assert.equal(out1.length, 1);
  assertAllowlistOnly(out1[0]);
  assert.equal(out1[0].request_id, id1);
  assert.equal(out1[0].input_tokens, 42);
  // The cut split the first SSE line, so the first complete data line parsed in the second DATA frame.
  assert.equal(out1[0].ttft_ms, 240);
});

test("HTTP/2 Bedrock ConverseStream AWS EventStream extracts tokens, model from path, and x-amzn-requestid", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_000_900_000;

  const makeEvFrame = (payloadObj, eventType) => {
    const payload = textEncoder.encode(JSON.stringify(payloadObj));
    const name = textEncoder.encode(":event-type");
    const val = textEncoder.encode(eventType);
    const hdrs = new Uint8Array(1 + name.length + 1 + 2 + val.length);
    let p = 0;
    hdrs[p++] = name.length;
    hdrs.set(name, p); p += name.length;
    hdrs[p++] = 7;
    hdrs[p++] = (val.length >> 8) & 0xff;
    hdrs[p++] = val.length & 0xff;
    hdrs.set(val, p);
    const totalLen = 12 + hdrs.length + payload.length + 4;
    const frame = new Uint8Array(totalLen);
    const dv = new DataView(frame.buffer);
    dv.setUint32(0, totalLen, false);
    dv.setUint32(4, hdrs.length, false);
    dv.setUint32(8, 0, false);
    frame.set(hdrs, 12);
    frame.set(payload, 12 + hdrs.length);
    dv.setUint32(totalLen - 4, 0, false);
    return frame;
  };

  const reqWire = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3), // :method POST
        encodeHpackIndexed(7), // :scheme https
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.anthropic.claude-sonnet-5-5/converse-stream", 4),
      ),
    ),
  );
  parser.onTlsData({ dir: 0, pid: 4001, connId: 7, data: reqWire, tsMs: t0, comm: "pi" });

  const respHdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(8), // :status 200
      encodeHpackLiteralInc("content-type", "application/vnd.amazon.eventstream", 31),
      encodeHpackLiteralInc("x-amzn-requestid", "amzn-req-converse-1"),
    ),
  );
  const f1 = makeEvFrame({ contentBlockDelta: { delta: { text: "secret text never stored" } } }, "contentBlockDelta");
  const f2 = makeEvFrame({
    usage: {
      inputTokens: 1200,
      outputTokens: 340,
      cacheReadInputTokens: 48000,
      cacheWriteInputTokens: 500,
    },
  }, "metadata");
  const evStream = concatBytes(f1, f2);
  const mid = Math.floor(evStream.length / 2);

  assert.equal(parser.onTlsData({ dir: 1, pid: 4001, connId: 7, data: respHdrs, tsMs: t0 + 100, comm: "pi" }).length, 0);
  assert.equal(parser.onTlsData({ dir: 1, pid: 4001, connId: 7, data: makeFrame(FRAME_DATA, 0, 1, evStream.subarray(0, mid)), tsMs: t0 + 180, comm: "pi" }).length, 0);
  const out = parser.onTlsData({ dir: 1, pid: 4001, connId: 7, data: makeFrame(FRAME_DATA, FLAG_END_STREAM, 1, evStream.subarray(mid)), tsMs: t0 + 900, comm: "pi" });

  assert.equal(out.length, 1);
  assertAllowlistOnly(out[0]);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].model, "global.anthropic.claude-sonnet-5-5");
  assert.equal(out[0].request_id, "amzn-req-converse-1");
  assert.equal(out[0].input_tokens, 1200);
  assert.equal(out[0].output_tokens, 340);
  assert.equal(out[0].cache_read_tokens, 48000);
  assert.equal(out[0].cache_write_tokens, 500);
  assert.equal(out[0].ttft_ms, 180);
  assert.equal(out[0].duration_ms, 900);
});

test("HpackDecoder skips unknown dynamic-table indices instead of aborting block", () => {
  const dec = new HpackDecoder();
  // Index 99 is not in static or dynamic table, followed by static :status 200 (8) and literal :authority.
  const block = concatBytes(
    encodeHpackIndexed(99),
    encodeHpackIndexed(8),
    encodeHpackLiteralInc(":authority", "daily-cloudcode-pa.googleapis.com", 1),
  );
  const headers = dec.decode(block);
  assert.deepEqual(headers, [
    [":status", "200"],
    [":authority", "daily-cloudcode-pa.googleapis.com"],
  ]);
});

test("persistent HTTP/2 connection survives >5m idle gap and prunes stale streams", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_000_000;

  // Turn 1: establish HTTP/2 connection
  parser.onTlsData({
    dir: 0,
    pid: 5001,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      HTTP2_PREFACE,
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS | FLAG_END_STREAM,
        1,
        concatBytes(
          encodeHpackIndexed(3),
          encodeHpackIndexed(7),
          encodeHpackLiteralInc(":authority", "daily-cloudcode-pa.googleapis.com", 1),
          encodeHpackLiteralInc(":path", "/v1internal:streamGenerateContent", 4),
        ),
      ),
    ),
    tsMs: t0,
  });
  const out1 = parser.onTlsData({
    dir: 1,
    pid: 5001,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS,
        1,
        concatBytes(encodeHpackIndexed(8), encodeHpackLiteralInc("content-type", "application/json", 31)),
      ),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        1,
        textEncoder.encode(JSON.stringify({ modelVersion: "gemini-4-neon", usageMetadata: { promptTokenCount: 100, candidatesTokenCount: 10 } })),
      ),
    ),
    tsMs: t0 + 100,
  });
  assert.equal(out1.length, 1);
  assert.equal(out1[0].provider, "antigravity");

  // Turn 2 arrives 6 minutes later (> IDLE_EVICT_MS = 300s) without a new HTTP/2 preface.
  const t1 = t0 + 360_000;
  parser.onTlsData({
    dir: 0,
    pid: 5001,
    connId: 1,
    comm: "agy",
    data: makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      3,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackIndexed(7),
        encodeHpackIndexed(62), // dynamic :authority
        encodeHpackIndexed(63), // dynamic :path
      ),
    ),
    tsMs: t1,
  });
  const out2 = parser.onTlsData({
    dir: 1,
    pid: 5001,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 3, encodeHpackIndexed(8)),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        3,
        textEncoder.encode(JSON.stringify({ modelVersion: "gemini-4-neon", usageMetadata: { promptTokenCount: 200, candidatesTokenCount: 20 } })),
      ),
    ),
    tsMs: t1 + 120,
  });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "antigravity");
  assert.equal(out2[0].input_tokens, 200);
});

test("BPF-truncated write-side DATA frame does not desync next HTTP/2 HEADERS", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_500_000;

  // Send preface + stream 1 HEADERS + truncated DATA frame (claims length=10000, only 50 bytes delivered).
  const req1Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(3),
      encodeHpackIndexed(7),
      encodeHpackLiteralInc(":authority", "daily-cloudcode-pa.googleapis.com", 1),
      encodeHpackLiteralInc(":path", "/v1internal:streamGenerateContent", 4),
    ),
  );
  const truncDataHdr = new Uint8Array(9 + 50);
  truncDataHdr[0] = 0x00;
  truncDataHdr[1] = 0x27;
  truncDataHdr[2] = 0x10; // 10000 bytes
  truncDataHdr[3] = FRAME_DATA;
  truncDataHdr[4] = 0x00;
  truncDataHdr[8] = 1; // stream 1

  parser.onTlsData({
    dir: 0,
    pid: 5002,
    connId: 1,
    comm: "agy",
    data: concatBytes(HTTP2_PREFACE, req1Hdrs, truncDataHdr),
    tsMs: t0,
  });

  // Next turn (stream 3) arrives cleanly with its HEADERS frame.
  parser.onTlsData({
    dir: 0,
    pid: 5002,
    connId: 1,
    comm: "agy",
    data: makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      3,
      concatBytes(encodeHpackIndexed(3), encodeHpackIndexed(7), encodeHpackIndexed(62), encodeHpackIndexed(63)),
    ),
    tsMs: t0 + 1000,
  });
  const out3 = parser.onTlsData({
    dir: 1,
    pid: 5002,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 3, encodeHpackIndexed(8)),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        3,
        textEncoder.encode(JSON.stringify({ modelVersion: "gemini-4-hydrogen", usageMetadata: { promptTokenCount: 333, candidatesTokenCount: 33 } })),
      ),
    ),
    tsMs: t0 + 1100,
  });
  assert.equal(out3.length, 1);
  assert.equal(out3[0].provider, "antigravity");
  assert.equal(out3[0].input_tokens, 333);
});

test("mid-stream HTTP/2 connection without preface auto-detects as http2", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_000_000;

  parser.onTlsData({
    dir: 0,
    pid: 5003,
    connId: 1,
    comm: "agy",
    data: makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      5,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackIndexed(7),
        encodeHpackLiteralInc(":authority", "daily-cloudcode-pa.googleapis.com", 1),
        encodeHpackLiteralInc(":path", "/v1internal:streamGenerateContent", 4),
      ),
    ),
    tsMs: t0,
  });
  const out = parser.onTlsData({
    dir: 1,
    pid: 5003,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 5, encodeHpackIndexed(8)),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        5,
        textEncoder.encode(JSON.stringify({ modelVersion: "gemini-4-neon", usageMetadata: { promptTokenCount: 444, candidatesTokenCount: 44 } })),
      ),
    ),
    tsMs: t0 + 150,
  });
  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].input_tokens, 444);
});

test("HTTP/2 response on stream without parsed request HEADERS inherits conn.lastHost", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_500_000;

  // Stream 1 sets conn.lastHost and conn.lastPath.
  parser.onTlsData({
    dir: 0,
    pid: 5004,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      HTTP2_PREFACE,
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS | FLAG_END_STREAM,
        1,
        concatBytes(
          encodeHpackIndexed(3),
          encodeHpackIndexed(7),
          encodeHpackLiteralInc(":authority", "daily-cloudcode-pa.googleapis.com", 1),
          encodeHpackLiteralInc(":path", "/v1internal:streamGenerateContent", 4),
        ),
      ),
    ),
    tsMs: t0,
  });
  // Stream 7 response arrives without any write-side HEADERS for stream 7.
  const out = parser.onTlsData({
    dir: 1,
    pid: 5004,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 7, encodeHpackIndexed(8)),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        7,
        textEncoder.encode(JSON.stringify({ modelVersion: "gemini-4-neon", usageMetadata: { promptTokenCount: 555, candidatesTokenCount: 55 } })),
      ),
    ),
    tsMs: t0 + 200,
  });
  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].input_tokens, 555);
});

test("mid-stream HTTP/2 SSE response without content-type or :authority recovers as antigravity for agy", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_600_000;

  const out = parser.onTlsData({
    dir: 1,
    pid: 5005,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      // :status: 200 (static idx 8) + unknown dynamic index 0xbe (standing in for content-type: text/event-stream)
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 3, new Uint8Array([0x88, 0xbe])),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        3,
        textEncoder.encode(
          'data: {"response":{"modelVersion":"gemini-4-hydrogen","usageMetadata":{"promptTokenCount":1200,"candidatesTokenCount":45}}}\n\n',
        ),
      ),
    ),
    tsMs: t0,
  });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].model, "gemini-4-hydrogen");
  assert.equal(out[0].input_tokens, 1200);
  assert.equal(out[0].output_tokens, 45);
});

test("mid-stream non-HTTP/1 write fragment does not permanently lock conn.protocol to http1", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_700_000;

  parser.onTlsData({
    dir: 0,
    pid: 5006,
    connId: 1,
    comm: "agy",
    data: textEncoder.encode('{"contents":[{"role":"user"}]}'),
    tsMs: t0,
  });

  const out = parser.onTlsData({
    dir: 1,
    pid: 5006,
    connId: 1,
    comm: "agy",
    data: concatBytes(
      makeFrame(FRAME_HEADERS, FLAG_END_HEADERS, 5, encodeHpackIndexed(8)),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        5,
        textEncoder.encode(
          'data: {"response":{"modelVersion":"gemini-4-hydrogen","usageMetadata":{"promptTokenCount":800,"candidatesTokenCount":30}}}\n\n',
        ),
      ),
    ),
    tsMs: t0 + 100,
  });

  assert.equal(parser.stats.http1Conns, 0);
  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].input_tokens, 800);
});

test("looksLikeHttp2Frame accepts large DATA frames (>16 KiB) and enforces RFC control-frame lengths", () => {
  // DATA frame with length = 65536 (0x010000), streamId = 3
  assert.equal(
    looksLikeHttp2Frame(new Uint8Array([0x01, 0x00, 0x00, FRAME_DATA, 0x00, 0x00, 0x00, 0x00, 0x03])),
    true,
  );
  // PING frame with length = 8, streamId = 0
  assert.equal(
    looksLikeHttp2Frame(new Uint8Array([0x00, 0x00, 0x08, FRAME_PING, 0x00, 0x00, 0x00, 0x00, 0x00])),
    true,
  );
  // PING frame with invalid length = 9
  assert.equal(
    looksLikeHttp2Frame(new Uint8Array([0x00, 0x00, 0x09, FRAME_PING, 0x00, 0x00, 0x00, 0x00, 0x00])),
    false,
  );
  // SETTINGS frame with invalid length = 7 (not a multiple of 6)
  assert.equal(
    looksLikeHttp2Frame(new Uint8Array([0x00, 0x00, 0x07, FRAME_SETTINGS, 0x00, 0x00, 0x00, 0x00, 0x00])),
    false,
  );
});

test("mid-turn HTTP/2 DATA frame without preceding response HEADERS emits SSE record", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_800_000;

  // Establish connection as HTTP/2 first.
  parser.onTlsData({
    dir: 0,
    pid: 5007,
    connId: 1,
    comm: "agy",
    data: HTTP2_PREFACE,
    tsMs: t0,
  });

  // Stream 9 DATA arrives with END_STREAM without prior HEADERS on stream 9.
  const out = parser.onTlsData({
    dir: 1,
    pid: 5007,
    connId: 1,
    comm: "agy",
    data: makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      9,
      textEncoder.encode(
        'data: {"response":{"modelVersion":"gemini-4-neon","usageMetadata":{"promptTokenCount":500,"candidatesTokenCount":20}}}\n\n',
      ),
    ),
    tsMs: t0 + 50,
  });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "antigravity");
  assert.equal(out[0].model, "gemini-4-neon");
  assert.equal(out[0].input_tokens, 500);
  assert.equal(out[0].output_tokens, 20);
});

test("HTTP/2 feedWrite resyncs after truncated DATA frame when next write starts with WINDOW_UPDATE + HEADERS", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_500_000;

  // Stream 1 HEADERS + truncated 16 KiB DATA frame (simulates BPF 4 KiB request cap).
  const req1Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(3), // :method POST
      encodeHpackLiteralInc("", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      encodeHpackLiteralInc("", "bedrock-runtime.us-east-1.amazonaws.com", 1),
    ),
  );
  const partialDataHeader = new Uint8Array(9 + 100);
  partialDataHeader[0] = 0x00;
  partialDataHeader[1] = 0x40; // length = 16384
  partialDataHeader[2] = 0x00;
  partialDataHeader[3] = FRAME_DATA;
  partialDataHeader[8] = 1; // stream 1

  parser.onTlsData({
    dir: "write",
    pid: 5008,
    connId: 1,
    comm: "pi",
    data: concatBytes(HTTP2_PREFACE, req1Hdrs, partialDataHeader),
    tsMs: t0,
  });

  // Next turn arrives coalesced as WINDOW_UPDATE (type 0x08) + stream 3 HEADERS.
  const winUpdate = makeFrame(0x08, 0, 0, new Uint8Array([0x00, 0x01, 0x00, 0x00]));
  const req3Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS | FLAG_END_STREAM,
    3,
    concatBytes(
      encodeHpackIndexed(3),
      encodeHpackLiteralInc("", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      encodeHpackLiteralInc("", "bedrock-runtime.us-east-1.amazonaws.com", 1),
    ),
  );
  parser.onTlsData({
    dir: "write",
    pid: 5008,
    connId: 1,
    comm: "pi",
    data: concatBytes(winUpdate, req3Hdrs),
    tsMs: t0 + 100,
  });

  // Stream 3 response arrives cleanly.
  const resp3Hdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    3,
    concatBytes(
      encodeHpackIndexed(8), // :status 200
      encodeHpackLiteralInc("x-amzn-requestid", "req-bedrock-h2-resync-3", 0),
      encodeHpackLiteralInc("content-type", "application/json", 31),
    ),
  );
  const resp3Body = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    3,
    textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 88, cacheReadInputTokens: 45000 } })),
  );
  const out = parser.onTlsData({
    dir: "read",
    pid: 5008,
    connId: 1,
    comm: "pi",
    data: concatBytes(resp3Hdrs, resp3Body),
    tsMs: t0 + 250,
  });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out[0].request_id, "req-bedrock-h2-resync-3");
  assert.equal(out[0].cache_read_tokens, 45000);
});

test("HTTP/2 readReader resyncs past desynced garbage bytes instead of stalling on bogus frame length", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_500_000;

  const req1 = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackIndexed(7),
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      ),
    ),
  );
  parser.onTlsData({ dir: "write", pid: 5009, connId: 1, comm: "pi", data: req1, tsMs: t0 });

  // Simulate a mid-stream desync where garbage payload bytes look like a 31,522-byte
  // frame of invalid type 0x74 ('t'), followed immediately by a valid stream 1 response.
  const garbage = Uint8Array.from([0x00, 0x7b, 0x22, 0x74, 0x65, 0x78, 0x74, 0x22, 0x3a, 0x22, 0x68, 0x69]);
  const respHdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(8),
      encodeHpackLiteralInc("x-amzn-requestid", "req-bedrock-read-resync-1", 0),
      encodeHpackLiteralInc("content-type", "application/json", 31),
    ),
  );
  const respBody = makeFrame(
    FRAME_DATA,
    FLAG_END_STREAM,
    1,
    textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 60, cacheReadInputTokens: 32000 } })),
  );

  const out = parser.onTlsData({
    dir: "read",
    pid: 5009,
    connId: 1,
    comm: "pi",
    data: concatBytes(garbage, respHdrs, respBody),
    tsMs: t0 + 100,
  });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out[0].request_id, "req-bedrock-read-resync-1");
  assert.equal(out[0].cache_read_tokens, 32000);
  assert.equal(parser.stats.h2ReadResyncs, 1);
});

test("HTTP/1.1 response arriving on mis-classified mid-stream http2 connection re-classifies to http1", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_600_000;

  // Mid-stream binary/chunk fragment whose first 9 bytes happen to look like an
  // HTTP/2 SETTINGS frame (length=0, type=4, streamId=0), causing an http2 guess.
  const bogusFrame = Uint8Array.from([0x00, 0x00, 0x00, 0x04, 0x00, 0x00, 0x00, 0x00, 0x00]);
  parser.onTlsData({ dir: "write", pid: 5010, connId: 1, comm: "pi", data: bogusFrame, tsMs: t0 });

  // Server replies with an HTTP/1.1 JSON response.
  const body = JSON.stringify({
    model: "claude-haiku-5.5",
    usage: { prompt_tokens: 1200, completion_tokens: 45 },
  });
  const resp =
    `HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nx-request-id: req-h1-reclass-1\r\nContent-Length: ${body.length}\r\n\r\n` +
    body;
  const out = parser.onTlsData({ dir: "read", pid: 5010, connId: 1, comm: "pi", data: resp, tsMs: t0 + 50 });

  assert.equal(out.length, 1);
  assert.equal(out[0].model, "claude-haiku-5.5");
  assert.equal(out[0].input_tokens, 1200);
  assert.equal(out[0].output_tokens, 45);
  assert.equal(parser.stats.h2ReadResyncs, 0);
});

test("HpackDecoder skips unknown dynamic-table nameIdx in literal headers instead of aborting block", () => {
  const dec = new HpackDecoder();
  // Literal with incremental indexing (01xxxxxx) referencing unknown dynamic index 70 (63 + 7),
  // followed by a valid literal content-type header.
  const block = concatBytes(
    Uint8Array.from([0x7f, 0x07, 0x03, 0x66, 0x6f, 0x6f]), // nameIdx=70, value="foo"
    encodeHpackLiteralInc("content-type", "application/vnd.amazon.eventstream", 31),
  );
  const headers = dec.decode(block);
  assert.deepEqual(headers, [["content-type", "application/vnd.amazon.eventstream"]]);
});

test("Bedrock /converse-stream HTTP/2 DATA decodes AWS EventStream even if response content-type is missing", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_001_700_000;

  parser.onTlsData({
    dir: "write",
    pid: 5011,
    connId: 1,
    comm: "pi",
    data: concatBytes(
      HTTP2_PREFACE,
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS | FLAG_END_STREAM,
        1,
        concatBytes(
          encodeHpackIndexed(3),
          encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
          encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
        ),
      ),
    ),
    tsMs: t0,
  });

  // Response HEADERS without content-type (simulating HPACK dynamic-table miss)
  const payload = textEncoder.encode(
    JSON.stringify({ usage: { inputTokens: 2, outputTokens: 88, cacheReadInputTokens: 28000 } }),
  );
  const name = textEncoder.encode(":event-type");
  const val = textEncoder.encode("metadata");
  const hdrs = new Uint8Array(1 + name.length + 1 + 2 + val.length);
  let p = 0;
  hdrs[p++] = name.length;
  hdrs.set(name, p);
  p += name.length;
  hdrs[p++] = 7;
  hdrs[p++] = (val.length >> 8) & 0xff;
  hdrs[p++] = val.length & 0xff;
  hdrs.set(val, p);
  const totalLen = 12 + hdrs.length + payload.length + 4;
  const meta = new Uint8Array(totalLen);
  const dv = new DataView(meta.buffer);
  dv.setUint32(0, totalLen, false);
  dv.setUint32(4, hdrs.length, false);
  dv.setUint32(8, 0, false);
  meta.set(hdrs, 12);
  meta.set(payload, 12 + hdrs.length);
  dv.setUint32(totalLen - 4, 0, false);
  const out = parser.onTlsData({
    dir: "read",
    pid: 5011,
    connId: 1,
    comm: "pi",
    data: concatBytes(
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS,
        1,
        concatBytes(encodeHpackIndexed(8), encodeHpackLiteralInc("x-amzn-requestid", "req-es-no-ct-1")),
      ),
      makeFrame(FRAME_DATA, FLAG_END_STREAM, 1, meta),
    ),
    tsMs: t0 + 100,
  });

  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out[0].cache_read_tokens, 28000);
  assert.equal(out[0].output_tokens, 88);
});

test("Bedrock HTTP/2 response with missing :authority is not suppressed as loopback and preserves lastModelPath", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_002_000_000;

  // Stream 1: :path present, :authority omitted (e.g. HPACK dynamic-table miss).
  const req1 = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3), // :method POST
        encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      ),
    ),
  );
  parser.onTlsData({ dir: "write", pid: 5012, connId: 1, comm: "pi", data: req1, tsMs: t0 });

  const resp1 = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("x-amzn-requestid", "req-bedrock-no-auth-1", 0),
        encodeHpackLiteralInc("content-type", "application/json", 31),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 77, cacheReadInputTokens: 31000 } })),
    ),
  );
  const out1 = parser.onTlsData({ dir: "read", pid: 5012, connId: 1, comm: "pi", data: resp1, tsMs: t0 + 100 });
  assert.equal(out1.length, 1);
  assert.equal(out1[0].provider, "bedrock");
  assert.equal(out1[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out1[0].output_tokens, 77);

  // Stream 3: drifted non-model :path should still recover conn.lastModelPath.
  const req3 = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS | FLAG_END_STREAM,
    3,
    concatBytes(encodeHpackIndexed(3), encodeHpackLiteralInc(":path", "/", 4)),
  );
  parser.onTlsData({ dir: "write", pid: 5012, connId: 1, comm: "pi", data: req3, tsMs: t0 + 200 });

  const resp3 = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      3,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("x-amzn-requestid", "req-bedrock-no-auth-3", 0),
        encodeHpackLiteralInc("content-type", "application/json", 31),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      3,
      textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 91, cacheReadInputTokens: 35000 } })),
    ),
  );
  const out3 = parser.onTlsData({ dir: "read", pid: 5012, connId: 1, comm: "pi", data: resp3, tsMs: t0 + 300 });
  assert.equal(out3.length, 1);
  assert.equal(out3[0].provider, "bedrock");
  assert.equal(out3[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out3[0].output_tokens, 91);
});

test("reused SSL* connId with a new HTTP/2 preface resets HPACK and h2FinalizedStreams cleanly", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_003_000_000;

  const makeBedrockTurn = (reqId, outTok) => ({
    req: concatBytes(
      HTTP2_PREFACE,
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS | FLAG_END_STREAM,
        1,
        concatBytes(
          encodeHpackIndexed(3),
          encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
          encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
        ),
      ),
    ),
    resp: concatBytes(
      makeFrame(
        FRAME_HEADERS,
        FLAG_END_HEADERS,
        1,
        concatBytes(
          encodeHpackIndexed(8),
          encodeHpackLiteralInc("x-amzn-requestid", reqId, 0),
          encodeHpackLiteralInc("content-type", "application/json", 31),
        ),
      ),
      makeFrame(
        FRAME_DATA,
        FLAG_END_STREAM,
        1,
        textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: outTok, cacheReadInputTokens: 25000 } })),
      ),
    ),
  });

  // First HTTP/2 connection on (pid=5013, connId=42), stream 1.
  const turn1 = makeBedrockTurn("req-reuse-1", 64);
  parser.onTlsData({ dir: "write", pid: 5013, connId: 42, comm: "pi", data: turn1.req, tsMs: t0 });
  const out1 = parser.onTlsData({ dir: "read", pid: 5013, connId: 42, comm: "pi", data: turn1.resp, tsMs: t0 + 100 });
  assert.equal(out1.length, 1);
  assert.equal(out1[0].output_tokens, 64);

  // Second HTTP/2 connection reusing the exact same SSL* connId=42 and streamId=1.
  const turn2 = makeBedrockTurn("req-reuse-2", 99);
  parser.onTlsData({ dir: "write", pid: 5013, connId: 42, comm: "pi", data: turn2.req, tsMs: t0 + 500 });
  const out2 = parser.onTlsData({ dir: "read", pid: 5013, connId: 42, comm: "pi", data: turn2.resp, tsMs: t0 + 600 });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "bedrock");
  assert.equal(out2[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out2[0].output_tokens, 99);
});

test("cross-protocol SSL* reuse: HTTP/1.1 -> HTTP/2 flushes pending HTTP/1.1 once and emits Bedrock HTTP/2", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_004_000_000;

  // First connection on (pid=5020, connId=77): HTTP/1.1 Copilot turn left open in body (no closing chunk).
  const req1 =
    "POST /chat/completions HTTP/1.1\r\n" +
    "Host: api.githubcopilot.com\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  const resp1 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: text/event-stream\r\n" +
    "Transfer-Encoding: chunked\r\n\r\n" +
    '4c\r\ndata: {"model":"claude-haiku-5.5","usage":{"prompt_tokens":10,"completion_tokens":5}}\n\n\r\n';

  parser.onTlsData({ dir: "write", pid: 5020, connId: 77, comm: "pi", data: req1, tsMs: t0 });
  const mid = parser.onTlsData({ dir: "read", pid: 5020, connId: 77, comm: "pi", data: resp1, tsMs: t0 + 50 });
  assert.equal(mid.length, 0);

  // Reused SSL* connId=77 now starts a brand-new HTTP/2 Bedrock connection.
  const h2Req = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      ),
    ),
  );
  const h2Resp = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("x-amzn-requestid", "req-h1-to-h2", 0),
        encodeHpackLiteralInc("content-type", "application/json", 31),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 111, cacheReadInputTokens: 21200 } })),
    ),
  );

  // Switching to HTTP/2 flushes the pending HTTP/1.1 turn exactly once.
  const flushed = parser.onTlsData({ dir: "write", pid: 5020, connId: 77, comm: "pi", data: h2Req, tsMs: t0 + 200 });
  assert.equal(flushed.length, 1);
  assert.equal(flushed[0].provider, "github-copilot");
  assert.equal(flushed[0].model, "claude-haiku-5.5");

  const out2 = parser.onTlsData({ dir: "read", pid: 5020, connId: 77, comm: "pi", data: h2Resp, tsMs: t0 + 300 });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "bedrock");
  assert.equal(out2[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(out2[0].output_tokens, 111);
  assert.equal(parser.stats.emitted, 2);
});

test("cross-protocol SSL* reuse: fragmented HTTP/2 preface on HTTP/1.1 connId transitions cleanly", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_004_100_000;

  // Completed HTTP/1.1 connection on (pid=5021, connId=88).
  const req1 =
    "POST /chat/completions HTTP/1.1\r\n" +
    "Host: api.githubcopilot.com\r\n" +
    "Content-Length: 2\r\n\r\n{}";
  const body1 = JSON.stringify({ model: "claude-haiku-5.5", usage: { prompt_tokens: 12, completion_tokens: 4 } });
  const resp1 =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: application/json\r\n" +
    `Content-Length: ${body1.length}\r\n\r\n${body1}`;
  parser.onTlsData({ dir: "write", pid: 5021, connId: 88, comm: "pi", data: req1, tsMs: t0 });
  const out1 = parser.onTlsData({ dir: "read", pid: 5021, connId: 88, comm: "pi", data: resp1, tsMs: t0 + 50 });
  assert.equal(out1.length, 1);

  // Reused connId=88 writes the 24-byte HTTP/2 preface split across two writes.
  const p1 = HTTP2_PREFACE.subarray(0, 14);
  const p2 = concatBytes(
    HTTP2_PREFACE.subarray(14),
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.1-sol/converse-stream", 4),
      ),
    ),
  );
  const h2Resp = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("x-amzn-requestid", "req-frag-preface", 0),
        encodeHpackLiteralInc("content-type", "application/json", 31),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      FLAG_END_STREAM,
      1,
      textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 61, cacheReadInputTokens: 16127 } })),
    ),
  );

  assert.equal(parser.onTlsData({ dir: "write", pid: 5021, connId: 88, comm: "pi", data: p1, tsMs: t0 + 200 }).length, 0);
  assert.equal(parser.onTlsData({ dir: "write", pid: 5021, connId: 88, comm: "pi", data: p2, tsMs: t0 + 205 }).length, 0);
  const out2 = parser.onTlsData({ dir: "read", pid: 5021, connId: 88, comm: "pi", data: h2Resp, tsMs: t0 + 300 });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "bedrock");
  assert.equal(out2[0].model, "global.openai.gpt-6.1-sol");
  assert.equal(out2[0].output_tokens, 61);
  assert.equal(parser.stats.emitted, 2);
});

test("cross-protocol SSL* reuse: HTTP/2 -> HTTP/1.1 flushes open H2 stream once with zero h2WriteResyncs", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_004_200_000;

  // Open HTTP/2 Bedrock stream on (pid=5022, connId=99) without END_STREAM yet.
  const h2Req = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.openai.gpt-6.2-sol/converse-stream", 4),
      ),
    ),
  );
  const h2RespNoEnd = concatBytes(
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS,
      1,
      concatBytes(
        encodeHpackIndexed(8),
        encodeHpackLiteralInc("x-amzn-requestid", "req-h2-to-h1", 0),
        encodeHpackLiteralInc("content-type", "application/json", 31),
      ),
    ),
    makeFrame(
      FRAME_DATA,
      0,
      1,
      textEncoder.encode(JSON.stringify({ usage: { inputTokens: 2, outputTokens: 48, cacheReadInputTokens: 23666 } })),
    ),
  );

  parser.onTlsData({ dir: "write", pid: 5022, connId: 99, comm: "pi", data: h2Req, tsMs: t0 });
  const mid = parser.onTlsData({ dir: "read", pid: 5022, connId: 99, comm: "pi", data: h2RespNoEnd, tsMs: t0 + 50 });
  assert.equal(mid.length, 0);

  // Reused SSL* connId=99 now sends a fragmented HTTP/1.1 request line to Copilot.
  const flushed = parser.onTlsData({ dir: "write", pid: 5022, connId: 99, comm: "pi", data: "POST /chat/completions", tsMs: t0 + 200 });
  assert.equal(flushed.length, 1);
  assert.equal(flushed[0].provider, "bedrock");
  assert.equal(flushed[0].model, "global.openai.gpt-6.2-sol");
  assert.equal(flushed[0].output_tokens, 48);

  parser.onTlsData({
    dir: "write",
    pid: 5022,
    connId: 99,
    comm: "pi",
    data: " HTTP/1.1\r\nHost: api.githubcopilot.com\r\nContent-Length: 2\r\n\r\n{}",
    tsMs: t0 + 202,
  });
  const h1Body = JSON.stringify({ model: "claude-sonnet-5.5", usage: { prompt_tokens: 50, completion_tokens: 20 } });
  const h1Resp =
    "HTTP/1.1 200 OK\r\n" +
    "Content-Type: application/json\r\n" +
    `Content-Length: ${h1Body.length}\r\n\r\n${h1Body}`;
  const out2 = parser.onTlsData({ dir: "read", pid: 5022, connId: 99, comm: "pi", data: h1Resp, tsMs: t0 + 300 });
  assert.equal(out2.length, 1);
  assert.equal(out2[0].provider, "github-copilot");
  assert.equal(out2[0].model, "claude-sonnet-5.5");
  assert.equal(out2[0].output_tokens, 20);
  assert.equal(parser.stats.h2WriteResyncs, 0);
  assert.equal(parser.stats.emitted, 2);
});

test("HTTP/2 Bedrock InvokeModelWithResponseStream does not finalize prematurely on message_start input_tokens", () => {
  const parser = new LlmTapParser();
  const t0 = 1_765_003_000_000;

  const makeChunkEvFrame = (innerObj) => {
    const b64 = Buffer.from(JSON.stringify(innerObj), "utf8").toString("base64");
    const payload = textEncoder.encode(JSON.stringify({ bytes: b64 }));
    const name = textEncoder.encode(":event-type");
    const val = textEncoder.encode("chunk");
    const hdrs = new Uint8Array(1 + name.length + 1 + 2 + val.length);
    let p = 0;
    hdrs[p++] = name.length;
    hdrs.set(name, p); p += name.length;
    hdrs[p++] = 7;
    hdrs[p++] = (val.length >> 8) & 0xff;
    hdrs[p++] = val.length & 0xff;
    hdrs.set(val, p);
    const totalLen = 12 + hdrs.length + payload.length + 4;
    const frame = new Uint8Array(totalLen);
    const dv = new DataView(frame.buffer);
    dv.setUint32(0, totalLen, false);
    dv.setUint32(4, hdrs.length, false);
    dv.setUint32(8, 0, false);
    frame.set(hdrs, 12);
    frame.set(payload, 12 + hdrs.length);
    dv.setUint32(totalLen - 4, 0, false);
    return frame;
  };

  const reqWire = concatBytes(
    HTTP2_PREFACE,
    makeFrame(
      FRAME_HEADERS,
      FLAG_END_HEADERS | FLAG_END_STREAM,
      1,
      concatBytes(
        encodeHpackIndexed(3),
        encodeHpackIndexed(7),
        encodeHpackLiteralInc(":authority", "bedrock-runtime.us-east-1.amazonaws.com", 1),
        encodeHpackLiteralInc(":path", "/model/global.anthropic.claude-opus-4-6-v1/invoke-with-response-stream", 4),
      ),
    ),
  );
  parser.onTlsData({ dir: 0, pid: 4002, connId: 17, data: reqWire, tsMs: t0, comm: "pi" });

  const respHdrs = makeFrame(
    FRAME_HEADERS,
    FLAG_END_HEADERS,
    1,
    concatBytes(
      encodeHpackIndexed(8),
      encodeHpackLiteralInc("content-type", "application/vnd.amazon.eventstream", 31),
      encodeHpackLiteralInc("x-amzn-requestid", "amzn-req-invoke-1"),
    ),
  );
  assert.equal(parser.onTlsData({ dir: 1, pid: 4002, connId: 17, data: respHdrs, tsMs: t0 + 100, comm: "pi" }).length, 0);

  // Frame 1: message_start has input_tokens > 0 and output_tokens: 1, without endStream.
  const f1 = makeChunkEvFrame({
    type: "message_start",
    message: { model: "claude-opus-4-6-v1", usage: { input_tokens: 500, output_tokens: 1 } },
  });
  const mid1 = parser.onTlsData({ dir: 1, pid: 4002, connId: 17, data: makeFrame(FRAME_DATA, 0, 1, f1), tsMs: t0 + 150, comm: "pi" });
  assert.equal(mid1.length, 0, "must not finalize on message_start token count");

  // Frame 2: message_delta with final output_tokens=2150, still without endStream.
  const f2 = makeChunkEvFrame({
    type: "message_delta",
    usage: { output_tokens: 2150 },
  });
  const mid2 = parser.onTlsData({ dir: 1, pid: 4002, connId: 17, data: makeFrame(FRAME_DATA, 0, 1, f2), tsMs: t0 + 4900, comm: "pi" });
  assert.equal(mid2.length, 0, "must not finalize before message_stop or END_STREAM");

  // Frame 3: message_stop finalizes the stream even before END_STREAM.
  const f3 = makeChunkEvFrame({
    type: "message_stop",
    "amazon-bedrock-invocationMetrics": { inputTokenCount: 500, outputTokenCount: 2150 },
  });
  const out = parser.onTlsData({ dir: 1, pid: 4002, connId: 17, data: makeFrame(FRAME_DATA, 0, 1, f3), tsMs: t0 + 5000, comm: "pi" });
  assert.equal(out.length, 1);
  assert.equal(out[0].provider, "bedrock");
  assert.equal(out[0].input_tokens, 500);
  assert.equal(out[0].output_tokens, 2150);
  assert.equal(out[0].ttft_ms, 150);
  assert.equal(out[0].duration_ms, 5000);
});
