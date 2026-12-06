#!/usr/bin/env python3
"""Generate Bedrock catalog entries from the public AWS price list offer files.

Standard library only. Reads AWS price list offer files (the per-region
index.json of an offer such as AmazonBedrock or AmazonBedrockFoundationModels),
extracts on-demand token prices for the requested catalog models, and merges
them into engines/bedrock-spend/catalog.json:

- An entry without "generated_by" is hand-checked. Hand-checked entries are
  never changed; a generated entry is added only for a (model, route, tier)
  that has no hand-checked entry.
- Entries this tool generated earlier are dropped and regenerated, so a rerun
  over the same offer files produces the same catalog.
- The report lists every rate where a hand-checked entry in effect on the offer
  file's publication date disagrees with the offer file.

A usage type of a requested model that this tool cannot classify is an error,
never a guess. Batch and provisioned-throughput prices are skipped: the catalog
prices on-demand tokens only.

Models the price list does not price come from a billed-rates file
(tools/bedrock_billed_rates.json by default): one rate per usage type, derived
from billed usage. They are added for every (model, route, tier) that has no
hand-checked or price-list entry, with "source": "billed-usage" and
"confidence": "billed". A route and tier billed for only some token classes is
skipped and reported, except that a model billed for no cache write gets none.
"""

import argparse
import datetime
import json
import re
import sys
import urllib.request
from decimal import Decimal, InvalidOperation
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_CATALOG = ROOT / "engines/bedrock-spend/catalog.json"
DEFAULT_BILLED = ROOT / "tools/bedrock_billed_rates.json"
BILLED = "billed-usage"
PRICING_HOST = "https://pricing.us-east-1.amazonaws.com"
FETCH_OFFERS = ("AmazonBedrock", "AmazonBedrockFoundationModels")
GENERATOR = "tools/bedrock_catalog.py"
PER_TOKENS = 1_000_000
UNIT_SCALE = {"1M tokens": Decimal(1), "1K tokens": Decimal(1000)}
ROUTES = {"global": ("global",), "regional": ("us_geo", "commercial_regional")}
ROUTE_ORDER = ("global", "us_geo", "commercial_regional")
TIER_ORDER = ("standard", "flex", "priority", "ultrafast")
CLASSES = ("input", "output", "cache_read", "cache_write")
SKIP_TIERS = ("batch",)
DEFAULT_WRITE = {"anthropic": "5m"}
COMPARED = ("input", "output", "cache_read")

MP_NEW = re.compile(
    r"^(?P<reg>[A-Z0-9]+)-MP:(?P=reg)_(?P<cls>input|output|cache_read|cache_write)_tokens"
    r"(?:_(?P<dur>\d+[mh]))?(?P<long>_long_ctx)?(?P<glob>_global)?_(?P<tier>[a-z]+)-Units$")
MP_OLD = re.compile(
    r"^(?P<reg>[A-Z0-9]+)-MP:(?P=reg)_(?P<cls>InputTokenCount|OutputTokenCount|CacheReadInputTokenCount"
    r"|CacheWriteInputTokenCount|CacheWrite1hInputTokenCount)(?P<glob>_Global)?(?P<batch>_Batch)?-Units$")
MANTLE = re.compile(
    r"^(?P<reg>[A-Z0-9]+)-(?P<model>[a-z0-9]+\.[a-z0-9.\-]+?)-mantle-(?P<cls>input|output|cache-read|cache-write)"
    r"-tokens(?:-(?P<dur>\d+[mh]))?(?P<glob>-global)?-(?P<tier>[a-z]+)$")
OLD_CLASSES = {
    "InputTokenCount": ("input", None), "OutputTokenCount": ("output", None),
    "CacheReadInputTokenCount": ("cache_read", None), "CacheWriteInputTokenCount": ("cache_write", "5m"),
    "CacheWrite1hInputTokenCount": ("cache_write", "1h"),
}
PROVIDER_PREFIX = {"Anthropic": "anthropic", "OpenAI": "openai"}


class CatalogError(Exception):
    pass


def minutes(duration):
    n, unit = int(duration[:-1]), duration[-1]
    return n * 60 if unit == "h" else n


def money(value):
    return format(value.normalize(), "f")


def display_id(attrs):
    """Catalog id for a product named only by display name, e.g. "Claude Opus 4.6"."""
    prefix = PROVIDER_PREFIX.get(attrs.get("provider"))
    name = attrs.get("model") or ""
    if not prefix or not name:
        return None
    if prefix == "anthropic":
        if not name.startswith("Claude "):
            return None
        return "anthropic." + name.lower().replace(" ", "-").replace(".", "-")
    if not name.startswith("OpenAI "):
        return None
    return "openai." + name[len("OpenAI "):].lower().replace(" ", "-")


def classify(usagetype, provider_prefix):
    """(class, route kind, tier, duration, long) for an on-demand token usage type, "skip", or None."""
    m = MP_NEW.match(usagetype)
    if m:
        tier = m["tier"]
        if tier in SKIP_TIERS:
            return "skip"
        return _shape(m["cls"], m["dur"], bool(m["long"]), bool(m["glob"]), tier, provider_prefix)
    m = MP_OLD.match(usagetype)
    if m:
        if m["batch"]:
            return "skip"
        cls, dur = OLD_CLASSES[m["cls"]]
        return cls, "global" if m["glob"] else "regional", "standard", dur, False
    m = MANTLE.match(usagetype)
    if m:
        tier = m["tier"]
        if tier in SKIP_TIERS:
            return "skip"
        return _shape(m["cls"].replace("-", "_"), m["dur"], False, bool(m["glob"]), tier, provider_prefix)
    return None


def _shape(cls, dur, long, glob, tier, provider_prefix):
    if cls == "cache_write":
        dur = dur or DEFAULT_WRITE.get(provider_prefix)
        if not dur:
            return None
    elif dur:
        return None
    return cls, "global" if glob else "regional", tier, dur, long


def unit_price(sku, terms):
    term = terms.get(sku)
    if not term or len(term) != 1:
        raise CatalogError(f"{sku}: expected exactly one on-demand term")
    dims = list(next(iter(term.values()))["priceDimensions"].values())
    if len(dims) != 1:
        raise CatalogError(f"{sku}: expected exactly one price dimension, found {len(dims)}")
    dim = dims[0]
    try:
        usd = Decimal(dim["pricePerUnit"]["USD"])
    except (KeyError, InvalidOperation):
        raise CatalogError(f"{sku}: no USD price") from None
    return usd, dim.get("unit", "")


def per_million(usd, unit, where):
    if unit not in UNIT_SCALE:
        raise CatalogError(f"{where}: unit {unit!r} is not a token unit")
    value = usd * UNIT_SCALE[unit]
    if value < 0 or value * PER_TOKENS % 1 != 0:
        raise CatalogError(f"{where}: {value} per million tokens is not a whole number of pico-dollars per token")
    return value


def read_offer(path, region):
    """Parsed offer file: metadata and the products of the region."""
    try:
        return read_offer_data(json.loads(Path(path).read_text()), region)
    except CatalogError as err:
        raise CatalogError(f"{path}: {err}") from None


def read_offer_data(data, region):
    for key in ("offerCode", "version", "publicationDate", "products", "terms"):
        if key not in data:
            raise CatalogError(f"not an AWS price list offer file (no {key})")
    return {
        "offer": data["offerCode"], "version": data["version"], "published": data["publicationDate"],
        "url": f"{PRICING_HOST}/offers/v1.0/aws/{data['offerCode']}/{data['version']}/{region}/index.json",
        "products": {s: p for s, p in data["products"].items()
                     if p.get("attributes", {}).get("regionCode") == region},
        "terms": data["terms"].get("OnDemand", {}),
    }


def read_billed(path, region):
    """The billed-rates file as an offer: one product per usage type, labeled with its catalog model."""
    try:
        data = json.loads(Path(path).read_text())
        rates, thresholds = data["rates"], data.get("long_context_thresholds", {})
        if data.get("region", region) != region:
            raise CatalogError(f"rates are for {data['region']}, not {region}")
        products, terms = {}, {}
        for i, r in enumerate(rates):
            sku = f"billed-{i:04d}"
            products[sku] = {"sku": sku, "attributes": {
                "usagetype": r["usage_type"], "regionCode": region, "catalogModel": r["model"],
                "observed_from": r["observed_from"], "observed_to": r["observed_to"]}}
            terms[sku] = {sku + ".T": {"priceDimensions": {sku + ".T.D": {
                "unit": r["unit"], "pricePerUnit": {"USD": r["usd"]}}}}}
    except (KeyError, TypeError, ValueError) as err:
        raise CatalogError(f"{path}: not a billed-rates file ({err})") from None
    try:
        rel = Path(path).resolve().relative_to(ROOT)
    except ValueError:
        rel = Path(path).name
    return {"offer": BILLED, "version": None, "published": max((r["observed_to"] for r in rates), default=""),
            "url": f"{BILLED}:{rel}", "products": products, "terms": terms, "billed": True,
            "thresholds": {m: int(t) for m, t in thresholds.items()}}


def model_products(offers):
    """{catalog model id: [(offer, sku, attrs)]}; display names learn their id from mantle usage types."""
    names = {}
    for o in offers:
        for p in o["products"].values():
            a = p["attributes"]
            m = MANTLE.match(a.get("usagetype", ""))
            if m and a.get("model"):
                names.setdefault(a["model"], set()).add(m["model"])
    out = {}
    for o in offers:
        for sku, p in sorted(o["products"].items()):
            a = p["attributes"]
            m = MANTLE.match(a.get("usagetype", ""))
            if a.get("catalogModel"):
                ids = {a["catalogModel"]}
            elif m:
                ids = {m["model"]}
            elif a.get("model") in names:
                ids = names[a["model"]]
            else:
                ids = {display_id(a)} - {None}
            for mid in ids:
                out.setdefault(mid, []).append((o, sku, a))
    return out


def rates_for(model, products, strict):
    """{(route kind, tier): {"base"|"long": {class: price or {duration: price}}}}, sources, problems."""
    prefix = model.split(".", 1)[0]
    cells, sources, problems = {}, set(), []
    for o, sku, a in products:
        ut = a.get("usagetype", "")
        try:
            usd, unit = unit_price(sku, o["terms"])
        except CatalogError as err:
            problems.append(f"{model}: {err}")
            continue
        if unit not in UNIT_SCALE:
            continue
        shape = classify(ut, prefix)
        if shape == "skip":
            continue
        if shape is None:
            problems.append(f"{model}: cannot classify usage type {ut!r} ({o['offer']} {sku})")
            continue
        cls, kind, tier, dur, long = shape
        price = per_million(usd, unit, f"{model} {ut}")
        band = cells.setdefault((kind, tier), {}).setdefault("long" if long else "base", {})
        if cls == "cache_write":
            slot, key = band.setdefault("cache_write", {}), dur
        else:
            slot, key = band, cls
        if key in slot and slot[key] != price:
            problems.append(f"{model}: {kind} {tier} {cls} {dur or ''} has two prices, {slot[key]} and {price}")
        slot[key] = price
        sources.add(o["offer"])
        if a.get("observed_from"):
            seen = cells[(kind, tier)].setdefault("observed", [a["observed_from"], a["observed_to"]])
            seen[0], seen[1] = min(seen[0], a["observed_from"]), max(seen[1], a["observed_to"])
    if strict and problems:
        raise CatalogError("\n".join(problems))
    return cells, sources, problems


def multipliers(model, base, long):
    out = {}
    for cls in COMPARED:
        if cls not in long or cls not in base:
            raise CatalogError(f"{model}: long-context {cls} rate missing")
        out[cls] = long[cls] / base[cls]
    writes = long.get("cache_write", {})
    if set(writes) != set(base.get("cache_write", {})):
        raise CatalogError(f"{model}: long-context cache write durations differ from the base durations")
    ratios = {writes[d] / base["cache_write"][d] for d in writes}
    if len(ratios) > 1:
        raise CatalogError(f"{model}: long-context cache write multipliers differ by duration")
    if ratios:
        out["cache_write"] = ratios.pop()
    pairs = [(base[c], long[c], c) for c in COMPARED] + [(base["cache_write"][d], writes[d], "cache_write") for d in writes]
    for b, lg, cls in pairs:
        if b * out[cls] != lg:
            raise CatalogError(f"{model}: long-context {cls} rate {lg} is not an exact multiple of {b}")
    return out


def build_entries(model, cells, offer_meta, checked_on, thresholds, skipped=None):
    entries = []
    billed = offer_meta.get("billed", False)
    for (kind, tier), bands in cells.items():
        base = bands.get("base", {})
        if billed:
            base.setdefault("cache_write", {})
        missing = [c for c in CLASSES if c not in base]
        if missing and billed and skipped is not None:
            skipped.append(f"skipped billed {model} {kind} {tier}: no billed {', '.join(missing)} rate")
            continue
        if missing:
            raise CatalogError(f"{model}: {kind} {tier} has no {', '.join(missing)} rate")
        threshold, mult = None, None
        if "long" in bands:
            if model not in thresholds:
                raise CatalogError(f"{model}: the offer file has long-context rates but no threshold; "
                                   f"pass --long-threshold {model}=TOKENS")
            threshold, mult = thresholds[model], multipliers(model, base, bands["long"])
        writes = {d: money(base["cache_write"][d]) for d in sorted(base["cache_write"], key=minutes)}
        for route in ROUTES[kind]:
            e = {
                "model": model, "route": route, "tier": tier, "effective_from": None,
                "input": money(base["input"]), "output": money(base["output"]),
                "cache_read": money(base["cache_read"]), "cache_write": writes,
                "long_context_threshold": threshold,
            }
            if mult:
                e["long_multipliers"] = {k: money(v) for k, v in mult.items()}
            if billed:
                seen = bands["observed"]
                e.update({
                    "source": BILLED, "source_url": offer_meta["url"],
                    "observed_from": seen[0], "observed_to": seen[1],
                    "confidence": "billed", "checked_on": checked_on, "route_confidence": "billed",
                    "generated_by": GENERATOR, "rate_id": f"{model}:{route}:{tier}:billed-{seen[1]}",
                })
            else:
                e.update({
                    "source_url": offer_meta["url"], "source_published": offer_meta["published"],
                    "confidence": "high", "checked_on": checked_on, "route_confidence": "high",
                    "generated_by": GENERATOR,
                    "rate_id": f"{model}:{route}:{tier}:aws-list-{offer_meta['published'][:10]}",
                })
            entries.append(e)
    return entries


def order_key(e):
    route = ROUTE_ORDER.index(e["route"]) if e["route"] in ROUTE_ORDER else len(ROUTE_ORDER)
    tier = TIER_ORDER.index(e["tier"]) if e["tier"] in TIER_ORDER else len(TIER_ORDER)
    return (e["model"], route, e["route"], tier, e["tier"])


def in_effect(e, day):
    return (not e.get("effective_from") or e["effective_from"] <= day) and \
        (not e.get("effective_before") or day < e["effective_before"])


def disagreements(hand, official, day):
    """Lines naming each rate where a hand-checked entry in effect on day differs from the offer file."""
    lines, checked = [], 0
    by_key = {(e["model"], e["route"], e["tier"]): e for e in official}
    for h in hand:
        o = by_key.get((h["model"], h["route"], h["tier"]))
        if not o or not in_effect(h, day):
            continue
        checked += 1
        where = h["rate_id"]
        for cls in COMPARED:
            if Decimal(h[cls]) != Decimal(o[cls]):
                lines.append(f"{where} {cls}: catalog {h[cls]} official {o[cls]}")
        hw, ow = h.get("cache_write") or {}, o["cache_write"]
        for d in sorted(set(hw) | set(ow), key=minutes):
            a, b = hw.get(d), ow.get(d)
            if a is None or b is None or Decimal(a) != Decimal(b):
                lines.append(f"{where} cache_write {d}: catalog {a or 'absent'} official {b or 'absent'}")
        if o.get("long_multipliers"):
            hm = h.get("long_multipliers") or {}
            for k, v in o["long_multipliers"].items():
                if k not in hm or Decimal(hm[k]) != Decimal(v):
                    lines.append(f"{where} long_multipliers {k}: catalog {hm.get(k, 'absent')} official {v}")
        elif h.get("long_multipliers"):
            lines.append(f"{where} long_multipliers: catalog {h['long_multipliers']} official none")
    return checked, lines


def known_thresholds(entries, explicit):
    out = {}
    for e in entries:
        if e.get("long_context_threshold") is not None and "generated_by" not in e:
            out.setdefault(e["model"], e["long_context_threshold"])
    out.update(explicit)
    return out


def generate(catalog, offers, models, checked_on, revision, explicit_thresholds=None, billed=None):
    """(new catalog, report lines). Raises CatalogError on anything it will not guess."""
    if not offers and not billed:
        raise CatalogError("no offer files")
    if models and not offers:
        raise CatalogError("--model needs offer files")
    hand = [e for e in catalog["entries"] if "generated_by" not in e]
    thresholds = known_thresholds(catalog["entries"], {**(billed or {}).get("thresholds", {}), **(explicit_thresholds or {})})
    products = model_products(offers)
    report, generated = [], []
    for model in sorted(set(models)):
        if model not in products:
            raise CatalogError(f"{model}: no products in the offer files")
        cells, sources, _ = rates_for(model, products[model], strict=True)
        if not cells:
            raise CatalogError(f"{model}: no on-demand token prices in the offer files")
        meta = [o for o in offers if o["offer"] in sources]
        if len({o["offer"] for o in meta}) != 1:
            raise CatalogError(f"{model}: prices come from more than one offer file ({', '.join(sorted(sources))})")
        for e in sorted(build_entries(model, cells, meta[0], checked_on, thresholds), key=order_key):
            if any((h["model"], h["route"], h["tier"]) == (e["model"], e["route"], e["tier"]) for h in hand):
                report.append(f"kept hand-checked {e['model']} {e['route']} {e['tier']}; official entry not added")
                continue
            generated.append(e)
            report.append(f"added {e['rate_id']}")
    if billed:
        taken = {}
        for e in hand + generated:
            taken.setdefault((e["model"], e["route"], e["tier"]), []).append(e)
        for model, prods in sorted(model_products([billed]).items()):
            cells, _, _ = rates_for(model, prods, strict=True)
            for e in sorted(build_entries(model, cells, billed, checked_on, thresholds, report), key=order_key):
                kept = taken.get((e["model"], e["route"], e["tier"]))
                if kept:
                    report.append(f"kept {e['model']} {e['route']} {e['tier']} from the catalog; billed entry not added")
                    _, lines = disagreements(kept, [e], e["observed_to"])
                    report.extend("disagree with billed: " + line for line in lines)
                    continue
                generated.append(e)
                report.append(f"added {e['rate_id']}")
    if not offers:
        out = dict(catalog)
        out["entries"] = hand + sorted(generated, key=order_key)
        out.update({k: v for k, v in (("checked_on", checked_on), ("revision", revision)) if v})
        return out, report
    official = []
    for model in sorted({h["model"] for h in hand} & set(products)):
        cells, sources, problems = rates_for(model, products[model], strict=False)
        report.extend("unchecked: " + p for p in problems)
        meta = [o for o in offers if o["offer"] in sources]
        try:
            official.extend(build_entries(model, cells, meta[0], checked_on, thresholds) if meta else [])
        except CatalogError as err:
            report.append(f"unchecked: {err}")
    day = min(o["published"][:10] for o in offers)
    checked, lines = disagreements(hand, official, day)
    report.append(f"compared {checked} hand-checked entries in effect on {day} with the offer files: "
                  f"{len(lines)} disagreements")
    report.extend("disagree: " + line for line in lines)
    out = dict(catalog)
    out["entries"] = hand + sorted(generated, key=order_key)
    if checked_on:
        out["checked_on"] = checked_on
    if revision:
        out["revision"] = revision
    return out, report


def fetch(directory, region):
    d = Path(directory)
    d.mkdir(parents=True, exist_ok=True)
    if any(d.iterdir()):
        raise CatalogError(f"{d}: --fetch needs a new or empty directory")
    paths = []
    for offer in FETCH_OFFERS:
        url = f"{PRICING_HOST}/offers/v1.0/aws/{offer}/current/{region}/index.json"
        with urllib.request.urlopen(url, timeout=120) as r:
            body = r.read()
        p = d / f"{offer}.json"
        p.write_bytes(body)
        paths.append(p)
    return paths


def parse_thresholds(values):
    out = {}
    for v in values or []:
        model, sep, n = v.partition("=")
        if not sep or not n.isdigit():
            raise CatalogError(f"--long-threshold {v!r}: expected MODEL=TOKENS")
        out[model] = int(n)
    return out


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("offers", nargs="*", help="AWS price list offer files (per-region index.json)")
    ap.add_argument("--fetch", metavar="DIR", help="download the current offer files into a new or empty DIR")
    ap.add_argument("--region", default="us-east-1")
    ap.add_argument("--catalog", default=str(DEFAULT_CATALOG))
    ap.add_argument("--model", action="append", default=[], help="catalog model id to emit (repeatable)")
    ap.add_argument("--long-threshold", action="append", metavar="MODEL=TOKENS")
    ap.add_argument("--billed", default=str(DEFAULT_BILLED),
                    help="billed-rates file (default %(default)s); pass an empty string for none")
    ap.add_argument("--revision")
    ap.add_argument("--checked-on", default=datetime.date.today().isoformat())
    out = ap.add_mutually_exclusive_group()
    out.add_argument("--write", action="store_true", help="rewrite --catalog in place")
    out.add_argument("--output", help="write the merged catalog here instead of standard output")
    args = ap.parse_args(argv)
    try:
        paths = list(args.offers)
        if args.fetch:
            paths += fetch(args.fetch, args.region)
        if paths and not args.model:
            raise CatalogError("name at least one --model")
        catalog = json.loads(Path(args.catalog).read_text())
        offers = [read_offer(p, args.region) for p in paths]
        billed = read_billed(args.billed, args.region) if args.billed else None
        new, report = generate(catalog, offers, args.model, args.checked_on, args.revision,
                               parse_thresholds(args.long_threshold), billed)
    except CatalogError as err:
        print(f"bedrock_catalog: {err}", file=sys.stderr)
        return 2
    text = json.dumps(new, indent=2, ensure_ascii=False) + "\n"
    if args.write:
        Path(args.catalog).write_text(text)
    elif args.output:
        Path(args.output).write_text(text)
    else:
        sys.stdout.write(text)
    for line in report:
        print(line, file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
