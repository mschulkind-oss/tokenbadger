// Tag bands: shaded regions laid out on the trend's own axis, named on hover,
// and a click that writes the canonical tag scope and nothing else. Two
// overlapping tags stay two regions — nothing is merged.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CacheView = require('./cache.js');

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

function findByClass(node, className, out) {
  const found = out || [];
  if (node.className && String(node.className).split(' ').indexOf(className) >= 0) found.push(node);
  (node.children || []).forEach(function (c) { findByClass(c, className, found); });
  return found;
}

const AXIS = { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T04:00:00Z' };

function payload(bands) {
  return {
    axis: AXIS,
    bucket_width: 'hour',
    denominator: 'cached/(input+cached)',
    buckets: [
      { start: '2026-10-20T00:00:00Z', end: '2026-10-20T01:00:00Z', cached_input_tokens: 300, uncached_input_tokens: 700, hit_rate_pct: 30, units: 3, units_unavailable: 0 },
      { start: '2026-10-20T01:00:00Z', end: '2026-10-20T02:00:00Z', cached_input_tokens: 800, uncached_input_tokens: 200, hit_rate_pct: 80, units: 2, units_unavailable: 0 },
    ],
    split: [],
    window: { pct: 50, units: 5, units_unavailable: 0 },
    bands: bands || [],
    empty: false,
    sources: { trend: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' } },
  };
}

test('bands come from the payload, clipped to the window and laid out on its axis', () => {
  const model = CacheView.trendModel(payload([
    { slug: 'streamlake-pinned', label: 'StreamLake pinned', since: '2026-10-20T01:00:00Z' },
  ]));
  assert.equal(model.bands.length, 1);
  const band = model.bands[0];
  assert.equal(band.slug, 'streamlake-pinned');
  assert.equal(band.label, 'StreamLake pinned');
  // 01:00 is 25% into the four-hour window; an open end runs to the axis end.
  assert.equal(band.left.toFixed(2), '25.00');
  assert.equal(band.width.toFixed(2), '75.00');
});

test('the band is a shaded region named on hover', () => {
  const doc = fakeDocument();
  const model = CacheView.trendModel(payload([
    { slug: 'streamlake-pinned', label: 'StreamLake pinned', since: '2026-10-20T01:00:00Z', until: '2026-10-20T03:00:00Z' },
  ]));
  const strip = CacheView.renderBands(doc, model, {});
  const bands = findByClass(strip, 'cache-band');
  assert.equal(bands.length, 1);
  assert.equal(bands[0].textContent, 'StreamLake pinned');
  assert.equal(bands[0].style.left, '25.00%');
  assert.equal(bands[0].style.width, '50.00%');
  assert.match(bands[0].title, /tag streamlake-pinned/);
  assert.match(bands[0].title, /StreamLake pinned/);
  assert.match(bands[0].title, /2026-10-20T01:00:00Z → 2026-10-20T03:00:00Z/);
});

test('a band click writes the canonical tag scope and nothing else', () => {
  const doc = fakeDocument();
  const model = CacheView.trendModel(payload([
    { slug: 'streamlake-pinned', label: 'StreamLake pinned', since: '2026-10-20T01:00:00Z' },
  ]));
  const seen = [];
  const strip = CacheView.renderBands(doc, model, { onTag: function (slug) { seen.push(slug); } });
  const band = findByClass(strip, 'cache-band')[0];
  band.listeners.click[0]();
  assert.deepEqual(seen, ['streamlake-pinned']);
});

test('two overlapping bands stay two regions', () => {
  const doc = fakeDocument();
  const model = CacheView.trendModel(payload([
    { slug: 'alpha', label: 'Alpha', since: '2026-10-20T00:00:00Z', until: '2026-10-20T03:00:00Z' },
    { slug: 'beta', label: 'Beta', since: '2026-10-20T01:00:00Z', until: '2026-10-20T04:00:00Z' },
  ]));
  assert.equal(model.bands.length, 2);
  const strip = CacheView.renderBands(doc, model, {});
  const bands = findByClass(strip, 'cache-band');
  assert.equal(bands.length, 2);
  assert.equal(bands[0].style.left, '0.00%');
  assert.equal(bands[0].style.width, '75.00%');
  assert.equal(bands[1].style.left, '25.00%');
  assert.equal(bands[1].style.width, '75.00%');
  // No merged region: each band keeps its own slug and label.
  assert.deepEqual(bands.map(function (b) { return b.attributes['data-cache-band']; }), ['alpha', 'beta']);
});

test('no axis and no bands are two different absences', () => {
  assert.deepEqual(CacheView.bandLayout({ bands: [{ slug: 'a' }] }), []);
  assert.deepEqual(CacheView.bandLayout({ axis: AXIS, bands: [] }), []);
});
