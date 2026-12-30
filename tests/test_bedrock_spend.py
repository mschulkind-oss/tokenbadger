"""Synthetic usage-only acceptance fixtures; never read live histories."""
import copy
import importlib
import json
from pathlib import Path
import sqlite3
import sys
import tempfile
import unittest
from datetime import datetime, timezone

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / 'engines/bedrock-spend'))
from discovery import discover, Source
from core import Collector, normalize_usage
from pricing import load_catalog, price_event
from reporting import build_report

STAMP = '2026-10-08T12:00:00Z'

def claude(id='msg_bdrk_a', output=10, **extra):
    return dict(type='assistant', timestamp=STAMP, cwd='/workspace', sessionId='cs',
                message=dict(role='assistant', id=id, model='claude-opus-5-5',
                             usage=dict(input_tokens=2, output_tokens=output,
                                        cache_read_input_tokens=0, cache_creation_input_tokens=0,
                                        service_tier='standard')), **extra)

def pi(id='a', **extra):
    return dict(type='message', id=id, timestamp=STAMP, message=dict(
        role='assistant', provider='amazon-bedrock', api='bedrock-converse-stream',
        model='global.openai.gpt-6.1-sol', timestamp=1791451200000,
        usage=dict(input=2, output=10, cacheRead=0, cacheWrite=0), **extra))

def header(id='s', **extra):
    return dict(type='session', version=3, id=id, **({'cwd':'/workspace'} | extra))

class CoreTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.repo = self.root/'repo'
        self.repo.mkdir()
        (self.repo/'.git').mkdir()
        self.db = self.root/'state.sqlite'
        self.collector = Collector(self.db)
    def tearDown(self):
        self.collector.close()
        self.tmp.cleanup()
    def source(self, agent='claude', name='a.jsonl', rows=()):
        base = self.repo/('.yolo/home/claude/projects' if agent=='claude' else '.yolo/home/pi/agent/sessions')
        base.mkdir(parents=True, exist_ok=True)
        path = base/name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(''.join(json.dumps(row)+'\n' for row in rows))
        return path
    def update(self, **kw):
        d = discover([self.root], native_roots={})
        return self.collector.update(d, **kw)
    def test_discovery_rejects_external_file_and_directory_symlinks(self):
        from unittest.mock import patch
        p=self.source(rows=[claude()])
        outside=self.root/'outside'; outside.mkdir()
        target=outside/'credential-shaped.jsonl'
        target.write_text(json.dumps({'accessToken':'SYNTHETIC-DO-NOT-OPEN'})+'\n')
        (p.parent/'external.jsonl').symlink_to(target)
        (p.parent/'external-dir').symlink_to(outside,target_is_directory=True)
        found=discover([self.repo],native_roots={})
        self.assertEqual([s.path for s in found.sources],[str(p)])
        self.assertIn('symlink-outside-root',{w['code'] for w in found.warnings})
        original=Path.open
        def checked_open(path,*args,**kwargs):
            self.assertNotEqual(path.resolve(),target.resolve())
            return original(path,*args,**kwargs)
        with patch.object(Path,'open',checked_open): self.collector.update(found)

    def test_repository_discovery_rejects_external_directory_alias(self):
        outside=self.root/'external-repo'; (outside/'.git').mkdir(parents=True)
        (self.repo/'external-link').symlink_to(outside,target_is_directory=True)
        found=discover([self.repo],native_roots={})
        self.assertEqual(found.repositories,[str(self.repo)])
        self.assertIn('symlink-outside-root',{w['code'] for w in found.warnings})

    def test_yolo_history_root_cannot_authorize_external_target(self):
        outside=self.root/'outside'; outside.mkdir()
        (outside/'a.jsonl').write_text(json.dumps(claude())+'\n')
        parent=self.repo/'.yolo/home/claude'; parent.mkdir(parents=True)
        (parent/'projects').symlink_to(outside,target_is_directory=True)
        found=discover([self.repo],native_roots={})
        self.assertEqual(found.sources,[])
        self.assertIn('symlink-outside-root',{w['code'] for w in found.warnings})
        # Explicit user-selected native roots authorize their canonical target.
        found=discover([self.repo],native_roots={'claude':[outside]})
        self.assertEqual(len(found.sources),1)
        self.assertEqual(found.sources[0].workspace,str(self.repo))

    def test_alias_between_approved_history_roots_is_deduped(self):
        first=self.root/'first'; second=self.root/'second'
        first.mkdir(); second.mkdir()
        target=second/'a.jsonl'; target.write_text(json.dumps(claude())+'\n')
        (first/'alias.jsonl').symlink_to(target)
        (first/'dir-alias').symlink_to(second,target_is_directory=True)
        found=discover([],native_roots={'claude':[first,second]})
        self.assertEqual(len(found.sources),1)
        self.assertNotIn('symlink-outside-root',{w['code'] for w in found.warnings})
        self.assertEqual(self.collector.update(found)['lines_read'],1)

    def test_jail_scratch_cwd_stays_with_source_project(self):
        row=claude(); row['cwd']='/tmp/synthetic-workflow/tasks'
        self.source(rows=[row])
        self.update()
        event=self.collector.events()[0]
        self.assertEqual(event['project'],str(self.repo))
        self.assertEqual(event['mapped_cwd'],'/tmp/synthetic-workflow/tasks')

    def test_path_map_can_roll_up_jail_worktree_after_workspace_remap(self):
        nested=self.repo/'worktree'; nested.mkdir(); (nested/'.git').write_text('gitdir: ../.git/worktrees/example\n')
        row=claude(); row['cwd']='/workspace/worktree'
        self.source(rows=[row])
        found=discover([self.repo],native_roots={},path_maps={str(nested):str(self.repo)})
        self.collector.update(found)
        self.assertEqual(self.collector.events()[0]['project'],str(self.repo))

    def test_explicit_rollup_target_need_not_be_discovered(self):
        target=self.root/'undiscovered-main'
        row=claude(); row['cwd']='/workspace/tasks'
        self.source(rows=[row])
        found=discover([self.repo],native_roots={},path_maps={str(self.repo):str(target)})
        self.collector.update(found)
        event=self.collector.events()[0]
        self.assertEqual(event['project'],str(target))
        self.assertEqual(event['mapped_cwd'],str(target/'tasks'))

    def test_whitelist_duplicates_partial_and_privacy(self):
        a = claude(output=1)
        a['message']['content'] = 'SECRET PROMPT'
        a['message']['usage']['secret'] = 'SECRET PROMPT'
        self.source(rows=[a, claude(output=10), claude('msg_bdrk_b'),
                          dict(type='user', message=a['message']),
                          dict(type='custom', data=a), claude('synthetic', output=0)])
        self.update()
        events = self.collector.events()
        self.assertEqual(len(events), 3)
        self.assertEqual(sorted(e['tokens']['output'] for e in events), [0, 10, 10])
        self.assertNotIn(b'SECRET PROMPT', self.db.read_bytes())
        self.assertEqual(self.update()['lines_read'], 0)
    def test_incremental_partial_utf8_and_rewrite(self):
        p = self.source(rows=[claude()])
        self.update()
        payload = json.dumps(claude('msg_bdrk_b'), ensure_ascii=False).encode()
        with p.open('ab') as f: f.write(payload[:80])
        self.assertEqual(self.update()['lines_read'], 0)
        with p.open('ab') as f: f.write(payload[80:]+b'\n')
        self.assertEqual(self.update()['lines_read'], 1)
        self.assertEqual(len(self.collector.events()), 2)
        p.write_text(json.dumps(claude('msg_bdrk_c'))+'\n')
        self.update()
        self.assertEqual([e['response_id'] for e in self.collector.events()], ['msg_bdrk_c'])
        p.write_text(json.dumps(claude('msg_bdrk_d'))+'\n')
        self.update()
        self.assertEqual(self.collector.events()[0]['response_id'], 'msg_bdrk_d')
        p.unlink()
        p.write_text(json.dumps(claude('msg_bdrk_e'))+'\n')
        self.update()
        self.assertEqual(self.collector.events()[0]['response_id'], 'msg_bdrk_e')
    def test_pi_lineage_children_collision_auxiliary_errors(self):
        parent = self.source('pi', 'parent.jsonl', [header(), pi()])
        self.source('pi', 'fork.jsonl', [header('fork', parentSession=str(parent)), pi(), pi('new')])
        self.source('pi', 'children/run-0/session.jsonl', [header('child'), pi(),
                    dict(type='compaction', id='compact', timestamp=STAMP, usage=dict(input=3, output=4, cacheRead=0, cacheWrite=0)),
                    pi('failed', stopReason='error')])
        self.update()
        events = self.collector.events()
        self.assertEqual(len(events), 5)
        self.assertEqual(sum(e['tokens']['output'] for e in events), 44)
        aux = next(e for e in events if e['kind']=='compaction')
        self.assertIsNone(aux['model'])
        self.assertIn('provider-unknown', price_event(aux)['reasons'])
    def test_malformed_missing_header_and_missing_source(self):
        p = self.source('pi', rows=[pi(id=None)])
        with p.open('ab') as f: f.write(b'not-json\n')
        result = self.update()
        codes = {w['code'] for w in result['warnings']}
        self.assertTrue({'malformed-line','missing-session-header','dedupe-unverified'} <= codes)
        p.unlink()
        result = self.update()
        self.assertIn('stale-source', {w['code'] for w in result['warnings']})
        self.assertEqual(len(self.collector.events()), 1)
    def test_unreadable_source_preserves_explicit_stale_fact(self):
        from unittest.mock import patch
        p=self.source(rows=[claude()]); self.update()
        actual_open=open
        def denied(path,*args,**kwargs):
            if str(path)==str(p):raise PermissionError('synthetic denied source')
            return actual_open(path,*args,**kwargs)
        d=discover([self.root],native_roots={})
        with patch('builtins.open',side_effect=denied):result=self.collector.update(d)
        self.assertTrue({'unreadable-source','stale-source'}<={w['code'] for w in result['warnings']})
        self.assertEqual(len(self.collector.events()),1)
        self.assertIn('stale-source',self.collector.events()[0]['warnings'])
        self.assertNotIn('stale-source',{w['code'] for w in self.update()['warnings']})
    def test_empty_discovery_reports_unknown_coverage(self):
        result=self.collector.update(discover([],native_roots={}))
        self.assertIn('no-history-sources',{w['code'] for w in result['warnings']})
        r=build_report([],coverage=result,now=datetime(2026,10,8,13,tzinfo=timezone.utc))
        self.assertTrue(r['today']['partial']); self.assertIsNone(r['today']['cost_usd'])
    def test_writer_lock_and_persistent_coverage(self):
        self.source(rows=[claude()])
        other=Collector(self.db,timeout=0)
        self.collector.db.execute('BEGIN IMMEDIATE')
        try:
            with self.assertRaises(sqlite3.OperationalError):other.update(discover([self.root],native_roots={}))
        finally:
            self.collector.db.execute('ROLLBACK'); other.close()
        result=self.update(); self.assertEqual(self.collector.coverage(),result)
        self.assertEqual(self.db.stat().st_mode & 0o777,0o600)
    def test_unsupported_version_and_native_only_unknown_project(self):
        p=self.source('pi',rows=[dict(type='session',id='a',version=99),pi()])
        d=discover([],native_roots={'pi':[p.parent]}); result=self.collector.update(d)
        self.assertIn('unsupported-session-version',{w['code'] for w in result['warnings']})
        self.assertIsNone(self.collector.events()[0]['project'])
    def test_inherit_claude_subagent_project(self):
        nested=self.repo/'nested'; (nested/'.git').mkdir(parents=True)
        a=claude(); a['cwd']='/workspace/nested'
        b=claude('msg_bdrk_child'); b.pop('cwd')
        self.source(rows=[a]); self.source(name='subagents/run/a.jsonl',rows=[b])
        self.update(); self.assertTrue(all(e['project']==str(nested) for e in self.collector.events()))
    def test_cursor_transaction_rolls_back(self):
        self.source(rows=[claude()])
        self.collector.db.execute("CREATE TRIGGER fail BEFORE INSERT ON observations BEGIN SELECT RAISE(ABORT,'probe'); END")
        with self.assertRaises(sqlite3.IntegrityError): self.update()
        self.assertEqual(self.collector.db.execute('SELECT count(*) FROM files').fetchone()[0], 0)
        self.collector.db.execute('DROP TRIGGER fail')
        self.assertEqual(self.update()['lines_read'], 1)
    def test_discovery_worktrees_nested_alias_mapping(self):
        (self.repo/'nested').mkdir()
        (self.repo/'nested/.git').write_text('gitdir: elsewhere')
        p = self.source(rows=[claude()])
        native = self.root/'native'; native.mkdir()
        (native/'copy.jsonl').symlink_to(p)
        (self.root/'loop').symlink_to(self.root, target_is_directory=True)
        d = discover([self.root], native_roots={'claude':[native]})
        self.assertEqual(len(d.sources), 1)
        self.assertEqual(len(d.sources[0].aliases), 2)
        self.assertIn(str(self.repo/'nested'), d.repositories)
        self.collector.update(d)
        self.assertEqual(self.collector.events()[0]['project'], str(self.repo))
    def test_cross_project_copies_and_conflicts(self):
        self.source(rows=[claude(output=9), claude(output=2)])
        other = self.root/'other'; (other/'.git').mkdir(parents=True)
        b = other/'.yolo/home/claude/projects'; b.mkdir(parents=True)
        (b/'a.jsonl').write_text(json.dumps(claude(output=9))+'\n')
        self.update()
        e = self.collector.events()[0]
        self.assertEqual(e['tokens']['output'], 9)
        self.assertIn('project-conflict', e['warnings'])
        self.assertIn('snapshot-counter-decrease', e['warnings'])
    def test_inherit_child_cwd(self):
        nested=self.repo/'nested'; (nested/'.git').mkdir(parents=True)
        parent=self.source('pi','a.jsonl',[header('p',cwd='/workspace/nested'), pi()])
        self.source('pi','child/session.jsonl',[header('child',cwd=None,parentSession=str(parent)),pi('child-use')])
        self.update()
        self.assertEqual(len(self.collector.events()),2)
        self.assertTrue(all(e['project']==str(nested) for e in self.collector.events()))
    def test_pi_updated_fact_and_unrelated_short_ids(self):
        a=pi(); b=pi(output_dummy=None); b['message']['usage']['output']=20
        b['timestamp']='2026-10-08T12:00:01Z'
        self.source('pi','a.jsonl',[header('s'),a,b])
        self.source('pi','b.jsonl',[header('other'),a])
        self.update()
        self.assertEqual(len(self.collector.events()),2)
        conflicted=next(e for e in self.collector.events() if e['session_id']=='s')
        self.assertEqual(conflicted['tokens']['output'],20)
        self.assertIn('snapshot-usage-conflict',conflicted['warnings'])
    def test_disconnected_copy_warning(self):
        self.source('pi','a.jsonl',[header('s'),pi()])
        self.source('pi','b.jsonl',[header('copy',parentSession='/missing/a.jsonl'),pi()])
        self.update()
        self.assertEqual(len(self.collector.events()),1)
        self.assertIn('dedupe-copy-unverified',self.collector.events()[0]['warnings'])
    def test_auxiliary_explicit_usage_and_branch_summary(self):
        rows=[header(),dict(type='usage',id='warm',timestamp=STAMP,kind='cache_warm',
            provider='amazon-bedrock',model='global.openai.gpt-6-luna',usage=dict(input=0,output=0,cacheRead=0,cacheWrite=10)),
            dict(type='branch_summary',id='sum',timestamp=STAMP,usage=dict(input=2,output=3,cacheRead=0,cacheWrite=0))]
        self.source('pi',rows=rows); self.update()
        self.assertEqual(len(self.collector.events()),2)
        warm=next(e for e in self.collector.events() if e['kind']=='usage')
        self.assertEqual(price_event(warm,mode='as_of_current_rates')['cost_usd'],'0.00000125')
    def test_error_zero_and_nonzero_diagnostics(self):
        a=pi('zero',stopReason='error'); a['message']['usage']=dict(input=0,output=0,cacheRead=0,cacheWrite=0)
        self.source('pi',rows=[header(),a,pi('paid',stopReason='aborted')]); result=self.update()
        self.assertIn('failed-or-aborted-response',{w['code'] for w in result['warnings']})
        r=build_report(self.collector.events(),now=datetime(2026,10,8,13,tzinfo=timezone.utc),mode='as_of_current_rates')
        self.assertEqual(r['today']['events'],1); self.assertEqual(r['today']['zero_usage_events'],1)
        self.assertTrue(r['today']['partial'])
    def test_utf8_tail_and_full_scan(self):
        p=self.source(rows=[claude()]); self.update()
        b=claude('msg_bdrk_unicode'); b['message']['content']='\u00e9'
        payload=json.dumps(b,ensure_ascii=False).encode(); cut=payload.index(b'\xc3')+1
        with p.open('ab') as f:f.write(payload[:cut])
        result=self.update(); self.assertEqual(result['lines_read'],0)
        self.assertIn('incomplete-tail',{w['code'] for w in result['warnings']})
        with p.open('ab') as f:f.write(payload[cut:]+b'\n')
        self.assertEqual(self.update()['lines_read'],1)
        self.assertEqual(self.update(full=True)['lines_read'],2)
        self.assertEqual(len(self.collector.events()),2)
    def test_missing_broken_sources_and_numeric_corruption(self):
        p=self.source(rows=[claude()]); (p.parent/'broken.jsonl').symlink_to('/definitely/missing/fixture')
        d=discover([self.root/'missing',self.root],native_roots={'pi':[self.root/'missing-pi']})
        self.assertTrue({'missing-root','unreadable-source'}<={w['code'] for w in d.warnings})
        bad=claude('msg_bdrk_nan'); bad['message']['usage']['output_tokens']=float('nan')
        with p.open('a') as f:f.write(json.dumps(bad)+'\n')
        self.collector.update(d)
        self.assertEqual(len(self.collector.events()),2)
        self.assertIn('missing-token-count',next(e for e in self.collector.events() if e['response_id']=='msg_bdrk_nan')['warnings'])
    def test_hardlink_alias_scan_once_and_reopen(self):
        import os
        p=self.source('pi',rows=[header(),pi()])
        native=self.root/'native'; native.mkdir(); os.link(p,native/'a.jsonl')
        d=discover([self.root],native_roots={'pi':[native]})
        self.assertEqual(len(d.sources),1)
        self.assertEqual(self.collector.update(d)['lines_read'],2)
        self.collector.close(); self.collector=Collector(self.db)
        self.assertEqual(self.collector.update(d)['lines_read'],0)
        self.assertEqual(self.collector.events()[0]['project'],str(self.repo))
    def test_no_id_distinct_offsets_and_alias_attribution(self):
        a=claude(id=None); self.source(rows=[a,a]); self.update()
        self.assertEqual(len(self.collector.events()),2)
        self.assertTrue(all('dedupe-unverified' in e['warnings'] for e in self.collector.events()))
    def test_native_path_maps_and_default_sources_bounded(self):
        native=self.root/'home/.claude/projects'; native.mkdir(parents=True)
        (native/'a.jsonl').write_text(json.dumps(claude())+'\n')
        (self.root/'home/auth.json').write_text('not read')
        d=discover([],home=self.root/'home',path_maps={'/workspace':str(self.repo)})
        self.collector.update(d)
        self.assertEqual(self.collector.events()[0]['project'],str(self.repo))
    def test_metadata_conflict_not_priced(self):
        a=claude(); b=claude(); b['message']['model']='claude-sonnet-5-5'
        self.source(rows=[a,b]); self.update(); e=self.collector.events()[0]
        p=price_event(e,mode='as_of_current_rates',assumptions=[{'values':{'route':'global'}}])
        self.assertIsNone(p['cost_usd']); self.assertIn('usage-snapshot-conflict',p['reasons'])


class PricingTest(unittest.TestCase):
    def event(self, raw=None, model='global.openai.gpt-6.1-sol', tier='standard'):
        raw = raw or dict(input=2, output=10, cacheRead=0, cacheWrite=0)
        return dict(provider='amazon-bedrock', model=model, api='bedrock-converse-stream',
                    tier=tier, route=None, timestamp=STAMP, schema='pi-normalized', raw_usage=raw,
                    tokens=normalize_usage(raw, 'pi-normalized')[0], warnings=[])
    def test_zero_aggregate_with_nonzero_cache_subtotal_is_unpriced(self):
        cases=[('pi-normalized',dict(input=0,output=0,cacheRead=0,cacheWrite=0,cacheWrite1h=10)),
               ('claude-messages',dict(input_tokens=0,output_tokens=0,cache_read_input_tokens=0,
                  cache_creation_input_tokens=0,cache_creation={'ephemeral_5m_input_tokens':10,'ephemeral_1h_input_tokens':0})),
               ('converse',dict(inputTokens=0,outputTokens=0,cacheReadInputTokens=0,cacheWriteInputTokens=0,
                  cacheDetails=[{'ttl':'5m','inputTokens':10}]))]
        for schema,raw in cases:
            with self.subTest(schema=schema):
                tokens,reasons=normalize_usage(raw,schema)
                self.assertIn('cache-write-split-invalid',reasons)
                event=self.event(); event.update(schema=schema,raw_usage=raw,tokens=tokens)
                priced=price_event(event,mode='as_of_current_rates')
                self.assertEqual(priced['status'],'unpriced')
                self.assertIn('cache-write-split-invalid',priced['reasons'])
                self.assertIsNone(priced['cost_usd'])
                if schema=='pi-normalized': raw['cacheWrite1h']=0
                elif schema=='claude-messages': raw['cache_creation']['ephemeral_5m_input_tokens']=0
                else: raw['cacheDetails'][0]['inputTokens']=0
                event.update(raw_usage=raw)
                self.assertEqual(price_event(event,mode='as_of_current_rates')['status'],'zero-usage')

    def test_schemas_and_invalid_counts(self):
        t, w = normalize_usage(dict(inputTokens=2, outputTokens=10, cacheReadInputTokens=8, cacheWriteInputTokens=0), 'converse')
        self.assertEqual(t['input'],2)
        t, w = normalize_usage(dict(input_tokens=10, output_tokens=2,input_tokens_details={'cached_tokens':8}), 'responses')
        self.assertEqual(t['input'],2)
        self.assertEqual(t['cache_read'],8)
        t, w = normalize_usage(dict(input_tokens=10, output_tokens=2,input_tokens_details={'cached_tokens':-1}), 'responses')
        self.assertIsNone(t['cache_read'])
        self.assertIn('invalid-token-count',w)
        self.assertNotIn('missing-token-count',w)
        t, w = normalize_usage(dict(input_tokens=10, output_tokens=2,input_tokens_details={}), 'responses')
        self.assertIsNone(t['cache_read'])
        self.assertIn('missing-token-count',w)
        from discovery import project_for
        proj, mapped = project_for('/workspace/app/sub', None, [], {'/workspace/app/': '/host/app'})
        self.assertEqual(mapped, '/host/app/sub')
        self.assertEqual(proj, '/host/app')
        t, w = normalize_usage(dict(input=1, output=-1, cacheRead=0, cacheWrite=0),'pi-normalized')
        self.assertIn('invalid-token-count',w)
        e=self.event(dict(input=1,output=2,cacheRead=0,cacheWrite=3,cacheWrite1h=4))
        self.assertIn('cache-write-split-invalid',price_event(e,mode='as_of_current_rates')['reasons'])
    def test_threshold_write_once_route_and_ultrafast(self):
        short=self.event(dict(input=0,output=100,cacheRead=0,cacheWrite=272000))
        long=self.event(dict(input=0,output=100,cacheRead=0,cacheWrite=272001))
        a=price_event(short,mode='as_of_current_rates'); b=price_event(long,mode='as_of_current_rates')
        self.assertEqual(a['cost_usd'],'0.681')
        self.assertEqual(b['cost_usd'],'1.361505')
        geo=price_event(self.event(model='us.openai.gpt-6.1-sol'),mode='as_of_current_rates')
        self.assertEqual(geo['cost_usd'],'0.0001144')
        self.assertIsNone(price_event(self.event(tier='flex'),mode='as_of_current_rates')['cost_usd'])
        astra=price_event(self.event(model='global.openai.gpt-6-astra',tier='ultrafast'),mode='as_of_current_rates')
        self.assertEqual(astra['cost_usd'],'0.00312')
    def test_pi_one_hour_zero_does_not_force_gpt_five_minutes(self):
        e=self.event(dict(input=0,output=0,cacheRead=0,cacheWrite=100,cacheWrite1h=0))
        p=price_event(e,mode='as_of_current_rates')
        self.assertEqual(p['cost_usd'],'0.00025')
        self.assertIn('cache-ttl-inferred-non-1h-supported-duration',p['notes'])
    def test_mixed_ttl_unknowns_and_sonnet_version(self):
        e=self.event(dict(input=0,output=0,cacheRead=0,cacheWrite=100,cacheWrite1h=40),model='global.anthropic.claude-opus-5-5')
        p=price_event(e,mode='as_of_current_rates')
        self.assertEqual(p['cost_usd'],'0.00062')
        e['raw_usage'].pop('cacheWrite1h'); e['tokens']=normalize_usage(e['raw_usage'],'pi-normalized')[0]
        p=price_event(e,mode='as_of_current_rates')
        self.assertIsNone(p['cost_usd']); self.assertIn('cache-ttl-unknown',p['reasons'])
        son=self.event(dict(input=0,output=0,cacheRead=1000000,cacheWrite=0),model='global.anthropic.claude-sonnet-5-5')
        son['timestamp']='2026-10-07T12:00:00Z'
        p=price_event(son)
        self.assertEqual(p['cost_usd'],'0.1'); self.assertIn('sonnet-cutover-UTC-date-assumption',p['notes'])
        son['timestamp']='2026-10-06T12:00:00Z'
        self.assertIn('historical-rate-start-unverified',price_event(son)['reasons'])
        self.assertEqual(price_event(son,mode='as_of_current_rates')['cost_usd'],'0.1')
    def test_unknown_route_provider_tier_and_nonbedrock(self):
        e=self.event(model='claude-opus-5-5')
        self.assertIn('route-unknown',price_event(e,mode='as_of_current_rates')['reasons'])
        e['provider']='anthropic'; self.assertEqual(price_event(e)['status'],'excluded')
        e['provider']=None; self.assertIn('provider-unknown',price_event(e)['reasons'])
        e=self.event(model='global.moonshotai.kimi-k3',tier=None)
        self.assertIn('tier-unknown',price_event(e,mode='as_of_current_rates')['reasons'])
        e['tier']='flex'
        self.assertEqual(price_event(e,mode='as_of_current_rates')['cost_usd'],'0.000078')
    def test_resolved_tier_precedence_and_invalid_assumption(self):
        e=self.event(model='global.moonshotai.kimi-k3',tier='standard')
        e['tier_resolved']='flex'
        self.assertEqual(price_event(e,mode='as_of_current_rates')['cost_usd'],'0.000078')
        with self.assertRaises(ValueError):price_event(e,assumptions=[{'from':'not-a-time','values':{}}])
    def test_claude_and_converse_ttl_splits(self):
        raw=dict(input_tokens=2,output_tokens=10,cache_read_input_tokens=8,cache_creation_input_tokens=100,
                 cache_creation={'ephemeral_5m_input_tokens':60,'ephemeral_1h_input_tokens':40})
        t,w=normalize_usage(raw,'claude-messages'); self.assertEqual(t['context_input'],110); self.assertEqual(w,[])
        raw=dict(inputTokens=2,outputTokens=10,cacheReadInputTokens=8,cacheWriteInputTokens=100,
                 cacheDetails=[{'ttl':'5m','inputTokens':60},{'ttl':'1h','inputTokens':40}])
        t,w=normalize_usage(raw,'converse'); self.assertEqual(t['writes'],{'5m':60,'1h':40}); self.assertEqual(w,[])
    def test_missing_context_and_price_interval(self):
        e=self.event(dict(input=2,output=10,cacheRead=0))
        p=price_event(e,mode='as_of_current_rates')
        self.assertIn('context-band-unknown',p['reasons']); self.assertIsNone(p['cost_usd'])
        catalog=load_catalog()
        catalog['entries']=[row for row in catalog['entries'] if not row.get('effective_before')]
        for row in catalog['entries']:row['effective_from']='2026-10-01'
        e=self.event(); self.assertEqual(price_event(e,catalog)['cost_usd'],'0.000104')
        e['timestamp']='2026-09-01T00:00:00Z'; self.assertIn('effective-rate-unknown',price_event(e,catalog)['reasons'])
    def test_scoped_assumptions_and_unknown_model(self):
        e=self.event(model='claude-opus-5-5'); e.update(project='/p',agent='claude')
        assumptions=[{'match':{'project':'/p'},'from':'2026-10-01','before':'2026-11-01','values':{'route':'global'}}]
        p=price_event(e,mode='as_of_current_rates',assumptions=assumptions)
        self.assertEqual(p['cost_usd'],'0.000208'); self.assertIn('user-assumption:route',p['notes'])
        e['project']='/other'; self.assertIn('route-unknown',price_event(e,mode='as_of_current_rates',assumptions=assumptions)['reasons'])
        e=self.event(model='global.anthropic.claude-unknown-1'); self.assertIn('model-price-unknown',price_event(e)['reasons'])
    def test_cache_unknown_known_component_subtotal(self):
        e=self.event(dict(input=100,output=100,cacheRead=0,cacheWrite=100),model='global.anthropic.claude-opus-5-5')
        p=price_event(e,mode='as_of_current_rates')
        self.assertIsNone(p['cost_usd']); self.assertEqual(p['known_cost_usd'],'0.0024')
    def test_best_available_uses_dated_rates_without_blocking_unknown_start(self):
        e=self.event()
        p=price_event(e,mode='best_available')
        self.assertEqual(p['status'],'priced')
        self.assertIn('effective-start-unverified-list-estimate',p['notes'])
        son=self.event(dict(input=0,output=0,cacheRead=1000000,cacheWrite=0),model='global.anthropic.claude-sonnet-5-5')
        son['timestamp']='2026-10-06T12:00:00Z'
        self.assertEqual(price_event(son,mode='best_available')['cost_usd'],'0.2')
        son['timestamp']='2026-10-08T12:00:00Z'
        self.assertEqual(price_event(son,mode='best_available')['cost_usd'],'0.1')

    def test_reprice_without_raw_mutation(self):
        catalog=load_catalog(); e=self.event(); before=copy.deepcopy(e)
        one=price_event(e,catalog,mode='as_of_current_rates')
        for row in catalog['entries']:
            if row['model']=='openai.gpt-6.1-sol': row['output']='20'
        two=price_event(e,catalog,mode='as_of_current_rates')
        self.assertNotEqual(one['cost_usd'],two['cost_usd']); self.assertEqual(e,before)

    def test_effective_window_sub_day_cutover(self):
        raw=dict(input=0,output=100,cacheRead=0,cacheWrite=272001)
        for ts, want_cost in (
            ('2026-11-05T17:59:59Z', '0.6810025'),
            ('2026-11-05T18:00:00Z', '1.361505'),
            ('2026-11-05T20:00:00Z', '1.361505'),
        ):
            e=self.event(raw, model='global.openai.gpt-6.1-sol')
            e['timestamp']=ts
            p=price_event(e, mode='best_available')
            self.assertEqual(p['cost_usd'], want_cost, f'{ts}: {p}')

class ReportTest(unittest.TestCase):
    def test_windows_dst_unknown_and_breakdowns(self):
        e=PricingTest().event(); e.update(project='/p',agent='pi',event_id='x')
        e['timestamp']='2026-11-01T05:30:00Z'
        late=copy.deepcopy(e); late['timestamp']='2026-11-01T06:30:00Z'
        now=datetime(2026,11,1,7,0,tzinfo=timezone.utc)
        r=build_report([e,late],now=now,timezone_name='America/New_York',mode='as_of_current_rates')
        self.assertEqual(r['today']['events'],2)
        self.assertEqual(r['last_hour']['events'],1)
        self.assertEqual(len(r['daily']),7)
        self.assertEqual(r['month_to_date']['events'],2)
        self.assertEqual(r['today']['by_project']['/p']['events'],2)
        late['provider']=None
        r=build_report([e,late],now=now,mode='as_of_current_rates')
        self.assertTrue(r['today']['partial']); self.assertIsNone(r['today']['cost_usd'])
        self.assertEqual(r['today']['unpriced_events'],1)
    def test_inclusive_start_exclusive_now_and_zero_dates(self):
        e=PricingTest().event(); e.update(project='/p',agent='pi',event_id='x')
        now=datetime(2026,10,8,13,tzinfo=timezone.utc)
        e['timestamp']='2026-10-08T12:00:00Z'; future=copy.deepcopy(e); future['timestamp']=now.isoformat()
        r=build_report([e,future],now=now,mode='as_of_current_rates')
        self.assertEqual(r['last_hour']['events'],1); self.assertEqual(r['today']['events'],1)
        self.assertEqual([d['events'] for d in r['daily']],[0,0,0,0,0,0,1])
    def test_midnight_half_open_and_unknown_time(self):
        e=PricingTest().event(); e.update(project='/p',agent='pi',event_id='x')
        now=datetime(2026,10,1,tzinfo=timezone.utc)
        e['timestamp']='2026-09-30T23:59:59Z'
        bad=copy.deepcopy(e); bad['timestamp']=None
        r=build_report([e,bad],now=now,mode='as_of_current_rates')
        self.assertEqual(r['today']['events'],0)
        self.assertEqual(r['month_to_date']['events'],0)
        self.assertEqual(r['last_hour']['events'],1)
        self.assertEqual(r['undated_events'],1)

if __name__=='__main__': unittest.main()
