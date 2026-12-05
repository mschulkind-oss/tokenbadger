// One denominator, one surface (design §0): the R5 session list and detail
// keep `cache_hit_rate_pct` in their payloads as agent data but never print it
// as a second cache hit rate; the Cache surface states the one denominator and
// every other view links #/cache. R6 deleted the Explore repo detail and the
// Inference sources card that this file also used to pin.
// Before this test the same window showed the payload's
// cache-read ÷ (input+output+cache-read) beside the Cache page's rate.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dir = path.dirname(fileURLToPath(import.meta.url));
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');
const html = fs.readFileSync(path.join(dir, 'index.html'), 'utf8');

function appFunction(declMarker, nextMarker) {
  const s = appSrc.indexOf(declMarker);
  assert.ok(s !== -1, `${declMarker.trim()} found in app.js`);
  const e = appSrc.indexOf(nextMarker, s);
  assert.ok(e !== -1, `${nextMarker.trim()} follows ${declMarker.trim()} in app.js`);
  return appSrc.slice(s, e);
}

function markup(fromMarker, toMarker) {
  const s = html.indexOf(fromMarker);
  assert.ok(s !== -1, `${fromMarker} is in the shipped markup`);
  const e = html.indexOf(toMarker, s);
  assert.ok(e !== -1, `${toMarker} closes the block ${fromMarker}`);
  return html.slice(s, e);
}

function assertNoRate(name, src) {
  assert.doesNotMatch(src, /cache_hit_rate_pct/, `${name} renders no rival cache rate`);
  assert.doesNotMatch(src, /Cache Hit Rate/, `${name} carries no second cache-rate label`);
}

function assertLinksNotRates(name, src) {
  assertNoRate(name, src);
  assert.match(src, /href="#\/cache"/, `${name} links the Cache surface`);
}

test('the R5 session list keeps the cache rate out of the list', () => {
  // The legacy repositories table and its rival rate column are replaced by
  // the R5 list (session, project, model(s), started, tokens, cost, outcome):
  // the cache rate keeps one denominator and one home, so the list names
  // neither a rate field nor a second cache-rate label.
  const list = fs.readFileSync(path.join(dir, 'session.js'), 'utf8');
  assert.doesNotMatch(list, /cache_hit_rate_pct/, 'the list renders no rival cache rate');
  assert.doesNotMatch(list, /Cache Hit Rate/, 'the list carries no second cache-rate label');
  // The detail's one split prints the payload's own denominator.
  assert.match(list, /denominator/, 'the detail names the one hit-rate denominator');
});

test('the R5 session list markup has no legacy repo table or drilldown', () => {
  const panel = markup('id="tab-sessions"', '</main>');
  assert.doesNotMatch(html, /id="repos-table"/, 'the legacy repositories table left the markup');
  assert.doesNotMatch(html, /id="repo-drilldown-container"/, 'the legacy repo drilldown left the markup');
  assert.doesNotMatch(panel, /Cache Hit Rate/, 'the Sessions page carries no second cache-rate label');
  assert.match(panel, /id="sessions-body"/, 'the R5 list and detail mount here');
});
