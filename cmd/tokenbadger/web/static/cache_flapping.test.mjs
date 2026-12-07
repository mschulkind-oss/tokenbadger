// Flapping list: the order-free lead metric before the order-dependent switch
// count, the lower-bound caveat verbatim, first-seen providers, cold-heavy
// session rows linking the canonical #/sessions scope, the stale generation day
// and the tier-2 candidates note (absent only when an impact is claimable).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const CacheView = require('./cache.js');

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

const NOTE = 'Correlation candidates — impact rows suggest, not prove, cache impact until session-keyed route logging exists (Open Q6). No miss↔switch join is claimed.';
const CAVEAT = 'switches are a lower bound over day-precision records (12 of 40)';

function flapping(over) {
  return Object.assign({
    sessions_total: 20,
    sessions_multi_provider: 3,
    multi_ratio_pct: 15,
    switches_lower_bound: 5,
    switches_per_session: 0.25,
    switches_label: 'lower bound — generations log is day-precision',
    switches_caveat: CAVEAT,
    precision: 'day',
    generations_as_of: '2026-10-19T00:00:00Z',
    empty_session_count: 4,
    day_precision_records: 12,
    first_seen: [{ provider: 'StreamLake', model: 'deepseek-floor', day: '2026-10-18T00:00:00Z', day_precision: true }],
    cold_heavy: {
      floor_tokens: 1000, top_n: 10,
      rows: [{
        key: '0123456789abcdef01234567', project: 'alpha', provider: null, providers: ['StreamLake', 'Together'],
        start: '2026-10-18T01:00:00Z', hit_rate_pct: 4.2,
        cached_input_tokens: 42, uncached_input_tokens: 958, output_tokens: 2000,
        denominator: 'cached/(input+cached)',
        link: '#/sessions?range=8h&project=alpha',
      }],
      below_floor: 2, output_unknown: 1, tokens_unknown: 0, rows_without_session: 7,
    },
    impact_claimable: false,
    impact_reason: 'session_keyed_route_log_absent',
    candidates_note: NOTE,
  }, over || {});
}

function payload(over) {
  return Object.assign({
    axis: { since: '2026-10-18T00:00:00Z', as_of: '2026-10-20T00:00:00Z' },
    bucket_width: 'day', denominator: 'cached/(input+cached)',
    buckets: [], split: [], bands: [], empty: true,
    window: { pct: null, null_reason: 'no_units_with_token_fields' },
    savings: {},
    flapping: flapping(),
    sources: { flapping: { cli: 'tokenbadger cache --format json', endpoint: '/api/v1/cache' } },
  }, over || {});
}

function envelope(over) {
  return Object.assign({
    as_of: '2026-10-20T00:00:00Z', n: 12, n_unit: 'rows', scope: { range: '7d' },
    stale: [], partial: false,
  }, over || {});
}

function options(doc, over) {
  // The cold-heavy row links the session detail through the one scope
  // serializer, so the suite passes the page's scope the way app.js does.
  const UrlState = require('./url_state.js');
  return Object.assign({
    document: doc,
    envelope: envelope(),
    UrlState: UrlState,
    scope: UrlState.parseScope('#/sessions?range=8h&project=alpha').scope,
  }, over || {});
}

test('the lead metric is the multi-provider session count and ratio, printed before the switch lower bound', () => {
  const doc = fakeDocument();
  const card = CacheView.renderFlapping(doc, payload(), options(doc));
  const lead = findByClass(card, 'cache-lead')[0];
  assert.equal(lead.attributes['data-cache-lead'], 'multi-provider');
  assert.match(textOf(lead), /3\/20 sessions multi-provider/);
  assert.match(textOf(lead), /15\.0%/);
  const lower = findByClass(card, 'cache-lower-bound')[0];
  assert.equal(lower.attributes['data-cache-lead'], 'switches');
  assert.match(textOf(lower), /switches: 5 · 0\.25\/session/);
  // The order is the row order: lead first, lower bound second.
  const order = card.children.map(function (c) { return c.className; });
  assert.ok(order.indexOf('cache-lead') < order.indexOf('cache-lower-bound'));
});

test('the switch count is labeled a lower bound and provider caveat is printed verbatim', () => {
  const doc = fakeDocument();
  const card = CacheView.renderFlapping(doc, payload(), options(doc));
  const lower = findByClass(card, 'cache-lower-bound')[0];
  assert.match(textOf(lower), /lower bound — generations log is day-precision/);
  const caveat = findByClass(card, 'cache-caveat')[0];
  assert.equal(caveat.textContent, CAVEAT);
  assert.match(textOf(card), /precision day/);
  assert.match(textOf(card), /generations as of 2026-10-19/);
  assert.match(textOf(card), /4 generation\(s\) without a session key/);
});

test('zero sessions renders no ratio with its reason, never 0%', () => {
  const doc = fakeDocument();
  const p = payload({
    flapping: flapping({
      sessions_total: 0, sessions_multi_provider: 0, multi_ratio_pct: null,
      null_reason: 'no_sessions_in_window', switches_lower_bound: 0, switches_per_session: null,
    }),
  });
  const card = CacheView.renderFlapping(doc, p, options(doc));
  assert.match(textOf(card), /0\/0 sessions multi-provider\s+·\s+unknown \(no_sessions_in_window\)/);
  assert.doesNotMatch(textOf(card), /\b0\.0%/);
});

test('an unreadable generations log is an omission with its reason, not zeros', () => {
  const doc = fakeDocument();
  const p = payload({
    flapping: flapping({
      omitted: 'generations_log_unreadable', sessions_total: 0, sessions_multi_provider: 0,
      multi_ratio_pct: null, switches_lower_bound: 0, first_seen: [],
      cold_heavy: { floor_tokens: 1000, top_n: 10, rows: [] },
    }),
  });
  const card = CacheView.renderFlapping(doc, p, options(doc));
  const text = textOf(card);
  assert.match(text, /flapping omitted: generations_log_unreadable/);
  assert.equal(findByClass(card, 'cache-lead').length, 0);
  assert.doesNotMatch(text, /0\/0 sessions/);
});

test('cold-heavy rows render the payload link and both providers of a multi-provider session', () => {
  const doc = fakeDocument();
  const card = CacheView.renderFlapping(doc, payload(), options(doc));
  const rows = findByClass(card, 'cache-cold-row');
  assert.equal(rows.length, 1);
  assert.match(textOf(rows[0]), /0123456789abcdef01234567/);
  assert.match(textOf(rows[0]), /StreamLake, Together/);
  assert.match(textOf(rows[0]), /4\.2%/);
  const link = findByClass(rows[0], 'cache-session-link')[0];
  // The cold-heavy row is this page's one per-session row: it carries the
  // key, so it links the explaining detail with the arrival scope.
  assert.equal(link.href, '#/sessions/0123456789abcdef01234567?range=8h&project=alpha');
  assert.match(textOf(card), /2 session\(s\) below the output floor \(not listed\)/);
  assert.match(textOf(card), /1 session\(s\) with unknown output \(not ranked\)/);
  assert.match(textOf(card), /7 row\(s\) without a session key \(excluded\)/);
});

test('first-seen providers render at day precision', () => {
  const doc = fakeDocument();
  const card = CacheView.renderFlapping(doc, payload(), options(doc));
  const rows = findByClass(card, 'cache-first-seen-row');
  assert.equal(rows.length, 1);
  assert.match(textOf(rows[0]), /StreamLake/);
  assert.match(textOf(rows[0]), /deepseek-floor/);
  assert.match(textOf(rows[0]), /2026-10-18/);
});

test('the tier-2 candidates note is the payload sentence, absent only when an impact is claimable', () => {
  const doc = fakeDocument();
  const card = CacheView.renderFlapping(doc, payload(), options(doc));
  const note = findByClass(card, 'cache-candidates')[0];
  assert.equal(note.textContent, NOTE);
  assert.equal(note.attributes['data-cache-candidates'], 'session_keyed_route_log_absent');
  const claimable = CacheView.renderFlapping(doc, payload({ flapping: flapping({ impact_claimable: true }) }), options(doc));
  assert.equal(findByClass(claimable, 'cache-candidates').length, 0);
});

test('a stale generations log prints its date and says the flapping data is stale', () => {
  const doc = fakeDocument();
  const env = envelope({ stale: [{ source: 'openrouter_generations', newest: '2026-10-13T00:00:00Z', bound_hours: 72 }] });
  const card = CacheView.renderFlapping(doc, payload(), options(doc, { envelope: env }));
  const caveat = findByClass(card, 'cache-caveat')[0];
  assert.equal(caveat.textContent, 'generations log: 2026-10-13 — flapping data stale');
  // The trend and savings still render from transcript evidence: staleness is
  // named on the flapping list, not turned into an empty page.
  assert.equal(CacheView.staleNote({}, envelope()), '');
});

test('a multi-tag scope prints one flapping lead per tag and no blended ratio', () => {
  const doc = fakeDocument();
  const p = payload({
    flapping: flapping({
      per_tag: [
        { slug: 'alpha', sessions_total: 10, sessions_multi_provider: 1, multi_ratio_pct: 10, switches_lower_bound: 2 },
        { slug: 'beta', sessions_total: 0, sessions_multi_provider: 0, multi_ratio_pct: null, null_reason: 'no_sessions_in_window', switches_lower_bound: 0 },
      ],
    }),
  });
  const card = CacheView.renderFlapping(doc, p, options(doc));
  const rows = findByClass(card, 'cache-pertag-row');
  assert.equal(rows.length, 2);
  assert.match(textOf(rows[0]), /1\/10 multi-provider · 10\.0%/);
  assert.match(textOf(rows[1]), /0\/0 multi-provider · unknown \(no_sessions_in_window\)/);
});

test('S11 failover traps and S13 compaction prefix breaks render distinctly from flapping', () => {
  const doc = fakeDocument();
  const p = payload({
    flapping: flapping({
      failover_traps: [
        {
          type: 'failover_trap',
          key: 'tokstats|cloudflare|m',
          time: '2026-10-15T09:00:00Z',
          session_key: '0123456789abcdef01234567',
          provider: 'cloudflare',
          model: 'deepseek-v3',
          grain: 'tokstats',
          ttft_ms: 92000,
          decode_ms: 1400,
          stall_count: 2,
          multi_provider_session: true,
          text: 'cloudflare failover queue-stall',
        },
      ],
    }),
    compaction_prefix_breaks: [
      {
        session_key: 'fedcba9876543210fedcba98',
        time: '2026-10-15T09:10:00Z',
        provider: 'anthropic',
        model: 'claude-sonnet',
        grain: 'sdk',
        classification: 'architectural_prefix_break',
        cold_prefill_tokens: 150000,
        prior_cached_tokens: 120000,
        latency_cost_ms: 8500,
      },
    ],
  });
  const card = CacheView.renderFlapping(doc, p, options(doc));
  const text = textOf(card);
  assert.match(text, /failover queue-stall traps \(TTFT >60s — distinct from provider cache invalidation\)/);
  assert.match(text, /92000 ms/);
  assert.match(text, /1400 ms/);
  assert.match(text, /2 · multi-provider/);
  assert.match(text, /compaction prefix breaks \(architectural prefix break — distinct from provider flapping\)/);
  assert.match(text, /architectural_prefix_break/);
  assert.match(text, /150,000/);
  assert.match(text, /8500 ms/);
  const trapRow = findByClass(card, 'cache-failover-row')[0];
  assert.equal(trapRow.attributes['data-failover-grain'], 'tokstats');
  const compRow = findByClass(card, 'cache-compaction-row')[0];
  assert.equal(compRow.attributes['data-compaction-classification'], 'architectural_prefix_break');
});
