#!/usr/bin/env python3
"""Is it DeepSeek peak right now, and when do I next cross a boundary?

DeepSeek bills V4-family models on a time-of-day schedule: peak costs 2x, off-peak
is half of peak. The published rule is in UTC and on UTC weekdays:

    peak = 01:00-04:00 and 06:00-10:00 UTC, Monday-Friday, EXCLUDING Chinese
           public holidays (which are entirely off-peak). 7h x 5d = 35h of 168h,
           so 79% of the week is off-peak.

WHY A SCRIPT AND NOT A TABLE OF LOCAL HOURS
    Local peak hours MOVE when daylight saving changes: at UTC-4 (EDT) peak is
    21:00-00:00 and 02:00-06:00, and at UTC-5 (EST) it is 20:00-23:00 and
    01:00-05:00. A rule hard-coded to 21:00 silently becomes wrong for five months
    of the year. The weekday also shifts: Monday 01:00-04:00 UTC is SUNDAY EVENING
    in the Americas. Deriving from the UTC rule removes both traps.

THE ATOMIC-NIGHT VIEW (the way to actually think about it)
    A night runs 21:00 local through 06:00 the next morning. In ET:
        Sun, Mon, Tue, Wed, Thu night  -> peak in BOTH halves (entirely peak)
        Fri and Sat night              -> clear in BOTH halves (entirely clear)
    So a night is never half-peak, and "the 02:00-06:00 window" is not a separate
    decision -- it belongs to the night that began the evening before.

USAGE
    python3 scripts/peak-hours.py                 # now + the next few boundaries
    python3 scripts/peak-hours.py --week          # the weekly table in local time
    python3 scripts/peak-hours.py --tz America/Los_Angeles
    python3 scripts/peak-hours.py --at 2026-10-06T14:00Z    # a specific instant
    python3 scripts/peak-hours.py --cost 134,10.39,1300.7   # price a mix both ways

SCOPE AND HONEST LIMITS
    * This applies to DeepSeek's own API. Kilo is MEASURED flat at DeepSeek's peak
      rate around the clock (ten days of billing reconcile at the peak card), so
      scheduling buys nothing on Kilo.
    * OpenRouter's DeepSeek-served routes appear to follow this clock while its
      third-party endpoints do not -- that is under test, not settled. Verify
      before acting on it: scripts/fetch-rate-cards.py --check.
    * Chinese public holidays are NOT implemented here. They are entirely off-peak,
      and the National Day golden week can clear a whole week. Check the official
      calendar before relying on a date inside one.
"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import sys
from zoneinfo import ZoneInfo

PEAK_UTC = [(1, 4), (6, 10)]  # half-open [start, end) in UTC hours


def is_peak(instant: dt.datetime) -> bool:
    """Peak is defined in UTC on UTC weekdays. Everything else is off-peak."""
    u = instant.astimezone(ZoneInfo("UTC"))
    if u.weekday() >= 5:  # Sat, Sun in UTC are entirely off-peak
        return False
    return any(a <= u.hour < b for a, b in PEAK_UTC)


def boundaries(now: dt.datetime, count: int = 6) -> list[tuple[dt.datetime, bool]]:
    """The next transitions, as (instant, becomes_peak) pairs. Minute resolution."""
    out: list[tuple[dt.datetime, bool]] = []
    cur = now.replace(second=0, microsecond=0) + dt.timedelta(minutes=1)
    state = is_peak(cur)
    for _ in range(60 * 24 * 10):
        nxt = cur + dt.timedelta(minutes=1)
        s = is_peak(nxt)
        if s != state:
            out.append((nxt, s))
            state = s
            if len(out) >= count:
                break
        cur = nxt
    return out


def fmt(instant: dt.datetime, tz: ZoneInfo) -> str:
    loc = instant.astimezone(tz)
    return loc.strftime("%a %Y-%m-%d %H:%M %Z")


def weekly_table(tz: ZoneInfo) -> None:
    """The atomic-night view plus daytime, by local weekday."""
    print(f"Weekly view in {tz.key} (peak = 2x, off-peak = half)\n")
    print(f"{'local day':12s} {'00:00-02:00':12s} {'02:00-06:00':12s} {'06:00-21:00':12s} {'21:00-24:00':12s}")
    base = dt.date(2026, 9, 21)  # a Monday
    for i in range(7):
        day = base + dt.timedelta(days=i)
        cells = []
        for h1, h2 in ((0, 2), (2, 6), (6, 21), (21, 24)):
            s = dt.datetime(day.year, day.month, day.day, h1, tzinfo=tz)
            # sample the middle of the span, avoiding DST seams
            mid = s + dt.timedelta(hours=max(0.5, (h2 - h1) / 2))
            cells.append("PEAK" if is_peak(mid) else "clear")
        print(f"{day.strftime('%a %Y-%m-%d'):12s} " + " ".join(f"{c:12s}" for c in cells))
    print("\n  A NIGHT is 21:00 -> 06:00 next morning. In ET, Sun-Thu nights are")
    print("  entirely peak and Fri/Sat nights are entirely clear -- never half.")
    print("  The 02:00-06:00 column belongs to the night that started the evening before.")


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--tz", default="America/New_York")
    ap.add_argument("--at", help="an ISO instant, e.g. 2026-10-06T14:00Z")
    ap.add_argument("--week", action="store_true", help="print the weekly local table")
    ap.add_argument("--cost", help="uncached_input,output,cache_read in MILLIONS to price both ways")
    ap.add_argument("--rate", default="0.15,0.60,0.003", help="OFF-PEAK in,out,cacheRead per M")
    args = ap.parse_args()

    tz = ZoneInfo(args.tz)
    if args.at:
        s = args.at.replace("Z", "+00:00")
        now = dt.datetime.fromisoformat(s)
        if now.tzinfo is None:
            now = now.replace(tzinfo=ZoneInfo("UTC"))
    else:
        now = dt.datetime.now(dt.timezone.utc)

    peak = is_peak(now)
    print(f"now: {fmt(now, tz)}   ({now.astimezone(ZoneInfo('UTC')).strftime('%a %H:%M UTC')})")
    print(f"     -> {'PEAK (2x)' if peak else 'off-peak (half price)'}")

    if args.week:
        print()
        weekly_table(tz)

    print("\nnext boundaries:")
    for when, becomes in boundaries(now):
        print(f"  {fmt(when, tz):28s} -> {'PEAK' if becomes else 'off-peak'}")
        if len(boundaries(now)) > 4:
            pass

    if args.cost:
        unc, out, cr = (float(x) for x in args.cost.split(","))
        ri, ro, rc = (float(x) for x in args.rate.split(","))
        off = unc * ri + out * ro + cr * rc
        on = off * 2
        cur = on if peak else off
        print(f"\nmix: uncached {unc:,.1f}M · output {out:,.2f}M · cache-read {cr:,.1f}M")
        print(f"  off-peak ${off:,.2f}   peak ${on:,.2f}   at this instant ${cur:,.2f}")
        print(f"  scheduling 100% off-peak would save ${on - off:,.2f} vs always-peak")
    return 0


if __name__ == "__main__":
    sys.exit(main())
