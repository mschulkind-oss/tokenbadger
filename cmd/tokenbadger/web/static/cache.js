// Cache surface renderers (R4). Every number comes from GET /api/v1/cache:
// this file formats payload fields and renders the derivation's own order. It
// never divides two payload numbers to make a rate, never prices a token, and
// never restates the denominator — `denominator` is printed verbatim.
//
// The surface is five renderings of one payload, top to bottom: the hit-rate
// trend (catalog 6, one line over one stated denominator), the total-vs-uncached
// split (the same buckets, one time axis), the savings card (catalog 7), the
// flapping list (catalog 8, lead metric first) and the static tier-2
// candidates note.
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in the node suites), so the shipped source is the tested
// source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.CacheView = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const EMPTY_LINE = 'No activity in window.';
  const UNKNOWN = 'unknown';
  const NA = 'n/a';

  function el(doc, tag, className, text) {
    const node = doc.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function isNull(v) { return v === null || v === undefined; }

  function countText(v) { return isNull(v) ? UNKNOWN : Number(v).toLocaleString('en-US'); }

  // pctText prints a rate with its payload reason when it is null: unknown is
  // never 0%, and a measured zero over a non-empty denominator prints 0.0%.
  function pctText(v, reason) {
    if (isNull(v)) return UNKNOWN + (reason ? ' (' + reason + ')' : '');
    return Number(v).toFixed(1) + '%';
  }

  // usdText prints a payload dollar; a null names its reason instead of $0.
  function usdText(v, reason) {
    if (isNull(v)) return UNKNOWN + (reason ? ' (' + reason + ')' : '');
    return '$' + Number(v).toFixed(4);
  }

  function bucketLabel(start, width) {
    const s = String(start || '');
    return width === 'day' ? s.slice(0, 10) : s.slice(11, 16);
  }

  // conventionNote labels an SDK-convention bucket on the affected row: SDK
  // evidence normalizes to excludes_cached and is never added to a transcript
  // bucket, so the row that carries it says so.
  function conventionNote(b) {
    const bucket = b || {};
    if (bucket.mixed_conventions) return 'mixed input conventions in this bucket';
    if (bucket.input_convention === 'excludes_cached') return 'input excludes cached (SDK convention)';
    return '';
  }

  // pointTitle is the hover: bucket start/end, cached, input, the bucket's own
  // rate and n, so no segment stands for a number the owner cannot read.
  function pointTitle(b) {
    const bucket = b || {};
    const parts = [
      String(bucket.start || '') + '..' + String(bucket.end || ''),
      'cached ' + countText(bucket.cached_input_tokens),
      'input ' + countText(bucket.uncached_input_tokens),
      'rate ' + pctText(bucket.hit_rate_pct, bucket.null_reason),
      'n=' + countText(bucket.units) + ' observations',
    ];
    if (!isNull(bucket.units_unavailable) && Number(bucket.units_unavailable) > 0) {
      parts.push(bucket.units_unavailable + ' without token fields (excluded)');
    }
    const note = conventionNote(bucket);
    if (note) parts.push(note);
    return parts.join(' · ');
  }

  // -------------------------------------------------------------------------
  // One time axis for the trend, its bands and the split: every x is a
  // percentage of the payload's own window, so a bucket sits where its clock
  // says it does and a band covers the buckets it names.

  function axisOf(payload) {
    const axis = (payload && payload.axis) || {};
    const start = Date.parse(axis.since);
    const end = Date.parse(axis.as_of);
    if (!isFinite(start) || !isFinite(end) || end <= start) return null;
    return { start: start, end: end, span: end - start };
  }

  function axisPct(axis, ms) {
    if (!axis || !isFinite(ms)) return null;
    return Math.max(0, Math.min(100, ((ms - axis.start) / axis.span) * 100));
  }

  function trendModel(payload) {
    const p = payload || {};
    const axis = axisOf(p);
    const width = p.bucket_width || UNKNOWN;
    const points = (p.buckets || []).map(function (b) {
      const left = axisPct(axis, Date.parse(b.start));
      const right = axisPct(axis, Date.parse(b.end));
      return {
        start: b.start, end: b.end,
        label: bucketLabel(b.start, width),
        pct: b.hit_rate_pct,
        cached: b.cached_input_tokens,
        input: b.uncached_input_tokens,
        units: b.units,
        unavailable: b.units_unavailable,
        nullReason: b.null_reason || '',
        convention: b.input_convention || '',
        mixed: !!b.mixed_conventions,
        left: left, right: right,
        title: pointTitle(b),
      };
    });
    return {
      width: width,
      denominator: p.denominator || UNKNOWN,
      axis: axis,
      points: points,
      bands: bandLayout({ axis: p.axis, bands: p.bands }),
      window: p.window || {},
      perTag: p.per_tag || [],
      empty: !!p.empty || points.length === 0,
    };
  }

  // bandLayout places each current tag record on the same axis. Bands arrive
  // already clipped to the window (the server does that), so two overlapping
  // tags stay two overlapping regions.
  function bandLayout(model) {
    const axis = axisOf(model);
    if (!axis) return [];
    return (model.bands || []).map(function (b) {
      const since = b.since ? Date.parse(b.since) : axis.start;
      const until = b.until ? Date.parse(b.until) : axis.end;
      const left = axisPct(axis, since);
      const right = axisPct(axis, until);
      return {
        slug: b.slug,
        label: b.label || b.slug,
        left: left === null ? 0 : left,
        width: left === null || right === null ? 0 : Math.max(0, right - left),
        since: b.since || '',
        until: b.until || '',
      };
    });
  }

  function bandTitle(b) {
    return 'tag ' + b.slug + ' · ' + b.label +
      (b.since ? ' · ' + b.since : '') + (b.until ? ' → ' + b.until : ' → open');
  }

  function renderBands(doc, model, opts) {
    const o = opts || {};
    const strip = el(doc, 'div', 'cache-bands');
    strip.setAttribute('role', 'group');
    strip.setAttribute('aria-label', 'Tag bands');
    model.bands.forEach(function (b) {
      const band = el(doc, 'button', 'cache-band', b.label);
      band.type = 'button';
      band.setAttribute('data-cache-band', b.slug);
      band.style.left = b.left.toFixed(2) + '%';
      band.style.width = b.width.toFixed(2) + '%';
      band.title = bandTitle(b);
      band.addEventListener('click', function () { if (o.onTag) o.onTag(b.slug); });
      strip.appendChild(band);
    });
    return strip;
  }

  // -------------------------------------------------------------------------
  // Hit-rate trend (catalog 6): one line, y 0-100%, the payload's denominator
  // printed verbatim in the header. A bucket is drawn as a horizontal hold
  // across its own span plus the vertical step to the next bucket, so a
  // bucketed rate never implies an interpolation between buckets.

  function renderTrend(doc, payload, opts) {
    const o = opts || {};
    const model = trendModel(payload);
    const section = el(doc, 'section', 'cache-card');
    section.id = 'cache-trend-card';
    section.appendChild(el(doc, 'h3', 'cache-card-title', 'Hit-rate trend'));

    const header = el(doc, 'p', 'cache-denominator', 'hit rate = ' + model.denominator);
    header.title = 'one denominator: cached ÷ total input including cached';
    section.appendChild(header);
    section.appendChild(el(doc, 'p', 'cache-note',
      'window rate ' + pctText(model.window.pct, model.window.null_reason) +
      ' over ' + countText(model.window.units) + ' observations' +
      (model.window.units_unavailable ? ' (' + model.window.units_unavailable + ' without token fields excluded)' : '') +
      ' · bucket ' + model.width + ' · y 0–100%'));

    if (model.empty) {
      section.appendChild(el(doc, 'p', 'cache-empty', EMPTY_LINE));
    } else {
      const plot = el(doc, 'div', 'cache-plot');
      plot.setAttribute('role', 'img');
      plot.setAttribute('aria-label', 'cache hit rate over time, 0 to 100 percent');
      if (model.bands.length) plot.appendChild(renderBands(doc, model, o));
      [100, 50, 0].forEach(function (tick) {
        const line = el(doc, 'div', 'cache-ytick', tick + '%');
        line.style.bottom = tick + '%';
        plot.appendChild(line);
      });
      const points = model.points.filter(function (p) { return !isNull(p.pct); });
      model.points.forEach(function (p) {
        if (isNull(p.pct) || p.left === null || p.right === null) return;
        const hold = el(doc, 'div', 'cache-line-hold');
        hold.style.left = p.left.toFixed(2) + '%';
        hold.style.width = Math.max(0, p.right - p.left).toFixed(2) + '%';
        hold.style.bottom = Math.max(0, Math.min(100, Number(p.pct))).toFixed(2) + '%';
        hold.title = p.title;
        plot.appendChild(hold);
      });
      for (let i = 1; i < model.points.length; i++) {
        const prev = model.points[i - 1];
        const cur = model.points[i];
        if (isNull(prev.pct) || isNull(cur.pct) || cur.left === null) continue;
        const lo = Math.min(Number(prev.pct), Number(cur.pct));
        const hi = Math.max(Number(prev.pct), Number(cur.pct));
        const step = el(doc, 'div', 'cache-line-step');
        step.style.left = cur.left.toFixed(2) + '%';
        step.style.bottom = Math.max(0, Math.min(100, lo)).toFixed(2) + '%';
        step.style.height = Math.max(0, Math.min(100, hi) - Math.max(0, Math.min(100, lo))).toFixed(2) + '%';
        step.title = cur.title;
        plot.appendChild(step);
      }
      points.forEach(function (p) {
        const dot = el(doc, 'div', 'cache-point');
        dot.style.left = ((p.left + p.right) / 2).toFixed(2) + '%';
        dot.style.bottom = Math.max(0, Math.min(100, Number(p.pct))).toFixed(2) + '%';
        dot.title = p.title;
        plot.appendChild(dot);
      });
      section.appendChild(plot);
      section.appendChild(renderXAxis(doc, model));
    }

    if (model.perTag.length) {
      const list = el(doc, 'div', 'cache-pertag');
      list.setAttribute('role', 'group');
      list.setAttribute('aria-label', 'Per-tag window rates');
      list.appendChild(el(doc, 'p', 'cache-note',
        'multi-tag scope: no single window rate is blended — one aggregate per named regime'));
      model.perTag.forEach(function (tag) {
        const row = el(doc, 'div', 'cache-pertag-row');
        row.setAttribute('data-cache-pertag', tag.slug);
        row.appendChild(el(doc, 'span', 'cache-pertag-slug', tag.slug));
        row.appendChild(el(doc, 'span', 'cache-pertag-rate',
          pctText(tag.rate && tag.rate.pct, tag.rate && tag.rate.null_reason)));
        row.appendChild(el(doc, 'span', 'cache-note',
          countText(tag.rate && tag.rate.units) + ' observations · ' +
          (tag.since ? tag.since : '') + (tag.until ? ' → ' + tag.until : '')));
        list.appendChild(row);
      });
      section.appendChild(list);
    }

    section.appendChild(panelProvenance(doc, payload, 'trend', o));
    return section;
  }

  // renderXAxis is the one x-label row both charts use, so the split's columns
  // and the trend's points share their labels by construction.
  function renderXAxis(doc, model) {
    const axis = el(doc, 'div', 'cache-xaxis');
    axis.setAttribute('aria-hidden', 'true');
    model.points.forEach(function (p) {
      if (p.left === null || p.right === null) return;
      const tick = el(doc, 'span', 'cache-xtick', p.label);
      tick.style.left = (((p.left + p.right) / 2)).toFixed(2) + '%';
      axis.appendChild(tick);
    });
    return axis;
  }

  // -------------------------------------------------------------------------
  // Total-vs-uncached split: the same buckets, stacked (uncached below, cached
  // above) on one token scale, aligned with the trend's axis.

  function splitModel(payload) {
    const p = payload || {};
    const axis = axisOf(p);
    const buckets = p.split || [];
    let max = 0;
    buckets.forEach(function (b) {
      if (isNull(b.cached_input_tokens) || isNull(b.uncached_input_tokens)) return;
      const total = Number(b.cached_input_tokens) + Number(b.uncached_input_tokens);
      if (total > max) max = total;
    });
    return {
      width: p.bucket_width || UNKNOWN,
      axis: axis,
      max: max,
      columns: buckets.map(function (b) {
        const total = isNull(b.cached_input_tokens) || isNull(b.uncached_input_tokens)
          ? null
          : Number(b.cached_input_tokens) + Number(b.uncached_input_tokens);
        return {
          start: b.start, end: b.end,
          label: bucketLabel(b.start, p.bucket_width || ''),
          left: axisPct(axis, Date.parse(b.start)),
          right: axisPct(axis, Date.parse(b.end)),
          cached: b.cached_input_tokens,
          input: b.uncached_input_tokens,
          total: total,
          title: (total === null
            ? String(b.start || '') + '..' + String(b.end || '') + ' · ' + UNKNOWN + ' (token fields unavailable)'
            : String(b.start || '') + '..' + String(b.end || '') + ' · cached ' + countText(b.cached_input_tokens) +
              ' + uncached ' + countText(b.uncached_input_tokens) + ' = ' + countText(total) +
              ' (the trend\u2019s denominator)') +
            (conventionNote(b) ? ' · ' + conventionNote(b) : ''),
        };
      }),
      empty: !!p.empty || buckets.length === 0,
    };
  }

  function renderSplit(doc, payload, opts) {
    const o = opts || {};
    const model = splitModel(payload);
    const section = el(doc, 'section', 'cache-card');
    section.id = 'cache-split-card';
    section.appendChild(el(doc, 'h3', 'cache-card-title', 'Total vs uncached input'));
    section.appendChild(el(doc, 'p', 'cache-note',
      'stacked prompt tokens per ' + model.width + ' bucket — uncached below, cached above; a bar\u2019s total is the trend\u2019s denominator'));

    if (model.empty) {
      section.appendChild(el(doc, 'p', 'cache-empty', EMPTY_LINE));
    } else {
      const plot = el(doc, 'div', 'cache-split');
      plot.setAttribute('role', 'img');
      plot.setAttribute('aria-label', 'cached and uncached input tokens per bucket');
      model.columns.forEach(function (c) {
        if (c.left === null || c.right === null) return;
        const col = el(doc, 'div', 'cache-split-col');
        col.setAttribute('data-cache-bucket', c.start);
        col.style.left = c.left.toFixed(2) + '%';
        col.style.width = Math.max(0, c.right - c.left).toFixed(2) + '%';
        col.title = c.title;
        if (!isNull(c.total) && model.max > 0) {
          const uncachedH = (Number(c.input) / model.max) * 100;
          const cachedH = (Number(c.cached) / model.max) * 100;
          const uncached = el(doc, 'div', 'cache-split-uncached');
          uncached.style.height = uncachedH.toFixed(2) + '%';
          uncached.title = c.title;
          const cached = el(doc, 'div', 'cache-split-cached');
          cached.style.height = cachedH.toFixed(2) + '%';
          cached.title = c.title;
          col.appendChild(uncached);
          col.appendChild(cached);
        }
        plot.appendChild(col);
      });
      section.appendChild(plot);
      section.appendChild(renderXAxis(doc, trendModel(payload)));
      const notes = [];
      const sdk = model.columns.filter(function (c) { return c.title.indexOf('excludes_cached') >= 0; }).length;
      if (sdk) notes.push(sdk + ' bucket(s) report input excludes cached (SDK convention), labeled on the row');
      if (notes.length) section.appendChild(el(doc, 'p', 'cache-note', notes.join(' · ')));
    }
    section.appendChild(panelProvenance(doc, payload, 'split', o));
    return section;
  }

  // -------------------------------------------------------------------------
  // Savings (catalog 7): two labeled figures, never one unlabeled "savings $".

  function savingsModel(payload) {
    const s = (payload && payload.savings) || {};
    return {
      actual: s.savings_actual_usd,
      actualReason: s.actual_null_reason || '',
      shadow: s.savings_shadow_usd,
      shadowReason: s.shadow_null_reason || '',
      card: s.rate_card_version || '',
      uncachedRate: s.uncached_rate_per_m,
      cachedRate: s.cached_rate_per_m,
      cachedTokens: s.cached_tokens,
      excluded: s.excluded_models || [],
      excludedCached: s.excluded_cached_tokens,
      excludedReported: s.excluded_reported_rows,
      excludedTokenUnknown: s.excluded_token_unknown_rows,
      subscriptionRows: s.subscription_rows,
      caption: s.caption || '',
    };
  }

  // savingsHover states the arithmetic from the payload's own operands; the
  // client never multiplies the rates itself.
  function savingsHover(model) {
    const rate = function (v) { return isNull(v) ? UNKNOWN : '$' + Number(v).toFixed(3); };
    return 'cached ' + countText(model.cachedTokens) + ' tokens × (' + rate(model.uncachedRate) +
      ' − ' + rate(model.cachedRate) + ') per Mtok ÷ 1e6 at card ' + (model.card || UNKNOWN);
  }

  function renderSavings(doc, payload, opts) {
    const o = opts || {};
    const model = savingsModel(payload);
    const section = el(doc, 'section', 'cache-card');
    section.id = 'cache-savings-card';
    section.appendChild(el(doc, 'h3', 'cache-card-title', 'Savings at the pinned card'));

    const figures = el(doc, 'div', 'cache-figures');
    const actual = el(doc, 'div', 'cache-figure');
    actual.setAttribute('data-cache-figure', 'actual');
    actual.appendChild(el(doc, 'span', 'cache-figure-label', 'actual $ saved (metered routes)'));
    const actualValue = el(doc, 'span', 'cache-figure-value',
      isNull(model.actual) ? UNKNOWN + (model.actualReason ? ' (' + model.actualReason + ')' : '') : usdText(model.actual));
    actualValue.title = savingsHover(model);
    actual.appendChild(actualValue);
    figures.appendChild(actual);

    const shadow = el(doc, 'div', 'cache-figure');
    shadow.setAttribute('data-cache-figure', 'shadow');
    shadow.appendChild(el(doc, 'span', 'cache-figure-label', 'shadow $ saved (subscription routes)'));
    const shadowValue = el(doc, 'span', 'cache-figure-value',
      isNull(model.shadow)
        ? NA + ' — the capacity model prices cached and uncached tokens alike' +
          (model.shadowReason ? ' (' + model.shadowReason + ')' : '')
        : usdText(model.shadow));
    shadowValue.title = isNull(model.shadow) && model.shadowReason ? model.shadowReason : savingsHover(model);
    shadow.appendChild(shadowValue);
    figures.appendChild(shadow);
    section.appendChild(figures);

    if (model.excluded.length) {
      section.appendChild(el(doc, 'p', 'cache-note',
        'excl. ' + model.excluded.length + ' model(s), rate unknown: ' + model.excluded.join(', ') +
        ' (' + countText(model.excludedCached) + ' cached tokens not priced)'));
    }
    if (model.excludedReported) {
      section.appendChild(el(doc, 'p', 'cache-note',
        model.excludedReported + ' reported-bill row(s) excluded: a bill already reflects caching and cannot be split into cached dollars'));
    }
    if (model.caption) section.appendChild(el(doc, 'p', 'cache-caption', model.caption));

    const link = el(doc, 'a', 'cache-link', 'per-model effective $/Mtok → #/models');
    link.href = o.UrlState ? o.UrlState.encodeScope('models', o.scope || {}) : '#/models';
    section.appendChild(link);
    section.appendChild(panelProvenance(doc, payload, 'savings', o));
    return section;
  }

  // -------------------------------------------------------------------------
  // Flapping (catalog 8): the order-free lead metric first, the order-dependent
  // switch count as a labeled lower bound second, then first-seen providers and
  // the coldest sessions. No miss↔switch join is rendered (tier 2).

  function flappingModel(payload) {
    const f = (payload && payload.flapping) || {};
    return {
      sessions: f.sessions_total,
      multi: f.sessions_multi_provider,
      ratio: f.multi_ratio_pct,
      ratioReason: f.null_reason || '',
      switches: f.switches_lower_bound,
      switchesPerSession: f.switches_per_session,
      switchesLabel: f.switches_label || '',
      caveat: f.switches_caveat || '',
      precision: f.precision || '',
      generationsAsOf: f.generations_as_of || '',
      emptySessions: f.empty_session_count,
      dayPrecisionRecords: f.day_precision_records,
      omitted: f.omitted || '',
      firstSeen: f.first_seen || [],
      coldHeavy: f.cold_heavy || { rows: [] },
      perTag: f.per_tag || [],
      failoverTraps: f.failover_traps || [],
      compactionPrefixBreaks: (payload && payload.compaction_prefix_breaks) || [],
      impactClaimable: !!f.impact_claimable,
      impactReason: f.impact_reason || '',
      candidatesNote: f.candidates_note || '',
    };
  }

  // staleNote names a generations log older than the payload's as-of: the
  // flapping list says stale rather than reading as a zero.
  function staleNote(model, envelope) {
    const stale = (envelope && envelope.stale) || [];
    for (let i = 0; i < stale.length; i++) {
      if (String(stale[i].source || '').indexOf('generations') >= 0) {
        return 'generations log: ' + String(stale[i].newest || '').slice(0, 10) + ' — flapping data stale';
      }
    }
    return '';
  }

  function renderFlapping(doc, payload, opts) {
    const o = opts || {};
    const model = flappingModel(payload);
    const section = el(doc, 'section', 'cache-card');
    section.id = 'cache-flapping-card';
    section.appendChild(el(doc, 'h3', 'cache-card-title', 'Flapping'));

    const stale = staleNote(model, o.envelope);
    if (stale) section.appendChild(el(doc, 'p', 'cache-caveat', stale));
    if (model.omitted) {
      section.appendChild(el(doc, 'p', 'cache-empty',
        'flapping omitted: ' + model.omitted + ' — the generations log was unreadable, so there is no day-precision story'));
    } else {
      // The lead is order-free and comes first; switches are a lower bound.
      const lead = el(doc, 'p', 'cache-lead');
      lead.setAttribute('data-cache-lead', 'multi-provider');
      lead.appendChild(el(doc, 'strong', 'cache-lead-count',
        countText(model.multi) + '/' + countText(model.sessions) + ' sessions multi-provider'));
      lead.appendChild(el(doc, 'span', 'cache-lead-ratio', ' · ' +
        (isNull(model.ratio) ? UNKNOWN + (model.ratioReason ? ' (' + model.ratioReason + ')' : '') : pctText(model.ratio))));
      section.appendChild(lead);

      const lower = el(doc, 'p', 'cache-lower-bound');
      lower.setAttribute('data-cache-lead', 'switches');
      lower.appendChild(el(doc, 'span', 'cache-lower-bound-count',
        'switches: ' + countText(model.switches) +
        (isNull(model.switchesPerSession) ? '' : ' · ' + Number(model.switchesPerSession).toFixed(2) + '/session')));
      lower.appendChild(el(doc, 'span', 'cache-lower-bound-label', ' (' + (model.switchesLabel || 'lower bound') + ')'));
      section.appendChild(lower);
      if (model.caveat) section.appendChild(el(doc, 'p', 'cache-caveat', model.caveat));

      const facts = [];
      facts.push('precision ' + (model.precision || UNKNOWN));
      if (model.generationsAsOf) facts.push('generations as of ' + model.generationsAsOf.slice(0, 10));
      if (model.emptySessions) facts.push(model.emptySessions + ' generation(s) without a session key');
      if (model.dayPrecisionRecords) facts.push(model.dayPrecisionRecords + ' day-precision record(s)');
      section.appendChild(el(doc, 'p', 'cache-note', facts.join(' · ')));

      if (model.perTag.length) {
        const list = el(doc, 'div', 'cache-pertag');
        list.setAttribute('role', 'group');
        list.setAttribute('aria-label', 'Per-tag flapping');
        model.perTag.forEach(function (tag) {
          const row = el(doc, 'div', 'cache-pertag-row');
          row.setAttribute('data-cache-pertag', tag.slug);
          row.appendChild(el(doc, 'span', 'cache-pertag-slug', tag.slug));
          row.appendChild(el(doc, 'span', 'cache-pertag-rate',
            countText(tag.sessions_multi_provider) + '/' + countText(tag.sessions_total) + ' multi-provider · ' +
            (isNull(tag.multi_ratio_pct) ? UNKNOWN + (tag.null_reason ? ' (' + tag.null_reason + ')' : '') : pctText(tag.multi_ratio_pct)) +
            ' · switches ' + countText(tag.switches_lower_bound) + ' (lower bound)'));
          list.appendChild(row);
        });
        section.appendChild(list);
      }
    }

    if (model.firstSeen.length) {
      section.appendChild(el(doc, 'p', 'cache-note', 'new provider first-seen (day precision)'));
      const table = el(doc, 'table', 'data-table interactive cache-first-seen');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Provider', 'Model', 'First seen'].forEach(function (label) { hrow.appendChild(el(doc, 'th', '', label)); });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      model.firstSeen.forEach(function (row) {
        const tr = el(doc, 'tr', 'cache-first-seen-row');
        tr.appendChild(el(doc, 'td', '', row.provider || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', row.model || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', row.day || UNKNOWN));
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      section.appendChild(table);
    }

    const cold = model.coldHeavy || {};
    const rows = cold.rows || [];
    section.appendChild(el(doc, 'p', 'cache-note',
      'cold-heavy sessions (floor ' + countText(cold.floor_tokens) + ' output tokens, top ' + countText(cold.top_n) +
      '): lowest cache rate first'));
    if (!rows.length) {
      section.appendChild(el(doc, 'p', 'cache-empty', 'No session above the output floor in window.'));
    } else {
      const table = el(doc, 'table', 'data-table interactive cache-cold');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Session', 'Project', 'Providers', 'Hit rate', 'Cached / uncached / output', 'Start', ''].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      rows.forEach(function (row) {
        const tr = el(doc, 'tr', 'cache-cold-row');
        tr.setAttribute('data-cache-session', row.key || '');
        tr.appendChild(el(doc, 'td', '', row.key || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', row.project || UNKNOWN));
        const providers = (row.providers && row.providers.length)
          ? row.providers.join(', ')
          : (row.provider || UNKNOWN);
        tr.appendChild(el(doc, 'td', '', providers));
        tr.appendChild(el(doc, 'td', '', pctText(row.hit_rate_pct)));
        tr.appendChild(el(doc, 'td', '', countText(row.cached_input_tokens) + ' / ' +
          countText(row.uncached_input_tokens) + ' / ' + countText(row.output_tokens)));
        tr.appendChild(el(doc, 'td', '', row.start || UNKNOWN));
        const linkCell = el(doc, 'td');
        const link = el(doc, 'a', 'cache-session-link', 'sessions →');
        // The cold-heavy row is this page's one per-session row: it carries
        // the key, so it links the explaining detail; the payload's own
        // scope-only `link` stays the list for a row without one.
        link.href = (row.key && o.UrlState && o.scope)
          ? o.UrlState.encodeScope('sessions/' + row.key, o.scope)
          : (row.link || '#/sessions');
        linkCell.appendChild(link);
        tr.appendChild(linkCell);
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      section.appendChild(table);
    }

    const counts = [];
    if (cold.below_floor) counts.push(cold.below_floor + ' session(s) below the output floor (not listed)');
    if (cold.output_unknown) counts.push(cold.output_unknown + ' session(s) with unknown output (not ranked)');
    if (cold.tokens_unknown) counts.push(cold.tokens_unknown + ' session(s) with unknown tokens (not ranked)');
    if (cold.rows_without_session) counts.push(cold.rows_without_session + ' row(s) without a session key (excluded)');
    if (counts.length) section.appendChild(el(doc, 'p', 'cache-note', counts.join(' · ')));

    if (model.failoverTraps.length) {
      const trapWrap = el(doc, 'div', 'cache-failover-traps');
      trapWrap.setAttribute('data-cache-failover-traps', '');
      trapWrap.appendChild(el(doc, 'p', 'cache-note',
        'failover queue-stall traps (TTFT >60s — distinct from provider cache invalidation)'));
      const table = el(doc, 'table', 'data-table interactive cache-failover-table');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Provider', 'Model', 'Grain', 'TTFT', 'Decode', 'Stalls', 'Session'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      model.failoverTraps.forEach(function (trap) {
        const tr = el(doc, 'tr', 'cache-failover-row');
        tr.setAttribute('data-failover-grain', trap.grain || UNKNOWN);
        tr.title = trap.text || '';
        tr.appendChild(el(doc, 'td', '', trap.provider || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', trap.model || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', trap.grain || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', isNull(trap.ttft_ms) ? UNKNOWN : Number(trap.ttft_ms).toFixed(0) + ' ms'));
        tr.appendChild(el(doc, 'td', '', isNull(trap.decode_ms) ? NA : Number(trap.decode_ms).toFixed(0) + ' ms'));
        tr.appendChild(el(doc, 'td', '', countText(trap.stall_count) + (trap.multi_provider_session ? ' · multi-provider' : '')));
        const sCell = el(doc, 'td');
        if (trap.session_key) {
          const link = el(doc, 'a', 'cache-session-link', trap.session_key);
          link.href = (o.UrlState && o.scope)
            ? o.UrlState.encodeScope('sessions/' + trap.session_key, o.scope)
            : '#/sessions/' + trap.session_key;
          sCell.appendChild(link);
        } else {
          sCell.textContent = UNKNOWN;
        }
        tr.appendChild(sCell);
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      trapWrap.appendChild(table);
      section.appendChild(trapWrap);
    }

    if (model.compactionPrefixBreaks.length) {
      const compWrap = el(doc, 'div', 'cache-compaction-breaks');
      compWrap.setAttribute('data-cache-compaction-breaks', '');
      compWrap.appendChild(el(doc, 'p', 'cache-note',
        'compaction prefix breaks (architectural prefix break — distinct from provider flapping)'));
      const table = el(doc, 'table', 'data-table interactive cache-compaction-table');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Time', 'Provider', 'Model', 'Grain', 'Classification', 'Cold prefill', 'Prior cached', 'Latency cost', 'Session'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      model.compactionPrefixBreaks.forEach(function (ev) {
        const tr = el(doc, 'tr', 'cache-compaction-row');
        tr.setAttribute('data-compaction-classification', ev.classification || 'architectural_prefix_break');
        tr.appendChild(el(doc, 'td', '', ev.time || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', ev.provider || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', ev.model || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', ev.grain || UNKNOWN));
        tr.appendChild(el(doc, 'td', '', ev.classification || 'architectural_prefix_break'));
        tr.appendChild(el(doc, 'td', '', countText(ev.cold_prefill_tokens)));
        tr.appendChild(el(doc, 'td', '', countText(ev.prior_cached_tokens)));
        tr.appendChild(el(doc, 'td', '', isNull(ev.latency_cost_ms) ? NA : Number(ev.latency_cost_ms).toFixed(0) + ' ms'));
        const sCell = el(doc, 'td');
        if (ev.session_key) {
          const link = el(doc, 'a', 'cache-session-link', ev.session_key);
          link.href = (o.UrlState && o.scope)
            ? o.UrlState.encodeScope('sessions/' + ev.session_key, o.scope)
            : (ev.link || '#/sessions/' + ev.session_key);
          sCell.appendChild(link);
        } else {
          sCell.textContent = UNKNOWN;
        }
        tr.appendChild(sCell);
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      compWrap.appendChild(table);
      section.appendChild(compWrap);
    }

    // The tier-2 note is the payload's static sentence, absent only when an
    // impact claim is actually claimable (nothing in R4 sets that).
    if (!model.impactClaimable && model.candidatesNote) {
      const note = el(doc, 'p', 'cache-candidates', model.candidatesNote);
      note.setAttribute('data-cache-candidates', model.impactReason || '');
      section.appendChild(note);
    }
    section.appendChild(panelProvenance(doc, payload, 'flapping', o));
    return section;
  }

  // -------------------------------------------------------------------------
  // Shared card footer: the R0 provenance line plus the panel's own command,
  // verbatim from payload.sources (the server built it; JS never invents one).

  function panelProvenance(doc, payload, panel, opts) {
    const o = opts || {};
    const wrap = el(doc, 'div', 'cache-provenance');
    const Provenance = o.Provenance;
    if (Provenance) {
      wrap.appendChild(Provenance.line(o.envelope || { data: payload }, payload || {}, doc, o.now || new Date()));
    }
    const src = payload && payload.sources && payload.sources[panel];
    if (src && src.cli) {
      const code = el(doc, 'code', 'cache-source', src.cli);
      code.title = src.endpoint || '';
      wrap.appendChild(code);
    }
    return wrap;
  }

  // render mounts the one page in the design's order: trend, split, savings,
  // flapping (the candidates note closes the list).
  function render(container, payload, opts) {
    const o = opts || {};
    const doc = o.document || (typeof document !== 'undefined' ? document : null);
    if (!container || !doc) return;
    container.innerHTML = '';
    container.appendChild(renderTrend(doc, payload, o));
    container.appendChild(renderSplit(doc, payload, o));
    container.appendChild(renderSavings(doc, payload, o));
    container.appendChild(renderFlapping(doc, payload, o));
  }

  return {
    EMPTY_LINE: EMPTY_LINE,
    UNKNOWN: UNKNOWN,
    NA: NA,
    pctText: pctText,
    usdText: usdText,
    pointTitle: pointTitle,
    conventionNote: conventionNote,
    trendModel: trendModel,
    bandLayout: bandLayout,
    renderBands: renderBands,
    renderTrend: renderTrend,
    splitModel: splitModel,
    renderSplit: renderSplit,
    savingsModel: savingsModel,
    savingsHover: savingsHover,
    renderSavings: renderSavings,
    flappingModel: flappingModel,
    staleNote: staleNote,
    renderFlapping: renderFlapping,
    render: render,
  };
});
