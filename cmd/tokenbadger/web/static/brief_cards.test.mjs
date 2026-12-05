// Brief cards: a null cost renders unknown (never a zero), the Δ names the
// prior count, the actual/shadow split and the concurrency source label are
// present, and an empty window says so.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const BriefView = require('./brief.js');
const ProjectsTable = require('./projects_table.js');
const Provenance = require('./provenance.js');
const UrlState = require('./url_state.js');

function fakeDocument() {
  function node(tag) {
    return {
      tagName: tag, className: '', textContent: '', title: '', href: '', style: {},
      children: [], attributes: {},
      appendChild(child) { this.children.push(child); return child; },
      setAttribute(k, v) { this.attributes[k] = v; },
      addEventListener() {},
    };
  }
  return { createElement: node, getElementById() { return null; } };
}

function findByClass(node, className) {
  const found = [];
  (function walk(n) {
    if (!n) return;
    if ((n.className || '').split(' ').indexOf(className) >= 0) found.push(n);
    (n.children || []).forEach(walk);
  })(node);
  return found;
}

function textOf(node) {
  let out = node.textContent || '';
  (node.children || []).forEach(function (c) { out += ' ' + textOf(c); });
  return out;
}

function payload(over) {
  const base = {
    window: { since: '2026-10-11T16:00:00Z', as_of: '2026-10-12T00:00:00Z' },
    totals: {
      blended_cost: { blended: 1.5, actual: 0.5, shadow: 1.0 },
      trailing_median_cost: 0.75, delta: 100, delta_null_reason: '',
      tokens: 100, tokens_output: 40, sessions: 2, rows: 3,
      cache_hit_rate: { pct: 80, denominator: 'cached/(input+cached)' },
      priors_known: 7,
    },
    delta_basis: 'trailing_same_length_windows',
    cache_denominator: 'cached/(input+cached)',
    top_projects: [{ repo: 'alpha', blended_cost: 1.5, share_pct: 100, dominant_model: 'm1' }],
    known_cost: 1.5, unknown_rows: 0,
    top_sessions: [{ key: '0123456789abcdef01234567', project: 'alpha', model: 'm1', start: '2026-10-11T17:00:00Z', blended_cost: 1.5, tokens_output: 40 }],
    peak_concurrency: { peak: 2, at: '2026-10-11T18:30:00Z', source: 'session_intervals_v1', bins: [1, null, 2] },
    events: [], events_omitted: [],
    share_label: 'known_cost',
  };
  return Object.assign(base, over || {});
}

test('a null cost renders unknown, never a zero', () => {
  const p = payload();
  p.totals.blended_cost = { blended: null, actual: null, shadow: null };
  p.top_projects = [{ repo: 'alpha', blended_cost: null, share_pct: null, dominant_model: null }];
  const doc = fakeDocument();
  const opts = { document: doc, formatCost: ProjectsTable.formatCost, UrlState: UrlState, scope: UrlState.parseScope('#/brief?range=8h').scope };
  const text = textOf(BriefView.renderSummary(doc, p, opts)) + textOf(BriefView.renderTopProjects(doc, p, opts));
  assert.match(text, /cost unknown/);
  assert.doesNotMatch(text, /\$0\.00/);
  assert.match(text, /share of known cost/);
});

test('the delta names the prior count and never says last week', () => {
  const p = payload();
  assert.match(BriefView.deltaText(p), /vs median of 7 same-length windows/);
  assert.match(BriefView.deltaText(p), /trailing_same_length_windows/);
  assert.doesNotMatch(BriefView.deltaText(p), /last week/);
  const few = payload();
  few.totals.delta = null;
  few.totals.priors_known = 2;
  few.totals.delta_null_reason = 'fewer_than_3_prior_windows';
  assert.equal(BriefView.deltaText(few), 'unknown — fewer than 3 prior windows');
});

test('a null delta prints the reason the payload names, never a prior count', () => {
  // The live 8h window returns delta_null_reason=unknown_cost with
  // priors_known=1: the delta is null because the window total is unknown,
  // which "fewer than 3 prior windows" would misstate.
  const unknown = payload();
  unknown.totals.delta = null;
  unknown.totals.delta_null_reason = 'unknown_cost';
  assert.equal(BriefView.deltaText(unknown), 'unknown — the window cost is unknown');
  assert.doesNotMatch(BriefView.deltaText(unknown), /fewer than 3/);

  const zero = payload();
  zero.totals.delta = null;
  zero.totals.delta_null_reason = 'zero_previous_cost';
  assert.equal(BriefView.deltaText(zero), 'unknown — the prior windows priced to zero');
  assert.doesNotMatch(BriefView.deltaText(zero), /fewer than 3/);

  // An unstated reason claims nothing rather than inventing a shortage.
  const bare = payload();
  bare.totals.delta = null;
  bare.totals.delta_null_reason = '';
  assert.equal(BriefView.deltaText(bare), BriefView.DELTA_UNKNOWN);
  assert.doesNotMatch(BriefView.deltaText(bare), /fewer than 3/);

  // The card body prints the same line the helper returns.
  const doc = fakeDocument();
  const card = textOf(BriefView.renderSummary(doc, unknown, { document: doc, formatCost: ProjectsTable.formatCost }));
  assert.match(card, /the window cost is unknown/);
});

test('the summary dollar hover names the null reason the payload carries', () => {
  const p = payload();
  p.totals.blended_cost = {
    blended: null, actual: null, shadow: null,
    explain: { components: { blended_usd: null }, null_reasons: { blended: 'capacity_unknown' } },
  };
  const doc = fakeDocument();
  const section = BriefView.renderSummary(doc, p, {
    document: doc, formatCost: ProjectsTable.formatCost, Provenance: Provenance,
  });
  const cost = section.children.filter(function (c) { return c.className === 'brief-cost'; })[0];
  assert.equal(cost.title, 'cost unknown (capacity_unknown)');
});

test('the summary carries the actual/shadow split and the cache denominator', () => {
  const doc = fakeDocument();
  const text = textOf(BriefView.renderSummary(doc, payload(), { document: doc, formatCost: ProjectsTable.formatCost }));
  assert.match(text, /actual/);
  assert.match(text, /shadow/);
  assert.match(text, /blended cost — actual \+ shadow/);
  assert.match(text, /cached\/\(input\+cached\)/);
});

test('the concurrency card labels its interval source and its peak', () => {
  const doc = fakeDocument();
  const c = BriefView.concurrencyText(payload());
  assert.equal(c.headline, '2 sessions at 18:30');
  assert.equal(c.source, 'session_intervals_v1');
  assert.match(textOf(BriefView.renderConcurrency(doc, payload(), { document: doc })), /session_intervals_v1/);
});

test('an empty window says so and renders no zeros', () => {
  const doc = fakeDocument();
  const empty = payload();
  empty.totals.rows = 0;
  empty.top_projects = [];
  empty.top_sessions = [];
  empty.peak_concurrency = { peak: 0, at: '', source: 'session_intervals_v1', bins: [] };
  const container = fakeDocument().createElement('div');
  BriefView.render(container, empty, { document: doc, formatCost: ProjectsTable.formatCost, UrlState: UrlState });
  const text = textOf(container);
  // One empty state, one sentence: the feed says what every card says, and
  // the quiet-window line ("nothing unusual") never appears over no rows.
  assert.match(text, /No activity in window\./);
  assert.doesNotMatch(text, /Nothing unusual in this window/);
  assert.match(text, /no sessions/);
  assert.doesNotMatch(text, /\$0\.00/);
});

test('the sparkline leaves a null bin blank', () => {
  const doc = fakeDocument();
  const spark = BriefView.sparkline(doc, [1, null, 2]);
  assert.equal(spark.children.length, 3);
  assert.equal(spark.children[1].style.height, '0%');
  assert.equal(spark.children[2].style.height, '100%');
});

test('the top-session row and the peak click carry the session key and instant', () => {
  const doc = fakeDocument();
  const opts = { document: doc, formatCost: ProjectsTable.formatCost, UrlState: UrlState, scope: UrlState.parseScope('#/brief?range=8h&project=alpha').scope };
  const p = payload();
  const sessions = BriefView.renderTopSessions(doc, p, opts);
  const link = findByClass(sessions, 'brief-row-link')[0];
  assert.equal(link.href, '#/sessions/0123456789abcdef01234567?range=8h&project=alpha');
  const peak = findByClass(BriefView.renderConcurrency(doc, p, opts), 'brief-peak')[0];
  assert.match(peak.href, /^#\/sessions\?/);
  assert.match(peak.href, /at=2026-10-11T18%3A30%3A00Z/);
  assert.match(peak.href, /project=alpha/);
  // A row without a key still links the scoped list, never a broken tail.
  const keyless = payload();
  keyless.top_sessions = [{ project: 'alpha', model: 'm1', start: 'x', blended_cost: 1.5, tokens_output: 1 }];
  const fallback = findByClass(BriefView.renderTopSessions(doc, keyless, opts), 'brief-row-link')[0];
  assert.equal(fallback.href, '#/sessions?range=8h&project=alpha');
});
