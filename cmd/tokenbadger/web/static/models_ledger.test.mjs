// Model ledger and waste ranking: three share columns, the one grain named
// per row-group, unknown/insufficient_n cells (never a zero), the sparkline
// from the payload, sortable columns, and the waste caption that prints the
// output floor and the cache-write exclusion.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ModelsView = require('./models.js');
const ProjectsTable = require('./projects_table.js');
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

function payload() {
  return {
    window: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T03:00:00Z' },
    bucket_width: 'hour',
    mix: { bucket_width: 'hour', buckets: [{ start: '2026-10-20T00:00:00Z', width: 'hour' }], series: [], families: [], empty: false },
    ledger: [
      {
        family: 'deepseek-floor', tokens: 1100, cost: 0.55, sessions: 2, rows: 3,
        tokens_pct: 55, cost_pct: 55, sessions_pct: 50,
        effective: { per_mtok: 0.5, blended_usd: 0.55, actual_usd: 0.55, shadow_usd: null, tokens: 1100, rows: 3 },
        speed: {
          family: 'deepseek-floor', grain: 'tokstats', boundary: 'client-derived/unverified (wait is not TTFT)',
          p50: 40, p90: 60, first_content_p50: 1900, first_content_p90: 4600,
          n: 5, insufficient_n: false, thinking_known: false,
        },
        sparkline: [0.1, null, 0.3],
      },
      {
        family: 'gpt-5.1-codex', tokens: null, cost: null, sessions: 1, rows: 1,
        tokens_pct: null, cost_pct: null, sessions_pct: 50,
        effective: { per_mtok: null, blended_usd: null, actual_usd: null, shadow_usd: null, null_reason: 'rate_unknown' },
        speed: { family: 'gpt-5.1-codex', grain: 'tokstats', p50: null, p90: null, n: 2, insufficient_n: true, thinking_known: true },
        sparkline: [],
      },
    ],
    waste: {
      sense: 'shadow', floor_tokens: 1000, top_n: 10,
      rows: [
        { key: '0123456789abcdef01234567', project: 'alpha', model: 'deepseek-floor', start: '2026-10-20T01:00:00Z', output_tokens: 4000, cost: 0.4, cost_per_output: 0.0001, sense: 'shadow' },
      ],
      below_floor: 2, rows_without_session: 1, cost_unknown: 3, output_unknown: 0,
    },
    providers: { rows: [], bands: [] },
    readiness: { claimable: true, gaps: [] },
    sources: {
      ledger: { cli: 'tokenbadger models --format json --since 2026-10-20T00:00:00Z', endpoint: '/api/v1/models?since=...' },
      waste: { cli: 'tokenbadger models --sense shadow', endpoint: '/api/v1/models?sense=shadow' },
    },
    empty: false,
  };
}

function opts(doc, over) {
  return Object.assign({
    document: doc, formatCost: ProjectsTable.formatCost, Provenance: Provenance, UrlState: UrlState,
    scope: UrlState.parseScope('#/models?range=8h').scope,
    envelope: {
      as_of: '2026-10-20T03:00:00Z', grain: 'tokstats', n: 2, n_unit: 'models',
      scope: { range: '8h' }, rate_card_version: 'card@1', subscription_model_version: 'sub@1',
    },
  }, over || {});
}

test('the ledger renders the three share columns with their denominators', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderLedger(doc, payload(), opts(doc));
  const text = textOf(card);
  assert.match(text, /Share of tokens/);
  assert.match(text, /Share of known cost/);
  assert.match(text, /Share of sessions/);
  assert.match(text, /55\.0%\s*·\s*1,100 tokens/);
  assert.match(text, /55\.0%\s*·\s*\$0\.55/);
  assert.match(text, /50\.0%\s*·\s*2 sessions/);
});

test('the row-group header names the one grain, its boundary and the thinking caveat', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderLedger(doc, payload(), opts(doc));
  const groups = findByClass(card, 'models-rowgroup');
  assert.equal(groups.length, 1);
  const text = textOf(groups[0]);
  assert.match(text, /grain tokstats/);
  assert.match(text, /client-derived\/unverified/);
  assert.match(text, /never merged/);
  assert.match(text, /thinking unknown/);
  // Every speed cell names the same grain; no cell carries a second one.
  const model = ModelsView.ledgerModel(payload(), 'cost', 'desc');
  assert.equal(model.grain, 'tokstats');
  assert.equal(model.rows.every(function (r) { return !r.speed.grain || r.speed.grain === model.grain; }), true);
});

test('unknown and insufficient_n render as words, never as a zero', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderLedger(doc, payload(), opts(doc));
  const text = textOf(card);
  assert.match(text, /unknown\s*·\s*rate unknown/);
  assert.match(text, new RegExp(ModelsView.INSUFFICIENT));
  assert.doesNotMatch(text, /\$0\.00/);
  assert.doesNotMatch(text, /\b0\.0 tok\/s/);
});

test('the sparkline is the payload series, null buckets left blank', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderLedger(doc, payload(), opts(doc));
  const sparks = findByClass(card, 'models-sparkline');
  assert.equal(sparks.length, 2);
  const bins = findByClass(sparks[0], 'models-spark-bin');
  assert.equal(bins.length, 3);
  assert.equal(bins[1].title, 'no recorded output in this bucket');
  assert.notEqual(bins[0].style.height, '0%');
  // The second row's payload sparkline is empty: no fabricated bins.
  assert.equal(findByClass(sparks[1], 'models-spark-bin').length, 0);
});

test('sorting by a column puts unknown cells last and ties by family', () => {
  const p = payload();
  const byCost = ModelsView.ledgerModel(p, 'cost', 'desc');
  assert.deepEqual(byCost.rows.map(function (r) { return r.family; }), ['deepseek-floor', 'gpt-5.1-codex']);
  const byP50 = ModelsView.ledgerModel(p, 'p50', 'asc');
  assert.equal(byP50.rows[0].family, 'deepseek-floor');
  assert.equal(byP50.rows[1].family, 'gpt-5.1-codex');
  const byModel = ModelsView.ledgerModel(p, 'model', 'asc');
  assert.deepEqual(byModel.rows.map(function (r) { return r.family; }), ['deepseek-floor', 'gpt-5.1-codex']);
});

test('the waste caption prints the floor and the cache-write exclusion', () => {
  const caption = ModelsView.wasteCaption(payload());
  assert.match(caption, /output floor 1,000 tokens/);
  assert.match(caption, /cache-write volume is not waste \(excluded by construction\)/);
  assert.match(caption, /shadow \$ \(subscription\)/);
  // The floor and the sense are the payload's, not a client constant.
  const actual = payload();
  actual.waste.sense = 'actual';
  actual.waste.floor_tokens = 2000;
  assert.match(ModelsView.wasteCaption(actual), /actual \$ \(metered\)/);
  assert.match(ModelsView.wasteCaption(actual), /2,000 tokens/);
});

test('waste rows link to the scoped sessions page and label their sense', () => {
  const doc = fakeDocument();
  const card = ModelsView.renderWaste(doc, payload(), opts(doc));
  const links = findByClass(card, 'models-waste-link');
  assert.equal(links.length, 1);
  // The row's key is the session the rank named: the link lands on that
  // detail with the page scope, not on a list the reader must search.
  assert.match(links[0].href, /^#\/sessions\/[0-9a-f]{24}\?range=8h/);
  assert.doesNotMatch(links[0].href, /[?&]key=/, 'the key is a path tail');
  const text = textOf(card);
  assert.match(text, /shadow/);
  assert.match(text, /2 sessions below the output floor \(not listed\)/);
  assert.match(text, /3 sessions with unknown cost \(excluded\)/);
});
