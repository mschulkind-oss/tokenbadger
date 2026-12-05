// Projects table helpers: the cost sort pins unknown rows below known ones
// and orders them by tokens with null-token rows last; the share bar folds
// to top-8 + Other over known cost and keeps unknown rows on a separate
// token scale; a null cost is "cost unknown", never $0.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const T = require('./projects_table.js');

function row(repo, cost, tokensIn, tokensOut) {
  return {
    repo: repo,
    blended_cost: cost,
    tokens_in: tokensIn === undefined ? 100 : tokensIn,
    tokens_out: tokensOut === undefined ? 10 : tokensOut,
    sessions: 1,
    share_pct: cost === null ? null : cost,
    delta_pct: null,
    dominant_model: cost === null ? null : 'm1',
  };
}

test('formatCost never renders $0 for an unknown', () => {
  assert.equal(T.formatCost(null), 'cost unknown');
  assert.equal(T.formatCost(undefined), 'cost unknown');
  assert.equal(T.formatCost(0), '$0.00');
  assert.equal(T.formatCost(12.4), '$12.40');
});

test('cost sort pins unknown rows below known and orders them by tokens', () => {
  const rows = [
    row('beta', null, 50, 5),
    row('alpha', 2.0),
    row('gamma', 5.0),
    row('epsilon', null, null, 5),
    row('delta', null, 500, 50),
  ];
  const sorted = T.sortRows(rows, 'cost', 'desc');
  assert.deepEqual(sorted.map(T.rowKey), ['gamma', 'alpha', 'delta', 'beta', 'epsilon']);
  const asc = T.sortRows(rows, 'cost', 'asc');
  assert.deepEqual(asc.map(T.rowKey), ['alpha', 'gamma', 'delta', 'beta', 'epsilon']);
});

test('non-cost sorts keep nulls last and tie-break by repo', () => {
  const rows = [row('b', 1, 10, 1), row('a', 2, 10, 1), row('c', null, null, null)];
  assert.deepEqual(T.sortRows(rows, 'tokens', 'desc').map(T.rowKey), ['a', 'b', 'c']);
  assert.deepEqual(T.sortRows(rows, 'repo', 'asc').map(T.rowKey), ['a', 'b', 'c']);
  const share = T.sortRows([row('x', 3), row('y', null)], 'share', 'desc');
  assert.deepEqual(share.map(T.rowKey), ['x', 'y']);
});

test('shareSegments folds to top-8 + Other summing to 100 over known cost', () => {
  const rows = [];
  for (let i = 0; i < 10; i++) rows.push(row('r' + i, 10 - i));
  rows.push(row('unknown', null, 1000, 1000));
  const seg = T.shareSegments(rows, 8);
  assert.equal(seg.segments.length, 9, 'top 8 plus Other');
  assert.equal(seg.segments[8].key, 'Other');
  assert.equal(seg.segments[8].count, 2);
  const total = seg.segments.reduce((s, x) => s + x.pct, 0);
  assert.ok(Math.abs(total - 100) < 1e-9, `segments sum to 100, got ${total}`);
  assert.equal(seg.unknown.length, 1, 'unknown rows are outside the cost bar');
  assert.equal(seg.unknown[0].key, 'unknown');
  assert.equal(seg.unknown[0].tokens, 2000);
  assert.equal(seg.unknownTokens, 2000);
});

test('shareSegments with no known cost renders no cost segments', () => {
  const seg = T.shareSegments([row('a', null)], 8);
  assert.deepEqual(seg.segments, []);
  assert.equal(seg.knownCost, 0);
  assert.equal(seg.unknown.length, 1);
});
