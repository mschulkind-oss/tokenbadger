"""Host-side commands for importing and reporting Bedrock token histories."""
from argparse import ArgumentParser
from collections import Counter, defaultdict
from datetime import date, datetime, time, timedelta, timezone
from decimal import Decimal
import json
import os
from pathlib import Path
import signal
import sys
import threading
from zoneinfo import ZoneInfo, ZoneInfoNotFoundError

from core import Collector, iso_time
from discovery import HISTORIES, discover
from pricing import load_catalog, money, price_event
from reporting import build_report


def default_state_dir():
    return Path(os.environ.get('XDG_STATE_HOME', Path.home()/'.local/state')).expanduser()/'bedrock-spend'


def default_config_path():
    return Path(os.environ.get('XDG_CONFIG_HOME', Path.home()/'.config')).expanduser()/'bedrock-spend/config.json'


def parser():
    p=ArgumentParser(prog='bedrock-spend',description='Collect and report observed Claude/Pi Bedrock token usage (offline; not invoice parity).')
    sub=p.add_subparsers(dest='command',required=True)
    for name in ('scan','report','watch'):
        cmd=sub.add_parser(name,help={'scan':'import histories once','report':'import and print one report','watch':'poll histories and print successive reports'}[name])
        cmd.add_argument('--config',type=Path,default=default_config_path(),help='JSON config (default: %(default)s)')
        cmd.add_argument('--root',action='append',type=Path,help='repository search root; repeatable')
        cmd.add_argument('--no-workspace-roots',action='store_true',help='disable repository discovery')
        cmd.add_argument('--native-root',action='append',metavar='AGENT=PATH',help='override/add a Claude or Pi history root; repeatable')
        cmd.add_argument('--no-native',action='store_true',help='disable native host history discovery')
        cmd.add_argument('--path-map',action='append',metavar='OLD=NEW',help='map a saved workspace path to its host path; repeatable')
        cmd.add_argument('--database',type=Path,help='SQLite state file (default: $XDG_STATE_HOME/bedrock-spend/usage.sqlite)')
        cmd.add_argument('--full',action='store_true',help='reparse present histories to detect interior edits')
        cmd.add_argument('--format',choices=('human','json'),default='human')
        if name!='scan':
            cmd.add_argument('--timezone',help='IANA timezone for calendar windows (default UTC)')
            cmd.add_argument('--mode',choices=('best_available','historical','as_of_current_rates'),help='pricing mode (default best_available: dated list estimate, not validated spend)')
            cmd.add_argument('--catalog',type=Path,help='complete offline replacement price catalog')
            cmd.add_argument('--assumptions-file',type=Path,help='JSON list of scoped missing-metadata assumptions')
            cmd.add_argument('--project',action='append',help='include only this canonical project path; repeatable')
            cmd.add_argument('--agent',action='append',choices=('claude','pi'),help='include only this agent; repeatable')
            cmd.add_argument('--model',action='append',help='include only this observed model; repeatable')
            cmd.add_argument('--from',dest='date_from',type=date.fromisoformat,help='inclusive local calendar date; requires --to')
            cmd.add_argument('--to',dest='date_to',type=date.fromisoformat,help='inclusive local calendar date; requires --from')
            cmd.add_argument('--now',type=parse_instant,help='fixed aware ISO instant (useful for reproducible snapshots)')
        else:
            cmd.add_argument('--timezone',default=None,help='record timezone context (default UTC)')
        if name=='watch':
            cmd.add_argument('--poll-seconds',type=float,default=60.0,help='poll interval (default 60s)')
            cmd.add_argument('--max-updates',type=int,help='stop after this many updates (useful for bounded runs)')
    return p


def parse_instant(value):
    parsed=datetime.fromisoformat(value.replace('Z','+00:00'))
    if parsed.tzinfo is None: raise ValueError('--now must include a timezone offset')
    return parsed


def read_json(path, expected):
    try:
        value=json.loads(Path(path).expanduser().read_text())
    except (OSError,ValueError) as exc:
        raise ValueError(f'cannot read JSON file {path}: {exc}') from exc
    if not isinstance(value,expected): raise ValueError(f'{path} must contain {expected.__name__}')
    return value


def pair(value, flag):
    if '=' not in value: raise ValueError(f'{flag} expects NAME=VALUE')
    left,right=value.split('=',1)
    if not left or not right: raise ValueError(f'{flag} expects nonempty NAME=VALUE')
    return left,right


def settings(args):
    config={}
    if args.config.expanduser().exists():
        config=read_json(args.config,dict)
    else: # read_json expects a type; keep missing optional config quiet.
        config={}
    for key,expected in (('workspace_roots',list),('native_roots',dict),('path_maps',dict),('assumptions',list)):
        if key in config and not isinstance(config[key],expected): raise ValueError(f'config {key} must be {expected.__name__}')
    roots=[] if args.no_workspace_roots else (args.root if args.root is not None else config.get('workspace_roots',[]))
    roots=[Path(p).expanduser() for p in roots]
    if args.no_native:
        native={}
    else:
        native={agent:[Path(p).expanduser() for p in config.get('native_roots',{}).get(agent,[Path.home()/HISTORIES[agent]])]
                for agent in HISTORIES}
        if args.native_root:
            for spec in args.native_root:
                agent,path=pair(spec,'--native-root')
                if agent not in HISTORIES: raise ValueError('--native-root agent must be claude or pi')
                native[agent].append(Path(path).expanduser())
        elif not config.get('native_roots'):
            native=None # core discovery's narrow host defaults
    path_maps=dict(config.get('path_maps',{}))
    for spec in args.path_map or []:
        old,new=pair(spec,'--path-map'); path_maps[old]=new
    database=(args.database or Path(config.get('database',default_state_dir()/'usage.sqlite'))).expanduser()
    return config,roots,native,path_maps,database


def event_filter(events,args):
    projects=set(args.project or []); agents=set(args.agent or []); models=set(args.model or [])
    return [e for e in events if (not projects or e.get('project') in projects)
            and (not agents or e.get('agent') in agents) and (not models or e.get('model') in models)]


def date_range_report(events, start, end, timezone_name, catalog, mode, assumptions, coverage):
    """Explicit inclusive-local-date totals; unknown timestamps stay outside the range."""
    zone=ZoneInfo(timezone_name)
    begin=datetime.combine(start,time.min,zone).astimezone(timezone.utc)
    finish=datetime.combine(end+timedelta(days=1),time.min,zone).astimezone(timezone.utc)
    dated=[]; undated=0
    for event in events:
        stamp=iso_time(event.get('timestamp'))
        if stamp is None:
            if price_event(event,catalog,mode=mode,assumptions=assumptions)['status'] not in ('excluded','zero-usage'): undated+=1
            continue
        instant=datetime.fromisoformat(stamp)
        if begin<=instant<finish: dated.append((event,price_event(event,catalog,mode=mode,assumptions=assumptions)))

    diagnostics=coverage.get('warnings',[]) if isinstance(coverage,dict) else list(coverage)
    def summarize(rows):
        out=dict(events=0,priced_events=0,unpriced_events=0,excluded_events=0,zero_usage_events=0,
                 tokens={k:0 for k in ('input','output','cache_read','cache_write')},unpriced_tokens=0,
                 known_cost_usd='0',cost_usd='0',partial=False,unpriced_reasons={},notes=[])
        cost=Decimal(0); reasons=Counter(); notes=set()
        for event,priced in rows:
            status=priced['status']
            if status=='excluded': out['excluded_events']+=1; continue
            if status=='zero-usage': out['zero_usage_events']+=1; continue
            out['events']+=1
            out['priced_events' if status=='priced' else 'unpriced_events']+=1
            cost+=Decimal(priced['known_cost_usd']); out['unpriced_tokens']+=priced['unpriced_tokens']
            for k in out['tokens']: out['tokens'][k]+=priced['tokens'][k] or 0
            reasons.update(priced['reasons']); notes.update(priced['notes'])
            for warning in event.get('warnings',[]):
                notes.add('history:'+warning)
                if warning in ('stale-source','dedupe-unverified','parent-session-inaccessible','dedupe-copy-unverified','snapshot-usage-conflict','snapshot-metadata-conflict','failed-or-aborted-response','project-conflict'):
                    reasons.update(['history:'+warning])
        out['partial']=bool(reasons or diagnostics or undated)
        out['known_cost_usd']=money(cost); out['cost_usd']=None if out['partial'] else money(cost)
        if diagnostics: reasons.update(['source-coverage-warning'])
        if undated: reasons.update(['undated-usage'])
        out['unpriced_reasons']=dict(sorted(reasons.items())); out['notes']=sorted(notes)
        return out
    result=summarize(dated)
    for name,key in (('project','project'),('agent','agent'),('model','model')):
        groups=defaultdict(list)
        for row in dated: groups[row[0].get(key) or '(unknown)'].append(row)
        result['by_'+name]={name:summarize(rows) for name,rows in sorted(groups.items())}
    result.update(start=begin.isoformat(),end=finish.isoformat(),from_date=start.isoformat(),to_date=end.isoformat(),undated_events_outside_range=undated)
    return result


def report_payload(collector, scan, args, config):
    timezone_name=getattr(args,'timezone',None) or config.get('timezone','UTC')
    try: ZoneInfo(timezone_name)
    except (ZoneInfoNotFoundError,TypeError) as exc: raise ValueError(f'unknown IANA timezone: {timezone_name}') from exc
    mode=getattr(args,'mode',None) or config.get('mode','best_available')
    catalog=load_catalog(getattr(args,'catalog',None) or config.get('catalog'))
    assumptions=list(config.get('assumptions',[]))
    if getattr(args,'assumptions_file',None): assumptions+=read_json(args.assumptions_file,list)
    now=getattr(args,'now',None) or datetime.now(timezone.utc)
    events=event_filter(collector.events(),args)
    report=build_report(events,now=now,timezone_name=timezone_name,catalog=catalog,mode=mode,assumptions=assumptions,coverage=scan)
    report['cli_schema_version']=1
    report['scan']={k:scan[k] for k in ('files_scanned','lines_read','bytes_read','warnings')}
    report['filters']={'project':args.project or [],'agent':args.agent or [],'model':args.model or []}
    if (args.date_from is None)!=(args.date_to is None): raise ValueError('--from and --to must be provided together')
    if args.date_from:
        if args.date_from>args.date_to: raise ValueError('--from must not be after --to')
        report['date_range']=date_range_report(events,args.date_from,args.date_to,timezone_name,catalog,mode,assumptions,scan)
    return report


def human_report(report):
    print(f"Bedrock observed usage | {report['generated_at']} | {report['timezone']} | {report['pricing_mode']} | catalog {report['catalog_revision']}")
    print('Window           Events  Zero  Excluded  Priced  Unpriced  Tokens in/out/read/write             Known USD       Total USD')
    windows=[('Today',report['today']),('Last hour',report['last_hour'])]
    windows += [(item['date'],item) for item in report['daily']]
    windows.append(('Month to date',report['month_to_date']))
    if 'date_range' in report:
        row=report['date_range']
        windows.insert(0,(f"Range {row['from_date']}..{row['to_date']}",row))
    for label,row in windows:
        total='unknown/partial' if row['cost_usd'] is None else row['cost_usd']
        tokens=row['tokens']
        token_text=f"{tokens['input']}/{tokens['output']}/{tokens['cache_read']}/{tokens['cache_write']}"
        print(f"{label:<16} {row['events']:>6}  {row['zero_usage_events']:>4}  {row['excluded_events']:>8}  {row['priced_events']:>6}  {row['unpriced_events']:>8}  {token_text:>34}  {row['known_cost_usd']:>13}  {total}")
    evidence=sorted({note for _,row in windows for note in row.get('notes',[]) if note!='standard-context-band'})
    if evidence:
        explanations={
            'effective-start-unverified-list-estimate':'Rate effective start is not independently verified; using the best available dated list estimate.',
            'sonnet-cutover-UTC-date-assumption':'Sonnet price change uses October 7 UTC; exact cutover timezone is unverified.',
            'rate-confidence-medium':'Some numeric rates rely on medium-confidence evidence.',
            'route-rate-confidence-medium':'Some route multipliers rely on medium-confidence evidence.',
            'no-Claude-long-premium-found-medium-confidence':'No separate long-context premium was found for this Claude model; medium-confidence interpretation.',
            'not-historical-spend-current-rate-reprice':'Older usage is repriced using current rates, not historical rates.',
            'long-context-entire-request':'Long-context rates apply to the entire request.',
        }
        print('\nPricing evidence (shown windows; JSON retains per-window notes):')
        for note in evidence:
            detail=explanations.get(note,'Explicit metadata assumption or usage/history qualification; see JSON for its scope.')
            print(f'  {note}: {detail}')
    detail=report.get('date_range') or report['today']
    if 'date_range' in report: print(f"\nInclusive date range {detail['from_date']} through {detail['to_date']} (local {report['timezone']})")
    for title,key in (('By project','by_project'),('By agent','by_agent'),('By model','by_model')):
        print(f'\n{title}:')
        groups=detail.get(key,{})
        if not groups: print('  (no observed usage)')
        for name,row in groups.items():
            cost=row['cost_usd'] if row['cost_usd'] is not None else f"unknown/partial (known {row['known_cost_usd']})"
            tokens=row['tokens']
            token_text=f"in/out/read/write {tokens['input']}/{tokens['output']}/{tokens['cache_read']}/{tokens['cache_write']}"
            print(f"  {name}: {row['events']} events; {row['zero_usage_events']} zero-usage; {row['excluded_events']} excluded; {row['priced_events']} priced; {row['unpriced_events']} unpriced; {token_text}; USD {cost}")
            if row['unpriced_reasons']: print('    unpriced/coverage: '+', '.join(row['unpriced_reasons']))
    if report['coverage_warnings']:
        print('\nCoverage warnings:')
        for warning in report['coverage_warnings']: print('  '+json.dumps(warning,sort_keys=True))
    if report['undated_events']: print(f"\nUndated usage outside calendar windows: {report['undated_events']}")
    print('\nObserved local usage is not invoice coverage or validated AWS spend.')


def render(value,fmt):
    if fmt=='json': print(json.dumps(value,indent=2,sort_keys=True))
    elif isinstance(value,dict) and 'today' in value: human_report(value)
    else:
        print(f"History scan: {value['files_scanned']} files scanned; {value['lines_read']} lines / {value['bytes_read']} bytes imported")
        for warning in value['warnings']: print('  warning: '+json.dumps(warning,sort_keys=True))


def one_update(args,collector,config,roots,native,path_maps):
    found=discover(roots,native_roots=native,path_maps=path_maps)
    scan=collector.update(found,full=args.full)
    if args.command=='scan':
        return dict(schema_version=1,command='scan',database=str(collector.db.execute('PRAGMA database_list').fetchone()[2]),
                    files_scanned=scan['files_scanned'],lines_read=scan['lines_read'],bytes_read=scan['bytes_read'],warnings=scan['warnings'])
    return report_payload(collector,scan,args,config)


def run(args):
    config,roots,native,path_maps,database=settings(args)
    if args.command=='watch' and (args.poll_seconds<=0 or (args.max_updates is not None and args.max_updates<1)):
        raise ValueError('--poll-seconds must be positive and --max-updates must be positive')
    collector=Collector(database)
    stop=threading.Event()
    previous={}
    def request_stop(_signum,_frame): stop.set()
    if args.command=='watch':
        for sig in (signal.SIGINT,signal.SIGTERM):
            previous[sig]=signal.signal(sig,request_stop)
    try:
        updates=0
        while not stop.is_set():
            value=one_update(args,collector,config,roots,native,path_maps)
            if args.command=='watch' and args.format=='json':
                print(json.dumps(value,sort_keys=True,separators=(',',':')))
            else:
                render(value,args.format)
            sys.stdout.flush() # A piped watch report must arrive before the next poll.
            updates+=1
            if args.command!='watch' or (args.max_updates is not None and updates>=args.max_updates): break
            stop.wait(args.poll_seconds)
    finally:
        for sig,handler in previous.items(): signal.signal(sig,handler)
        collector.close()


def main(argv=None):
    args=parser().parse_args(argv)
    try: run(args)
    except (ValueError,OSError,KeyError,TypeError) as exc:
        print(f'bedrock-spend: {exc}',file=sys.stderr)
        return 2
    return 0

if __name__=='__main__': raise SystemExit(main())
