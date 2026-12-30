#!/usr/bin/env python3
"""Emit the rolling Spend & Efficiency Trend, Project Spend Matrix (PSM), and Model Mix."""

import argparse
import datetime
import os
import sqlite3
import sys
from collections import defaultdict
from pathlib import Path
from zoneinfo import ZoneInfo

# Exhaustive 4-tier MPI-band token mix (always sums to 100%):
#   Frontier  (MPI >= 2.5): neon, opus, astra, fable
#   Mid       (MPI 1.0-2.4): hydrogen, sonnet, sol, terra, carbon, argon, glm, kimi
#   Workhorse (MPI 0.3-0.9): mai-code-2 (non-flash), gemini-*-flash (non-mai)
#   Floor     (MPI < 0.3):   haiku, mai-code-2-flash, luna, mini, nano
TIERS = ("frontier", "mid", "workhorse", "floor")


def classify_tier(model: str, cpm_fallback: float = 0.0) -> str:
    ml = (model or "").lower()
    if any(k in ml for k in ("haiku", "mai-code-2-flash", "luna", "nano", "-mini")):
        return "floor"
    if any(k in ml for k in ("neon", "opus", "astra", "fable")):
        return "frontier"
    if "mai-code-2" in ml or ("flash" in ml and "mai" not in ml):
        return "workhorse"
    if any(k in ml for k in ("hydrogen", "sonnet", "sol", "terra", "carbon", "argon", "glm", "kimi", "pro")):
        return "mid"
    # Fallback by effective $/Mtok so the 4 tiers always partition 100% of tokens
    if cpm_fallback >= 0.40:
        return "frontier"
    if cpm_fallback >= 0.16:
        return "mid"
    if cpm_fallback >= 0.05:
        return "workhorse"
    return "floor"

# Sol 6.1 OpenRouter / Copilot anchor rates ($ per 1M tokens) for MPI 2.00
SOL_IN = 2.0
SOL_OUT = 10.0
SOL_CR = 0.20
SOL_CW = 2.0


def find_db(explicit: str | None) -> Path:
    candidates = []
    if explicit:
        candidates.append(Path(explicit))
    env = os.environ.get("TOKENBADGER_LEDGER")
    if env:
        candidates.append(Path(env))
    candidates.extend([
        Path("/ctx/tokenbadger-state/ledger.sqlite"),
        Path.home() / ".local/state/tokenbadger/ledger.sqlite",
        Path.home() / ".local/share/tokenbadger/ledger.sqlite",
    ])
    for p in candidates:
        if p.exists():
            return p
    sys.exit(f"ledger.sqlite not found (checked: {', '.join(str(c) for c in candidates)})")


def proj_name(ws: str | None) -> str:
    if not ws:
        return "(none)"
    parts = [p for p in ws.strip("/").split("/") if p]
    if not parts:
        return ws
    name = parts[-1]
    if name == ".dotfiles":
        return "~/.dotfiles"
    return name


def compute_sol_anchor_per_mtok(conn: sqlite3.Connection, now_ms: int) -> float:
    """Return Sol 6.1 $/Mtok on trailing 7-day token shape (MPI 2.00 anchor)."""
    week_ms = now_ms - 7 * 86400 * 1000
    row = conn.execute(
        """
        SELECT COALESCE(SUM(input),0), COALESCE(SUM(output),0),
               COALESCE(SUM(cache_read),0),
               COALESCE(SUM(COALESCE(cw5m,0)+COALESCE(cw1h,0)+COALESCE(cw_unsplit,0)),0)
        FROM facts
        WHERE at_ms >= ? AND at_ms <= ?
          AND (lower(COALESCE(other_provider, '')) LIKE '%copilot%' OR route = 'copilot')
        """,
        (week_ms, now_ms),
    ).fetchone()
    inp, out, cr, cw = (x or 0 for x in row)
    tot = inp + out + cr + cw
    if tot <= 0:
        return 0.3345
    sol_cost = (inp * SOL_IN + out * SOL_OUT + cr * SOL_CR + cw * SOL_CW) / 1e6
    return sol_cost / (tot / 1e6)


def main() -> None:
    ap = argparse.ArgumentParser(description="TokenBadger rolling spend & efficiency breakdown")
    ap.add_argument("--hours", type=float, default=4.0, help="Rolling window in hours (default: 4)")
    ap.add_argument("--bucket-min", type=int, default=30, help="Bucket width in minutes (default: 30)")
    ap.add_argument("--tz", default="America/New_York", help="IANA timezone (default: America/New_York)")
    ap.add_argument("--db", default=None, help="Path to ledger.sqlite")
    ap.add_argument("--top-projects", type=int, default=12, help="Max projects in PSM before grouping")
    args = ap.parse_args()

    tz = ZoneInfo(args.tz)
    db_path = find_db(args.db)
    conn = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)

    now_ms = conn.execute("SELECT MAX(at_ms) FROM facts").fetchone()[0]
    if not now_ms:
        sys.exit("ledger has no facts")

    now_dt = datetime.datetime.fromtimestamp(now_ms / 1000, tz=tz)
    bmin = args.bucket_min
    n_buckets = max(1, int(round((args.hours * 60) / bmin)))

    # Floor current bucket boundary
    minute_of_day = now_dt.hour * 60 + now_dt.minute
    floored_min = (minute_of_day // bmin) * bmin
    end_floor = now_dt.replace(hour=0, minute=0, second=0, microsecond=0) + datetime.timedelta(minutes=floored_min)
    start_dt = end_floor - datetime.timedelta(minutes=bmin * (n_buckets - 1))
    start_ms = int(start_dt.timestamp() * 1000)

    buckets = [start_dt + datetime.timedelta(minutes=bmin * i) for i in range(n_buckets)]
    multi_day = n_buckets * bmin > 24 * 60
    lbl_fmt = "%m-%d %H:%M" if multi_day else "%H:%M"
    b_labels = [b.strftime(lbl_fmt) for b in buckets]

    rows = conn.execute(
        """
        SELECT at_ms, model, workspace, input, output, cache_read,
               COALESCE(cw5m,0)+COALESCE(cw1h,0)+COALESCE(cw_unsplit,0) AS cw,
               cost_pico
        FROM facts
        WHERE at_ms >= ? AND at_ms <= ?
          AND priced = 1
          AND COALESCE(response_kind, '') != 'compaction_failed'
        """,
        (start_ms, now_ms),
    ).fetchall()

    sol_eff = compute_sol_anchor_per_mtok(conn, now_ms)

    b_stats = defaultdict(lambda: {
        "turns": 0, "tok": 0, "cost": 0.0, "inp": 0, "cr": 0,
        "frontier": 0, "mid": 0, "workhorse": 0, "floor": 0,
    })
    m_stats = defaultdict(lambda: {"turns": 0, "tok": 0, "cost": 0.0, "inp": 0, "cr": 0})
    p_b = defaultdict(lambda: defaultdict(float))
    p_tot = defaultdict(float)

    tot_turns = 0
    tot_tok = 0
    tot_cost = 0.0

    for at_ms, model, ws, inp, out, cr, cw, cost_pico in rows:
        dt = datetime.datetime.fromtimestamp(at_ms / 1000, tz=tz)
        idx = int((dt - start_dt).total_seconds() // (bmin * 60))
        if idx < 0 or idx >= n_buckets:
            continue
        inp = inp or 0
        out = out or 0
        cr = cr or 0
        cw = cw or 0
        tok = inp + out + cr + cw
        cost = (cost_pico or 0) / 1e12

        tot_turns += 1
        tot_tok += tok
        tot_cost += cost

        st = b_stats[idx]
        st["turns"] += 1
        st["tok"] += tok
        st["cost"] += cost
        st["inp"] += inp
        st["cr"] += cr
        cpm_turn = (cost / (tok / 1e6)) if tok > 0 else 0.0
        st[classify_tier(model, cpm_turn)] += tok

        ms = m_stats[model or "(unknown)"]
        ms["turns"] += 1
        ms["tok"] += tok
        ms["cost"] += cost
        ms["inp"] += inp
        ms["cr"] += cr

        pn = proj_name(ws)
        p_b[pn][idx] += cost
        p_tot[pn] += cost

    elapsed_hrs = (now_dt - start_dt).total_seconds() / 3600.0
    tz_abbr = now_dt.strftime("%Z")
    mtok_total = tot_tok / 1e6
    cpm_total = (tot_cost / mtok_total) if mtok_total > 0 else 0.0
    blended_mpi = (cpm_total / (sol_eff / 2.0)) if sol_eff > 0 else 0.0

    print(
        f"Last ~{elapsed_hrs:.1f} hours (`{start_dt.strftime('%H:%M')} → {now_dt.strftime('%H:%M')} {tz_abbr}`): "
        f"**{tot_turns:,} turns** | **{mtok_total:.2f}M tokens** | **${tot_cost:.2f} API-equiv** | "
        f"Blended MPI: **{blended_mpi:.2f}** (`${cpm_total:.2f}/Mtok`)\n"
    )

    # Identify best-efficiency complete bucket for subtle bold highlight
    complete_cpms = []
    for i in range(n_buckets - 1):
        st = b_stats[i]
        if st["tok"] > 0:
            complete_cpms.append((st["cost"] / (st["tok"] / 1e6), i))
    best_idx = min(complete_cpms)[1] if complete_cpms else -1

    print(f"### {bmin}-Minute Spend & Efficiency Trend ({tz_abbr})\n")
    print(f"| Window ({tz_abbr}) | Turns | Tokens | Spend | $/1M | Cache Hit | Frontier | Mid | Workhorse | Floor |")
    print("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|")
    for i, bl in enumerate(b_labels):
        st = b_stats[i]
        is_last = i == n_buckets - 1
        end_dt = now_dt if is_last else (buckets[i] + datetime.timedelta(minutes=bmin))
        win = f"`{bl}-{end_dt.strftime('%H:%M')}{'*' if is_last else ''}`"
        mtok = st["tok"] / 1e6
        cpm = (st["cost"] / mtok) if mtok > 0 else 0.0
        denom = st["inp"] + st["cr"]
        chit = (100.0 * st["cr"] / denom) if denom > 0 else 0.0
        pcts = [((100.0 * st[t] / st["tok"]) if st["tok"] > 0 else 0.0) for t in TIERS]

        spend_s = f"**${st['cost']:.1f}**"
        if is_last:
            elapsed_m = max(1.0, (now_dt - buckets[i]).total_seconds() / 60.0)
            if elapsed_m < bmin - 0.5:
                pace = st["cost"] * (bmin / elapsed_m)
                spend_s = f"**${st['cost']:.1f}** *(pace ${pace:.1f})*"

        cpm_s = f"**${cpm:.2f}**" if i == best_idx else f"${cpm:.2f}"
        chit_s = f"**{chit:.1f}%**" if i == best_idx else f"{chit:.1f}%"
        tier_cols = [f"**{p:.1f}%**" if i == best_idx else f"{p:.1f}%" for p in pcts]

        print(f"| {win} | {st['turns']:,} | {mtok:.1f}M | {spend_s} | {cpm_s} | {chit_s} | " + " | ".join(tier_cols) + " |")
    print("\n*Token-share tiers (sum to 100%): **Frontier** (`neon`, `opus`, `astra`, `fable`) · **Mid** (`hydrogen`, `sonnet`, `sol`, `terra`) · **Workhorse** (`mai-code-2`) · **Floor** (`haiku`, `mai-code-2-flash`, `luna`).*")

    print(f"\n### Project Spend Matrix ($, {tz_abbr} {bmin}-Min Chunks)\n")
    col_hdrs = [f"{bl}{'*' if i == n_buckets - 1 else ''}" for i, bl in enumerate(b_labels)]
    print("| Project | " + " | ".join(col_hdrs) + " | Total |")
    print("|---|" + "---:|" * (n_buckets + 1))

    # Peak threshold per cell for bold emphasis
    top_projs = sorted(p_tot.items(), key=lambda kv: -kv[1])
    shown = top_projs[: args.top_projects]
    rest = top_projs[args.top_projects :]

    for pn, pt in shown:
        row_max = max((p_b[pn][i] for i in range(n_buckets)), default=0.0)
        cells = []
        for i in range(n_buckets):
            v = p_b[pn][i]
            s = f"${v:.1f}"
            if v >= 3.5 and v >= row_max * 0.99 and pt >= 5.0:
                s = f"**{s}**"
            cells.append(s)
        print(f"| `{pn}` | " + " | ".join(cells) + f" | **${pt:.1f}** |")

    if rest:
        other_t = sum(pt for _, pt in rest)
        cells = [f"${sum(p_b[pn][i] for pn, _ in rest):.1f}" for i in range(n_buckets)]
        print(f"| `(other)` | " + " | ".join(cells) + f" | **${other_t:.1f}** |")

    tot_cells = [f"**${b_stats[i]['cost']:.1f}**" for i in range(n_buckets)]
    print("| **Total** | " + " | ".join(tot_cells) + f" | **${tot_cost:.1f}** |")

    print(f"\n### Model Mix (`{start_dt.strftime('%H:%M')} → {now_dt.strftime('%H:%M')} {tz_abbr}`)\n")
    print("| Model | Turns | Tokens | Spend | Share | $/1M | Cache Hit |")
    print("|---|---:|---:|---:|---:|---:|---:|")
    for model, ms in sorted(m_stats.items(), key=lambda kv: -kv[1]["cost"]):
        mtok = ms["tok"] / 1e6
        cpm = (ms["cost"] / mtok) if mtok > 0 else 0.0
        denom = ms["inp"] + ms["cr"]
        chit = (100.0 * ms["cr"] / denom) if denom > 0 else 0.0
        share = (100.0 * ms["cost"] / tot_cost) if tot_cost > 0 else 0.0
        print(
            f"| `{model}` | {ms['turns']:,} | {mtok:.1f}M | **${ms['cost']:.2f}** | "
            f"{share:.1f}% | ${cpm:.2f} | {chit:.1f}% |"
        )


if __name__ == "__main__":
    main()
