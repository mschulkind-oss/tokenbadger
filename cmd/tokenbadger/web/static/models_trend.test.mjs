// Mix trend: the stacked series come from the payload, the legend toggle
// writes `hide`, the Abs/% toggle renders the same payload twice without a
// refetch, and an empty window says so instead of drawing zeros.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ModelsView = require('./models.js');
const UrlState = require('./url_state.js');

function fakeDocument() {
  function node(tag) {
    return {
      tagName: tag, className: '', textContent: '', title: '', href: '', style: {}, type: '',
      children: [], attributes: {}, listeners: {},
      appendChild(child) { this.children.push(child); return child; },
      setAttribute(k, v) { this.attributes[k] = v; },
      addEventListener(name, fn) { (this.listeners[name] = this.listeners[name] || []).push(fn); },
    };
  }
  return { createElement: node, getElementById() { return null; } };
}

function textOf(node) {
  let out = node.textContent || '';
  (node.children || []).forEach(function (c) { out += ' ' + textOf(c); });
  return out;
}

function payload(over) {
  const base = {
    window: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T03:00:00Z' },
    bucket_width: 'hour',
    mix: {
      bucket_width: 'hour', share_top_n: 8,
      buckets: [
        { start: '2026-10-20T00:00:00Z', end: '2026-10-20T01:00:00Z', width: 'hour', tokens: 1000, cost: 0.5, sessions: 2 },
        { start: '2026-10-20T01:00:00Z', end: '2026-10-20T02:00:00Z', width: 'hour', tokens: 2000, cost: 1.0, sessions: 3 },
      ],
      series: [
        {
          family: 'deepseek-floor', other: false,
          points: [
            { start: '2026-10-20T00:00:00Z', tokens: 600, cost: 0.3, sessions: 1, token_share_pct: 60, cost_share_pct: 60, session_share_pct: 50 },
            { start: '2026-10-20T01:00:00Z', tokens: 500, cost: 0.25, sessions: 1, token_share_pct: 25, cost_share_pct: 25, session_share_pct: 33.3 },
          ],
        },
        {
          family: 'Other', other: true,
          points: [
            { start: '2026-10-20T00:00:00Z', tokens: 400, cost: 0.2, sessions: 1, token_share_pct: 40, cost_share_pct: 40, session_share_pct: 50 },
            { start: '2026-10-20T01:00:00Z', tokens: 1500, cost: 0.75, sessions: 2, token_share_pct: 75, cost_share_pct: 75, session_share_pct: 66.7 },
          ],
        },
      ],
      families: [], token_unknown_rows: 0, rows_without_session: 0, empty: false,
    },
    ledger: [], waste: {}, providers: { rows: [], bands: [] }, readiness: { claimable: true, gaps: [] },
    sources: { mix: { cli: 'tokenbadger models --format json', endpoint: '/api/v1/models' } },
    empty: false,
  };
  return Object.assign(base, over || {});
}

test('the stacked series are the payload series, in the payload order', () => {
  const m = ModelsView.trendModel(payload(), 'pct', []);
  assert.deepEqual(m.series.map(function (s) { return s.family; }), ['deepseek-floor', 'Other']);
  assert.equal(m.series[1].other, true);
  // Percent mode plots the payload's own token share, never a client division.
  assert.equal(m.series[0].points[0].value, 60);
  // Absolute mode plots the payload's absolute token count.
  const abs = ModelsView.trendModel(payload(), 'abs', []);
  assert.equal(abs.series[0].points[0].value, 600);
  assert.equal(abs.mode, 'abs');
});

test('a hidden series is off the stack, and the legend writes hide', () => {
  const p = payload();
  const m = ModelsView.trendModel(p, 'pct', ['Other']);
  assert.deepEqual(m.visible.map(function (s) { return s.family; }), ['deepseek-floor']);
  assert.equal(m.series[1].hidden, true);

  const doc = fakeDocument();
  let toggled = '';
  const card = ModelsView.renderTrend(doc, p, {
    document: doc, mode: 'pct', hidden: ['Other'],
    onToggle: function (family) { toggled = family; },
  });
  const legend = card.children.filter(function (c) { return c.className === 'models-legend'; })[0];
  assert.equal(legend.children.length, 2);
  assert.equal(legend.children[1].attributes['aria-pressed'], 'false');
  assert.match(textOf(legend.children[1]), /Other/);
  // The callback is the page's: it writes `hide` into the URL.
  legend.children[0].listeners.click[0]();
  assert.equal(toggled, 'deepseek-floor');
});

test('hide round-trips through the URL grammar as a page-local param', () => {
  const hash = UrlState.encodePage('models', UrlState.parseScope('#/models?range=8h').scope,
    { grain: 'tokstats', sense: 'actual', hide: 'deepseek-floor,Other' });
  assert.match(hash, /grain=tokstats/);
  assert.match(hash, /sense=actual/);
  assert.match(hash, /hide=deepseek-floor%2COther/);
  const local = UrlState.parseHash(hash);
  assert.equal(local.page, 'models');
  assert.equal(local.params.grain, 'tokstats');
  assert.equal(local.params.sense, 'actual');
  assert.equal(local.params.hide, 'deepseek-floor,Other');
  // The canonical scope layer never learns the page-local keys.
  const scope = UrlState.parseScope(hash);
  assert.equal(scope.ok, true);
  assert.equal(scope.scope.range, '8h');
});

test('Abs and Percent render the same payload without a refetch', () => {
  const doc = fakeDocument();
  const p = payload();
  const pct = ModelsView.renderTrend(doc, p, { document: doc, mode: 'pct' });
  const abs = ModelsView.renderTrend(doc, p, { document: doc, mode: 'abs' });
  const heights = function (card) {
    const chart = card.children.filter(function (c) { return c.className === 'models-trend-chart'; })[0];
    return chart.children[0].children[0].children.map(function (seg) { return seg.style.height; });
  };
  assert.deepEqual(heights(pct), ['60%', '40%']);
  // Absolute mode scales against the biggest bucket (2000 tokens), so the
  // same payload yields a different axis and no second fetch.
  assert.deepEqual(heights(abs), ['30%', '20%']);
  assert.match(textOf(pct), /share of tokens/);
  assert.match(textOf(abs), /stacked tokens/);
});

test('the hover names the exact absolute count and all three shares', () => {
  const title = ModelsView.pointTitle('deepseek-floor', {
    start: '2026-10-20T00:00:00Z', tokens: 600,
    token_share_pct: 60, cost_share_pct: 60, session_share_pct: 50,
  });
  assert.match(title, /600 tokens/);
  assert.match(title, /60\.0% of tokens/);
  assert.match(title, /60\.0% of known cost/);
  assert.match(title, /50\.0% of sessions/);
});

test('an empty window says so and draws no zero', () => {
  const p = payload();
  p.mix.empty = true;
  p.mix.buckets = [];
  p.mix.series = [];
  const doc = fakeDocument();
  const card = ModelsView.renderTrend(doc, p, { document: doc, mode: 'pct' });
  assert.match(textOf(card), new RegExp(ModelsView.EMPTY_LINE));
  const chart = card.children.filter(function (c) { return c.className === 'models-trend-chart'; });
  assert.equal(chart.length, 0);
  assert.doesNotMatch(textOf(card), /\$0|\b0 tokens\b/);
});

test('the Percent toggle is a share that sums to 100 and Absolute shows token counts', () => {
  const doc = fakeDocument();
  const p = payload();
  function segments(card) {
    const chart = card.children.filter(function (c) { return c.className === 'models-trend-chart'; })[0];
    return chart.children[0].children[0].children;
  }
  const pct = segments(ModelsView.renderTrend(doc, p, { document: doc, mode: 'pct' }));
  const total = pct.reduce(function (sum, seg) { return sum + parseFloat(seg.style.height); }, 0);
  assert.ok(Math.abs(total - 100) <= 2, 'percent segments sum to ' + total + '% within rounding');

  const abs = segments(ModelsView.renderTrend(doc, p, { document: doc, mode: 'abs' }));
  // Absolute mode's hover names the payload's token count, not a percentage.
  assert.match(abs[0].title, /600 tokens/);
  assert.match(abs[1].title, /400 tokens/);
});
