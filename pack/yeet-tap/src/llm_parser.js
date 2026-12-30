// Pure ES module for reassembling HTTP/1.1 + HTTP/2 TLS streams (chunked/SSE/DATA)
// and emitting strictly allowlisted, content-free schema v1 JSONL records.
// Zero yeet:* imports and zero external dependencies.

import {
  HTTP2_PREFACE,
  Http2Connection,
  isHttp2PrefacePrefix,
  looksLikeHttp2Frame,
  startsWithHttp2Preface,
} from "./http2.js";
import { StreamingInflate } from "./inflate.js";

export const MAX_CONN_BUFFER_BYTES = 256 * 1024; // 256 KiB per-connection cap
export const IDLE_EVICT_MS = 300_000; // 5 minutes (covers long reasoning/thinking pauses)
export const HTTP2_IDLE_EVICT_MS = 4 * 60 * 60 * 1000; // 4 hours for persistent HTTP/2 connections

export const DEFAULT_AGENTS = Object.freeze([
  "claude",
  "codex",
  "gemini",
  "agy",
  "opencode",
  "pi",
  "aider",
  "cursor",
  "windsurf",
  "cline",
  "roo",
  "goose",
  "amp",
  "copilot",
  "zed",
  "continue",
  "cody",
]);

export const ALLOWED_PROVIDERS = new Set([
  "anthropic",
  "openai",
  "bedrock",
  "gemini",
  "antigravity",
  "openrouter",
  "deepseek",
  "metamuse",
  "github-copilot",
  "unknown",
]);

export const ALLOWLIST_KEYS = Object.freeze([
  "schema_version",
  "at_ms",
  "provider",
  "model",
  "request_id",
  "input_tokens",
  "output_tokens",
  "cache_read_tokens",
  "cache_write_tokens",
  "reasoning_tokens",
  "ttft_ms",
  "duration_ms",
  "http_status",
  "host",
  "path",
  "pid",
  "ppid",
  "comm",
  "agent",
  "cwd",
  "truncated",
]);

const HTTP_REQ_LINE_RE = /^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+\S+\s+HTTP\/1\.[01]\r\n/;

const REQUEST_ID_HEADERS = [
  "request-id",
  "x-request-id",
  "x-amzn-requestid",
  "x-goog-request-id",
  "x-openrouter-request-id",
];

// OpenRouter returns its generation ID as the top-level response-body id (gen- plus current suffix,
// or the documented historical gen_<ULID> form). Accept only that bounded shape; reject, never trim or slice.
const OPENROUTER_GENERATION_ID_RE = /^gen[-_][A-Za-z0-9][A-Za-z0-9-]{0,123}$/;

function isOpenRouterGenerationId(value) {
  return typeof value === "string" && value.length <= 128 && OPENROUTER_GENERATION_ID_RE.test(value);
}

export function parseAgentsList(text) {
  const set = new Set();
  if (typeof text !== "string") return set;
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.replace(/#.*$/, "").trim().toLowerCase();
    if (line) set.add(line);
  }
  return set;
}

const textEncoder = new TextEncoder();

function toUtf8String(chunk) {
  if (typeof chunk === "string") return chunk;
  if (chunk instanceof Uint8Array) {
    return new TextDecoder("utf-8", { fatal: false }).decode(chunk);
  }
  if (chunk && typeof chunk === "object" && typeof chunk.length === "number") {
    return new TextDecoder("utf-8", { fatal: false }).decode(Uint8Array.from(chunk));
  }
  return "";
}

function toLatin1String(chunk) {
  const bytes = toUint8Array(chunk);
  let out = "";
  for (let i = 0; i < bytes.length; i++) {
    out += String.fromCharCode(bytes[i]);
  }
  return out;
}

function latin1ToBytes(str) {
  const out = new Uint8Array(str.length);
  for (let i = 0; i < str.length; i++) {
    out[i] = str.charCodeAt(i) & 0xff;
  }
  return out;
}

const B64_LOOKUP = (() => {
  const table = new Int16Array(128).fill(-1);
  const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  for (let i = 0; i < chars.length; i++) table[chars.charCodeAt(i)] = i;
  return table;
})();

function decodeBase64ToUtf8(b64) {
  if (typeof b64 !== "string" || !b64) return "";
  const out = [];
  let acc = 0;
  let bits = 0;
  for (let i = 0; i < b64.length; i++) {
    const c = b64.charCodeAt(i);
    if (c === 61) break; // '='
    if (c >= 128) continue;
    const v = B64_LOOKUP[c];
    if (v < 0) continue;
    acc = (acc << 6) | v;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out.push((acc >> bits) & 0xff);
    }
  }
  return toUtf8String(new Uint8Array(out));
}

function toUint8Array(chunk) {
  if (chunk instanceof Uint8Array) return chunk;
  if (typeof chunk === "string") return textEncoder.encode(chunk);
  if (chunk && typeof chunk === "object" && typeof chunk.length === "number") {
    return Uint8Array.from(chunk);
  }
  return new Uint8Array(0);
}

function concatBytes(a, b) {
  if (a.length === 0) return b;
  if (b.length === 0) return a;
  const out = new Uint8Array(a.length + b.length);
  out.set(a, 0);
  out.set(b, a.length);
  return out;
}

function sanitizeHost(rawHost) {
  if (!rawHost) return "";
  let h = String(rawHost).trim();
  const atIdx = h.lastIndexOf("@");
  if (atIdx >= 0) h = h.slice(atIdx + 1);
  const slashIdx = h.indexOf("/");
  if (slashIdx >= 0) h = h.slice(0, slashIdx);
  const qIdx = h.indexOf("?");
  if (qIdx >= 0) h = h.slice(0, qIdx);
  // Strip optional :port (IPv6 bracketed or host:port)
  if (h.startsWith("[")) {
    const endBracket = h.indexOf("]");
    if (endBracket >= 0) h = h.slice(0, endBracket + 1);
  } else {
    const colonIdx = h.indexOf(":");
    if (colonIdx >= 0) h = h.slice(0, colonIdx);
  }
  return h.slice(0, 255).toLowerCase();
}

function sanitizePath(rawTarget) {
  if (!rawTarget) return "";
  let p = String(rawTarget).trim();
  // Handle absolute-form URI if present
  if (p.startsWith("http://") || p.startsWith("https://")) {
    const schemeEnd = p.indexOf("://");
    const slash = p.indexOf("/", schemeEnd + 3);
    p = slash >= 0 ? p.slice(slash) : "/";
  }
  const qIdx = p.indexOf("?");
  if (qIdx >= 0) p = p.slice(0, qIdx);
  return p.slice(0, 256);
}

export function detectProvider(host, path, headers = {}) {
  const h = (host || "").toLowerCase();
  const p = (path || "").toLowerCase();

  if (h.includes("anthropic.com") || h === "api.anthropic.com") return "anthropic";
  if (h.includes("githubcopilot.com") || p.startsWith("/provider/github-copilot")) return "github-copilot";
  if (h.includes("openrouter.ai")) return "openrouter";
  if (h.includes("deepseek.com")) return "deepseek";
  if (h.includes("metamuse.ai") || h.includes("metamuse")) return "metamuse";
  if (h.includes("cloudcode-pa.googleapis.com") || h.includes("antigravity")) return "antigravity";
  if (
    h.includes("generativelanguage.googleapis.com") ||
    h.includes("aiplatform.googleapis.com") ||
    p.includes(":generatecontent") ||
    p.includes(":streamgeneratecontent")
  ) {
    return "gemini";
  }
  if (
    (h.includes("bedrock") && h.includes("amazonaws.com")) ||
    Boolean(headers["x-amzn-requestid"]) ||
    /^\/model\/[^/]+\/(invoke|converse)/.test(p)
  ) {
    return "bedrock";
  }
  if (h.includes("openai.com") || h.includes("chatgpt.com")) return "openai";
  if (p.startsWith("/v1/messages")) return "anthropic";
  if (p.startsWith("/v1/chat/completions") || p.startsWith("/v1/responses")) return "openai";
  return "unknown";
}

function extractModelFromPath(provider, path) {
  if (!path) return "";
  if (provider === "bedrock") {
    const m = path.match(/^\/model\/([^/]+)\//);
    if (m) {
      try {
        return decodeURIComponent(m[1]).slice(0, 128);
      } catch {
        return m[1].slice(0, 128);
      }
    }
  }
  if (provider === "gemini" || provider === "antigravity") {
    const m = path.match(/\/models\/([^/:]+):/);
    if (m) return m[1].slice(0, 128);
  }
  return "";
}

function nonNegInt(v) {
  if (typeof v !== "number" || !Number.isFinite(v) || v < 0) return 0;
  return Math.trunc(v);
}

function extractEventStreamEventType(hdrBytes) {
  let pos = 0;
  while (pos + 2 <= hdrBytes.length) {
    const nameLen = hdrBytes[pos++];
    if (pos + nameLen + 1 > hdrBytes.length) break;
    const name = toLatin1String(hdrBytes.subarray(pos, pos + nameLen));
    pos += nameLen;
    const valType = hdrBytes[pos++];
    if (valType === 7) {
      if (pos + 2 > hdrBytes.length) break;
      const valLen = (hdrBytes[pos] << 8) | hdrBytes[pos + 1];
      pos += 2;
      if (pos + valLen > hdrBytes.length) break;
      if (name === ":event-type") {
        return toLatin1String(hdrBytes.subarray(pos, pos + valLen));
      }
      pos += valLen;
    } else if (valType === 0 || valType === 1) {
      // bool true/false: 0 bytes
    } else if (valType === 2) {
      pos += 1;
    } else if (valType === 3) {
      pos += 2;
    } else if (valType === 4) {
      pos += 4;
    } else if (valType === 5 || valType === 8) {
      pos += 8;
    } else if (valType === 6) {
      if (pos + 2 > hdrBytes.length) break;
      const valLen = (hdrBytes[pos] << 8) | hdrBytes[pos + 1];
      pos += 2 + valLen;
    } else if (valType === 9) {
      pos += 16;
    } else {
      break;
    }
  }
  return "";
}

function extractUsageFromObject(obj, state) {
  if (!obj || typeof obj !== "object") return;

  if (typeof obj.model === "string" && obj.model.trim()) {
    state.model = obj.model.trim().slice(0, 128);
  } else if (typeof obj.modelVersion === "string" && obj.modelVersion.trim()) {
    state.model = obj.modelVersion.trim().slice(0, 128);
  }

  // Anthropic message_start: { type: "message_start", message: { model, usage } }
  if (obj.message && typeof obj.message === "object") {
    extractUsageFromObject(obj.message, state);
  }

  // OpenAI Responses API: { type: "response.completed", response: { model, usage } }
  if (obj.type === "message_stop" || obj.type === "response.completed") {
    state.eventStreamDone = true;
  }
  if (obj.response && typeof obj.response === "object") {
    extractUsageFromObject(obj.response, state);
  }

  // Bedrock ConverseStream metadata event: { metadata: { usage: { ... } } }
  if (obj.metadata && typeof obj.metadata === "object") {
    if (obj.metadata.usage && typeof obj.metadata.usage === "object") {
      state.eventStreamDone = true;
    }
    extractUsageFromObject(obj.metadata, state);
  }

  // Bedrock InvokeModelWithResponseStream base64-wrapped JSON chunk: { bytes: "<b64>" }
  if (typeof obj.bytes === "string" && obj.bytes.length > 0 && obj.bytes.length <= 262144) {
    const decoded = decodeBase64ToUtf8(obj.bytes);
    if (decoded && decoded.trim().startsWith("{")) {
      try {
        extractUsageFromObject(JSON.parse(decoded), state);
      } catch {
        // Ignore truncated or non-JSON inner chunk.
      }
    }
  }

  // Bedrock InvokeModel invocation metrics fallback
  const metrics = obj["amazon-bedrock-invocationMetrics"];
  if (metrics && typeof metrics === "object") {
    state.eventStreamDone = true;
    if (state.inputTokens === 0 && metrics.inputTokenCount != null) {
      state.inputTokens = nonNegInt(metrics.inputTokenCount);
    }
    if (state.outputTokens === 0 && metrics.outputTokenCount != null) {
      state.outputTokens = nonNegInt(metrics.outputTokenCount);
    }
  }

  // Gemini usageMetadata
  if (obj.usageMetadata && typeof obj.usageMetadata === "object") {
    const u = obj.usageMetadata;
    if (u.promptTokenCount != null) state.inputTokens = nonNegInt(u.promptTokenCount);
    if (u.candidatesTokenCount != null) state.outputTokens = nonNegInt(u.candidatesTokenCount);
    if (u.cachedContentTokenCount != null) state.cacheReadTokens = nonNegInt(u.cachedContentTokenCount);
    if (u.thoughtsTokenCount != null) state.reasoningTokens = nonNegInt(u.thoughtsTokenCount);
  }

  // Standard usage object (Anthropic, OpenAI, Bedrock, OpenRouter, DeepSeek, MetaMuse)
  if (obj.usage && typeof obj.usage === "object") {
    const u = obj.usage;

    // Input tokens
    if (u.input_tokens != null) state.inputTokens = nonNegInt(u.input_tokens);
    else if (u.prompt_tokens != null) state.inputTokens = nonNegInt(u.prompt_tokens);
    else if (u.inputTokens != null) state.inputTokens = nonNegInt(u.inputTokens);

    // Output tokens
    if (u.output_tokens != null) state.outputTokens = nonNegInt(u.output_tokens);
    else if (u.completion_tokens != null) state.outputTokens = nonNegInt(u.completion_tokens);
    else if (u.outputTokens != null) state.outputTokens = nonNegInt(u.outputTokens);

    // Cache read tokens
    if (u.cache_read_input_tokens != null) {
      state.cacheReadTokens = nonNegInt(u.cache_read_input_tokens);
    } else if (u.cacheReadInputTokens != null) {
      state.cacheReadTokens = nonNegInt(u.cacheReadInputTokens);
    } else if (u.prompt_cache_hit_tokens != null) {
      state.cacheReadTokens = nonNegInt(u.prompt_cache_hit_tokens);
    } else if (u.prompt_tokens_details && u.prompt_tokens_details.cached_tokens != null) {
      state.cacheReadTokens = nonNegInt(u.prompt_tokens_details.cached_tokens);
    } else if (u.input_tokens_details && u.input_tokens_details.cached_tokens != null) {
      state.cacheReadTokens = nonNegInt(u.input_tokens_details.cached_tokens);
    }

    // Cache write tokens
    if (u.cache_creation_input_tokens != null) {
      state.cacheWriteTokens = nonNegInt(u.cache_creation_input_tokens);
    } else if (u.cacheWriteInputTokens != null) {
      state.cacheWriteTokens = nonNegInt(u.cacheWriteInputTokens);
    }

    // Reasoning tokens
    if (u.reasoning_tokens != null) {
      state.reasoningTokens = nonNegInt(u.reasoning_tokens);
    } else if (u.completion_tokens_details && u.completion_tokens_details.reasoning_tokens != null) {
      state.reasoningTokens = nonNegInt(u.completion_tokens_details.reasoning_tokens);
    } else if (u.output_tokens_details && u.output_tokens_details.reasoning_tokens != null) {
      state.reasoningTokens = nonNegInt(u.output_tokens_details.reasoning_tokens);
    }
  }
}

function createRequestState(tsMs) {
  return {
    phase: "headers", // headers | body | done
    buf: "",
    method: "",
    path: "",
    host: "",
    contentLength: 0,
    chunked: false,
    bodyRemaining: 0,
    startedAtMs: tsMs,
  };
}

function createResponseState() {
  return {
    phase: "headers", // headers | body | done
    buf: "",
    status: 0,
    headerRequestId: "",
    bodyGenerationId: "",
    contentType: "",
    isSse: false,
    chunked: false,
    chunkedDesynced: false,
    chunkState: "size", // size | data | crlf | trailers
    chunkRemaining: 0,
    contentLength: null,
    bodyBytesSeen: 0,
    bodyBuf: "",
    sseTail: "",
    isEventStream: false,
    eventStreamBuf: new Uint8Array(0),
    eventStreamDone: false,
    contentEncoding: "",
    inflater: null,
    firstSseDataAtMs: null,
    lastByteAtMs: null,
    model: "",
    inputTokens: 0,
    outputTokens: 0,
    cacheReadTokens: 0,
    cacheWriteTokens: 0,
    reasoningTokens: 0,
    truncated: false,
    streamDone: false,
  };
}

function captureTopLevelGenerationId(resp, obj) {
  if (resp.bodyGenerationId || !obj || typeof obj !== "object" || Array.isArray(obj)) return;
  if (!Object.prototype.hasOwnProperty.call(obj, "id")) return;
  if (isOpenRouterGenerationId(obj.id)) {
    resp.bodyGenerationId = obj.id;
  }
}

function isExplicitLoopbackHost(host) {
  if (!host) return false;
  const h = String(host).toLowerCase();
  return h === "127.0.0.1" || h === "localhost" || h === "::1" || h === "[::1]";
}

function isLoopbackHost(host) {
  if (!host) return true;
  return isExplicitLoopbackHost(host);
}

// Go `go test` binaries end in `.test` (or `.tes` when truncated to Linux's 15-byte TASK_COMM_LEN,
// e.g. `wirebridged.tes`). When they talk to local httptest mock servers on loopback without
// belonging to a real agent process tree, never emit them as real LLM wire usage.
function isLocalTestBinary(comm) {
  const c = String(comm || "").toLowerCase();
  return c.endsWith(".test") || (c.length === 15 && c.endsWith(".tes"));
}

function buildAllowlistedRecord(conn, req, resp, procMeta) {
  if (!procMeta.agent && isLoopbackHost(req.host) && isLocalTestBinary(procMeta.comm)) {
    return null;
  }
  const providerRaw = detectProvider(req.host, req.path, resp._headersForDetect || {});
  let provider = ALLOWED_PROVIDERS.has(providerRaw) ? providerRaw : "unknown";
  if (provider === "bedrock" && isExplicitLoopbackHost(req.host) && !String(req.path || "").startsWith("/provider/")) {
    return null;
  }
  if (provider === "unknown" && (procMeta.agent === "agy" || procMeta.comm.toLowerCase() === "agy")) {
    provider = "antigravity";
  }
  const model = (resp.model || extractModelFromPath(provider, req.path) || "").trim().slice(0, 128);
  const scopedOpenRouter =
    provider === "openrouter" && req.path === "/api/v1/chat/completions" && isOpenRouterGenerationId(resp.bodyGenerationId);
  const requestId = scopedOpenRouter ? resp.bodyGenerationId : (resp.headerRequestId || "").slice(0, 128);

  // Standalone Go *.test binaries talking to fake TLS mock transports (e.g. spoofed
  // Host: api.openai.com or unknown host with no x-request-id) are unit tests, not
  // real paid LLM calls. Real OpenAI endpoints always emit x-request-id on 2xx responses.
  if (!procMeta.agent && isLocalTestBinary(procMeta.comm) && !requestId && (provider === "unknown" || provider === "openai")) {
    return null;
  }

  const hasTokens =
    resp.inputTokens > 0 ||
    resp.outputTokens > 0 ||
    resp.cacheReadTokens > 0 ||
    resp.cacheWriteTokens > 0 ||
    resp.reasoningTokens > 0;

  if (!hasTokens && resp.status < 400) {
    return null;
  }
  if (!model) {
    return null;
  }

  const atMs = Math.trunc(req.startedAtMs);
  if (!(atMs > 0)) return null;

  const ttftMs =
    (resp.isSse || resp.isEventStream) && resp.firstSseDataAtMs !== null
      ? Math.max(0, Math.trunc(resp.firstSseDataAtMs - req.startedAtMs))
      : null;
  const durationMs =
    resp.lastByteAtMs !== null
      ? Math.max(0, Math.trunc(resp.lastByteAtMs - req.startedAtMs))
      : null;

  // Strictly construct allowlist-only object.
  return {
    schema_version: 1,
    at_ms: atMs,
    provider,
    model,
    request_id: requestId,
    input_tokens: resp.inputTokens,
    output_tokens: resp.outputTokens,
    cache_read_tokens: resp.cacheReadTokens,
    cache_write_tokens: resp.cacheWriteTokens,
    reasoning_tokens: resp.reasoningTokens,
    ttft_ms: ttftMs,
    duration_ms: durationMs,
    http_status: resp.status,
    host: req.host,
    path: req.path,
    pid: Math.max(0, Math.trunc(conn.pid)),
    ppid: Math.max(0, Math.trunc(procMeta.ppid)),
    comm: (procMeta.comm || "").slice(0, 64),
    agent: (procMeta.agent || "").slice(0, 64),
    cwd: (conn.cwd || "").slice(0, 512),
    truncated: Boolean(conn.truncated || resp.truncated),
  };
}

export class LlmTapParser {
  constructor(options = {}) {
    this.agents =
      options.agents instanceof Set
        ? options.agents
        : Array.isArray(options.agents)
          ? new Set(options.agents.map((a) => String(a).trim().toLowerCase()).filter(Boolean))
          : new Set(DEFAULT_AGENTS);
    this.maxConnBufferBytes = options.maxConnBufferBytes ?? MAX_CONN_BUFFER_BYTES;
    this.maxSseLineBytes =
      options.maxSseLineBytes ??
      (options.maxConnBufferBytes != null ? options.maxConnBufferBytes : 1024 * 1024);
    this.idleEvictMs = options.idleEvictMs ?? IDLE_EVICT_MS;
    this.http2IdleEvictMs = options.http2IdleEvictMs ?? HTTP2_IDLE_EVICT_MS;
    this.procs = new Map(); // pid -> { ppid, comm }
    this.conns = new Map(); // `${pid}:${connId}` -> connState
    this.stats = {
      emitted: 0,
      dropNoTokens: 0,
      dropNoModel: 0,
      dropBadTs: 0,
      chunkInvalidSize: 0,
      keepAliveResyncs: 0,
      bpfTruncatedReads: 0,
      sseLineTruncated: 0,
      dropNoTokensLlm: 0,
      dropEnc: {},
      idleEvictedInBody: 0,
      http1Conns: 0,
      http2Conns: 0,
      h2ReadResyncs: 0,
      h2WriteResyncs: 0,
      dropNoModelProv: {},
      bedrockDrops: { noTokens: 0, noModel: 0, nonEventStream: 0 },
      esCorrupt: 0,
    };
  }

  onProcessFork({ pid, ppid, comm }) {
    if (pid > 0) {
      this.procs.set(pid, {
        ppid: ppid > 0 ? ppid : 0,
        comm: (comm || "").trim().slice(0, 64),
      });
    }
  }

  onProcessExec({ pid, ppid, comm }) {
    if (pid > 0) {
      const existing = this.procs.get(pid);
      this.procs.set(pid, {
        ppid: ppid > 0 ? ppid : existing?.ppid ?? 0,
        comm: (comm || existing?.comm || "").trim().slice(0, 64),
      });
    }
  }

  onProcessExit({ pid }) {
    if (pid > 0) {
      this.procs.delete(pid);
    }
  }

  resolveProcess(pid, fallbackPpid = 0, fallbackComm = "") {
    const entry = this.procs.get(pid);
    const liveComm = (fallbackComm || "").trim().slice(0, 64);
    const comm = liveComm || (entry?.comm || "").trim().slice(0, 64);
    const ppid = entry?.ppid ?? (fallbackPpid > 0 ? fallbackPpid : 0);
    if (pid > 0 && liveComm) {
      // Seed or refresh proc_tree from live group-leader comm so pre-existing
      // parent processes (started before tap attach) and renamed processes (node -> pi)
      // attribute both themselves and any children walking up proc_tree.
      if (entry) {
        if (entry.comm !== liveComm) entry.comm = liveComm;
        if (!entry.ppid && fallbackPpid > 0) entry.ppid = fallbackPpid;
      } else {
        this.procs.set(pid, { ppid: fallbackPpid > 0 ? fallbackPpid : 0, comm: liveComm });
      }
    }

    let agent = "";
    let curPid = pid;
    let curComm = comm;
    const visited = new Set();

    for (let depth = 0; depth < 32 && curPid > 0; depth++) {
      if (visited.has(curPid)) break;
      visited.add(curPid);

      const p = this.procs.get(curPid);
      const name = (depth === 0 ? curComm : p?.comm || "").toLowerCase();
      if (name && this.agents.has(name)) {
        agent = name;
        break;
      }
      const nextPid = p?.ppid ?? (depth === 0 ? ppid : 0);
      if (!nextPid || nextPid === curPid) break;
      curPid = nextPid;
    }

    return { ppid, comm, agent };
  }

  evictIdle(nowMs, emitted = null) {
    let evicted = 0;
    for (const [key, conn] of this.conns.entries()) {
      if (conn.protocol === "http2") {
        for (const streamId of Array.from(conn.h2Streams.keys())) {
          const stream = conn.h2Streams.get(streamId);
          const streamIdleMs = nowMs - (stream?.lastActivityMs ?? conn.lastActivityMs);
          if (streamIdleMs > this.idleEvictMs) {
            if (emitted && stream && stream.resp && stream.resp.phase === "body") {
              this.stats.idleEvictedInBody++;
              this._finalizeHttp2Stream(conn, streamId, emitted);
            } else {
              conn.h2Streams.delete(streamId);
            }
          }
        }
        if (nowMs - conn.lastActivityMs > this.http2IdleEvictMs && conn.h2Streams.size === 0) {
          this.conns.delete(key);
          evicted++;
        }
        continue;
      }
      if (nowMs - conn.lastActivityMs > this.idleEvictMs) {
        if (emitted && conn.activeResp && conn.activeResp.phase === "body") {
          this.stats.idleEvictedInBody++;
          this._finalizeResponse(conn, emitted);
        }
        this.conns.delete(key);
        evicted++;
      }
    }
    return evicted;
  }

  _getOrCreateConn(pid, connId, tsMs, ppid, comm, cwd) {
    const key = `${pid}:${connId}`;
    let conn = this.conns.get(key);
    if (!conn) {
      conn = {
        key,
        pid,
        connId,
        ppid: ppid || 0,
        comm: comm || "",
        cwd: cwd || "",
        truncated: false,
        lastActivityMs: tsMs,
        protocol: null, // null | "http1" | "http2"
        prefaceBuf: new Uint8Array(0),
        pendingReadChunks: [],
        pendingReadBytes: 0,
        reqQueue: [],
        activeReq: null,
        activeResp: null,
        h2: null,
        h2Streams: new Map(),
        h2FinalizedStreams: new Set(),
        lastHost: "",
        lastPath: "",
        lastModelPath: "",
      };
      this.conns.set(key, conn);
    } else {
      conn.lastActivityMs = tsMs;
      if (ppid > 0 && !conn.ppid) conn.ppid = ppid;
      if (comm && !conn.comm) conn.comm = comm;
      if (cwd && !conn.cwd) conn.cwd = cwd;
    }
    return conn;
  }

  _resetConnForProtocolSwitch(conn, nextProtocol, emitted) {
    if (conn.protocol === "http2") {
      for (const streamId of Array.from(conn.h2Streams.keys())) {
        const stream = conn.h2Streams.get(streamId);
        if (stream && stream.resp && stream.resp.phase === "body") {
          this._finalizeHttp2Stream(conn, streamId, emitted);
        }
      }
    } else if (conn.protocol === "http1" && conn.activeResp && conn.activeResp.phase === "body") {
      this._finalizeResponse(conn, emitted);
    }
    conn.truncated = false;
    conn.prefaceBuf = new Uint8Array(0);
    conn.pendingReadChunks = [];
    conn.pendingReadBytes = 0;
    conn.reqQueue = [];
    conn.activeReq = null;
    conn.activeResp = null;
    conn.h2Streams.clear();
    if (conn.h2FinalizedStreams) conn.h2FinalizedStreams.clear();
    conn.lastHost = "";
    conn.lastPath = "";
    conn.lastModelPath = "";
    conn.protocol = nextProtocol;
    if (nextProtocol === "http2") {
      conn.h2 = new Http2Connection({ maxBufferBytes: this.maxConnBufferBytes });
      this.stats.http2Conns++;
    } else {
      conn.h2 = null;
      this.stats.http1Conns++;
    }
  }

  _feedExistingProtocolWrite(conn, bytes, tsMs, emitted) {
    if (conn.protocol === "http2") {
      const preview = toLatin1String(bytes.subarray(0, Math.min(bytes.length, 32)));
      if (/^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) \//.test(preview)) {
        this._resetConnForProtocolSwitch(conn, "http1", emitted);
        this._feedRequest(conn, toLatin1String(bytes), tsMs);
        return emitted;
      }
      this._feedHttp2Write(conn, bytes, tsMs);
      return emitted;
    }
    this._feedRequest(conn, toLatin1String(bytes), tsMs);
    return emitted;
  }

  /**
   * Feed one TLS read or write event.
   * @param {object} event
   * @param {"write"|"read"|0|1} event.dir - 0/"write" for TLS write, 1/"read" for TLS read
   * @param {number} event.pid
   * @param {number|string} event.connId
   * @param {string|Uint8Array} event.data
   * @param {number} event.tsMs - Unix epoch ms
   * @param {number} [event.ppid]
   * @param {string} [event.comm]
   * @param {string} [event.cwd]
   * @param {boolean} [event.truncated]
   * @returns {Array<object>} Emitted allowlisted schema v1 records
   */
  onTlsData(event) {
    const tsMs = event.tsMs;
    const pid = event.pid || 0;
    const connId = event.connId ?? 0;
    const isWrite = event.dir === 0 || event.dir === "write";

    const emitted = [];
    this.evictIdle(tsMs, emitted);

    const conn = this._getOrCreateConn(pid, connId, tsMs, event.ppid, event.comm, event.cwd);
    if (event.truncated) {
      conn.truncated = true;
      if (!isWrite) this.stats.bpfTruncatedReads++;
    }
    if (conn.protocol === "http1" || conn.protocol === "http2") {
      if (isWrite) {
        const bytes = toUint8Array(event.data);
        if (conn.prefaceBuf.length > 0) {
          const combined = concatBytes(conn.prefaceBuf, bytes);
          if (combined.length < HTTP2_PREFACE.length) {
            if (isHttp2PrefacePrefix(combined)) {
              conn.prefaceBuf = combined;
              return emitted;
            }
            conn.prefaceBuf = new Uint8Array(0);
            return this._feedExistingProtocolWrite(conn, combined, tsMs, emitted);
          }
          conn.prefaceBuf = new Uint8Array(0);
          if (startsWithHttp2Preface(combined)) {
            this._resetConnForProtocolSwitch(conn, "http2", emitted);
            const rest = combined.subarray(HTTP2_PREFACE.length);
            if (rest.length > 0) {
              this._feedHttp2Write(conn, rest, tsMs);
            }
            return emitted;
          }
          return this._feedExistingProtocolWrite(conn, combined, tsMs, emitted);
        }
        if (startsWithHttp2Preface(bytes)) {
          this._resetConnForProtocolSwitch(conn, "http2", emitted);
          const rest = bytes.subarray(HTTP2_PREFACE.length);
          if (rest.length > 0) {
            this._feedHttp2Write(conn, rest, tsMs);
          }
          return emitted;
        }
        if (bytes.length >= 4 && bytes.length < HTTP2_PREFACE.length && isHttp2PrefacePrefix(bytes)) {
          conn.prefaceBuf = bytes.slice();
          return emitted;
        }
        return this._feedExistingProtocolWrite(conn, bytes, tsMs, emitted);
      }

      if (conn.protocol === "http1") {
        const text = toLatin1String(event.data);
        this._feedResponse(conn, text, tsMs, emitted);
        if (
          event.truncated &&
          conn.activeResp &&
          conn.activeResp.phase === "body" &&
          conn.activeResp.chunked &&
          conn.activeResp.isSse
        ) {
          conn.activeResp.truncated = true;
          conn.activeResp.chunkedDesynced = true;
          conn.activeResp.buf = "";
        }
        return emitted;
      }

      const bytes = toUint8Array(event.data);
      this._feedHttp2Read(conn, bytes, tsMs, emitted);
      return emitted;
    }

    // Protocol not yet determined: auto-detect HTTP/2 preface vs HTTP/1.x.
    if (!isWrite) {
      const textPreview = toLatin1String(event.data);
      if (textPreview.startsWith("HTTP/1.")) {
        conn.protocol = "http1";
        this.stats.http1Conns++;
        for (const pending of conn.pendingReadChunks) {
          this._feedResponse(conn, toLatin1String(pending.bytes), pending.tsMs, emitted);
        }
        conn.pendingReadChunks = [];
        conn.pendingReadBytes = 0;
        this._feedResponse(conn, textPreview, tsMs, emitted);
      } else {
        const bytes = toUint8Array(event.data);
        if (looksLikeHttp2Frame(bytes)) {
          conn.protocol = "http2";
          this.stats.http2Conns++;
          conn.h2 = new Http2Connection({ maxBufferBytes: this.maxConnBufferBytes });
          for (const pending of conn.pendingReadChunks) {
            this._feedHttp2Read(conn, pending.bytes, pending.tsMs, emitted);
          }
          conn.pendingReadChunks = [];
          conn.pendingReadBytes = 0;
          this._feedHttp2Read(conn, bytes, tsMs, emitted);
          return emitted;
        }
        if (conn.pendingReadBytes + bytes.length <= this.maxConnBufferBytes) {
          conn.pendingReadChunks.push({ bytes, tsMs });
          conn.pendingReadBytes += bytes.length;
        }
      }
      return emitted;
    }

    const bytes = toUint8Array(event.data);
    conn.prefaceBuf = concatBytes(conn.prefaceBuf, bytes);

    if (conn.prefaceBuf.length < HTTP2_PREFACE.length) {
      if (!isHttp2PrefacePrefix(conn.prefaceBuf)) {
        if (looksLikeHttp2Frame(conn.prefaceBuf)) {
          conn.protocol = "http2";
          this.stats.http2Conns++;
          conn.h2 = new Http2Connection({ maxBufferBytes: this.maxConnBufferBytes });
          const initBytes = conn.prefaceBuf;
          conn.prefaceBuf = new Uint8Array(0);
          this._feedHttp2Write(conn, initBytes, tsMs);
          for (const pending of conn.pendingReadChunks) {
            this._feedHttp2Read(conn, pending.bytes, pending.tsMs, emitted);
          }
          conn.pendingReadChunks = [];
          conn.pendingReadBytes = 0;
          return emitted;
        }
        const text = toLatin1String(conn.prefaceBuf);
        conn.prefaceBuf = new Uint8Array(0);
        if (/^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) /.test(text)) {
          conn.protocol = "http1";
          this.stats.http1Conns++;
          this._feedRequest(conn, text, tsMs);
          for (const pending of conn.pendingReadChunks) {
            this._feedResponse(conn, toLatin1String(pending.bytes), pending.tsMs, emitted);
          }
          conn.pendingReadChunks = [];
          conn.pendingReadBytes = 0;
        }
      }
      return emitted;
    }

    if (startsWithHttp2Preface(conn.prefaceBuf)) {
      conn.protocol = "http2";
      this.stats.http2Conns++;
      conn.h2 = new Http2Connection({ maxBufferBytes: this.maxConnBufferBytes });
      const rest = conn.prefaceBuf.subarray(HTTP2_PREFACE.length);
      conn.prefaceBuf = new Uint8Array(0);
      if (rest.length > 0) {
        this._feedHttp2Write(conn, rest, tsMs);
      }
      for (const pending of conn.pendingReadChunks) {
        this._feedHttp2Read(conn, pending.bytes, pending.tsMs, emitted);
      }
      conn.pendingReadChunks = [];
      conn.pendingReadBytes = 0;
    } else if (looksLikeHttp2Frame(conn.prefaceBuf)) {
      conn.protocol = "http2";
      this.stats.http2Conns++;
      conn.h2 = new Http2Connection({ maxBufferBytes: this.maxConnBufferBytes });
      const initBytes = conn.prefaceBuf;
      conn.prefaceBuf = new Uint8Array(0);
      this._feedHttp2Write(conn, initBytes, tsMs);
      for (const pending of conn.pendingReadChunks) {
        this._feedHttp2Read(conn, pending.bytes, pending.tsMs, emitted);
      }
      conn.pendingReadChunks = [];
      conn.pendingReadBytes = 0;
    } else {
      const text = toLatin1String(conn.prefaceBuf);
      conn.prefaceBuf = new Uint8Array(0);
      if (/^(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) /.test(text)) {
        conn.protocol = "http1";
        this.stats.http1Conns++;
        this._feedRequest(conn, text, tsMs);
        for (const pending of conn.pendingReadChunks) {
          this._feedResponse(conn, toLatin1String(pending.bytes), pending.tsMs, emitted);
        }
        conn.pendingReadChunks = [];
        conn.pendingReadBytes = 0;
      }
    }
    return emitted;
  }

  /**
   * Flush/close a connection (e.g. EOF or process exit) for non-chunked/non-Content-Length responses.
   */
  onConnClose(pid, connId) {
    const key = `${pid}:${connId}`;
    const conn = this.conns.get(key);
    if (!conn) return [];
    const emitted = [];
    if (conn.protocol === "http2") {
      for (const streamId of Array.from(conn.h2Streams.keys())) {
        const stream = conn.h2Streams.get(streamId);
        if (stream && stream.resp && stream.resp.phase === "body") {
          this._finalizeHttp2Stream(conn, streamId, emitted);
        }
      }
    } else if (conn.activeResp && conn.activeResp.phase === "body") {
      this._finalizeResponse(conn, emitted);
    }
    this.conns.delete(key);
    return emitted;
  }

  _feedHttp2Write(conn, bytes, tsMs) {
    const beforeResyncs = conn.h2.writeReader.resyncs;
    const events = conn.h2.feedWrite(bytes, tsMs);
    if (conn.h2.writeReader.resyncs > beforeResyncs) {
      this.stats.h2WriteResyncs += conn.h2.writeReader.resyncs - beforeResyncs;
    }
    for (const ev of events) {
      if (ev.kind === "headers") {
        if (conn.h2FinalizedStreams) conn.h2FinalizedStreams.delete(ev.streamId);
        let stream = conn.h2Streams.get(ev.streamId);
        if (!stream) {
          stream = { req: createRequestState(ev.tsMs), resp: null, lastActivityMs: ev.tsMs };
          conn.h2Streams.set(ev.streamId, stream);
        }
        stream.lastActivityMs = ev.tsMs;
        const req = stream.req;
        for (const [rawName, rawVal] of ev.headers) {
          const k = rawName.toLowerCase();
          if (k === ":method") {
            req.method = rawVal.toUpperCase();
          } else if (k === ":path") {
            req.path = sanitizePath(rawVal);
          } else if (k === ":authority") {
            req.host = sanitizeHost(rawVal);
          } else if (k === "host" && !req.host) {
            req.host = sanitizeHost(rawVal);
          }
          // All other headers (authorization, x-api-key, cookie, etc.) are dropped immediately.
        }
        if (req.host) conn.lastHost = req.host;
        if (req.path) {
          conn.lastPath = req.path;
          if (/^\/model\/[^/]+\//.test(req.path) || /\/models\/[^/:]+:/.test(req.path)) {
            conn.lastModelPath = req.path;
          }
        }
        req.phase = ev.endStream ? "done" : "body";
      } else if (ev.kind === "data") {
        // Request DATA bodies (prompts/messages) are discarded immediately.
        const stream = conn.h2Streams.get(ev.streamId);
        if (stream) {
          stream.lastActivityMs = ev.tsMs;
          if (ev.endStream) {
            stream.req.phase = "done";
          }
        }
      } else if (ev.kind === "rst_stream") {
        const stream = conn.h2Streams.get(ev.streamId);
        if (stream && (!stream.resp || stream.resp.phase !== "body")) {
          conn.h2Streams.delete(ev.streamId);
        }
      }
    }
  }

  _feedHttp2Read(conn, bytes, tsMs, emitted) {
    // If an HTTP/1.x connection was mis-classified as HTTP/2 mid-stream from a
    // write fragment that happened to match looksLikeHttp2Frame(), flip the
    // parser's protocol label back to HTTP/1 as soon as "HTTP/1." arrives.
    if (
      conn.h2Streams.size === 0 &&
      conn.h2.readReader.buf.length === 0 &&
      bytes.length >= 7 &&
      bytes[0] === 0x48 && // 'H'
      bytes[1] === 0x54 && // 'T'
      bytes[2] === 0x54 && // 'T'
      bytes[3] === 0x50 && // 'P'
      bytes[4] === 0x2f && // '/'
      bytes[5] === 0x31 && // '1'
      bytes[6] === 0x2e    // '.'
    ) {
      conn.protocol = "http1";
      conn.h2 = null;
      this.stats.http1Conns++;
      this._feedResponse(conn, toLatin1String(bytes), tsMs, emitted);
      return;
    }
    const beforeResyncs = conn.h2.readReader.resyncs;
    const events = conn.h2.feedRead(bytes, tsMs);
    if (conn.h2.readReader.resyncs > beforeResyncs) {
      this.stats.h2ReadResyncs += conn.h2.readReader.resyncs - beforeResyncs;
    }
    for (const ev of events) {
      if (conn.h2FinalizedStreams && conn.h2FinalizedStreams.has(ev.streamId)) {
        continue;
      }
      let stream = conn.h2Streams.get(ev.streamId);
      if (ev.kind === "headers") {
        if (!stream) {
          stream = { req: createRequestState(ev.tsMs), resp: null, lastActivityMs: ev.tsMs };
          conn.h2Streams.set(ev.streamId, stream);
        }
        stream.lastActivityMs = ev.tsMs;
        if (!stream.resp) {
          const resp = createResponseState();
          resp.lastByteAtMs = ev.tsMs;
          resp._headersForDetect = {};
          for (const [rawName, rawVal] of ev.headers) {
            const k = rawName.toLowerCase();
            if (k === ":status") {
              resp.status = Number.parseInt(rawVal, 10) || 0;
            } else if (REQUEST_ID_HEADERS.includes(k) && !resp.headerRequestId) {
              resp.headerRequestId = rawVal.slice(0, 128);
              resp._headersForDetect[k] = true;
            } else if (k === "content-type") {
              resp.contentType = rawVal.toLowerCase();
              if (resp.contentType.includes("text/event-stream")) {
                resp.isSse = true;
              } else if (resp.contentType.includes("vnd.amazon.eventstream")) {
                resp.isEventStream = true;
              }
            } else if (k === "content-encoding") {
              resp.contentEncoding = rawVal.toLowerCase().split(",")[0].trim();
              if (resp.contentEncoding === "gzip" || resp.contentEncoding === "x-gzip") {
                resp.inflater = new StreamingInflate("gzip");
              } else if (resp.contentEncoding === "deflate") {
                resp.inflater = new StreamingInflate("deflate");
              }
            }
            // Set-Cookie and other headers are dropped immediately.
          }
          resp.phase = "body";
          stream.resp = resp;
        } else {
          // Trailers
          stream.resp.lastByteAtMs = ev.tsMs;
          for (const [rawName, rawVal] of ev.headers) {
            const k = rawName.toLowerCase();
            if (REQUEST_ID_HEADERS.includes(k) && !stream.resp.headerRequestId) {
              stream.resp.headerRequestId = rawVal.slice(0, 128);
              stream.resp._headersForDetect[k] = true;
            }
          }
        }
        if (ev.endStream) {
          this._finalizeHttp2Stream(conn, ev.streamId, emitted);
        }
      } else if (ev.kind === "data") {
        if (!stream) {
          stream = { req: createRequestState(ev.tsMs), resp: null, lastActivityMs: ev.tsMs };
          conn.h2Streams.set(ev.streamId, stream);
        }
        if (!stream.resp) {
          const resp = createResponseState();
          resp.lastByteAtMs = ev.tsMs;
          resp._headersForDetect = {};
          resp.phase = "body";
          stream.resp = resp;
        }
        stream.lastActivityMs = ev.tsMs;
        const resp = stream.resp;
        resp.lastByteAtMs = ev.tsMs;
        resp.bodyBytesSeen += ev.payload.length;
        if (!resp.isEventStream && !resp.contentType && resp.status < 400) {
          const p = (stream.req.path || conn.lastPath || conn.lastModelPath || "").toLowerCase();
          if (p.includes("/converse-stream") || p.includes("/invoke-with-response-stream")) {
            resp.isEventStream = true;
          } else if (ev.payload.length >= 24 && ev.payload[0] === 0x00 && ev.payload[1] === 0x00) {
            const preview = toLatin1String(ev.payload.subarray(12, Math.min(ev.payload.length, 96)));
            if (preview.includes(":event-type") || preview.includes(":message-type")) {
              resp.isEventStream = true;
            }
          }
        }
        if (resp.isEventStream) {
          this._processEventStreamBytes(resp, ev.payload, ev.tsMs);
          if (ev.endStream || resp.eventStreamDone) {
            this._finalizeHttp2Stream(conn, ev.streamId, emitted);
          }
        } else {
          const chunk = toLatin1String(ev.payload);
          this._processBodyChunk(resp, chunk, ev.tsMs);
          if (ev.endStream) {
            this._finalizeHttp2Stream(conn, ev.streamId, emitted);
          }
        }
      } else if (ev.kind === "rst_stream") {
        if (stream && stream.resp && stream.resp.phase === "body") {
          this._finalizeHttp2Stream(conn, ev.streamId, emitted);
        } else {
          conn.h2Streams.delete(ev.streamId);
        }
      }
    }
  }

  _finalizeHttp2Stream(conn, streamId, emitted) {
    const stream = conn.h2Streams.get(streamId);
    if (!stream || !stream.resp) return;
    const { req, resp } = stream;
    if (!req.host && conn.lastHost) req.host = conn.lastHost;
    if (!req.path && conn.lastPath) req.path = conn.lastPath;
    if (
      conn.lastModelPath &&
      !(/^\/model\/[^/]+\//.test(req.path || "") || /\/models\/[^/:]+:/.test(req.path || ""))
    ) {
      req.path = conn.lastModelPath;
    }
    resp.phase = "done";

    if (conn.h2 && (conn.h2.writeReader.truncated || conn.h2.readReader.truncated)) {
      conn.truncated = true;
    }

    if (resp.isSse && resp.sseTail.trim()) {
      this._processSseChunk(resp, "\n", resp.lastByteAtMs ?? Date.now());
    } else if (!resp.isSse && !resp.isEventStream && resp.bodyBuf.trim()) {
      try {
        const obj = JSON.parse(toUtf8String(latin1ToBytes(resp.bodyBuf)));
        captureTopLevelGenerationId(resp, obj);
        extractUsageFromObject(obj, resp);
      } catch {
        // Truncated or non-JSON error body; ignore parse error.
      }
    }

    const procMeta = this.resolveProcess(conn.pid, conn.ppid, conn.comm);
    const record = buildAllowlistedRecord(conn, req, resp, procMeta);
    if (record) {
      this.stats.emitted++;
      emitted.push(record);
    } else {
      this._countDrop(req, resp);
    }

    conn.h2Streams.delete(streamId);
    if (conn.h2FinalizedStreams) {
      if (conn.h2FinalizedStreams.size >= 64) {
        conn.h2FinalizedStreams.clear();
      }
      conn.h2FinalizedStreams.add(streamId);
    }
    conn.truncated = false;
  }

  _feedRequest(conn, text, tsMs) {
    let pos = 0;
    while (pos < text.length) {
      if (!conn.activeReq || conn.activeReq.phase === "done") {
        conn.activeReq = createRequestState(tsMs);
      }
      const req = conn.activeReq;

      if (req.phase === "headers") {
        const remainingCap = this.maxConnBufferBytes - req.buf.length;
        const slice = text.slice(pos, pos + Math.max(0, remainingCap));
        req.buf += slice;
        pos += slice.length;

        const hdrEnd = req.buf.indexOf("\r\n\r\n");
        if (hdrEnd < 0) {
          if (req.buf.length >= this.maxConnBufferBytes) {
            // Discard oversized header buffer safely.
            req.buf = req.buf.slice(-4096);
          }
          break;
        }

        const headerBlock = req.buf.slice(0, hdrEnd);
        const leftover = req.buf.slice(hdrEnd + 4);
        req.buf = "";

        const lines = headerBlock.split("\r\n");
        const reqLine = lines[0] || "";
        const parts = reqLine.split(" ");
        req.method = (parts[0] || "").toUpperCase();
        req.path = sanitizePath(parts[1] || "");

        for (let i = 1; i < lines.length; i++) {
          const colon = lines[i].indexOf(":");
          if (colon <= 0) continue;
          const k = lines[i].slice(0, colon).trim().toLowerCase();
          const v = lines[i].slice(colon + 1).trim();
          if (k === "host") {
            req.host = sanitizeHost(v);
          } else if (k === "content-length") {
            const cl = Number.parseInt(v, 10);
            if (Number.isFinite(cl) && cl >= 0) req.contentLength = cl;
          } else if (k === "transfer-encoding" && v.toLowerCase().includes("chunked")) {
            req.chunked = true;
          }
          // All other headers (Authorization, x-api-key, Cookie, etc.) are dropped immediately.
        }

        // Enqueue request metadata as soon as headers are complete so truncated
        // large prompt bodies (>4 KiB request cap) never drop host/path/provider/timing.
        conn.reqQueue.push(req);
        req.bodyRemaining = req.contentLength;
        req.phase = req.bodyRemaining > 0 || req.chunked ? "body" : "done";
        if (req.phase === "done") {
          conn.activeReq = null;
          // Only re-inject leftover when there is no body to skip (e.g. pipelined GET).
          if (leftover.length > 0) {
            text = leftover + text.slice(pos);
            pos = 0;
          }
        } else {
          // Discard any request-body bytes in this write without re-scanning them.
          if (!req.chunked && leftover.length >= req.bodyRemaining) {
            const afterBody = leftover.slice(req.bodyRemaining);
            req.bodyRemaining = 0;
            req.phase = "done";
            conn.activeReq = null;
            if (afterBody.length > 0) {
              text = afterBody + text.slice(pos);
              pos = 0;
            }
          } else {
            if (!req.chunked) req.bodyRemaining -= leftover.length;
            pos = text.length;
          }
        }
      } else if (req.phase === "body") {
        // If a previous large request body was truncated by eBPF, resync cleanly
        // when the next HTTP/1.x request line starts on a keep-alive connection.
        if (HTTP_REQ_LINE_RE.test(text.slice(pos))) {
          req.bodyRemaining = 0;
          req.phase = "done";
          conn.activeReq = null;
          continue;
        }
        // Request body is discarded immediately without buffering prompts/messages.
        const avail = text.length - pos;
        if (!req.chunked && avail >= req.bodyRemaining) {
          pos += req.bodyRemaining;
          req.bodyRemaining = 0;
          req.phase = "done";
          conn.activeReq = null;
        } else {
          if (!req.chunked) req.bodyRemaining -= avail;
          pos = text.length;
        }
      }
    }
  }

  _feedResponse(conn, text, tsMs, emitted) {
    let pos = 0;
    while (pos < text.length) {
      if (!conn.activeResp || conn.activeResp.phase === "done") {
        conn.activeResp = createResponseState();
      }
      const resp = conn.activeResp;
      resp.lastByteAtMs = tsMs;

      if (resp.phase === "headers") {
        const remainingCap = this.maxConnBufferBytes - resp.buf.length;
        const slice = text.slice(pos, pos + Math.max(0, remainingCap));
        resp.buf += slice;
        pos += slice.length;

        const hdrEnd = resp.buf.indexOf("\r\n\r\n");
        if (hdrEnd < 0) {
          if (resp.buf.length >= this.maxConnBufferBytes) {
            resp.buf = resp.buf.slice(-4096);
          }
          break;
        }

        let headerBlock = resp.buf.slice(0, hdrEnd);
        const leftover = resp.buf.slice(hdrEnd + 4);
        resp.buf = "";

        // If a previous response on this keep-alive socket was truncated mid-body,
        // resync to the start of the new HTTP/1.x status line instead of failing with status=0.
        if (!headerBlock.startsWith("HTTP/1.")) {
          const syncIdx = headerBlock.lastIndexOf("HTTP/1.");
          if (syncIdx >= 0) {
            headerBlock = headerBlock.slice(syncIdx);
          } else {
            // Stray trailer/body fragment (e.g. "0\r\n\r\n" after SSE resync) — discard
            // without transitioning to body or shifting conn.reqQueue.
            if (leftover.length > 0) {
              text = leftover + text.slice(pos);
              pos = 0;
            }
            continue;
          }
        }

        const lines = headerBlock.split("\r\n");
        const statusLine = lines[0] || "";
        const statusMatch = statusLine.match(/^HTTP\/\d\.\d\s+(\d{3})/);
        resp.status = statusMatch ? Number.parseInt(statusMatch[1], 10) : 0;
        resp._headersForDetect = {};

        for (let i = 1; i < lines.length; i++) {
          const colon = lines[i].indexOf(":");
          if (colon <= 0) continue;
          const k = lines[i].slice(0, colon).trim().toLowerCase();
          const v = lines[i].slice(colon + 1).trim();

          if (REQUEST_ID_HEADERS.includes(k) && !resp.headerRequestId) {
            resp.headerRequestId = v.slice(0, 128);
            resp._headersForDetect[k] = true;
          } else if (k === "content-type") {
            resp.contentType = v.toLowerCase();
            if (resp.contentType.includes("text/event-stream")) {
              resp.isSse = true;
            } else if (resp.contentType.includes("vnd.amazon.eventstream")) {
              resp.isEventStream = true;
            }
          } else if (k === "content-encoding") {
            resp.contentEncoding = v.toLowerCase().split(",")[0].trim();
            if (resp.contentEncoding === "gzip" || resp.contentEncoding === "x-gzip") {
              resp.inflater = new StreamingInflate("gzip");
            } else if (resp.contentEncoding === "deflate") {
              resp.inflater = new StreamingInflate("deflate");
            }
          } else if (k === "transfer-encoding" && v.toLowerCase().includes("chunked")) {
            resp.chunked = true;
          } else if (k === "content-length") {
            const cl = Number.parseInt(v, 10);
            if (Number.isFinite(cl) && cl >= 0) resp.contentLength = cl;
          }
          // Set-Cookie and other headers are dropped immediately.
        }

        resp.phase = "body";
        if (resp.contentLength === 0 && !resp.chunked) {
          this._finalizeResponse(conn, emitted);
        }
        if (leftover.length > 0) {
          text = leftover + text.slice(pos);
          pos = 0;
        }
      } else if (resp.phase === "body") {
        // If a previous response was truncated mid-body (e.g. RingBuf drop) and a new
        // HTTP/1.x status line begins on this keep-alive socket, finalize and resync cleanly.
        if (text.startsWith("HTTP/1.", pos)) {
          resp.truncated = true;
          this.stats.keepAliveResyncs++;
          this._finalizeResponse(conn, emitted);
          continue;
        }
        if (resp.chunked) {
          if (resp.chunkedDesynced) {
            const consumed = this._consumeDesyncedSseBody(conn, resp, text.slice(pos), tsMs, emitted);
            pos += consumed;
          } else {
            const consumed = this._consumeChunkedBody(conn, resp, text.slice(pos), tsMs, emitted);
            pos += consumed;
          }
        } else if (resp.contentLength !== null) {
          const need = resp.contentLength - resp.bodyBytesSeen;
          const take = Math.min(need, text.length - pos);
          const chunk = text.slice(pos, pos + take);
          pos += take;
          resp.bodyBytesSeen += take;
          this._processBodyChunk(resp, chunk, tsMs);
          if (resp.bodyBytesSeen >= resp.contentLength) {
            this._finalizeResponse(conn, emitted);
          }
        } else {
          // Streaming / Connection-close without Content-Length or chunked
          const chunk = text.slice(pos);
          pos = text.length;
          resp.bodyBytesSeen += chunk.length;
          this._processBodyChunk(resp, chunk, tsMs);
          if (resp.isSse && resp.streamDone) {
            this._finalizeResponse(conn, emitted);
          }
        }
      }
    }
  }

  _consumeChunkedBody(conn, resp, data, tsMs, emitted) {
    resp.buf += data;
    let idx = 0;

    while (idx < resp.buf.length) {
      if (resp.chunkState === "size") {
        const crlf = resp.buf.indexOf("\r\n", idx);
        if (crlf < 0) break;
        const sizeLine = resp.buf.slice(idx, crlf).split(";")[0].trim();
        const size = Number.parseInt(sizeLine, 16);
        idx = crlf + 2;
        if (!Number.isFinite(size) || size < 0) {
          this.stats.chunkInvalidSize++;
          const lineStart = Math.max(0, idx - sizeLine.length - 2);
          const rest = resp.buf.slice(lineStart);
          resp.buf = "";
          if (resp.isSse) {
            // Mid-chunk eBPF truncation desynced chunked framing on an SSE stream.
            // Switch to line-based SSE recovery so the trailing usage frame and
            // data: [DONE] are still captured instead of dropping the response.
            resp.truncated = true;
            resp.chunkedDesynced = true;
            const consumed = this._consumeDesyncedSseBody(conn, resp, rest, tsMs, emitted);
            if (consumed < rest.length) {
              this._feedResponse(conn, rest.slice(consumed), tsMs, emitted);
            }
            return data.length;
          }
          const syncIdx = rest.indexOf("HTTP/1.");
          this._finalizeResponse(conn, emitted);
          if (syncIdx >= 0) {
            const nextIdx = data.indexOf("HTTP/1.");
            if (nextIdx >= 0) {
              this._feedResponse(conn, data.slice(nextIdx), tsMs, emitted);
            }
          }
          return data.length;
        }
        if (size === 0) {
          resp.chunkState = "trailers";
        } else {
          resp.chunkRemaining = size;
          resp.chunkState = "data";
        }
      } else if (resp.chunkState === "data") {
        const avail = resp.buf.length - idx;
        if (avail === 0) break;
        const take = Math.min(avail, resp.chunkRemaining);
        const slice = resp.buf.slice(idx, idx + take);
        idx += take;
        resp.chunkRemaining -= take;
        resp.bodyBytesSeen += take;
        this._processBodyChunk(resp, slice, tsMs);
        if (resp.isSse && resp.streamDone) {
          // Client SSE readers stop on `data: [DONE]` / `message_stop` without always reading
          // the trailing `0\r\n\r\n` chunk terminator; finalize immediately instead of waiting
          // for IDLE_EVICT_MS. Any trailing `\r\n0\r\n\r\n` is discarded cleanly by the header-phase guard.
          const remaining = resp.buf.slice(idx);
          resp.buf = "";
          this._finalizeResponse(conn, emitted);
          const nextHttp = remaining.indexOf("HTTP/1.");
          if (nextHttp >= 0) {
            this._feedResponse(conn, remaining.slice(nextHttp), tsMs, emitted);
          }
          return data.length;
        }
        if (resp.chunkRemaining === 0) {
          resp.chunkState = "crlf";
        }
      } else if (resp.chunkState === "crlf") {
        if (resp.buf.length - idx < 2) break;
        idx += 2; // skip \r\n
        resp.chunkState = "size";
      } else if (resp.chunkState === "trailers") {
        const rest = resp.buf.slice(idx);
        if (rest.startsWith("\r\n")) {
          idx += 2;
          resp.buf = resp.buf.slice(idx);
          this._finalizeResponse(conn, emitted);
          return data.length;
        }
        const endTrailers = resp.buf.indexOf("\r\n\r\n", idx);
        if (endTrailers < 0) break;
        resp.buf = resp.buf.slice(endTrailers + 4);
        this._finalizeResponse(conn, emitted);
        return data.length;
      }
    }

    resp.buf = resp.buf.slice(idx);
    if (resp.buf.length > this.maxConnBufferBytes) {
      resp.buf = resp.buf.slice(-4096);
    }
    return data.length;
  }

  _consumeDesyncedSseBody(conn, resp, data, tsMs, emitted) {
    // Check whether a new HTTP/1.x response begins inside this chunk (at start or after a newline).
    let httpIdx = -1;
    if (data.startsWith("HTTP/1.")) {
      httpIdx = 0;
    } else {
      const nlHttp = data.indexOf("\nHTTP/1.");
      if (nlHttp >= 0) {
        httpIdx = nlHttp + 1;
      }
    }
    if (httpIdx >= 0) {
      if (httpIdx > 0) {
        const prefix = data.slice(0, httpIdx);
        resp.bodyBytesSeen += prefix.length;
        this._processSseChunk(resp, prefix, tsMs);
      }
      this.stats.keepAliveResyncs++;
      this._finalizeResponse(conn, emitted);
      return httpIdx;
    }

    resp.bodyBytesSeen += data.length;
    this._processSseChunk(resp, data, tsMs);
    if (resp.streamDone) {
      this._finalizeResponse(conn, emitted);
    }
    return data.length;
  }

  _processBodyChunk(resp, chunk, tsMs) {
    if (!chunk) return;
    if (resp.inflater) {
      const decoded = resp.inflater.push(latin1ToBytes(chunk));
      if (!decoded || decoded.length === 0) return;
      chunk = toLatin1String(decoded);
    }
    if (resp.isSse) {
      this._processSseChunk(resp, chunk, tsMs);
      return;
    }
    if (resp.isEventStream) {
      this._processEventStreamBytes(resp, latin1ToBytes(chunk), tsMs);
      return;
    }
    if (resp.bodyBuf.length === 0 && /^(?:\r?\n)*(?:data:|event:|: )/.test(chunk)) {
      resp.isSse = true;
      this._processSseChunk(resp, chunk, tsMs);
      return;
    }

    // Non-SSE JSON body: enforce 256 KiB cap.
    if (resp.bodyBuf.length < this.maxConnBufferBytes) {
      const room = this.maxConnBufferBytes - resp.bodyBuf.length;
      if (chunk.length > room) {
        resp.bodyBuf += chunk.slice(0, room);
        resp.truncated = true;
      } else {
        resp.bodyBuf += chunk;
      }
    } else {
      resp.truncated = true;
    }
  }

  _processSseChunk(resp, chunk, tsMs) {
    resp.sseTail += chunk;
    // Allow up to 1 MiB for a single SSE data line (e.g. encrypted thought signatures
    // / reasoning_opaque blobs on OpenAI-compatible Gemini streams) before slicing.
    const maxSseLineBytes = this.maxSseLineBytes;
    if (resp.sseTail.length > maxSseLineBytes) {
      resp.sseTail = resp.sseTail.slice(-maxSseLineBytes);
      resp.truncated = true;
      this.stats.sseLineTruncated++;
    }

    let nlIdx;
    while ((nlIdx = resp.sseTail.indexOf("\n")) >= 0) {
      const line = resp.sseTail.slice(0, nlIdx).replace(/\r$/, "");
      resp.sseTail = resp.sseTail.slice(nlIdx + 1);

      if (!line.startsWith("data:")) continue;
      const payload = toUtf8String(latin1ToBytes(line.slice(5))).trim();
      if (!payload) continue;

      if (resp.firstSseDataAtMs === null) {
        resp.firstSseDataAtMs = tsMs;
      }
      if (payload === "[DONE]") {
        resp.streamDone = true;
        continue;
      }

      try {
        const obj = JSON.parse(payload);
        captureTopLevelGenerationId(resp, obj);
        extractUsageFromObject(obj, resp);
        if (obj.type === "message_stop" || obj.type === "response.completed") {
          resp.streamDone = true;
        }
      } catch {
        // Ignore partial or non-JSON SSE data lines.
      }
    }
  }

  // Decode AWS EventStream binary frames (application/vnd.amazon.eventstream):
  // [4B totalLen BE][4B headersLen BE][4B preludeCRC][headers][payload][4B msgCRC]
  _processEventStreamBytes(resp, bytes, tsMs) {
    if (!bytes || bytes.length === 0) return;
    let buf = concatBytes(resp.eventStreamBuf, bytes);
    let offset = 0;
    const minFrame = 16; // 12B prelude + 4B message CRC

    while (buf.length - offset >= 12) {
      const view = new DataView(buf.buffer, buf.byteOffset + offset, 12);
      const totalLen = view.getUint32(0, false);
      const headersLen = view.getUint32(4, false);

      if (totalLen < minFrame || totalLen > this.maxConnBufferBytes || headersLen > totalLen - minFrame) {
        // Corrupt/truncated frame boundary — discard buffer safely without leaking content.
        this.stats.esCorrupt++;
        resp.truncated = true;
        buf = new Uint8Array(0);
        offset = 0;
        break;
      }
      if (buf.length - offset < totalLen) {
        break; // wait for more bytes
      }
      if (resp.firstSseDataAtMs === null) {
        resp.firstSseDataAtMs = tsMs;
      }
      const eventType = headersLen > 0
        ? extractEventStreamEventType(buf.subarray(offset + 12, offset + 12 + headersLen))
        : "";
      if (eventType === "metadata") {
        resp.eventStreamDone = true;
      }
      const payloadStart = offset + 12 + headersLen;
      const payloadEnd = offset + totalLen - 4;
      if (payloadEnd > payloadStart) {
        const payloadStr = toUtf8String(buf.subarray(payloadStart, payloadEnd)).trim();
        if (payloadStr.startsWith("{")) {
          try {
            const obj = JSON.parse(payloadStr);
            extractUsageFromObject(obj, resp);
          } catch {
            // Ignore partial or non-JSON EventStream payload.
          }
        }
      }
      offset += totalLen;
    }

    if (offset > 0) {
      buf = buf.subarray(offset);
    }
    if (buf.length > this.maxConnBufferBytes) {
      resp.truncated = true;
      buf = new Uint8Array(0);
    }
    resp.eventStreamBuf = buf;
  }

  _finalizeResponse(conn, emitted) {
    const resp = conn.activeResp;
    if (!resp) return;
    resp.phase = "done";

    if (resp.isSse && resp.sseTail.trim()) {
      this._processSseChunk(resp, "\n", resp.lastByteAtMs ?? Date.now());
    } else if (!resp.isSse && !resp.isEventStream && resp.bodyBuf.trim()) {
      try {
        const obj = JSON.parse(toUtf8String(latin1ToBytes(resp.bodyBuf)));
        captureTopLevelGenerationId(resp, obj);
        extractUsageFromObject(obj, resp);
      } catch {
        // Truncated or non-JSON error body; ignore parse error.
      }
    }

    const req = conn.reqQueue.shift() || createRequestState(resp.lastByteAtMs ?? 0);
    const procMeta = this.resolveProcess(conn.pid, conn.ppid, conn.comm);
    const record = buildAllowlistedRecord(conn, req, resp, procMeta);
    if (record) {
      this.stats.emitted++;
      emitted.push(record);
    } else {
      this._countDrop(req, resp);
    }

    conn.activeResp = null;
    conn.truncated = false;
  }

  _countDrop(req, resp) {
    const hasTokens =
      resp.inputTokens > 0 ||
      resp.outputTokens > 0 ||
      resp.cacheReadTokens > 0 ||
      resp.cacheWriteTokens > 0 ||
      resp.reasoningTokens > 0;
    const providerRaw = detectProvider(req.host, req.path, resp._headersForDetect || {});
    const isBedrock = providerRaw === "bedrock" || (req.host || "").toLowerCase().includes("amazonaws.com");
    if (!hasTokens && resp.status < 400) {
      this.stats.dropNoTokens++;
      const p = (req.path || "").toLowerCase();
      if (
        p.includes("/chat/completions") ||
        p.includes("/responses") ||
        p.includes("/messages") ||
        p.includes("/converse") ||
        p.includes("/invoke") ||
        p.includes("generatecontent")
      ) {
        this.stats.dropNoTokensLlm++;
        const enc = resp.contentEncoding || "none";
        this.stats.dropEnc[enc] = (this.stats.dropEnc[enc] || 0) + 1;
      }
      if (isBedrock) {
        this.stats.bedrockDrops.noTokens++;
        if (!resp.isEventStream) this.stats.bedrockDrops.nonEventStream++;
      }
      return;
    }
    const provider = ALLOWED_PROVIDERS.has(providerRaw) ? providerRaw : "unknown";
    const model = (resp.model || extractModelFromPath(provider, req.path) || "").trim();
    if (!model) {
      if (isBedrock) this.stats.bedrockDrops.noModel++;
      this.stats.dropNoModel++;
      this.stats.dropNoModelProv[provider] = (this.stats.dropNoModelProv[provider] || 0) + 1;
      return;
    }
    this.stats.dropBadTs++;
  }

  snapshotStats() {
    let h2PendingStreams = 0;
    let h2PendingNoResp = 0;
    let h2PendingWithResp = 0;
    let h2PendingRespBytes = 0;
    let h2ReadBufStalled = 0;
    let unknownProtoConns = 0;
    for (const conn of this.conns.values()) {
      if (conn.protocol === "unknown") unknownProtoConns++;
      if (conn.protocol === "http2") {
        h2PendingStreams += conn.h2Streams.size;
        for (const stream of conn.h2Streams.values()) {
          if (!stream.resp) {
            h2PendingNoResp++;
          } else {
            h2PendingWithResp++;
            h2PendingRespBytes += stream.resp.bodyBytesSeen || 0;
          }
        }
        if (conn.h2 && conn.h2.readReader.buf.length > 0) h2ReadBufStalled++;
      }
    }
    return {
      ...this.stats,
      h2PendingStreams,
      h2PendingNoResp,
      h2PendingWithResp,
      h2PendingRespBytes,
      h2ReadBufStalled,
      unknownProtoConns,
    };
  }
}
