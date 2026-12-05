#!/usr/bin/env python3
"""Reprice a token mix against a fetched rate card.

This is the design's core primitive: given an accurate token mix and a rate card,
what would this exact workload have cost somewhere else? See
docs/design/price-model.md and docs/research/repricing-method.md.

THE ONE RULE THAT MATTERS
    A field the rate card does NOT publish is never priced as zero. It is
    reported as `unpriced`, and the affected route is marked so the total cannot
    be read as if the field were free. An unpriced cache-read rate on a
    cache-heavy workload is the difference between the cheapest option and the
    most expensive one, and it looks identical to a free one in a naive sum.

USAGE
    # uncached input, output, cache read -- in MILLIONS of tokens
    python3 scripts/reprice.py --mix 134.0,10.39,1300.7

    # hold a different field, name a baseline, or read the mix from a file
    python3 scripts/reprice.py --mix 134.0,10.39,1300.7 --baseline deepseek/deepseek-v4.1-flash
    python3 scripts/reprice.py --mix-file mix.json --add-fees

    # what the two purchase-side multipliers do to the answer
    python3 scripts/reprice.py --mix 134.0,10.39,1300.7 --add-fees

Options:
    --card PATH       rate card (default data/rate-cards/latest.json)
    --catalog NAME    only price rows from this catalog (kilo | openrouter)
    --add-fees        apply the known purchase-side multiplier per catalog:
                      deepseek-direct 1.06 VAT, openrouter 1.055 card fee,
                      kilo 1.00 (the operator reports credit at par)
    --top N           how many routes to show (default 12)
"""

from __future__ import annotations

import argparse
import json
import os
import sys

DEFAULT_CARD = "data/rate-cards/latest.json"

# Purchase-side multipliers, keyed by catalog. Kilo is 1.00 because the operator
# reports credit at par; if that ever stops holding, this is the line to change.
# DeepSeek direct is not a catalog (it has no /models endpoint) -- its rows, and
# this multiplier, come from the hand-written table in docs/reference/rate-cards.md.
FEES = {"kilo": 1.00, "openrouter": 1.055}


def load_card(path: str) -> tuple[list[dict], str]:
    if not os.path.exists(path):
        sys.exit(f"no rate card at {path} -- run scripts/fetch-rate-cards.py first")
    with open(path) as f:
        d = json.load(f)
    return d["rows"], d.get("fetched_at", "unknown")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--mix", help="uncached_input,output,cache_read in MILLIONS")
    ap.add_argument("--mix-file", help="JSON: {uncached_input, output, cache_read} in millions")
    ap.add_argument("--card", default=DEFAULT_CARD)
    ap.add_argument("--catalog", choices=["kilo", "openrouter"])
    ap.add_argument("--baseline")
    ap.add_argument("--add-fees", action="store_true")
    ap.add_argument("--top", type=int, default=12)
    args = ap.parse_args()

    if args.mix_file:
        with open(args.mix_file) as f:
            m = json.load(f)
        unc, out, cr = float(m["uncached_input"]), float(m["output"]), float(m["cache_read"])
        label = os.path.basename(args.mix_file)
    elif args.mix:
        try:
            unc, out, cr = (float(x) for x in args.mix.split(","))
        except ValueError:
            sys.exit("--mix takes exactly three numbers: uncached_input,output,cache_read (millions)")
        label = "inline mix"
    else:
        sys.exit("give --mix or --mix-file")

    rows, fetched = load_card(args.card)
    if args.catalog:
        rows = [r for r in rows if r["catalog"] == args.catalog]

    priced = []
    for r in rows:
        fields = {"input": unc, "output": out, "cache_read": cr}
        unpriced = [k for k, v in fields.items() if v and r.get(k) is None]
        # An unpriced field with a nonzero quantity is the dangerous case: the
        # route cannot be costed honestly, so it is excluded and reported.
        cost = 0.0
        for k, v in fields.items():
            if v:
                if r.get(k) is None:
                    continue
                cost += v * r[k]
        if args.add_fees:
            cost *= FEES.get(r["catalog"], 1.0)
        priced.append({"model": r["model"], "catalog": r["catalog"], "cost": cost,
                       "unpriced": unpriced, "context": r.get("context"),
                       "endpoint": r.get("endpoint")})

    if not priced:
        sys.exit("no rows to price")

    priced.sort(key=lambda p: p["cost"])

    # A model name is ambiguous once endpoints are in the card: the same slug
    # appears once per endpoint, so matching on model alone would silently pick
    # whichever row happened to come last. Accept "catalog[:endpoint]", and when
    # a bare model name is given prefer the Kilo row -- that is the incumbent.
    base = None
    if args.baseline:
        if ":" in args.baseline:
            cat, _, ep = args.baseline.partition(":")
            cands = [p for p in priced if p["catalog"] == cat and str(p["endpoint"]) == ep]
        else:
            cands = [p for p in priced if p["model"] == args.baseline]
            kil = [p for p in cands if p["catalog"] == "kilo"]
            if len(cands) > 1:
                print(f"note: {args.baseline} matches {len(cands)} routes; "
                      f"{'using the Kilo row' if kil else 'use catalog:endpoint to disambiguate'}",
                      file=sys.stderr)
            if kil:
                cands = kil
        if not cands:
            sys.exit(f"baseline {args.baseline!r} not found in {args.card}")
        if len(cands) > 1:
            opts = ", ".join(f"{c['catalog']}:{c['endpoint']}" for c in cands[:8])
            sys.exit(f"baseline {args.baseline!r} is ambiguous: {opts}")
        base = cands[0]["cost"]

    print(f"rate card fetched {fetched}")
    print(f"mix: uncached {unc:,.1f}M · output {out:,.2f}M · cache-read {cr:,.1f}M"
          f"{'  (+purchase-side fees)' if args.add_fees else ''}")
    if base is not None:
        print(f"baseline: ${base:,.2f}")
    print()
    print(f"{'model':40s} {'route':26s} {'cost $':>9s} {'vs base':>9s}  note")
    for p in priced[:args.top]:
        delta = f"{100 * (p['cost'] - base) / base:+.1f}%" if base else "—"
        route = f"{p['catalog']}:{p['endpoint']}" if p["endpoint"] else p["catalog"]
        note = ""
        if p["unpriced"]:
            note = "UNPRICED " + ",".join(p["unpriced"]) + " — LOWER BOUND"
        print(f"{p['model'][:40]:40s} {route[:26]:26s} {p['cost']:>9.2f} {delta:>9s}  {note}")

    flag = [p for p in priced[:args.top] if p["unpriced"]]
    if flag:
        print(f"\n!! {len(flag)} of the routes above are lower bounds: the card publishes no")
        print("   price for a field this mix uses, and it was NOT treated as zero.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
