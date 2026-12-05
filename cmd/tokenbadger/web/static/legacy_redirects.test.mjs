// R6 acceptance check 3/4b: the seven retired measurement hashes redirect
// permanently onto the surface that answers their story, and every pre-R6
// nav slug is either a live page or a redirect source. The notice and the
// hit counter are the only parts that expire (PA-R6-1), so the redirect map
// is asserted as a total function here.
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const U = require('./url_state.js');

// The 13 nav slugs shipped before R6 (plan §2). Six survive, seven redirect.
const PRE_R6_SLUGS = ['brief', 'explore', 'projects', 'models', 'breakdown', 'sessions',
  'sources', 'quota', 'edges', 'performance', 'calibration', 'coordination', 'cache'];
const RETIRED = ['explore', 'breakdown', 'performance', 'calibration', 'quota', 'edges', 'sources'];

function sources() { return U.LEGACY_REDIRECTS.map(r => r.from); }

test('the map covers exactly the seven retired routes', () => {
  assert.equal(U.LEGACY_REDIRECTS.length, 7);
  assert.deepEqual(sources().slice().sort(), RETIRED.slice().sort());
});

test('every pre-R6 nav slug is a live page or a redirect source', () => {
  PRE_R6_SLUGS.forEach(slug => {
    const live = U.PAGES.indexOf(slug) >= 0;
    const retired = sources().indexOf(slug) >= 0;
    assert.ok(live !== retired, `${slug} is ${live ? 'both live and retired' : 'neither live nor retired'}`);
  });
});

test('every redirect target is a live page and never another redirect', () => {
  U.LEGACY_REDIRECTS.forEach(row => {
    assert.ok(U.PAGES.indexOf(row.to) >= 0, `${row.from} -> ${row.to} is not a PAGES entry`);
    assert.equal(U.legacyRedirect('#/' + row.to), null, `${row.from} chains into ${row.to}`);
    assert.equal(U.legacyRedirect('#/' + row.to + '?range=7d&project=a'), null, `${row.from} target redirects with params`);
  });
});

test('Explore forwards the canonical scope and drops its page-local state', () => {
  const r = U.legacyRedirect('#/explore?range=8h&repo=alpha&model=flash&granularity=day&group_by=model&metric=tokens&as_of=2026-10-21T00:00:00Z');
  assert.equal(r.hash, '#/projects?range=8h&project=alpha&model=flash&as_of=2026-10-21T00%3A00%3A00Z');
  assert.equal(r.notice, 'Explore moved to Projects.');
  assert.equal(r.from, 'explore');
});

test('Breakdown keeps the canonical repo as project and drops gran/mtype/metric', () => {
  const r = U.legacyRedirect('#/breakdown?range=7d&repo=example-repo&gran=day&mtype=deepseek&metric=tokens');
  assert.equal(r.hash, '#/brief?range=7d&project=example-repo');
  assert.equal(r.notice, 'Breakdown moved to Brief.');
});

test('Performance folds view into the scroll-only panel and forwards grain', () => {
  const providers = U.legacyRedirect('#/performance?grain=sdk&view=providers&tag=pinned&until=2026-10-21T00:00:00Z');
  assert.equal(providers.hash, '#/models?tag=pinned&as_of=2026-10-21T00%3A00%3A00Z&grain=sdk&panel=providers');
  const speed = U.legacyRedirect('#/performance?view=speed&grain=all&era=era2&section=ttft');
  assert.equal(speed.hash, '#/models?panel=efficiency', `retired grain/era/section leaked: ${speed.hash}`);
  assert.equal(speed.notice, 'Performance moved to Models; per-grain detail is `tokenbadger performance`.');
});

test('Calibration, Quota, Edges and Sources land on their owning surface', () => {
  assert.equal(U.legacyRedirect('#/calibration?plan=openai-codex&range=30d').hash, '#/models?range=30d');
  assert.equal(U.legacyRedirect('#/quota?plan=metamuse-coder').hash, '#/brief');
  assert.equal(U.legacyRedirect('#/quota').notice, 'Quota is internal: `tokenbadger quota`, `tokenbadger doctor`.');
  const edges = U.legacyRedirect('#/edges?plan=x&type=reset&limit=100&mode=burn&project=a');
  assert.equal(edges.hash, '#/brief?project=a', `edges page-local state leaked: ${edges.hash}`);
  assert.equal(edges.notice, 'Edges are internal: `tokenbadger quota`, `tokenbadger doctor`.');
  const src = U.legacyRedirect('#/sources?status=past&range=7d');
  assert.equal(src.hash, '#/brief?range=7d');
  assert.equal(src.notice, 'Sources are internal: `tokenbadger sources`, `tokenbadger doctor`.');
});

test('the tab-id form of a retired hash takes the same route', () => {
  ['explore', 'breakdown', 'performance', 'calibration', 'quota', 'edges', 'sources'].forEach(slug => {
    const viaHash = U.legacyRedirect('#/' + slug);
    const viaTab = U.legacyRedirect('#tab-' + slug);
    assert.equal(viaTab.hash, viaHash.hash, `#tab-${slug} diverges from #/${slug}`);
    assert.equal(viaTab.notice, viaHash.notice);
  });
});

test('the shared session drill never redirects', () => {
  assert.equal(U.legacyRedirect('#/sessions'), null);
  assert.equal(U.legacyRedirect('#/sessions/0123456789abcdef01234567'), null);
  assert.equal(U.legacyRedirect('#/sessions?repo=x&q=y'), null);
});

test('live pages never redirect', () => {
  U.PAGES.forEach(page => assert.equal(U.legacyRedirect('#/' + page), null, page + ' redirected'));
  assert.equal(U.legacyRedirect(''), null);
  assert.equal(U.legacyRedirect('#'), null);
  assert.equal(U.legacyRedirect('#tab-cache'), null, 'a live #tab- id is the app router\'s, not a redirect');
});

test('an unknown dashboard view lands on Brief with the moved notice', () => {
  const r = U.legacyRedirect('#/retired-thing?x=1');
  assert.equal(r.hash, '#/brief');
  assert.equal(r.notice, 'That view moved; the retired views are listed in docs/reference/internal-cli.md.');
});

test('the notice expires after two releases; the redirect does not', () => {
  assert.equal(U.LEGACY_NOTICE_RELEASES, 2);
  assert.equal(U.legacyRedirect('#/quota', 2).notice, 'Quota is internal: `tokenbadger quota`, `tokenbadger doctor`.');
  assert.equal(U.legacyRedirect('#/quota', 1).notice.length > 0, true);
  const silent = U.legacyRedirect('#/quota', 0);
  assert.equal(silent.notice, '');
  assert.equal(silent.hash, '#/brief', 'the map is permanent');
});

test('redirect hits are counted client-side, per source', () => {
  const store = { data: {}, getItem(k) { return this.data[k] === undefined ? null : this.data[k]; }, setItem(k, v) { this.data[k] = v; } };
  U.recordLegacyHit('quota', store);
  U.recordLegacyHit('quota', store);
  U.recordLegacyHit('edges', store);
  assert.deepEqual(JSON.parse(store.getItem('tb.legacyHits')), { quota: 2, edges: 1 });
  // A storage that throws (private mode) must never break the redirect.
  U.recordLegacyHit('quota', { getItem() { throw new Error('denied'); }, setItem() { throw new Error('denied'); } });
});
