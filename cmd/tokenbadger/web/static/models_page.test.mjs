// The whole Models page: one payload mounts the four cards in the design's
// order, with the readiness slot in the answer area — and an empty payload
// mounts the empty states without throwing (the DOM-level "no console error"
// gate; the repo ships no chromium harness, so the shipped renderer is run
// against a document stub).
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

const envelope = {
  as_of: '2026-10-20T03:00:00Z', grain: 'tokstats', n: 1, n_unit: 'models',
  scope: { range: '8h' }, tag_scope: [], rate_card_version: 'card@1',
  subscription_model_version: 'sub@1', partial: false, coverage: [{ status: 'available', units: 10 }],
};

function payload() {
  return {
    window: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T03:00:00Z' },
    bucket_width: 'hour',
    mix: {
      bucket_width: 'hour', share_top_n: 8,
      buckets: [{ start: '2026-10-20T00:00:00Z', width: 'hour', tokens: 10, sessions: 1 }],
      series: [{
        family: 'deepseek-floor', other: false,
        points: [{ start: '2026-10-20T00:00:00Z', tokens: 10, cost: 0.1, sessions: 1, token_share_pct: 100, cost_share_pct: 100, session_share_pct: 100 }],
      }],
      families: [], token_unknown_rows: 0, rows_without_session: 0, empty: false,
    },
    ledger: [{
      family: 'deepseek-floor', tokens: 10, cost: 0.1, sessions: 1, rows: 1,
      tokens_pct: 100, cost_pct: 100, sessions_pct: 100,
      effective: { per_mtok: 1, blended_usd: 0.1, actual_usd: 0.1, shadow_usd: null },
      speed: { family: 'deepseek-floor', grain: 'tokstats', p50: 10, p90: 20, n: 5, insufficient_n: false, thinking_known: true },
      sparkline: [0.1],
    }],
    waste: {
      sense: 'shadow', floor_tokens: 1000, top_n: 10,
      rows: [{ key: 'h', project: 'alpha', model: 'deepseek-floor', output_tokens: 2000, cost: 0.2, cost_per_output: 0.0001, sense: 'shadow' }],
      below_floor: 0, rows_without_session: 0, cost_unknown: 0,
    },
    providers: {
      rows: [{ provider: 'StreamLake', generations: 1, tokens: 10, generation_share_pct: 100, token_share_pct: 100, effective: { per_mtok: 1, blended_usd: 0.1, actual_usd: 0.1, shadow_usd: null }, cost_consequence_usd: 0.00001, floor_requests: 0, adherence_rate: null }],
      generations: 1, tokens: 10, precision: 'day', caveat: 'provider sequences are day-precision; switches are a lower bound — see Cache',
      floor_requests: 0, adherence_text: 'n/a', upstream: true, bands: [],
    },
    readiness: {
      claimable: false, field: 'unknown_thinking', n: 1,
      text: 'No head-to-head: unknown_thinking (n=1). Recollect original Pi trees. run `tokenbadger compare --grain all`',
      action: 'Recollect original Pi trees.', compare: 'run `tokenbadger compare --grain all`', gaps: [],
    },
    sources: {
      mix: { cli: 'tokenbadger models --format json', endpoint: '/api/v1/models' },
      ledger: { cli: 'tokenbadger models --format json', endpoint: '/api/v1/models' },
      waste: { cli: 'tokenbadger models --format json', endpoint: '/api/v1/models' },
      providers: { cli: 'tokenbadger models --format json', endpoint: '/api/v1/models' },
    },
    empty: false,
  };
}

function options(doc, over) {
  return Object.assign({
    document: doc, formatCost: ProjectsTable.formatCost, Provenance: Provenance, UrlState: UrlState,
    scope: UrlState.parseScope('#/models?range=8h').scope, envelope: envelope,
    mode: 'pct', hidden: [], sort: 'cost', dir: 'desc',
  }, over || {});
}

test('the page mounts the four cards in the design order, readiness in the answer area', () => {
  const doc = fakeDocument();
  const container = doc.createElement('div');
  assert.doesNotThrow(function () { ModelsView.render(container, payload(), options(doc)); });
  assert.deepEqual(container.children.map(function (c) { return c.id; }),
    ['models-trend-card', 'models-ledger-card', 'models-waste-card', 'models-providers-card']);
  const text = textOf(container);
  assert.match(text, /Mix trend/);
  assert.match(text, /Model ledger/);
  assert.match(text, /Waste ranking/);
  assert.match(text, /Provider choice/);
  assert.match(text, /No head-to-head: unknown_thinking \(n=1\)/);
  assert.equal(findByClass(container, 'models-readiness').length, 2);
  // Every card names its reproducing command from the payload.
  assert.equal(findByClass(container, 'models-source').length, 4);
});

test('an empty payload mounts empty states and no fabricated zero', () => {
  const doc = fakeDocument();
  const container = doc.createElement('div');
  const p = payload();
  p.empty = true;
  p.mix = { bucket_width: 'hour', buckets: [], series: [], families: [], empty: true };
  p.ledger = [];
  p.waste = { sense: 'shadow', floor_tokens: 1000, rows: [], below_floor: 0 };
  p.providers = { rows: [], bands: [], caveat: '', adherence_text: 'n/a', floor_requests: 0 };
  p.readiness = { claimable: true, gaps: [] };
  assert.doesNotThrow(function () { ModelsView.render(container, p, options(doc)); });
  const text = textOf(container);
  assert.match(text, new RegExp(ModelsView.EMPTY_LINE));
  assert.match(text, /No sessions above the output floor in window/);
  assert.match(text, /No provider generations in window/);
  assert.equal(findByClass(container, 'models-readiness').length, 0);
  assert.doesNotMatch(text, /\$0\.00/);
});

// R6 P2-1: an empty ranking must name the reason it is empty. Sessions the
// rank dropped for an unknown dollar or an unknown output count are not the
// same statement as "no session cleared the floor".
test('the empty waste line names unknown cost before unknown output', () => {
  function renderWaste(patch) {
    const doc = fakeDocument();
    const container = doc.createElement('div');
    const p = payload();
    p.waste = Object.assign({ sense: 'shadow', floor_tokens: 1000, rows: [], below_floor: 0 }, patch);
    ModelsView.render(container, p, options(doc));
    return textOf(container);
  }
  assert.match(renderWaste({ cost_unknown: 2396 }),
    /No ranked sessions: 2396 above-floor sessions have unknown cost\./);
  assert.match(renderWaste({ output_unknown: 12 }),
    /No ranked sessions: 12 sessions have unknown output tokens\./);
  assert.match(renderWaste({}), /No sessions above the output floor in window\./);
});

// R6 P2-2: the derivation nulls every token share when any row's token family
// is unknown, so the note says the column is unshown rather than claiming a
// partial exclusion that never happened.
test('the token-share note says the whole share is unknown, and no share is printed', () => {
  const doc = fakeDocument();
  const container = doc.createElement('div');
  const p = payload();
  p.mix = Object.assign({}, p.mix, { token_unknown_rows: 1 });
  ModelsView.render(container, p, options(doc));
  const text = textOf(container);
  assert.match(text, /token share unknown: 1 rows lack token fields \(no share shown for any model\)/);
  assert.doesNotMatch(text, /rows with unknown tokens excluded from token share/);
});

test('S12 counterfactual picker/toggle, S11 endpoint health, and S12 peak-schedule badges render with PE provenance', () => {
  const explainPanel = { textContent: '', children: [], appendChild(c) { this.children.push(c); } };
  const doc = fakeDocument();
  doc.getElementById = function (id) { return id === 'models-explain-panel' ? explainPanel : null; };
  const container = doc.createElement('div');
  const p = payload();
  p.counterfactuals = {
    baseline_card: 'streamlake-floor@2026-10-21',
    parity_cache_hit_rate: 0.8,
    parity_basis: 'observed_cache_hit_rate',
    candidates: [
      {
        card_version: 'kilo@2026-10-21',
        route: 'kilo',
        total_cost_usd: 1.5,
        active_cost_usd: 1.2,
        cache_cost_usd: 0.3,
        blended_per_m_usd: 0.75,
        active_vs_baseline_pct: 20.0,
      },
      {
        card_version: 'missing-cache@2026-10-21',
        route: 'missing',
        null_reason: 'rate_unknown',
        unpriced_fields: ['cache_read'],
      },
    ],
  };
  p.endpoint_health = {
    grain: 'tokstats',
    rows: [
      {
        model_family: 'deepseek-floor',
        provider: 'cloudflare',
        grain: 'tokstats',
        n: 12,
        n_timed: 12,
        uptime_pct: 95.0,
        queue_stall_count: 2,
        queue_stall_pct: 16.7,
        ttft_p50_ms: 450,
        ttft_p90_ms: 72000,
        baseline_tok_s: 55.0,
        deep_context_tok_s: 22.0,
        decode_ratio: 0.4,
        decode_degraded: true,
        insufficient_n: false,
      },
      {
        model_family: 'deepseek-floor',
        provider: 'streamlake',
        grain: 'tokstats',
        n: 2,
        n_timed: 0,
        insufficient_n: true,
      },
    ],
  };
  p.providers.rows[0].peak_schedule = {
    provider: 'StreamLake',
    has_windowed_schedule: true,
    exposed: true,
    total_timestamps: 10,
    peak_count: 4,
    peak_share_pct: 40.0,
    rule: { description: 'UTC weekday peak (01:00-04:00, 06:00-10:00 UTC)' },
  };

  ModelsView.render(container, p, options(doc));
  const text = textOf(container);
  // Counterfactual picker/toggle rendered inside ledger card.
  assert.match(text, /Counterfactual reprice/);
  assert.match(text, /kilo@2026-10-21/);
  assert.match(text, /parity cache hit 80\.0%/);
  // Switching candidate to rate_unknown shows unknown, never $0.00.
  const select = findByClass(container, 'models-cf-select')[0];
  select.value = 'missing-cache@2026-10-21';
  select.listeners.change[0]();
  assert.match(textOf(container), /unknown \(rate_unknown\)/);
  assert.doesNotMatch(textOf(findByClass(container, 'models-cf-body')[0]), /\$0\.00/);

  // Toggle collapses counterfactual body.
  const cfToggle = findByClass(container, 'models-cf-toggle')[0];
  cfToggle.listeners.click[0]();
  assert.equal(cfToggle.attributes['aria-pressed'], 'false');

  // Peak-schedule trap badge with PE hover and click provenance.
  const badge = findByClass(container, 'models-schedule-badge')[0];
  assert.match(badge.textContent, /peak trap · 40\.0% \(4\/10\)/);
  assert.match(badge.title, /UTC weekday peak/);
  badge.listeners.click[0]();
  assert.equal(explainPanel.children.length, 1);

  // Endpoint health breakdown: single grain, queue stalls separated from decode, untimed row says timing n/a (tokstats).
  assert.match(text, /grain tokstats · one grain, never pooled/);
  assert.match(text, /2 \(16\.7%\)/);
  assert.match(text, /55\.0 → 22\.0 tok\/s/);
  assert.match(text, /decode degraded/);
  assert.match(text, /timing n\/a \(tokstats\)/);
  const healthRow = findByClass(container, 'models-health-row')[0];
  assert.match(healthRow.title, /grain=tokstats/);
  healthRow.listeners.click[0]();
  assert.equal(explainPanel.children.length, 2);
});
