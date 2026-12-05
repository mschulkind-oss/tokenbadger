// The Coordination strip: six cells, each printing the payload's own figure
// and its own denominator. An empty window is one line, never zero cells; a
// role-unknown run is named beside the split and never folded into it; and no
// cell carries a quality, effectiveness, health or grade word.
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

function payload(over) {
  const base = {
    window: { since: '2026-10-14T00:00:00Z', as_of: '2026-10-21T00:00:00Z' },
    empty: false,
    rollups: {
      runs: 3,
      agents_median: 2, agents_p90: 4, agents_n: 6,
      peak: 5, peak_at: '2026-10-15T09:30:00Z', peak_source: 'run_lane_intervals_v2',
      coordinator_pct: 25, worker_pct: 75, split_tokens: 4000, role_unknown_tokens: 900,
      role_unknown_runs: 1, role_source: 'sdk_root_vs_child_frame',
      retry_rate_pct: 12.5, retries: 1, retry_unknown: 0, eligible_calls: 8, excluded_conflicts: 2, excluded_replays: 1,
      outcome_ok: 2, outcome_error: 1, outcome_abandoned: 1, outcome_unknown: 1,
      outcome_open: 3, outcome_close_only: 1, outcome_denominator: 4,
      outcome_ok_pct: 50, outcome_error_pct: 25, outcome_abandoned_pct: 25, outcome_unknown_pct: 20,
      outcome_basis: 'closed_without_error',
      denominator_split: 'sdk_frame_ancestry',
      denominator_retry: 'paired_distinct_invocations',
      denominator_outcome: 'paired_observations',
      denominator_runs: 'runs_in_window',
    },
    projects: [],
    runs: [],
  };
  const merged = Object.assign({}, base, over || {});
  if (over && over.rollups) merged.rollups = Object.assign({}, base.rollups, over.rollups);
  return merged;
}

function opts(extra) {
  return Object.assign({
    document: fakeDocument(),
    formatCost: ProjectsTable.formatCost,
    UrlState: UrlState,
    scope: UrlState.parseScope('#/coordination?range=7d&project=alpha').scope,
  }, extra || {});
}

test('every strip cell prints the payload figure and its own denominator', () => {
  const p = payload();
  const cells = CoordinationView.rollupCells(p);
  assert.deepEqual(cells.map(function (c) { return c.key; }),
    ['runs', 'agents', 'peak', 'split', 'retry', 'outcome']);
  assert.equal(cells[0].value, '3 runs');
  assert.equal(cells[0].note, 'runs_in_window');
  assert.equal(cells[1].value, 'median 2.0 · p90 4.0 (n=6)');
  assert.equal(cells[2].value, '5 at 09:30');
  assert.equal(cells[2].note, 'run_lane_intervals_v2');
  assert.equal(cells[3].value, '25.0% / 75.0%');
  assert.match(cells[3].note, /role unknown for 1\/3 runs/);
  assert.match(cells[3].note, /role unknown tokens 900/);
  assert.match(cells[3].note, /sdk_root_vs_child_frame/);
  assert.equal(cells[4].value, '12.5% (1/8) · excl. 2 conflicts in window, 1 replays all-time · paired_distinct_invocations');
  assert.equal(cells[5].value, 'ok 2 (50.0%) · error 1 (25.0%) · abandoned 1 (25.0%) · unknown 1 (20.0%)');
  assert.match(cells[5].note, /basis closed_without_error/);
  assert.match(cells[5].note, /open 3 · close-only 1/);
});

test('the retry cell names the invocations whose relation was never identified', () => {
  // An unknown relation is not a 0% rate: the payload's null rate prints as
  // unknown, and the count of unidentified invocations sits beside it.
  const cells = CoordinationView.rollupCells(payload({ rollups: { retry_rate_pct: null, retries: 0, retry_unknown: 3 } }));
  assert.equal(cells[4].value,
    'unknown (0/8) · retry unknown for 3 invocations · excl. 2 conflicts in window, 1 replays all-time · paired_distinct_invocations');
});

test('the strip renders the cells from those fields, not recomputed ones', () => {
  const o = opts();
  const strip = CoordinationView.renderStrip(o.document, payload(), o);
  const rendered = findByClass(strip, 'coord-cell');
  assert.equal(rendered.length, 6);
  const text = textOf(strip);
  assert.match(text, /3 runs/);
  assert.match(text, /runs_in_window/);
  assert.match(text, /role unknown for 1\/3 runs/);
  assert.match(text, /excl\. 2 conflicts in window, 1 replays all-time/);
  assert.match(text, /abandoned 1 \(25\.0%\)/);
  // The percentages are the payload's: a payload that disagrees with the
  // counts still renders the payload's percentages (no renderer division).
  const shifted = payload({ rollups: { outcome_ok_pct: 12.5 } });
  assert.match(CoordinationView.rollupCells(shifted)[5].value, /ok 2 \(12\.5%\)/);
});

test('the split cell draws two segments from the two payload percentages', () => {
  const o = opts();
  const strip = CoordinationView.renderStrip(o.document, payload(), o);
  const coord = findByClass(strip, 'coord-split-coordinator')[0];
  const work = findByClass(strip, 'coord-split-worker')[0];
  assert.equal(coord.style.width, '25%');
  assert.equal(work.style.width, '75%');
  assert.equal(coord.title, 'coordinator 25.0%');
});

test('an empty window is one line and no zero cells', () => {
  const o = opts();
  const p = payload({ empty: true, rollups: { runs: 0 } });
  const strip = CoordinationView.renderStrip(o.document, p, o);
  assert.equal(findByClass(strip, 'coord-cell').length, 0);
  assert.equal(findByClass(strip, 'coord-empty')[0].textContent, CoordinationView.EMPTY_LINE);
  // runs==0 alone is the same empty state.
  assert.equal(CoordinationView.isEmpty(payload({ rollups: { runs: 0 } })), true);
});

test('the peak cell links the session list at that instant with the page scope', () => {
  const o = opts();
  const strip = CoordinationView.renderStrip(o.document, payload(), o);
  const peak = findByClass(strip, 'coord-cell-peak')[0];
  const value = findByClass(peak, 'coord-cell-value')[0];
  assert.equal(value.tagName, 'a', 'the peak value is the link');
  assert.match(value.href, /^#\/sessions\?/);
  assert.match(value.href, /range=7d/);
  assert.match(value.href, /project=alpha/);
  assert.match(value.href, /at=2026-10-15T09%3A30%3A00Z/);
  // A window with no peak keeps the cell and draws no link.
  const noPeak = CoordinationView.renderStrip(o.document, payload({ rollups: { peak: 0, peak_at: '' } }), o);
  assert.equal(findByClass(findByClass(noPeak, 'coord-cell-peak')[0], 'coord-cell-value')[0].tagName, 'span');
});

test('no cell carries a quality, effectiveness, health or grade word', () => {
  const o = opts();
  const text = textOf(CoordinationView.renderStrip(o.document, payload(), o)) + ' ' +
    textOf(CoordinationView.renderShareTable(o.document, payload({
      projects: [{ project: 'alpha', runs: 2, tokens: 100, blended_cost: 1.5, share_pct: 100, retry_rate_pct: 10 }],
    }), o));
  CoordinationView.FORBIDDEN_WORDS.forEach(function (word) {
    assert.equal(text.toLowerCase().indexOf(word), -1, 'strip says ' + word);
  });
});

test('a null rate prints unknown, never a zero percent', () => {
  const cells = CoordinationView.rollupCells(payload({
    rollups: {
      coordinator_pct: null, worker_pct: null, split_tokens: null,
      retry_rate_pct: null, retries: 0, eligible_calls: 0,
      outcome_ok_pct: null, outcome_error_pct: null, outcome_abandoned_pct: null, outcome_unknown_pct: null,
      agents_median: null, agents_p90: null,
    },
  }));
  assert.match(cells[1].value, /median unknown · p90 unknown/);
  assert.equal(cells[3].value, 'unknown / unknown');
  assert.match(cells[4].value, /^unknown \(0\/0\)/);
  assert.match(cells[5].value, /ok 2 \(unknown\)/);
  assert.doesNotMatch(cells[5].value, /0\.0%/);
});
