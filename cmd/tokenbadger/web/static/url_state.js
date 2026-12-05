// URL state helpers (no DOM): the single coherent hash-route scheme for the
// five story surfaces and the shared session drill.
// Loaded as a plain <script> before app.js in the browser; required as
// CJS under node for the node --test suite in url_state.test.mjs.
//
// Scheme: #/page?key=value&...  (e.g. #/models?grain=sdk&panel=providers)
//  - Plain #/page links keep working: missing params parse as defaults.
//  - Defaults are omitted on build so URLs stay short and stable.
//  - Invalid values for enumerated fields fall back to defaults (never throw).
//  - Unknown params are preserved through parse->build so foreign/deep
//    links are never silently stripped; applying state ignores them.
//  - The seven retired measurement hashes (explore, breakdown, performance,
//    calibration, quota, edges, sources) redirect permanently onto their
//    owning surface via legacyRedirect(); the notice and the hit counter are
//    the only parts that expire (PA-R6-1).
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) {
    module.exports = api;
  }
  root.UrlState = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  // Pages owned by this scheme: the five story surfaces plus the session
  // drill (a route, never a nav link). Every other pre-R6 slug is a
  // LEGACY_REDIRECTS source below.
  const PAGES = ['brief', 'projects', 'models', 'coordination', 'cache', 'sessions'];

  // Field specs per page: default value + optional allowlist. Fields
  // without an allowlist are free-text (repo names, search queries).
  // Short keys keep URLs readable.
  const SPECS = {
    // The Brief has no page-local param: its state is the canonical scope.
    brief: {},
    // Cache (R4) has no page-local param: a band click writes the canonical
    // `tag` scope, so the retired Cache Lifetimes `vendor` selector is gone
    // (PA-8). An old #/cache?vendor=… link still parses; the page ignores it.
    cache: {},
    // Sessions (R5): the list's own ordering (`sort` carries the columns the
    // R5 table renders, PA-R5-9 — the legacy repo/sessions/tokens/hitRate/
    // actualCost/shadowCost list is replaced, and the rival `hitRate` column
    // is gone with it), the peak click's `at` instant, and the two legacy
    // drill inputs (`repo`, `q`) that applyPageState maps onto the canonical
    // `project` scope and then drops from the rebuilt hash.
    sessions: {
      sort: { def: 'cost', allow: ['session', 'project', 'started', 'tokens', 'cost', 'outcome'] },
      dir: { def: 'desc', allow: ['asc', 'desc'] },
      at: { def: '' },
      repo: { def: '' },
      q: { def: '' },
      role: { def: '', allow: ['', 'coordinator', 'worker'] },
    },
    projects: {
      sort: { def: 'cost', allow: ['repo', 'cost', 'tokens', 'sessions', 'share', 'delta', 'model'] },
      dir: { def: 'desc', allow: ['asc', 'desc'] },
    },
    // Coordination (R5) owns sort/dir only: range, tag, project, model and
    // provider come from the canonical scope, and there is no page-local
    // filter beyond the table's own ordering.
    coordination: {
      sort: { def: 'cost', allow: ['project', 'runs', 'tokens', 'cost', 'retry', 'outcome'] },
      dir: { def: 'desc', allow: ['asc', 'desc'] },
    },
    // Models (R3) owns three page-local selectors (PA-4): the one
    // surface-wide grain, the waste ranking's cost sense, and the mix
    // trend's hidden series. They never enter the canonical scope layer.
    models: {
      grain: { def: '' },
      sense: { def: 'shadow', allow: ['shadow', 'actual'] },
      hide: { def: '' },
      // Abs/% is a rendering of the same payload, so it changes no fetch; it
      // is a page-local key all the same (P2-4): a reader who switched to
      // absolute dollars can hand the view to someone else.
      mode: { def: 'pct', allow: ['pct', 'abs'] },
      // Scroll-only selector (PA-R6-2): names the card a redirect or a
      // deep link brings into view. It changes no data, and an unknown
      // value is ignored like any other unknown param.
      panel: { def: '', allow: ['', 'efficiency', 'providers'] },
    },
  };

  // routeKeyPages own an identity in the path tail (#/sessions/<key>,
  // PA-R5-1). The tail is not a query key: identity has one spelling.
  const routeKeyPages = { sessions: true };
  // The shape derive.SessionKey emits: 24 lowercase hex characters. A raw
  // session id never appears in a hash, so nothing else is accepted.
  const routeKeyShape = /^[0-9a-f]{24}$/;

  // R6: the seven retired measurement hashes and the surface that answers
  // their story (plan §3.1). The map is permanent; the notice and the hit
  // counter are the only parts that expire (PA-R6-1).
  //
  // `forward` names the canonical scope keys the target inherits, in the
  // order they are written; `aliases` renames a legacy key onto a canonical
  // one (the canonical spelling wins when both are present); `drop` lists
  // the page-local state the target has no home for, so a link cannot leak a
  // filter the target silently ignores. `local` folds a legacy page-local
  // selector onto its surviving home.
  const LEGACY_NOTICE_RELEASES = 2;
  const LEGACY_CANONICAL = ['range', 'project', 'model', 'provider', 'tag', 'since', 'as_of'];
  const LEGACY_REDIRECTS = [
    {
      from: 'explore', to: 'projects',
      aliases: { repo: 'project', until: 'as_of' },
      drop: ['granularity', 'group_by', 'model_type', 'period', 'metric'],
      notice: 'Explore moved to Projects.',
    },
    {
      from: 'breakdown', to: 'brief',
      aliases: { repo: 'project' },
      drop: ['gran', 'mtype', 'metric'],
      notice: 'Breakdown moved to Brief.',
    },
    {
      from: 'performance', to: 'models',
      aliases: { repo: 'project', until: 'as_of' },
      drop: ['era', 'view', 'preset', 'section'],
      // The retired grain selector forwards unless it names the `all`
      // pseudo-grain (no Models row group); `view` folds into the
      // scroll-only `panel` selector (PA-R6-2).
      local: function (q) {
        const out = {};
        // SPECS.models order, so a redirected URL matches what buildHash writes.
        if (q.grain && q.grain !== 'all') out.grain = q.grain;
        out.panel = q.view === 'providers' ? 'providers' : 'efficiency';
        return out;
      },
      notice: 'Performance moved to Models; per-grain detail is `tokenbadger performance`.',
    },
    {
      from: 'calibration', to: 'models',
      drop: ['plan'],
      notice: 'Calibration economics moved to Models; regressions are `tokenbadger performance` / `compare`.',
    },
    {
      from: 'quota', to: 'brief',
      drop: ['plan'],
      notice: 'Quota is internal: `tokenbadger quota`, `tokenbadger doctor`.',
    },
    {
      from: 'edges', to: 'brief',
      drop: ['plan', 'type', 'limit', 'mode'],
      notice: 'Edges are internal: `tokenbadger quota`, `tokenbadger doctor`.',
    },
    {
      from: 'sources', to: 'brief',
      drop: ['status'],
      notice: 'Sources are internal: `tokenbadger sources`, `tokenbadger doctor`.',
    },
  ];
  const UNKNOWN_VIEW_NOTICE = 'That view moved; the retired views are listed in docs/reference/internal-cli.md.';

  function queryPairs(hash) {
    const h = hash || '';
    const out = {};
    const qi = h.indexOf('?');
    if (qi < 0) return out;
    h.slice(qi + 1).split('&').forEach(function (kv) {
      if (!kv) return;
      const eq = kv.indexOf('=');
      let k, v;
      try {
        k = decodeURIComponent(eq >= 0 ? kv.slice(0, eq) : kv);
        v = eq >= 0 ? decodeURIComponent(kv.slice(eq + 1)) : '';
      } catch (_) {
        return; // Malformed escape: drop the pair, keep the rest.
      }
      if (!k) return;
      // A repeated list key is one scope list, not a last-wins scalar.
      if (out[k] !== undefined && ['project', 'model', 'provider', 'tag'].indexOf(k) >= 0) out[k] += ',' + v;
      else out[k] = v;
    });
    return out;
  }

  function encodePairs(pairs) {
    return pairs.map(function (kv) {
      return encodeURIComponent(kv[0]) + '=' + encodeURIComponent(kv[1]);
    }).join('&');
  }

  // legacyRedirect rewrites a retired hash onto its surviving surface.
  // Returns null when the hash is live (or not a dashboard hash at all), or
  // {from, hash, notice}. `releases` overrides LEGACY_NOTICE_RELEASES so the
  // expiry is testable; at 0 the redirect is silent but still happens.
  function legacyRedirect(hash, releases) {
    const h = hash || '';
    if (!h) return null;
    let page = pageOf(h);
    // The old #tab-<slug> bookmarks reach the same target as #/<slug>.
    if (!page && h.indexOf('#tab-') === 0) page = h.slice(5).split('?')[0];
    if (!page || PAGES.indexOf(page) >= 0) return null;
    if (h.indexOf('#/') !== 0 && h.indexOf('#tab-') !== 0) return null;
    const q = queryPairs(h);
    const noticeOn = (releases === undefined ? LEGACY_NOTICE_RELEASES : releases) > 0;
    const row = LEGACY_REDIRECTS.filter(function (r) { return r.from === page; })[0];
    if (!row) {
      // An unknown dashboard view lands on the default surface rather than a
      // blank page; the notice names where the retired list lives.
      return { from: page, hash: '#/brief', notice: noticeOn ? UNKNOWN_VIEW_NOTICE : '' };
    }
    const aliases = row.aliases || {};
    const pairs = [];
    LEGACY_CANONICAL.forEach(function (k) {
      let v = q[k];
      if (v === undefined) {
        Object.keys(aliases).forEach(function (a) { if (aliases[a] === k && q[a] !== undefined) v = q[a]; });
      }
      if (v !== undefined && v !== '') pairs.push([k, v]);
    });
    const local = row.local ? row.local(q) : {};
    Object.keys(local).forEach(function (k) {
      if (local[k] !== undefined && local[k] !== '') pairs.push([k, local[k]]);
    });
    return {
      from: page,
      hash: '#/' + row.to + (pairs.length ? '?' + encodePairs(pairs) : ''),
      notice: noticeOn ? row.notice : '',
    };
  }

  // PA-R6-5: a redirect hit is a client-side counter, never a request. The
  // map is permanent, so this is the only evidence the notice window is
  // still earning its space; it is reviewed before the silent phase.
  // `storage` is injectable for the test; the browser's localStorage is the
  // default and a throwing storage (private mode) never breaks the redirect.
  function recordLegacyHit(from, storage) {
    const s = storage || (typeof localStorage !== 'undefined' ? localStorage : null);
    if (!s || !from) return;
    try {
      const raw = s.getItem('tb.legacyHits');
      const counts = raw ? JSON.parse(raw) : {};
      counts[from] = (counts[from] || 0) + 1;
      s.setItem('tb.legacyHits', JSON.stringify(counts));
    } catch (_) { /* best effort: counting never blocks a redirect */ }
  }

  function pageOf(hash) {
    const h = hash || '';
    if (h === '#') return '';
    if (h.indexOf('#/') !== 0) return '';
    return h.slice(2).split('?')[0].split('/')[0];
  }

  // pathTail is the segment after the page, up to the query string.
  function pathTail(hash) {
    const h = hash || '';
    if (h.indexOf('#/') !== 0) return '';
    const rest = h.slice(2).split('?')[0];
    const at = rest.indexOf('/');
    if (at < 0) return '';
    return rest.slice(at + 1).replace(/\/$/, '');
  }

  // Parse any dashboard hash. Returns {page, key, params, error} where page
  // is '' for non-dashboard hashes and key is the path tail of a page that
  // owns one ('' otherwise). A tail on a page that owns no key, or a tail
  // that is not the key shape, is `route_invalid` — the same code
  // internal/uistate returns. A retired hash never reaches here: app.js
  // rewrites it through legacyRedirect() first.
  function parseHash(hash) {
    const h = hash || '';
    const page = pageOf(h);
    if (!page) return { page: '', key: '', params: {}, error: '' };
    if (PAGES.indexOf(page) < 0) return { page: '', key: '', params: {}, error: '' };
    const tail = pathTail(h);
    let key = '';
    let error = '';
    if (tail) {
      if (!routeKeyPages[page] || !routeKeyShape.test(tail)) error = 'route_invalid';
      else key = tail;
    }
    const spec = SPECS[page];
    const params = {};
    Object.keys(spec).forEach(function (k) { params[k] = spec[k].def; });
    const qi = h.indexOf('?');
    if (qi < 0) return { page: page, key: key, params: params, error: error };
    h.slice(qi + 1).split('&').forEach(function (kv) {
      if (!kv) return;
      const eq = kv.indexOf('=');
      let k, v;
      try {
        k = decodeURIComponent(eq >= 0 ? kv.slice(0, eq) : kv);
        v = eq >= 0 ? decodeURIComponent(kv.slice(eq + 1)) : '';
      } catch (_) {
        return; // Malformed escape: drop the pair, keep the rest.
      }
      if (Object.prototype.hasOwnProperty.call(spec, k)) {
        const allow = spec[k].allow;
        params[k] = (allow && allow.indexOf(v) < 0) ? spec[k].def : v;
      } else if (k) {
        // Unknown param: preserved verbatim so rebuild keeps it, but
        // state application ignores it (no spec entry to read).
        params[k] = v;
      }
    });
    return { page: page, key: key, params: params, error: error };
  }

  // Build a hash for page from params. Known fields at default values
  // are omitted; unknown keys pass through verbatim. Key order follows
  // the spec (stable), unknowns append in object order.
  function buildHash(page, params) {
    const p = params || {};
    // A page may carry an identity tail (#/sessions/<key>); the spec belongs
    // to the base page, and the tail is written verbatim by encodeScope and
    // inherited here so a keyed page keeps its page-local params.
    const base = String(page || '').split('/')[0];
    if (PAGES.indexOf(base) < 0) return '#/' + page;
    const spec = SPECS[base];
    const parts = [];
    Object.keys(spec).forEach(function (k) {
      const v = p[k];
      if (v === undefined || v === null || v === '') return;
      const allow = spec[k].allow;
      const val = String(v);
      if (allow && allow.indexOf(val) < 0) return; // Invalid: omit (parses as default).
      if (val === spec[k].def) return; // Default: omit for short stable URLs.
      parts.push([k, val]);
    });
    Object.keys(p).forEach(function (k) {
      if (Object.prototype.hasOwnProperty.call(spec, k)) return;
      const v = p[k];
      if (v === undefined || v === null || v === '') return;
      parts.push([k, String(v)]);
    });
    if (!parts.length) return '#/' + page;
    return '#/' + page + '?' + parts.map(function (kv) {
      return encodeURIComponent(kv[0]) + '=' + encodeURIComponent(kv[1]);
    }).join('&');
  }

  // ---- Canonical scope layer (design §2.1) ------------------------------
  // parseScope/encodeScope own the seven canonical params (range, since,
  // as_of, project, model, provider, tag) on every page. This is a mirror of
  // internal/uistate, not a second definition: both sides load
  // uistate_vectors.json and must satisfy every vector. Page-local params
  // stay in SPECS; no key belongs to both layers.
  const RANGE_TOKENS = ['last-seen', '8h', '24h', '7d', '30d', 'custom'];
  const DEFAULT_RANGE = '24h';
  // Canonical serialization order, shared with the Go encoder.
  const SCOPE_ORDER = ['range', 'project', 'model', 'provider', 'tag', 'since', 'as_of'];
  const MULTI_KEYS = { project: 'project', model: 'model', provider: 'provider', tag: 'tag' };

  function scopeError(code) { return { ok: false, error: code }; }

  // Escape only what breaks the grammar (& = ? # % + space), so commas and
  // colons stay readable exactly as internal/uistate writes them.
  function escapeParam(s) {
    let out = '';
    for (const ch of String(s)) {
      if (ch === ' ') out += '%20';
      else if ('&=?#%+'.indexOf(ch) >= 0) out += '%' + ch.charCodeAt(0).toString(16).toUpperCase().padStart(2, '0');
      else out += ch;
    }
    return out;
  }

  function normalizeList(values) {
    const seen = {};
    values.forEach(function (v) {
      String(v).split(',').forEach(function (part) {
        const p = part.trim();
        if (!p || seen[p]) return;
        seen[p] = true;
      });
    });
    return Object.keys(seen).sort();
  }

  function emptyScope() {
    return { range: DEFAULT_RANGE, since: '', as_of: '', project: [], model: [], provider: [], tag: [] };
  }

  function isoSeconds(v) {
    const d = new Date(v);
    if (isNaN(d.getTime())) return '';
    return d.toISOString().replace(/\.000Z$/, 'Z');
  }

  // Parse a hash into the canonical scope. Returns {ok:true, scope} or
  // {ok:false, error:<code>} with the same codes as internal/uistate.
  function parseScope(hash) {
    const h = hash || '';
    if (h.indexOf('#/') !== 0) return scopeError('hash_invalid');
    const rest = h.slice(2);
    const qi = rest.indexOf('?');
    const page = qi < 0 ? rest : rest.slice(0, qi);
    if (!page.replace(/\/$/, '')) return scopeError('route_invalid');
    const raw = qi < 0 ? '' : rest.slice(qi + 1);
    const lists = { project: [], model: [], provider: [], tag: [] };
    const single = {};
    raw.split('&').forEach(function (kv) {
      if (!kv) return;
      const eq = kv.indexOf('=');
      let k, v;
      try {
        k = decodeURIComponent(eq >= 0 ? kv.slice(0, eq) : kv);
        v = eq >= 0 ? decodeURIComponent(kv.slice(eq + 1)) : '';
      } catch (_) {
        return; // Malformed escape: drop the pair, keep the rest.
      }
      if (Object.prototype.hasOwnProperty.call(MULTI_KEYS, k)) lists[k].push(v);
      else if (k === 'range' || k === 'since' || k === 'as_of') single[k] = v;
      // Any other key belongs to the page-local layer and is ignored here.
    });
    const scope = emptyScope();
    scope.range = (single.range || '').trim() || DEFAULT_RANGE;
    if (RANGE_TOKENS.indexOf(scope.range) < 0) return scopeError('range_invalid');
    if (scope.range === 'last-seen') return scopeError('last_seen_client_only');
    Object.keys(MULTI_KEYS).forEach(function (k) { scope[k] = normalizeList(lists[k]); });
    const since = (single.since || '').trim();
    const asOf = (single.as_of || '').trim();
    if (scope.range === 'custom') {
      if (!since || !asOf) return scopeError('custom_range_incomplete');
      const s = isoSeconds(since);
      const a = isoSeconds(asOf);
      if (!s || !a) return scopeError('timestamp_invalid');
      if (!(Date.parse(s) < Date.parse(a))) return scopeError('since_not_before_as_of');
      scope.since = s;
      scope.as_of = a;
      return { ok: true, scope: scope };
    }
    if (asOf) {
      const a = isoSeconds(asOf);
      if (!a) return scopeError('timestamp_invalid');
      scope.as_of = a;
    }
    return { ok: true, scope: scope };
  }

  // Serialize a canonical scope into a page hash. Defaults are omitted and
  // the parameter order is fixed, so a canonical hash is its own round-trip.
  function encodeScope(page, scope) {
    const s = scope || {};
    const fields = {};
    Object.keys(MULTI_KEYS).forEach(function (k) {
      const v = normalizeList(s[k] || []);
      if (v.length) fields[k] = v.join(',');
    });
    const rng = s.range || DEFAULT_RANGE;
    if (rng !== DEFAULT_RANGE) fields.range = rng;
    if (rng === 'custom') {
      if (s.since) fields.since = s.since;
      if (s.as_of) fields.as_of = s.as_of;
    } else if (s.as_of) {
      fields.as_of = s.as_of;
    }
    const parts = [];
    SCOPE_ORDER.forEach(function (k) {
      if (fields[k] === undefined || fields[k] === '') return;
      parts.push(escapeParam(k) + '=' + escapeParam(fields[k]));
    });
    return '#/' + page + (parts.length ? '?' + parts.join('&') : '');
  }

  // encodePage serializes a page whose hash carries BOTH layers: the
  // canonical scope (range/since/as_of/project/model/provider/tag) and the
  // page-local params (Models' grain/sense/hide). The two layers have
  // disjoint keys by rule, so the result is the canonical params first, the
  // page-local params second. encodeScope alone would drop the page-local
  // keys; buildHash alone would drop the scope.
  function encodePage(page, scope, params) {
    const canonical = encodeScope(page, scope);
    // parseHash returns the canonical keys too (it preserves unknown
    // params), so a caller may hand back the merged object; the scope layer
    // owns those keys and the local layer must not repeat them.
    const own = {};
    Object.keys(params || {}).forEach(function (k) {
      if (SCOPE_ORDER.indexOf(k) < 0) own[k] = params[k];
    });
    const local = buildHash(page, own);
    const li = local.indexOf('?');
    if (li < 0) return canonical;
    const ci = canonical.indexOf('?');
    return (ci < 0 ? '#/' + page + '?' : canonical + '&') + local.slice(li + 1);
  }

  // Pure history decision for URL->state application and link routing:
  // same hash means "render only, never push" (no event loop, no dup
  // entries); anything else is one discrete push. Typing flows use
  // replaceState directly and do not go through this helper.
  function routeAction(currentHash, targetHash) {
    if (!targetHash || targetHash === currentHash) return 'none';
    return 'push';
  }

  return {
    PAGES: PAGES,
    routeKeyPages: routeKeyPages,
    SPECS: SPECS,
    LEGACY_REDIRECTS: LEGACY_REDIRECTS,
    LEGACY_NOTICE_RELEASES: LEGACY_NOTICE_RELEASES,
    legacyRedirect: legacyRedirect,
    recordLegacyHit: recordLegacyHit,
    parseHash: parseHash,
    buildHash: buildHash,
    parseScope: parseScope,
    encodeScope: encodeScope,
    encodePage: encodePage,
    routeAction: routeAction,
  };
});
