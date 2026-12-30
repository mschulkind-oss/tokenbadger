// Pure ES module bridging yeet BTF-decoded ringbuf records into LlmTapParser.
// Zero yeet:* imports so it is directly testable under node --test.

export const EVENT_PROC_FORK = 2;
export const EVENT_PROC_EXEC = 3;
export const EVENT_PROC_EXIT = 4;

export const DEFAULT_SSL_BINARIES = Object.freeze(["libssl.so.4", "libssl.so.3", "libssl.so.1.1"]);
export const DEFAULT_LOOPBACK_PORTS = Object.freeze([8216]);
export const DEFAULT_REORDER_HOLD_MS = 80;
export const MAX_TLS_CHUNK_SIZE = 4096;

export const CLASSIC_TAP = Object.freeze({
  name: "classic",
  file: "tls_classic.bpf.o",
  probes: Object.freeze([
    ["uprobe_ssl_write", "SSL_write"],
    ["uretprobe_ssl_write", "SSL_write"],
    ["uprobe_ssl_read", "SSL_read"],
    ["uretprobe_ssl_read", "SSL_read"],
  ]),
});

export const EX_TAP = Object.freeze({
  name: "ex",
  file: "tls_ex.bpf.o",
  probes: Object.freeze([
    ["uprobe_ssl_write_ex", "SSL_write_ex"],
    ["uretprobe_ssl_write_ex", "SSL_write_ex"],
    ["uprobe_ssl_read_ex", "SSL_read_ex"],
    ["uretprobe_ssl_read_ex", "SSL_read_ex"],
  ]),
});

export const RUSTLS_TAP = Object.freeze({
  name: "rustls",
  file: "tls_rustls.bpf.o",
  probes: Object.freeze([
    ["uprobe_rustls_write", "<rustls::conn::Writer as std::io::Write>::write"],
    ["uretprobe_rustls_write", "<rustls::conn::Writer as std::io::Write>::write"],
    ["uprobe_rustls_read", "<rustls::conn::Reader as std::io::Read>::read"],
    ["uretprobe_rustls_read", "<rustls::conn::Reader as std::io::Read>::read"],
  ]),
});

export const TLS_TAPS = Object.freeze([CLASSIC_TAP, EX_TAP, RUSTLS_TAP]);

export const GOTLS_TAP = Object.freeze({
  name: "gotls",
  objFile: "tls_gotls.bpf.o",
  writeProg: "uprobe_gotls_write",
  readEnterProg: "uprobe_gotls_read_enter",
  readRetProgPrefix: "uprobe_gotls_read_ret",
  maxRetProbes: 16,
});

function parseOffset(raw, spec) {
  const n = Number(raw);
  if (!Number.isInteger(n) || n < 0) {
    throw new Error(`invalid --gotls spec: ${spec}`);
  }
  return n;
}

export function parseBoringsslSpecs(raw) {
  const items = parseCsvArg(raw);
  return items.map((spec) => {
    const parts = spec.split("@");
    if (parts.length !== 3 || !parts[0] || !parts[1] || !parts[2]) {
      throw new Error(`invalid --boringssl spec: ${spec}`);
    }
    const [binary, writeRaw, readRaw] = parts;
    const writeOffset = Number(writeRaw);
    const readOffset = Number(readRaw);
    if (!Number.isInteger(writeOffset) || writeOffset < 0 || !Number.isInteger(readOffset) || readOffset < 0) {
      throw new Error(`invalid --boringssl spec: ${spec}`);
    }
    return { binary, writeOffset, readOffset };
  });
}

export function parseGotlsSpecs(raw) {
  const items = parseCsvArg(raw);
  return items.map((spec) => {
    const parts = spec.split("@");
    if (parts.length !== 4 || !parts[0] || !parts[1] || !parts[2] || !parts[3]) {
      throw new Error(`invalid --gotls spec: ${spec}`);
    }
    const [binary, writeRaw, readEnterRaw, retsRaw] = parts;
    const readRetOffsets = retsRaw
      .split(":")
      .filter(Boolean)
      .map((r) => parseOffset(r, spec));
    if (readRetOffsets.length === 0) {
      throw new Error(`invalid --gotls spec: ${spec}`);
    }
    return {
      binary,
      writeOffset: parseOffset(writeRaw, spec),
      readEnterOffset: parseOffset(readEnterRaw, spec),
      readRetOffsets,
    };
  });
}

async function runWithConcurrency(items, concurrency, fn) {
  const results = new Array(items.length);
  const limit = Math.max(1, Math.min(concurrency, items.length || 1));
  let nextIdx = 0;
  async function worker() {
    while (true) {
      const idx = nextIdx++;
      if (idx >= items.length) return;
      results[idx] = await fn(items[idx], idx);
    }
  }
  await Promise.all(Array.from({ length: limit }, () => worker()));
  return results;
}

export function buildGotlsRetAttachments(spec, target, pid) {
  if (target.readRetOffsets.length > spec.maxRetProbes) {
    throw new Error(
      `${target.binary} has ${target.readRetOffsets.length} ret offsets (max ${spec.maxRetProbes})`
    );
  }
  const pidOpt = pid !== undefined ? { pid } : {};
  const attachments = [];
  for (let i = 0; i < target.readRetOffsets.length; i++) {
    attachments.push({
      prog: `${spec.readRetProgPrefix}_${i}`,
      opts: {
        kind: "uprobe",
        binary: target.binary,
        offset: target.readRetOffsets[i],
        ...pidOpt,
      },
    });
  }
  return attachments;
}

export async function attachTaps({
  binaries = [],
  pid,
  loopbackPorts = [],
  gotlsTargets = [],
  boringsslTargets = [],
  procTree = false,
  attachProcTree,
  attachTlsTap,
  attachLoopbackTap,
  attachGotlsTap,
  attachBoringsslTap,
  onProcRecord,
  onTlsRecord,
  log = () => {},
  taps = TLS_TAPS,
  attachConcurrency = 8,
}) {
  if (procTree && attachProcTree) {
    try {
      await attachProcTree(onProcRecord);
      log("[yeet-tap] attached proc_tree tracepoints (--proc-tree)");
    } catch (err) {
      log(`[yeet-tap] proc_tree attach skipped: ${err?.message || err}`);
    }
  }

  let attachedCount = 0;
  const attached = [];
  const failures = [];

  // Attach loopback plaintext tap first so local bridge traffic starts capturing in <1s
  // instead of waiting behind slow multi-target OpenSSL uprobe attachment.
  if (loopbackPorts.length > 0 && attachLoopbackTap) {
    try {
      await attachLoopbackTap(loopbackPorts, onTlsRecord);
      attachedCount++;
      attached.push(`loopback(${loopbackPorts.join(",")})`);
      log(`[yeet-tap] attached loopback plaintext tap on port(s) ${loopbackPorts.join(",")}`);
    } catch (err) {
      failures.push(`loopback(${loopbackPorts.join(",")}): ${err?.message || err}`);
    }
  }

  if (attachGotlsTap && gotlsTargets.length > 0) {
    const gotlsResults = await runWithConcurrency(gotlsTargets, attachConcurrency, async (target) => {
      try {
        await attachGotlsTap(GOTLS_TAP, target, pid, onTlsRecord);
        log(
          `[yeet-tap] attached ${GOTLS_TAP.name} uprobes to ${target.binary} (${target.readRetOffsets.length} ret probes)${pid ? ` (pid ${pid})` : ""}`
        );
        return { ok: true, label: `${target.binary}/${GOTLS_TAP.name}` };
      } catch (err) {
        const msg = err?.message || err;
        log(`[yeet-tap] failed to attach ${GOTLS_TAP.name} uprobes to ${target.binary}: ${msg}`);
        return { ok: false, error: `${target.binary}/${GOTLS_TAP.name}: ${msg}` };
      }
    });
    for (const res of gotlsResults) {
      if (res.ok) {
        attachedCount++;
        attached.push(res.label);
      } else {
        failures.push(res.error);
      }
    }
  }

  if (attachBoringsslTap && boringsslTargets.length > 0) {
    const bsslResults = await runWithConcurrency(boringsslTargets, attachConcurrency, async (target) => {
      try {
        await attachBoringsslTap(CLASSIC_TAP, target, pid, onTlsRecord);
        log(
          `[yeet-tap] attached boringssl uprobes to ${target.binary} (write=0x${target.writeOffset.toString(16)}, read=0x${target.readOffset.toString(16)})${pid ? ` (pid ${pid})` : ""}`
        );
        return { ok: true, label: `${target.binary}/boringssl` };
      } catch (err) {
        const msg = err?.message || err;
        log(`[yeet-tap] failed to attach boringssl uprobes to ${target.binary}: ${msg}`);
        return { ok: false, error: `${target.binary}/boringssl: ${msg}` };
      }
    });
    for (const res of bsslResults) {
      if (res.ok) {
        attachedCount++;
        attached.push(res.label);
      } else {
        failures.push(res.error);
      }
    }
  }

  const tlsTasks = [];
  for (const binary of binaries) {
    for (const spec of taps) {
      tlsTasks.push({ binary, spec });
    }
  }
  if (attachTlsTap && tlsTasks.length > 0) {
    const tlsResults = await runWithConcurrency(tlsTasks, attachConcurrency, async ({ binary, spec }) => {
      try {
        await attachTlsTap(spec, binary, pid, onTlsRecord);
        log(`[yeet-tap] attached ${spec.name} uprobes to ${binary}${pid ? ` (pid ${pid})` : ""}`);
        return { ok: true, label: `${binary}/${spec.name}` };
      } catch (err) {
        return { ok: false, error: `${binary}/${spec.name}: ${err?.message || err}` };
      }
    });
    for (const res of tlsResults) {
      if (res.ok) {
        attachedCount++;
        attached.push(res.label);
      } else {
        failures.push(res.error);
      }
    }
  }

  return { attachedCount, attached, failures };
}

export function cleanCString(value) {
  if (typeof value === "string") {
    const nul = value.indexOf("\0");
    return nul >= 0 ? value.slice(0, nul) : value;
  }
  if (value instanceof Uint8Array) {
    let end = value.indexOf(0);
    if (end < 0) end = value.length;
    return new TextDecoder("utf-8", { fatal: false }).decode(value.subarray(0, end));
  }
  return "";
}

export function validateEventPayload(rawData, rawLen) {
  let len;
  if (typeof rawLen === "number") {
    if (!Number.isInteger(rawLen)) return null;
    len = rawLen;
  } else if (typeof rawLen === "bigint") {
    if (rawLen < 1n || rawLen > BigInt(MAX_TLS_CHUNK_SIZE)) return null;
    len = Number(rawLen);
  } else {
    return null;
  }
  if (len < 1 || len > MAX_TLS_CHUNK_SIZE) return null;

  if (rawData instanceof Uint8Array) {
    if (rawData.length < len) return null;
    return rawData.slice(0, len);
  }
  if (ArrayBuffer.isView(rawData)) {
    if (rawData.byteLength < len) return null;
    return new Uint8Array(rawData.buffer, rawData.byteOffset, len).slice();
  }
  if (Array.isArray(rawData)) {
    if (rawData.length < len) return null;
    return Uint8Array.from(rawData.slice(0, len));
  }
  return null;
}

export function sliceEventData(rawData, rawLen) {
  return validateEventPayload(rawData, rawLen) ?? new Uint8Array(0);
}

export function parseCsvArg(value) {
  if (value == null || value === false || value === true) return [];
  const items = Array.isArray(value) ? value : [value];
  const out = [];
  for (const item of items) {
    if (typeof item !== "string") continue;
    for (const part of item.split(",")) {
      const trimmed = part.trim();
      if (trimmed) out.push(trimmed);
    }
  }
  return out;
}

export function resolveTapArgs(args = {}) {
  const binaries = parseCsvArg(args.binary);
  const disableSsl = args.no_ssl === true || args.ssl === false;
  const rawBinaries = disableSsl ? binaries : binaries.length > 0 ? binaries : [...DEFAULT_SSL_BINARIES];
  const targetBinaries = [...new Set(rawBinaries)];

  let pid;
  if (args.pid != null && args.pid !== "" && args.pid !== false && args.pid !== true) {
    const parsed = Number(args.pid);
    if (!Number.isInteger(parsed) || parsed <= 0) {
      throw new Error(`invalid --pid: ${args.pid}`);
    }
    pid = parsed;
  }

  const extraAgents = parseCsvArg(args.agents).map((a) => a.toLowerCase());

  let loopbackPorts = [...DEFAULT_LOOPBACK_PORTS];
  if (args.loopback === false || args.no_loopback === true) {
    loopbackPorts = [];
  } else if (args.loopback_port != null && args.loopback_port !== false && args.loopback_port !== true) {
    const rawPorts = parseCsvArg(args.loopback_port);
    loopbackPorts = rawPorts.map((p) => {
      const n = Number(p);
      if (!Number.isInteger(n) || n <= 0 || n > 65535) {
        throw new Error(`invalid --loopback-port: ${p}`);
      }
      return n;
    });
  }

  const procTree = args.proc_tree === true;
  const gotlsTargets = args.gotls ? parseGotlsSpecs(args.gotls) : [];
  const boringsslTargets = args.boringssl ? parseBoringsslSpecs(args.boringssl) : [];
  return { binaries: targetBinaries, pid, extraAgents, loopbackPorts, procTree, gotlsTargets, boringsslTargets };
}

function toBigIntNs(tsNs) {
  if (typeof tsNs === "bigint") return tsNs;
  if (typeof tsNs === "number" && Number.isFinite(tsNs)) return BigInt(Math.trunc(tsNs));
  if (typeof tsNs === "string" && tsNs.trim()) {
    try {
      return BigInt(tsNs.trim());
    } catch {
      return 0n;
    }
  }
  return 0n;
}

function compareEvents(a, b) {
  if (a.tsNs < b.tsNs) return -1;
  if (a.tsNs > b.tsNs) return 1;
  if (a.dir !== b.dir) return a.dir - b.dir;
  if (a.chunkIdx !== b.chunkIdx) return a.chunkIdx - b.chunkIdx;
  return a.seq - b.seq;
}

export function createTapBridge(parser, emitLine, options = {}) {
  const opts = typeof options === "function" ? { nowFn: options } : options || {};
  const nowFn = opts.nowFn || (() => Date.now());
  const reorderHoldMs =
    typeof opts.reorderHoldMs === "number" && opts.reorderHoldMs >= 0
      ? opts.reorderHoldMs
      : DEFAULT_REORDER_HOLD_MS;
  const setTimer = opts.setTimer || ((fn, ms) => setTimeout(fn, ms));
  const clearTimer = opts.clearTimer || ((id) => clearTimeout(id));

  let bootOffsetMs = null;
  let seq = 0;
  // Reorder buffer keyed by `${pid}:${connId}` to restore kernel ts_ns order
  // when RingBuf.subscribe delivers events out of order.
  const buckets = new Map();
  let flushTimer = null;

  function nsToEpochMs(tsNs) {
    const ktimeMs = Math.floor(Number(tsNs || 0n) / 1_000_000);
    if (bootOffsetMs === null) {
      bootOffsetMs = nowFn() - ktimeMs;
    }
    return bootOffsetMs + ktimeMs;
  }

  function deliver(item) {
    const records = parser.onTlsData({
      dir: item.dir,
      truncated: item.truncated,
      pid: item.pid,
      ppid: item.ppid,
      comm: item.comm,
      connId: item.connId,
      cwd: "",
      tsMs: nsToEpochMs(item.tsNs),
      data: item.payload,
    });
    for (const record of records) {
      emitLine(JSON.stringify(record));
    }
  }

  function scheduleFlush() {
    if (flushTimer !== null || buckets.size === 0) return;
    const now = nowFn();
    let nextDue = Infinity;
    for (const items of buckets.values()) {
      for (const item of items) {
        const due = item.receivedAtMs + reorderHoldMs;
        if (due < nextDue) nextDue = due;
      }
    }
    const delay = Math.max(1, nextDue - now);
    flushTimer = setTimer(() => {
      flushTimer = null;
      flush(false);
    }, delay);
  }

  function flush(force = false) {
    if (flushTimer !== null && force) {
      clearTimer(flushTimer);
      flushTimer = null;
    }
    const cutoff = nowFn() - reorderHoldMs;
    for (const [key, items] of buckets.entries()) {
      items.sort(compareEvents);
      if (force) {
        buckets.delete(key);
        for (const item of items) {
          deliver(item);
        }
        continue;
      }
      // Release the sorted prefix whose events have waited at least reorderHoldMs.
      let releaseCount = 0;
      while (releaseCount < items.length && items[releaseCount].receivedAtMs <= cutoff) {
        releaseCount++;
      }
      if (releaseCount > 0) {
        const ready = items.splice(0, releaseCount);
        if (items.length === 0) {
          buckets.delete(key);
        }
        for (const item of ready) {
          deliver(item);
        }
      }
    }
    if (!force && buckets.size > 0) {
      scheduleFlush();
    }
  }

  function onProcRecord(wrapper) {
    const ev = (wrapper && (wrapper.tb_proc_event || wrapper.proc_event)) || wrapper;
    if (!ev) return;
    const type = Number(ev.type);
    const pid = Number(ev.pid) || 0;
    const ppid = Number(ev.ppid) || 0;
    const comm = cleanCString(ev.comm);

    if (type === EVENT_PROC_FORK) {
      parser.onProcessFork({ pid, ppid, comm });
    } else if (type === EVENT_PROC_EXEC) {
      parser.onProcessExec({ pid, ppid, comm });
    } else if (type === EVENT_PROC_EXIT) {
      parser.onProcessExit({ pid });
    }
  }

  function onTlsRecord(wrapper) {
    const ev = (wrapper && wrapper.tls_data_event) || wrapper;
    if (!ev) return;

    const payload = validateEventPayload(ev.data, ev.len);
    if (!payload) return;

    const item = {
      dir: Number(ev.dir) || 0,
      truncated: Boolean(Number(ev.truncated)),
      chunkIdx: Number(ev.chunk_idx) || 0,
      pid: Number(ev.pid) || 0,
      ppid: Number(ev.ppid) || 0,
      comm: cleanCString(ev.comm),
      connId: String(ev.conn_id ?? "0"),
      tsNs: toBigIntNs(ev.ts_ns),
      payload,
      receivedAtMs: nowFn(),
      seq: seq++,
    };

    if (reorderHoldMs === 0) {
      deliver(item);
      return;
    }

    const key = `${item.pid}:${item.connId}`;
    let bucket = buckets.get(key);
    if (!bucket) {
      bucket = [];
      buckets.set(key, bucket);
    }
    bucket.push(item);
    scheduleFlush();
  }

  return { onProcRecord, onTlsRecord, flush };
}
