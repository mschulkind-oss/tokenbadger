// Review-fix regression tests that survive R6.
// Run: node --test cmd/tokenbadger/web/static/app_review_fixes.test.mjs
//
// R6 deleted the seven measurement panels, and with them every case here that
// sliced their renderers out of app.js (run-row cells, edges health banners,
// the label stagger, edge classification, quota-summary collectability, the
// edges scope line). What survives is the identity rule: the client alias map
// must still resolve the Muse plan ids, because the session and coordination
// surfaces print plan identities the server normalized.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const dir = path.dirname(fileURLToPath(import.meta.url));
const appSrc = fs.readFileSync(path.join(dir, 'app.js'), 'utf8');

function appFunction(declMarker, nextMarker) {
  const s = appSrc.indexOf(declMarker);
  assert.ok(s !== -1, `${declMarker.trim()} found in app.js`);
  const e = appSrc.indexOf(nextMarker, s);
  assert.ok(e !== -1, `${nextMarker.trim()} follows ${declMarker.trim()} in app.js`);
  return appSrc.slice(s, e);
}

// Muse split identity: the backend normalizes legacy plan ids, and the client
// alias map resolves them too (muse-code/muse/metamuse -> the registered
// metamuse-coder), so a stale or third-party payload never renders a phantom
// second plan entry for one subscription.
function loadPlanIdAliases() {
  const src = appFunction(
    '  const PLAN_ID_ALIASES = {',
    '  function normalizePlanId(planId) {');
  return new Function(`${src}\nreturn PLAN_ID_ALIASES;`)();
}

test('P3: muse-code/muse/metamuse resolve to the registered metamuse-coder', () => {
  const aliases = loadPlanIdAliases();
  for (const id of ['muse-code', 'muse', 'metamuse', 'meta-muse']) {
    assert.equal(aliases[id], 'metamuse-coder', `${id} must map to metamuse-coder`);
  }
});
