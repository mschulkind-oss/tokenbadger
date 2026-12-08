// Effectful signed-out yeetd entrypoint for TokenBadger pack/yeet-tap.
// Zero network listeners, zero cloud credentials, zero prompt/auth persistence.
// Emits one allowlisted, content-free schema v1 JSON record per line to stdout.

import { BpfObject, RingBuf, HashMap } from "yeet:bpf";
import { LlmTapParser, DEFAULT_AGENTS } from "./llm_parser.js";
import { createTapBridge, resolveTapArgs } from "./bridge.js";

const CLASSIC_TAP = {
  name: "classic",
  file: "tls_classic.bpf.o",
  probes: [
    ["uprobe_ssl_write", "SSL_write"],
    ["uretprobe_ssl_write", "SSL_write"],
    ["uprobe_ssl_read", "SSL_read"],
    ["uretprobe_ssl_read", "SSL_read"],
  ],
};

const EX_TAP = {
  name: "ex",
  file: "tls_ex.bpf.o",
  probes: [
    ["uprobe_ssl_write_ex", "SSL_write_ex"],
    ["uretprobe_ssl_write_ex", "SSL_write_ex"],
    ["uprobe_ssl_read_ex", "SSL_read_ex"],
    ["uretprobe_ssl_read_ex", "SSL_read_ex"],
  ],
};

async function attachProcTree(onProcRecord) {
  const obj = new BpfObject({ exe: "../bin/proc_tree.bpf.o", base: import.meta.dirname })
    .bind("proc_rb", { kind: "ringbuf", btf_struct: "tb_proc_event" });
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

async function attachTlsTap(spec, binary, pid, onTlsRecord) {
  let obj = new BpfObject({ exe: `../bin/${spec.file}`, base: import.meta.dirname })
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event" });
  for (const [prog, symbol] of spec.probes) {
    const opts = { kind: "uprobe", binary, symbol };
    if (pid !== undefined) opts.pid = pid;
    obj = obj.attach(prog, opts);
  }
  const control = await obj.start();
  const sub = await new RingBuf(control, "tls_rb").subscribe(
    (wrapper) => {
      try {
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
    .bind("tls_rb", { kind: "ringbuf", btf_struct: "tls_data_event" })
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

async function main() {
  const { binaries, pid, extraAgents, loopbackPorts, procTree } = resolveTapArgs(yeet.args);
  const agents = new Set([...DEFAULT_AGENTS, ...extraAgents]);
  const parser = new LlmTapParser({ agents });
  const bridge = createTapBridge(parser, (line) => console.log(line));

  if (procTree) {
    try {
      await attachProcTree(bridge.onProcRecord);
      console.error("[yeet-tap] attached proc_tree tracepoints (--proc-tree)");
    } catch (err) {
      console.error(`[yeet-tap] proc_tree attach skipped: ${err?.message || err}`);
    }
  }

  let attachedCount = 0;
  const failures = [];

  for (const binary of binaries) {
    for (const spec of [CLASSIC_TAP, EX_TAP]) {
      try {
        await attachTlsTap(spec, binary, pid, bridge.onTlsRecord);
        attachedCount++;
        console.error(`[yeet-tap] attached ${spec.name} uprobes to ${binary}${pid ? ` (pid ${pid})` : ""}`);
      } catch (err) {
        failures.push(`${binary}/${spec.name}: ${err?.message || err}`);
      }
    }
  }

  if (loopbackPorts.length > 0) {
    try {
      await attachLoopbackTap(loopbackPorts, bridge.onTlsRecord);
      attachedCount++;
      console.error(`[yeet-tap] attached loopback plaintext tap on port(s) ${loopbackPorts.join(",")}`);
    } catch (err) {
      failures.push(`loopback(${loopbackPorts.join(",")}): ${err?.message || err}`);
    }
  }

  if (attachedCount === 0) {
    console.error(`[yeet-tap] failed to attach any TLS or loopback probes:\n  ${failures.join("\n  ")}`);
    yeet.exit();
    return;
  }

  // Keep the isolate alive while RingBuf subscriptions deliver events.
  setInterval(() => {}, 60_000);
}

main().catch((err) => {
  console.error(`[yeet-tap] fatal: ${err?.message || err}`);
  yeet.exit();
});
