"""Offline decimal list-price estimation; never trust client-stored dollar amounts."""
from datetime import datetime, timedelta
from decimal import Decimal
import json
from pathlib import Path
from core import iso_time, normalize_usage


def effective_instant(value, *, end_of_day=False):
    if not isinstance(value, str) or not value:
        return None
    if len(value) == 10:
        parsed = iso_time(value + 'T00:00:00Z')
        if parsed is None:
            return None
        dt = datetime.fromisoformat(parsed)
        if end_of_day:
            dt = dt + timedelta(days=1) - timedelta(microseconds=1)
        return dt
    parsed = iso_time(value)
    if parsed is None:
        return None
    return datetime.fromisoformat(parsed)


def load_catalog(path=None):
    return json.loads(Path(path or Path(__file__).with_name('catalog.json')).read_text())


def model_route(observed, catalog):
    model=(observed or '').removesuffix('[1m]')
    route=None
    known={e['model'] for e in catalog['entries']}
    for prefix, candidate in (('global.','global'),('us.','us_geo'),('in.','in_geo')):
        if model.startswith(prefix) and model[len(prefix):] in known:
            model=model[len(prefix):]; route=candidate; break
    if model.startswith('claude-'): model='anthropic.'+model
    # Only exact known family versions; ARN/custom profile aliases need explicit assumptions.
    if model not in known: return model,route
    return model,route


def money(value):
    return format(value.normalize(),'f') if value else '0'


def assumption_boundary(value):
    if value is None: return None
    if not isinstance(value,str): raise ValueError('Assumption boundary must be an ISO date/time')
    parsed=iso_time(value+'T00:00:00Z' if len(value)==10 else value)
    if parsed is None: raise ValueError('Assumption boundary must be an aware ISO time or date')
    return parsed


def price_event(event, catalog=None, *, mode='historical', assumptions=()):
    """Return cost_usd (null when incomplete), known_cost_usd, reasons and rate evidence.

    modes: historical (verified effective interval), best_available (dated list
    rates with uncertain starts explicitly noted), as_of_current_rates (explicit
    notional reprice). Time-scoped assumptions are dicts with match fields agent,
    project, model, provider and optional from/before ISO dates, plus values dict
    containing provider/model/route/tier. Applied only to missing dimensions.
    Overrides are a supplied catalog with explicit version/effective intervals.
    """
    if mode not in ('historical','best_available','as_of_current_rates'): raise ValueError('Unknown pricing mode')
    catalog=catalog or load_catalog()
    working=dict(event)
    reasons=[]; notes=[]
    for assumption in assumptions:
        if any(working.get(k)!=v for k,v in assumption.get('match',{}).items()): continue
        when=iso_time(working.get('timestamp'))
        start=assumption_boundary(assumption.get('from'))
        end=assumption_boundary(assumption.get('before'))
        if start and end and start>=end: raise ValueError('Assumption interval must be nonempty')
        if (start or end) and not when: continue
        if start and when < start: continue
        if end and when >= end: continue
        for k,v in assumption.get('values',{}).items():
            if k in ('provider','model','route','tier') and not working.get(k):
                working[k]=v; notes.append('user-assumption:'+k)
    result=dict(status='unpriced',cost_usd=None,known_cost_usd='0',reasons=reasons,notes=notes,
                catalog_revision=catalog['revision'],mode=mode,currency='USD',list_estimate=True,
                rate_id=None,rate_source=None,unpriced_tokens=0)
    provider=working.get('provider')
    if provider not in (None,'amazon-bedrock','bedrock'):
        result.update(status='excluded',reasons=['non-bedrock-provider']); return result
    if not provider: reasons.append('provider-unknown')
    tokens,validation=normalize_usage(working['raw_usage'],working['schema'])
    # Re-normalize raw records on every report so adapters can be corrected without importing again.
    token_count=sum(tokens[k] or 0 for k in ('input','output','cache_read','cache_write'))
    result['tokens']=tokens
    reasons.extend(validation)
    if token_count==0 and not validation:
        result.update(status='zero-usage',cost_usd='0'); return result
    model,observed_route=model_route(working.get('model'),catalog)
    route=working.get('route') or observed_route
    tier=working.get('tier_resolved') or working.get('tier') or working.get('tier_requested')
    matches=[e for e in catalog['entries'] if e['model']==model]
    if not matches: reasons.append('model-price-unknown')
    if not route: reasons.append('route-unknown')
    if working.get('route') and observed_route and observed_route!=working['route']:
        reasons.append('route-evidence-conflict')
    if not tier:
        tiers={e['tier'] for e in matches}
        if tiers=={'standard'}:
            tier='standard'; notes.append('tier-inferred-standard-only')
        else: reasons.append('tier-unknown')
    result['selection']=dict(model=model,route=route,tier=tier,provider=provider,
        route_evidence='recorded' if working.get('route') else ('model-prefix' if observed_route else 'unknown'),
        tier_evidence='resolved' if working.get('tier_resolved') else
            ('recorded' if working.get('tier') or working.get('tier_requested') else 'inferred-or-unknown'))
    matches=[e for e in matches if e['route']==route and e['tier']==tier]
    if model and route and tier and not matches: reasons.append('route-tier-price-unsupported')
    when=iso_time(working.get('timestamp'))
    if not when: reasons.append('timestamp-unknown')
    selection_at=(effective_instant(catalog['checked_on'], end_of_day=True)
                  if mode=='as_of_current_rates'
                  else effective_instant(when))
    matches=[e for e in matches
             if selection_at is not None
             and (not e.get('effective_from') or effective_instant(e['effective_from'])<=selection_at)
             and (not e.get('effective_before') or selection_at<effective_instant(e['effective_before']))]
    if len(matches)!=1:
        reasons.append('effective-rate-unknown' if not matches else 'effective-rate-ambiguous')
        rate=None
    else:
        rate=matches[0]
        if not rate.get('effective_from'):
            if mode=='historical': reasons.append('historical-rate-start-unverified')
            elif mode=='best_available': notes.append('effective-start-unverified-list-estimate')
        if rate.get('effective_time_precision')=='date_only_timezone_unverified':
            notes.append('sonnet-cutover-UTC-date-assumption')
        if rate.get('confidence')=='medium': notes.append('rate-confidence-medium')
        if rate.get('route_confidence')=='medium': notes.append('route-rate-confidence-medium')
        if rate.get('long_context_confidence')=='medium': notes.append('no-Claude-long-premium-found-medium-confidence')
        result.update(rate_id=rate['rate_id'],rate_source=rate['source_url'])
    if mode=='as_of_current_rates': notes.append('not-historical-spend-current-rate-reprice')
    if any(w in working.get('warnings',[]) for w in ('snapshot-usage-conflict','snapshot-metadata-conflict')):
        reasons.append('usage-snapshot-conflict')
    fatal=set(reasons)-{'missing-token-count','cache-write-split-invalid'}
    cost=Decimal(0)
    if rate and not fatal:
        long=False
        if rate.get('long_context_threshold') is not None:
            if tokens['context_input'] is None:
                reasons.append('context-band-unknown')
            else: long=tokens['context_input']>rate['long_context_threshold']
        if 'context-band-unknown' not in reasons:
            def component(n,key,price):
                if n is None: return Decimal(0)
                multiplier=Decimal(str(rate.get('long_multipliers',{}).get(key,1))) if long else Decimal(1)
                return Decimal(n)*Decimal(str(price))*multiplier/Decimal(catalog['per_tokens'])
            for key in ('input','output','cache_read'):
                cost+=component(tokens[key],key,rate[key])
            if 'cache-write-split-invalid' not in reasons:
                for ttl,n in tokens['writes'].items():
                    if not n: continue
                    if ttl=='non_1h':
                        remaining=set(rate['cache_write'])-{'1h'}
                        if len(remaining)==1:
                            ttl=next(iter(remaining))
                            notes.append('cache-ttl-inferred-non-1h-supported-duration')
                        else: ttl='unknown'
                    if ttl=='unknown' and len(rate['cache_write'])==1:
                        ttl=next(iter(rate['cache_write']))
                        notes.append('cache-ttl-inferred-single-supported-duration')
                    if ttl not in rate['cache_write']:
                        reasons.append('cache-ttl-unknown' if ttl=='unknown' else 'cache-ttl-unsupported')
                    else: cost+=component(n,'cache_write',rate['cache_write'][ttl])
            notes.append('long-context-entire-request' if long else 'standard-context-band')
    result['known_cost_usd']=money(cost)
    reasons[:]=sorted(set(reasons))
    notes[:]=sorted(set(notes))
    if not reasons:
        result.update(status='priced',cost_usd=money(cost))
    else: result['unpriced_tokens']=token_count
    return result
