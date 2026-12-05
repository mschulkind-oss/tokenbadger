// Readiness slot: a state with a missing field and an n, in the answer area —
// text instead of a number, the compare command copyable, never a <details>
// and never a banner. A claimable pair renders no slot at all.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { readFileSync } from 'node:fs';

const require = createRequire(import.meta.url);
const ModelsView = require('./models.js');
const ProjectsTable = require('./projects_table.js');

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

function gapPayload(over) {
  return {
    window: { since: '2026-10-20T00:00:00Z', as_of: '2026-10-20T03:00:00Z' },
    bucket_width: 'hour',
    mix: { bucket_width: 'hour', buckets: [], series: [], families: [], empty: false },
    ledger: [],
    waste: { sense: 'shadow', floor_tokens: 1000, rows: [], below_floor: 0 },
    providers: { rows: [], bands: [] },
    readiness: {
      claimable: false,
      field: 'unknown_thinking',
      n: 3,
      text: 'No head-to-head: unknown_thinking (n=3). Recollect original Pi trees with ancestry metadata. run `tokenbadger compare --grain all --since 2026-10-20T00:00:00Z --as-of 2026-10-20T03:00:00Z`',
      action: 'Recollect original Pi trees with ancestry metadata.',
      compare: 'run `tokenbadger compare --grain all --since 2026-10-20T00:00:00Z --as-of 2026-10-20T03:00:00Z`',
      gaps: [{ field: 'unknown_thinking', affected: 3, denominator: 4, action: 'Recollect original Pi trees with ancestry metadata.' }],
    },
    sources: {},
    empty: false,
  };
}

test('the slot prints the shipped text with its field and n, not a number', () => {
  const doc = fakeDocument();
  const slot = ModelsView.renderReadiness(doc, gapPayload(), { document: doc });
  const text = textOf(slot);
  assert.match(text, /No head-to-head: unknown_thinking \(n=3\)/);
  assert.match(text, /Recollect original Pi trees/);
  assert.equal(slot.attributes['data-models-readiness'], 'unknown_thinking');
  assert.equal(slot.attributes.role, 'note');
});

test('the compare command is copyable and verbatim from the payload', () => {
  const doc = fakeDocument();
  const p = gapPayload();
  const slot = ModelsView.renderReadiness(doc, p, { document: doc });
  const codes = findByClass(slot, 'agent-link-cli');
  assert.equal(codes.length, 1);
  assert.equal(codes[0].textContent, p.readiness.compare);
  const copies = findByClass(slot, 'agent-link-copy');
  assert.equal(copies.length, 1);
  assert.equal(copies[0].type, 'button');
});

test('the slot is never a collapsible or a banner', () => {
  const doc = fakeDocument();
  const slot = ModelsView.renderReadiness(doc, gapPayload(), { document: doc });
  assert.notEqual(slot.tagName, 'details');
  const src = readFileSync(new URL('./models.js', import.meta.url), 'utf8');
  assert.doesNotMatch(src, /<details|createElement\('details'\)/);
});

test('a claimable pair renders no slot at all', () => {
  const doc = fakeDocument();
  const p = gapPayload();
  p.readiness = { claimable: true, gaps: [] };
  assert.equal(ModelsView.renderReadiness(doc, p, { document: doc }), null);
  const r = ModelsView.readinessText(p);
  assert.equal(r.claimable, true);
  assert.equal(r.text, '');
});

test('the slot sits in the ledger answer area and below the waste ranking', () => {
  const doc = fakeDocument();
  const p = gapPayload();
  p.ledger = [{
    family: 'deepseek-floor', tokens: 10, cost: 0.1, sessions: 1, rows: 1,
    tokens_pct: 100, cost_pct: 100, sessions_pct: 100,
    effective: { per_mtok: 1, blended_usd: 0.1, actual_usd: 0.1, shadow_usd: null },
    speed: { family: 'deepseek-floor', grain: 'tokstats', p50: 1, p90: 2, n: 5, insufficient_n: false, thinking_known: true },
    sparkline: [],
  }];
  const o = { document: doc, formatCost: ProjectsTable.formatCost };
  const ledger = ModelsView.renderLedger(doc, p, o);
  const waste = ModelsView.renderWaste(doc, p, o);
  assert.equal(findByClass(ledger, 'models-readiness').length, 1);
  assert.equal(findByClass(waste, 'models-readiness').length, 1);
  // The ledger's table comes before the slot: the slot is the answer area,
  // not a banner above the widget.
  const tableIndex = ledger.children.findIndex(function (c) { return c.tagName === 'table'; });
  const slotIndex = ledger.children.findIndex(function (c) { return c.className === 'models-readiness'; });
  assert.ok(tableIndex >= 0 && slotIndex > tableIndex, 'slot after the ledger table');
});
