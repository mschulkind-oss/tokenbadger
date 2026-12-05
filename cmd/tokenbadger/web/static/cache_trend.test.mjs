// Hit-rate trend and the total-vs-uncached split: one line from the payload's
// buckets, the denominator printed verbatim in the header, no smoothing
// control, and the split sharing the trend's buckets and x labels.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CacheView = require('./cache.js');
const Provenance = require('./provenance.js');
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

function findByClass(node, className, out) {
  const found = out || [];
  if (node.className && String(node.className).split(' ').indexOf(className) >= 0) found.push(node);
  (node.children || []).forEach(function (c) { findByClass(c, className, found); });
  return found;
}

function findTags(node, tag, out) {
  const found = out || [];
  if (node.tagName === tag) found.push(node);
  (node.children || []).forEach(function (c) { findTags(c, tag, found); });
  return found;
}

const DENOMINATOR = 'cached/(input+cached)';

function buckets() {
  return [
    {
      start: '2026-10-20T00:00:00Z', end: '2026-10-20T01:00:00Z',
      cached_input_tokens: 300, uncached_input_tokens: 700, hit_rate_pct: 30,
      denominator: DENOMINATOR, units: 3, units_unavailable: 0, input_convention: 'includes_cached',
    },
    {
      start: '2026-10-20T01:00:00Z', end: '2026-10-20T02:00:00Z',
      cached_input_tokens: 800, uncached_input_tokens: 200, hit_rate_pct: 80,
      denominator: DENOMINATOR, units: 2, units_unavailable: 0, input_convention: 'includes_cached',
    },
    {
      start: '2026-10-20T02:00:00Z', end: '2026-10-20T03:00:00Z',
      cached_input_tokens: null, uncached_input_tokens: null, hit_rate_pct: null,
      denominator: DENOMINATOR, units: 0, units_unavailable: 2,
      null_reason: 'no_units_with_token_fields',
    },
    {
      start: '2026-10-20T03:00:00Z', end: '2026-10-20T04:00:00Z',
      cached_input_tokens: 0, uncached_input_tokens: 500, hit_rate_pct: 0,
      denominator: DENOMINATOR, units: 1, units_unavailable: 0, input_convention: 'excludes_cached',
    },
  ];
}

function payload() {
  const b = buckets();
  return {
    axis: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T04:00:00Z' },
    bucket_width: 'hour',
    denominator: DENOMINATOR,
    buckets: b,
    split: b,
    window: {
      pct: 45.5, cached: 1100, input: 1400, denominator: DENOMINATOR,
      units: 6, units_unavailable: 2,
    },
    per_tag: [],
    bands: [],
    empty: false,
    savings: { savings_actual_usd: 0.5, savings_shadow_usd: null, shadow_null_reason: 'capacity_model_has_no_cache_rate', rate_card_version: 'catalog-6', excluded_models: [], caption: '' },
    flapping: { sessions_total: 0, sessions_multi_provider: 0, switches_label: 'lower bound', impact_claimable: false, candidates_note: 'note', first_seen: [], cold_heavy: { rows: [] } },
    sources: {
      trend: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      split: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      savings: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      flapping: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
    },
  };
}

const envelope = {
  as_of: '2026-10-20T04:00:00Z', n: 6, n_unit: 'rows',
  scope: { range: '8h' }, tag_scope: [], rate_card_version: 'catalog-6',
  partial: false, coverage: [{ status: 'available', units: 6 }],
};

function options(doc, over) {
  return Object.assign({
    document: doc, Provenance: Provenance, UrlState: UrlState,
    scope: UrlState.parseScope('#/cache?range=8h').scope, envelope: envelope,
  }, over || {});
}

test('the trend draws one line from the payload buckets, holding each bucket across its own span', () => {
  const doc = fakeDocument();
  const p = payload();
  const model = CacheView.trendModel(p);
  assert.equal(model.width, 'hour');
  assert.equal(model.points.length, 4);
  // Three buckets carry a rate; the unavailable one draws nothing.
  assert.equal(model.points.filter(function (pt) { return pt.pct !== null; }).length, 3);
  const card = CacheView.renderTrend(doc, p, options(doc));
  assert.equal(findByClass(card, 'cache-line-hold').length, 3);
  assert.equal(findByClass(card, 'cache-point').length, 3);
  // One vertical step between the first two buckets; the null bucket breaks
  // the line rather than interpolating across it.
  assert.equal(findByClass(card, 'cache-line-step').length, 1);
  // The hold sits where the clock says: bucket 0 spans 0-25% of the window and
  // its rate is 30%.
  const holds = findByClass(card, 'cache-line-hold');
  assert.equal(holds[0].style.left, '0.00%');
  assert.equal(holds[0].style.width, '25.00%');
  assert.equal(holds[0].style.bottom, '30.00%');
  // The hover prints bucket start/end, cached, input, rate and n.
  assert.match(holds[0].title, /2026-10-20T00:00:00Z\.\.2026-10-20T01:00:00Z/);
  assert.match(holds[0].title, /cached 300/);
  assert.match(holds[0].title, /input 700/);
  assert.match(holds[0].title, /rate 30\.0%/);
  assert.match(holds[0].title, /n=3 observations/);
  // A measured zero over a non-empty denominator is the only legal zero.
  const last = holds[2];
  assert.match(last.title, /rate 0\.0%/);
});

test('the denominator string is printed verbatim in the panel header, and the window rate states its denominator', () => {
  const doc = fakeDocument();
  const card = CacheView.renderTrend(doc, payload(), options(doc));
  const header = findByClass(card, 'cache-denominator')[0];
  assert.equal(header.textContent, 'hit rate = cached/(input+cached)');
  const text = textOf(card);
  assert.match(text, /window rate 45\.5% over 6 observations \(2 without token fields excluded\)/);
  // A null window rate names its reason instead of printing 0%.
  const p = payload();
  p.window = { pct: null, null_reason: 'no_units_with_token_fields', units: 0, units_unavailable: 4 };
  assert.match(textOf(CacheView.renderTrend(doc, p, options(doc))), /window rate unknown \(no_units_with_token_fields\)/);
});

test('the trend ships no smoothing control and no per-bucket aggregation choice', () => {
  const doc = fakeDocument();
  const card = CacheView.renderTrend(doc, payload(), options(doc));
  assert.equal(findByClass(card, 'cache-smoothing').length, 0);
  assert.equal(findTags(card, 'select').length, 0);
  assert.doesNotMatch(textOf(card), /smooth/i);
  assert.doesNotMatch(textOf(card), /aggregat/i);
});

test('an empty window renders the empty line, never a zero line', () => {
  const doc = fakeDocument();
  const p = payload();
  p.buckets = [];
  p.split = [];
  p.window = { pct: null, null_reason: 'no_units_with_token_fields', units: 0, units_unavailable: 0 };
  p.empty = true;
  const card = CacheView.renderTrend(doc, p, options(doc));
  assert.match(textOf(card), new RegExp(CacheView.EMPTY_LINE));
  assert.equal(findByClass(card, 'cache-plot').length, 0);
  assert.doesNotMatch(textOf(card), /0\.0%/);
});

test('the split bars are the trend buckets, in order, sharing one axis and one label row', () => {
  const doc = fakeDocument();
  const p = payload();
  const trend = CacheView.trendModel(p);
  const split = CacheView.splitModel(p);
  assert.equal(split.columns.length, trend.points.length);
  split.columns.forEach(function (c, i) {
    assert.equal(c.start, trend.points[i].start);
    assert.equal(c.left, trend.points[i].left);
    assert.equal(c.right, trend.points[i].right);
    assert.equal(c.label, trend.points[i].label);
  });
  const trendCard = CacheView.renderTrend(doc, p, options(doc));
  const splitCard = CacheView.renderSplit(doc, p, options(doc));
  const trendLabels = findByClass(trendCard, 'cache-xtick').map(function (n) { return n.textContent; });
  const splitLabels = findByClass(splitCard, 'cache-xtick').map(function (n) { return n.textContent; });
  assert.deepEqual(splitLabels, trendLabels);
  // Stacked uncached below, cached above, on one token scale (max total 1000).
  const cols = findByClass(splitCard, 'cache-split-col');
  assert.equal(cols.length, 4);
  const uncached = findByClass(cols[0], 'cache-split-uncached')[0];
  const cached = findByClass(cols[0], 'cache-split-cached')[0];
  assert.equal(uncached.style.height, '70.00%');
  assert.equal(cached.style.height, '30.00%');
  // The bar's hover names cached + uncached + total = the trend's denominator.
  assert.match(cols[0].title, /cached 300 \+ uncached 700 = 1,000 \(the trend’s denominator\)/);
});

test('an SDK-convention bucket is labeled on the affected row, not in a banner', () => {
  const doc = fakeDocument();
  const p = payload();
  const card = CacheView.renderTrend(doc, p, options(doc));
  const holds = findByClass(card, 'cache-line-hold');
  assert.match(holds[2].title, /input excludes cached \(SDK convention\)/);
  // The transcript buckets carry no such label.
  assert.doesNotMatch(holds[0].title, /excludes cached/);
  const split = CacheView.renderSplit(doc, p, options(doc));
  const cols = findByClass(split, 'cache-split-col');
  assert.match(cols[3].title, /input excludes cached \(SDK convention\)/);
  assert.doesNotMatch(cols[0].title, /excludes cached/);
});

test('a multi-tag scope renders per-tag aggregates and no blended window rate', () => {
  const doc = fakeDocument();
  const p = payload();
  p.window = { pct: null, null_reason: 'multi_tag_scope', units: 6, units_unavailable: 0 };
  p.per_tag = [
    { slug: 'alpha', rate: { pct: 12.5, units: 4, units_unavailable: 0, denominator: DENOMINATOR } },
    { slug: 'beta', rate: { pct: null, null_reason: 'zero_denominator', units: 1, units_unavailable: 0, denominator: DENOMINATOR } },
  ];
  const card = CacheView.renderTrend(doc, p, options(doc));
  assert.match(textOf(card), /unknown \(multi_tag_scope\)/);
  const rows = findByClass(card, 'cache-pertag-row');
  assert.equal(rows.length, 2);
  assert.equal(rows[0].attributes['data-cache-pertag'], 'alpha');
  assert.match(textOf(rows[0]), /12\.5%/);
  assert.match(textOf(rows[1]), /unknown \(zero_denominator\)/);
});
