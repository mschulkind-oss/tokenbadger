// since-last-seen: a fresh profile degrades to 8h with a notice, a stored
// value caps at 7d, the floor is resolved before it is updated, and loading
// never writes.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const LastSeen = require('./lastseen.js');

const NOW = new Date('2026-10-21T12:00:00Z');

test('fresh profile resolves to now-8h with a notice', () => {
  const r = LastSeen.resolveLastSeen(null, NOW);
  assert.equal(r.since.toISOString(), '2026-10-21T04:00:00.000Z');
  assert.equal(r.asOf.toISOString(), NOW.toISOString());
  assert.match(r.notice, /last 8h/);
});

test('stored 30 days ago caps at 7d', () => {
  const r = LastSeen.resolveLastSeen('2026-09-21T12:00:00Z', NOW);
  assert.equal(r.since.toISOString(), '2026-10-14T12:00:00.000Z');
  assert.equal(r.notice, null);
});

test('a stored instant ten minutes old is raised to the 8h floor', () => {
  // Ten minutes ago is younger than the floor: the floor wins.
  const r = LastSeen.resolveLastSeen('2026-10-21T11:50:00Z', NOW);
  assert.equal(r.since.toISOString(), '2026-10-21T04:00:00.000Z');
  assert.equal(r.notice, null);
});

test('a stored instant beyond the floor is used as-is', () => {
  const r = LastSeen.resolveLastSeen('2026-10-21T03:00:00Z', NOW);
  assert.equal(r.since.toISOString(), '2026-10-21T03:00:00.000Z');
});

test('a stored instant exactly at the floor is unchanged', () => {
  const r = LastSeen.resolveLastSeen('2026-10-21T04:00:00Z', NOW);
  assert.equal(r.since.toISOString(), '2026-10-21T04:00:00.000Z');
});

test('a stored instant inside the 8h floor is raised to the floor, not kept', () => {
  const r = LastSeen.resolveLastSeen('2026-10-21T08:00:00Z', NOW);
  assert.equal(r.since.toISOString(), '2026-10-21T04:00:00.000Z');
});

test('loading resolves without writing; hiding stores', () => {
  const store = new Map();
  const listeners = {};
  const win = {
    localStorage: {
      getItem: (k) => (store.has(k) ? store.get(k) : null),
      setItem: (k, v) => store.set(k, v),
    },
    document: {
      visibilityState: 'visible',
      addEventListener: (name, fn) => { listeners['doc:' + name] = fn; },
    },
    addEventListener: (name, fn) => { listeners['win:' + name] = fn; },
  };
  const resolved = LastSeen.installLastSeen(win, NOW);
  assert.equal(resolved.notice !== null, true);
  assert.equal(store.size, 0, 'load must not write the timestamp');
  win.document.visibilityState = 'hidden';
  listeners['doc:visibilitychange']();
  assert.ok(!isNaN(Date.parse(store.get(LastSeen.KEY))), 'hiding stores an ISO timestamp');
});
