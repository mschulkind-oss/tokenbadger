#!/usr/bin/env python3
"""Measure unexpected prompt-cache evictions (prefix survival) by provider, model, and idle gap.

Unlike raw cache hit rate (cache_read / total_input), which is confounded by single-turn
sessions and large newly appended tool outputs, this audit measures *prefix survival* on
true multi-turn continuations:

  For consecutive turns (i-1, i) within the same run_id, normalized model, and provider:
    - Filter: prev_ctx >= min_ctx (default 10,000) AND cur_ctx >= prev_ctx (excludes
      compaction / session resets where the prefix shrank).
    - Metric: retained = cur.cache_read / prev_ctx
      - SURVIVED: cur.cache_read >= 0.80 * prev_ctx  (prefix stayed hot)
      - EVICTED:  cur.cache_read <  0.50 * prev_ctx  (unexpected cache miss / eviction)
      - ZERO:     cur.cache_read == 0                (total cold miss)

Reports Wilson 95% confidence intervals per idle-gap bucket so small-n cells and data
gaps are explicit.
"""

from __future__ import annotations

import argparse
import json
import math
import os
import sqlite3
import time
from collections import defaultdict
from dataclasses import dataclass, field


BUCKETS = [
    ("<1m", 0, 60),
    ("1-3m", 60, 180),
    ("3-5m", 180, 300),
    ("5-6m", 300, 360),
    ("6-15m", 360, 900),
    ("15-30m", 900, 1800),
    ("30-55m", 1800, 3300),
    ("55-65m", 3300, 3900),
    (">65m", 3900, 1e12),
]


def norm_model(m: str) -> str:
    m = m.strip()
    for pfx in ("global.openai.", "global.anthropic.", "global.amazon.", "us.anthropic.", "us.openai."):
        if m.startswith(pfx):
            m = m[len(pfx):]
    m = m.replace("claude-haiku-5.5", "claude-haiku-5-5")
    m = m.replace("claude-sonnet-5.5", "claude-sonnet-5-5")
    m = m.replace("claude-opus-5.5", "claude-opus-5-5")
    return m


def wilson_ci(k: int, n: int, z: float = 1.96) -> tuple[float, float]:
    if n == 0:
        return (0.0, 1.0)
    p = k / n
    denom = 1.0 + z * z / n
    center = (p + z * z / (2.0 * n)) / denom
    half = (z * math.sqrt((p * (1.0 - p) + z * z / (4.0 * n)) / n)) / denom
    return (max(0.0, center - half), min(1.0, center + half))


@dataclass
class Cell:
    n: int = 0
    survived: int = 0
    evicted: int = 0
    zero: int = 0
    evicted_tokens: int = 0
    total_prev_tokens: int = 0

    def add(self, prev_ctx: int, cur_cr: int) -> None:
        self.n += 1
        self.total_prev_tokens += prev_ctx
        ratio = cur_cr / prev_ctx if prev_ctx > 0 else 0.0
        if ratio >= 0.80:
            self.survived += 1
        if ratio < 0.50:
            self.evicted += 1
            self.evicted_tokens += max(0, prev_ctx - cur_cr)
        if cur_cr == 0:
            self.zero += 1


def default_db_path() -> str:
    for p in (
        "/ctx/tokenbadger-state/ledger.sqlite",
        os.path.expanduser("~/.local/share/tokenbadger/ledger.sqlite"),
    ):
        if os.path.exists(p):
            return p
    return os.path.expanduser("~/.local/share/tokenbadger/ledger.sqlite")


def is_assistant_turn(harness: str, response_kind: str) -> bool:
    """Return True only for genuine multi-turn conversation assistant turns.

    - Pi session transcripts tag normal assistant turns with response_kind='assistant',
      while non-conversation rows carry 'compaction', 'branch_summary', 'usage', 'recap',
      'subagent', 'compaction_failed', etc., and stateless auxiliary logs (pi-automode.jsonl)
      carry response_kind=''.
    - Other harnesses (e.g. Claude Code) emit normal assistant turns with response_kind=''
      or 'assistant'.
    """
    rk = (response_kind or "").strip()
    if harness == "pi":
        return rk == "assistant"
    return rk in ("", "assistant")


def run_audit(db_path: str, days: int, min_ctx: int) -> dict:
    con = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    con.row_factory = sqlite3.Row
    since_ms = int((time.time() - days * 86400) * 1000)

    # 1. Primary: facts table (exact run_id grouping, non-overlapping input/cr/cw).
    # Order by (run_id, at_ms, id) and reset prev=None on any non-assistant row
    # (such as compaction or branch_summary) so post-compaction turns are never
    # falsely compared against the compaction summary call or pre-compaction context.
    rows = con.execute(
        """
        SELECT run_id, id, at_ms, harness, response_kind, model,
               CASE
                 WHEN bedrock = 1 THEN 'bedrock'
                 WHEN other_provider != '' THEN other_provider
                 ELSE channel
               END AS src,
               COALESCE(input, 0) AS inp,
               COALESCE(cache_read, 0) AS cr,
               (COALESCE(cw5m, 0) + COALESCE(cw1h, 0) + COALESCE(cw_unsplit, 0)) AS cw
        FROM facts
        WHERE at_ms >= ? AND terminal = 1
        ORDER BY run_id, at_ms, id
        """,
        (since_ms,),
    ).fetchall()

    facts_cells: dict[tuple[str, str], dict[str, Cell]] = defaultdict(lambda: defaultdict(Cell))
    prev = None
    for r in rows:
        if not is_assistant_turn(r["harness"], r["response_kind"]):
            # Break the continuation chain on compaction / branch_summary / auxiliary rows.
            prev = None
            continue
        cur_ctx = r["inp"] + r["cr"] + r["cw"]
        if (
            prev is not None
            and prev["run_id"] == r["run_id"]
            and norm_model(prev["model"]) == norm_model(r["model"])
            and prev["src"] == r["src"]
        ):
            prev_ctx = prev["inp"] + prev["cr"] + prev["cw"]
            gap_s = (r["at_ms"] - prev["at_ms"]) / 1000.0
            # True continuation: prior turn had meaningful cacheable prefix AND prefix did not shrink (no compaction)
            if gap_s >= 0 and prev_ctx >= min_ctx and cur_ctx >= prev_ctx:
                for bname, lo, hi in BUCKETS:
                    if lo <= gap_s < hi:
                        facts_cells[(norm_model(r["model"]), r["src"])][bname].add(prev_ctx, r["cr"])
                        break
        prev = r

    # 2. Supplementary: wire_events for Copilot OpenAI models (e.g. gpt-6.2-sol) where facts may be sparse.
    # Note: on OpenAI /responses via Copilot, wire input_tokens INCLUDES cache_read_tokens!
    wrows = con.execute(
        """
        SELECT pid, at_ms, model, provider,
               COALESCE(input_tokens, 0) AS inp,
               COALESCE(cache_read_tokens, 0) AS cr,
               COALESCE(cache_write_tokens, 0) AS cw
        FROM wire_events
        WHERE at_ms >= ? AND provider IN ('github-copilot', 'bedrock')
          AND (model LIKE '%sol%' OR model LIKE '%luna%' OR model LIKE '%terra%' OR model LIKE '%opus-5%' OR model LIKE '%sonnet-5%' OR model LIKE '%haiku-5%')
        ORDER BY pid, provider, model, at_ms
        """,
        (since_ms,),
    ).fetchall()

    wire_cells: dict[tuple[str, str], dict[str, Cell]] = defaultdict(lambda: defaultdict(Cell))
    prev = None
    for r in wrows:
        m = norm_model(r["model"])
        # OpenAI /responses on Copilot reports input_tokens as TOTAL (inclusive of cache_read_tokens).
        if r["provider"] == "github-copilot" and ("sol" in m or "luna" in m or "terra" in m or "gpt-" in m):
            cur_ctx = max(r["inp"], r["cr"])
        else:
            cur_ctx = r["inp"] + r["cr"] + r["cw"]
        if (
            prev is not None
            and prev["pid"] == r["pid"]
            and norm_model(prev["model"]) == m
            and prev["provider"] == r["provider"]
        ):
            if prev["provider"] == "github-copilot" and ("sol" in m or "luna" in m or "terra" in m or "gpt-" in m):
                prev_ctx = max(prev["inp"], prev["cr"])
            else:
                prev_ctx = prev["inp"] + prev["cr"] + prev["cw"]
            gap_s = (r["at_ms"] - prev["at_ms"]) / 1000.0
            if 0 <= gap_s < 7200 and prev_ctx >= min_ctx and cur_ctx >= prev_ctx:
                for bname, lo, hi in BUCKETS:
                    if lo <= gap_s < hi:
                        wire_cells[(m, r["provider"])][bname].add(prev_ctx, r["cr"])
                        break
        prev = r

    def serialize(tbl):
        out = {}
        for (m, src), bmap in sorted(tbl.items()):
            tot_n = sum(c.n for c in bmap.values())
            if tot_n < 10:
                continue
            out.setdefault(m, {})[src] = {
                bname: {
                    "n": c.n,
                    "survived": c.survived,
                    "evicted": c.evicted,
                    "zero": c.zero,
                    "eviction_pct": round(100.0 * c.evicted / c.n, 2),
                    "eviction_ci95_pct": [round(100.0 * x, 1) for x in wilson_ci(c.evicted, c.n)],
                    "evicted_mtok": round(c.evicted_tokens / 1e6, 2),
                }
                for bname, _, _ in BUCKETS
                if (c := bmap.get(bname)) and c.n > 0
            }
        return out

    return {
        "days": days,
        "min_ctx_tokens": min_ctx,
        "facts_continuations": serialize(facts_cells),
        "wire_continuations_pid_approx": serialize(wire_cells),
    }


def print_table(title: str, data: dict) -> None:
    print(f"\n=== {title} ===")
    for model, srcs in sorted(data.items()):
        # Only print models with >=1 provider of interest
        print(f"\n[{model}]")
        for src, bmap in sorted(srcs.items()):
            tot_n = sum(v["n"] for v in bmap.values())
            tot_ev = sum(v["evicted"] for v in bmap.values())
            tot_mtok = sum(v["evicted_mtok"] for v in bmap.values())
            print(f"  {src:16s} (total n={tot_n:6d}, evicted={tot_ev:5d} [{100*tot_ev/tot_n:4.1f}%], lost={tot_mtok:6.1f}M tok):")
            for bname, _, _ in BUCKETS:
                v = bmap.get(bname)
                if not v:
                    continue
                lo, hi = v["eviction_ci95_pct"]
                print(
                    f"    {bname:7s}: evict={v['eviction_pct']:5.1f}% [95% CI {lo:4.1f}–{hi:4.1f}%] "
                    f"(evict={v['evicted']:4d}/n={v['n']:6d}, zero={v['zero']:4d}, lost={v['evicted_mtok']:5.1f}M)"
                )


def main() -> None:
    ap = argparse.ArgumentParser(description="Audit unexpected prompt-cache evictions by provider, model, and idle gap.")
    ap.add_argument("--db", default=default_db_path(), help="Path to TokenBadger ledger.sqlite")
    ap.add_argument("--days", type=int, default=30, help="Lookback window in days (default: 30)")
    ap.add_argument("--min-ctx", type=int, default=10000, help="Minimum prior-turn context tokens (default: 10000)")
    ap.add_argument("--json-out", default="", help="Optional path to write full JSON output")
    args = ap.parse_args()

    res = run_audit(args.db, args.days, args.min_ctx)
    if args.json_out:
        with open(args.json_out, "w") as f:
            json.dump(res, f, indent=2)
    print_table(f"FACTS CONTINUATIONS (last {args.days}d, prev_ctx >= {args.min_ctx:,}, cur_ctx >= prev_ctx)", res["facts_continuations"])
    print_table(f"WIRE CONTINUATIONS (PID-grouped approx, last {args.days}d, prev_ctx >= {args.min_ctx:,})", res["wire_continuations_pid_approx"])


if __name__ == "__main__":
    main()
