#!/usr/bin/env python3
"""Matt's Pricing Index (MPI): one workload shape priced on every selectable model.

The workload shape is the owner's recorded token mix over a range: uncached
input, cache read, cache write and output tokens, summed over every model and
harness in the usage ledger. A model's list-price index is

    reference_index * cost(shape at the model's rates) / cost(shape at the reference's rates)

with Sol 6.1 as the reference at index 2. A model reached through the Claude
subscription gets

    list index * weekly seat price * (weekly quota points per API-equivalent dollar) / 100

where the last factor is fitted here: least squares, no intercept, of the change
in the provider's reported quota percentage between consecutive readings against
the API-equivalent dollars (recorded tokens at list rates) each model's
subscription responses used in the same interval.

Standard library only. Reads the ledger and the quota journal read-only and
prints Markdown; it stores nothing.
"""

import argparse
import bisect
import collections
import datetime
import json
import random
import sqlite3
import sys
from pathlib import Path

DEFAULT_MODELS = Path(__file__).resolve().parent / "pricing_index_models.json"
DEFAULT_CATALOG = Path(__file__).resolve().parents[1] / "engines/bedrock-spend/catalog.json"
UTC = datetime.timezone.utc
WEEKS_PER_MONTH = 52 / 12
WINDOWS = {"five_hour": "five-hour", "seven_day": "weekly"}
MAX_GAP_SECONDS = 2 * 3600
STAMP_TOLERANCE_SECONDS = 120
CAP_PERCENT = 99
SUBSCRIPTION = "Claude subscription"


def catalog_rates(catalog, model, tier):
    """Current global-route rates for a catalog model, as USD per million tokens."""
    matches = [e for e in catalog["entries"]
               if e["model"] == model and e.get("route") == "global" and e.get("tier") == tier
               and not e.get("effective_before")]
    if len(matches) != 1:
        raise ValueError("expected one current global %s entry for %s in the price catalog, found %d"
                         % (tier, model, len(matches)))
    entry = matches[0]
    writes = entry.get("cache_write") or {}
    short = writes.get("5m", writes.get("30m"))
    rates = {"input": float(entry["input"]), "output": float(entry["output"]),
             "cache_read": float(entry["cache_read"]),
             "cache_write": float(short) if short is not None else None,
             "source": "billed rates" if entry.get("source") == "billed-usage" else "price catalog"}
    if "1h" in writes:
        rates["cache_write_1h"] = float(writes["1h"])
    return rates


def load_models(path=DEFAULT_MODELS, catalog_path=DEFAULT_CATALOG):
    """The model list with every model's rates resolved.

    The price catalog is the one record of a rate it holds: a model that names a
    catalog model may not also state rates.
    """
    data = json.loads(Path(path).read_text())
    keys = [m["key"] for m in data["models"]]
    if len(set(keys)) != len(keys):
        raise ValueError("duplicate model key in " + str(path))
    if data["reference"] not in keys:
        raise ValueError("reference model is not in the model list")
    catalog = None
    for m in data["models"]:
        if "catalog_model" not in m:
            continue
        if "input" in m:
            raise ValueError("%s names a catalog model and also states rates" % m["key"])
        if catalog is None:
            catalog = json.loads(Path(catalog_path).read_text())
        m.update(catalog_rates(catalog, m["catalog_model"], m.get("tier", "standard")))
    return data


def parse_time(text):
    """Seconds since the epoch for an ISO time; fractional seconds are dropped."""
    stamp = datetime.datetime.fromisoformat(text.strip().replace("Z", "+00:00"))
    if stamp.tzinfo is None:
        stamp = stamp.replace(tzinfo=UTC)
    return stamp.astimezone(UTC).replace(microsecond=0).timestamp()


def shape_cost(shape, rates):
    """USD for a shape (token counts) at per-million rates."""
    write_rate = rates["cache_write"] if rates.get("cache_write") is not None else rates["input"]
    return (shape["input"] * rates["input"] + shape["output"] * rates["output"]
            + shape["cache_read"] * rates["cache_read"] + shape["cache_write"] * write_rate) / 1e6


def list_index(shape, rates, reference_rates, reference_index=2):
    return reference_index * shape_cost(shape, rates) / shape_cost(shape, reference_rates)


def subscription_factor(points_per_dollar, seat_price_per_month):
    """USD paid per list dollar when the weekly allowance is fully used."""
    return seat_price_per_month / WEEKS_PER_MONTH * points_per_dollar / 100


def connect(path):
    return sqlite3.connect("file:%s?mode=ro" % path, uri=True, timeout=30)


def load_shape(conn, start, end):
    """Token totals in [start, end), both billing channels, every model and harness."""
    row = conn.execute(
        "select coalesce(sum(input + sub_input), 0), coalesce(sum(output + sub_output), 0),"
        " coalesce(sum(cache_read + sub_cache_read), 0),"
        " coalesce(sum(cw5m + cw1h + cw_unsplit + sub_cw5m + sub_cw1h + sub_cw_unsplit), 0)"
        " from minute_usage where minute >= ? and minute < ?",
        (int(start // 60), int(end // 60))).fetchone()
    return dict(zip(("input", "output", "cache_read", "cache_write"), row))


def load_subscription_dollars(conn, models):
    """{minute: {model key: USD}} for Claude Code subscription responses at list rates."""
    by_ledger_model = {m["subscription_model"]: m for m in models if m.get("subscription_model")}
    usage = collections.defaultdict(lambda: collections.defaultdict(float))
    for minute, model, inp, out, read, w5, w1, wu in conn.execute(
            "select minute, model, sum(sub_input), sum(sub_output), sum(sub_cache_read),"
            " sum(sub_cw5m), sum(sub_cw1h), sum(sub_cw_unsplit) from minute_usage"
            " where harness = 'claude' and sub_responses > 0 group by 1, 2"):
        m = by_ledger_model.get(model)
        if m is None:
            continue
        w5_rate = m.get("cache_write")
        if w5_rate is None:
            w5_rate = m["input"]
        w1_rate = m.get("cache_write_1h")
        if w1_rate is None:
            w1_rate = w5_rate
        usage[minute][m["key"]] += (
            inp * m["input"] + out * m["output"] + read * m["cache_read"]
            + (w5 + wu) * w5_rate + w1 * w1_rate) / 1e6
    return usage


def load_readings(quota_dir):
    """Successful readings of the account read most often, oldest first.

    Each reading is (time, {window id: (percent, reset time or None)}).
    """
    by_account = collections.defaultdict(list)
    for path in sorted(Path(quota_dir).glob("observations-*.jsonl")):
        with path.open() as handle:
            for line in handle:
                try:
                    record = json.loads(line)
                except ValueError:
                    continue
                if record.get("status") != "ok":
                    continue
                windows = {}
                for window in record.get("windows") or []:
                    if window.get("id") in WINDOWS and window.get("utilizationPercent") is not None:
                        reset = window.get("resetsAt")
                        windows[window["id"]] = (window["utilizationPercent"],
                                                 parse_time(reset) if reset else None)
                by_account[record.get("accountKey")].append((parse_time(record["observedAt"]), windows))
    if not by_account:
        return []
    return sorted(max(by_account.values(), key=len), key=lambda reading: reading[0])


def intervals(readings, usage, window, keys):
    """Rows of (points gained, [USD per model key]) between consecutive readings.

    An interval is left out when the readings are more than two hours apart, the
    percentage fell, the reported reset time moved (the window rolled over), or
    either reading is at the cap, where further usage cannot move it.
    """
    minutes = sorted(usage)
    rows = []
    for (t0, w0), (t1, w1) in zip(readings, readings[1:]):
        if window not in w0 or window not in w1 or t1 - t0 > MAX_GAP_SECONDS:
            continue
        (p0, r0), (p1, r1) = w0[window], w1[window]
        if p1 < p0 or p0 >= CAP_PERCENT or p1 >= CAP_PERCENT:
            continue
        if (r0 is None) != (r1 is None) or (r0 is not None and abs(r0 - r1) > STAMP_TOLERANCE_SECONDS):
            continue
        dollars = [0.0] * len(keys)
        lo = bisect.bisect_left(minutes, int(t0 // 60))
        hi = bisect.bisect_left(minutes, int(t1 // 60))
        for minute in minutes[lo:hi]:
            for i, key in enumerate(keys):
                dollars[i] += usage[minute].get(key, 0.0)
        if p1 == p0 and not any(dollars):
            continue
        rows.append((p1 - p0, dollars))
    return rows


def solve(matrix, vector):
    """Gaussian elimination with partial pivoting; None when singular."""
    n = len(vector)
    a = [row[:] + [vector[i]] for i, row in enumerate(matrix)]
    for col in range(n):
        pivot = max(range(col, n), key=lambda r: abs(a[r][col]))
        if abs(a[pivot][col]) < 1e-12:
            return None
        a[col], a[pivot] = a[pivot], a[col]
        for r in range(n):
            if r != col:
                factor = a[r][col] / a[col][col]
                for c in range(col, n + 1):
                    a[r][c] -= factor * a[col][c]
    return [a[i][n] / a[i][i] for i in range(n)]


def least_squares(rows, columns):
    """Coefficients of points = sum(coefficient * dollars), no intercept; None if unidentified."""
    n = len(columns)
    xtx = [[0.0] * n for _ in range(n)]
    xty = [0.0] * n
    for points, dollars in rows:
        x = [dollars[c] for c in columns]
        for i in range(n):
            xty[i] += x[i] * points
            for j in range(n):
                xtx[i][j] += x[i] * x[j]
    return solve(xtx, xty)


def fit(rows, keys, bootstrap=500, seed=0):
    """Per model key: dollars seen, points per dollar, and a 5-95% bootstrap range.

    A model with no dollars in any interval is left out of the fit and reported
    with no coefficient.
    """
    columns = [i for i in range(len(keys)) if any(dollars[i] for _, dollars in rows)]
    result = {key: {"dollars": sum(d[i] for _, d in rows), "points_per_dollar": None, "range": None}
              for i, key in enumerate(keys)}
    coefficients = least_squares(rows, columns) if columns else None
    if coefficients is None:
        return result
    samples = [[] for _ in columns]
    rng = random.Random(seed)
    for _ in range(bootstrap if len(rows) > 1 else 0):
        resampled = least_squares([rows[rng.randrange(len(rows))] for _ in rows], columns)
        if resampled is not None:
            for i, value in enumerate(resampled):
                samples[i].append(value)
    for i, column in enumerate(columns):
        entry = result[keys[column]]
        entry["points_per_dollar"] = coefficients[i]
        if samples[i]:
            ordered = sorted(samples[i])
            entry["range"] = (ordered[int(0.05 * (len(ordered) - 1))], ordered[int(0.95 * (len(ordered) - 1))])
    return result


def listing(shape, data, weekly_fit, seat_price):
    """Rows sorted by index: one per selectable model, one per fitted subscription model."""
    by_key = {m["key"]: m for m in data["models"]}
    reference = by_key[data["reference"]]
    rows = []
    for m in data["models"]:
        index = list_index(shape, m, reference, data["reference_index"])
        cost = shape_cost(shape, m)
        rows.append({"name": m["name"], "basis": "List price", "where": " and ".join(m["selectable"]),
                     "index": index, "range": None, "cost": cost})
        fitted = weekly_fit.get(m["key"])
        if fitted and fitted["points_per_dollar"] is not None:
            factor = subscription_factor(fitted["points_per_dollar"], seat_price)
            spread = fitted["range"] and tuple(
                index * subscription_factor(b, seat_price) for b in fitted["range"])
            rows.append({"name": m["name"], "basis": SUBSCRIPTION, "where": "Claude Code", "range": spread,
                         "index": index * factor, "cost": cost * factor})
    return sorted(rows, key=lambda row: (row["index"], row["name"]))


def weights_document(data, fits, counts, readings, seat_price, generated):
    """The fitted quota weights as the record the ledger embeds.

    A model whose weight is not identified (no coefficient, a coefficient that is
    not positive, or a bootstrap range reaching zero) is listed with a null
    weight, so a reader counts its responses as unweighted instead of as free.
    """
    models = {}
    for m in data["models"]:
        if not m.get("subscription_model"):
            continue
        weights = {}
        for window in WINDOWS:
            entry = fits[window][m["key"]]
            value, spread = entry["points_per_dollar"], entry["range"]
            identified = value is not None and value > 0 and (spread is None or spread[0] > 0)
            weights[window] = round(value, 6) if identified else None
        models[m["subscription_model"]] = {
            "name": m["name"],
            "usd_per_million_tokens": {
                "input": m["input"],
                "output": m["output"],
                "cache_read": m["cache_read"],
                "cache_write": m.get("cache_write"),
                "cache_write_1h": m.get("cache_write_1h"),
            },
            "percent_per_usd": weights}
    stamp = lambda t: datetime.datetime.fromtimestamp(t, UTC).strftime("%Y-%m-%dT%H:%M:%SZ")
    return {
        "about": "Fitted share of the Claude plan's quota bars that one API-equivalent US dollar of Claude Code"
                 " subscription usage consumes, in percent of the bar per dollar, by model. Written by"
                 " tools/pricing_index.py --write-weights; method in docs/research/pricing-index.md. An estimate"
                 " measured on one account; the provider publishes no weights.",
        "generated": stamp(generated),
        "fitted_from": stamp(readings[0][0]) if readings else None,
        "fitted_through": stamp(readings[-1][0]) if readings else None,
        "seat_price_usd_per_month": seat_price,
        "intervals": {window: counts[window] for window in WINDOWS},
        "models": models}


def index_range_text(spread):
    """The listing's range cell. Usage cannot give quota back, so a lower bound at or below zero is
    shown as zero and the row is marked as one the fit has not identified."""
    low, high = spread
    if low <= 0:
        return "0 to %s, not identified" % fmt(max(high, 0), 3)
    return "%s to %s" % (fmt(low, 3), fmt(high, 3))


def fmt(value, digits):
    return "n/a" if value is None else "%.*f" % (digits, value)


def render(shape, start, end, data, fits, counts, seat_price):
    day = lambda t: datetime.datetime.fromtimestamp(t, UTC).strftime("%Y-%m-%d %H:%M UTC")
    out = ["Workload shape, %s to %s:" % (day(start), day(end)), "",
           "| Token class | Tokens | Per output token |", "| :--- | ---: | ---: |"]
    labels = (("input", "Uncached input"), ("cache_read", "Cache read"),
              ("cache_write", "Cache write"), ("output", "Output"))
    for key, label in labels:
        per = shape[key] / shape["output"] if shape["output"] else 0
        out.append("| %s | %s | %.2f |" % (label, format(shape[key], ","), per))
    names = {m["key"]: m["name"] for m in data["models"]}
    for window, label in WINDOWS.items():
        out += ["", "Quota fit, %s bar, %d intervals:" % (label, counts[window]), "",
                "| Model | Dollars in fit | Points per dollar | 5-95% range | Dollars per full bar |",
                "| :--- | ---: | ---: | :--- | ---: |"]
        for key, entry in fits[window].items():
            b = entry["points_per_dollar"]
            spread = "%s to %s" % (fmt(entry["range"][0], 3), fmt(entry["range"][1], 3)) if entry["range"] else "n/a"
            full = "%s" % format(round(100 / b), ",") if b and b > 0 else "n/a"
            out.append("| %s | %.0f | %s | %s | %s |" % (names[key], entry["dollars"], fmt(b, 3), spread, full))
    out += ["", "Index, seat price $%s a month:" % format(seat_price, "g"), "",
            "| Index | Model | Basis | Selectable in | Cost of the workload | 5-95% range |",
            "| ---: | :--- | :--- | :--- | ---: | :--- |"]
    for row in listing(shape, data, fits["seven_day"], seat_price):
        spread = index_range_text(row["range"]) if row["range"] else ""
        digits = 3 if row["basis"] == SUBSCRIPTION else 2
        out.append("| %s | %s | %s | %s | $%s | %s |" % (
            fmt(row["index"], digits), row["name"], row["basis"], row["where"],
            format(round(row["cost"]), ","), spread))
    return "\n".join(out) + "\n"


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--ledger", required=True, help="usage ledger SQLite file")
    parser.add_argument("--quota-dir", required=True, help="directory of quota observations-*.jsonl")
    parser.add_argument("--end", help="end of the workload range, ISO UTC; default now")
    parser.add_argument("--days", type=float, default=14, help="length of the workload range")
    parser.add_argument("--seat-price", type=float, help="subscription USD per month; default from the model file")
    parser.add_argument("--models", default=str(DEFAULT_MODELS))
    parser.add_argument("--bootstrap", type=int, default=500)
    parser.add_argument("--write-weights", metavar="PATH",
                        help="also write the fitted quota weights as JSON, the file the ledger embeds")
    args = parser.parse_args(argv)

    data = load_models(args.models)
    seat_price = args.seat_price if args.seat_price is not None else data["seat_price_usd_per_month"]
    end = parse_time(args.end) if args.end else datetime.datetime.now(UTC).timestamp()
    start = end - args.days * 86400
    conn = connect(args.ledger)
    try:
        shape = load_shape(conn, start, end)
        usage = load_subscription_dollars(conn, data["models"])
    finally:
        conn.close()
    if not shape["output"]:
        print("no usage recorded in the range", file=sys.stderr)
        return 1
    keys = [m["key"] for m in data["models"] if m.get("subscription_model")]
    readings = load_readings(args.quota_dir)
    fits, counts = {}, {}
    for window in WINDOWS:
        rows = intervals(readings, usage, window, keys)
        counts[window] = len(rows)
        fits[window] = fit(rows, keys, args.bootstrap)
    if args.write_weights:
        document = weights_document(data, fits, counts, readings, seat_price, end)
        Path(args.write_weights).write_text(json.dumps(document, indent=2) + "\n")
    sys.stdout.write(render(shape, start, end, data, fits, counts, seat_price))
    return 0


if __name__ == "__main__":
    sys.exit(main())
