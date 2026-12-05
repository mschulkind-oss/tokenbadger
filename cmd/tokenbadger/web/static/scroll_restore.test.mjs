// One saved position per hash: Back restores the prior view's scroll as well
// as its filters. A hash with no saved entry restores nothing — `null`, never
// 0, so a fresh view is not jumped to the top.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const require = createRequire(import.meta.url);
const ScrollRestore = require('./scroll_restore.js');

function storage() {
  const map = new Map();
  return {
    map: map,
    getItem(k) { return map.has(k) ? map.get(k) : null; },
    setItem(k, v) { map.set(k, String(v)); },
    removeItem(k) { map.delete(k); },
  };
}

test('save and take round-trip one position per hash', () => {
  const s = storage();
  assert.equal(ScrollRestore.save('#/sessions', 420, s), true);
  assert.equal(ScrollRestore.save('#/coordination', 90, s), true);
  assert.equal(ScrollRestore.take('#/sessions', s), 420);
  assert.equal(ScrollRestore.take('#/coordination', s), 90);
});

test('take on a hash with no saved entry returns null, never 0', () => {
  const s = storage();
  assert.equal(ScrollRestore.take('#/brief', s), null);
  assert.notEqual(ScrollRestore.take('#/brief', s), 0);
  assert.equal(ScrollRestore.take('', s), null);
});

test('a restored position is consumed, so the next fresh arrival starts at the top', () => {
  const s = storage();
  ScrollRestore.save('#/sessions', 300, s);
  assert.equal(ScrollRestore.take('#/sessions', s), 300);
  assert.equal(ScrollRestore.take('#/sessions', s), null);
});

test('a second save for the same hash replaces the first', () => {
  const s = storage();
  ScrollRestore.save('#/sessions', 300, s);
  ScrollRestore.save('#/sessions', 10, s);
  assert.equal(ScrollRestore.take('#/sessions', s), 10);
});

test('forget drops one hash and leaves the others', () => {
  const s = storage();
  ScrollRestore.save('#/sessions', 300, s);
  ScrollRestore.save('#/coordination', 30, s);
  assert.equal(ScrollRestore.forget('#/sessions', s), true);
  assert.equal(ScrollRestore.take('#/sessions', s), null);
  assert.equal(ScrollRestore.take('#/coordination', s), 30);
});

test('a missing storage or a nonsense position saves nothing', () => {
  assert.equal(ScrollRestore.save('#/sessions', 10, null), false);
  assert.equal(ScrollRestore.take('#/sessions', null), null);
  const s = storage();
  assert.equal(ScrollRestore.save('#/sessions', NaN, s), false);
  assert.equal(ScrollRestore.save('#/sessions', -1, s), false);
  assert.equal(ScrollRestore.save('', 10, s), false);
});

// env is one page: a hash, a scroll position, and the two ways a hash view is
// left. click applies the browser's default navigation *after* the page's own
// listeners ran, which is the order the save depends on.
function env(startHash, startY) {
  const state = { hash: startHash, y: startY, navs: [], listeners: [] };
  const location = { get hash() { return state.hash; } };
  const history = {
    length: 3,
    pushState(s, t, h) { state.navs.push(['pushState', h]); if (h !== undefined) state.hash = h; },
    replaceState(s, t, h) { state.navs.push(['replaceState', h]); if (h !== undefined) state.hash = h; },
  };
  const document = {
    addEventListener(name, fn, capture) { state.listeners.push({ name: name, fn: fn, capture: capture }); },
    removeEventListener(name, fn, capture) {
      const at = state.listeners.findIndex(function (l) { return l.name === name && l.fn === fn; });
      if (at >= 0) state.listeners.splice(at, 1);
    },
  };
  function anchor(href) {
    const a = { tagName: 'A', parentNode: null, getAttribute(k) { return k === 'href' ? href : null; } };
    return { target: a, anchor: a };
  }
  return {
    state: state,
    history: history,
    location: location,
    document: document,
    anchor: anchor,
    // click dispatches the page's listeners, then the browser navigates.
    click(event) {
      state.listeners.slice().forEach(function (l) {
        if (l.name === 'click') l.fn(event);
      });
      const href = event.target.getAttribute('href');
      if (href && href.charAt(0) === '#' && !event.defaultPrevented) state.hash = href;
    },
  };
}

test('an in-page link click saves the list position, so Back restores it', () => {
  const e = env('#/sessions?range=7d&project=alpha', 502);
  const s = storage();
  const wired = ScrollRestore.wire({
    history: e.history, location: e.location, document: e.document, storage: s,
    scrollY: function () { return e.state.y; },
  });
  const detail = '#/sessions/0123456789abcdef01234567?range=7d&project=alpha';

  // The drill: a plain anchor click, no pushState anywhere.
  e.click(e.anchor(detail));
  assert.equal(e.state.hash, detail);
  assert.equal(s.getItem(ScrollRestore.PREFIX + detail), null, 'the position saved is the one being left');

  // Back: the hash is the list again and the saved position is still there.
  e.state.hash = '#/sessions?range=7d&project=alpha';
  assert.equal(ScrollRestore.take(e.state.hash, s), 502);

  wired.detach();
});

test('the click hook is a capture-phase listener that ignores other clicks', () => {
  const e = env('#/sessions', 400);
  const s = storage();
  const wired = ScrollRestore.wire({
    history: e.history, location: e.location, document: e.document, storage: s,
    scrollY: function () { return e.state.y; },
  });
  assert.equal(e.state.listeners[0].capture, true, 'the save must run before the browser navigates');

  // A link to another origin, a bare '#' and a modified click are not
  // navigations this page restores.
  e.click(e.anchor('/api/v1/sessions'));
  e.click(e.anchor('#'));
  const modified = e.anchor('#/coordination');
  modified.metaKey = true;
  e.click(modified);
  // A click that is not on a link at all.
  e.click({ target: { tagName: 'SPAN', parentNode: null, getAttribute() { return null; } } });
  assert.equal(ScrollRestore.take('#/sessions', s), null);

  wired.detach();
});

test('pushState and replaceState save the position of the hash they leave', () => {
  const e = env('#/coordination?range=7d', 120);
  const s = storage();
  const wired = ScrollRestore.wire({
    history: e.history, location: e.location, document: e.document, storage: s,
    scrollY: function () { return e.state.y; },
  });
  e.history.pushState(null, '', '#/coordination?range=7d&sort=runs');
  assert.equal(ScrollRestore.take('#/coordination?range=7d', s), 120);
  e.state.y = 40;
  e.history.replaceState(null, '', '#/coordination?range=7d&sort=runs&dir=asc');
  assert.equal(ScrollRestore.take('#/coordination?range=7d&sort=runs', s), 40);
  // The wrapped calls still reach the native history: the hash moved.
  assert.equal(e.state.hash, '#/coordination?range=7d&sort=runs&dir=asc');

  wired.detach();
});

test('detach puts the native history back and removes the click hook', () => {
  const e = env('#/sessions', 10);
  const nativePush = e.history.pushState;
  const nativeReplace = e.history.replaceState;
  const wired = ScrollRestore.wire({
    history: e.history, location: e.location, document: e.document, storage: storage(),
    scrollY: function () { return e.state.y; },
  });
  assert.notEqual(e.history.pushState, nativePush);
  wired.detach();
  assert.equal(e.history.pushState, nativePush);
  assert.equal(e.history.replaceState, nativeReplace);
  assert.equal(e.state.listeners.length, 0);
});
