// R6 acceptance check 1, markup half: index.html ships exactly five nav
// links, six panels (five surfaces + the session drill) and no link to a
// retired hash. It can only be green once the seven panels are deleted, so
// it belongs to the commit that deletes them (nav_links.test.mjs owns the
// JS table and passes earlier).
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const dir = path.dirname(fileURLToPath(import.meta.url));
const U = require('./url_state.js');
const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8');
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');

function navRoutes() {
  const at = appSrc.indexOf('const NAV_ROUTES = {');
  const end = appSrc.indexOf('};', at) + 2;
  return new Function(appSrc.slice(at, end) + '; return NAV_ROUTES;')();
}
const NAV_ROUTES = navRoutes();

function all(re, src) {
  const out = [];
  let m;
  while ((m = re.exec(src)) !== null) out.push(m[1]);
  return out;
}

const hrefs = all(/href="#\/([^"]*)"/g, html);
const navKeys = all(/data-nav="([^"]+)"/g, html);
const panelIds = all(/<section id="(tab-[a-z]+)"/g, html);

test('five nav links, one group, no retired tab', () => {
  assert.equal(navKeys.length, 5, 'nav links: ' + navKeys.join(','));
  assert.deepEqual(navKeys, ['brief', 'projects', 'models', 'coordination', 'cache']);
  assert.equal((html.match(/class="nav-tab/g) || []).length, 5);
  assert.equal((html.match(/nav-group-label/g) || []).length, 1, 'one nav group, no Live quota/Analysis labels');
});

test('six panels: the five surfaces plus the session drill', () => {
  assert.deepEqual(panelIds.slice().sort(), ['tab-brief', 'tab-cache', 'tab-coordination', 'tab-models', 'tab-projects', 'tab-sessions']);
  assert.equal(panelIds.length, 6);
});

test('every #/ link parses to a live page or the session drill', () => {
  assert.ok(hrefs.length > 0);
  hrefs.forEach(function (tail) {
    const h = '#/' + tail;
    const parsed = U.parseHash(h);
    if (parsed.page) {
      assert.ok(U.PAGES.indexOf(parsed.page) >= 0, h + ' names a non-page');
      assert.equal(parsed.error, '', h + ' has an invalid tail');
      return;
    }
    // An in-page link may name a session key or a bare page with params the
    // grammar strips; anything else is a dead link.
    const slug = tail.split('?')[0].split('/')[0];
    assert.ok(U.PAGES.indexOf(slug) >= 0, h + ' names a retired page');
  });
});

test('no #/ link points at a retired hash', () => {
  const sources = U.LEGACY_REDIRECTS.map(r => r.from);
  hrefs.forEach(function (tail) {
    const slug = tail.split('?')[0].split('/')[0];
    assert.equal(sources.indexOf(slug), -1, '#/' + tail + ' still links a retired view');
  });
});

test('each data-nav is a NAV_ROUTES key and each route has one panel', () => {
  navKeys.forEach(k => assert.ok(NAV_ROUTES[k], k + ' is not a route'));
  const routed = Object.keys(NAV_ROUTES).map(k => NAV_ROUTES[k]);
  assert.equal(new Set(routed).size, routed.length, 'two routes share a panel');
  routed.forEach(id => assert.equal(panelIds.filter(p => p === id).length, 1, id + ' has no panel'));
});

test('the session drill is a route with no nav link', () => {
  assert.ok(NAV_ROUTES.sessions, 'sessions is a route');
  assert.equal(navKeys.indexOf('sessions'), -1, 'sessions is not a nav link');
  assert.ok(panelIds.indexOf('tab-sessions') >= 0);
});

test('the retired panel ids and the banner classes are gone', () => {
  ['tab-explore', 'tab-breakdown', 'tab-performance', 'tab-calibration', 'tab-quota', 'tab-edges', 'tab-sources'].forEach(function (id) {
    assert.equal(html.indexOf('id="' + id + '"'), -1, id + ' still ships');
  });
  assert.doesNotMatch(html, /Metric definitions|Performance terms/);
  assert.doesNotMatch(html, /pf-glossary|xp-glossary|pf-grain-banner/);
  assert.doesNotMatch(appSrc, /pf-glossary|xp-glossary|pf-grain-banner/);
  assert.doesNotMatch(html, /href="#\/operator"|operator-drawer|data-nav="operator"|tab-operator/);
});

test('each surface keeps its own visible freshness strip', () => {
  ['brief', 'projects', 'models', 'coordination', 'cache', 'sessions'].forEach(function (name) {
    const id = name + '-freshness';
    const idx = html.indexOf('id="' + id + '"');
    assert.ok(idx > 0, id + ' is missing');
    const open = html.lastIndexOf('<', idx);
    const close = html.indexOf('>', idx);
    const tag = html.slice(open, close);
    assert.doesNotMatch(tag, /display:\s*none|hidden/, id + ' is hidden');
  });
});
