// The Cache page in the shipped markup and wiring: the nav label, the panel it
// mounts, the hash it writes (canonical scope only — no page-local param), and
// a full render through the stub document that must not throw (the DOM-level
// "no console error" gate; the repo ships no chromium harness, so the shipped
// renderer runs against a document stub, as models_page.test.mjs does).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CacheView = require('./cache.js');
const Provenance = require('./provenance.js');
const ProjectsTable = require('./projects_table.js');
const UrlState = require('./url_state.js');

const dir = path.dirname(fileURLToPath(import.meta.url));
const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8');
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');
const urlStateSrc = fs.readFileSync(path.join(dir, 'url_state.js'), 'utf8');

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

function payload() {
  const buckets = [{
    start: '2026-10-20T00:00:00Z', end: '2026-10-20T01:00:00Z',
    cached_input_tokens: 300, uncached_input_tokens: 700, hit_rate_pct: 30,
    denominator: 'cached/(input+cached)', units: 3, units_unavailable: 0,
    input_convention: 'includes_cached',
  }];
  return {
    axis: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T04:00:00Z' },
    bucket_width: 'hour',
    denominator: 'cached/(input+cached)',
    buckets: buckets,
    split: buckets,
    window: { pct: 30, cached: 300, input: 700, units: 3, units_unavailable: 0 },
    per_tag: [],
    bands: [{ slug: 'streamlake-pinned', label: 'StreamLake pinned', since: '2026-10-20T01:00:00Z' }],
    empty: false,
    savings: {
      savings_actual_usd: 0.0001, savings_shadow_usd: null,
      shadow_null_reason: 'capacity_model_has_no_cache_rate',
      rate_card_version: 'catalog-6', uncached_rate_per_m: 0.15, cached_rate_per_m: 0.003,
      cached_tokens: 300, excluded_models: [], caption: 'card catalog-6: shadow n/a',
    },
    flapping: {
      sessions_total: 2, sessions_multi_provider: 1, multi_ratio_pct: 50,
      switches_lower_bound: 1, switches_per_session: 0.5,
      switches_label: 'lower bound — generations log is day-precision',
      switches_caveat: 'switches are a lower bound', precision: 'day',
      generations_as_of: '2026-10-19T00:00:00Z',
      first_seen: [], cold_heavy: { rows: [], floor_tokens: 1000, top_n: 10 },
      impact_claimable: false, impact_reason: 'session_keyed_route_log_absent',
      candidates_note: 'Correlation candidates — impact rows suggest, not prove, cache impact until session-keyed route logging exists (Open Q6). No miss↔switch join is claimed.',
    },
    sources: {
      trend: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      split: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      savings: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
      flapping: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' },
    },
  };
}

function options(doc) {
  return {
    document: doc, formatCost: ProjectsTable.formatCost, Provenance: Provenance, UrlState: UrlState,
    scope: UrlState.parseScope('#/cache?range=8h').scope,
    envelope: { as_of: '2026-10-20T04:00:00Z', n: 3, n_unit: 'rows', scope: { range: '8h' }, stale: [], coverage: [] },
    onTag: function () {},
  };
}

test('the nav ships one Cache entry and the panel it mounts', () => {
  assert.match(html, /<a class="nav-tab" data-tab="tab-cache" data-nav="cache" href="#\/cache">Cache<\/a>/);
  assert.doesNotMatch(html, /Cache Lifetimes/);
  assert.match(html, /<section id="tab-cache" class="tab-panel">/);
  assert.match(html, /<h2>Cache<\/h2>/);
  assert.match(html, /id="cache-freshness"/);
  assert.match(html, /id="cache-body"/);
  assert.match(html, /<script src="cache\.js"><\/script>/);
  // The retired lifetimes markup and its vendor selector are gone.
  assert.doesNotMatch(html, /cache-vendor-filter/);
  assert.doesNotMatch(html, /stat-cache-halflife/);
  assert.doesNotMatch(html, /cache-decay-tbody/);
});

test('app.js routes #/cache through the canonical scope and the R4 payload', () => {
  assert.match(appSrc, /cache: 'Cache', sessions: 'Sessions',/);
  assert.match(appSrc, /case 'tab-cache': \{[\s\S]{0,320}return U\.encodeScope\('cache', scope\);/);
  assert.match(appSrc, /fetchCache\(\)/);
  assert.match(appSrc, /CacheView\.render\(body, data,/);
  assert.match(appSrc, /setScopeField\('cache', 'tag', \[slug\], fetchCache\)/);
  // The legacy panel's fetcher, renderer and selector are gone with it.
  assert.doesNotMatch(appSrc, /fetchCacheLifetimes/);
  assert.doesNotMatch(appSrc, /renderCacheLifetimes/);
  assert.doesNotMatch(appSrc, /cacheVendorFilter/);
});

test('#/cache has no page-local parameter, and an old vendor link still parses', () => {
  assert.match(urlStateSrc, /cache: \{\},/);
  const bare = UrlState.parseHash('#/cache');
  assert.equal(bare.page, 'cache');
  assert.deepEqual(bare.params, {});
  assert.deepEqual(Object.keys(UrlState.SPECS.cache), []);
  const scoped = UrlState.parseScope('#/cache?range=8h&project=alpha&tag=streamlake-pinned');
  assert.equal(scoped.ok, true);
  assert.equal(UrlState.encodeScope('cache', scoped.scope), '#/cache?range=8h&project=alpha&tag=streamlake-pinned');
  // url_state preserves an unknown param, so a pre-R4 link keeps loading; the
  // page ignores it because SPECS.cache has no vendor key.
  const legacy = UrlState.parseHash('#/cache?vendor=all');
  assert.equal(legacy.page, 'cache');
  assert.equal(legacy.params.vendor, 'all');
  assert.equal(UrlState.parseHash('#/cache').params.vendor, undefined);
});

test('the whole page mounts four cards in the design order without throwing', () => {
  const doc = fakeDocument();
  const container = doc.createElement('div');
  assert.doesNotThrow(function () { CacheView.render(container, payload(), options(doc)); });
  assert.deepEqual(container.children.map(function (c) { return c.id; }),
    ['cache-trend-card', 'cache-split-card', 'cache-savings-card', 'cache-flapping-card']);
  const text = textOf(container);
  assert.match(text, /Hit-rate trend/);
  assert.match(text, /Total vs uncached input/);
  assert.match(text, /Savings at the pinned card/);
  assert.match(text, /Flapping/);
  assert.match(text, /Correlation candidates/);
  // Every card names its reproducing command from the payload.
  assert.equal(findByClass(container, 'cache-source').length, 4);
});

test('an empty payload mounts the empty states and no fabricated zero', () => {
  const doc = fakeDocument();
  const container = doc.createElement('div');
  const p = payload();
  p.empty = true;
  p.buckets = [];
  p.split = [];
  p.bands = [];
  p.window = { pct: null, null_reason: 'no_units_with_token_fields', units: 0, units_unavailable: 0 };
  p.flapping = {
    sessions_total: 0, sessions_multi_provider: 0, multi_ratio_pct: null,
    null_reason: 'no_sessions_in_window', switches_lower_bound: 0, switches_per_session: null,
    switches_label: 'lower bound — generations log is day-precision', precision: 'day',
    omitted: 'generations_log_unreadable', first_seen: [],
    cold_heavy: { rows: [], floor_tokens: 1000, top_n: 10 },
    impact_claimable: false, impact_reason: 'session_keyed_route_log_absent',
    candidates_note: 'Correlation candidates — no join claimed.',
  };
  assert.doesNotThrow(function () { CacheView.render(container, p, options(doc)); });
  const text = textOf(container);
  assert.match(text, new RegExp(CacheView.EMPTY_LINE));
  assert.match(text, /unknown \(no_units_with_token_fields\)/);
  assert.match(text, /flapping omitted: generations_log_unreadable/);
  assert.match(text, /No session above the output floor in window\./);
  assert.doesNotMatch(text, /\$0\.0000/);
});
