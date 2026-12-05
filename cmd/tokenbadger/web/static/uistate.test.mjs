// Tests for the JS mirror of the URL-state grammar (UrlState.parseScope /
// UrlState.encodeScope). Every case comes from uistate_vectors.json, the
// same file internal/uistate/scope_test.go loads, so the two sides cannot
// drift.
// Run: node --test cmd/tokenbadger/web/static/uistate.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const U = require('./url_state.js');
const vectors = JSON.parse(readFileSync(new URL('./uistate_vectors.json', import.meta.url), 'utf8'));

test('the shared vector file is present and non-empty', () => {
  assert.ok(Array.isArray(vectors.cases) && vectors.cases.length > 0);
});

vectors.cases.forEach((c) => {
  test('vector: ' + c.name, () => {
    const got = U.parseScope(c.hash);
    if (c.error) {
      assert.equal(got.ok, false, c.hash + ' should fail');
      assert.equal(got.error, c.error);
      return;
    }
    assert.equal(got.ok, true, c.hash + ': ' + JSON.stringify(got));
    assert.deepEqual(got.scope, c.scope);
    const page = c.hash.slice(2).split('?')[0];
    assert.equal(U.encodeScope(page, got.scope), c.canonical);
  });
});

test('unknown params are ignored by the scope layer, not by SPECS', () => {
  const got = U.parseScope('#/models?panel=providers&range=8h');
  assert.equal(got.ok, true);
  assert.equal(got.scope.range, '8h');
  assert.equal(U.encodeScope('models', got.scope), '#/models?range=8h');
  // The page-local layer still owns its own params.
  assert.equal(U.parseHash('#/models?panel=providers').params.panel, 'providers');
});

test('a non-dashboard hash is not a scope', () => {
  assert.equal(U.parseScope('#tab-edges').error, 'hash_invalid');
});
