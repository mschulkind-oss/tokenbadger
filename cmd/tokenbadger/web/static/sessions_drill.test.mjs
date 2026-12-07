// The drill's two hops: a list row links #/sessions/<key> carrying the arrival
// scope (so the detail shows the window the outlier did), a keyless #/sessions
// link still renders the list, and the detail is vitals only — no content, no
// raw session id, one row-group per grain.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const SessionView = require('./session.js');
const ProjectsTable = require('./projects_table.js');
const UrlState = require('./url_state.js');

const KEY = '0123456789abcdef01234567';

function fakeDocument() {
  function node(tag) {
    return {
      tagName: tag, className: '', textContent: '', title: '', href: '', style: {},
      children: [], attributes: {}, listeners: {},
      appendChild(child) { this.children.push(child); child.parentNode = this; return child; },
      insertBefore(child, ref) {
        const at = this.children.indexOf(ref);
        if (at < 0) this.children.push(child); else this.children.splice(at, 0, child);
        return child;
      },
      removeChild(child) {
        const at = this.children.indexOf(child);
        if (at >= 0) this.children.splice(at, 1);
        return child;
      },
      querySelector() { return null; },
      setAttribute(k, v) { this.attributes[k] = String(v); },
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k) ? this.attributes[k] : null; },
      addEventListener(name, fn) { (this.listeners[name] = this.listeners[name] || []).push(fn); },
      dispatch(name) { (this.listeners[name] || []).forEach(function (fn) { fn({}); }); },
    };
  }
  return { createElement: node, getElementById() { return null; } };
}

function textOf(node) {
  let out = node.textContent || '';
  (node.children || []).forEach(function (c) { out += ' ' + textOf(c); });
  return out;
}

function findByClass(node, cls) {
  const out = [];
  (function walk(n) {
    if (!n) return;
    if ((n.className || '').split(' ').indexOf(cls) >= 0) out.push(n);
    (n.children || []).forEach(walk);
  })(node);
  return out;
}

function tokens(over) {
  return Object.assign({
    input: 1000, output: 200, cache_read: 800, cache_write: 0, reasoning: 50, total: 2050,
  }, over || {});
}

function listPayload(over) {
  return Object.assign({
    window: { since: '2026-10-14T00:00:00Z', as_of: '2026-10-21T00:00:00Z' },
    at: '', rows_without_session: 0, empty: false,
    rows: [
      {
        session_key: KEY, project: 'alpha', models: ['deepseek-floor'],
        started: '2026-10-15T09:00:00Z', tokens: 2050,
        cost: { blended_usd: 1.25, actual_usd: 0.25, shadow_usd: 1 }, outcome: 'ok',
      },
      {
        session_key: 'fedcba9876543210fedcba98', project: 'beta', models: [],
        started: '2026-10-16T10:00:00Z', tokens: null,
        cost: { blended_usd: null, null_reason: 'unknown_cost' }, outcome: 'unknown',
      },
    ],
  }, over || {});
}

function detailPayload(over) {
  return Object.assign({
    header: {
      session_key: KEY, project: 'alpha', models: ['deepseek-floor'],
      started: '2026-10-15T09:00:00Z', ended: '2026-10-15T09:20:00Z',
      tokens: tokens(),
      cache: { pct: 44.4, cached: 800, input: 1000, denominator: 'cached/(input+cached)', units: 2, units_unavailable: 0 },
      cost: { blended_usd: 1.25, actual_usd: 0.25, shadow_usd: 1 },
      grain: 'tokstats', rows: 2,
    },
    requests: [
      { time: '2026-10-15T09:01:00Z', model: 'deepseek-floor', provider: 'StreamLake', tokens: 1000, cache_read: 800, completed_ms: 1200, grain: 'tokstats' },
      { time: '2026-10-15T09:05:00Z', model: 'deepseek-floor', provider: 'StreamLake', tokens: 1050, cache_read: 800, completed_ms: null, grain: 'tokstats', timing_na_reason: 'grain' },
    ],
    lanes: [
      { agent_key: 'agent-1', agent_index: 1, run_key: 'run-a', model: 'deepseek-floor', tokens: tokens(), cost: { blended_usd: 0.75 }, outcome: 'ok', attributed: true },
    ],
    unattributed_lanes: [
      { agent_key: 'agent-9', agent_index: 9, run_key: 'run-a', model: 'deepseek-floor', tokens: tokens({ total: 10 }), cost: { blended_usd: null, null_reason: 'unknown_cost' }, outcome: 'unknown', attributed: false, label: 'unattributed' },
    ],
    workflow_runs: [
      { run_key: 'run-a', project: 'alpha', agents: 1, tokens: tokens(), cost: { blended_usd: 0.75 } },
    ],
  }, over || {});
}

function opts(extra) {
  const scope = UrlState.parseScope('#/sessions?range=7d&project=alpha&tag=streamlake-pinned').scope;
  return Object.assign({
    document: fakeDocument(),
    formatCost: ProjectsTable.formatCost,
    UrlState: UrlState,
    scope: scope,
  }, extra || {});
}

test('a list row links the detail with the arrival scope intact', () => {
  const rows = SessionView.listRows(listPayload(), opts());
  assert.equal(rows[0].href, '#/sessions/' + KEY + '?range=7d&project=alpha&tag=streamlake-pinned');
  // The key is a path tail, never a query key (PA-R5-1).
  assert.doesNotMatch(rows[0].href, /[?&]key=/);
  const parsed = UrlState.parseScope(rows[0].href);
  assert.equal(parsed.scope.range, '7d');
  assert.deepEqual(parsed.scope.project, ['alpha']);
  assert.deepEqual(parsed.scope.tag, ['streamlake-pinned']);
});

test('a keyless sessions link still renders the list', () => {
  const o = opts();
  const container = o.document.createElement('div');
  SessionView.renderList(container, listPayload(), o);
  const rows = findByClass(container, 'session-row');
  assert.equal(rows.length, 2);
  assert.equal(rows[0].getAttribute('data-session-key'), KEY);
  assert.equal(SessionView.listHref(o.scope, UrlState), '#/sessions?range=7d&project=alpha&tag=streamlake-pinned');
});

test('the list ranks by blended cost, unknown last, and prints its own figures', () => {
  const o = opts();
  const container = o.document.createElement('div');
  SessionView.renderList(container, listPayload(), o);
  const text = textOf(container);
  assert.match(text, /\$1\.25/);
  assert.match(text, /cost unknown \(unknown_cost\)/);
  assert.match(text, /2,050/);
  assert.match(text, /deepseek-floor/);
  const rows = SessionView.sortList(SessionView.listRows(listPayload(), o), 'cost', 'asc');
  assert.equal(rows[rows.length - 1].key, 'fedcba9876543210fedcba98', 'an unknown cost never sorts as the cheapest');
});

test('the at chip names the instant and is clearable', () => {
  const o = opts();
  const container = o.document.createElement('div');
  SessionView.renderList(container, listPayload({ at: '2026-10-15T09:30:00Z' }), o);
  const chip = findByClass(container, 'session-at-chip')[0];
  assert.match(textOf(chip), /active at 09:30/);
  assert.equal(chip.getAttribute('data-session-at'), '2026-10-15T09:30:00Z');
  assert.equal(findByClass(chip, 'session-at-clear').length, 1);
});

test('the detail header prints project, models, window, tokens, cache split and cost', () => {
  const cells = SessionView.headerCells(detailPayload(), opts());
  assert.deepEqual(cells.map(function (c) { return c.key; }), ['project', 'models', 'window', 'tokens', 'cache', 'cost']);
  assert.equal(cells[0].value, 'alpha');
  assert.equal(cells[1].value, 'deepseek-floor');
  assert.match(cells[2].value, /2026-10-15T09:00:00Z – 2026-10-15T09:20:00Z/);
  assert.match(cells[3].value, /in 1,000 · out 200 · cache r\/w 800\/0 · reasoning 50 · total 2,050/);
  assert.match(cells[4].value, /cached 800 \/ input 1,000 · rate 44\.4%/);
  assert.match(cells[4].note, /cached\/\(input\+cached\)/);
  assert.equal(cells[5].value, '$1.25');
  assert.match(cells[5].note, /actual \$0\.25 \+ shadow \$1\.00/);
});

test('an unpriced detail prints cost unknown with its reason', () => {
  const p = detailPayload();
  p.header.cost = { blended_usd: null, null_reason: 'no_additive_rows' };
  const cells = SessionView.headerCells(p, opts());
  assert.equal(cells[5].value, 'cost unknown (no_additive_rows)');
});

test('the timeline keeps one row-group per grain and prints timing n/a on an untimed row', () => {
  const groups = SessionView.timelineGroups(detailPayload());
  assert.equal(groups.length, 1);
  assert.equal(groups[0].grain, 'tokstats');
  assert.equal(groups[0].rows[0].text_timing, '1200 ms');
  assert.equal(groups[0].rows[1].text_timing, 'timing n/a (grain)');
  // Two grains are two groups, never one merged list.
  const two = detailPayload();
  two.requests.push({ time: '2026-10-15T09:10:00Z', model: 'deepseek-floor', provider: 'StreamLake', tokens: 5, cache_read: 0, completed_ms: 10, grain: 'sdk' });
  const split = SessionView.timelineGroups(two);
  assert.deepEqual(split.map(function (g) { return g.grain; }), ['tokstats', 'sdk']);
});

test('the lane tree keeps unattributed lanes in their own group', () => {
  const tree = SessionView.laneTree(detailPayload(), opts());
  assert.equal(tree.lanes.length, 1);
  assert.equal(tree.lanes[0].text_agent, '#1 agent-1');
  assert.equal(tree.unattributed.length, 1);
  assert.equal(tree.unattributed[0].label, 'unattributed');
  assert.match(tree.unattributed[0].text_cost, /cost unknown \(unknown_cost\)/);
});

test('the detail renders vitals only: no content key and no path', () => {
  const o = opts();
  const container = o.document.createElement('div');
  SessionView.renderDetail(container, detailPayload(), o);
  const text = textOf(container);
  assert.match(text, /Lane tree/);
  assert.match(text, /Requests/);
  assert.match(text, /grain tokstats/);
  assert.doesNotMatch(text, /prompt|response|transcript|\/home\//i);
  // Every rendered value is a payload field: the module carries no content
  // field name at all.
  const src = require('node:fs').readFileSync(new URL('./session.js', import.meta.url), 'utf8');
  const contentKey = /\.(content|prompt|response|text|body|message)\b/;
  assert.doesNotMatch(src, contentKey, 'the module reads no content field');
});

test('an empty list is one line, not zero rows', () => {
  const o = opts();
  const container = o.document.createElement('div');
  SessionView.renderList(container, listPayload({ rows: [], empty: true }), o);
  assert.equal(findByClass(container, 'session-row').length, 0);
  assert.equal(findByClass(container, 'session-empty')[0].textContent, SessionView.LIST_EMPTY);
});

test('S11 TTFT queue-vs-decode vitals and S13 compaction cold-prefill warnings render with zero transcript content', () => {
  const o = opts();
  const container = o.document.createElement('div');
  const p = detailPayload();
  p.queue_stalls = 1;
  p.compaction_prefix_breaks = [{
    session_key: KEY,
    time: '2026-10-15T09:05:00Z',
    provider: 'anthropic',
    model: 'claude-sonnet',
    grain: 'tokstats',
    classification: 'architectural_prefix_break',
    cold_prefill_tokens: 140000,
    prior_cached_tokens: 100000,
    latency_cost_ms: 8200,
  }];
  p.requests = [
    {
      time: '2026-10-15T09:00:00Z',
      model: 'deepseek-floor',
      provider: 'cloudflare',
      tokens: 1000,
      cache_read: 500,
      completed_ms: 93500,
      ttft_ms: 92000,
      decode_ms: 1500,
      decode_rate_tok_s: 42.5,
      queue_stall: true,
      grain: 'tokstats',
    },
    {
      time: '2026-10-15T09:05:00Z',
      model: 'claude-sonnet',
      provider: 'anthropic',
      tokens: 140000,
      cache_read: 0,
      completed_ms: 10200,
      ttft_ms: 8200,
      decode_ms: 2000,
      decode_rate_tok_s: 60.0,
      grain: 'tokstats',
      compaction_prefix_break: true,
      compaction_classification: 'architectural_prefix_break',
      cold_prefill_tokens: 140000,
      compaction_latency_cost_ms: 8200,
    },
  ];
  SessionView.renderDetail(container, p, o);
  const text = textOf(container);
  assert.match(text, /1 queue stall\(s\) \(TTFT >60s\)/);
  assert.match(text, /1 compaction cold-prefill warning\(s\) \(architectural_prefix_break\)/);
  assert.match(text, /TTFT 92000 ms \[queue stall\] · decode 1500 ms \(42\.5 tok\/s\)/);
  assert.match(text, /compaction cold prefill: 140,000 tok \(architectural_prefix_break, \+8200 ms\)/);
  assert.doesNotMatch(text, /prompt|response|transcript|\/home\//i);
  const rows = findByClass(container, 'session-request-row');
  assert.equal(rows[0].attributes['data-queue-stall'], 'true');
  assert.equal(rows[1].attributes['data-compaction-break'], 'true');
});
