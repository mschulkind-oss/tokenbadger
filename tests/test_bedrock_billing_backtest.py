"""SYNTHETIC offline billing controls; never opens host or AWS data."""
from contextlib import closing
from decimal import Decimal
import csv
import os
import re
import sqlite3
import sys
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
ENGINE = ROOT / 'engines/bedrock-spend'
DATA = ENGINE / 'internal/backtest/testdata'

class LiteralUsageComparison(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.build.cleanup)
        cls.binary = Path(cls.build.name) / 'billing-backtest'
        subprocess.run(['go', 'build', '-o', str(cls.binary),
                        './cmd/billing-backtest'], cwd=ENGINE, check=True)

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.input = Path(self.temp.name) / 'input'
        shutil.copytree(DATA, self.input)
        self.output = Path(self.temp.name) / 'output'
        self.output.mkdir(mode=0o700)
        scope_bytes = (self.input / 'scope.json').read_bytes()
        estimate_path = self.input / 'estimate.json'
        estimate = json.loads(estimate_path.read_text())
        estimate['source']['scopeHash'] = hashlib.sha256(scope_bytes).hexdigest()
        estimate_path.write_text(json.dumps(estimate))
        for name in ('delivery-a.json', 'delivery-b.json'):
            path = self.input / name
            delivery = json.loads(path.read_text())
            original = self.input / delivery['manifest']['path']
            delivery['manifest']['sha256'] = hashlib.sha256(original.read_bytes()).hexdigest()
            for file in delivery['files']:
                payload = (self.input / file['path']).read_bytes()
                file['sha256'] = hashlib.sha256(payload).hexdigest()
                file['bytes'] = len(payload)
            path.write_text(json.dumps(delivery))

    def test_usage_only_usd_source_csv(self):
        p = subprocess.run([
            str(self.binary), 'compare', '--input-root', str(self.input),
            '--estimate', 'estimate.json', '--scope', 'scope.json',
            '--delivery', 'delivery-a.json', '--out-dir', str(self.output),
            '--out', 'a.json'], text=True, capture_output=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        result = json.loads((self.output / 'a.json').read_text())
        self.assertEqual(result['costBasis'], 'unblended-Usage-lines')
        self.assertEqual(result['sourcePrecision'], 'cur2-declared-double-csv-preserved')
        self.assertFalse(result['coverageComplete'])
        self.assertFalse(result['invoiceCoverageComplete'])
        cohort = result['cohorts'][0]
        usage = cohort['unblended']
        self.assertEqual(Decimal(usage['billedKnown']), Decimal('0.01485'))
        self.assertEqual(Decimal(usage['completeDelta']), Decimal('0'))
        self.assertEqual(Decimal(cohort['public']['billedKnown']), Decimal('0.01485'))
        self.assertEqual(Decimal(cohort['net']['billedKnown']), Decimal('0.013365'))
        self.assertEqual(Decimal(cohort['net']['completeDelta']), Decimal('-0.001485'))
        self.assertEqual(cohort['net']['relativeDelta'], '-0.100000')
        for meter in ('input', 'output', 'cacheRead', 'cacheWrite'):
            self.assertEqual(Decimal(cohort['meter'][meter]['completeDelta']), Decimal('0'))
        types = result['residuals']['byLineType']
        self.assertEqual(Decimal(types['Credit']['USD']), Decimal('-0.002'))
        self.assertEqual(Decimal(types['Tax']['USD']), Decimal('0.001'))
        self.assertIn('scope-unverified-assertion', result['flags'])
        self.assertNotIn('fake-account-a', p.stdout)
        self.assertNotIn('123456789012', json.dumps(result))
        self.assertEqual(
            Decimal('1') * Decimal('0.003') + Decimal('0.5') * Decimal('0.015')
            + Decimal('2') * Decimal('0.0003') + Decimal('1') * Decimal('0.00375'),
            Decimal('0.01485'))

    def compare(self, delivery='delivery-a.json', out='result.json', prior=None,
                estimate='estimate.json'):
        args = [str(self.binary), 'compare', '--input-root', str(self.input),
                '--scope', 'scope.json', '--estimate', estimate,
                '--out-dir', str(self.output), '--out', out]
        if delivery:
            args += ['--delivery', delivery]
        if prior:
            args += ['--prior', prior]
        p = subprocess.run(args, text=True, capture_output=True)
        result = json.loads((self.output / out).read_text()) if p.returncode == 0 else None
        return p, result

    def test_revision_pending_gzip_and_no_overwrite(self):
        p, pending = self.compare(None, 'pending.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(pending['billingState'], 'pending')
        self.assertIsNone(pending['cohorts'][0]['unblended']['completeDelta'])
        p, a = self.compare(out='a.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        shutil.copyfile(self.output / 'a.json', self.input / 'prior.json')
        p, b = self.compare('delivery-b.json', 'b.json', 'prior.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(b['cohorts'][0]['unblended']['billedKnown'], '0.01585')
        self.assertEqual(b['cohorts'][0]['net']['completeDelta'], '-0.000585')
        self.assertIn('revised', b['flags'])
        self.assertIn('0.001', b['revisionChange']['deltaChanges'].values())
        p, repeat = self.compare(out='repeat.json', prior='prior.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(repeat['revisionHash'], a['revisionHash'])
        self.assertNotIn('revised', repeat['flags'])
        p, variant = self.compare('delivery-variant.json', 'variant.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(variant['cohorts'], a['cohorts'])
        previous = (self.output / 'a.json').read_bytes()
        p, _ = self.compare(out='a.json')
        self.assertEqual(p.returncode, 1)
        self.assertEqual(p.stderr, 'output-exists\n')
        self.assertEqual(previous, (self.output / 'a.json').read_bytes())
        self.assertEqual((self.output / 'a.json').stat().st_mode & 0o777, 0o600)
        self.assertFalse(list(self.output.glob('.billing-*')))

    def mutate_usage(self, amounts=None, empty=False):
        delivery_path = self.input / 'delivery-a.json'
        delivery = json.loads(delivery_path.read_text())
        index = 0
        for item in delivery['files']:
            path = self.input / item['path']
            with path.open(newline='') as f:
                rows = list(csv.reader(f))
            header = rows[0]
            if empty:
                rows = rows[:1]
            elif amounts is not None:
                for row in rows[1:]:
                    if row[header.index('line_item_line_item_type')] == 'Usage':
                        row[header.index('line_item_unblended_cost')] = amounts[index]
                        index += 1
            with path.open('w', newline='') as f:
                csv.writer(f, lineterminator='\n').writerows(rows)
            payload = path.read_bytes()
            item.update(bytes=len(payload), sha256=hashlib.sha256(payload).hexdigest())
        delivery_path.write_text(json.dumps(delivery))

    def test_primary_unknown_and_offsetting_not_literal_zero_cli(self):
        cases = [('blank', ['', '', '', ''], 4, 'observed'),
                 ('mixed', ['0', '', '0', ''], 2, 'observed'),
                 ('offsetting', ['0.003', '-0.003', '0', '0'], 0, 'observed'),
                 ('zero', ['0', '0e2', '-0.000', '0.0'], 0, 'zero')]
        for name, amounts, missing, state in cases:
            with self.subTest(name=name):
                self.mutate_usage(amounts)
                p, result = self.compare(out=name + '.json')
                self.assertEqual(p.returncode, 0, p.stderr)
                self.assertEqual(p.stdout, 'completed receipts=1\n')
                self.assertEqual(p.stderr, '')
                self.assertEqual(result['billingState'], state)
                primary = result['cohorts'][0]['unblended']
                self.assertEqual(primary['missing'], missing)
                self.assertEqual(primary['billedKnown'], '0')
                if missing:
                    self.assertIsNone(primary['billedComplete'])
                    self.assertIsNone(primary['completeDelta'])
                    self.assertIsNone(primary['relativeDelta'])
                    self.assertIn('partial', result['cohorts'][0]['flags'])
                else:
                    self.assertEqual(primary['billedComplete'], '0')
                self.assertEqual(result['costBasis'], 'unblended-Usage-lines')
                self.assertEqual(result['sourcePrecision'], 'cur2-declared-double-csv-preserved')
                self.assertEqual(result['cohorts'][0]['public']['billedKnown'], '0.01485')
                self.assertEqual(result['cohorts'][0]['net']['billedKnown'], '0.013365')
                self.assertFalse(result['coverageComplete'])
                self.assertFalse(result['invoiceCoverageComplete'])

    def test_pending_vs_complete_empty_delivery_cli(self):
        estimate_path = self.input / 'estimate.json'
        estimate = json.loads(estimate_path.read_text())
        estimate['cache']['complete'] = False
        estimate['cohorts'][0]['pricing'].update(partial=True, completeUSD=None)
        estimate['unmatchedSelected'] = [dict(reason='unmatchable-mapping', currency='USD',
            knownUSD='0.002', rows=1, missingPrice=0, tokens={}, missing={})]
        estimate_path.write_text(json.dumps(estimate))
        for delivery, name, state in [(None, 'pending-control', 'pending'),
                                     ('delivery-a.json', 'empty-control', 'no-observed-row')]:
            with self.subTest(name=name):
                self.mutate_usage(empty=True)
                p, result = self.compare(delivery, name + '.json')
                self.assertEqual(p.returncode, 0, p.stderr)
                self.assertEqual(p.stdout, 'completed receipts=1\n')
                self.assertEqual(p.stderr, '')
                self.assertEqual(result['billingState'], state)
                self.assertEqual('no-observed-row' in result['cohorts'][0]['flags'],
                                 delivery is not None)
                self.assertEqual(len(result['residuals']['unmatchedEstimate']),
                                 0 if delivery is None else 1)
                self.assertIn('partial', result['cohorts'][0]['flags'])
                self.assertFalse(result['cache']['complete'])
                self.assertEqual(result['unmatchedSelected'][0]['knownUSD'], '0.002')
                self.assertIsNone(result['cohorts'][0]['unblended']['knownDelta'])

    def test_independent_estimator_closed_db_export_pipeline(self):
        import base64
        import sqlite3
        import sys
        sys.path.insert(0, str(ENGINE))
        from pricing import price_event
        from test_bedrock_spend import claude
        harness = Path(self.build.name) / 'spend-api'
        subprocess.run(['go', 'build', '-o', str(harness), './cmd/spend-api'],
                       cwd=ENGINE, check=True)
        repo = self.input / 'SYNTHETIC-producer'
        (repo / '.git').mkdir(parents=True)
        source = repo / '.yolo/home/claude/projects/SYNTHETIC/synthetic.jsonl'
        source.parent.mkdir(parents=True)
        event = claude()
        event['timestamp'] = '2026-10-01T01:00:00Z'
        event['message']['model'] = 'global.synthetic.model.v1'
        event['message']['usage'] = dict(input_tokens=1000, output_tokens=500,
            cache_read_input_tokens=2000, cache_creation_input_tokens=1000,
            service_tier='standard', cache_creation=dict(ephemeral_5m_input_tokens=1000,
                                                         ephemeral_1h_input_tokens=0))
        source.write_text(json.dumps(event) + '\n')
        catalog = json.loads((self.input / 'catalog.json').read_text())
        request = {'Database': str(self.input / 'copy.sqlite'),
                   'Options': {'Workers': 1},
                   'SourceConfig': {'WorkspaceRoots': [str(repo)], 'NativeRoots': {}},
                   'Query': {'Now': '2026-10-02T00:00:00Z', 'Timezone': 'UTC',
                             'Mode': 'historical',
                             'Catalog': base64.b64encode(json.dumps(catalog).encode()).decode()},
                   'Inspect': True}
        p = subprocess.run([str(harness)], input=json.dumps(request), text=True,
                           capture_output=True, check=True)
        native = json.loads(p.stdout)
        self.assertEqual(len(native['events']), 1)
        observed = native['events'][0]
        expected_price = price_event(observed, catalog=catalog, mode='historical')
        self.assertEqual(native['prices'][observed['event_id']], expected_price)
        self.assertEqual(Decimal(expected_price['cost_usd']), Decimal('0.01485'))
        scope_path = self.input / 'scope.json'
        scope = json.loads(scope_path.read_text())
        scope['localScope']['workspaceRoots'] = [str(repo)]
        scope['bindings'][0]['local']['route'] = observed.get('route') or ''
        scope['bindings'][0]['local']['tier'] = observed.get('tier') or ''
        scope_path.write_text(json.dumps(scope))
        # Test setup only: writer is closed; checkpoint/DELETE this disposable copy.
        with closing(sqlite3.connect(self.input / 'copy.sqlite')) as db:
            db.execute('PRAGMA wal_checkpoint(TRUNCATE)')
            db.execute('PRAGMA journal_mode=DELETE')
        shutil.rmtree(repo)  # proves exporter does not rediscover/read producer paths
        before = hashlib.sha256((self.input / 'copy.sqlite').read_bytes()).hexdigest()
        p = subprocess.run([str(self.binary), 'export', '--input-root', str(self.input),
                            '--database', 'copy.sqlite', '--scope', 'scope.json',
                            '--ack-closed', '--out-dir', str(self.output),
                            '--out', 'export.json'], text=True, capture_output=True)
        self.assertEqual(p.returncode, 0, p.stderr)
        exported = json.loads((self.output / 'export.json').read_text())
        self.assertEqual(exported['source']['databaseHash'], before)
        self.assertEqual(exported['source']['integrity'], 'ok')
        self.assertEqual(exported['cohorts'][0]['pricing']['knownUSD'], '0.01485')
        self.assertEqual(exported['cohorts'][0]['pricing']['completeUSD'], '0.01485', exported['cohorts'][0]['pricing'])
        self.assertEqual(exported['cohorts'][0]['tokens'],
                         {'input': 1000, 'output': 500, 'cacheRead': 2000, 'cacheWrite': 1000})
        after = hashlib.sha256((self.input / 'copy.sqlite').read_bytes()).hexdigest()
        self.assertEqual(before, after)
        self.assertFalse(any(self.input.glob('copy.sqlite-*')))
        serialized = json.dumps(exported)
        for secret in [str(repo), observed['event_id'], observed['source_path']]:
            self.assertNotIn(secret, serialized)
        shutil.copyfile(self.output / 'export.json', self.input / 'actual-export.json')
        p, result = self.compare(estimate='actual-export.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(result['cohorts'][0]['unblended']['completeDelta'], '0')
        shutil.copyfile(self.output / 'result.json', self.input / 'actual-prior.json')
        p, revised = self.compare('delivery-b.json', 'actual-b.json', 'actual-prior.json',
                                  'actual-export.json')
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(revised['cohorts'][0]['unblended']['billedKnown'], '0.01585')
        # A second owned run proves repeatability, not actual AWS qualification.
        self.assertIn('revised', revised['flags'])


class DocumentedClosedCopyRecipe(unittest.TestCase):
    """Execute guide text on owned fake SQLite files; never AWS/host acquisition."""
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='SYNTHETIC-copy ')
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.home = self.root / 'home'
        self.home.mkdir(mode=0o700)
        self.owned = self.home / 'private-offline-billing'
        self.source = self.root / 'SYNTHETIC-closed.sqlite'
        with closing(sqlite3.connect(self.source)) as db, db:
            db.execute('CREATE TABLE settings(key TEXT PRIMARY KEY, value TEXT)')
            db.execute("INSERT INTO settings VALUES('update_state','{}')")
        self.source.chmod(0o600)
        self.marker = self.root / 'commands.log'
        self.bin = self.root / 'bin'
        self.bin.mkdir(mode=0o700)
        # Instrument diagnostic boundaries without adding a sqlite3 dependency.
        program = f"#!{sys.executable}\n" + r"""
import hashlib, os, pathlib, sqlite3, sys, urllib.parse
name = pathlib.Path(sys.argv[0]).name
with open(os.environ['SYNTHETIC_COMMAND_LOG'], 'a') as out:
    out.write(name + '\n')
if name == 'sha256sum':
    for filename in sys.argv[1:]:
        if filename != '--':
            print(hashlib.sha256(pathlib.Path(filename).read_bytes()).hexdigest() + '  ' + filename)
else:
    assert sys.argv[1] == '-readonly'
    connection = sqlite3.connect('file:' + urllib.parse.quote(sys.argv[2]) + '?mode=ro', uri=True)
    try:
        for statement in sys.argv[3].split(';'):
            if statement.strip():
                for row in connection.execute(statement):
                    print('|'.join('' if v is None else str(v) for v in row))
    finally:
        connection.close()
"""
        for name in ('sha256sum', 'sqlite3'):
            tool = self.bin / name
            tool.write_text(program)
            tool.chmod(0o700)
        self.env = dict(os.environ, HOME=str(self.home), OWNED=str(self.owned),
                        CLOSED_SOURCE=str(self.source), SYNTHETIC_COMMAND_LOG=str(self.marker),
                        PATH=str(self.bin) + os.pathsep + os.environ['PATH'])

    def recipe(self, heading, contains):
        doc = (ROOT / 'docs/reference/offline-billing-backtest.md').read_text()
        section = doc.split('\n## ' + heading + '\n', 1)[1].split('\n## ', 1)[0]
        return next(block for block in re.findall(r'```bash\n(.*?)\n```', section, re.S)
                    if contains in block)

    def execute(self, recipe):
        return subprocess.run(['bash', '-c', recipe], env=self.env,
                              text=True, capture_output=True, timeout=30)

    def workspace(self):
        p = self.execute(self.recipe('Build and private workspace', 'OWNED='))
        self.assertEqual(p.returncode, 0, p.stderr)

    def test_workspace_refuses_existing_directory_or_dangling_symlink(self):
        for kind in ('directory', 'dangling-symlink'):
            with self.subTest(kind=kind):
                try:
                    if kind == 'directory':
                        self.owned.mkdir(mode=0o700)
                    else:
                        self.owned.symlink_to(self.root / 'SYNTHETIC-absent')
                    p = self.execute(self.recipe('Build and private workspace', 'OWNED='))
                    self.assertNotEqual(p.returncode, 0, 'existing workspace accepted')
                    self.assertFalse(self.marker.exists())
                    if kind == 'directory':
                        self.assertEqual(list(self.owned.iterdir()), [])
                    else:
                        self.assertTrue(self.owned.is_symlink())
                finally:
                    if self.owned.is_symlink():
                        self.owned.unlink()
                    elif self.owned.exists():
                        shutil.rmtree(self.owned)

    def test_copy_refuses_stale_destination_or_dangling_symlink_before_diagnostics(self):
        self.workspace()
        destination = self.owned / 'copy.sqlite'
        for kind in ('stale', 'dangling-symlink'):
            with self.subTest(kind=kind):
                if kind == 'stale':
                    shutil.copyfile(self.source, destination)
                    with closing(sqlite3.connect(destination)) as db, db:
                        db.execute("INSERT INTO settings VALUES('SYNTHETIC-stale','old')")
                    destination.chmod(0o600)
                    before = destination.read_bytes()
                    before_stat = destination.stat()
                else:
                    destination.symlink_to(self.root / 'SYNTHETIC-absent')
                try:
                    p = self.execute(self.recipe('Closed database copy and diagnostic reads', 'CLOSED_SOURCE'))
                    # An operator proceeds to export only on copy success; failure must stop that stage.
                    if p.returncode == 0:
                        with self.marker.open('a') as f:
                            f.write('export\n')
                    self.assertNotEqual(p.returncode, 0, 'stale copy treated as success')
                    self.assertFalse(self.marker.exists(), 'hash/diagnostic/export ran after refusal')
                    self.assertEqual(list((self.owned / 'logs').iterdir()), [])
                    if kind == 'stale':
                        self.assertEqual(destination.read_bytes(), before)
                        self.assertEqual(destination.stat().st_mtime_ns, before_stat.st_mtime_ns)
                        self.assertEqual(destination.stat().st_mode, before_stat.st_mode)
                    else:
                        self.assertTrue(destination.is_symlink())
                finally:
                    destination.unlink(missing_ok=True)
                    self.marker.unlink(missing_ok=True)
                    for log in (self.owned / 'logs').iterdir():
                        log.unlink()


    def test_fresh_copy_is_private_unchanged_and_diagnosed(self):
        self.workspace()
        before = hashlib.sha256(self.source.read_bytes()).hexdigest()
        p = self.execute(self.recipe('Closed database copy and diagnostic reads', 'CLOSED_SOURCE'))
        self.assertEqual(p.returncode, 0, p.stderr)
        self.assertEqual(p.stdout, '')
        destination = self.owned / 'copy.sqlite'
        self.assertEqual(hashlib.sha256(destination.read_bytes()).hexdigest(), before)
        self.assertEqual(hashlib.sha256(self.source.read_bytes()).hexdigest(), before)
        self.assertEqual(self.owned.stat().st_mode & 0o777, 0o700)
        self.assertEqual(destination.stat().st_mode & 0o777, 0o600)
        self.assertIn('sqlite3', self.marker.read_text().splitlines())
        self.assertFalse(list(self.root.glob('*.sqlite-*')))
        for log in (self.owned / 'logs').iterdir():
            self.assertEqual(log.stat().st_mode & 0o777, 0o600)
