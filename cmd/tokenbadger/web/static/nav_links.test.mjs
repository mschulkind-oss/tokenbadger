// R6 acceptance check 1, JS half: the route table the browser runs names
// exactly the five story surfaces plus the session drill, and no retired tab
// id survives in it. index.html is not read here — its own half is
// nav_chrome.test.mjs, which can only pass once the panels are gone.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const dir = path.dirname(fileURLToPath(import.meta.url));
const U = require('./url_state.js');
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');

function tables() {
  const routesAt = appSrc.indexOf('const NAV_ROUTES = {');
  assert.ok(routesAt !== -1, 'NAV_ROUTES is in app.js');
  const titlesAt = appSrc.indexOf('const NAV_TITLES = {');
  assert.ok(titlesAt > routesAt, 'NAV_TITLES follows NAV_ROUTES');
  const end = appSrc.indexOf('};', titlesAt) + 2;
  const body = appSrc.slice(routesAt, end);
  return new Function(body + '; return { NAV_ROUTES: NAV_ROUTES, NAV_TITLES: NAV_TITLES };')();
}

const { NAV_ROUTES, NAV_TITLES } = tables();
const RETIRED = ['explore', 'breakdown', 'performance', 'calibration', 'quota', 'edges', 'sources'];

test('PAGES is the five surfaces plus the shared session drill', () => {
  assert.deepEqual(U.PAGES, ['brief', 'projects', 'models', 'coordination', 'cache', 'sessions']);
});

test('NAV_ROUTES keys are exactly PAGES', () => {
  assert.deepEqual(Object.keys(NAV_ROUTES).sort(), U.PAGES.slice().sort());
});

test('NAV_TITLES names the same six routes', () => {
  assert.deepEqual(Object.keys(NAV_TITLES).sort(), Object.keys(NAV_ROUTES).sort());
  assert.equal(NAV_TITLES.brief, 'Brief');
  assert.equal(NAV_TITLES.sessions, 'Sessions');
});

test('no route names a retired tab id', () => {
  Object.keys(NAV_ROUTES).forEach(page => {
    const id = NAV_ROUTES[page];
    assert.ok(/^tab-[a-z]+$/.test(id), page + ' names a panel id: ' + id);
    assert.equal(RETIRED.indexOf(id.slice(4)), -1, page + ' still routes to ' + id);
  });
});

test('LEGACY_PAGES is gone; the retired slugs live in LEGACY_REDIRECTS', () => {
  assert.equal(U.LEGACY_PAGES, undefined, 'LEGACY_PAGES still exported');
  assert.equal(appSrc.indexOf('LEGACY_PAGES'), -1, 'app.js still mentions LEGACY_PAGES');
  const froms = U.LEGACY_REDIRECTS.map(r => r.from);
  RETIRED.forEach(slug => {
    assert.ok(froms.indexOf(slug) >= 0, slug + ' is not a redirect source');
    assert.equal(U.PAGES.indexOf(slug), -1, slug + ' is still a live page');
  });
});

test('the drill route keeps its key shape and the sessions title', () => {
  assert.equal(U.routeKeyPages.sessions, true);
  const parsed = U.parseHash('#/sessions/0123456789abcdef01234567');
  assert.equal(parsed.page, 'sessions');
  assert.equal(parsed.key, '0123456789abcdef01234567');
  assert.equal(parsed.error, '');
});
