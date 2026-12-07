// Brief surface renderers (R2). Every number comes from GET /api/v1/brief:
// this file formats payload fields, orders rows the derivation already
// ranked, and never prices, derives or re-ranks a cost. Money is formatted
// by ProjectsTable.formatCost (the one money formatter), provenance by
// Provenance.line/freshness (the R0 component).
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in the node suites), so the shipped source is the tested
// source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.BriefView = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  // Type rank, mirroring the derivation's ordering. The server already
  // sorts; this keeps the client's order identical if a payload is rebuilt.
  const TYPE_RANK = {
    cost_anomaly: 0,
    cache_drop: 1,
    queue_stall: 2,
    quota_oscillation: 3,
    new_provider_first_seen: 4,
    multi_provider_session: 5,
    tag_created: 6,
    compaction_prefix_break: 7,
    peak_schedule_exposure: 8,
  };

  const EVENT_LABELS = {
    cost_anomaly: 'cost anomaly',
    cache_drop: 'cache drop',
    queue_stall: 'queue stall',
    quota_oscillation: 'quota oscillation',
    new_provider_first_seen: 'new provider',
    multi_provider_session: 'multi-provider',
    tag_created: 'tag',
    compaction_prefix_break: 'compaction cold prefill',
    peak_schedule_exposure: 'peak schedule',
  };

  const QUIET_LINE = 'Nothing unusual in this window.';
  const EMPTY_LINE = 'No activity in window.';
  // A null delta prints the reason the payload names. The derivation states
  // one of three (delta_null_reason): the window total is unknown, the prior
  // windows priced to zero, or there are fewer than 3 known priors. Printing
  // a prior-count shortage for an unknown window total would be a false
  // reason, so an unstated reason falls back to a label that claims nothing.
  const DELTA_NULL_WORDING = {
    unknown_cost: 'unknown — the window cost is unknown',
    zero_previous_cost: 'unknown — the prior windows priced to zero',
    fewer_than_3_prior_windows: 'unknown — fewer than 3 prior windows',
  };
  const DELTA_UNKNOWN = 'unknown — no reason stated';

  function magnitude(ev) {
    if (ev && ev.multiple !== undefined && ev.multiple !== null) return Number(ev.multiple);
    if (ev && ev.drop_points !== undefined && ev.drop_points !== null) return Number(ev.drop_points);
    if (ev && ev.ttft_ms !== undefined && ev.ttft_ms !== null) return Number(ev.ttft_ms);
    if (ev && ev.oscillation_count !== undefined && ev.oscillation_count !== null) return Number(ev.oscillation_count);
    if (ev && ev.cold_prefill_tokens !== undefined && ev.cold_prefill_tokens !== null) return Number(ev.cold_prefill_tokens);
    if (ev && ev.peak_share_pct !== undefined && ev.peak_share_pct !== null) return Number(ev.peak_share_pct);
    return 0;
  }

  function eventHoverTitle(ev) {
    if (!ev) return '';
    const parts = [];
    if (ev.source) parts.push('source: ' + ev.source);
    if (ev.grain) parts.push('grain: ' + ev.grain);
    if (ev.ttft_ms !== undefined && ev.ttft_ms !== null) {
      parts.push('TTFT ' + Number(ev.ttft_ms).toFixed(0) + 'ms');
      if (ev.decode_ms !== undefined && ev.decode_ms !== null) {
        parts.push('decode ' + Number(ev.decode_ms).toFixed(0) + 'ms');
      }
    }
    if (ev.cold_prefill_tokens !== undefined && ev.cold_prefill_tokens !== null) {
      parts.push('cold prefill ' + Number(ev.cold_prefill_tokens).toLocaleString('en-US') + ' tok');
      if (ev.classification) parts.push(ev.classification);
    }
    if (ev.peak_share_pct !== undefined && ev.peak_share_pct !== null) {
      parts.push('peak share ' + Number(ev.peak_share_pct).toFixed(1) + '%');
    }
    if (ev.oscillation_count !== undefined && ev.oscillation_count !== null) {
      parts.push('oscillations ' + ev.oscillation_count);
      if (ev.hysteresis_secs !== undefined && ev.hysteresis_secs !== null) {
        parts.push('hysteresis ' + Number(ev.hysteresis_secs).toFixed(0) + 's');
      }
    }
    return parts.join(' · ');
  }

  // orderedEvents is the feed's order: type rank, then newest first, then
  // larger multiple/drop, with one row per (type,key).
  function orderedEvents(events) {
    const seen = {};
    const out = [];
    (events || []).forEach(function (ev) {
      const k = ev.type + '|' + ev.key;
      if (seen[k]) return;
      seen[k] = true;
      out.push(ev);
    });
    out.sort(function (a, b) {
      const ra = TYPE_RANK[a.type] === undefined ? 99 : TYPE_RANK[a.type];
      const rb = TYPE_RANK[b.type] === undefined ? 99 : TYPE_RANK[b.type];
      if (ra !== rb) return ra - rb;
      if (a.time !== b.time) return a.time < b.time ? 1 : -1;
      return magnitude(b) - magnitude(a);
    });
    return out;
  }

  // hrefFor re-encodes a server-built link through the one scope serializer,
  // so a row's href is the canonical spelling of the page's window+scope.
  function hrefFor(link, UrlState) {
    if (!link || !UrlState) return link || '';
    const parsed = UrlState.parseScope(link);
    if (!parsed.ok) return link;
    const page = link.slice(2).split('?')[0];
    return UrlState.encodeScope(page, parsed.scope);
  }

  // feedRows renders the feed's data: one row per event, or the quiet line,
  // plus the omitted-types line when the run could not compute a type.
  function feedRows(payload, UrlState) {
    const p = payload || {};
    const rows = orderedEvents(p.events).map(function (ev) {
      return {
        type: ev.type,
        label: EVENT_LABELS[ev.type] || ev.type,
        time: ev.time,
        dayPrecision: !!ev.day_precision,
        text: ev.text,
        href: hrefFor(ev.link, UrlState),
        source: ev.source,
        title: eventHoverTitle(ev),
      };
    });
    const out = { rows: rows, quiet: false, omitted: '' };
    if (!rows.length) out.quiet = true;
    const omitted = p.events_omitted || [];
    if (omitted.length) {
      out.omitted = 'not computable: ' + omitted.map(function (o) {
        return o.type + ' (' + o.reason + ')';
      }).join(', ');
    }
    return out;
  }

  // hasActivity is the empty state: no matched rows in the window, so every
  // card and the feed collapse to the one empty line rather than a quiet one.
  function hasActivity(payload) {
    return !!payload && Number(payload.totals && payload.totals.rows) > 0;
  }

  function money(value, fmt) {
    return fmt(value);
  }

  // summaryText is the window card's wording. Unknown stays unknown.
  function summaryText(payload, fmt) {
    const p = payload || {};
    const t = p.totals || {};
    const cost = t.blended_cost || {};
    return {
      costLabel: 'blended cost — actual + shadow',
      cost: money(cost.blended, fmt),
      split: 'actual ' + money(cost.actual, fmt) + ' · shadow ' + money(cost.shadow, fmt),
      tokens: t.tokens === null || t.tokens === undefined ? 'unknown' : String(t.tokens),
      output: t.tokens_output === null || t.tokens_output === undefined ? 'unknown' : String(t.tokens_output),
      sessions: String(t.sessions === undefined ? 0 : t.sessions),
      delta: deltaText(payload),
      cache: t.cache_hit_rate && t.cache_hit_rate.pct !== null && t.cache_hit_rate.pct !== undefined
        ? Number(t.cache_hit_rate.pct).toFixed(1) + '%'
        : 'unknown',
      cacheDenominator: p.cache_denominator || '',
      shareLabel: 'share of known cost',
    };
  }

  // deltaText labels the comparison by its basis and its prior count, and
  // prints the payload's own delta_null_reason when the delta is null.
  function deltaText(payload) {
    const t = (payload && payload.totals) || {};
    if (t.delta === null || t.delta === undefined) {
      return DELTA_NULL_WORDING[t.delta_null_reason] || DELTA_UNKNOWN;
    }
    const sign = Number(t.delta) >= 0 ? '+' : '';
    return sign + Number(t.delta).toFixed(1) + '% vs median of ' + t.priors_known +
      ' same-length windows (' + (payload.delta_basis || '') + ')';
  }

  // concurrencyText labels the interval source and never implies success.
  function concurrencyText(payload) {
    const c = (payload && payload.peak_concurrency) || {};
    if (!c.peak) return { headline: 'no sessions', source: c.source || '' };
    const at = String(c.at || '');
    const clock = at.length >= 16 ? at.slice(11, 16) : '';
    return {
      headline: c.peak + (c.peak === 1 ? ' session at ' : ' sessions at ') + clock,
      source: c.source || '',
      bins: c.bins || [],
    };
  }

  function el(doc, tag, className, text) {
    const node = doc.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function card(doc, title, id) {
    const section = el(doc, 'section', 'brief-card');
    if (id) section.id = id;
    section.appendChild(el(doc, 'h3', 'brief-card-title', title));
    return section;
  }

  function renderSummary(doc, payload, opts) {
    const fmt = (opts && opts.formatCost) || String;
    const Provenance = opts && opts.Provenance;
    const s = summaryText(payload, fmt);
    const section = card(doc, 'Window', 'brief-summary');
    section.appendChild(el(doc, 'p', 'brief-cost-label', s.costLabel));
    const cost = el(doc, 'p', 'brief-cost', s.cost);
    const explain = payload && payload.totals && payload.totals.blended_cost && payload.totals.blended_cost.explain;
    if (explain && Provenance) {
      cost.title = Provenance.hoverLine(explain.components || {}, explain.null_reasons);
      if (Provenance.bindExplain) Provenance.bindExplain(cost, { explain: explain }, doc);
    }
    section.appendChild(cost);
    section.appendChild(el(doc, 'p', 'brief-split', s.split));
    section.appendChild(el(doc, 'p', 'brief-delta', s.delta));
    section.appendChild(el(doc, 'p', 'brief-tokens', 'tokens ' + s.tokens + ' · out ' + s.output + ' · sessions ' + s.sessions));
    section.appendChild(el(doc, 'p', 'brief-cache', 'cache ' + s.cache + ' (' + s.cacheDenominator + ')'));
    if (payload && payload.totals && payload.totals.blended_cost && payload.totals.blended_cost.blended === null) {
      const reasons = (explain && explain.null_reasons) || {};
      if (reasons.blended) section.appendChild(el(doc, 'p', 'brief-null', 'blended cost unknown: ' + reasons.blended));
    }
    const link = el(doc, 'a', 'brief-link', 'open the window rollup on Projects');
    const scope = (opts && opts.scope) || null;
    link.href = scope && opts.UrlState ? opts.UrlState.encodeScope('projects', scope) : '#/projects';
    section.appendChild(link);
    return section;
  }

  function renderTopProjects(doc, payload, opts) {
    const fmt = (opts && opts.formatCost) || String;
    const section = card(doc, 'Top projects', 'brief-projects');
    section.appendChild(el(doc, 'p', 'brief-share-label', 'share of known cost'));
    const rows = (payload && payload.top_projects) || [];
    if (!rows.length) {
      section.appendChild(el(doc, 'p', 'brief-empty', EMPTY_LINE));
      return section;
    }
    const list = el(doc, 'ul', 'brief-list');
    rows.forEach(function (row) {
      const item = el(doc, 'li', 'brief-row');
      const share = row.share_pct === null || row.share_pct === undefined
        ? 'share unknown'
        : Number(row.share_pct).toFixed(1) + '% of known cost';
      item.appendChild(el(doc, 'span', 'brief-row-name', row.repo));
      item.appendChild(el(doc, 'span', 'brief-row-cost', money(row.blended_cost, fmt)));
      item.appendChild(el(doc, 'span', 'brief-row-share', share));
      item.appendChild(el(doc, 'span', 'brief-row-model', row.dominant_model || 'unknown'));
      list.appendChild(item);
    });
    section.appendChild(list);
    section.appendChild(el(doc, 'p', 'brief-known', 'known ' + money(payload.known_cost, fmt) +
      ' · unknown rows ' + (payload.unknown_rows || 0)));
    return section;
  }

  function renderTopSessions(doc, payload, opts) {
    const fmt = (opts && opts.formatCost) || String;
    const UrlState = opts && opts.UrlState;
    const section = card(doc, 'Top sessions', 'brief-sessions');
    const rows = (payload && payload.top_sessions) || [];
    if (!rows.length) {
      section.appendChild(el(doc, 'p', 'brief-empty', EMPTY_LINE));
      return section;
    }
    const list = el(doc, 'ul', 'brief-list');
    rows.forEach(function (row) {
      const item = el(doc, 'li', 'brief-row');
      const link = el(doc, 'a', 'brief-row-link', row.project + ' · ' + (row.model || 'unknown'));
      // PA-12: #/sessions pre-scoped to this window; R5 adds the session key
      // as the path tail, so the row lands on the explaining detail.
      link.href = UrlState && opts.scope
        ? (row.key ? UrlState.encodeScope('sessions/' + row.key, opts.scope) : UrlState.encodeScope('sessions', opts.scope))
        : '#/sessions';
      item.appendChild(link);
      item.appendChild(el(doc, 'span', 'brief-row-cost', money(row.blended_cost, fmt)));
      item.appendChild(el(doc, 'span', 'brief-row-out', row.tokens_output === null || row.tokens_output === undefined
        ? 'out unknown' : 'out ' + row.tokens_output));
      item.appendChild(el(doc, 'span', 'brief-row-start', row.start));
      list.appendChild(item);
    });
    section.appendChild(list);
    return section;
  }

  function renderConcurrency(doc, payload, opts) {
    const UrlState = opts && opts.UrlState;
    const c = concurrencyText(payload);
    const section = card(doc, 'Peak concurrency', 'brief-concurrency');
    const headline = el(doc, 'a', 'brief-peak', c.headline);
    // The peak click narrows the list to that instant (`at`), so the arrival
    // shows a visible chip instead of a mysteriously short list.
    const peakAt = (payload && payload.peak_concurrency && payload.peak_concurrency.at) || '';
    headline.href = UrlState && opts.scope
      ? UrlState.encodePage('sessions', opts.scope, { at: peakAt })
      : '#/sessions';
    section.appendChild(headline);
    if (c.source) section.appendChild(el(doc, 'p', 'brief-source', 'intervals: ' + c.source));
    if (c.bins && c.bins.length) section.appendChild(sparkline(doc, c.bins));
    return section;
  }

  // sparkline is the one chart: a bar per bin, a null bin left blank.
  function sparkline(doc, bins) {
    const wrap = el(doc, 'div', 'brief-sparkline');
    let max = 0;
    bins.forEach(function (b) { if (b !== null && b !== undefined && b > max) max = b; });
    bins.forEach(function (b) {
      const bar = el(doc, 'span', 'brief-spark-bin');
      const height = b === null || b === undefined || !max ? 0 : Math.max(1, Math.round((b / max) * 100));
      bar.style.height = height + '%';
      bar.title = b === null || b === undefined ? 'no sessions' : b + ' concurrent';
      wrap.appendChild(bar);
    });
    return wrap;
  }

  function renderFeed(doc, payload, opts) {
    const UrlState = opts && opts.UrlState;
    const section = card(doc, 'Events', 'brief-events');
    const feed = feedRows(payload, UrlState);
    if (!hasActivity(payload)) {
      section.appendChild(el(doc, 'p', 'brief-empty', EMPTY_LINE));
    } else if (feed.quiet) {
      section.appendChild(el(doc, 'p', 'brief-quiet', QUIET_LINE));
    } else {
      const list = el(doc, 'ul', 'brief-feed');
      feed.rows.forEach(function (row) {
        const item = el(doc, 'li', 'brief-event brief-event-' + row.type);
        item.setAttribute('data-event-type', row.type);
        if (row.title) item.title = row.title;
        item.appendChild(el(doc, 'time', 'brief-event-time', row.dayPrecision ? row.time : String(row.time).slice(11, 16)));
        item.appendChild(el(doc, 'span', 'brief-event-badge', row.label));
        item.appendChild(el(doc, 'span', 'brief-event-text', row.text));
        item.appendChild(el(doc, 'span', 'brief-event-source', row.source));
        const link = el(doc, 'a', 'brief-event-link', 'open');
        link.href = row.href;
        item.appendChild(link);
        list.appendChild(item);
      });
      section.appendChild(list);
    }
    if (feed.omitted) section.appendChild(el(doc, 'p', 'brief-omitted', feed.omitted));
    return section;
  }

  // renderFreshness is the chrome-level strip: the R0 component over the
  // envelope, always visible, never a hand-built sentence.
  function renderFreshness(doc, envelope, Provenance, now) {
    if (!Provenance || !Provenance.freshness) return null;
    return Provenance.freshness(envelope || {}, doc, now || new Date());
  }

  // render mounts the single column: summary, projects, sessions,
  // concurrency, feed. Global filters only; the page adds no control.
  function render(container, payload, opts) {
    const doc = (opts && opts.document) || (typeof document !== 'undefined' ? document : null);
    if (!container || !doc) return;
    container.innerHTML = '';
    const Provenance = opts && opts.Provenance;
    container.appendChild(renderSummary(doc, payload, opts));
    container.appendChild(renderTopProjects(doc, payload, opts));
    container.appendChild(renderTopSessions(doc, payload, opts));
    container.appendChild(renderConcurrency(doc, payload, opts));
    container.appendChild(renderFeed(doc, payload, opts));
    if (Provenance && payload) {
      const prov = el(doc, 'div', 'brief-provenance');
      prov.appendChild(Provenance.line(opts.envelope || { data: payload }, payload, doc, new Date()));
      container.appendChild(prov);
    }
  }

  return {
    TYPE_RANK: TYPE_RANK,
    QUIET_LINE: QUIET_LINE,
    EMPTY_LINE: EMPTY_LINE,
    DELTA_UNKNOWN: DELTA_UNKNOWN,
    DELTA_NULL_WORDING: DELTA_NULL_WORDING,
    orderedEvents: orderedEvents,
    feedRows: feedRows,
    hasActivity: hasActivity,
    summaryText: summaryText,
    deltaText: deltaText,
    concurrencyText: concurrencyText,
    hrefFor: hrefFor,
    render: render,
    renderFreshness: renderFreshness,
    renderSummary: renderSummary,
    renderTopProjects: renderTopProjects,
    renderTopSessions: renderTopSessions,
    renderConcurrency: renderConcurrency,
    renderFeed: renderFeed,
    sparkline: sparkline,
  };
});
