"""Calendar reports and Decimal breakdowns; UTC default, explicit IANA timezone."""
from collections import Counter, defaultdict
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from zoneinfo import ZoneInfo
from core import iso_time
from pricing import load_catalog, money, price_event


def build_report(events, *, now=None, timezone_name='UTC', catalog=None,
                 mode='historical', assumptions=(), coverage=()):
    """JSON-safe today/last_hour/daily[7]/month_to_date + project/agent/model groups.

    Half-open [start,end), one frozen aware now. Coverage is Collector.update()
    warnings (or a list thereof); lack of source warnings never proves bill parity.
    Event time is the saved client dispatch/entry estimate, not invoice time.
    """
    now=now or datetime.now(timezone.utc)
    if now.tzinfo is None: raise ValueError('now must be timezone-aware')
    zone=ZoneInfo(timezone_name)
    local=now.astimezone(zone)
    today=local.date()
    catalog=catalog or load_catalog()
    records=[]; undated=[]
    for event in events:
        priced=price_event(event,catalog,mode=mode,assumptions=assumptions)
        when=iso_time(event.get('timestamp'))
        record=(event,priced,datetime.fromisoformat(when) if when else None)
        if when: records.append(record)
        elif priced['status'] not in ('excluded','zero-usage'): undated.append(record)
    diagnostics=coverage.get('warnings',[]) if isinstance(coverage,dict) else list(coverage)
    def empty():
        return dict(events=0,priced_events=0,unpriced_events=0,excluded_events=0,zero_usage_events=0,
                    tokens={k:0 for k in ('input','output','cache_read','cache_write')},
                    unpriced_tokens=0,known_cost_usd='0',cost_usd='0',partial=False,unpriced_reasons={},notes=[])
    def summarize(rows):
        out=empty(); cost=Decimal(0); reasons=Counter(); notes=set()
        for event,priced,_ in rows:
            status=priced['status']
            if status=='excluded': out['excluded_events']+=1; continue
            if status=='zero-usage': out['zero_usage_events']+=1; continue
            out['events']+=1
            out['priced_events' if status=='priced' else 'unpriced_events']+=1
            cost+=Decimal(priced['known_cost_usd'])
            out['unpriced_tokens']+=priced['unpriced_tokens']
            for key in out['tokens']: out['tokens'][key]+=priced['tokens'][key] or 0
            reasons.update(priced['reasons']); notes.update(priced['notes'])
            for code in event.get('warnings',[]):
                notes.add('history:'+code)
                if code in ('stale-source','dedupe-unverified','parent-session-inaccessible',
                            'dedupe-copy-unverified','snapshot-usage-conflict','snapshot-metadata-conflict',
                            'failed-or-aborted-response','project-conflict'):
                    reasons.update(['history:'+code])
        out['partial']=bool(reasons or diagnostics or undated)
        out['known_cost_usd']=money(cost)
        out['cost_usd']=None if out['partial'] else money(cost)
        if diagnostics: reasons.update(['source-coverage-warning'])
        if undated: reasons.update(['undated-usage'])
        out['unpriced_reasons']=dict(sorted(reasons.items())); out['notes']=sorted(notes)
        return out
    def window(start,end):
        # Compare UTC instants: aware datetimes in the same zone compare wall time
        # across a fold, which would incorrectly include both repeated DST hours.
        start=start.astimezone(timezone.utc); end=end.astimezone(timezone.utc)
        rows=[r for r in records if start<=r[2]<end]
        out=summarize(rows)
        out.update(start=start.isoformat(),end=end.isoformat())
        for name,key in (('project','project'),('agent','agent'),('model','model')):
            groups=defaultdict(list)
            for r in rows: groups[r[0].get(key) or '(unknown)'].append(r)
            out['by_'+name]={group:summarize(group_rows) for group,group_rows in sorted(groups.items())}
        return out
    midnight=datetime.combine(today,datetime.min.time(),zone)
    month=midnight.replace(day=1)
    daily=[]
    for i in range(6,-1,-1):
        date=today-timedelta(days=i)
        begin=datetime.combine(date,datetime.min.time(),zone)
        end=datetime.combine(date+timedelta(days=1),datetime.min.time(),zone)
        # Never count observations in the future even in today's calendar bucket.
        result=window(begin,min(end,now.astimezone(zone)))
        result['date']=date.isoformat(); daily.append(result)
    return dict(schema_version=1,generated_at=now.astimezone(timezone.utc).isoformat(),
                timezone=timezone_name,currency='USD',list_estimate=True,pricing_mode=mode,
                catalog_revision=catalog['revision'],coverage_complete=False,
                coverage_note='Observed local usage only; absent histories/unrecorded retries/other clients are not invoice coverage.',
                coverage_warnings=diagnostics,undated_events=len(undated),
                today=window(midnight,now),last_hour=window(now.astimezone(timezone.utc)-timedelta(hours=1),now),
                daily=daily,month_to_date=window(month,now))
