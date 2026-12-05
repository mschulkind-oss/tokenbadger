// Provider choice: share + consequence, tag bands as shaded ranges that set
// the global Tag scope, provider click that sets the global Provider scope,
// the day-precision caveat, and adherence n/a at zero floor requests.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ModelsView = require('./models.js');
const ProjectsTable = require('./projects_table.js');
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

function payload() {
  return {
    window: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T03:00:00Z' },
    bucket_width: 'hour',
    mix: { bucket_width: 'hour', buckets: [], series: [], empty: false },
    ledger: [], waste: { rows: [], floor_tokens: 1000 }, readiness: { claimable: true, gaps: [] },
    providers: {
      rows: [{
        provider: 'StreamLake', generations: 10, tokens: 1000,
        generation_share_pct: 100, token_share_pct: 100,
        effective: { per_mtok: 0.02, blended_usd: 0.02, actual_usd: 0.02, shadow_usd: null },
        cost_consequence_usd: 0.00002, floor_requests: 0, adherence_rate: null,
      }],
      generations: 10, tokens: 1000, precision: 'day',
      caveat: 'provider sequences are day-precision; switches are a lower bound — see Cache',
      floor_requests: 0, adherent: 0, adherence_rate: null, adherence_text: 'n/a',
      upstream: true,
      bands: [{ slug: 'streamlake-pinned', label: 'StreamLake pinned', since: '2026-10-20T01:00:00Z' }],
    },
    sources: {},
    empty: false,
  };
}

test('share and consequence render from the payload, with the day caveat', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderProviders(doc, payload(), { document: doc, formatCost: ProjectsTable.formatCost });
  const text = textOf(card);
  assert.match(text, /100\.0% · 10 gens/);
  assert.match(text, /100\.0% · 1,000 tokens/);
  assert.match(text, /\$0\.020\/Mtok/);
  assert.match(text, /day-precision/);
  assert.match(text, /see Cache/);
});

test('adherence is n/a at zero floor requests, never 100%', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderProviders(doc, payload(), { document: doc, formatCost: ProjectsTable.formatCost });
  const text = textOf(card);
  assert.match(text, /n\/a · 0 floor requests/);
  assert.match(text, /never 100%/);
  assert.doesNotMatch(text, /100\.0% of 0 floor requests/);
});

test('a tag band is a positioned range that sets the global tag scope', () => {
  const p = payload();
  const bands = ModelsView.bandLayout(p);
  assert.equal(bands.length, 1);
  assert.equal(bands[0].slug, 'streamlake-pinned');
  assert.equal(bands[0].left.toFixed(2), '33.33');
  assert.equal(bands[0].width.toFixed(2), '66.67');

  const doc = fakeDocument();
  let tag = '';
  const card = ModelsView.renderProviders(doc, p, { document: doc, onTag: function (slug) { tag = slug; } });
  const strip = findByClass(card, 'models-bands')[0];
  assert.equal(strip.children.length, 1);
  strip.children[0].listeners.click[0]();
  assert.equal(tag, 'streamlake-pinned');
});

test('a provider click sets the global provider scope', () => {
  const doc = fakeDocument();
  let provider = '';
  const card = ModelsView.renderProviders(doc, payload(), {
    document: doc, formatCost: ProjectsTable.formatCost,
    onProvider: function (name) { provider = name; },
  });
  const buttons = findByClass(card, 'models-provider-link');
  assert.equal(buttons.length, 1);
  buttons[0].listeners.click[0]();
  assert.equal(provider, 'StreamLake');
});

test('no generations renders the omission with its reason, not a zero share', () => {
  const p = payload();
  p.providers = { rows: [], bands: [], omitted: 'generations_log_unreadable', caveat: '', adherence_text: 'n/a', floor_requests: 0 };
  const doc = fakeDocument();
  const card = ModelsView.renderProviders(doc, p, { document: doc });
  const text = textOf(card);
  assert.match(text, /No provider generations in window \(generations_log_unreadable\)/);
  assert.doesNotMatch(text, /0\.0% of generations/);
});
