// Tests for url_state.js (pure dashboard URL-state helpers).
// Run: node --test cmd/tokenbadger/web/static/url_state.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const U = require('./url_state.js');

test('plain page hashes parse as defaults', () => {
  // parseHash carries the path tail (`key`, empty for a page without one)
  // and the grammar's own error code beside the page and its params.
  assert.deepEqual(U.parseHash('#/sessions'), {
    page: 'sessions', key: '', error: '',
    params: { sort: 'cost', dir: 'desc', at: '', repo: '', q: '', role: '' },
  });
  // Coordination (R5) owns sort/dir only: the window and the scope are the
  // canonical layer's.
  assert.deepEqual(U.parseHash('#/coordination').params, { sort: 'cost', dir: 'desc' });
  // Cache (R4) has no page-local param: the retired Cache Lifetimes vendor
  // selector is gone, so a plain #/cache parses to no params at all.
  assert.deepEqual(U.parseHash('#/cache').params, {});
  // Models (R3) owns grain/sense/hide; `panel` is the R6 scroll-only
  // selector (PA-R6-2), default empty.
  assert.deepEqual(U.parseHash('#/models').params, { grain: '', sense: 'shadow', hide: '', mode: 'pct', panel: '' });
});

test('a retired page is no longer a parsed page', () => {
  // R6 deleted the SPECS entries; the hash is rewritten by legacyRedirect()
  // before the router ever parses it, so parseHash answers "not a page".
  ['#/explore?granularity=day', '#/performance?grain=sdk', '#/quota', '#/edges',
    '#/breakdown', '#/calibration', '#/sources'].forEach(function (h) {
    assert.equal(U.parseHash(h).page, '', h + ' still parses as a live page');
  });
  assert.equal(U.parseHash('#/nope').page, '');
  assert.equal(U.parseHash('').page, '');
  assert.equal(U.parseHash('#tab-edges').page, '');
});

test('the coordination page parses and rebuilds its two page-local params', () => {
  assert.deepEqual(U.parseHash('#/coordination?sort=tokens&dir=asc').params, { sort: 'tokens', dir: 'asc' });
  assert.equal(U.buildHash('coordination', { sort: 'tokens', dir: 'asc' }), '#/coordination?sort=tokens&dir=asc');
  assert.equal(U.buildHash('coordination', { sort: 'cost', dir: 'desc' }), '#/coordination');
  const bad = U.parseHash('#/coordination?sort=price&dir=up');
  assert.equal(bad.params.sort, 'cost');
  assert.equal(bad.params.dir, 'desc');
  assert.equal(bad.page, 'coordination', 'a listed page is not dropped');
});

test('the session list carries the peak instant as a page-local param', () => {
  const parsed = U.parseHash('#/sessions?at=2026-10-15T09:30:00Z');
  assert.equal(parsed.params.at, '2026-10-15T09:30:00Z');
  assert.equal(U.buildHash('sessions', { at: '2026-10-15T09:30:00Z' }), '#/sessions?at=2026-10-15T09%3A30%3A00Z');
  assert.equal(U.parseHash('#/sessions').params.at, '');
});

test('the mix Abs/% mode is a page-local URL key (R6 P2-4)', () => {
  assert.equal(U.parseHash('#/models?mode=abs').params.mode, 'abs');
  assert.equal(U.parseHash('#/models?mode=nope').params.mode, 'pct');
  assert.equal(U.buildHash('models', { mode: 'abs' }), '#/models?mode=abs');
  assert.equal(U.buildHash('models', { mode: 'pct' }), '#/models');
});

test('the models panel selector is a scroll-only allow-listed param', () => {
  assert.equal(U.parseHash('#/models?panel=providers').params.panel, 'providers');
  assert.equal(U.parseHash('#/models?panel=efficiency').params.panel, 'efficiency');
  assert.equal(U.parseHash('#/models?panel=nope').params.panel, '', 'unknown panel is ignored');
  assert.equal(U.buildHash('models', { panel: 'providers' }), '#/models?panel=providers');
  assert.equal(U.buildHash('models', { panel: 'efficiency' }), '#/models?panel=efficiency');
});

test('round-trip serialize->parse for every surviving filter field', () => {
  const full = {
    sessions: { sort: 'tokens', dir: 'asc', at: '2026-10-15T09:30:00Z', repo: 'my-repo', q: 'potato search', role: 'worker' },
    projects: { sort: 'share', dir: 'asc' },
    coordination: { sort: 'retry', dir: 'asc' },
    models: { grain: 'sdk', sense: 'actual', hide: 'x,y', mode: 'abs', panel: 'providers' },
  };
  Object.keys(full).forEach(function (page) {
    const h = U.buildHash(page, full[page]);
    assert.ok(h.indexOf('#/' + page) === 0, page + ' keeps its route');
    const back = U.parseHash(h);
    assert.equal(back.page, page);
    Object.keys(full[page]).forEach(function (k) {
      assert.equal(back.params[k], full[page][k], page + '.' + k + ' round-trips');
    });
  });
});

test('defaults are omitted so plain links stay short', () => {
  assert.equal(U.buildHash('sessions', { sort: 'cost', dir: 'desc', at: '', repo: '', q: '', role: '' }), '#/sessions');
  assert.equal(U.buildHash('models', { grain: '', sense: 'shadow', hide: '', mode: 'pct', panel: '' }), '#/models');
  // A page this scheme does not own builds its bare hash, never a fake query.
  assert.equal(U.buildHash('edges', { type: 'reset' }), '#/edges');
});

test('invalid values fall back to defaults safely', () => {
  const badSess = U.parseHash('#/sessions?role=root&sort=hitRate&dir=up');
  assert.equal(badSess.params.role, '');
  // The R5 allow-list replaced the legacy columns: the retired rival rate is
  // no longer a sort key and falls back to the cost default (PA-R5-9).
  assert.equal(badSess.params.sort, 'cost');
  assert.equal(badSess.params.dir, 'desc');
  const badModels = U.parseHash('#/models?sense=maybe&panel=sideways');
  assert.equal(badModels.params.sense, 'shadow');
  assert.equal(badModels.params.panel, '');
  // Malformed escapes never throw.
  assert.doesNotThrow(() => U.parseHash('#/models?panel=%E0%A4%A'));
});

test('unknown params are preserved through rebuild but have no spec', () => {
  const parsed = U.parseHash('#/models?panel=providers&future=1');
  assert.equal(parsed.params.panel, 'providers');
  assert.equal(parsed.params.future, '1', 'unknown kept for preservation');
  assert.ok(!Object.prototype.hasOwnProperty.call(U.SPECS.models, 'future'), 'unknown has no spec entry');
  const rebuilt = U.buildHash('models', parsed.params);
  assert.ok(rebuilt.includes('panel=providers'), 'known survives: ' + rebuilt);
  assert.ok(rebuilt.includes('future=1'), 'unknown survives: ' + rebuilt);
  // Special characters survive encoding round-trip.
  const enc = U.parseHash(U.buildHash('sessions', { q: 'a&b=c d', repo: 'x/y' }));
  assert.equal(enc.params.q, 'a&b=c d');
  assert.equal(enc.params.repo, 'x/y');
});

test('routeAction never pushes for same-hash application (no event loops)', () => {
  assert.equal(U.routeAction('#/models?panel=providers', '#/models?panel=providers'), 'none');
  assert.equal(U.routeAction('#/models', '#/models'), 'none');
  assert.equal(U.routeAction('#/models', '#/models?panel=providers'), 'push');
  assert.equal(U.routeAction('#/brief', '#/models?grain=sdk'), 'push');
  assert.equal(U.routeAction('#/models', ''), 'none');
});
