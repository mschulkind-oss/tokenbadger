/**
 * tokenbadger — Zero-Token Web UI Dashboard
 * Vanilla JavaScript (Zero build / Zero dependencies)
 */

(function () {
  'use strict';

  // State Management
  const state = {
    activeTab: 'tab-brief',
    isTabVisible: !document.hidden,
    idleDisconnected: false,
    // Sessions (R5): the drill's list and detail. The list is the canonical
    // scope plus the page-local sort/dir and the `at` instant the
    // peak-concurrency click writes; the detail is one session key in the
    // path tail (#/sessions/<key>), never a query key.
    sessionKey: '',
    sessionListData: null,
    sessionDetailData: null,
    sessionSort: 'cost',
    sessionDir: 'desc',
    sessionAt: '',
    projectsSort: 'cost',
    projectsDir: 'desc',
    projectsData: null,
    briefData: null,
    // Models (R3): the payload plus its three page-local selectors (grain,
    // sense, hide) and the two in-memory renderings (Abs/%, sort).
    modelsData: null,
    modelsGrain: '',
    modelsSense: 'shadow',
    modelsHide: [],
    modelsMode: 'pct',
    modelsSort: 'cost',
    modelsDir: 'desc',
    // Cache (R4): the payload envelope. The page has no page-local selector;
    // its state is the canonical scope.
    cacheData: null,
    // Coordination (R5): the two route envelopes, the table's own sort/dir,
    // and the in-memory expansion state (PA-R5-7: a lane expansion is not a
    // URL key, so a re-render can reopen what was open without one).
    coordinationRollups: null,
    coordinationRuns: null,
    coordinationSort: 'cost',
    coordinationDir: 'desc',
    coordinationExpanded: {},
  };

  // DOM Elements Mapping
  const elements = {
    tabs: document.querySelectorAll('.nav-tab'),
    panels: document.querySelectorAll('.tab-panel'),
    wsStatusBadge: document.getElementById('ws-status-badge'),
    wsStatusText: document.getElementById('ws-status-text'),
    lastRefreshedTime: document.getElementById('last-refreshed-time'),
    errorBanner: document.getElementById('error-banner'),
    pageTitle: document.getElementById('page-title'),
    // Panel 4: Sessions (R5) — the drill's list and detail render into
    // #sessions-body; there is no legacy overview container, role card or
    // repo drilldown left to wire.
  };

  // Utilities
  function formatNumber(num) {
    if (num === null || num === undefined) return '--';
    return Number(num).toLocaleString();
  }

  function formatCompactTokens(num) {
    if (num === null || num === undefined) return '--';
    const n = Number(num);
    if (Math.abs(n) >= 1e9) return (n / 1e9).toFixed(2) + 'B';
    if (Math.abs(n) >= 1e6) return (n / 1e6).toFixed(2) + 'M';
    if (Math.abs(n) >= 1e3) return (n / 1e3).toFixed(1) + 'k';
    return n.toLocaleString();
  }

  // Every dollar on a surviving surface is formatted by provenance.js
  // (formatBlendedUSD / formatUSD), which renders unknown for null; app.js
  // no longer carries a second formatter to drift from it.
  function escapeHTML(str) {
    if (!str) return '';
    return String(str)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  // R6 kept this identity table after deleting the plan selector: it mirrors
  // quota.DefaultPlans and is the one client map that resolves a legacy plan
  // id, so a payload naming muse/metamuse never renders a phantom second plan.
  const REGISTERED_PLANS = [
    { id: 'anthropic-claude', name: 'Anthropic Claude Subscription', vendor: 'anthropic', plan_type: 'pro' },
    { id: 'antigravity', name: 'Google Antigravity Quota', vendor: 'antigravity', plan_type: 'agy' },
    { id: 'deepseek', name: 'DeepSeek Prepaid Balance', vendor: 'deepseek', plan_type: 'prepaid' },
    { id: 'metamuse-coder', name: 'Meta Muse Coder Subscription', vendor: 'metamuse', plan_type: 'mimo-coder' },
    { id: 'openai-codex', name: 'OpenAI Codex Subscription', vendor: 'openai', plan_type: 'pro' },
    { id: 'openrouter', name: 'OpenRouter Pay-as-you-go Credit Floor', vendor: 'openrouter', plan_type: 'credits' },
  ];
  const PLAN_ID_ALIASES = { anthropic: 'anthropic-claude', metamuse: 'metamuse-coder', 'meta-muse': 'metamuse-coder', 'muse-code': 'metamuse-coder', muse: 'metamuse-coder' };

  function normalizePlanId(planId) {
    if (!planId) return '';
    const id = PLAN_ID_ALIASES[planId] || planId;
    return REGISTERED_PLANS.some(p => p.id === id) ? id : '';
  }

  // R6: five story surfaces plus the session drill. `sessions` is a route,
  // not a nav link (no data-nav), so it is in this table and not in the nav.
  const NAV_ROUTES = {
    brief: 'tab-brief', projects: 'tab-projects', models: 'tab-models',
    coordination: 'tab-coordination', cache: 'tab-cache',
    sessions: 'tab-sessions',
  };
  const NAV_TITLES = {
    brief: 'Brief', projects: 'Projects', models: 'Models',
    coordination: 'Coordination', cache: 'Cache', sessions: 'Sessions',
  };

  // URL state (ITEM 5): one coherent hash scheme (#/page?k=v) for the
  // pages owned here; Explore/Performance keep their own routers
  // (UrlState marks them legacy). Choice: hash-based history via
  // pushState/replaceState on the hash URL — consistent with the
  // existing #/slug links and plain-hash bookmarks (missing params
  // parse as defaults), with no server rewrite needed. Discrete
  // changes (select/tab/pill/button) push one entry; keystroke typing
  // (project search) debounces into replaceState so rapid typing
  // leaves one entry per query, not per keystroke. URL->state
  // application (applyPageState, popstate) never pushes: same-hash
  // routing is a render-only no-op via the xpLastHash guard below,
  // so Back/Forward restores filters without loops or reloads.
  let hashSuspended = false;
  let xpLastHash = '';

  // Scroll restoration (R5 §4.4): one saved position per hash. The browser's
  // own restoration is off because the views are re-rendered from the hash;
  // Back restores filters AND the position they were read at.
  const scrollStore = (function () {
    try { return window.localStorage || null; } catch (_) { return null; }
  })();
  let pendingScroll = null;
  if (typeof history !== 'undefined' && 'scrollRestoration' in history) history.scrollRestoration = 'manual';
  if (typeof ScrollRestore !== 'undefined') {
    // Both ways this page leaves a view save the position it was read at:
    // its own pushState/replaceState, and a plain in-page link (a session
    // row is an `a[href^="#/"]`, so the drill changes the hash without
    // either call). Without the link hook, Back from the detail found no
    // saved list position and restored nothing.
    ScrollRestore.wire({
      history: history,
      location: window.location,
      document: document,
      storage: scrollStore,
      scrollY: function () { return window.scrollY; },
    });
  }

  // applyPendingScroll restores the position a popstate saved, once the view
  // it belongs to has rendered (the session list and detail re-apply it after
  // their fetch lands). No saved entry restores nothing (never 0).
  function applyPendingScroll() {
    if (pendingScroll === null) return;
    const y = pendingScroll;
    pendingScroll = null;
    if (typeof requestAnimationFrame === 'function') {
      requestAnimationFrame(function () { window.scrollTo(0, y); });
    } else {
      window.scrollTo(0, y);
    }
  }

  function urlState() { return (typeof UrlState !== 'undefined') ? UrlState : null; }

  // Serialize the current controls+state for a tab into its hash.
  // Returns '' for Explore/Performance (their routers own the hash).
  function pageHashFor(tabId) {
    const U = urlState();
    if (!U) return '';
    switch (tabId) {
      case 'tab-brief': {
        // The Brief adds no page-local param: its state is the canonical scope.
        const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        return U.encodeScope('brief', scope);
      }
      case 'tab-cache': {
        // The Cache page adds no page-local param (PA-9): its state is the
        // canonical scope, and a band click writes the `tag` key.
        const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        return U.encodeScope('cache', scope);
      }
      case 'tab-sessions': {
        // The detail is a path tail, the list is the bare page; both carry
        // the canonical scope and the page-local sort/dir/at.
        const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        return U.encodePage(state.sessionKey ? 'sessions/' + state.sessionKey : 'sessions', scope, sessionLocalParams());
      }
      case 'tab-coordination': {
        // The Coordination page adds only its table ordering; range/tag/
        // project/model/provider are the canonical scope.
        const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        return U.encodePage('coordination', scope, coordinationLocalParams());
      }
      case 'tab-projects': return U.buildHash('projects', { sort: state.projectsSort || 'cost', dir: state.projectsDir || 'desc' });
      case 'tab-models': {
        // The Models hash carries both layers: the canonical scope plus the
        // page-local grain/sense/hide (PA-4). encodePage is the one
        // serializer that keeps them disjoint.
        const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        return U.encodePage('models', scope, modelsLocalParams());
      }
      default: return '';
    }
  }

  function pushPageHash(tabId) {
    if (hashSuspended) return;
    const U = urlState();
    const h = pageHashFor(tabId || state.activeTab);
    if (!U || !h) return;
    xpLastHash = h;
    if (U.routeAction(window.location.hash, h) === 'push') history.pushState(null, '', h);
  }

  function replacePageHash(tabId) {
    if (hashSuspended) return;
    const h = pageHashFor(tabId || state.activeTab);
    if (!h) return;
    xpLastHash = h;
    if (window.location.hash !== h) history.replaceState(null, '', h);
  }

  // applyPageState: URL -> state. Never touches history (hashSuspended
  // suppresses nested pushes). Unknown params have no branch here and are
  // ignored; a retired page's params never arrive (legacyRedirect dropped
  // what the target has no home for).
  function applyPageState(tabId, params) {
    const p = params || {};
    hashSuspended = true;
    try {
      if (tabId === 'tab-sessions') {
        if (p.sort) state.sessionSort = p.sort;
        if (p.dir === 'asc' || p.dir === 'desc') state.sessionDir = p.dir;
        state.sessionAt = p.at || '';
        // Legacy #/sessions?repo=X and ?q=X links (the Explore and Breakdown
        // drills) map onto the canonical `project` scope here and are then
        // dropped from the rebuilt hash: one grammar, no dead selector.
        const legacyProject = (p.repo || '').trim() || (p.q || '').trim();
        if (legacyProject) {
          const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
          if (scope.project.indexOf(legacyProject) < 0) {
            scope.project = [legacyProject];
            const rewritten = UrlState.encodePage('sessions', scope, sessionLocalParams());
            xpLastHash = rewritten;
            history.replaceState(null, '', rewritten);
          }
        }
      } else if (tabId === 'tab-projects') {
        if (p.sort) state.projectsSort = p.sort;
        if (p.dir === 'asc' || p.dir === 'desc') state.projectsDir = p.dir;
      } else if (tabId === 'tab-models') {
        state.modelsGrain = p.grain || '';
        state.modelsSense = p.sense === 'actual' ? 'actual' : 'shadow';
        state.modelsHide = (p.hide || '').split(',').map(function (h) { return h.trim(); }).filter(Boolean);
        state.modelsMode = p.mode === 'abs' ? 'abs' : 'pct';
      } else if (tabId === 'tab-coordination') {
        if (p.sort) state.coordinationSort = p.sort;
        if (p.dir === 'asc' || p.dir === 'desc') state.coordinationDir = p.dir;
      }
    } finally {
      hashSuspended = false;
    }
  }

  function setActiveNav(targetId, navKey) {
    elements.tabs.forEach(function (t) {
      const on = navKey
        ? t.getAttribute('data-nav') === navKey
        : (t.getAttribute('data-tab') === targetId && t.getAttribute('data-nav') !== 'cache');
      t.classList.toggle('active', on);
      if (on) {
        t.setAttribute('aria-current', 'page');
        if (elements.pageTitle) elements.pageTitle.textContent = NAV_TITLES[t.getAttribute('data-nav')] || '';
        if (t.scrollIntoView) { try { t.scrollIntoView({ block: 'nearest' }); } catch (_) {} }
      } else {
        t.removeAttribute('aria-current');
      }
    });
  }

  function showPanel(targetId) {
    elements.panels.forEach(p => p.classList.remove('active'));
    const panel = document.getElementById(targetId);
    if (panel) panel.classList.add('active');
    state.activeTab = targetId;
  }

  function activateTab(targetId, navKey) {
    setActiveNav(targetId, navKey);
    showPanel(targetId);
    sendSubscribe();
    if (targetId === 'tab-cache') {
      fetchCache();
    } else if (targetId === 'tab-projects') {
      fetchProjects();
    } else if (targetId === 'tab-brief') {
      applyBriefLastSeenDefault();
      fetchBrief();
    } else if (targetId === 'tab-models') {
      fetchModels();
    } else if (targetId === 'tab-coordination') {
      fetchCoordination();
    } else if (targetId === 'tab-sessions') {
      fetchSessionPage();
    }
  }

  // Navigation Tabs: each nav link names a live surface, so a click is one
  // pushState of that page's hash (never a reload).
  function initTabs() {
    elements.tabs.forEach(tab => {
      tab.addEventListener('click', (e) => {
        e.preventDefault();
        const targetId = tab.getAttribute('data-tab');
        const navKey = tab.getAttribute('data-nav');
        // Real link, but route in-page: pushState keeps back/forward
        // working without a reload or double activation. The pushed hash
        // carries the current filter params (deep-linkable); Back/Forward
        // restores them via popstate -> xpRouteFromHash.
        const U = urlState();
        const h = (U && pageHashFor(targetId)) || '#/' + navKey;
        if (!U || U.routeAction(window.location.hash, h) === 'push') {
          xpLastHash = h;
          if (window.location.hash !== h) history.pushState(null, '', h);
        }
        activateTab(targetId, navKey);
      });
    });

    if (!xpRouteFromHash()) {
      // No hash (or an unknown one): the Brief is the default landing surface.
      history.replaceState(null, '', '#/brief');
      xpRouteFromHash();
    }
    // Back/Forward: popstate fires for pushState hashes (hashchange
    // fires too); the xpLastHash guard in xpRouteFromHash collapses
    // the pair into a single render-only routing pass (never pushes).
    window.addEventListener('popstate', function () {
      if (typeof ScrollRestore !== 'undefined') {
        const y = ScrollRestore.take(window.location.hash, scrollStore);
        if (y !== null) pendingScroll = y;
      }
      xpRouteFromHash();
      applyPendingScroll();
    });
  }

  // WebSocket Real-time Delta Stream
  function initControls() {

    document.addEventListener('visibilitychange', () => {
      state.isTabVisible = !document.hidden;
      if (state.isTabVisible) {
        noteActivity();
        if (!state.ws || state.ws.readyState !== WebSocket.OPEN) {
          connectWebSocket();
        }
      }
    });

    ['mousemove', 'mousedown', 'keydown', 'scroll', 'wheel', 'touchstart'].forEach(function (t) {
      window.addEventListener(t, noteActivity, { passive: true });
    });
    setInterval(checkIdle, 60000);

    connectWebSocket();
  }

  function setWsBadge(status, text) {
    if (!elements.wsStatusBadge) return;
    if (status === 'live') {
      elements.wsStatusBadge.className = 'ws-status-badge';
      if (elements.wsStatusText) elements.wsStatusText.textContent = text || 'Live WS';
    } else {
      elements.wsStatusBadge.className = 'ws-status-badge disconnected';
      if (elements.wsStatusText) elements.wsStatusText.textContent = text || 'Connecting...';
    }
  }

  function connectWebSocket() {
    if (state.ws && (state.ws.readyState === WebSocket.OPEN || state.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }

    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = `${protocol}//${window.location.host}/api/v1/ws`;

    setWsBadge('connecting', 'Connecting...');
    try {
      state.ws = new WebSocket(wsUrl);
    } catch (err) {
      console.warn('WebSocket init error:', err);
      scheduleWsReconnect();
      return;
    }

    state.ws.onopen = () => {
      state.wsConnected = true;
      state.reconnectDelay = 1000;
      setWsBadge('live', 'Live WS');
      console.log('⚡ WebSocket real-time delta stream connected');
      sendSubscribe();
    };

    state.ws.onmessage = (event) => {
      try {
        const msg = JSON.parse(event.data);
        handleWebSocketMessage(msg);
      } catch (e) {
        console.warn('WS message parse error:', e);
      }
    };

    state.ws.onclose = () => {
      state.wsConnected = false;
      if (state.idleDisconnected) return;
      setWsBadge('disconnected', 'Reconnecting...');
      scheduleWsReconnect();
    };

    state.ws.onerror = (err) => {
      console.warn('WebSocket error:', err);
      try { state.ws.close(); } catch (_) {}
    };
  }

  // R6: the socket survives for dev live-reload and the snapshot stamp, but
  // no retired measurement section is streamed to a page that cannot render
  // it. The five surfaces fetch their own payload on activation.
  function buildSubscribe() {
    return { type: 'subscribe', sections: {} };
  }

  function sendSubscribe() {
    if (state.ws && state.ws.readyState === WebSocket.OPEN) {
      try { state.ws.send(JSON.stringify(buildSubscribe())); } catch (_) {}
    }
  }

  // Idle auto-disconnect: 30min without input closes the socket (the
  // server stops scanning for viewers with no connection) and shows a
  // notice; the next input reconnects. No button needed. The override
  // is a test hook so the mechanism is verifiable without waiting.
  const IDLE_LIMIT_MS = (typeof window.__idleLimitMsOverride === 'number' && window.__idleLimitMsOverride > 0)
    ? window.__idleLimitMsOverride : 30 * 60 * 1000;
  let lastActivityTs = Date.now();

  function noteActivity() {
    const now = Date.now();
    if (state.idleDisconnected) { resumeFromIdle(); return; }
    if (now - lastActivityTs > 5000) lastActivityTs = now;
  }

  function enterIdle() {
    state.idleDisconnected = true;
    try { if (state.ws) state.ws.close(); } catch (_) {}
    clearTimeout(state.reconnectTimer);
    state.wsConnected = false;
    setWsBadge('disconnected', 'Idle — paused');
    if (elements.wsStatusBadge) elements.wsStatusBadge.title = 'Disconnected after 30 minutes without input. Move the mouse or press any key to resume.';
    if (elements.errorBanner) {
      elements.errorBanner.textContent = 'Live updates paused after 30 minutes without input. Move the mouse or press any key to resume — no reload needed.';
      elements.errorBanner.style.display = '';
      elements.errorBanner.classList.remove('alert-danger');
      elements.errorBanner.classList.add('alert-info');
    }
  }

  function resumeFromIdle() {
    state.idleDisconnected = false;
    lastActivityTs = Date.now();
    if (elements.errorBanner) {
      elements.errorBanner.style.display = 'none';
      elements.errorBanner.classList.remove('alert-info');
      elements.errorBanner.classList.add('alert-danger');
    }
    if (elements.wsStatusBadge) elements.wsStatusBadge.title = 'Real-time WebSocket delta streaming';
    setWsBadge('connecting', 'Connecting...');
    connectWebSocket();
  }

  function checkIdle() {
    if (state.idleDisconnected) return;
    if (Date.now() - lastActivityTs > IDLE_LIMIT_MS) enterIdle();
  }

  function scheduleWsReconnect() {
    clearTimeout(state.reconnectTimer);
    state.reconnectTimer = setTimeout(() => {
      if (!state.reconnectDelay) state.reconnectDelay = 1000;
      state.reconnectDelay = Math.min(30000, state.reconnectDelay * 1.5);
      connectWebSocket();
    }, state.reconnectDelay || 1000);
  }

  function handleWebSocketMessage(msg) {
    if (!msg) return;
    if (msg.type === 'dev_reload') {
      location.reload(); return;
    }
    // Fresh evidence landed (background snapshot refresh): re-run the visible
    // surface's own fetch. R6 subscribes to no retired measurement section,
    // so a snapshot or delta only stamps the header's Snapshot time.
    if (msg.type === 'explore_updated') {
      if (!document.hidden) activateTab(state.activeTab);
      return;
    }
    if (msg.type === 'snapshot' || msg.type === 'rollup_delta') {
      updateLastRefreshed();
    }
    if (msg.type === 'ping') {
      if (state.ws && state.ws.readyState === WebSocket.OPEN) {
        state.ws.send(JSON.stringify({ type: 'pong' }));
      }
    }
  }

  function updateLastRefreshed() {
    const now = new Date();
    const str = now.toTimeString().split(' ')[0];
    if (elements.lastRefreshedTime) {
      elements.lastRefreshedTime.textContent = str;
    }
  }

  // API Fetchers
  async function fetchJSON(url) {
    const res = await fetch(url, {
      headers: { 'Accept': 'application/json' },
      cache: 'no-store',
    });
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}: ${res.statusText}`);
    }
    return await res.json();
  }

  // R6: the retired measurement panels owned the only whole-page fetchers.
  // Each surviving surface fetches its own payload on activation (and on a
  // hash change), so load only proves the server answers and stamps the
  // snapshot time.
  async function fetchAll() {
    try {
      await fetchJSON('/api/v1/brief' + projectsScopeQuery());
      if (elements.errorBanner) elements.errorBanner.style.display = 'none';
      updateLastRefreshed();
    } catch (err) {
      console.error('Fetch all failed:', err);
      if (elements.errorBanner) {
        elements.errorBanner.textContent = 'Server connection error: ' + err.message;
        elements.errorBanner.style.display = 'block';
      }
    }
  }

  // Every number comes from /api/v1/sessions (the list) and
  // /api/v1/sessions/<key> (the detail); session.js formats them and nothing
  // here sums, prices or re-ranks. The list is the middle step every
  // outlier's scope-only link lands on; a list row adds the key and lands on
  // the detail, and both hops are one pushState of one hash.

  function sessionLocalParams() {
    return { sort: state.sessionSort || 'cost', dir: state.sessionDir || 'desc', at: state.sessionAt || '' };
  }

  function fetchSessionPage() {
    return state.sessionKey ? fetchSessionDetail() : fetchSessionList();
  }

  async function fetchSessionList() {
    const body = document.getElementById('sessions-body');
    if (body && !state.sessionListData) {
      body.innerHTML = '<section class="session-card"><h3 class="session-card-title">Sessions</h3><p class="session-skeleton">Loading sessions…</p></section>';
    }
    try {
      const query = projectsScopeQuery();
      const at = state.sessionAt ? (query ? '&' : '?') + 'at=' + encodeURIComponent(state.sessionAt) : '';
      const env = await fetchJSON('/api/v1/sessions' + query + at);
      state.sessionListData = env;
      renderSessionList(env);
    } catch (err) {
      if (body) body.innerHTML = '<p class="session-error">Sessions failed: ' + escapeHTML(err.message) + '</p>';
    }
  }

  async function fetchSessionDetail() {
    const body = document.getElementById('sessions-body');
    if (body && !state.sessionDetailData) {
      body.innerHTML = '<section class="session-card"><h3 class="session-card-title">Session</h3><p class="session-skeleton">Loading session…</p></section>';
    }
    try {
      const env = await fetchJSON('/api/v1/sessions/' + encodeURIComponent(state.sessionKey) + projectsScopeQuery());
      state.sessionDetailData = env;
      renderSessionDetail(env);
    } catch (err) {
      if (body) {
        body.innerHTML = '<p class="session-error">Session ' + escapeHTML(state.sessionKey) + ' failed: ' + escapeHTML(err.message) + '</p>';
      }
    }
  }

  function renderSessionList(env) {
    const fresh = document.getElementById('sessions-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(env || {}, document, new Date()));
    }
    const body = document.getElementById('sessions-body');
    if (!body) return;
    SessionView.renderList(body, (env && env.data) || {}, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      UrlState: UrlState,
      scope: currentScope(),
      sort: state.sessionSort,
      dir: state.sessionDir,
      onSort: sortSessionList,
    });
    const chip = body.querySelector('[data-session-at]');
    if (chip) {
      const clear = chip.querySelector('.session-at-clear');
      if (clear) {
        clear.addEventListener('click', function () {
          state.sessionAt = '';
          replacePageHash('tab-sessions');
          fetchSessionList();
        });
      }
    }
    applyPendingScroll();
  }

  // sortSessionList orders rows already in hand: page-local state, so it
  // rewrites the hash and re-renders without a refetch.
  function sortSessionList(col) {
    if (!col) return;
    if (state.sessionSort === col) {
      state.sessionDir = state.sessionDir === 'desc' ? 'asc' : 'desc';
    } else {
      state.sessionSort = col;
      state.sessionDir = col === 'project' || col === 'started' || col === 'session' ? 'asc' : 'desc';
    }
    replacePageHash('tab-sessions');
    if (state.sessionListData) renderSessionList(state.sessionListData);
  }

  function renderSessionDetail(env) {
    const fresh = document.getElementById('sessions-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(env || {}, document, new Date()));
    }
    const body = document.getElementById('sessions-body');
    if (!body) return;
    SessionView.renderDetail(body, (env && env.data) || {}, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      Provenance: Provenance,
      UrlState: UrlState,
      scope: currentScope(),
      envelope: env,
      onBack: sessionBack,
    });
    applyPendingScroll();
  }

  // sessionBack is the on-page Back: the history entry when there is one,
  // else the list with the current scope.
  function sessionBack() {
    if (window.history && window.history.length > 1) {
      window.history.back();
      return;
    }
    window.location.hash = SessionView.listHref(currentScope(), UrlState);
  }

  // R6: the one seam every hash arrival reaches (load, hashchange, popstate,
  // nav click). A retired hash is rewritten before either router reads it, so
  // the redirect is permanent while its notice expires (PA-R6-1).
  function legacyRedirectFor(hash) {
    const U = urlState();
    if (!U || !U.legacyRedirect) return null;
    const r = U.legacyRedirect(hash);
    if (!r) return null;
    U.recordLegacyHit(r.from);
    if (window.location.hash !== r.hash) history.replaceState(null, '', r.hash);
    const notice = document.getElementById('global-notice');
    if (notice) notice.textContent = r.notice || '';
    return r;
  }

  // Hash router: one pass over the live routes. legacyRedirectFor() has
  // already rewritten a retired hash, so only PAGES (and the session key
  // tail) can reach the route table. Called on load, on hashchange (back
  // button), on popstate and after every in-page hash write.
  function xpRouteFromHash() {
    legacyRedirectFor(window.location.hash);
    const h = window.location.hash || '';
    if (h.indexOf('#/') === 0) {
      const slug = h.slice(2).split('?')[0].split('/')[0];
      if (!NAV_ROUTES[slug]) return false;
      if (h === xpLastHash && state.activeTab === NAV_ROUTES[slug]) return true;
      xpLastHash = h;
      const U = urlState();
      if (U) {
        const parsed = U.parseHash(h);
        state.sessionKey = parsed.key || '';
        if (parsed.page) applyPageState(NAV_ROUTES[slug], parsed.params);
      }
      activateTab(NAV_ROUTES[slug], slug);
      return true;
    }
    // A plain #tab-<id> bookmark routes to that panel: the nav links are
    // real links now, so this is the only caller of the bare-id form.
    if (h.charAt(0) === '#' && h.length > 1) {
      const id = h.substring(1);
      const tab = document.querySelector('.nav-tab[data-tab="' + id + '"]');
      if (tab) {
        activateTab(id);
        return true;
      }
    }
    return false;
  }

  function initGlobalScope() {
    const box = document.getElementById('global-scope');
    if (!box) return;
    const tagInput = document.getElementById('global-tag');
    const notice = document.getElementById('global-notice');
    const current = function () {
      const parsed = UrlState.parseScope(window.location.hash);
      return parsed.ok ? parsed.scope : null;
    };
    const apply = function (scope) {
      const page = (window.location.hash.replace(/^#\//, '').split('?')[0] || 'brief');
      const hash = scopeHashFor(page, scope);
      if (UrlState.routeAction(window.location.hash, hash) === 'push') window.location.hash = hash;
      syncProjectChrome();
    };
    Array.prototype.forEach.call(box.querySelectorAll('[data-scope-range]'), function (btn) {
      btn.addEventListener('click', function () {
        const name = btn.getAttribute('data-scope-range');
        const scope = current() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        if (name === 'last-seen') {
          const resolved = LastSeen.resolveLastSeen(
            (function () { try { return window.localStorage.getItem(LastSeen.KEY); } catch (_) { return null; } })(),
            new Date());
          if (notice) notice.textContent = resolved.notice || '';
          scope.range = 'custom';
          scope.since = resolved.since.toISOString().replace(/\.000Z$/, 'Z');
          scope.as_of = resolved.asOf.toISOString().replace(/\.000Z$/, 'Z');
        } else if (name === 'custom') {
          scope.range = 'custom';
        } else {
          scope.range = name;
          scope.since = '';
        }
        apply(scope);
      });
    });
    if (tagInput) {
      tagInput.addEventListener('change', function () {
        const scope = current() || { range: '24h', project: [], model: [], provider: [], tag: [] };
        scope.tag = tagInput.value.split(',').map(function (t) { return t.trim(); }).filter(Boolean);
        apply(scope);
      });
      const parsed = current();
      if (parsed && parsed.tag) tagInput.value = parsed.tag.join(',');
    }
  }


  // ---- Projects (R1): the canonical ranking table and share bar ----
  // Every number here comes from /api/v1/projects/summary; the page sorts
  // and formats rows already in hand and never prices anything.

  // projectsScopeQuery carries the global scope the URL already names onto
  // the Projects request (one grammar; no page-local filter state).
  // overrides replaces named Scope fields; a drill table pins `project` to
  // the row it opened while keeping the window the page is showing.
  function projectsScopeQuery(overrides) {
    const parsed = UrlState.parseScope(window.location.hash);
    if (!parsed.ok) return '';
    const s = Object.assign({}, parsed.scope, overrides || {});
    const q = new URLSearchParams();
    if (s.range && s.range !== '24h') q.set('range', s.range);
    if (s.since) q.set('since', s.since);
    if (s.as_of) q.set('as_of', s.as_of);
    if (s.project && s.project.length) q.set('project', s.project.join(','));
    if (s.model && s.model.length) q.set('model', s.model.join(','));
    if (s.provider && s.provider.length) q.set('provider', s.provider.join(','));
    if (s.tag && s.tag.length) q.set('tag', s.tag.join(','));
    const str = q.toString();
    return str ? '?' + str : '';
  }

  function projectsTokenCell(row) {
    const part = function (v) { return v === null || v === undefined ? 'unknown' : formatCompactTokens(v); };
    return part(row.tokens_in) + ' <span class="muted">/ ' + part(row.tokens_uncached) + ' / ' + part(row.tokens_out) + '</span>';
  }

  async function fetchProjects() {
    const body = document.getElementById('projects-table-body');
    if (body && !state.projectsData) body.innerHTML = '<tr><td colspan="7" class="text-center">Loading projects…</td></tr>';
    try {
      const env = await fetchJSON('/api/v1/projects/summary' + projectsScopeQuery());
      state.projectsData = env;
      renderProjects(env);
    } catch (err) {
      if (body) body.innerHTML = '<tr><td colspan="7" class="text-center">Projects failed: ' + escapeHTML(err.message) + '</td></tr>';
    }
  }

  function renderProjects(env) {
    const data = env.data || {};
    const now = new Date();
    const fresh = document.getElementById('projects-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(env, document, now));
    }
    const prov = document.getElementById('projects-provenance');
    if (prov) {
      prov.textContent = '';
      prov.appendChild(Provenance.line(env, data, document, now));
    }

    const bar = document.getElementById('projects-share');
    if (bar) {
      bar.innerHTML = '';
      const seg = ProjectsTable.shareSegments(data.rows || [], ProjectsTable.SHARE_TOP_N);
      if (seg.segments.length) {
        const track = document.createElement('div');
        track.className = 'projects-share-track';
        seg.segments.forEach(function (s) {
          const d = document.createElement('div');
          d.className = 'projects-share-seg';
          d.style.width = s.pct.toFixed(3) + '%';
          d.title = s.key + ' · ' + s.pct.toFixed(1) + '% · ' + ProjectsTable.formatCost(s.blended);
          d.textContent = s.key;
          track.appendChild(d);
        });
        bar.appendChild(track);
      }
      if (seg.unknown.length) {
        const u = document.createElement('div');
        u.className = 'projects-share-unknown';
        u.textContent = 'cost unknown — sized by tokens, separate scale: ' + seg.unknown.map(function (x) {
          return x.key + ' ' + (x.tokens === null ? 'unknown' : formatCompactTokens(x.tokens));
        }).join(', ');
        bar.appendChild(u);
      }
    }

    const tbody = document.getElementById('projects-table-body');
    if (!tbody) return;
    const rows = ProjectsTable.sortRows(data.rows || [], state.projectsSort, state.projectsDir);
    if (!rows.length) {
      tbody.innerHTML = '<tr><td colspan="7" class="text-center">No project activity in window.</td></tr>';
      return;
    }
    tbody.innerHTML = '';
    rows.forEach(function (row) {
      const tr = document.createElement('tr');
      tr.className = 'project-row';
      tr.setAttribute('data-repo', row.repo);
      tr.tabIndex = 0;
      const add = function (html, cls) {
        const td = document.createElement('td');
        td.innerHTML = html;
        if (cls) td.className = cls;
        tr.appendChild(td);
        return td;
      };
      add('<strong>' + escapeHTML(row.repo) + '</strong>');
      const costTd = add(ProjectsTable.formatCost(row.blended_cost), 'project-cost');
      if (row.blended_cost === null || row.blended_cost === undefined) {
        costTd.classList.add('project-cost-unknown');
      } else {
        costTd.title = Provenance.hoverLine(row.explain && row.explain.components
          ? row.explain.components
          : { blended_usd: row.blended_cost, actual_usd: row.actual_cost, shadow_usd: row.shadow_cost });
        Provenance.bindExplain(costTd, { explain: row.explain }, document);
      }
      add(projectsTokenCell(row));
      add(formatNumber(row.sessions) + (row.rows_without_session ? ' <span class="muted">(' + row.rows_without_session + ' no session)</span>' : ''));
      add(row.share_pct === null || row.share_pct === undefined ? 'unknown' : row.share_pct.toFixed(1) + '%');
      add(row.delta_pct === null || row.delta_pct === undefined ? 'unknown' : (row.delta_pct >= 0 ? '+' : '') + row.delta_pct.toFixed(1) + '%');
      add(row.dominant_model ? escapeHTML(row.dominant_model) : 'unknown');
      const activate = function () {
        const cur = (currentScope() && currentScope().project) || [];
        setProjectScope(ProjectsTable.scopeAfterRowClick(cur, row.repo));
      };
      tr.addEventListener('click', activate);
      tr.addEventListener('keydown', function (ev) {
        if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); activate(); }
      });
      tbody.appendChild(tr);
    });
  }

  // ---- Brief (R2): the default landing surface ----
  // The Brief's surface default is since-last-seen; every other surface keeps
  // the global 24h. The 8h floor is LastSeen.resolveLastSeen's, and the
  // resolved concrete bounds are what the URL carries (never the token).
  function applyBriefLastSeenDefault() {
    const h = window.location.hash || '';
    if (h.indexOf('#/brief') !== 0) return;
    if (/[?&]range=/.test(h) || /[?&]since=/.test(h) || /[?&]as_of=/.test(h)) return;
    let stored = null;
    try { stored = window.localStorage.getItem(LastSeen.KEY); } catch (_) { stored = null; }
    const resolved = LastSeen.resolveLastSeen(stored, new Date());
    const iso = function (d) { return d.toISOString().replace(/\.000Z$/, 'Z'); };
    const cur = currentScope();
    const scope = cur || { range: '24h', project: [], model: [], provider: [], tag: [] };
    scope.range = 'custom';
    scope.since = iso(resolved.since);
    scope.as_of = iso(resolved.asOf);
    const notice = document.getElementById('global-notice');
    if (notice) notice.textContent = resolved.notice || '';
    history.replaceState(null, '', UrlState.encodeScope('brief', scope));
  }

  // Every number comes from /api/v1/brief; the renderers in brief.js format
  // payload fields and order rows the derivation already ranked.

  async function fetchBrief() {
    const body = document.getElementById('brief-body');
    if (body && !state.briefData) {
      body.innerHTML = '<section class="brief-card"><h3 class="brief-card-title">Window</h3><p class="brief-skeleton">Loading…</p></section>';
    }
    try {
      const env = await fetchJSON('/api/v1/brief' + projectsScopeQuery());
      state.briefData = env;
      renderBrief(env);
    } catch (err) {
      if (body) body.innerHTML = '<p class="brief-error">Brief failed: ' + escapeHTML(err.message) + '</p>';
    }
  }

  function renderBrief(env) {
    const fresh = document.getElementById('brief-freshness');
    if (fresh) {
      fresh.textContent = '';
      const strip = BriefView.renderFreshness(document, env, Provenance, new Date());
      if (strip) fresh.appendChild(strip);
    }
    const body = document.getElementById('brief-body');
    if (!body) return;
    BriefView.render(body, env.data || {}, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      UrlState: UrlState,
      Provenance: Provenance,
      scope: currentScope(),
      envelope: env,
    });
  }

  // ---- Models (R3): one payload, five renderings ----
  // Every number comes from /api/v1/models; models.js formats payload fields
  // and never prices. The page-local selectors (grain, sense, hide) are
  // url_state params, never canonical scope keys (PA-4).

  function modelsLocalParams() {
    return {
      grain: state.modelsGrain || '',
      sense: state.modelsSense || 'shadow',
      hide: (state.modelsHide || []).join(','),
      mode: state.modelsMode || 'pct',
    };
  }

  // scopeHashFor writes the canonical scope onto the page the hash names,
  // keeping the Models page's own params (encodeScope alone would drop them).
  function scopeHashFor(page, scope) {
    const U = urlState();
    if (!U) return '#/' + page;
    if (page === 'models') return U.encodePage('models', scope, modelsLocalParams());
    if (page === 'coordination') return U.encodePage('coordination', scope, coordinationLocalParams());
    return U.encodeScope(page, scope);
  }

  // modelsQuery carries the global scope (projectsScopeQuery is the one
  // scope->query writer) plus the page's grain and sense.
  function modelsQuery() {
    const base = projectsScopeQuery().replace(/^\?/, '');
    const q = new URLSearchParams(base);
    if (state.modelsGrain) q.set('grain', state.modelsGrain);
    if (state.modelsSense === 'actual') q.set('sense', 'actual');
    const str = q.toString();
    return str ? '?' + str : '';
  }

  async function fetchModels() {
    const body = document.getElementById('models-body');
    if (body && !state.modelsData) {
      body.innerHTML = '<section class="models-card"><h3 class="models-card-title">Mix trend</h3><p class="models-skeleton">Loading models…</p></section>';
    }
    try {
      const env = await fetchJSON('/api/v1/models' + modelsQuery());
      state.modelsData = env;
      renderModels(env);
    } catch (err) {
      if (body) body.innerHTML = '<p class="models-error">Models failed: ' + escapeHTML(err.message) + '</p>';
    }
  }

  // syncModelsControls shows the requested grain and the resolved one: the
  // default option names the grain the payload actually used, so "default"
  // is never a hidden choice.
  function syncModelsControls(data) {
    const grain = document.getElementById('models-grain');
    const resolved = (data && data.ledger && data.ledger.length && data.ledger[0].speed && data.ledger[0].speed.grain) || '';
    if (grain) {
      const def = grain.querySelector('option[value=""]');
      if (def) def.textContent = 'most-populated (default)' + (resolved ? ' — ' + resolved : '');
      grain.value = state.modelsGrain || '';
    }
    const sense = document.getElementById('models-sense');
    if (sense) sense.value = state.modelsSense || 'shadow';
    document.querySelectorAll('[data-models-mode]').forEach(function (btn) {
      const on = btn.getAttribute('data-models-mode') === state.modelsMode;
      btn.classList.toggle('active', on);
      btn.setAttribute('aria-pressed', on ? 'true' : 'false');
    });
  }

  function renderModels(env) {
    const data = env.data || {};
    const fresh = document.getElementById('models-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(env, document, new Date()));
    }
    syncModelsControls(data);
    const body = document.getElementById('models-body');
    if (!body) return;
    ModelsView.render(body, data, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      Provenance: Provenance,
      UrlState: UrlState,
      scope: currentScope(),
      envelope: env,
      mode: state.modelsMode,
      hidden: state.modelsHide,
      sort: state.modelsSort,
      dir: state.modelsDir,
      onToggle: toggleModelSeries,
      onSort: sortModelLedger,
      onProvider: function (provider) { setModelScope('provider', [provider]); },
      onTag: function (tag) { setModelScope('tag', [tag]); },
    });
  }

  // The legend toggle is a rendering of the payload already in hand: no
  // refetch, one URL write (hide is a page-local param).
  function toggleModelSeries(family) {
    const hidden = state.modelsHide.slice();
    const at = hidden.indexOf(family);
    if (at >= 0) hidden.splice(at, 1);
    else hidden.push(family);
    state.modelsHide = hidden;
    replacePageHash('tab-models');
    if (state.modelsData) renderModels(state.modelsData);
  }

  function sortModelLedger(col) {
    if (state.modelsSort === col) {
      state.modelsDir = state.modelsDir === 'desc' ? 'asc' : 'desc';
    } else {
      state.modelsSort = col;
      state.modelsDir = col === 'model' ? 'asc' : 'desc';
    }
    replacePageHash('tab-models');
    if (state.modelsData) renderModels(state.modelsData);
  }

  // setScopeField writes one canonical scope field onto the page the hash
  // names (a provider click, a tag band click) and refetches that page. The
  // page's own params ride along through scopeHashFor.
  function setScopeField(page, field, values, refetch) {
    const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
    scope[field] = values;
    const hash = scopeHashFor(page, scope);
    if (UrlState.routeAction(window.location.hash, hash) === 'push') window.location.hash = hash;
    if (field === 'tag') {
      const input = document.getElementById('global-tag');
      if (input) input.value = (values || []).join(',');
    }
    syncProjectChrome();
    if (refetch) refetch();
  }

  function setModelScope(field, values) {
    setScopeField('models', field, values, fetchModels);
  }

  function initModels() {
    const grain = document.getElementById('models-grain');
    if (grain) {
      grain.addEventListener('change', function () {
        state.modelsGrain = grain.value || '';
        pushPageHash('tab-models');
        fetchModels();
      });
    }
    const sense = document.getElementById('models-sense');
    if (sense) {
      sense.addEventListener('change', function () {
        state.modelsSense = sense.value === 'actual' ? 'actual' : 'shadow';
        pushPageHash('tab-models');
        fetchModels();
      });
    }
    // Abs/% is a rendering of the same payload: no fetch, but it is a
    // page-local URL key (P2-4), so a shared link keeps the view.
    document.querySelectorAll('[data-models-mode]').forEach(function (btn) {
      btn.addEventListener('click', function () {
        state.modelsMode = btn.getAttribute('data-models-mode') === 'abs' ? 'abs' : 'pct';
        pushPageHash('tab-models');
        syncModelsControls((state.modelsData && state.modelsData.data) || {});
        if (state.modelsData) renderModels(state.modelsData);
      });
    });
  }

  // ---- Cache (R4): one payload, four renderings ----
  // Every number comes from /api/v1/cache; cache.js formats payload fields and
  // never divides two of them. The page has no page-local param: a band click
  // writes the canonical `tag` scope (PA-9).

  async function fetchCache() {
    const body = document.getElementById('cache-body');
    if (body && !state.cacheData) {
      body.innerHTML = '<section class="cache-card"><h3 class="cache-card-title">Hit-rate trend</h3><p class="cache-skeleton">Loading cache…</p></section>';
    }
    try {
      const env = await fetchJSON('/api/v1/cache' + projectsScopeQuery());
      state.cacheData = env;
      renderCache(env);
    } catch (err) {
      if (body) body.innerHTML = '<p class="cache-error">Cache failed: ' + escapeHTML(err.message) + '</p>';
    }
  }

  function renderCache(env) {
    const data = env.data || {};
    const fresh = document.getElementById('cache-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(env, document, new Date()));
    }
    const body = document.getElementById('cache-body');
    if (!body) return;
    CacheView.render(body, data, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      Provenance: Provenance,
      UrlState: UrlState,
      scope: currentScope(),
      envelope: env,
      onTag: setCacheTagScope,
    });
  }

  // A band click scopes the panel to that one tag: the canonical scope write
  // plus a refetch, so every number on the page recomputes from in-tag rows.
  function setCacheTagScope(slug) {
    setScopeField('cache', 'tag', [slug], fetchCache);
  }

  // ---- Coordination (R5): one derivation, two route slices ----
  // Every number on the page comes from /api/v1/coordination/{rollups,runs};
  // the lanes route is fetched only when a row expands, and it slices the
  // same payload the other two routes do. Nothing here computes a rate, a
  // share or a dollar.

  function coordinationLocalParams() {
    return { sort: state.coordinationSort || 'cost', dir: state.coordinationDir || 'desc' };
  }

  async function fetchCoordination() {
    const body = document.getElementById('coordination-body');
    if (body && !state.coordinationRuns) {
      body.innerHTML = '<section class="coord-card"><h3 class="coord-card-title">Coordination</h3><p class="coord-skeleton">Loading coordination…</p></section>';
    }
    try {
      const query = projectsScopeQuery();
      const both = await Promise.all([
        fetchJSON('/api/v1/coordination/rollups' + query),
        fetchJSON('/api/v1/coordination/runs' + query),
      ]);
      state.coordinationRollups = both[0];
      state.coordinationRuns = both[1];
      renderCoordination();
    } catch (err) {
      if (body) body.innerHTML = '<p class="coord-error">Coordination failed: ' + escapeHTML(err.message) + '</p>';
    }
  }

  function renderCoordination() {
    const rollups = state.coordinationRollups;
    const runs = state.coordinationRuns;
    const fresh = document.getElementById('coordination-freshness');
    if (fresh) {
      fresh.textContent = '';
      fresh.appendChild(Provenance.freshness(runs || rollups || {}, document, new Date()));
    }
    const body = document.getElementById('coordination-body');
    if (!body || !rollups || !runs) return;
    CoordinationView.render(body, { rollups: rollups.data || {}, runs: runs.data || {} }, {
      document: document,
      formatCost: ProjectsTable.formatCost,
      Provenance: Provenance,
      UrlState: UrlState,
      scope: currentScope(),
      envelope: runs,
      sort: state.coordinationSort,
      dir: state.coordinationDir,
      onSort: sortCoordination,
    });
    bindCoordinationRows();
    // Reopen what was open before this render: expansion is in-memory state
    // (PA-R5-7), so a sort or a scope change must not silently close it.
    const tbody = document.querySelector('[data-coord-run-body]');
    if (tbody) {
      Object.keys(state.coordinationExpanded).forEach(function (runKey) {
        const lanes = state.coordinationExpanded[runKey];
        CoordinationView.expandRow(document, tbody, runKey, (lanes && lanes.data) || {}, {
          formatCost: ProjectsTable.formatCost,
        });
      });
    }
  }

  // sortCoordination is a rendering of the payload already in hand: the
  // ordering is page-local state, so it rewrites the hash and re-renders.
  function sortCoordination(col) {
    if (!col) return;
    if (state.coordinationSort === col) {
      state.coordinationDir = state.coordinationDir === 'desc' ? 'asc' : 'desc';
    } else {
      state.coordinationSort = col;
      state.coordinationDir = col === 'run' || col === 'project' ? 'asc' : 'desc';
    }
    replacePageHash('tab-coordination');
    renderCoordination();
  }

  // bindCoordinationRows wires the two clicks the page owns: a share row
  // writes the canonical project scope (the R1 row-click rule) and a run row
  // expands in place to its lanes.
  function bindCoordinationRows() {
    document.querySelectorAll('[data-coord-project]').forEach(function (tr) {
      tr.addEventListener('click', function () {
        const project = tr.getAttribute('data-coord-project');
        if (!project) return;
        setScopeField('coordination', 'project', [project], fetchCoordination);
      });
    });
    document.querySelectorAll('[data-coord-run]').forEach(function (tr) {
      tr.addEventListener('click', function () { toggleCoordinationRun(tr.getAttribute('data-coord-run')); });
    });
  }

  // toggleCoordinationRun opens or closes one run's lane rows in place. The
  // lanes come from the lanes route for that run; an already-expanded run is
  // removed from the table, and the open state is remembered so a re-render
  // (a sort, a scope change) reopens exactly what was open.
  async function toggleCoordinationRun(runKey) {
    const tbody = document.querySelector('[data-coord-run-body]');
    if (!tbody || !runKey) return;
    if (CoordinationView.findLanesRow(tbody, runKey)) {
      CoordinationView.collapseRow(tbody, runKey);
      delete state.coordinationExpanded[runKey];
      return;
    }
    let lanes = state.coordinationExpanded[runKey];
    if (!lanes) {
      try {
        lanes = await fetchJSON('/api/v1/coordination/runs/' + encodeURIComponent(runKey) + '/lanes' + projectsScopeQuery());
      } catch (err) {
        const row = document.querySelector('[data-coord-run="' + runKey + '"]');
        if (row) row.appendChild(Object.assign(document.createElement('span'), {
          className: 'coord-error', textContent: ' lanes failed: ' + err.message,
        }));
        return;
      }
      state.coordinationExpanded[runKey] = lanes;
    }
    CoordinationView.expandRow(document, tbody, runKey, lanes.data || {}, {
      formatCost: ProjectsTable.formatCost,
    });
  }

  // currentScope is the one global scope the URL carries (null when the
  // hash names no dashboard page).
  function currentScope() {
    const parsed = UrlState.parseScope(window.location.hash);
    return parsed.ok ? parsed.scope : null;
  }

  // setProjectScope writes the project list into the global scope, keeping
  // every other canonical param and the page the hash names. A hash that
  // names no page ('' or a bare '#') falls back to Projects, the surface that
  // owns the project scope: a retired slug here would redirect on the next
  // routing pass and count a legacy hit that no reader asked for.
  function setProjectScope(projects) {
    const scope = currentScope() || { range: '24h', project: [], model: [], provider: [], tag: [] };
    scope.project = projects || [];
    const named = window.location.hash.replace(/^#\//, '').split('?')[0];
    const page = (named && named !== '#') ? named : 'projects';
    const hash = scopeHashFor(page, scope);
    if (UrlState.routeAction(window.location.hash, hash) === 'push') window.location.hash = hash;
    syncProjectChrome();
    if (state.activeTab === 'tab-projects') fetchProjects();
    if (state.activeTab === 'tab-brief') fetchBrief();
  }

  // syncProjectChrome renders the project chip on every page and points the
  // canonical-total links at Projects carrying the current scope.
  function syncProjectChrome() {
    const scope = currentScope();
    const projects = (scope && scope.project) || [];
    const chip = document.getElementById('global-project-chip');
    const label = document.getElementById('global-project-chip-label');
    if (chip && label) {
      chip.hidden = projects.length === 0;
      label.textContent = projects.join(', ');
    }
    document.querySelectorAll('[data-canonical-link]').forEach(function (a) {
      const s = scope || { range: '24h', project: [], model: [], provider: [], tag: [] };
      a.href = UrlState.encodeScope('projects', s);
    });
  }

  function initProjects() {
    const clear = document.getElementById('global-project-chip-clear');
    if (clear) clear.addEventListener('click', function () { setProjectScope([]); });
    document.querySelectorAll('[data-psort]').forEach(function (th) {
      th.addEventListener('click', function () {
        const col = th.getAttribute('data-psort');
        if (state.projectsSort === col) state.projectsDir = state.projectsDir === 'desc' ? 'asc' : 'desc';
        else { state.projectsSort = col; state.projectsDir = col === 'repo' || col === 'model' ? 'asc' : 'desc'; }
        document.querySelectorAll('[data-psort]').forEach(function (h) {
          const text = h.textContent.replace(/[ \u25b4\u25be]/g, '');
          h.textContent = h === th ? text + ' ' + (state.projectsDir === 'asc' ? '\u25b4' : '\u25be') : text;
        });
        if (state.projectsData) renderProjects(state.projectsData);
        replacePageHash('tab-projects');
      });
    });
  }

  // Initialization
  document.addEventListener('DOMContentLoaded', () => {
    initGlobalScope();
    syncProjectChrome();
    window.addEventListener('hashchange', syncProjectChrome);
    initTabs();
    initProjects();
    initModels();
    initControls();
    fetchAll();
  });
})();
