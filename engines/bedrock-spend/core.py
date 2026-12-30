"""Usage-only SQLite journal with atomic append checkpoints and request selection.

Imports never persist source lines/content. Reporting reselects retained observations
and reprices them; append I/O is bounded, selection is O(retained usage observations).
"""
from collections import defaultdict
from datetime import datetime, timezone
import hashlib
import json
import math
import os
from pathlib import Path
import sqlite3
from discovery import project_for, warning

UTC = timezone.utc
TOKEN_KEYS = {
    'claude-messages': ('input_tokens','output_tokens','cache_read_input_tokens','cache_creation_input_tokens'),
    'pi-normalized': ('input','output','cacheRead','cacheWrite'),
    'converse': ('inputTokens','outputTokens','cacheReadInputTokens','cacheWriteInputTokens'),
    'responses': ('input_tokens','output_tokens',None,None),
}
RAW_NUMBERS = {k for fields in TOKEN_KEYS.values() for k in fields if k} | {'totalTokens','cacheWrite1h'}
RAW_DETAILS = {
    'cache_creation': {'ephemeral_5m_input_tokens','ephemeral_1h_input_tokens'},
    'input_tokens_details': {'cached_tokens','cache_write_tokens'},
    'output_tokens_details': {'thinking_tokens','reasoning_tokens'},
    'provider': {'cachedTokens','cacheWriteTokens'},
}


def safe_usage(raw):
    """Fixed usage projection, never copy arbitrary provider payloads or strings."""
    result = {k:v for k,v in raw.items() if k in RAW_NUMBERS and isinstance(v,(int,float)) and not isinstance(v,bool) and (not isinstance(v,float) or math.isfinite(v))}
    for key, fields in RAW_DETAILS.items():
        if isinstance(raw.get(key),dict):
            result[key] = {k:v for k,v in raw[key].items() if k in fields and isinstance(v,(int,float)) and not isinstance(v,bool) and (not isinstance(v,float) or math.isfinite(v))}
    # Converse cacheDetails carries only TTL numeric usage, not arbitrary text.
    if isinstance(raw.get('cacheDetails'),list):
        result['cacheDetails'] = [
            {k:v for k,v in d.items() if (k in ('cacheTTL','ttl') and v in ('5m','1h','30m')) or
             (k=='inputTokens' and isinstance(v,(int,float)) and not isinstance(v,bool) and (not isinstance(v,float) or math.isfinite(v)))}
            for d in raw['cacheDetails'] if isinstance(d,dict)]
    return result


def count(value):
    return value if type(value) is int and value >= 0 else None


def normalize_usage(raw, schema):
    """Return disjoint buckets + validation reasons. Missing is NOT silently zero.

    Pi's cacheWrite1h is a subtotal of cacheWrite, not an extra bucket.
    Responses cached_tokens is inclusive; nonzero write semantics remain unverified.
    """
    reasons = []
    if schema not in TOKEN_KEYS:
        return dict(input=None,output=None,cache_read=None,cache_write=None,writes={},context_input=None), ['token-schema-unknown']
    fields = TOKEN_KEYS[schema]
    values = []
    for field in fields:
        value = count(raw.get(field)) if field else None
        if field and value is None:
            reasons.append('invalid-token-count' if field in raw else 'missing-token-count')
        values.append(value)
    inp,out,read,write = values
    writes = {}
    if schema == 'responses':
        details = raw.get('input_tokens_details')
        if not isinstance(details, dict): details = {}
        read = count(details.get('cached_tokens'))
        write = count(details.get('cache_write_tokens',0))
        if read is None:
            reasons.append('invalid-token-count' if 'cached_tokens' in details else 'missing-token-count')
        if write is None: reasons.append('invalid-token-count')
        elif write: reasons.append('responses-write-semantics-unverified')
        if None not in (inp,read,write):
            inp -= read + write
            if inp < 0: inp = None; reasons.append('invalid-token-count')
    split_supplied = ((schema == 'claude-messages' and 'cache_creation' in raw) or
                      (schema == 'pi-normalized' and 'cacheWrite1h' in raw) or
                      (schema == 'converse' and 'cacheDetails' in raw))
    if write or split_supplied:
        if schema == 'claude-messages' and isinstance(raw.get('cache_creation'),dict):
            details = raw['cache_creation']
            writes = {'5m':count(details.get('ephemeral_5m_input_tokens')),
                      '1h':count(details.get('ephemeral_1h_input_tokens'))}
        elif schema == 'pi-normalized' and 'cacheWrite1h' in raw:
            one = count(raw['cacheWrite1h'])
            writes = {'1h':one, 'non_1h':write-one if one is not None and write is not None else None}
        elif schema == 'converse' and 'cacheDetails' in raw:
            for d in raw['cacheDetails']:
                ttl = d.get('ttl',d.get('cacheTTL','unknown'))
                n = count(d.get('inputTokens'))
                if n is None: reasons.append('cache-write-split-invalid')
                else: writes[ttl] = writes.get(ttl,0)+n
        else:
            writes = {'unknown':write}
        if any(count(n) is None for n in writes.values()) or sum(n or 0 for n in writes.values()) != write:
            reasons.append('cache-write-split-invalid')
    context = inp + read + write if None not in (inp,read,write) else None
    return dict(input=inp,output=out,cache_read=read,cache_write=write,
                writes=writes,context_input=context), sorted(set(reasons))


def iso_time(value):
    if not isinstance(value,str): return None
    try:
        dt = datetime.fromisoformat(value.replace('Z','+00:00'))
        if dt.tzinfo is None: return None
        return dt.astimezone(UTC).isoformat()
    except ValueError: return None


def metadata(value):
    return value if isinstance(value,str) and len(value)<=4096 else None


def canonical(obj):
    return json.dumps(obj,sort_keys=True,separators=(',',':'),allow_nan=False)


def digest(obj):
    return hashlib.sha256(canonical(obj).encode()).hexdigest()


def extract(row, agent, header):
    if not isinstance(row,dict): return None
    kind = row.get('type')
    if agent == 'claude':
        if kind != 'assistant': return None
        msg = row.get('message')
        if not isinstance(msg,dict) or msg.get('role') != 'assistant' or not isinstance(msg.get('usage'),dict): return None
        raw = msg['usage']; schema = 'claude-messages'
        response = metadata(msg.get('id'))
        provider = metadata(msg.get('provider') or row.get('provider'))
        if provider is None and response and response.startswith('msg_bdrk_'): provider='amazon-bedrock'
        session = metadata(row.get('sessionId'))
        entry = metadata(row.get('uuid'))
        timestamp = iso_time(row.get('timestamp'))
    else:
        if kind == 'message':
            msg = row.get('message')
            if not isinstance(msg,dict) or msg.get('role')!='assistant': return None
        elif kind in ('usage','compaction','branch_summary'): msg=row
        else: return None
        if not isinstance(msg.get('usage'),dict): return None
        raw=msg['usage']; schema='pi-normalized'
        response=None; provider=metadata(msg.get('provider'))
        session=metadata(header.get('id')); entry=metadata(row.get('id'))
        timestamp=iso_time(row.get('timestamp'))
        epoch=msg.get('timestamp') if kind=='message' else None
        if type(epoch) is int:
            try:
                timestamp=datetime.fromtimestamp(epoch/1000,UTC).isoformat()
            except (ValueError,OverflowError,OSError): timestamp=None
    usage=safe_usage(raw)
    tokens,reasons=normalize_usage(usage,schema)
    event=dict(agent=agent,kind=kind,session_id=session,entry_id=entry,response_id=response,
               request_id=metadata(row.get('requestId')), provider=provider,
               model=metadata(msg.get('model')),api=metadata(msg.get('api')),
               route=metadata(msg.get('route') or row.get('route')),
               tier=metadata(raw.get('resolved_service_tier') or msg.get('resolvedServiceTier') or
                             raw.get('service_tier') or msg.get('requestedServiceTier') or msg.get('serviceTier')),
               tier_resolved=metadata(raw.get('resolved_service_tier') or msg.get('resolvedServiceTier')),
               tier_requested=metadata(msg.get('requestedServiceTier') or msg.get('serviceTier')),
               tier_observed=metadata(raw.get('service_tier')),
               cwd=metadata(row.get('cwd') or header.get('cwd')),
               timestamp=timestamp,persisted_timestamp=iso_time(row.get('timestamp')),
               stop_reason=metadata(msg.get('stopReason') or msg.get('stop_reason')),
               schema=schema,raw_usage=usage,tokens=tokens,warnings=reasons,
               parent_session=metadata(header.get('parentSession')))
    if not timestamp: event['warnings'].append('timestamp-unknown')
    if agent=='pi' and not session: event['warnings'].append('missing-session-header')
    if not (response if agent=='claude' else entry and session): event['warnings'].append('dedupe-unverified')
    if event['stop_reason'] in ('error','aborted'): event['warnings'].append('failed-or-aborted-response')
    return event


def checkpoint(stream, cursor):
    """Bounded first/last 4KiB checkpoint. Interior edits require explicit full scan."""
    stream.seek(0); start=stream.read(min(cursor,4096))
    stream.seek(max(0,cursor-4096)); end=stream.read(min(cursor,4096))
    return hashlib.sha256(start+end).hexdigest()


class Collector:
    def __init__(self, database, *, timeout=30):
        if str(database) != ':memory:':
            Path(database).expanduser().parent.mkdir(parents=True,exist_ok=True)
        new_database=str(database) != ':memory:' and not Path(database).expanduser().exists()
        self.db=sqlite3.connect(str(Path(database).expanduser()) if str(database) != ':memory:' else ':memory:',timeout=timeout,isolation_level=None)
        if new_database: os.chmod(Path(database).expanduser(),0o600)
        self.db.row_factory=sqlite3.Row
        version=self.db.execute('PRAGMA user_version').fetchone()[0]
        if version not in (0,1):
            self.db.close(); raise ValueError('Unsupported spend database schema version')
        self.db.execute('PRAGMA foreign_keys=ON')
        self.db.execute('PRAGMA journal_mode=WAL')
        self.db.executescript('''
          CREATE TABLE IF NOT EXISTS files (
            path TEXT PRIMARY KEY, dev INTEGER, inode INTEGER, size INTEGER, mtime INTEGER,
            cursor INTEGER, checkpoint TEXT, header TEXT, source TEXT, stale INTEGER DEFAULT 0);
          CREATE TABLE IF NOT EXISTS observations (
            path TEXT REFERENCES files(path) ON DELETE CASCADE, offset INTEGER, fact TEXT,
            PRIMARY KEY(path,offset));
          CREATE TABLE IF NOT EXISTS diagnostics (
            path TEXT, offset INTEGER, code TEXT, PRIMARY KEY(path,offset,code));
          CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY,value TEXT);
          PRAGMA user_version=1;
        ''')
    def close(self): self.db.close()
    def update(self, discovery, *, full=False):
        """Fresh discovery supplied each time; atomic SQLite writer lock/checkpoints.

        Full reparses present files; missing files keep explicitly stale history.
        No permission error or malformed JSON includes source text in diagnostics.
        """
        result=dict(files_scanned=0,lines_read=0,bytes_read=0,warnings=list(discovery.warnings))
        self.db.execute('BEGIN IMMEDIATE')
        try:
            self.db.execute("INSERT OR REPLACE INTO settings VALUES ('discovery',?)",
                            (canonical(dict(repositories=discovery.repositories,path_maps=discovery.path_maps)),))
            present=set()
            for source in discovery.sources:
                path=source.path; present.add(path)
                old=self.db.execute('SELECT * FROM files WHERE path=?',(path,)).fetchone()
                # A native alias may disappear while the same physical YOLO source remains.
                if not old:
                    try: st=os.stat(path)
                    except OSError: st=None
                    if st:
                        alias=self.db.execute('SELECT * FROM files WHERE dev=? AND inode=?',(st.st_dev,st.st_ino)).fetchone()
                        if alias and alias['path'] not in present:
                            # Preserve facts using a transactional physical-identity move.
                            self.db.execute('INSERT INTO files SELECT ?,dev,inode,size,mtime,cursor,checkpoint,header,source,stale FROM files WHERE path=?',(path,alias['path']))
                            self.db.execute('UPDATE observations SET path=? WHERE path=?',(path,alias['path']))
                            self.db.execute('UPDATE diagnostics SET path=? WHERE path=?',(path,alias['path']))
                            self.db.execute('DELETE FROM files WHERE path=?',(alias['path'],))
                            old=self.db.execute('SELECT * FROM files WHERE path=?',(path,)).fetchone()
                try:
                    with open(path,'rb') as stream:
                        st=os.fstat(stream.fileno())
                        reset=full or not old or (st.st_dev,st.st_ino)!=(old['dev'],old['inode']) or st.st_size<old['size']
                        if old and not reset:
                            reset=(st.st_mtime_ns!=old['mtime'] and st.st_size<=old['size']) or checkpoint(stream,old['cursor'])!=old['checkpoint']
                        cursor=0 if reset else old['cursor']
                        header={} if reset else json.loads(old['header'])
                        src=dict(agent=source.agent,workspace=source.workspace,aliases=source.aliases)
                        self.db.execute('INSERT OR REPLACE INTO files VALUES (?,?,?,?,?,?,?,?,?,0)',
                            (path,st.st_dev,st.st_ino,st.st_size,st.st_mtime_ns,cursor,'',canonical(header),canonical(src))) if not old else self.db.execute(
                            'UPDATE files SET dev=?,inode=?,size=?,mtime=?,source=?,stale=0 WHERE path=?',
                            (st.st_dev,st.st_ino,st.st_size,st.st_mtime_ns,canonical(src),path))
                        if reset:
                            self.db.execute('DELETE FROM observations WHERE path=?',(path,))
                            self.db.execute('DELETE FROM diagnostics WHERE path=?',(path,))
                        stream.seek(cursor)
                        result['files_scanned']+=1
                        while True:
                            offset=stream.tell(); line=stream.readline()
                            if not line: break
                            if not line.endswith(b'\n'):
                                self.db.execute('INSERT OR IGNORE INTO diagnostics VALUES (?,?,?)',(path,offset,'incomplete-tail'))
                                break
                            self.db.execute('DELETE FROM diagnostics WHERE path=? AND offset=? AND code=?',(path,offset,'incomplete-tail'))
                            cursor=stream.tell(); result['lines_read']+=1; result['bytes_read']+=len(line)
                            try:
                                row=json.loads(line)
                                if not isinstance(row,dict): raise ValueError('not object')
                            except (ValueError,UnicodeError):
                                self.db.execute('INSERT OR IGNORE INTO diagnostics VALUES (?,?,?)',(path,offset,'malformed-line')); continue
                            if source.agent=='pi' and row.get('type')=='session':
                                header={k:metadata(row.get(k)) for k in ('id','cwd','parentSession')}
                                if row.get('version') not in (1,2,3):
                                    self.db.execute('INSERT OR IGNORE INTO diagnostics VALUES (?,?,?)',(path,offset,'unsupported-session-version'))
                                continue
                            event=extract(row,source.agent,header)
                            if event:
                                self.db.execute('INSERT OR REPLACE INTO observations VALUES (?,?,?)',(path,offset,canonical(event)))
                                for code in event['warnings']:
                                    self.db.execute('INSERT OR IGNORE INTO diagnostics VALUES (?,?,?)',(path,offset,code))
                        # Check only imported prefix; an incomplete tail is deliberately not stored.
                        cp=checkpoint(stream,cursor)
                        self.db.execute('UPDATE files SET cursor=?,checkpoint=?,header=? WHERE path=?',(cursor,cp,canonical(header),path))
                except OSError:
                    result['warnings'].append(warning('unreadable-source',path))
                    if old: self.db.execute('UPDATE files SET stale=1 WHERE path=?',(path,))
            for row in self.db.execute('SELECT path FROM files'):
                if row['path'] not in present:
                    self.db.execute('UPDATE files SET stale=1 WHERE path=?',(row['path'],))
            for row in self.db.execute('SELECT path,offset,code FROM diagnostics'):
                result['warnings'].append(dict(row))
            for row in self.db.execute('SELECT path FROM files WHERE stale=1'):
                result['warnings'].append(warning('stale-source',row['path']))
            self.db.execute("INSERT OR REPLACE INTO settings VALUES ('last_scan',?)",(canonical(result),))
            self.db.execute('COMMIT')
            return result
        except BaseException:
            self.db.execute('ROLLBACK'); raise
    def coverage(self):
        """Last scan diagnostics, also available after reopening without an import."""
        row=self.db.execute("SELECT value FROM settings WHERE key='last_scan'").fetchone()
        return json.loads(row[0]) if row else dict(warnings=[dict(code='not-yet-scanned')])
    def events(self):
        """Deduped events from one consistent read snapshot; no stored dollars."""
        self.db.execute('BEGIN')
        try:
            result=self._events()
            self.db.execute('COMMIT')
            return result
        except BaseException:
            self.db.execute('ROLLBACK'); raise
    def _events(self):
        settings=self.db.execute("SELECT value FROM settings WHERE key='discovery'").fetchone()
        settings=json.loads(settings[0]) if settings else dict(repositories=[],path_maps={})
        files={r['path']:dict(r) for r in self.db.execute('SELECT * FROM files')}
        for f in files.values(): f['header']=json.loads(f['header']); f['source']=json.loads(f['source'])
        sessions={f['header'].get('id'):path for path,f in files.items() if f['header'].get('id')}
        def ancestor(path):
            seen=set()
            while path in files and path not in seen:
                seen.add(path); parent=files[path]['header'].get('parentSession')
                if not parent: return path,False
                target=sessions.get(parent, str(Path(parent).expanduser().resolve()))
                if target not in files: return path,True
                path=target
            return path,True
        groups=defaultdict(list)
        observations=list(self.db.execute('SELECT * FROM observations ORDER BY path,offset'))
        session_cwds=defaultdict(set)
        for row in observations:
            fact=json.loads(row['fact']); workspace=files[row['path']]['source']['workspace']
            if fact['session_id'] and fact['cwd']:
                session_cwds[(fact['agent'],fact['session_id'],workspace)].add(fact['cwd'])
        for row in observations:
            event=json.loads(row['fact']); f=files[row['path']]; source=f['source']
            event['source_path']=row['path']; event['offset']=row['offset']
            attribution_cwd=event['cwd']
            if not attribution_cwd:
                inherited=session_cwds[(event['agent'],event['session_id'],source['workspace'])]
                if len(inherited)==1: attribution_cwd=next(iter(inherited))
                if event['agent']=='pi' and not attribution_cwd:
                    parent,_=ancestor(row['path']); pf=files.get(parent)
                    if pf: attribution_cwd=pf['header'].get('cwd')
            project,mapped=project_for(attribution_cwd,source['workspace'],settings['repositories'],settings['path_maps'])
            event.update(project=project,mapped_cwd=mapped,source_workspace=source['workspace'])
            event['provenance']=dict(path=row['path'],offset=row['offset'],aliases=source['aliases'],
                                     project=project,cwd=event['cwd'],mapped_cwd=mapped,stale=bool(f['stale']))
            if f['stale']: event['warnings'].append('stale-source')
            if event['agent']=='claude' and event['response_id']:
                key='claude:'+event['response_id']
            elif event['agent']=='pi' and event['entry_id'] and event['session_id']:
                parent,missing=ancestor(row['path'])
                root_session=files[parent]['header'].get('id') if parent in files else event['session_id']
                key='pi:'+event['session_id']+':'+event['entry_id']
                event['lineage_root']=root_session
                if not event['persisted_timestamp']: event['warnings'].append('dedupe-unverified')
                if missing:
                    event['warnings'].append('parent-session-inaccessible')
                    event['lineage_missing']=True
            else:
                key=event['agent']+':fallback:'+row['path']+':'+str(row['offset'])
            groups[key].append(event)
        # Primary Pi identity is session+entry; copies across a declared lineage
        # merge only when immutable request facts match (short IDs are not global).
        def fingerprint(e):
            return digest({field:e[field] for field in ('entry_id','persisted_timestamp','model','provider','raw_usage')})
        lineage_index={}
        for key in list(groups):
            if not key.startswith('pi:') or any(e.get('lineage_missing') for e in groups[key]): continue
            variants=groups[key]
            signatures=[(e.get('lineage_root'),fingerprint(e)) for e in variants if e['persisted_timestamp']]
            targets={lineage_index[s] for s in signatures if s in lineage_index and lineage_index[s] in groups}
            if len(targets)==1:
                target=next(iter(targets)); groups[target].extend(groups.pop(key))
            else: target=key
            for signature in signatures: lineage_index[signature]=target
        # Disconnected declared copies can match a unique retained exact source,
        # with explicit uncertainty. Different IDs/token-only matches never merge.
        for key in list(groups):
            if not key.startswith('pi:') or not any(e.get('lineage_missing') for e in groups[key]): continue
            signatures={fingerprint(e) for e in groups[key] if e['persisted_timestamp']}
            matches=[k for k,vs in groups.items() if k!=key and k.startswith('pi:') and
                     not any(e.get('lineage_missing') for e in vs) and
                     any(fingerprint(e) in signatures for e in vs)]
            if len(matches)==1:
                groups[matches[0]].extend(groups.pop(key))
                for e in groups[matches[0]]: e['warnings'].append('dedupe-copy-unverified')
        selected=[]
        for key,variants in sorted(groups.items()):
            def rank(e):
                t=e['tokens']
                return (sum(v is not None for v in (t['input'],t['output'],t['cache_read'],t['cache_write'])),
                        t['output'] or 0, sum(t[k] or 0 for k in ('input','cache_read','cache_write')),
                        e['persisted_timestamp'] or '',e['source_workspace'] is not None,e['source_path'],e['offset'])
            chosen=max(variants,key=rank).copy()
            chosen['event_id']=key
            times=[e['timestamp'] for e in variants if e['timestamp']]
            chosen['timestamp']=min(times) if times else None
            warnings=set(w for e in variants for w in e['warnings'])
            if len({e['project'] for e in variants})>1: warnings.add('project-conflict')
            workspace_variants=[e for e in variants if e['source_workspace']]
            if workspace_variants:
                attribution=max(workspace_variants,key=rank)
                for field in ('project','mapped_cwd','cwd','source_workspace'):
                    chosen[field]=attribution[field]
            if chosen['agent']=='claude':
                fields=('input','cache_read','cache_write','writes')
                if len({canonical({k:e['tokens'][k] for k in fields}) for e in variants})>1:
                    warnings.add('snapshot-usage-conflict')
                ordered=sorted(variants,key=lambda e:(e['persisted_timestamp'] or '',e['source_path'],e['offset']))
                if any((b['tokens']['output'] or 0)<(a['tokens']['output'] or 0) for a,b in zip(ordered,ordered[1:])):
                    warnings.add('snapshot-counter-decrease')
                if len({(e['provider'],e['model'],e['route'],e['tier']) for e in variants})>1:
                    warnings.add('snapshot-metadata-conflict')
            else:
                if len({canonical(e['raw_usage']) for e in variants})>1:
                    warnings.add('snapshot-usage-conflict')
                if len({(e['provider'],e['model'],e['route'],e['tier']) for e in variants})>1:
                    warnings.add('snapshot-metadata-conflict')
            chosen['warnings']=sorted(warnings)
            chosen['provenance']=[e['provenance'] for e in variants]
            chosen['snapshot_count']=len(variants)
            # Raw conflicts retained as usage-only facts for future selection corrections.
            chosen['variants']=[dict(raw_usage=e['raw_usage'],tokens=e['tokens'],timestamp=e['timestamp'],
                                    model=e['model'],provider=e['provider']) for e in variants]
            selected.append(chosen)
        return selected
