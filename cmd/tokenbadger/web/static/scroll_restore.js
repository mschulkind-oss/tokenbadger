// Scroll restoration per hash (R5 §4.4). Back restores the prior view's
// position as well as its filters, so one saved position per hash is kept.
//
// `take` on a hash with no saved entry returns null, never 0: a fresh view
// must not be jumped to the top, and 0 is a real position.
//
// Pure: the storage is a Map-like with getItem/setItem/removeItem (window's
// localStorage in the browser, a Map in the node suites). `wire` is the one
// impure entry point and takes its environment as arguments, so the node
// suites drive it with a fake history/document.

// The two ways a hash view is left: the page's own pushState/replaceState
// (filters, sorting) and a plain in-page link, which changes the hash without
// either call. A saved position for the hash being left is what Back reads.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.ScrollRestore = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const PREFIX = 'tokenbadger.scroll:';

  function keyOf(hash) {
    return PREFIX + (hash || '');
  }

  function save(hash, y, storage) {
    if (!storage || !hash) return false;
    const n = Number(y);
    if (!isFinite(n) || n < 0) return false;
    storage.setItem(keyOf(hash), String(n));
    return true;
  }

  // take returns the saved position and forgets it: a restored position is
  // consumed, so a later fresh arrival at the same hash starts at the top.
  function take(hash, storage) {
    if (!storage || !hash) return null;
    const raw = storage.getItem(keyOf(hash));
    if (raw === null || raw === undefined || raw === '') return null;
    storage.removeItem(keyOf(hash));
    const n = Number(raw);
    return isFinite(n) && n >= 0 ? n : null;
  }

  function forget(hash, storage) {
    if (!storage || !hash) return false;
    storage.removeItem(keyOf(hash));
    return true;
  }

  // anchorOf walks up from an event target to the anchor that owns it, or
  // null when the click is not on a link.
  function anchorOf(node) {
    for (let n = node; n; n = n.parentNode) {
      const tag = String(n.tagName || '').toUpperCase();
      if (tag === 'A') return n;
    }
    return null;
  }

  // wire installs the save hooks on the page's history and document:
  // pushState/replaceState save before they navigate, and a capture-phase
  // click listener saves before an in-page `#/...` link changes the hash. The
  // capture phase matters: by the time a bubble-phase listener or hashchange
  // runs, the document already belongs to the next view.
  //
  // env: { history, location, document, storage, scrollY() }. Returns the
  // detach that puts the natives back (the node suites use it to isolate).
  function wire(env) {
    const history = env.history;
    const doc = env.document;
    const storage = env.storage;
    const hashNow = function () { return (env.location && env.location.hash) || ''; };
    const scrollNow = function () { return env.scrollY ? env.scrollY() : 0; };
    const saveCurrent = function () { save(hashNow(), scrollNow(), storage); };

    const natives = {};
    ['pushState', 'replaceState'].forEach(function (name) {
      natives[name] = history[name];
      history[name] = function () {
        saveCurrent();
        return natives[name].apply(history, arguments);
      };
    });

    function onClick(event) {
      if (!event || event.defaultPrevented) return;
      if (event.button !== undefined && event.button !== 0) return;
      if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      const a = anchorOf(event.target);
      if (!a || !a.getAttribute) return;
      const href = a.getAttribute('href') || '';
      if (href.charAt(0) !== '#' || href === '#') return;
      if (a.getAttribute('download')) return;
      saveCurrent();
    }
    doc.addEventListener('click', onClick, true);

    return {
      detach: function () {
        history.pushState = natives.pushState;
        history.replaceState = natives.replaceState;
        doc.removeEventListener('click', onClick, true);
      },
    };
  }

  return { PREFIX: PREFIX, save: save, take: take, forget: forget, wire: wire };
});
