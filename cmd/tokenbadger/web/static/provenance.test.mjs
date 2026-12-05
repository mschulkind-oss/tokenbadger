// Provenance renderers: the freshness strip names stale sources and never
// renders a zero, partial is visible, the dollar formatter never prints
// $0.00 for an unknown, and the agent link is verbatim or absent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const Provenance = require('./provenance.js');

function fakeDocument() {
  function node(tag) {
    return {
      tagName: tag,
      className: '',
      textContent: '',
      title: '',
      children: [],
      attributes: {},
      appendChild(child) { this.children.push(child); return child; },
      setAttribute(k, v) { this.attributes[k] = v; },
      addEventListener() {},
    };
  }
  return {
    createElement: node,
    getElementById() { return null; },
  };
}

test('freshness strip names a stale source and never renders a zero', () => {
  const doc = fakeDocument();
  const strip = Provenance.freshness({
    as_of: '2026-10-21T14:32:00Z',
    coverage: [{ status: 'available', units: 97 }, { status: 'partial', units: 3 }],
    partial: true,
    stale: [{ source: 'generations', newest: '2026-10-13T04:00:00Z', bound_hours: 72 }],
    warnings: [{ code: 'stale_source' }],
  }, doc, new Date('2026-10-21T14:32:00Z'));
  assert.match(strip.textContent, /as of/);
  assert.match(strip.textContent, /coverage 97%/);
  assert.match(strip.textContent, /partial/);
  assert.match(strip.textContent, /generations log/);
  assert.match(strip.textContent, /stale/);
  assert.doesNotMatch(strip.textContent, /\$0|\b0 (sessions|tokens)\b/);
  assert.equal(strip.attributes.role, 'status');
});

test('money renders cost unknown for a null blended dollar', () => {
  assert.equal(Provenance.money({ blended_usd: null }), 'cost unknown');
  assert.equal(Provenance.money({ blended_usd: 12.4 }), '$12.40');
  assert.equal(Provenance.money(undefined), 'cost unknown');
});

test('hover line states the disjoint split', () => {
  const line = Provenance.hoverLine({ blended_usd: 12.4, actual_usd: 3.1, shadow_usd: 9.3 });
  assert.equal(line, 'blended $12.40 = $3.10 metered + $9.30 subscription (fee ÷ capacity)');
  assert.match(Provenance.hoverLine({ blended_usd: null, unknown: ['regime_unknown'] }), /cost unknown \(regime_unknown\)/);
});

test('the hover line names the null reason the explain carries', () => {
  // The Brief's explain names the reason (null_reasons.blended) while the
  // components block carries only the null dollar, so a hover that read only
  // cost.unknown said "reason unknown" over a card printing the reason.
  assert.equal(Provenance.hoverLine({ blended_usd: null }, { blended: 'capacity_unknown' }),
    'cost unknown (capacity_unknown)');
  // A component's own unknown list is the fallback, and a payload with
  // neither says so rather than inventing a reason.
  assert.equal(Provenance.hoverLine({ blended_usd: null, unknown: ['regime_unknown'] }, { actual: 'no_metered_usage' }),
    'cost unknown (regime_unknown)');
  assert.equal(Provenance.hoverLine({ blended_usd: null }, {}), 'cost unknown (reason unknown)');

  // bindExplain is the shared hover path: the reason reaches the title.
  const node = fakeDocument().createElement('span');
  Provenance.bindExplain(node, {
    explain: { components: { blended_usd: null }, null_reasons: { blended: 'capacity_unknown' } },
  }, fakeDocument());
  assert.equal(node.title, 'cost unknown (capacity_unknown)');
});

test('explain block formats the payload without recomputing', () => {
  const block = Provenance.explainBlock({
    explain: {
      formula: 'blended = actual(metered) + shadow(subscription), disjoint usage',
      components: { actual_usd: 3.1, shadow_usd: 9.3, blended_usd: 12.4 },
      card_version: 'streamlake-floor@2026-10-21',
      subscription_model_version: 'fee_over_capacity-v1',
      capacity: { route: 'codex', fee_usd: 200, capacity_tokens: 721000000 },
      null_reasons: {},
      inputs: '/api/v1/costs/price?since=x',
    },
  }, fakeDocument());
  assert.match(block.textContent, /blended \$12\.40/);
  assert.match(block.textContent, /streamlake-floor@2026-10-21/);
  assert.match(block.textContent, /721,000,000 tokens/);
  assert.equal(block.children[0].href, '/api/v1/costs/price?since=x');
});

test('agent link renders the CLI verbatim and is absent without one', () => {
  const doc = fakeDocument();
  const link = Provenance.agentLink({
    agent_link: { cli: 'tokenbadger report --show-cost', endpoint: '/api/v1/costs/price' },
  }, doc);
  assert.equal(link.children[0].textContent, 'tokenbadger report --show-cost');
  assert.equal(link.children[1].textContent, 'copy');
  assert.equal(Provenance.agentLink({}, doc), null);
});

test('provenance line carries window, tag, grain, n and card', () => {
  const line = Provenance.line({
    scope: { range: '8h' },
    tag_scope: ['streamlake-pinned'],
    grain: 'sdk',
    n: 3204,
    n_unit: 'sessions',
    rate_card_version: 'streamlake-floor@2026-10-21',
  }, null, fakeDocument());
  assert.equal(line.textContent,
    'last 8h · tag streamlake-pinned · client-observed completion (sdk) · n=3,204 sessions · card streamlake-floor@2026-10-21');
});

test('provenance line reads every new Projects segment from the payload', () => {
  const line = Provenance.line({
    scope: { range: '7d' },
    tag_scope: ['streamlake-pinned'],
    grain: 'transcript',
    n: 3204,
    n_unit: 'rows',
    rate_card_version: 'streamlake-floor@2026-10-21',
    subscription_model_version: 'fee_over_capacity-v1',
    as_of: '2026-10-21T14:32:00Z',
    coverage: [{ status: 'available', units: 97 }, { status: 'partial', units: 3 }],
  }, {
    sessions: 61,
    delta_basis: 'previous_equal_window',
    known_cost: 9.87,
    unknown_rows: 1,
  }, fakeDocument(), new Date('2026-10-21T14:32:00Z'));
  const at = new Date('2026-10-21T14:32:00Z');
  const hhmm = String(at.getHours()).padStart(2, '0') + ':' + String(at.getMinutes()).padStart(2, '0');
  assert.equal(line.textContent,
    'last 7d · tag streamlake-pinned · client-observed completion (transcript) · n=61 sessions · ' +
    'card streamlake-floor@2026-10-21 · sub-model fee_over_capacity-v1 · Δ vs prev equal window · ' +
    '97% coverage · as of ' + hhmm + ' · share of $9.87 known cost (1 rows unknown)');
});

test('provenance line omits segments the payload does not carry', () => {
  const line = Provenance.line({
    scope: { range: '24h' },
    grain: 'transcript',
    n: 10,
    n_unit: 'rows',
  }, { known_cost: 1, unknown_rows: 0 }, fakeDocument());
  assert.equal(line.textContent,
    'last 24h · tag all · client-observed completion (transcript) · n=10 rows');
});
