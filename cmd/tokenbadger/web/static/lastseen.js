// "since last seen" (design §2.5): one timestamp per browser, no server
// state, no account. Resolve before update, store only when the page is
// hidden or unloaded, and never send the `last-seen` token to the server.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.LastSeen = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const KEY = 'tb.lastSeen';
  const FLOOR_MS = 8 * 60 * 60 * 1000;
  const CAP_MS = 7 * 24 * 60 * 60 * 1000;

  // resolveLastSeen returns concrete bounds for the since-last-seen preset:
  // clamp(min(stored, now - 8h), now - 7d, now). A visit ten minutes ago
  // still gets the 8h floor; a stored instant older than 7d clamps to 7d;
  // nothing stored resolves to now - 8h with a notice.
  function resolveLastSeen(stored, now) {
    const at = now instanceof Date ? now : new Date(now || Date.now());
    const raw = typeof stored === 'number' ? stored : Date.parse(stored);
    if (!stored || isNaN(raw)) {
      return {
        since: new Date(at.getTime() - FLOOR_MS),
        asOf: at,
        notice: 'no previous visit recorded — showing last 8h',
      };
    }
    const floorAt = at.getTime() - FLOOR_MS;
    const capAt = at.getTime() - CAP_MS;
    const since = Math.max(Math.min(raw, floorAt), capAt);
    return { since: new Date(since), asOf: at, notice: null };
  }

  function read(storage) {
    try { return storage ? storage.getItem(KEY) : null; } catch (_) { return null; }
  }

  // installLastSeen resolves on load and stores only on visibilitychange
  // (hidden) or unload, so a reload never moves its own floor.
  function installLastSeen(win, now) {
    const storage = win.localStorage;
    const resolved = resolveLastSeen(read(storage), now || new Date());
    const write = function () {
      try { storage.setItem(KEY, new Date().toISOString()); } catch (_) { /* private mode */ }
    };
    const doc = win.document;
    if (doc && doc.addEventListener) {
      doc.addEventListener('visibilitychange', function () {
        if (doc.visibilityState === 'hidden') write();
      });
    }
    if (win.addEventListener) win.addEventListener('unload', write);
    return resolved;
  }

  return { KEY: KEY, resolveLastSeen: resolveLastSeen, installLastSeen: installLastSeen };
});
