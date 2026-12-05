// Acceptance check 1: every mounted tab round-trips the canonical scope.
// The nine tabs are the ones index.html ships today; a tab that drops
// range/tag fails here, not in a human comparison.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const UrlState = require('./url_state.js');

const TABS = ['brief', 'explore', 'projects', 'models', 'breakdown', 'sessions', 'sources', 'quota', 'edges', 'performance', 'calibration', 'cache'];
const HASH = '#/TAB?range=8h&project=alpha,beta&model=deepseek-floor&tag=streamlake-pinned&as_of=2026-10-21T00:00:00Z';

test('every mounted tab hash encode(parse(h)) === h', () => {
  TABS.forEach(function (tab) {
    const hash = HASH.replace('TAB', tab);
    const parsed = UrlState.parseScope(hash);
    assert.equal(parsed.ok, true, tab + ': ' + JSON.stringify(parsed));
    assert.equal(UrlState.encodeScope(tab, parsed.scope), hash, tab);
  });
});

test('every tab decodes the same scope', () => {
  const scopes = TABS.map(function (tab) {
    return UrlState.parseScope(HASH.replace('TAB', tab)).scope;
  });
  scopes.forEach(function (s) { assert.deepEqual(s, scopes[0]); });
  assert.deepEqual(scopes[0].project, ['alpha', 'beta']);
  assert.deepEqual(scopes[0].tag, ['streamlake-pinned']);
  assert.equal(scopes[0].range, '8h');
  assert.equal(scopes[0].as_of, '2026-10-21T00:00:00Z');
});

// The Cache page (R4) takes no page-local param: its state is the canonical
// scope, and a band click writes the `tag` key. A pre-R4 #/cache?vendor=…
// link still parses (url_state preserves unknown params) and is ignored.
test('#/cache carries the canonical scope and no page-local param', () => {
  const hash = '#/cache?range=8h&tag=streamlake-pinned';
  const parsed = UrlState.parseScope(hash);
  assert.equal(parsed.ok, true);
  assert.equal(UrlState.encodeScope('cache', parsed.scope), hash);
  // No page-local spec key exists, so nothing but the canonical scope (which
  // parseHash preserves as unknown params) can appear in the hash.
  assert.deepEqual(Object.keys(UrlState.SPECS.cache), []);
  assert.deepEqual(UrlState.parseHash('#/cache').params, {});
  assert.deepEqual(UrlState.parseHash('#/cache?vendor=all').params, { vendor: 'all' });
});

// The Models page also carries three page-local selectors (R3 PA-4). They
// are not canonical keys: parseScope ignores them and encodePage puts them
// back after the scope, so a deep link survives a scope change.
test('#/models round-trips grain, sense and hide beside the canonical scope', () => {
  const hash = '#/models?range=8h&project=alpha&grain=tokstats&sense=actual&hide=deepseek-floor%2COther';
  const parsed = UrlState.parseScope(hash);
  assert.equal(parsed.ok, true);
  assert.equal(parsed.scope.range, '8h');
  assert.deepEqual(parsed.scope.project, ['alpha']);
  const local = UrlState.parseHash(hash);
  assert.equal(local.page, 'models');
  assert.equal(local.params.grain, 'tokstats');
  assert.equal(local.params.sense, 'actual');
  assert.equal(local.params.hide, 'deepseek-floor,Other');
  assert.equal(UrlState.encodePage('models', parsed.scope, local.params), hash);
  // Defaults are omitted, so a plain #/models link stays short.
  assert.equal(UrlState.encodePage('models', parsed.scope, { grain: '', sense: 'shadow', hide: '' }),
    '#/models?range=8h&project=alpha');
});

test('a tab that drops range or tag fails the round-trip', () => {
  const dropped = '#/explore?project=alpha,beta&as_of=2026-10-21T00:00:00Z';
  const parsed = UrlState.parseScope(dropped);
  assert.equal(UrlState.encodeScope('explore', parsed.scope), dropped);
  assert.notEqual(UrlState.encodeScope('explore', parsed.scope), HASH.replace('TAB', 'explore'));
});
