"""Permanent subprocess tests for the checkout-local Bedrock spend CLI."""
import json
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT=Path(__file__).resolve().parents[1]
ENTRY=ROOT/'engines/bedrock-spend/bedrock-spend-python'
STAMP='2026-10-08T12:00:00Z'


def claude(identifier='msg_bdrk_cli', output=10):
    return {'type':'assistant','timestamp':STAMP,'cwd':'/workspace','sessionId':'cli-session',
            'route':'global','message':{'role':'assistant','id':identifier,'model':'claude-opus-5-5',
                'usage':{'input_tokens':2,'output_tokens':output,'cache_read_input_tokens':0,
                         'cache_creation_input_tokens':0,'service_tier':'standard'}}}


class BedrockSpendCliTest(unittest.TestCase):
    def setUp(self):
        self.tmp=tempfile.TemporaryDirectory()
        self.base=Path(self.tmp.name)
        self.repo=self.base/'repo'; (self.repo/'.git').mkdir(parents=True)
        self.history=self.repo/'.yolo/home/claude/projects'; self.history.mkdir(parents=True)
        (self.history/'session.jsonl').write_text(json.dumps(claude())+'\n')
        self.database=self.base/'state/usage.sqlite'
        self.config=self.base/'config.json'
        self.config.write_text(json.dumps({'workspace_roots':[str(self.repo)],'database':str(self.database),
                                          'timezone':'UTC','mode':'as_of_current_rates'}))

    def tearDown(self): self.tmp.cleanup()

    def run_cli(self,*args,ok=True):
        proc=subprocess.run([str(ENTRY),*args],cwd=self.base,text=True,capture_output=True,timeout=15)
        if ok and proc.returncode:
            self.fail(f'CLI exited {proc.returncode}: {proc.stderr}\n{proc.stdout}')
        if not ok: self.assertNotEqual(proc.returncode,0)
        return proc

    def test_report_json_from_other_cwd_and_inclusive_date_range(self):
        proc=self.run_cli('report','--config',str(self.config),'--no-native','--format','json',
                          '--now','2026-10-08T13:00:00Z','--from','2026-10-08','--to','2026-10-08')
        data=json.loads(proc.stdout)
        self.assertEqual(data['cli_schema_version'],1)
        self.assertEqual(data['today']['events'],1)
        self.assertEqual(data['last_hour']['events'],1)
        self.assertEqual([d['events'] for d in data['daily']],[0,0,0,0,0,0,1])
        self.assertEqual(data['date_range']['events'],1)
        self.assertEqual(data['date_range']['by_agent']['claude']['events'],1)
        self.assertEqual(data['date_range']['by_project'][str(self.repo)]['events'],1)
        self.assertEqual(data['scan']['lines_read'],1)
        self.assertIn('coverage_complete',data); self.assertFalse(data['coverage_complete'])

    def test_incremental_scan_and_watch_are_bounded_and_repeatable(self):
        first=json.loads(self.run_cli('scan','--config',str(self.config),'--no-native','--format','json').stdout)
        second=json.loads(self.run_cli('scan','--config',str(self.config),'--no-native','--format','json').stdout)
        self.assertEqual(first['lines_read'],1)
        self.assertEqual(second['lines_read'],0)
        watched=self.run_cli('watch','--config',str(self.config),'--no-native','--format','json',
                             '--poll-seconds','0.01','--max-updates','1','--now','2026-10-08T13:00:00Z')
        snapshots=[json.loads(line) for line in watched.stdout.splitlines()]
        self.assertEqual(len(snapshots),1)
        self.assertEqual(snapshots[0]['today']['events'],1)

    def test_human_output_makes_partial_unknown_explicit(self):
        self.config.write_text(json.dumps({'workspace_roots':[str(self.repo)],'database':str(self.database),
                                          'timezone':'UTC','mode':'historical'}))
        out=self.run_cli('report','--config',str(self.config),'--no-native','--now','2026-10-08T13:00:00Z').stdout
        self.assertIn('Unpriced',out)
        self.assertIn('Tokens in/out/read/write',out)
        self.assertIn('By project:',out)
        self.assertIn('Observed local usage is not invoice coverage',out)

    def test_watch_stream_flushes_and_stops_on_sigterm(self):
        import select
        proc=subprocess.Popen([str(ENTRY),'watch','--config',str(self.config),'--no-native',
            '--format','json','--poll-seconds','60','--now','2026-10-08T13:00:00Z'],
            cwd=self.base,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
        try:
            ready,_,_=select.select([proc.stdout],[],[],3)
            self.assertTrue(ready,'watch must flush its first report without waiting for another poll or exit')
            self.assertEqual(json.loads(proc.stdout.readline())['today']['events'],1)
        finally:
            proc.terminate()
            try: proc.communicate(timeout=3)
            except subprocess.TimeoutExpired:
                proc.kill(); proc.communicate(); self.fail('watch did not exit promptly on SIGTERM')
        self.assertEqual(proc.returncode,0)

    def test_human_reports_pricing_uncertainty_evidence(self):
        config=json.loads(self.config.read_text()); config.pop('mode')
        self.config.write_text(json.dumps(config))
        output=self.run_cli('report','--config',str(self.config),'--no-native',
            '--now','2026-10-08T13:00:00Z').stdout
        self.assertIn('Pricing evidence',output)
        self.assertIn('effective-start-unverified-list-estimate',output)
        self.assertIn('not independently verified',output)
        self.assertIn('no-Claude-long-premium-found-medium-confidence',output)

    def test_default_reports_best_available_estimate(self):
        config=json.loads(self.config.read_text()); config.pop('mode')
        self.config.write_text(json.dumps(config))
        data=json.loads(self.run_cli('report','--config',str(self.config),'--no-native',
            '--format','json','--now','2026-10-08T13:00:00Z').stdout)
        self.assertEqual(data['pricing_mode'],'best_available')
        self.assertEqual(data['today']['priced_events'],1)
        self.assertEqual(data['today']['cost_usd'],'0.000208')

    def test_assumptions_file_prices_missing_route(self):
        row=claude(); row.pop('route')
        (self.history/'session.jsonl').write_text(json.dumps(row)+'\n')
        assumptions=self.base/'assumptions.json'
        assumptions.write_text(json.dumps([{'match':{'agent':'claude'},'values':{'route':'global'}}]))
        proc=self.run_cli('report','--config',str(self.config),'--no-native','--format','json',
                          '--now','2026-10-08T13:00:00Z','--assumptions-file',str(assumptions))
        data=json.loads(proc.stdout)
        self.assertEqual(data['today']['priced_events'],1)
        self.assertEqual(data['today']['cost_usd'],'0.000208')

    def test_watch_assumptions_do_not_mutate_config(self):
        import sys
        from unittest.mock import Mock
        sys.path.insert(0,str(ENTRY.parent))
        from cli import parser, report_payload
        from core import extract
        assumptions=self.base/'assumptions.json'
        assumptions.write_text(json.dumps([{'values':{'route':'global'}}]))
        args=parser().parse_args(['watch','--assumptions-file',str(assumptions),'--now','2026-10-08T13:00:00Z'])
        configured=[{'values':{'tier':'standard'}}]
        config={'assumptions':configured,'mode':'as_of_current_rates'}
        collector=Mock(); collector.events.return_value=[extract(claude(),'claude',{})]
        scan=dict(files_scanned=0,lines_read=0,bytes_read=0,warnings=[])
        for _ in range(2): report_payload(collector,scan,args,config)
        self.assertEqual(config['assumptions'],[{'values':{'tier':'standard'}}])
        self.assertEqual(len(configured),1)

    def test_date_range_undated_matches_normal_report(self):
        import sys
        from datetime import date,datetime,timezone
        sys.path.insert(0,str(ENTRY.parent))
        from cli import date_range_report
        from core import extract
        from pricing import load_catalog
        from reporting import build_report
        missing=claude(); missing['timestamp']=None; missing['message']['usage'].pop('input_tokens')
        excluded=claude('other'); excluded['timestamp']=None; excluded['provider']='anthropic'
        zero=claude(); zero['timestamp']=None
        zero['message']['usage'].update(input_tokens=0,output_tokens=0)
        events=[extract(row,'claude',{}) for row in (missing,excluded,zero)]
        report=build_report(events,now=datetime(2026,10,8,13,tzinfo=timezone.utc),mode='as_of_current_rates')
        ranged=date_range_report(events,date(2026,10,8),date(2026,10,8),'UTC',load_catalog(),'as_of_current_rates',[],{})
        self.assertEqual(report['undated_events'],1)
        self.assertEqual(ranged['undated_events_outside_range'],report['undated_events'])

    def test_invalid_date_range_and_native_agent_fail_loudly(self):
        proc=self.run_cli('report','--config',str(self.config),'--no-native','--from','2026-10-08',ok=False)
        self.assertIn('--from and --to',proc.stderr)
        proc=self.run_cli('scan','--config',str(self.config),'--native-root','credentials=/tmp/x',ok=False)
        self.assertIn('agent must be claude or pi',proc.stderr)


if __name__=='__main__': unittest.main()
