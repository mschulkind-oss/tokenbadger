"""Native indexed engine differential tests against the usage-only Python oracle.

Builds a static fixture harness, never opens real histories or Python DBs in Go.
"""
import json
import os
from pathlib import Path
import random
import subprocess
import sys
import tempfile
import unittest
from datetime import date, datetime, timezone

ROOT = Path(__file__).resolve().parents[1]
ENGINE = ROOT / 'engines/bedrock-spend'
sys.path.insert(0, str(ENGINE))
from core import Collector
from discovery import discover
from pricing import load_catalog, price_event
from reporting import build_report
from cli import date_range_report
from test_bedrock_spend import claude, pi, header

NOW = datetime(2026, 10, 8, 12, 30, tzinfo=timezone.utc)

class NativeParityTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build = tempfile.TemporaryDirectory()
        cls.binary = Path(cls.build.name) / 'spend-api'
        subprocess.run(['go', 'build', '-o', str(cls.binary), './cmd/spend-api'],
                       cwd=ENGINE, check=True,
                       env=dict(os.environ, CGO_ENABLED='0'))
        cls.cli_binary = Path(cls.build.name) / 'bedrock-spend'
        subprocess.run(['go', 'build', '-o', str(cls.cli_binary), './cmd/bedrock-spend'],
                       cwd=ENGINE, check=True,
                       env=dict(os.environ, CGO_ENABLED='0'))
    @classmethod
    def tearDownClass(cls):
        cls.build.cleanup()
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)
        self.repo = self.root / 'repo'
        (self.repo / '.git').mkdir(parents=True)
        self.paths = {}
        self.source_identities = {}
        self.oracle = Collector(self.root / 'python.sqlite')
        self.database = self.root / 'go.sqlite'
        self.maps = {}
    def tearDown(self):
        self.oracle.close()
        self.tmp.cleanup()
    def source(self, agent, name, rows):
        suffix = 'claude/projects' if agent == 'claude' else 'pi/agent/sessions'
        p = self.repo / '.yolo/home' / suffix / name
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(''.join(json.dumps(r) + '\n' for r in rows))
        self.paths[name] = p
        self.source_identities[str(p)] = (agent, str(self.repo))
        return p
    def assert_shared_events(self, native, expected):
        # The legacy oracle predates these two fields. Validate physical source
        # identity independently before comparing every shared accounting field.
        shared = []
        for event in native:
            projected = dict(event)
            projected['provenance'] = []
            for provenance in event['provenance']:
                self.assertIn(provenance['path'], self.source_identities)
                agent, workspace = self.source_identities[provenance['path']]
                self.assertIn('physical_agent', provenance)
                self.assertIn('source_workspace', provenance)
                self.assertEqual(provenance['physical_agent'], agent)
                self.assertEqual(provenance['source_workspace'], workspace)
                entry = dict(provenance)
                del entry['physical_agent']
                del entry['source_workspace']
                projected['provenance'].append(entry)
            shared.append(projected)
        self.assertEqual(shared, expected)

    def compare(self, *, full=False, mode='best_available', catalog=None, assumptions=(),
                timezone_name='UTC', now=NOW, filters=None, from_date=None, to_date=None):
        d = discover([self.repo], native_roots={}, path_maps=self.maps)
        coverage = self.oracle.update(d, full=full)
        events = self.oracle.events()
        query = dict(Now=now.isoformat(), Timezone=timezone_name, Mode=mode,
                     Assumptions=list(assumptions))
        if catalog:
            import base64
            query['Catalog'] = base64.b64encode(json.dumps(catalog).encode()).decode()
        filters = filters or {}
        query.update(filters)
        if from_date:
            query.update(FromDate=from_date, ToDate=to_date)
        request = dict(Database=str(self.database), Options=dict(Workers=4),
                       SourceConfig=dict(WorkspaceRoots=[str(self.repo)], NativeRoots={},
                                         PathMaps=self.maps), Query=query, Full=full, Inspect=True)
        p = subprocess.run([str(self.binary)], input=json.dumps(request), text=True,
                           capture_output=True, check=True)
        native = json.loads(p.stdout)
        self.assert_shared_events(native['events'], events)
        expected_prices = {e['event_id']: price_event(e, catalog=catalog, mode=mode,
                                                     assumptions=assumptions) for e in events}
        self.assertEqual(native['prices'], expected_prices)
        def included(e):
            return all(not values or e.get(field) in values
                       for field, values in [('project', filters.get('Projects', [])),
                                             ('agent', filters.get('Agents', [])),
                                             ('model', filters.get('Models', []))])
        filtered = [e for e in events if included(e)]
        expected = build_report(filtered, now=now, timezone_name=timezone_name,
                                catalog=catalog, mode=mode, assumptions=assumptions,
                                coverage=coverage)
        if from_date:
            expected_range = date_range_report(filtered, date.fromisoformat(from_date),
                date.fromisoformat(to_date), timezone_name, catalog, mode, assumptions, coverage)
            # Core exposes the indexed window; CLI adds these envelope-only fields.
            for key in ('from_date', 'to_date', 'undated_events_outside_range'):
                expected_range.pop(key)
            expected['date_range'] = expected_range
        self.assertEqual(native['report'], expected)
        return native
    def test_shared_events_rejects_corrupt_provenance_and_accounting(self):
        path = self.source('pi', 'parent.jsonl', [header(), pi()])
        provenance = dict(path=str(path), offset=1, aliases=[], project=str(self.repo),
                          cwd=None, mapped_cwd=None, stale=False)
        expected = [dict(event_id='synthetic', input_tokens=7, provenance=[provenance])]
        native = json.loads(json.dumps(expected))
        native[0]['provenance'][0].update(physical_agent='pi', source_workspace=str(self.repo))
        self.assert_shared_events(native, expected)
        for field, value in [('physical_agent', 'claude'), ('source_workspace', 'other'),
                             ('path', 'unregistered'), ('offset', 99)]:
            broken = json.loads(json.dumps(native))
            broken[0]['provenance'][0][field] = value
            with self.assertRaises(AssertionError, msg=field):
                self.assert_shared_events(broken, expected)
        broken = json.loads(json.dumps(native))
        broken[0]['input_tokens'] = 8
        with self.assertRaises(AssertionError):
            self.assert_shared_events(broken, expected)
        for field in ['physical_agent', 'source_workspace']:
            broken = json.loads(json.dumps(native))
            del broken[0]['provenance'][0][field]
            with self.assertRaises(AssertionError, msg=field):
                self.assert_shared_events(broken, expected)

    def test_parent_fork_provenance_uses_physical_registered_sources(self):
        parent = self.source('pi', 'parent.jsonl', [header('parent'), pi()])
        fork = self.source('pi', 'fork.jsonl',
                           [header('fork', parentSession=str(parent)), pi()])
        native = self.compare()
        provenance = [p for event in native['events'] for p in event['provenance']]
        self.assertEqual({p['path'] for p in provenance}, {str(parent), str(fork)})
        for p in provenance:
            self.assertEqual(p['physical_agent'], 'pi')
            self.assertEqual(p['source_workspace'], str(self.repo))

    def test_complete_cli_date_range_contract_filters_undated_and_dst(self):
        for index, (stamp, day) in enumerate([
                ('2026-03-08T07:30:00Z', '2026-03-08'),
                ('2026-11-01T06:30:00Z', '2026-11-01')]):
            row = pi('dated')
            row['timestamp'] = stamp
            row['message'].pop('timestamp')
            unknown = pi('undated')
            unknown.pop('timestamp')
            unknown['message'].pop('timestamp')
            zero = pi('undated-zero')
            zero['message']['usage'] = dict(input=0, output=0, cacheRead=0, cacheWrite=0)
            zero.pop('timestamp')
            zero['message'].pop('timestamp')
            excluded = pi('undated-excluded')
            excluded['message']['provider'] = 'not-bedrock'
            excluded.pop('timestamp')
            excluded['message'].pop('timestamp')
            self.source('pi', 'range.jsonl', [header(), row, unknown, zero, excluded])
            common = ['report', '--root', str(self.repo), '--no-native', '--format', 'json',
                      '--now', stamp, '--timezone', 'America/New_York',
                      '--mode', 'as_of_current_rates', '--agent', 'pi',
                      '--project', str(self.repo), '--model', 'global.openai.gpt-6.1-sol',
                      '--from', day, '--to', day]
            commands = [([str(self.cli_binary)], self.root / f'cli-go-{index}.sqlite'),
                        ([sys.executable, str(ENGINE / 'bedrock-spend-python')],
                         self.root / f'cli-python-{index}.sqlite')]
            payloads = []
            for command, database in commands:
                run = subprocess.run(command + common + ['--database', str(database)],
                                     text=True, capture_output=True, check=True)
                payload = json.loads(run.stdout)
                for warnings in (payload['coverage_warnings'], payload['scan']['warnings']):
                    warnings.sort(key=lambda value: json.dumps(value, sort_keys=True))
                payloads.append(payload)
            self.assertEqual(payloads[0], payloads[1])
            self.assertEqual(payloads[0]['date_range']['undated_events_outside_range'], 1)
            self.assertEqual(payloads[0]['date_range']['from_date'], day)
            self.assertEqual(payloads[0]['date_range']['to_date'], day)

    def test_malformed_suffix_and_extreme_epoch_parity(self):
        positive = pi('late')
        positive['message']['timestamp'] = 9223372036854775807
        negative = pi('early')
        negative['message']['timestamp'] = -9223372036854775808
        path = self.source('pi', 'invalid.jsonl', [header(), pi('valid'), positive])
        self.compare()
        with path.open('a') as out:
            out.write(json.dumps(negative) + '\n')
            for suffix in ['{}', 'garbage', ' true']:
                out.write(json.dumps(pi('bad-' + suffix)) + suffix + '\n')
            out.write(json.dumps(pi('whitespace')) + '  \t\n')
        self.compare()
        self.compare()

    def test_snapshots_forks_independent_children_and_deltas(self):
        a = claude(output=1)
        a['message']['content'] = 'NEVER PERSIST THIS PROMPT'
        self.source('claude', 'c.jsonl', [a, claude(output=10)])
        parent = self.source('pi', 'p.jsonl', [header(), pi()])
        self.source('pi', 'fork.jsonl', [header('fork', parentSession=str(parent)), pi(), pi('b')])
        self.source('pi', 'child.jsonl', [header('child'), pi()])
        self.source('pi', 'missing.jsonl', [header('missing', parentSession='absent'), pi()])
        first = self.compare()
        second = self.compare()
        for k in ['files_opened', 'files_hashed', 'bytes_read', 'requests_reselected',
                  'requests_repriced', 'observations_decoded']:
            self.assertEqual(second['scan'][k], 0, k)
        with self.paths['c.jsonl'].open('a') as f:
            f.write(json.dumps(claude('msg_bdrk_unique')) + '\n')
        delta = self.compare()
        self.assertEqual(delta['scan']['requests_reselected'], 1)
        self.assertEqual(delta['scan']['requests_repriced'], 1)
        self.assertEqual(delta['scan']['observations_decoded'], 1)
        self.assertNotIn(b'NEVER PERSIST THIS PROMPT', self.database.read_bytes())
        self.assertGreater(first['scan']['new_lines'], 0)
    def test_tail_rewrite_stale_restore_and_rotation(self):
        p = self.source('pi', 'p.jsonl', [header(), pi()])
        self.compare()
        payload = (json.dumps(pi('tail'), ensure_ascii=False) + '\n').encode()
        with p.open('ab') as f:
            f.write(payload[:45])
        self.compare()
        with p.open('ab') as f:
            f.write(payload[45:])
        self.compare()
        p.write_text(json.dumps(header()) + '\n' + json.dumps(pi('rewrite')) + '\n')
        self.compare()
        p.unlink()
        self.compare()
        self.source('pi', 'p.jsonl', [header(), pi('restored')])
        self.compare()
        old = p.with_suffix('.old')
        p.rename(old)
        self.source('pi', 'p.jsonl', [header(), pi('rotation')])
        self.compare()
    def test_catalog_assumptions_maps_modes_and_clock_without_ingest(self):
        self.source('pi', 'p.jsonl', [header(), pi()])
        self.compare()
        for mode in ['historical', 'as_of_current_rates', 'best_available']:
            result = self.compare(mode=mode)
            self.assertEqual(result['scan']['files_opened'], 0)
        c = load_catalog()
        for r in c['entries']:
            if r['model'] == 'openai.gpt-6.1-sol' and r['route'] == 'global':
                r['input'] = '2.000000000000000000001'
        self.compare(catalog=c)
        self.maps = {str(self.repo): str(self.root / 'mapped')}
        self.compare()
        for zone in ['America/New_York', 'Australia/Lord_Howe', 'UTC']:
            for now in [datetime(2026, 11, 1, 6, 30, tzinfo=timezone.utc),
                        datetime(2026, 10, 9, 0, 0, 1, tzinfo=timezone.utc)]:
                r = self.compare(timezone_name=zone, now=now)
                self.assertEqual(r['scan']['requests_reselected'], 0)
        self.compare(filters={'Agents': ['pi'], 'Models': ['global.openai.gpt-6.1-sol']})
    def test_parent_id_rewrite_cwd_removal_and_ambiguity(self):
        nested = self.repo / 'nested'
        (nested / '.git').mkdir(parents=True)
        p = self.source('pi', 'a-parent.jsonl', [header('parent'), pi()])
        self.source('pi', 'b-copy.jsonl', [header('copy', cwd=None, parentSession='parent'), pi()])
        self.compare()
        self.source('pi', 'a-parent.jsonl', [header('changed'), pi()])
        self.compare()
        self.source('pi', 'c-independent.jsonl', [header('independent'), pi()])
        self.compare()
        self.source('pi', 'c-independent.jsonl', [header('independent'), pi('different')])
        self.compare()
        a = claude('msg_bdrk_cwd'); a['cwd'] = '/workspace/nested'
        b = claude('msg_bdrk_subagent'); b.pop('cwd')
        self.source('claude', 'a.jsonl', [a])
        self.source('claude', 'subagents/b.jsonl', [b])
        self.compare()
        a['cwd'] = '/workspace'
        self.source('claude', 'a.jsonl', [a])
        self.compare()

    def test_nonfinite_numeric_projection_auxiliary_and_unknowns(self):
        a = claude('msg_bdrk_nan'); a['message']['usage']['output_tokens'] = float('nan')
        b = claude('msg_bdrk_unknown'); b['message']['usage'].pop('cache_creation_input_tokens')
        self.source('claude', 'c.jsonl', [a, b])
        self.source('pi', 'p.jsonl', [dict(type='session', id='s', cwd='/workspace', version=99),
            dict(type='branch_summary', id='summary', timestamp='2026-10-08T12:00:00Z',
                 usage=dict(input=2, output=3, cacheRead=0, cacheWrite=0)),
            pi('failed', stopReason='aborted')])
        self.compare()
        assumptions = [{'values': {'route': 'global', 'provider': 'amazon-bedrock',
                                   'model': 'global.openai.gpt-6.1-sol'},
                        'from': '2026-10-01', 'before': '2026-11-01'}]
        self.compare(assumptions=assumptions)

    def test_midnight_gap_skipped_date_historical_subminute_zones(self):
        for zone, now in [('America/Sao_Paulo', datetime(2018, 11, 4, 5, tzinfo=timezone.utc)),
                          ('Pacific/Apia', datetime(2011, 12, 31, 4, tzinfo=timezone.utc)),
                          ('Europe/Amsterdam', datetime(1900, 1, 2, 0, 15, tzinfo=timezone.utc))]:
            row = claude('msg_bdrk_old'); row['timestamp'] = now.isoformat()
            self.source('claude', 'old.jsonl', [row])
            self.compare(timezone_name=zone, now=now)

    def test_live_python_wal_database_is_refused_without_checkpoint(self):
        self.source('pi', 'p.jsonl', [header(), pi()])
        self.oracle.update(discover([self.repo], native_roots={}))
        db = self.root / 'python.sqlite'
        before = {suffix: Path(str(db) + suffix).read_bytes()
                  for suffix in ['', '-wal'] if Path(str(db) + suffix).exists()}
        request = dict(Database=str(db), SourceConfig=dict(WorkspaceRoots=[str(self.repo)]),
                       Query=dict(Now=NOW.isoformat()))
        p = subprocess.run([str(self.binary)], input=json.dumps(request), text=True,
                           capture_output=True)
        self.assertNotEqual(p.returncode, 0)
        self.assertIn('unsupported database', p.stderr)
        self.assertEqual(p.stdout, '')
        for suffix, content in before.items():
            self.assertEqual(Path(str(db) + suffix).read_bytes(), content, suffix)
        self.assertEqual(len(self.oracle.events()), 1)

    def test_randomized_snapshot_append_rewrite_delete_restore(self):
        rng = random.Random(9108)
        state = {f'{n}.jsonl': [claude(f'msg_bdrk_{n}', output=1)] for n in range(6)}
        for name, rows in state.items():
            self.source('claude', name, rows)
        self.compare()
        for _ in range(24):
            name = rng.choice(list(state))
            action = rng.choice(['append', 'rewrite', 'delete', 'restore'])
            if action == 'delete':
                self.paths[name].unlink(missing_ok=True)
            else:
                row = claude(f'msg_bdrk_{rng.randrange(9)}', output=rng.randrange(30))
                if action == 'append' and self.paths[name].exists():
                    state[name].append(row)
                else:
                    state[name] = [row]
                self.source('claude', name, state[name])
            self.compare()

if __name__ == '__main__':
    unittest.main()
