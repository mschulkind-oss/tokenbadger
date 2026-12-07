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

test('S11-S14 events rank in order and render deep links to owning surfaces', () => {
  const events = [
    {
      type: 'peak_schedule_exposure', key: 'deepseek|schedule', time: '2026-10-11T23:00:00Z',
      source: 'observations_schedule', provider: 'deepseek', peak_share_pct: 50,
      text: 'deepseek: 2 of 4 requests (50%) fell in UTC weekday peak.',
      link: '#/models?range=custom&' + WINDOW,
    },
    {
      type: 'compaction_prefix_break', key: 'sess-hash-1', time: '2026-10-11T22:00:00Z',
      source: 'observations_compaction', session_key: '0123456789abcdef01234567',
      classification: 'architectural_prefix_break', cold_prefill_tokens: 150000,
      text: 'Compaction cold prefill: 150,000 tokens.',
      link: '#/sessions/0123456789abcdef01234567?range=custom&' + WINDOW,
    },
    {
      type: 'quota_oscillation', key: 'claude-max|5h', time: '2026-10-11T21:00:00Z',
      source: 'quota_sentinels', plan: 'claude-max', window: '5h',
      oscillation_count: 2, hysteresis_secs: 180,
      text: 'claude-max (5h) quota oscillation: 2 transient unreset(s).',
      link: '#/brief?range=custom&' + WINDOW,
    },
    {
      type: 'queue_stall', key: 'tokstats|cf|m', time: '2026-10-11T20:00:00Z',
      source: 'timing_observations', grain: 'tokstats', ttft_ms: 92000, decode_ms: 1500,
      text: 'cloudflare (m, grain=tokstats) queue stall: TTFT 92s (>60s).',
      link: '#/cache?range=custom&' + WINDOW,
    },
  ];
  const feed = BriefView.feedRows(payload(events), UrlState);
  assert.deepEqual(feed.rows.map(function (r) { return r.type; }),
    ['queue_stall', 'quota_oscillation', 'compaction_prefix_break', 'peak_schedule_exposure']);
  assert.match(feed.rows[0].href, /^#\/cache\?/);
  assert.match(feed.rows[1].href, /^#\/brief\?/);
  assert.match(feed.rows[2].href, /^#\/sessions\/0123456789abcdef01234567\?/);
  assert.match(feed.rows[3].href, /^#\/models\?/);
  assert.match(feed.rows[0].title, /grain: tokstats/);
  assert.match(feed.rows[2].title, /architectural_prefix_break/);
});
