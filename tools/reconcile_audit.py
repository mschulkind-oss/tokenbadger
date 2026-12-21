#!/usr/bin/env python3
"""Fast read-only reconciliation audit against TokenBadger's SQLite ledger.

Usage:
    python3 tools/reconcile_audit.py [--db PATH] [--hours 24] [--recent 2]

Separates real capture/reconciliation gaps from known non-actionable buckets
(0-token aborted turns and Go *.test fake transports) and checks deployed schema
version and unpriced catalog models in <1 second.
"""

import argparse
import os
import re
import sqlite3
import sys
import time
from pathlib import Path

DEFAULT_DBS = (
    "/ctx/tokenbadger-state/ledger.sqlite",
    os.path.expanduser("~/.local/state/tokenbadger/ledger.sqlite"),
)


def repo_schema_version() -> int | None:
    store_go = Path(__file__).resolve().parent.parent / "internal" / "ledger" / "store.go"
    if not store_go.exists():
        return None
    m = re.search(r"SchemaVersion\s*=\s*(\d+)", store_go.read_text(encoding="utf-8"))
    return int(m.group(1)) if m else None


def resolve_db(explicit: str | None) -> str:
    if explicit:
        return explicit
    for p in DEFAULT_DBS:
        if os.path.exists(p):
            return p
    raise SystemExit("No ledger.sqlite found; pass --db PATH")


def main() -> int:
    ap = argparse.ArgumentParser(description="Read-only TokenBadger wire reconciliation audit")
    ap.add_argument("--db", help="Path to ledger.sqlite (read-only)")
    ap.add_argument("--hours", type=float, default=24.0, help="Summary window in hours (default: 24)")
    ap.add_argument("--recent", type=float, default=2.0, help="Detailed residual window in hours (default: 2)")
    ap.add_argument("--limit", type=int, default=25, help="Max detail rows per section (default: 25)")
    args = ap.parse_args()

    db_path = resolve_db(args.db)
    db = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    cur = db.cursor()

    now_ms = int(time.time() * 1000)
    win_ms = now_ms - int(args.hours * 3600 * 1000)
    rec_ms = now_ms - int(args.recent * 3600 * 1000)
    w7_ms = now_ms - 7 * 24 * 3600 * 1000

    uv = cur.execute("PRAGMA user_version").fetchone()[0]
    expected_uv = repo_schema_version()
    uv_note = ""
    if expected_uv is not None and uv != expected_uv:
        uv_note = f"  [STALE DEPLOY: repo SchemaVersion={expected_uv}]"
    max_fact = cur.execute("SELECT datetime(max(at_ms)/1000, 'unixepoch') FROM facts").fetchone()[0]
    max_wire = cur.execute("SELECT datetime(max(at_ms)/1000, 'unixepoch') FROM wire_events").fetchone()[0]
    print(f"DB: {db_path}")
    print(f"Schema: user_version={uv}{uv_note}  latest_fact={max_fact}Z  latest_wire={max_wire}Z")

    print("\n=== Unpriced model-not-in-catalog (last 7d) ===")
    unpriced = cur.execute(
        """
        SELECT harness,
               CASE WHEN bedrock=1 THEN 'bedrock' WHEN other_provider!='' THEN other_provider ELSE 'direct' END AS prov,
               model, count(*) AS n
        FROM facts
        WHERE at_ms >= ? AND priced = 0 AND reason = 'model-not-in-catalog'
        GROUP BY 1,2,3 ORDER BY n DESC LIMIT 20
        """,
        (w7_ms,),
    ).fetchall()
    if not unpriced:
        print("  (none)")
    for h, p, m, n in unpriced:
        print(f"  {h:8s} {p:16s} {m:34s} {n:6d}")

    has_tok = "(COALESCE(f.input,0)+COALESCE(f.output,0)+COALESCE(f.cache_read,0)+COALESCE(f.cw5m,0)+COALESCE(f.cw1h,0)+COALESCE(f.cw_unsplit,0)) > 0"
    matched = "EXISTS (SELECT 1 FROM wire_events w WHERE w.matched_fact_id = f.id)"

    print(f"\n=== Session -> Wire Coverage (last {args.hours:g}h, token-bearing facts) ===")
    rows = cur.execute(
        f"""
        SELECT CASE WHEN f.bedrock=1 THEN 'bedrock' WHEN f.other_provider!='' THEN f.other_provider ELSE f.harness END AS prov,
               f.model,
               sum(CASE WHEN {has_tok} OR {matched} THEN 1 ELSE 0 END) AS total,
               sum(CASE WHEN {matched} THEN 1 ELSE 0 END) AS cap,
               sum(CASE WHEN {has_tok} AND NOT {matched} THEN 1 ELSE 0 END) AS miss,
               sum(CASE WHEN NOT ({has_tok}) AND NOT {matched} THEN 1 ELSE 0 END) AS ztok
        FROM facts f
        WHERE f.at_ms >= ? AND f.terminal = 1 AND f.response_kind NOT IN ('failed_compaction', 'subagent')
        GROUP BY 1,2
        HAVING total >= 3 OR miss > 0
        ORDER BY miss DESC, total DESC
        LIMIT 30
        """,
        (win_ms,),
    ).fetchall()
    for p, m, tot, cap, miss, ztok in rows:
        pct = 100.0 * cap / tot if tot else 100.0
        znote = f"  (zero_tok={ztok})" if ztok else ""
        print(f"  {p:16s} {m:34s} {cap:5d}/{tot:5d} ({pct:5.1f}%)  miss={miss}{znote}")

    print(f"\n=== Wire -> Session Coverage (last {args.hours:g}h, 2xx, excluding *.test mocks) ===")
    wrows = cur.execute(
        """
        SELECT provider, model,
               count(*) AS total,
               sum(CASE WHEN matched_fact_id IS NOT NULL THEN 1 ELSE 0 END) AS matched,
               sum(CASE WHEN matched_fact_id IS NULL THEN 1 ELSE 0 END) AS unlogged
        FROM wire_events
        WHERE at_ms >= ? AND http_status BETWEEN 200 AND 299
          AND NOT (comm LIKE '%.test' AND request_id = '' AND provider IN ('unknown', 'openai'))
        GROUP BY 1,2
        HAVING total >= 3 OR unlogged > 0
        ORDER BY unlogged DESC, total DESC
        LIMIT 30
        """,
        (win_ms,),
    ).fetchall()
    for p, m, tot, mat, unl in wrows:
        pct = 100.0 * mat / tot if tot else 100.0
        print(f"  {p:16s} {m:34s} {mat:5d}/{tot:5d} ({pct:5.1f}%)  unlogged={unl}")

    mock_cnt = cur.execute(
        """
        SELECT count(*) FROM wire_events
        WHERE at_ms >= ? AND http_status BETWEEN 200 AND 299 AND matched_fact_id IS NULL
          AND comm LIKE '%.test' AND request_id = '' AND provider IN ('unknown', 'openai')
        """,
        (win_ms,),
    ).fetchone()[0]
    if mock_cnt:
        print(f"  [excluded {mock_cnt} *.test mock wire rows with empty request_id]")

    print(f"\n=== Recent Non-Zero Session -> Wire Misses (last {args.recent:g}h) ===")
    rmiss = cur.execute(
        f"""
        SELECT f.id, datetime(f.at_ms/1000,'unixepoch'), f.harness,
               CASE WHEN f.bedrock=1 THEN 'bedrock' WHEN f.other_provider!='' THEN f.other_provider ELSE '' END,
               f.model, f.input, f.output, f.cache_read, f.response_kind,
               COALESCE((SELECT group_concat(request_id) FROM requests WHERE fact_id=f.id), '')
        FROM facts f
        WHERE f.at_ms >= ? AND f.terminal = 1 AND f.response_kind NOT IN ('failed_compaction', 'subagent')
          AND {has_tok} AND NOT {matched}
        ORDER BY f.at_ms DESC LIMIT ?
        """,
        (rec_ms, args.limit),
    ).fetchall()
    if not rmiss:
        print("  (none)")
    for r in rmiss:
        print(" ", r)

    print(f"\n=== Recent Real Wire -> Session Unlogged (last {args.recent:g}h, excl *.test mocks) ===")
    runl = cur.execute(
        """
        SELECT event_id, datetime(at_ms/1000,'unixepoch'), provider, model, comm, pid,
               input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, request_id
        FROM wire_events
        WHERE at_ms >= ? AND http_status BETWEEN 200 AND 299 AND matched_fact_id IS NULL
          AND NOT (comm LIKE '%.test' AND request_id = '' AND provider IN ('unknown', 'openai'))
        ORDER BY at_ms DESC LIMIT ?
        """,
        (rec_ms, args.limit),
    ).fetchall()
    if not runl:
        print("  (none)")
    for r in runl:
        print(" ", r)

    return 0


if __name__ == "__main__":
    sys.exit(main())
