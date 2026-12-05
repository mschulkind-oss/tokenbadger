// Projects scope: a row click writes the global project scope as
// #/projects?project=<repo>, a second click on the same row clears it, and
// the scope round-trips through the one URL grammar.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const T = require('./projects_table.js');
const UrlState = require('./url_state.js');

const dir = path.dirname(fileURLToPath(import.meta.url));
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');

// loadProjectsScopeQuery evaluates the shipped helper (a browser IIFE needs
// document at load, so slice it out) against the real UrlState and a hash.
function loadProjectsScopeQuery(hash) {
  const start = appSrc.indexOf('  function projectsScopeQuery(');
  assert.ok(start !== -1, 'projectsScopeQuery found in app.js');
  const end = appSrc.indexOf('  function projectsTokenCell(', start);
  assert.ok(end !== -1, 'projectsTokenCell follows projectsScopeQuery in app.js');
  const factory = new Function(
    'UrlState',
    'window',
    `${appSrc.slice(start, end)}\nreturn projectsScopeQuery;`,
  );
  return factory(UrlState, { location: { hash } });
}

const BASE = { range: '24h', since: '', as_of: '', project: [], model: [], provider: [], tag: [] };

test('a row click selects that project, a second click clears it', () => {
  assert.deepEqual(T.scopeAfterRowClick([], 'alpha'), ['alpha']);
  assert.deepEqual(T.scopeAfterRowClick(['beta'], 'alpha'), ['alpha'], 'single-select replaces');
  assert.deepEqual(T.scopeAfterRowClick(['alpha'], 'alpha'), [], 'same row clears');
  assert.deepEqual(T.scopeAfterRowClick(['alpha', 'beta'], 'alpha'), ['alpha']);
});

test('the row click writes #/projects?project=<repo> and round-trips', () => {
  const scope = Object.assign({}, BASE, { project: T.scopeAfterRowClick([], 'alpha') });
  const hash = UrlState.encodeScope('projects', scope);
  assert.equal(hash, '#/projects?project=alpha');
  const parsed = UrlState.parseScope(hash);
  assert.equal(parsed.ok, true);
  assert.deepEqual(parsed.scope.project, ['alpha']);
  assert.equal(UrlState.encodeScope('projects', parsed.scope), hash);
});

test('clearing the chip removes the project and keeps the rest of the scope', () => {
  const parsed = UrlState.parseScope('#/projects?range=7d&project=alpha&tag=streamlake-pinned');
  const scope = Object.assign({}, parsed.scope, { project: T.scopeAfterRowClick(parsed.scope.project, 'alpha') });
  const hash = UrlState.encodeScope('projects', scope);
  assert.equal(hash, '#/projects?range=7d&tag=streamlake-pinned');
  assert.deepEqual(UrlState.parseScope(hash).scope.project, []);
});

test('the chip label is the project list the hash names', () => {
  const parsed = UrlState.parseScope('#/breakdown?project=alpha,beta');
  assert.equal(parsed.scope.project.join(', '), 'alpha, beta');
});

test('a drill table pins its project but keeps the page window', () => {
  const query = loadProjectsScopeQuery('#/projects?range=7d&project=beta&tag=streamlake-pinned')({ project: ['alpha'] });
  const params = new URLSearchParams(query);
  assert.equal(params.get('range'), '7d');
  assert.equal(params.get('tag'), 'streamlake-pinned');
  assert.equal(params.get('project'), 'alpha');
});

test('every drill fetch builds its URL from the scoped query', () => {
  // R6 deleted the Explore ribbon, so the surviving drills are the five
  // surfaces and the session detail: each appends the page scope, and none
  // hardcodes a project filter the page window would not carry.
  assert.ok(appSrc.split('projectsScopeQuery()').length - 1 >= 4,
    'the surviving surfaces fetch through the page scope');
  assert.ok(!appSrc.includes('/api/v1/projects/summary?project='),
    'no drill fetch may bypass the page scope');
  assert.ok(!appSrc.includes("'/api/v1/sessions/' + encodeURIComponent(state.sessionKey) + '?"),
    'the session detail carries the page scope, not a hand-built query');
});

// ---- PA-R6-1: a scope write never feeds the legacy redirect map -----------
// setProjectScope rebuilds the hash from the page the URL names, so a stale
// fallback there can emit a retired slug; the router would then rewrite it,
// print a moved notice and count tb.legacyHits (the counter the notice
// expiry is reviewed on). The shipped functions are sliced out of app.js and
// run against the real UrlState, then the router's next pass is replayed.
function appFunction(declMarker, nextMarker) {
  const s = appSrc.indexOf(declMarker);
  assert.ok(s !== -1, `${declMarker.trim()} found in app.js`);
  const e = appSrc.indexOf(nextMarker, s);
  assert.ok(e !== -1, `${nextMarker.trim()} follows ${declMarker.trim()} in app.js`);
  return appSrc.slice(s, e);
}

function loadSetProjectScope(hash, activeTab, modelsGrain) {
  const win = { location: { hash } };
  const state = { activeTab: activeTab || 'tab-projects', modelsGrain: modelsGrain || '' };
  const src = [
    'const window = deps.window;',
    'const UrlState = deps.UrlState;',
    'const state = deps.state;',
    'function urlState() { return UrlState; }',
    'function coordinationLocalParams() { return {}; }',
    'function syncProjectChrome() { deps.chrome(); }',
    'function fetchProjects() { deps.fetchProjects(); }',
    'function fetchBrief() { deps.fetchBrief(); }',
    appFunction('  function modelsLocalParams(', '  // scopeHashFor writes'),
    appFunction('  function scopeHashFor(', '  function modelsQuery('),
    appFunction('  function currentScope(', '  // syncProjectChrome renders'),
    'return setProjectScope;',
  ].join('\n');
  const calls = { chrome: 0, projects: 0, brief: 0 };
  const setProjectScope = new Function('deps', src)({
    window: win,
    UrlState,
    state,
    chrome() { calls.chrome += 1; },
    fetchProjects() { calls.projects += 1; },
    fetchBrief() { calls.brief += 1; },
  });
  return { setProjectScope, win, calls };
}

function memoryStore() {
  return {
    data: {},
    getItem(k) { return this.data[k] === undefined ? null : this.data[k]; },
    setItem(k, v) { this.data[k] = v; },
  };
}

// emitProjectScope writes the scope, then replays what the router does with
// the hash it wrote: a retired slug is rewritten and recorded.
function emitProjectScope(hash, projects, activeTab, modelsGrain) {
  const app = loadSetProjectScope(hash, activeTab, modelsGrain);
  app.setProjectScope(projects);
  const store = memoryStore();
  const redirect = UrlState.legacyRedirect(app.win.location.hash);
  if (redirect) UrlState.recordLegacyHit(redirect.from, store);
  const raw = store.getItem('tb.legacyHits');
  return {
    hash: app.win.location.hash,
    redirect,
    hits: raw ? JSON.parse(raw) : {},
    calls: app.calls,
  };
}

test('a project-scope action never emits a retired slug or a legacy hit', () => {
  ['', '#', '#/', '#/projects', '#/projects?range=7d&tag=streamlake-pinned',
    '#/brief', '#/models?grain=tokstats&sense=actual', '#/cache', '#/coordination',
    '#/sessions', '#/sessions/0123456789abcdef01234567'].forEach(function (hash) {
    const out = emitProjectScope(hash, ['alpha']);
    assert.equal(out.redirect, null, `${JSON.stringify(hash)} -> ${out.hash} still redirects`);
    assert.deepEqual(out.hits, {}, `${JSON.stringify(hash)} -> ${out.hash} counted a legacy hit`);
    const page = UrlState.parseHash(out.hash).page;
    assert.ok(UrlState.PAGES.indexOf(page) >= 0, `${JSON.stringify(hash)} -> ${out.hash} names no live page`);
    assert.deepEqual(UrlState.parseScope(out.hash).scope.project, ['alpha'], out.hash);
  });
});

test('a hash that names no page falls back to Projects, not to Explore', () => {
  assert.equal(emitProjectScope('', ['alpha']).hash, '#/projects?project=alpha');
  assert.equal(emitProjectScope('#', ['alpha']).hash, '#/projects?project=alpha');
  assert.equal(emitProjectScope('#/', ['alpha']).hash, '#/projects?project=alpha');
});

test('the scope write keeps the page the hash names and refetches the mounted one', () => {
  const projects = emitProjectScope('#/projects?range=7d', ['alpha'], 'tab-projects');
  assert.equal(projects.hash, '#/projects?range=7d&project=alpha');
  assert.deepEqual(projects.calls, { chrome: 1, projects: 1, brief: 0 });
  const brief = emitProjectScope('#/brief', ['alpha'], 'tab-brief');
  assert.equal(brief.hash, '#/brief?project=alpha');
  assert.deepEqual(brief.calls, { chrome: 1, projects: 0, brief: 1 });
  // Models carries page-local params beside the scope, and none of the
  // refetch branches fire off the Brief/Projects tabs.
  const models = emitProjectScope('#/models?grain=tokstats', ['alpha'], 'tab-models', 'tokstats');
  assert.equal(models.hash, '#/models?project=alpha&grain=tokstats');
  assert.deepEqual(models.calls, { chrome: 1, projects: 0, brief: 0 });
});
