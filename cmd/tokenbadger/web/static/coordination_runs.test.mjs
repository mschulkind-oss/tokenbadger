// The per-run table: a row expands IN PLACE to its lane rows — no modal, no
// overlay, no route change, and the run row stays in the table while its
// lanes are open. Lane rows carry agent, model, tokens, cost and outcome; an
// unknown outcome prints `unknown`; an unpriced row prints `cost unknown`
// with its reason.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CoordinationView = require('./coordination.js');
const ProjectsTable = require('./projects_table.js');
const UrlState = require('./url_state.js');

function fakeDocument() {
  const created = [];
  function node(tag) {
    const n = {
      tagName: tag, className: '', textContent: '', title: '', href: '', style: {},
      children: [], attributes: {}, listeners: {},
      appendChild(child) { this.children.push(child); child.parentNode = this; return child; },
      insertBefore(child, ref) {
        const at = this.children.indexOf(ref);
        if (at < 0) this.children.push(child); else this.children.splice(at, 0, child);
        child.parentNode = this;
        return child;
      },
      removeChild(child) {
        const at = this.children.indexOf(child);
        if (at >= 0) this.children.splice(at, 1);
        child.parentNode = null;
        return child;
      },
      setAttribute(k, v) { this.attributes[k] = String(v); },
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(this.attributes, k) ? this.attributes[k] : null; },
      addEventListener(name, fn) { (this.listeners[name] = this.listeners[name] || []).push(fn); },
      dispatch(name) { (this.listeners[name] || []).forEach(function (fn) { fn({}); }); },
    };
    created.push(n);
    return n;
  }
  return {
    created: created,
    createElement: node,
    getElementById() { return null; },
  };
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

function runsPayload(over) {
  return Object.assign({
    window: { since: '2026-10-14T00:00:00Z', as_of: '2026-10-21T00:00:00Z' },
    empty: false,
    runs: [
      {
        run_key: 'run-a', project: 'alpha', started: '2026-10-15T09:00:00Z', agents: 2,
        tokens: tokens(), cost: { blended_usd: 1.25, actual_usd: 0.25, shadow_usd: 1 }, retries: 1,
        outcome: 'ok', unattributed_lanes: 0, partial: false,
      },
      {
        run_key: 'run-b', project: 'beta', started: '2026-10-16T10:00:00Z', agents: 1,
        tokens: tokens({ total: 100 }), cost: { blended_usd: null, null_reason: 'unknown_cost' }, retries: 0,
        outcome: 'unknown', unattributed_lanes: 2, partial: true,
      },
    ],
  }, over || {});
}

function lanesPayload(over) {
  return Object.assign({
    window: { since: '2026-10-14T00:00:00Z', as_of: '2026-10-21T00:00:00Z' },
    run_key: 'run-a', project: 'alpha',
    lanes: [
      {
        agent_key: 'agent-1', agent_index: 1, session_key: '0123456789abcdef01234567',
        model: 'deepseek-floor', tokens: tokens(), cost: { blended_usd: 0.75, actual_usd: 0.15, shadow_usd: 0.6 },
        retries: 1, outcome: 'ok', sdk_crosscheck_tokens: 1900,
      },
      {
        agent_key: 'agent-2', agent_index: 2, model: 'gpt-5.1-codex',
        tokens: tokens({ input: 500, total: 900 }), cost: { blended_usd: 0.5, actual_usd: 0.1, shadow_usd: 0.4 },
        retries: 0, outcome: null, sdk_crosscheck_tokens: null,
      },
    ],
    unattributed_lanes: 0, partial: false,
  }, over || {});
}

function opts(extra) {
  return Object.assign({
    document: fakeDocument(),
    formatCost: ProjectsTable.formatCost,
    UrlState: UrlState,
    scope: UrlState.parseScope('#/coordination?range=7d').scope,
  }, extra || {});
}

test('the run table renders one row per run with its project and start', () => {
  const o = opts();
  const section = CoordinationView.renderRunTable(o.document, runsPayload(), o);
  const rows = findByClass(section, 'coord-run-row');
  assert.equal(rows.length, 2);
  assert.match(textOf(rows[0]), /alpha · 2026-10-15T09:00:00Z/);
  assert.match(textOf(rows[0]), /\$1\.25/);
  assert.match(textOf(rows[0]), /in 1,000 · out 200/);
  assert.match(textOf(rows[0]), /ok/);
  assert.equal(findByClass(section, 'coord-lane-row').length, 0, 'lanes are not in the runs payload');
});

test('an unpriceable run prints cost unknown with its reason, never $0.00', () => {
  const o = opts();
  const section = CoordinationView.renderRunTable(o.document, runsPayload(), o);
  const text = textOf(section);
  assert.match(text, /cost unknown \(unknown_cost\)/);
  assert.doesNotMatch(text, /\$0\.00/);
});

test('a run row expands in place to its lane rows and creates no modal', () => {
  const o = opts();
  const section = CoordinationView.renderRunTable(o.document, runsPayload(), o);
  const tbody = findByClass(section, 'coord-run-table')[0].children[1];
  const before = tbody.children.length;
  const holder = CoordinationView.expandRow(o.document, tbody, 'run-a', lanesPayload(), o);
  assert.ok(holder, 'the expansion row exists');
  assert.equal(holder.className, 'coord-lanes');
  assert.equal(tbody.children.length, before + 1);
  // The run row is still in the table, immediately before its lanes.
  const runAt = tbody.children.findIndex(function (tr) { return tr.getAttribute('data-coord-run') === 'run-a'; });
  assert.ok(runAt >= 0, 'the run row stays in the table');
  assert.equal(tbody.children[runAt + 1], holder, 'the lanes row is its sibling');
  // No modal, overlay or drawer node was created anywhere.
  const modals = o.document.created.filter(function (n) {
    const cls = n.className || '';
    return /(^| )(modal|overlay|drawer|dialog)( |$)/.test(cls);
  });
  assert.deepEqual(modals, []);
  // The lane rows are real rows with the five vitals plus the cross-check.
  const lanes = findByClass(holder, 'coord-lane-row');
  assert.equal(lanes.length, 2);
  assert.match(textOf(lanes[0]), /#1 agent-1/);
  assert.match(textOf(lanes[0]), /deepseek-floor/);
  assert.match(textOf(lanes[0]), /\$0\.75/);
  assert.match(textOf(lanes[0]), /ok/);
  assert.match(textOf(lanes[0]), /1,900/);
  assert.match(textOf(lanes[1]), /unknown/, 'a null outcome prints unknown');
});

test('a second click collapses the same row and never stacks two', () => {
  const o = opts();
  const section = CoordinationView.renderRunTable(o.document, runsPayload(), o);
  const tbody = findByClass(section, 'coord-run-table')[0].children[1];
  CoordinationView.expandRow(o.document, tbody, 'run-a', lanesPayload(), o);
  CoordinationView.expandRow(o.document, tbody, 'run-a', lanesPayload(), o);
  assert.equal(findByClass(tbody, 'coord-lanes').length, 1, 'expansion is idempotent');
  assert.equal(CoordinationView.collapseRow(tbody, 'run-a'), true);
  assert.equal(findByClass(tbody, 'coord-lanes').length, 0);
  assert.equal(findByClass(tbody, 'coord-run-row').length, 2, 'the run rows are untouched');
  assert.equal(CoordinationView.collapseRow(tbody, 'run-a'), false, 'collapsing a closed row is a no-op');
});

test('an unattributed run says so on its row and on its expansion', () => {
  const o = opts();
  const section = CoordinationView.renderRunTable(o.document, runsPayload(), o);
  const rows = findByClass(section, 'coord-run-row');
  assert.match(textOf(rows[1]), /partial — 2 lanes unattributed/);
  const tbody = findByClass(section, 'coord-run-table')[0].children[1];
  const holder = CoordinationView.expandRow(o.document, tbody, 'run-b', lanesPayload({ run_key: 'run-b', lanes: [], unattributed_lanes: 2 }), o);
  assert.match(textOf(holder), /No lane rows in window\./);
  assert.match(textOf(holder), /partial — 2 lanes unattributed/);
});

test('the table sorts on the payload numbers, cost desc by default, unknown last', () => {
  const rows = CoordinationView.runRows(runsPayload());
  const sorted = CoordinationView.sortRuns(rows, 'cost', 'desc');
  assert.deepEqual(sorted.map(function (r) { return r.run_key; }), ['run-a', 'run-b']);
  const asc = CoordinationView.sortRuns(rows, 'cost', 'asc');
  assert.equal(asc[asc.length - 1].run_key, 'run-b', 'an unknown cost never sorts as the cheapest');
  const byAgents = CoordinationView.sortRuns(rows, 'agents', 'desc');
  assert.equal(byAgents[0].run_key, 'run-a');
  const byTokens = CoordinationView.sortRuns(rows, 'tokens', 'asc');
  assert.equal(byTokens[0].run_key, 'run-b');
});

test('a share row prints the payload share and unknown for an unpriced project', () => {
  const o = opts();
  const section = CoordinationView.renderShareTable(o.document, {
    projects: [
      { project: 'alpha', runs: 2, tokens: 4000, blended_cost: 1.25, share_pct: 100, retry_rate_pct: 10 },
      { project: 'beta', runs: 1, tokens: 100, blended_cost: null, share_pct: null, retry_rate_pct: null, null_reason: 'unknown_cost' },
    ],
  }, o);
  const rows = findByClass(section, 'coord-share-row');
  assert.equal(rows.length, 2);
  assert.match(textOf(rows[0]), /alpha 2 4,000 \$1\.25 100\.0% 10\.0%/);
  assert.match(textOf(rows[1]), /cost unknown \(unknown_cost\)/);
  assert.match(textOf(rows[1]), /unknown \(unknown_cost\)/);
});
