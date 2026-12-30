#!/usr/bin/env python3
"""Independent recount of one Claude Code session and its subagents.

Oracle for the Go usage ledger. Standard library only; shares no code with it.
Output is token counts and list-price estimates only: no prompt text, message
content, tool input or paths are read into the output.

Each response has a billing channel: "subscription" when no line of it carries
Bedrock evidence (a msg_bdrk_ id, an anthropic. requested model, or the
amazon-bedrock provider), else "metered". Only metered responses are priced and
counted in the top-level counters; subscription responses are counted, never
priced, under "subscription".
"""

import argparse
import datetime
import decimal
import json
import re
import sys
from decimal import Decimal
from pathlib import Path

decimal.getcontext().prec = 80

DEFAULT_CATALOG = Path(__file__).resolve().parents[1] / "engines/bedrock-spend/catalog.json"
CLASSES = ("input", "output", "cacheRead", "cacheWrite5m", "cacheWrite1h")
COUNTERS = ("responses", "nonTerminal") + CLASSES
EPOCH = datetime.datetime(1970, 1, 1, tzinfo=datetime.timezone.utc)
TS_RE = re.compile(
    r"^(\d{4})-(\d\d)-(\d\d)[Tt ](\d\d):(\d\d):(\d\d)(?:\.(\d+))?([Zz]|[+-]\d\d:?\d\d)?$"
)
DATE_RE = re.compile(r"^(\d{4})-(\d\d)-(\d\d)$")
SUB_COUNTERS = ("responses", "nonTerminal") + CLASSES


def parse_instant(text):
    """RFC 3339 or date-only (midnight UTC) -> integer nanoseconds since epoch, or None."""
    if not isinstance(text, str):
        return None
    m = DATE_RE.match(text)
    if m:
        y, mo, d = (int(x) for x in m.groups())
        return _ns(datetime.datetime(y, mo, d, tzinfo=datetime.timezone.utc), 0)
    m = TS_RE.match(text)
    if not m:
        return None
    y, mo, d, h, mi, s = (int(x) for x in m.groups()[:6])
    frac = (m.group(7) or "")[:9].ljust(9, "0")
    zone = m.group(8)
    offset = datetime.timedelta(0)
    if zone and zone not in ("Z", "z"):
        sign = -1 if zone[0] == "-" else 1
        digits = zone[1:].replace(":", "")
        offset = sign * datetime.timedelta(hours=int(digits[:2]), minutes=int(digits[2:]))
    try:
        dt = datetime.datetime(y, mo, d, h, mi, s, tzinfo=datetime.timezone.utc) - offset
    except ValueError:
        return None
    return _ns(dt, int(frac))


def _ns(dt, nanos):
    delta = dt - EPOCH
    return ((delta.days * 86400 + delta.seconds) * 1_000_000_000) + nanos


def as_count(value):
    if isinstance(value, bool) or not isinstance(value, int) or value < 0:
        return None
    return value


def read_lines(path):
    """Yield complete lines (terminated by a newline) as bytes; drop a trailing partial line."""
    with open(path, "rb") as handle:
        for raw in handle:
            if raw.endswith(b"\n"):
                yield raw


class Response:
    __slots__ = ("id", "ts", "ts_text", "owner", "terminal", "stop_model", "stop_wire",
                 "last_model", "last_wire", "classes", "split", "unsplit", "files", "bedrock")

    def __init__(self, rid):
        self.id = rid
        self.ts = None
        self.ts_text = None
        self.owner = None
        self.terminal = False
        self.stop_model = self.stop_wire = None
        self.last_model = self.last_wire = None
        self.classes = {"input": None, "output": None, "cacheRead": None}
        self.split = {"5m": None, "1h": None}
        self.unsplit = None
        self.files = set()
        self.bedrock = False


def bump(current, value):
    if value is None:
        return current
    return value if current is None or value > current else current


def scan_file(path, owner, responses, stats):
    for raw in read_lines(path):
        try:
            obj = json.loads(raw)
        except ValueError:
            stats["malformed"] += 1
            continue
        if not isinstance(obj, dict) or obj.get("type") != "assistant":
            continue
        msg = obj.get("message")
        if not isinstance(msg, dict):
            continue
        usage = msg.get("usage")
        rid = msg.get("id")
        if not isinstance(usage, dict) or not isinstance(rid, str) or not rid:
            continue
        if msg.get("model") == "<synthetic>" or obj.get("isApiErrorMessage") is True:
            continue
        ts = parse_instant(obj.get("timestamp"))
        if ts is None:
            stats["badTimestampLines"] += 1
            continue
        r = responses.get(rid)
        if r is None:
            r = responses[rid] = Response(rid)
        r.files.add(owner)
        if r.ts is None or ts < r.ts:
            r.ts, r.ts_text, r.owner = ts, obj["timestamp"], owner
        r.classes["input"] = bump(r.classes["input"], as_count(usage.get("input_tokens")))
        r.classes["output"] = bump(r.classes["output"], as_count(usage.get("output_tokens")))
        r.classes["cacheRead"] = bump(r.classes["cacheRead"], as_count(usage.get("cache_read_input_tokens")))
        r.unsplit = bump(r.unsplit, as_count(usage.get("cache_creation_input_tokens")))
        cc = usage.get("cache_creation")
        if isinstance(cc, dict):
            r.split["5m"] = bump(r.split["5m"], as_count(cc.get("ephemeral_5m_input_tokens")))
            r.split["1h"] = bump(r.split["1h"], as_count(cc.get("ephemeral_1h_input_tokens")))
        model = msg.get("model") if isinstance(msg.get("model"), str) else None
        wire = obj.get("requestedModel") if isinstance(obj.get("requestedModel"), str) else None
        r.last_model, r.last_wire = model, wire
        if (rid.startswith("msg_bdrk_") or (wire is not None and "anthropic." in wire)
                or obj.get("provider") == "amazon-bedrock"):
            r.bedrock = True
        if msg.get("stop_reason") is not None:
            r.terminal = True
            r.stop_model, r.stop_wire = model, wire


def finish(r):
    """Resolve a response into final token classes (None = absent) and model facts."""
    if r.split["5m"] is not None or r.split["1h"] is not None:
        w5 = r.split["5m"] if r.split["5m"] is not None else 0
        w1 = r.split["1h"] if r.split["1h"] is not None else 0
    elif r.unsplit is not None:
        w5, w1 = r.unsplit, 0
    else:
        w5 = w1 = None
    tokens = dict(r.classes, cacheWrite5m=w5, cacheWrite1h=w1)
    if r.terminal:
        model, wire = r.stop_model, r.stop_wire
    else:
        model, wire = r.last_model, r.last_wire
    return tokens, model or "unknown", wire


def load_catalog(path):
    with open(path, "r", encoding="utf-8") as handle:
        cat = json.load(handle)
    per = Decimal(str(cat.get("per_tokens", 1000000)))
    entries = []
    for e in cat["entries"]:
        start = parse_instant(e["effective_from"]) if e.get("effective_from") else None
        end = parse_instant(e["effective_before"]) if e.get("effective_before") else None
        entries.append((e, start, end))
    return cat.get("revision"), per, entries


def catalog_model(observed):
    name = observed[:-4] if observed.endswith("[1m]") else observed
    return "anthropic." + name if name.startswith("claude-") else name


def route_for(wire):
    if isinstance(wire, str):
        if wire.startswith("global."):
            return "global", False
        if wire.startswith("us."):
            return "us_geo", False
    return "global", True


def price(tokens, model, route, ts, per, entries):
    """Return (cost Decimal or None, long_context bool, unpriced reason or None)."""
    cat_model = catalog_model(model)
    found = [e for e, s, b in entries
             if e["model"] == cat_model and e["route"] == route and e.get("tier") == "standard"
             and (s is None or s <= ts) and (b is None or ts < b)]
    if not found:
        return None, False, "model-not-in-catalog"
    if len(found) > 1:
        return None, False, "rate-ambiguous"
    e = found[0]
    if any(tokens[c] is None for c in CLASSES):
        return None, False, "token-class-missing"
    cw = e.get("cache_write") or {}
    if tokens["cacheWrite5m"] and "5m" not in cw:
        return None, False, "cache-write-5m-rate-missing"
    if tokens["cacheWrite1h"] and "1h" not in cw:
        return None, False, "cache-write-1h-rate-missing"
    rates = {
        "input": Decimal(e["input"]), "output": Decimal(e["output"]),
        "cacheRead": Decimal(e["cache_read"]),
        "cacheWrite5m": Decimal(cw["5m"]) if "5m" in cw else Decimal(0),
        "cacheWrite1h": Decimal(cw["1h"]) if "1h" in cw else Decimal(0),
    }
    long_ctx = False
    threshold = e.get("long_context_threshold")
    if threshold is not None:
        prompt = tokens["input"] + tokens["cacheRead"] + tokens["cacheWrite5m"] + tokens["cacheWrite1h"]
        if prompt > threshold:
            mult = e.get("long_multipliers")
            if not mult:
                return None, False, "long-context-multipliers-missing"
            long_ctx = True
            rates["input"] *= Decimal(mult["input"])
            rates["output"] *= Decimal(mult["output"])
            rates["cacheRead"] *= Decimal(mult["cache_read"])
            rates["cacheWrite5m"] *= Decimal(mult["cache_write"])
            rates["cacheWrite1h"] *= Decimal(mult["cache_write"])
    total = sum(tokens[c] * rates[c] for c in CLASSES)
    return total / per, long_ctx, None


def money(value):
    text = format(value, "f")
    if "." in text:
        text = text.rstrip("0").rstrip(".")
    return "0" if text in ("", "-0") else text


class Bucket:
    def __init__(self):
        self.n = dict.fromkeys(COUNTERS, 0)
        self.cost = Decimal(0)
        self.unpriced = self.route_assumed = self.long_context = 0
        self.reasons = {}
        self.sub = dict.fromkeys(SUB_COUNTERS, 0)

    def add_subscription(self, tokens, terminal):
        self.sub["responses"] += 1
        if not terminal:
            self.sub["nonTerminal"] += 1
        for c in CLASSES:
            self.sub[c] += tokens[c] or 0

    def add_response(self, tokens, terminal, cost, long_ctx, reason, assumed):
        self.n["responses"] += 1
        if not terminal:
            self.n["nonTerminal"] += 1
        for c in CLASSES:
            self.n[c] += tokens[c] or 0
        if cost is None:
            self.unpriced += 1
            self.reasons[reason] = self.reasons.get(reason, 0) + 1
        else:
            self.cost += cost
        self.route_assumed += 1 if assumed else 0
        self.long_context += 1 if long_ctx else 0

    def merge(self, other):
        for k in COUNTERS:
            self.n[k] += other.n[k]
        self.cost += other.cost
        self.unpriced += other.unpriced
        self.route_assumed += other.route_assumed
        self.long_context += other.long_context
        for k, v in other.reasons.items():
            self.reasons[k] = self.reasons.get(k, 0) + v
        for k in SUB_COUNTERS:
            self.sub[k] += other.sub[k]

    def as_dict(self):
        d = dict(self.n)
        d.update(costUSD=money(self.cost), unpriced=self.unpriced,
                 routeAssumed=self.route_assumed, longContext=self.long_context,
                 unpricedReasons=dict(sorted(self.reasons.items())),
                 subscription=dict(self.sub))
        return d


def recount(projects_dir, session, start=None, end=None, catalog_path=DEFAULT_CATALOG):
    """Return the result dict. start/end are RFC 3339 strings or None."""
    projects = Path(projects_dir)
    main_path = projects / (session + ".jsonl")
    if not main_path.is_file():
        raise FileNotFoundError(str(main_path))
    lo = parse_instant(start) if start else None
    hi = parse_instant(end) if end else None
    revision, per, entries = load_catalog(catalog_path)

    sub_dir = projects / session / "subagents"
    agent_files = {}
    agent_dirs = [sub_dir]
    wf_dir = sub_dir / "workflows"
    if wf_dir.is_dir():
        agent_dirs += sorted(d for d in wf_dir.iterdir() if d.name.startswith("wf_") and d.is_dir())
    for d in agent_dirs:
        if not d.is_dir():
            continue
        for p in d.iterdir():
            if p.name.startswith("agent-") and p.name.endswith(".jsonl") and p.is_file():
                agent_files[p.name[len("agent-"):-len(".jsonl")]] = p
    order = ["main"] + sorted(agent_files)  # owner tie-break order
    stats = {"malformed": 0, "badTimestampLines": 0}
    responses = {}
    scan_file(main_path, "main", responses, stats)
    for aid in sorted(agent_files):
        scan_file(agent_files[aid], aid, responses, stats)

    sidecars = {}
    without_sidecar = 0
    for aid in sorted(agent_files):
        meta = None
        try:
            with open(agent_files[aid].with_name("agent-" + aid + ".meta.json"), "r", encoding="utf-8") as h:
                meta = json.load(h)
        except (OSError, ValueError):
            meta = None
        if isinstance(meta, dict):
            sidecars[aid] = meta
        else:
            without_sidecar += 1

    # run -> model -> Bucket, plus first/last timestamps per run
    runs = {k: {"models": {}, "first": None, "last": None} for k in order}
    several = 0
    for r in responses.values():
        if len(r.files) > 1:
            several += 1
        if (lo is not None and r.ts < lo) or (hi is not None and r.ts >= hi):
            continue
        tokens, model, wire = finish(r)
        run = runs[r.owner]
        bucket = run["models"].setdefault(model, Bucket())
        if r.bedrock:
            route, assumed = route_for(wire)
            cost, long_ctx, reason = price(tokens, model, route, r.ts, per, entries)
            bucket.add_response(tokens, r.terminal, cost, long_ctx, reason, assumed)
        else:
            bucket.add_subscription(tokens, r.terminal)
        if run["first"] is None or r.ts < run["first"][0]:
            run["first"] = (r.ts, r.ts_text)
        if run["last"] is None or r.ts > run["last"][0]:
            run["last"] = (r.ts, r.ts_text)

    def run_key(aid):
        first = runs[aid]["first"]
        return (first is None, first[0] if first else 0, aid)

    out_runs = []
    totals = {"main": Bucket(), "subagents": Bucket(), "total": Bucket()}
    for rid in ["main"] + sorted((a for a in order if a != "main"), key=run_key):
        run = runs[rid]
        total = Bucket()
        models = []
        for model in sorted(run["models"]):
            b = run["models"][model]
            total.merge(b)
            models.append(dict(model=model, **b.as_dict()))
        meta = sidecars.get(rid, {}) if rid != "main" else {}
        alias, atype = meta.get("model"), meta.get("agentType")
        out_runs.append({
            "run": "main" if rid == "main" else "agent-" + rid,
            "agentId": None if rid == "main" else rid,
            "requestedAlias": alias if isinstance(alias, str) else None,
            "agentType": atype if isinstance(atype, str) else None,
            "firstTimestamp": run["first"][1] if run["first"] else None,
            "lastTimestamp": run["last"][1] if run["last"] else None,
            "models": models,
            "total": total.as_dict(),
        })
        totals["main" if rid == "main" else "subagents"].merge(total)
        totals["total"].merge(total)
    return {
        "session": session, "catalogRevision": revision, "from": start, "to": end,
        "runs": out_runs,
        "main": totals["main"].as_dict(),
        "subagents": totals["subagents"].as_dict(),
        "total": totals["total"].as_dict(),
        "responsesSeenInSeveralFiles": several,
        "malformedLines": stats["malformed"],
        "badTimestampLines": stats["badTimestampLines"],
        "subagentFilesWithoutSidecar": without_sidecar,
    }


def render_text(result):
    cols = ["responses", "nonTerminal", "input", "output", "cacheRead",
            "cacheWrite5m", "cacheWrite1h", "costUSD", "unpriced", "routeAssumed", "longContext"]

    def cells(b):
        sub = b["subscription"]
        return [str(b[c]) for c in cols] + [str(sub["responses"]),
                                            str(sum(sub[c] for c in CLASSES))]
    rows = []
    for run in result["runs"]:
        label = run["run"] + (" (%s)" % run["agentType"] if run["agentType"] else "")
        for m in run["models"]:
            rows.append([label, m["model"]] + cells(m))
        rows.append([label, "TOTAL"] + cells(run["total"]))
    for name in ("main", "subagents", "total"):
        rows.append([name.upper(), ""] + cells(result[name]))
    header = ["run", "model"] + cols + ["subResponses", "subTokens"]
    widths = [max(len(r[i]) for r in rows + [header]) for i in range(len(header))]

    def fmt(r):
        cells = [r[i].ljust(widths[i]) if i < 2 else r[i].rjust(widths[i]) for i in range(len(r))]
        return "  ".join(cells).rstrip()
    lines = ["session %s  catalog %s  from %s  to %s" % (
        result["session"], result["catalogRevision"], result["from"], result["to"]),
        fmt(header)] + [fmt(r) for r in rows]
    lines.append("responsesSeenInSeveralFiles=%d malformedLines=%d badTimestampLines=%d "
                 "subagentFilesWithoutSidecar=%d" % (
                     result["responsesSeenInSeveralFiles"], result["malformedLines"],
                     result["badTimestampLines"], result["subagentFilesWithoutSidecar"]))
    return "\n".join(lines) + "\n"


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--projects-dir", required=True)
    ap.add_argument("--session", required=True)
    ap.add_argument("--from", dest="start")
    ap.add_argument("--to", dest="end")
    ap.add_argument("--catalog", default=str(DEFAULT_CATALOG))
    ap.add_argument("--format", choices=("json", "text"), default="json")
    args = ap.parse_args(argv)
    for label, value in (("--from", args.start), ("--to", args.end)):
        if value is not None and parse_instant(value) is None:
            print("invalid %s timestamp" % label, file=sys.stderr)
            return 2
    try:
        result = recount(args.projects_dir, args.session, args.start, args.end, args.catalog)
    except FileNotFoundError as exc:
        print("main session file not found: %s" % Path(str(exc)).name, file=sys.stderr)
        return 2
    if args.format == "json":
        json.dump(result, sys.stdout, indent=2)
        sys.stdout.write("\n")
    else:
        sys.stdout.write(render_text(result))
    return 0


if __name__ == "__main__":
    sys.exit(main())
