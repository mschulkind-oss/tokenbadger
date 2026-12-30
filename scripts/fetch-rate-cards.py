#!/usr/bin/env python3
"""Fetch provider rate cards into a dated snapshot.

WHY THIS EXISTS
    A model shipped on 2026-09-21 invalidated part of a verdict that was written
    the day before. Hand-typed rate tables cannot keep up with that, and a stale
    rate card is worse than none: it produces confidently wrong money. So the
    rates are FETCHED here and the repository keeps the method, not the numbers.

    Both catalogs are public (no key needed) and carry per-field pricing:
      https://api.kilo.ai/api/gateway/models   (marketplace: Kilo's card)
      https://openrouter.ai/api/v1/models      (marketplace: 20+ endpoints)
    A model we actually run also has a first-party list price, which is not in
    either catalog -- those rows stay hand-written in docs/reference/rate-cards.md
    with their provenance, which is exactly what a fetch cannot express.

USAGE
    python3 scripts/fetch-rate-cards.py                 # fetch, snapshot, summarise
    python3 scripts/fetch-rate-cards.py --all           # snapshot every model
    python3 scripts/fetch-rate-cards.py --out DIR       # choose the snapshot dir
    python3 scripts/fetch-rate-cards.py --check         # exit 1 if a tracked
                                                        # model disappeared or
                                                        # changed price

    Output: DIR/<YYYY-MM-DD>-rate-cards.json  (raw catalogs, filtered)
            DIR/latest.json                   (normalised rows the repricer reads)

Exit codes: 0 ok; 1 a tracked model vanished or moved (`--check`); 2 fetch failed.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import sys
import urllib.error
import urllib.request

KILO = "https://api.kilo.ai/api/gateway/models"
OPENROUTER = "https://openrouter.ai/api/v1/models"
OPENROUTER_ENDPOINTS = "https://openrouter.ai/api/v1/models/{}/endpoints"

# A model-level price on OpenRouter is NOT the price you pay: it is a
# representative figure, and it moved during 2026-09-21 on the slug this project
# depends on (from 0.15/0.60/0.003 to 0.30/1.20/0.006 -- i.e. from DeepSeek's
# off-peak card to its peak card). The price actually charged depends on which
# endpoint serves the request, so the endpoints are fetched separately below and
# emitted as their own rows. Anything repriced off the model-level figure alone
# is wrong whenever the route is pinned, and wrong the other way when it is not.

# Models worth carrying a snapshot for: the incumbent, the live candidates, and
# the routes a migration off the incumbent would land on. Keep this list small
# and deliberate -- a 383-entry dump is not a rate card, it is a haystack.
TRACKED = [
    "deepseek/deepseek-v4.1-flash",
    "xiaomi/mimo-v2.6-flash",
    "xiaomi/mimo-v2.6-pro",
    "z-ai/glm-5.3-flash",
    "qwen/qwen3.8-27b",
    "moonshotai/kimi-k3",
    "google/gemini-3.7-flash",
    # OpenAI tier, current as of 2026-09-22: sol superseded terra and is cheaper on
    # output ($10 vs $12). luna is the shock: $0.10/$0.50 headline, which undercuts
    # deepseek on input AND output -- but its cache-read is $0.01 against deepseek's
    # $0.003, and at a ~97% hit rate that reversal is what decides it. Tracked
    # precisely so the repricer can show that rather than the headline.
    "openai/gpt-6-sol",
    "openai/gpt-6-luna",
    "openai/gpt-5.6-terra",
    # Anthropic: opus-5.5 is $4/$20 with a $0.20 cache read, i.e. 2x sol on input and
    # output at the same cache price.
    "anthropic/claude-opus-5.5",
    "anthropic/claude-opus-5",
    "anthropic/claude-fable-5.1",
]

TIMEOUT = 30


def fetch(url: str) -> dict:
    req = urllib.request.Request(url, headers={"User-Agent": "llm-usage-rate-card/1"})
    with urllib.request.urlopen(req, timeout=TIMEOUT) as r:
        return json.load(r)


def rows_of(catalog: dict) -> list[dict]:
    return catalog.get("data") if isinstance(catalog, dict) else catalog


def per_million(x) -> float | None:
    """Catalog prices are per-token strings; the ledger works in per-million."""
    if x in (None, "", "-1"):
        return None
    try:
        return round(float(x) * 1_000_000, 6)
    except (TypeError, ValueError):
        return None


def normalise(id_: str, catalog_name: str, row: dict, fetched_at: str,
              source: str | None = None, endpoint: str | None = None) -> dict:
    p = row.get("pricing") or {}
    return {
        "model": id_,
        "catalog": catalog_name,
        "endpoint": endpoint,
        "input": per_million(p.get("prompt")),
        # None means NOT PUBLISHED. It never means free -- pricing an unpriced
        # field as zero is the error this whole project exists to prevent.
        "output": per_million(p.get("completion")),
        "cache_read": per_million(p.get("input_cache_read")),
        "cache_write": per_million(p.get("input_cache_write")),
        "context": row.get("context_length") or row.get("context_window"),
        "source": source or (KILO if catalog_name == "kilo" else OPENROUTER),
        "fetched_at": fetched_at,
    }


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--out", default="data/rate-cards")
    ap.add_argument("--all", action="store_true", help="snapshot every model, not just tracked")
    ap.add_argument("--check", action="store_true", help="fail if a tracked model changed or vanished")
    ap.add_argument("--no-endpoints", action="store_true",
                    help="skip the OpenRouter per-endpoint pass (model-level rows only)")
    args = ap.parse_args()

    today = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%d")
    fetched_at = dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

    raw, normalised, missing = {}, [], []
    for name, url in (("kilo", KILO), ("openrouter", OPENROUTER)):
        try:
            cat = fetch(url)
        except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as e:
            print(f"  {name}: FETCH FAILED ({e})", file=sys.stderr)
            continue
        rows = rows_of(cat) or []
        raw[name] = rows if args.all else [r for r in rows if r.get("id") in TRACKED]
        print(f"  {name}: {len(rows)} models in catalog, {len(raw[name])} tracked present")
        for r in rows:
            if args.all or r.get("id") in TRACKED:
                normalised.append(normalise(r.get("id"), name, r, fetched_at,
                                            endpoint="default" if name == "openrouter" else None))

    # OpenRouter endpoints: the price that is actually charged when pinned.
    if not args.no_endpoints:
        or_ids = [r["id"] for r in (raw.get("openrouter") or [])]
        for id_ in or_ids:
            try:
                ep = fetch(OPENROUTER_ENDPOINTS.format(id_))
            except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as e:
                print(f"  openrouter endpoints {id_}: FAILED ({e})", file=sys.stderr)
                continue
            eps = (ep.get("data") or ep).get("endpoints") or []
            raw.setdefault("openrouter_endpoints", []).append({"id": id_, "endpoints": eps})
            for e in eps:
                slug = (e.get("provider_name") or e.get("name") or "unknown")
                normalised.append(normalise(id_, "openrouter", e, fetched_at,
                                            source=OPENROUTER_ENDPOINTS.format(id_),
                                            endpoint=str(slug)))
            print(f"  openrouter endpoints {id_}: {len(eps)}")

    if not normalised:
        print("nothing fetched; refusing to write an empty rate card", file=sys.stderr)
        return 2

    for m in TRACKED:
        if not any(n["model"] == m for n in normalised):
            missing.append(m)

    if args.check:
        changed = []
        ref_path = None
        if os.path.isdir(args.out):
            latest_path = os.path.join(args.out, "latest.json")
            if os.path.exists(latest_path):
                ref_path = latest_path
            else:
                snaps = sorted(f for f in os.listdir(args.out) if f.endswith("-rate-cards.json"))
                if snaps:
                    ref_path = os.path.join(args.out, snaps[-1])
        if ref_path:
            with open(ref_path) as f:
                old = {(r["model"], r["catalog"], r.get("endpoint")): r for r in json.load(f)["rows"]}
            for n in normalised:
                o = old.get((n["model"], n["catalog"], n.get("endpoint")))
                if o and any(o.get(k) != n.get(k) for k in ("input", "output", "cache_read")):
                    ep = f" ({n['endpoint']})" if n.get("endpoint") else ""
                    changed.append(f"{n['catalog']}/{n['model']}{ep}: "
                                   f"in {o['input']}->{n['input']}, out {o['output']}->{n['output']}, "
                                   f"cacheRead {o['cache_read']}->{n['cache_read']}")
        for c in changed:
            print(f"  PRICE CHANGED: {c}")
        if missing:
            print(f"\nNOTE: tracked but absent from both catalogs: {', '.join(missing)}")
        if changed or missing:
            return 1
        return 0

    os.makedirs(args.out, exist_ok=True)
    snap = os.path.join(args.out, f"{today}-rate-cards.json")
    with open(snap, "w") as f:
        json.dump({"fetched_at": fetched_at, "sources": [KILO, OPENROUTER], "rows": normalised}, f,
                  indent=1, sort_keys=True)
    latest = os.path.join(args.out, "latest.json")
    with open(latest, "w") as f:
        json.dump({"fetched_at": fetched_at, "sources": [KILO, OPENROUTER], "rows": normalised}, f,
                  indent=1, sort_keys=True)

    print(f"\nwrote {snap}")
    print(f"wrote {latest}  ({len(normalised)} rows)")
    if missing:
        print(f"\nNOTE: tracked but absent from both catalogs: {', '.join(missing)}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
