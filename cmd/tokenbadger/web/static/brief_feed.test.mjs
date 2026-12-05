// Brief feed: ordering (type rank, then newest, then larger multiple/drop),
// one row per (type,key), the quiet-window line, the omitted-types line, and
// every row's link re-encoded through the one scope serializer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const BriefView = require('./brief.js');
const UrlState = require('./url_state.js');

const WINDOW = 'since=2026-10-11T16:00:00Z&as_of=2026-10-12T00:00:00Z';

function payload(events, omitted) {
  return {
    window: { since: '2026-10-11T16:00:00Z', as_of: '2026-10-12T00:00:00Z' },
    events: events || [],
    events_omitted: omitted || [],
  };
}

test('feed order is type rank, then newest, then larger magnitude', () => {
  const rows = BriefView.orderedEvents([
    { type: 'tag_created', key: 'a', time: '2026-10-11T20:00:00Z' },
    { type: 'multi_provider_session', key: 'b', time: '2026-10-11T19:00:00Z' },
    { type: 'cost_anomaly', key: 'w', time: '2026-10-12T00:00:00Z', multiple: 2.5 },
    { type: 'cache_drop', key: 'w', time: '2026-10-12T00:00:00Z', drop_points: 3 },
  ]);
  assert.deepEqual(rows.map(function (r) { return r.type; }),
    ['cost_anomaly', 'cache_drop', 'multi_provider_session', 'tag_created']);
});

test('within a type the newest row comes first', () => {
  const rows = BriefView.orderedEvents([
    { type: 'multi_provider_session', key: 'old', time: '2026-10-11T17:00:00Z' },
    { type: 'multi_provider_session', key: 'new', time: '2026-10-11T22:00:00Z' },
  ]);
  assert.equal(rows[0].key, 'new');
});

test('a repeated (type,key) renders one row', () => {
  const rows = BriefView.orderedEvents([
    { type: 'new_provider_first_seen', key: 'streamlake|m', time: '2026-10-11' },
    { type: 'new_provider_first_seen', key: 'streamlake|m', time: '2026-10-11' },
  ]);
  assert.equal(rows.length, 1);
});

test('the quiet window renders the one line, never an empty feed', () => {
  const feed = BriefView.feedRows(payload([]), UrlState);
  assert.equal(feed.rows.length, 0);
  assert.equal(feed.quiet, true);
  assert.equal(BriefView.QUIET_LINE, 'Nothing unusual in this window.');
});

test('omitted types render one line naming type and reason', () => {
  const feed = BriefView.feedRows(payload([], [{ type: 'new_provider_first_seen', reason: 'generations_log_unavailable' }]), UrlState);
  assert.match(feed.omitted, /new_provider_first_seen/);
  assert.match(feed.omitted, /generations_log_unavailable/);
});

test('every row link is the canonical encoding of the page window', () => {
  const link = '#/cache?range=custom&since=2026-10-11T16:00:00Z&as_of=2026-10-12T00:00:00Z';
  const feed = BriefView.feedRows(payload([
    { type: 'cache_drop', key: 'w', time: '2026-10-12T00:00:00Z', text: 'x', link: link, drop_points: 3 },
  ]), UrlState);
  const row = feed.rows[0];
  assert.equal(row.href, UrlState.encodeScope('cache', UrlState.parseScope(link).scope));
  const parsed = UrlState.parseScope(row.href);
  assert.equal(parsed.scope.range, 'custom');
  assert.equal(parsed.scope.since, '2026-10-11T16:00:00Z');
  assert.equal(parsed.scope.as_of, '2026-10-12T00:00:00Z');
});
