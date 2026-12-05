// Savings card: two labeled figures (never one unlabeled "savings $"), the
// card version and the excluded count in the caption, and a shadow figure that
// is n/a with its reason — never $0.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CacheView = require('./cache.js');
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

const CAPTION = 'card catalog-6: $0.150 uncached / $0.003 cached per Mtok over 3 metered row(s), 500,000 cached tokens; excl. 1 model(s), rate unknown (1,000 cached tokens); excl. 2 reported-bill row(s); shadow n/a — the capacity model prices cached and uncached tokens alike (fee_over_capacity-v1)';

function payload(over) {
  return Object.assign({
    axis: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T04:00:00Z' },
    bucket_width: 'hour', denominator: 'cached/(input+cached)',
    buckets: [], split: [], bands: [], empty: true,
    window: { pct: null, null_reason: 'no_units_with_token_fields' },
    savings: {
      savings_actual_usd: 0.0735,
      savings_shadow_usd: null,
      shadow_null_reason: 'capacity_model_has_no_cache_rate',
      rate_card_version: 'catalog-6',
      uncached_rate_per_m: 0.15,
      cached_rate_per_m: 0.003,
      cached_tokens: 500000,
      excluded_models: ['mystery-model'],
      excluded_cached_tokens: 1000,
      excluded_reported_rows: 2,
      caption: CAPTION,
    },
    flapping: { sessions_total: 0, sessions_multi_provider: 0, switches_label: 'lower bound', impact_claimable: false, candidates_note: 'note', first_seen: [], cold_heavy: { rows: [] } },
    sources: { savings: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' } },
  }, over || {});
}

function options(doc, over) {
  return Object.assign({
    document: doc, UrlState: UrlState,
    scope: UrlState.parseScope('#/cache?range=8h&tag=streamlake-pinned').scope,
    envelope: { as_of: '2026-10-20T04:00:00Z', n: 3, n_unit: 'rows', scope: { range: '8h' } },
  }, over || {});
}

test('the card prints two labeled figures, never one unlabeled savings dollar', () => {
  const doc = fakeDocument();
  const card = CacheView.renderSavings(doc, payload(), options(doc));
  const figures = findByClass(card, 'cache-figure');
  assert.equal(figures.length, 2);
  assert.equal(figures[0].attributes['data-cache-figure'], 'actual');
  assert.match(textOf(figures[0]), /actual \$ saved \(metered routes\)/);
  assert.match(textOf(figures[0]), /\$0\.0735/);
  assert.equal(figures[1].attributes['data-cache-figure'], 'shadow');
  assert.match(textOf(figures[1]), /shadow \$ saved \(subscription routes\)/);
});

test('the caption names the card version and the excluded count, and the excluded models are listed', () => {
  const doc = fakeDocument();
  const card = CacheView.renderSavings(doc, payload(), options(doc));
  const caption = findByClass(card, 'cache-caption')[0];
  assert.equal(caption.textContent, CAPTION);
  assert.match(caption.textContent, /card catalog-6/);
  assert.match(caption.textContent, /excl\. 1 model\(s\), rate unknown/);
  const text = textOf(card);
  assert.match(text, /excl\. 1 model\(s\), rate unknown: mystery-model/);
  assert.match(text, /1,000 cached tokens not priced/);
  assert.match(text, /2 reported-bill row\(s\) excluded/);
});

test('the shadow figure is n/a with its capacity-model reason, never $0', () => {
  const doc = fakeDocument();
  const card = CacheView.renderSavings(doc, payload(), options(doc));
  const text = textOf(card);
  assert.match(text, /n\/a — the capacity model prices cached and uncached tokens alike/);
  assert.match(text, /capacity_model_has_no_cache_rate/);
  assert.doesNotMatch(text, /\$0(?![\d.])|\$0\.00\b/);
});

test('a null actual figure names its reason instead of a zero dollar', () => {
  const doc = fakeDocument();
  const p = payload();
  p.savings.savings_actual_usd = null;
  p.savings.actual_null_reason = 'no_metered_rows_with_known_cache';
  const card = CacheView.renderSavings(doc, p, options(doc));
  const figures = findByClass(card, 'cache-figure');
  assert.match(textOf(figures[0]), /unknown \(no_metered_rows_with_known_cache\)/);
  assert.doesNotMatch(textOf(figures[0]), /\$0/);
});

test('the hover states the arithmetic from the payload operands and the card', () => {
  const model = CacheView.savingsModel(payload());
  const hover = CacheView.savingsHover(model);
  assert.match(hover, /cached 500,000 tokens × \(\$0\.150 − \$0\.003\) per Mtok ÷ 1e6 at card catalog-6/);
  const doc = fakeDocument();
  const card = CacheView.renderSavings(doc, payload(), options(doc));
  const actual = findByClass(card, 'cache-figure-value')[0];
  assert.equal(actual.title, hover);
});

test('the card links to #/models carrying the canonical scope', () => {
  const doc = fakeDocument();
  const card = CacheView.renderSavings(doc, payload(), options(doc));
  const link = findByClass(card, 'cache-link')[0];
  assert.equal(link.href, UrlState.encodeScope('models', options(doc).scope));
  assert.match(link.href, /^#\/models\?/);
  assert.match(link.href, /tag=streamlake-pinned/);
  assert.match(link.textContent, /per-model effective \$\/Mtok/);
});
