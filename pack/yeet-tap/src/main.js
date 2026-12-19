// Architecture and invariants: docs/reference/yeet-tap-ebpf.md
// Effectful signed-out yeetd entrypoint for TokenBadger pack/yeet-tap.
// Zero network listeners, zero cloud credentials, zero prompt/auth persistence.
// Emits one allowlisted, content-free schema v1 JSON record per line to stdout.

import { BpfObject, RingBuf, HashMap } from "yeet:bpf";
import { LlmTapParser, DEFAULT_AGENTS } from "./llm_parser.js";
import { attachTaps, createTapBridge, resolveTapArgs } from "./bridge.js";

async function attachProcTree(onProcRecord) {
  const obj = new BpfObject({ exe: "../bin/proc_tree.bpf.o", base: import.meta.dirname })
    .bind("proc_rb", { kind: "ringbuf", btf_struct: "tb_proc_event", capacity: 4096 });
  const control = await obj.start();
  const sub = await new RingBuf(control, "proc_rb").subscribe(
    (wrapper) => {
      try {
        onProcRecord(wrapper);
      } catch (err) {
        console.error(`[yeet-tap] proc_rb decode error: ${err?.message || err}`);
      }
    },
    (err) => {
      console.error(`[yeet-tap] proc_rb stream error: ${err?.message || err}`);
    },
  );
  return { control, sub };
}

const tlsStatsMaps = [];
const tlsRxStats = { rxR: 0, rxW: 0 };

function countTlsRx(wrapper) {
  const rec = (wrapper && wrapper.tls_data_event) || wrapper;
  if (!rec) return;
  const d = Number(rec.dir);
  if (d === 1) tlsRxStats.rxR++;
  else if (d === 0) tlsRxStats.rxW++;
}

async function readBpfStats() {
  const totals = { rbFailR: 0, rbFailW: 0, copyFailR: 0, missR: 0, subR: 0, subW: 0, filtComm: 0 };
  const keys = [
    [0, "rbFailR"],
    [1, "rbFailW"],
    [2, "copyFailR"],
    [3, "missR"],
    [4, "subR"],
    [5, "subW"],
    [6, "filtComm"],
  ];
  for (const m of tlsStatsMaps) {
    const fn = typeof m.lookup === "function" ? "lookup" : (typeof m.get === "function" ? "get" : null);
    if (!fn) continue;
    for (const [k, name] of keys) {
      try {
        const v = await m[fn](k);
        if (v !== undefined && v !== null) {
          totals[name] += typeof v === "bigint" ? Number(v) : Number(v?.value ?? v) || 0;
        }
      } catch (_) {
        // Absent key (counter never incremented on this tap) — treat as 0.
      }
    }
  }
  return {
    ...totals,
    rxR: tlsRxStats.rxR,
    rxW: tlsRxStats.rxW,
    chanDropR: Math.max(0, totals.subR - tlsRxStats.rxR),
    chanDropW: Math.max(0, totals.subW - tlsRxStats.rxW),
  };
}

async function attachTlsTap(spec, binary, pid, onTlsRecord) {
  let obj = new BpfObject({ exe: `../bin/${spec.file}`, base: import.meta.dirname })
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event", capacity: 8192 })
    .bind("tls_stats", { kind: "hash" });
  for (const [prog, symbol] of spec.probes) {
    const opts = { kind: "uprobe", binary, symbol };
    if (pid !== undefined) opts.pid = pid;
    obj = obj.attach(prog, opts);
  }
  const control = await obj.start();
  try {
    tlsStatsMaps.push(new HashMap(control, "tls_stats"));
  } catch (_) {}
  const sub = await new RingBuf(control, "tls_rb").subscribe(
    (wrapper) => {
      try {
        countTlsRx(wrapper);
        onTlsRecord(wrapper);
      } catch (err) {
        console.error(`[yeet-tap] tls_rb decode error: ${err?.message || err}`);
      }
    },
    (err) => {
      console.error(`[yeet-tap] tls_rb stream error: ${err?.message || err}`);
    },
  );
  return { control, sub };
}

async function attachLoopbackTap(ports, onTlsRecord) {
  const obj = new BpfObject({ exe: "../bin/loopback_tap.bpf.o", base: import.meta.dirname })
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event", capacity: 8192 })
    .bind("loopback_ports", { kind: "hash" });
  const control = await obj.start();
  const portMap = new HashMap(control, "loopback_ports");
  for (const port of ports) {
    await portMap.update(port, 1);
  }
  const sub = await new RingBuf(control, "tls_rb").subscribe(
    (wrapper) => {
      try {
        onTlsRecord(wrapper);
      } catch (err) {
        console.error(`[yeet-tap] loopback tls_rb decode error: ${err?.message || err}`);
      }
    },
    (err) => {
      console.error(`[yeet-tap] loopback tls_rb stream error: ${err?.message || err}`);
    },
  );
  return { control, sub };
}

async function attachGotlsTap(spec, target, pid, onTlsRecord) {
  let obj = new BpfObject({ exe: `../bin/${spec.objFile}`, base: import.meta.dirname })
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event", capacity: 8192 });
  const pidOpt = pid !== undefined ? { pid } : {};
  obj = obj.attach(spec.writeProg, {
    kind: "uprobe",
    binary: target.binary,
    offset: target.writeOffset,
    ...pidOpt,
  });
  obj = obj.attach(spec.readEnterProg, {
    kind: "uprobe",
    binary: target.binary,
    offset: target.readEnterOffset,
    ...pidOpt,
  });
  if (target.readRetOffsets.length > spec.maxRetProbes) {
    throw new Error(
      `${target.binary} has ${target.readRetOffsets.length} ret offsets (max ${spec.maxRetProbes})`
    );
  }
  for (let i = 0; i < spec.maxRetProbes; i++) {
    obj = obj.attach(`${spec.readRetProgPrefix}_${i}`, {
      kind: "uprobe",
      binary: target.binary,
      offset: target.readRetOffsets[i] ?? target.readRetOffsets[0],
      ...pidOpt,
    });
  }
  const control = await obj.start();
  const sub = await new RingBuf(control, "tls_rb").subscribe(
    (wrapper) => {
      try {
        onTlsRecord(wrapper);
      } catch (err) {
        console.error(`[yeet-tap] gotls tls_rb decode error: ${err?.message || err}`);
      }
    },
    (err) => {
      console.error(`[yeet-tap] gotls tls_rb stream error: ${err?.message || err}`);
    },
  );
  return { control, sub };
}

async function attachBoringsslTap(spec, target, pid, onTlsRecord) {
  let obj = new BpfObject({ exe: `../bin/${spec.file}`, base: import.meta.dirname })
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event", capacity: 8192 })
    .bind("tls_stats", { kind: "hash" });
  const pidOpt = pid !== undefined ? { pid } : {};
  const offsetBySymbol = {
    SSL_write: target.writeOffset,
    SSL_read: target.readOffset,
  };
  for (const [prog, symbol] of spec.probes) {
    obj = obj.attach(prog, {
      kind: "uprobe",
      binary: target.binary,
      offset: offsetBySymbol[symbol],
      ...pidOpt,
    });
  }
  const control = await obj.start();
  try {
    tlsStatsMaps.push(new HashMap(control, "tls_stats"));
  } catch (_) {}
  const sub = await new RingBuf(control, "tls_rb").subscribe(
    (wrapper) => {
      try {
        countTlsRx(wrapper);
        onTlsRecord(wrapper);
      } catch (err) {
        console.error(`[yeet-tap] boringssl tls_rb decode error: ${err?.message || err}`);
      }
    },
    (err) => {
      console.error(`[yeet-tap] boringssl tls_rb stream error: ${err?.message || err}`);
    },
  );
  return { control, sub };
}

async function main() {
  const { binaries, pid, extraAgents, loopbackPorts, procTree, gotlsTargets, boringsslTargets } = resolveTapArgs(yeet.args);
  const agents = new Set([...DEFAULT_AGENTS, ...extraAgents]);
  const parser = new LlmTapParser({ agents });
  const bridge = createTapBridge(parser, (line) => console.log(line));

  const { attachedCount, failures } = await attachTaps({
    binaries,
    pid,
    loopbackPorts,
    gotlsTargets,
    boringsslTargets,
    procTree,
    attachProcTree,
    attachTlsTap,
    attachLoopbackTap,
    attachGotlsTap,
    attachBoringsslTap,
    onProcRecord: bridge.onProcRecord,
    onTlsRecord: bridge.onTlsRecord,
    log: console.error,
  });

  if (attachedCount === 0) {
    console.error(`[yeet-tap] failed to attach any TLS or loopback probes:\n  ${failures.join("\n  ")}`);
    yeet.exit();
    return;
  }
  const notableFailures = failures.filter((f) => !f.startsWith("libssl.so.1.1/"));
  if (notableFailures.length > 0) {
    console.error(`[yeet-tap] partial attach failures (${notableFailures.length}): ${notableFailures.join("; ")}`);
  }

  // Keep the isolate alive while RingBuf subscriptions deliver events,
  // and emit compact content-free parser + kernel ringbuf health counters to stderr every 60s.
  setInterval(async () => {
    const bpf = await readBpfStats();
    console.error(`[yeet-tap] stats ${JSON.stringify({ ...parser.snapshotStats(), bpf })}`);
  }, 60_000);
}

main().catch((err) => {
  console.error(`[yeet-tap] fatal: ${err?.message || err}`);
  yeet.exit();
});
