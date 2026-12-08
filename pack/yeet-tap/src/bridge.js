// Pure ES module bridging yeet BTF-decoded ringbuf records into LlmTapParser.
// Zero yeet:* imports so it is directly testable under node --test.

export const EVENT_PROC_FORK = 2;
export const EVENT_PROC_EXEC = 3;
export const EVENT_PROC_EXIT = 4;

export const DEFAULT_SSL_BINARIES = Object.freeze(["libssl.so.4", "libssl.so.3", "libssl.so.1.1"]);
export const DEFAULT_LOOPBACK_PORTS = Object.freeze([8216]);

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

export function sliceEventData(rawData, rawLen) {
  const len = Math.max(0, Number(rawLen) || 0);
  if (rawData instanceof Uint8Array) {
    return rawData.subarray(0, Math.min(len, rawData.length));
  }
  if (Array.isArray(rawData)) {
    return Uint8Array.from(rawData.slice(0, Math.min(len, rawData.length)));
  }
  return new Uint8Array(0);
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
  const targetBinaries = binaries.length > 0 ? binaries : [...DEFAULT_SSL_BINARIES];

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

  return { binaries: targetBinaries, pid, extraAgents, loopbackPorts };
}

export function createTapBridge(parser, emitLine, nowFn = () => Date.now()) {
  let bootOffsetMs = null;

  function nsToEpochMs(tsNs) {
    const ktimeMs = Math.floor(Number(tsNs || 0) / 1_000_000);
    if (bootOffsetMs === null) {
      bootOffsetMs = nowFn() - ktimeMs;
    }
    return bootOffsetMs + ktimeMs;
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

    const payload = sliceEventData(ev.data, ev.len);
    const records = parser.onTlsData({
      dir: Number(ev.dir) || 0,
      truncated: Boolean(Number(ev.truncated)),
      pid: Number(ev.pid) || 0,
      ppid: Number(ev.ppid) || 0,
      comm: cleanCString(ev.comm),
      connId: String(ev.conn_id ?? "0"),
      cwd: "",
      tsMs: nsToEpochMs(ev.ts_ns),
      data: payload,
    });

    for (const record of records) {
      emitLine(JSON.stringify(record));
    }
  }

  return { onProcRecord, onTlsRecord };
}
