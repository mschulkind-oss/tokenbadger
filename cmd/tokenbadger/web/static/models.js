// Models surface renderers (R3). Every number comes from GET /api/v1/models:
// this file formats payload fields, renders the derivation's own order and
// never prices, re-ranks a cost or divides money. Money is formatted by
// ProjectsTable.formatCost (the one money formatter); provenance by
// Provenance.line/freshness (the R0 component).
//
// The surface is five renderings of one payload: mix trend (catalog 3), the
// model ledger (catalogs 3, 4 and 5), the waste ranking (PA-3), provider
// choice (catalog 9) and the readiness slot (a state, never a number). The
// ledger's cost-per-output sparkline is the payload's, not a second trend.
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in the node suites), so the shipped source is the tested
// source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.ModelsView = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const EMPTY_LINE = 'No activity in window.';
  const UNKNOWN = 'unknown';
  const INSUFFICIENT = 'insufficient_n';
  // The one output floor is the payload's (derive.MinOutputTokens); the
  // caption prints it rather than restating a constant in the client.
  const CACHE_WRITE_LINE = 'cache-write volume is not waste (excluded by construction)';
  const LEDGER_COLUMNS = ['model', 'tokens', 'cost', 'sessions', 'rate', 'p50', 'p90'];

  function el(doc, tag, className, text) {
    const node = doc.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function isNull(v) { return v === null || v === undefined; }

  function pctText(v) { return isNull(v) ? UNKNOWN : Number(v).toFixed(1) + '%'; }

  function countText(v) { return isNull(v) ? UNKNOWN : Number(v).toLocaleString('en-US'); }

  // rateText prints the payload's effective $/Mtok with its unit; a null rate
  // prints unknown and the payload's own null_reason, never a zero.
  function rateText(eff) {
    const e = eff || {};
    if (isNull(e.per_mtok)) {
      return UNKNOWN + (e.null_reason ? ' (' + e.null_reason + ')' : '');
    }
    return '$' + Number(e.per_mtok).toFixed(3) + '/Mtok';
  }

  function speedText(speed) {
    const s = speed || {};
    if (s.insufficient_n || isNull(s.p50)) return INSUFFICIENT;
    return Number(s.p50).toFixed(1) + ' / ' + Number(s.p90).toFixed(1) + ' tok/s';
  }

  function bucketLabel(start, width) {
    const s = String(start || '');
    return width === 'day' ? s.slice(0, 10) : s.slice(11, 16);
  }

  // -------------------------------------------------------------------------
  // Mix trend (catalog 3). The stacked metric is the token share: the S3
  // question is "am I routing work the way I think I am", and the ledger
  // carries the cost and session columns beside it. The payload carries both
  // readings, so the Abs/% toggle is a rendering and never a refetch.

  function trendModel(payload, mode, hidden) {
    const mix = (payload && payload.mix) || {};
    const buckets = mix.buckets || [];
    const hiddenSet = {};
    (hidden || []).forEach(function (f) { hiddenSet[f] = true; });
    const series = (mix.series || []).map(function (s) {
      return {
        family: s.family,
        other: !!s.other,
        hidden: !!hiddenSet[s.family],
        points: (s.points || []).map(function (p) {
          return {
            start: p.start,
            value: mode === 'abs' ? p.tokens : p.token_share_pct,
            point: p,
          };
        }),
      };
    });
    return {
      mode: mode === 'abs' ? 'abs' : 'pct',
      width: mix.bucket_width || '',
      buckets: buckets,
      series: series,
      visible: series.filter(function (s) { return !s.hidden; }),
      empty: !!mix.empty || buckets.length === 0,
      tokenUnknownRows: mix.token_unknown_rows || 0,
      rowsWithoutSession: mix.rows_without_session || 0,
    };
  }

  // pointTitle is the hover: the exact absolute count and all three shares,
  // so a stacked segment never stands for a number the owner cannot read.
  function pointTitle(family, p) {
    const point = p || {};
    return family + ' · ' + String(point.start || '') + ' · ' + countText(point.tokens) +
      ' tokens (' + pctText(point.token_share_pct) + ' of tokens, ' +
      pctText(point.cost_share_pct) + ' of known cost, ' +
      pctText(point.session_share_pct) + ' of sessions)';
  }

  // stackScale is the absolute mode's axis: the largest visible bucket total,
  // so a column's height is its own tokens over the biggest bucket's.
  function stackScale(model) {
    if (!model || model.mode !== 'abs') return 0;
    let max = 0;
    const n = (model.buckets || []).length;
    for (let i = 0; i < n; i++) {
      let total = 0;
      model.visible.forEach(function (s) {
        const v = s.points[i] ? s.points[i].value : null;
        if (!isNull(v)) total += Number(v);
      });
      if (total > max) max = total;
    }
    return max;
  }

  function renderTrend(doc, payload, opts) {
    const o = opts || {};
    const Provenance = o.Provenance;
    const model = trendModel(payload, o.mode, o.hidden);
    const section = el(doc, 'section', 'models-card');
    section.id = 'models-trend-card';
    section.appendChild(el(doc, 'h3', 'models-card-title', 'Mix trend'));
    section.appendChild(el(doc, 'p', 'models-note',
      'stacked ' + (model.mode === 'abs' ? 'tokens' : 'share of tokens') + ' per ' +
      (model.width || UNKNOWN) + ' bucket · legend toggles a series'));

    const legend = el(doc, 'div', 'models-legend');
    legend.setAttribute('role', 'group');
    legend.setAttribute('aria-label', 'Model series');
    model.series.forEach(function (s) {
      const btn = el(doc, 'button', 'models-legend-item' + (s.hidden ? ' models-legend-off' : ''),
        s.family + (s.other ? ' (Other)' : ''));
      btn.type = 'button';
      btn.setAttribute('aria-pressed', s.hidden ? 'false' : 'true');
      btn.setAttribute('data-models-series', s.family);
      btn.addEventListener('click', function () { if (o.onToggle) o.onToggle(s.family); });
      legend.appendChild(btn);
    });
    section.appendChild(legend);

    if (model.empty) {
      section.appendChild(el(doc, 'p', 'models-empty', EMPTY_LINE));
    } else {
      const chart = el(doc, 'div', 'models-trend-chart');
      chart.setAttribute('role', 'img');
      chart.setAttribute('aria-label', 'model mix over time');
      const max = stackScale(model);
      model.buckets.forEach(function (bucket, i) {
        const col = el(doc, 'div', 'models-bucket');
        col.setAttribute('data-models-bucket', bucket.start);
        const stack = el(doc, 'div', 'models-stack');
        model.visible.forEach(function (s) {
          const point = s.points[i];
          const value = point ? point.value : null;
          if (isNull(value) || Number(value) <= 0) return;
          const seg = el(doc, 'div', 'models-seg');
          const height = model.mode === 'abs'
            ? (max > 0 ? Math.max(1, Math.round((Number(value) / max) * 100)) : 0)
            : Math.max(1, Math.round(Number(value)));
          seg.style.height = height + '%';
          seg.title = pointTitle(s.family, point.point);
          stack.appendChild(seg);
        });
        col.appendChild(stack);
        col.appendChild(el(doc, 'span', 'models-bucket-label', bucketLabel(bucket.start, bucket.width || model.width)));
        chart.appendChild(col);
      });
      section.appendChild(chart);
    }

    const notes = [];
    // The derivation nulls every token share when any row's token family is
    // unknown (internal/derive/models.go's tokensKnown gate), so the note
    // states the whole column is unshown, not a partial exclusion.
    if (model.tokenUnknownRows) notes.push('token share unknown: ' + model.tokenUnknownRows + ' rows lack token fields (no share shown for any model)');
    if (model.rowsWithoutSession) notes.push(model.rowsWithoutSession + ' rows without a session key excluded from session share');
    if (notes.length) section.appendChild(el(doc, 'p', 'models-note', notes.join(' · ')));
    section.appendChild(panelProvenance(doc, payload, 'mix', o));
    return section;
  }

  // -------------------------------------------------------------------------
  // Model ledger (catalogs 3, 4, 5)

  function ledgerValue(row, col) {
    const r = row || {};
    switch (col) {
      case 'model': return r.family;
      case 'tokens': return isNull(r.tokens_pct) ? null : r.tokens_pct;
      case 'cost': return isNull(r.cost_pct) ? null : r.cost_pct;
      case 'sessions': return isNull(r.sessions_pct) ? null : r.sessions_pct;
      case 'rate': return r.effective && !isNull(r.effective.per_mtok) ? r.effective.per_mtok : null;
      case 'p50': return r.speed && !isNull(r.speed.p50) ? r.speed.p50 : null;
      case 'p90': return r.speed && !isNull(r.speed.p90) ? r.speed.p90 : null;
      default: return null;
    }
  }

  // ledgerModel sorts a copy: nulls (unknown share, insufficient n) always
  // sort last, ties by family ascending, so an unknown never outranks a
  // measured cell. The grain, its boundary and the thinking caveat come from
  // the rows' own speed cells; the surface renders exactly one grain.
  function ledgerModel(payload, sort, dir) {
    const rows = ((payload && payload.ledger) || []).slice();
    const col = LEDGER_COLUMNS.indexOf(sort) >= 0 ? sort : 'cost';
    const sign = dir === 'asc' ? 1 : -1;
    rows.sort(function (a, b) {
      if (col === 'model') return sign * String(a.family).localeCompare(String(b.family));
      const va = ledgerValue(a, col);
      const vb = ledgerValue(b, col);
      if (isNull(va) !== isNull(vb)) return isNull(va) ? 1 : -1;
      if (isNull(va)) return String(a.family).localeCompare(String(b.family));
      if (Number(va) !== Number(vb)) return sign * (Number(va) - Number(vb));
      return String(a.family).localeCompare(String(b.family));
    });
    const first = rows.length ? (rows[0].speed || {}) : {};
    return {
      rows: rows,
      sort: col,
      dir: dir === 'asc' ? 'asc' : 'desc',
      grain: first.grain || UNKNOWN,
      boundary: first.boundary || '',
      caveat: first.caveat || '',
      thinkingKnown: !!first.thinking_known,
      unsupported: (payload && payload.ledger || []).some(function (r) {
        return r.speed && r.speed.status === 'unsupported_legacy_completion_boundary';
      }),
    };
  }

  // bindCost is the one dollar-cell affordance: the hover is the shared
  // hoverLine over the payload's own components, the click the shared
  // explainBlock in the page's own panel. (Projects owns #explain-panel, so
  // the Models page names its own and reuses the component's content.)
  function showExplain(doc, opts, formula, components, nulls) {
    const Provenance = opts && opts.Provenance;
    if (!Provenance || !doc || !doc.getElementById) return;
    const panel = doc.getElementById('models-explain-panel');
    if (!panel) return;
    panel.textContent = '';
    panel.appendChild(Provenance.explainBlock({
      formula: formula,
      components: components || {},
      null_reasons: nulls || {},
    }, doc));
  }

  function bindCost(doc, cell, eff, opts) {
    const e = eff || {};
    const Provenance = opts && opts.Provenance;
    if (!Provenance) return cell;
    const components = { blended_usd: e.blended_usd, actual_usd: e.actual_usd, shadow_usd: e.shadow_usd };
    const nulls = {};
    if (!isNull(e.blended_usd) && isNull(e.shadow_usd)) nulls.shadow = 'no_subscription_usage';
    if (isNull(e.blended_usd) && e.null_reason) nulls.blended = e.null_reason;
    cell.title = Provenance.hoverLine(components, nulls);
    cell.addEventListener('click', function () {
      showExplain(doc, opts, 'blended = actual(metered) + shadow(subscription), disjoint usage', components, nulls);
    });
    return cell;
  }

  function sparkline(doc, values, width) {
    const wrap = el(doc, 'div', 'models-sparkline');
    let max = 0;
    (values || []).forEach(function (v) { if (!isNull(v) && Number(v) > max) max = Number(v); });
    (values || []).forEach(function (v) {
      const bar = el(doc, 'span', 'models-spark-bin');
      const height = isNull(v) || !max ? 0 : Math.max(1, Math.round((Number(v) / max) * 100));
      bar.style.height = height + '%';
      bar.title = isNull(v) ? 'no recorded output in this bucket' : '$' + Number(v).toPrecision(3) + ' per output token';
      wrap.appendChild(bar);
    });
    wrap.title = 'cost per output token per ' + (width || UNKNOWN) + ' bucket (shadow $ ÷ recorded output tokens)';
    return wrap;
  }

  function ledgerCell(doc, row, col, opts) {
    const td = el(doc, 'td', 'models-col-' + col);
    const share = function (v) { return el(doc, 'span', 'models-share', pctText(v)); };
    const muted = function (text) { return el(doc, 'span', 'muted', text); };
    switch (col) {
      case 'model':
        td.appendChild(el(doc, 'strong', '', row.family));
        td.appendChild(muted(' · ' + countText(row.rows) + ' rows'));
        break;
      case 'tokens':
        td.appendChild(share(row.tokens_pct));
        td.appendChild(muted(' · ' + (isNull(row.tokens) ? 'tokens unknown' : countText(row.tokens) + ' tokens')));
        break;
      case 'cost':
        td.appendChild(share(row.cost_pct));
        td.appendChild(muted(' · '));
        if (isNull(row.cost)) {
          td.appendChild(el(doc, 'span', 'models-unknown', 'rate unknown'));
        } else {
          const money = el(doc, 'span', 'models-cost', (opts.formatCost || String)(row.cost));
          bindCost(doc, money, row.effective, opts);
          td.appendChild(money);
        }
        break;
      case 'sessions':
        td.appendChild(share(row.sessions_pct));
        td.appendChild(muted(' · ' + countText(row.sessions) + ' sessions'));
        break;
      case 'rate':
        td.appendChild(el(doc, 'span', isNull(row.effective && row.effective.per_mtok) ? 'models-unknown' : 'models-rate',
          rateText(row.effective)));
        break;
      case 'p50':
      case 'p90': {
        const speed = row.speed || {};
        const insufficient = speed.insufficient_n || isNull(speed.p50);
        td.appendChild(el(doc, 'span', insufficient ? 'models-unknown' : 'models-speed', speedText(speed)));
        td.appendChild(muted(' · n=' + countText(speed.n)));
        break;
      }
      default:
        break;
    }
    return td;
  }

  function renderLedger(doc, payload, opts) {
    const o = opts || {};
    const model = ledgerModel(payload, o.sort, o.dir);
    const section = el(doc, 'section', 'models-card');
    section.id = 'models-ledger-card';
    section.appendChild(el(doc, 'h3', 'models-card-title', 'Model ledger'));
    section.appendChild(el(doc, 'p', 'models-note',
      'metered effective $/Mtok = blended (actual metered + subscription shadow) ÷ input+output+cache_read, repriced at the pinned card — not a bill'));

    const table = el(doc, 'table', 'data-table interactive models-ledger');
    const thead = el(doc, 'thead');
    const hrow = el(doc, 'tr');
    [
      ['model', 'Model'],
      ['tokens', 'Share of tokens'],
      ['cost', 'Share of known cost'],
      ['sessions', 'Share of sessions'],
      ['rate', 'Metered effective $/Mtok'],
      ['p50', 'Output tok/s p50'],
      ['p90', 'Output tok/s p90'],
    ].forEach(function (pair) {
      const th = el(doc, 'th', 'sortable', pair[1] + (model.sort === pair[0] ? (model.dir === 'asc' ? ' ▴' : ' ▾') : ''));
      th.setAttribute('data-models-sort', pair[0]);
      th.addEventListener('click', function () { if (o.onSort) o.onSort(pair[0]); });
      hrow.appendChild(th);
    });
    hrow.appendChild(el(doc, 'th', 'models-col-spark', 'Cost per output token'));
    thead.appendChild(hrow);
    table.appendChild(thead);

    const tbody = el(doc, 'tbody');
    const group = el(doc, 'tr', 'models-rowgroup');
    const groupCell = el(doc, 'th', 'models-rowgroup-cell',
      'output tok/s — grain ' + model.grain + (model.unsupported ? ' · ' + 'unsupported_legacy_completion_boundary' : ''));
    groupCell.setAttribute('colspan', '8');
    if (model.boundary) groupCell.appendChild(el(doc, 'span', 'models-note-inline', ' · ' + model.boundary));
    groupCell.appendChild(el(doc, 'span', 'models-note-inline',
      ' · one surface-wide grain, never merged · ' + (model.thinkingKnown ? 'thinking known' : 'thinking unknown')));
    group.appendChild(groupCell);
    tbody.appendChild(group);

    if (!model.rows.length) {
      const empty = el(doc, 'tr');
      empty.appendChild(el(doc, 'td', 'text-center', EMPTY_LINE));
      tbody.appendChild(empty);
    }
    model.rows.forEach(function (row) {
      const tr = el(doc, 'tr', 'models-ledger-row');
      tr.setAttribute('data-model', row.family);
      LEDGER_COLUMNS.forEach(function (col) {
        tr.appendChild(ledgerCell(doc, row, col, o));
      });
      const spark = el(doc, 'td', 'models-col-spark');
      spark.appendChild(sparkline(doc, row.sparkline, (payload && payload.bucket_width) || UNKNOWN));
      tr.appendChild(spark);
      tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    section.appendChild(table);

    const cfBox = renderCounterfactuals(doc, payload, o);
    if (cfBox) section.appendChild(cfBox);

    const readiness = renderReadiness(doc, payload, o);
    if (readiness) section.appendChild(readiness);
    section.appendChild(panelProvenance(doc, payload, 'ledger', o, 'grain default: most-populated, surface-wide'));
    return section;
  }

  // -------------------------------------------------------------------------
  // Counterfactual reprice picker & toggle (S12)

  function renderCounterfactuals(doc, payload, opts) {
    const o = opts || {};
    const cf = payload && payload.counterfactuals;
    if (!cf || (!cf.baseline_card && !(cf.candidates && cf.candidates.length))) return null;
    const candidates = cf.candidates || [];
    let open = o.counterfactualOpen !== false;
    let selected = o.counterfactualCard || (candidates[0] && candidates[0].card_version) || '';

    const wrap = el(doc, 'div', 'models-counterfactual');
    wrap.setAttribute('data-models-counterfactual', '');

    const bar = el(doc, 'div', 'models-cf-bar');
    const toggle = el(doc, 'button', 'models-cf-toggle', 'Counterfactual reprice');
    toggle.type = 'button';
    toggle.setAttribute('aria-pressed', open ? 'true' : 'false');
    bar.appendChild(toggle);

    const select = el(doc, 'select', 'models-cf-select');
    select.setAttribute('aria-label', 'Counterfactual candidate card');
    candidates.forEach(function (c) {
      const opt = el(doc, 'option', '', c.card_version + (c.route ? ' (' + c.route + ')' : ''));
      opt.value = c.card_version;
      if (c.card_version === selected) opt.selected = true;
      select.appendChild(opt);
    });
    if (candidates.length) bar.appendChild(select);
    wrap.appendChild(bar);

    const body = el(doc, 'div', 'models-cf-body');
    function drawBody() {
      body.textContent = '';
      if (!open) return;
      const parity = isNull(cf.parity_cache_hit_rate)
        ? UNKNOWN
        : (Number(cf.parity_cache_hit_rate) * 100).toFixed(1) + '%';
      body.appendChild(el(doc, 'p', 'models-note',
        'baseline ' + (cf.baseline_card || UNKNOWN) + ' · parity cache hit ' + parity +
        (cf.parity_basis ? ' (' + cf.parity_basis + ')' : '')));
      const cand = candidates.filter(function (c) { return c.card_version === selected; })[0] || candidates[0];
      if (!cand) {
        body.appendChild(el(doc, 'p', 'models-empty', 'No candidate rate cards available.'));
        return;
      }
      const row = el(doc, 'div', 'models-cf-result');
      row.setAttribute('data-cf-card', cand.card_version);
      if (cand.null_reason) {
        const unpriced = (cand.unpriced_fields && cand.unpriced_fields.length)
          ? ' · unpriced: ' + cand.unpriced_fields.join(', ')
          : '';
        const msg = el(doc, 'span', 'models-unknown',
          cand.card_version + ': ' + UNKNOWN + ' (' + cand.null_reason + ')' + unpriced);
        msg.title = 'counterfactual unknown: ' + cand.null_reason + unpriced;
        row.appendChild(msg);
      } else {
        const fmt = o.formatCost || String;
        const delta = isNull(cand.active_vs_baseline_pct)
          ? UNKNOWN
          : (Number(cand.active_vs_baseline_pct) >= 0 ? '+' : '') + Number(cand.active_vs_baseline_pct).toFixed(1) + '% active vs baseline';
        const val = el(doc, 'span', 'models-cf-value',
          cand.card_version + ': ' + fmt(cand.total_cost_usd) +
          ' (active ' + fmt(cand.active_cost_usd) + ', cache ' + fmt(cand.cache_cost_usd) + ') · ' +
          (isNull(cand.blended_per_m_usd) ? UNKNOWN : '$' + Number(cand.blended_per_m_usd).toFixed(3) + '/Mtok') +
          ' · ' + delta);
        const components = {
          blended_usd: cand.total_cost_usd,
          actual_usd: cand.active_cost_usd,
          shadow_usd: cand.cache_cost_usd,
        };
        val.title = 'parity cache ' + parity + ' · baseline ' + (cf.baseline_card || UNKNOWN) + ' vs ' + cand.card_version;
        val.addEventListener('click', function () {
          showExplain(doc, o,
            'counterfactual = active_tokens(uncached_at_parity + output) + cache_read_at_parity (' + cand.card_version + ')',
            components, {});
        });
        row.appendChild(val);
      }
      body.appendChild(row);
    }

    toggle.addEventListener('click', function () {
      open = !open;
      toggle.setAttribute('aria-pressed', open ? 'true' : 'false');
      drawBody();
    });
    select.addEventListener('change', function () {
      selected = select.value;
      drawBody();
    });
    drawBody();
    wrap.appendChild(body);
    return wrap;
  }

  // -------------------------------------------------------------------------
  // Waste ranking (PA-3)

  function wasteCaption(payload) {
    const w = (payload && payload.waste) || {};
    const floor = isNull(w.floor_tokens) ? UNKNOWN : Number(w.floor_tokens).toLocaleString('en-US');
    const sense = w.sense === 'actual' ? 'actual $ (metered)' : 'shadow $ (subscription)';
    return 'Sessions ranked by ' + sense + ' per output token · output floor ' + floor +
      ' tokens · ' + CACHE_WRITE_LINE;
  }

  function renderWaste(doc, payload, opts) {
    const o = opts || {};
    const w = (payload && payload.waste) || {};
    const section = el(doc, 'section', 'models-card');
    section.id = 'models-waste-card';
    section.appendChild(el(doc, 'h3', 'models-card-title', 'Waste ranking'));
    section.appendChild(el(doc, 'p', 'models-caption', wasteCaption(payload)));

    const rows = w.rows || [];
    if (!rows.length) {
      // An empty ranking is not "no session cleared the floor": sessions the
      // ranking could not price or could not count are dropped from it, and
      // the empty line must name which reason emptied it.
      let empty = 'No sessions above the output floor in window.';
      if (w.cost_unknown > 0) {
        empty = 'No ranked sessions: ' + w.cost_unknown + ' above-floor sessions have unknown cost.';
      } else if (w.output_unknown > 0) {
        empty = 'No ranked sessions: ' + w.output_unknown + ' sessions have unknown output tokens.';
      }
      section.appendChild(el(doc, 'p', 'models-empty', empty));
    } else {
      const table = el(doc, 'table', 'data-table interactive models-waste');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Model', 'Project', 'Output tokens', 'Cost', 'Cost / output token', 'Sense'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      rows.forEach(function (row) {
        const tr = el(doc, 'tr', 'models-waste-row');
        tr.setAttribute('data-session-key', row.key);
        tr.tabIndex = 0;
        tr.appendChild(el(doc, 'td', '', row.model || UNKNOWN));
        const project = el(doc, 'td');
        const link = el(doc, 'a', 'models-waste-link', row.project || UNKNOWN);
        // The row's key is the session the waste rank named: the link lands
        // on that detail, not on a list the reader must search.
        link.href = o.UrlState && o.scope
          ? (row.key ? o.UrlState.encodeScope('sessions/' + row.key, o.scope) : o.UrlState.encodeScope('sessions', o.scope))
          : '#/sessions';
        project.appendChild(link);
        tr.appendChild(project);
        tr.appendChild(el(doc, 'td', '', countText(row.output_tokens)));
        const cost = el(doc, 'td', '', (o.formatCost || String)(row.cost));
        cost.title = (row.sense === 'actual' ? 'actual (metered) $' : 'shadow (subscription) $');
        tr.appendChild(cost);
        tr.appendChild(el(doc, 'td', '', isNull(row.cost_per_output) ? UNKNOWN : '$' + Number(row.cost_per_output).toPrecision(3)));
        tr.appendChild(el(doc, 'td', '', row.sense || UNKNOWN));
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      section.appendChild(table);
    }

    const counts = [];
    if (w.below_floor) counts.push(w.below_floor + ' sessions below the output floor (not listed)');
    if (w.cost_unknown) counts.push(w.cost_unknown + ' sessions with unknown cost (excluded)');
    if (w.rows_without_session) counts.push(w.rows_without_session + ' rows without a session key (excluded)');
    if (counts.length) section.appendChild(el(doc, 'p', 'models-note', counts.join(' · ')));

    const readiness = renderReadiness(doc, payload, o);
    if (readiness) section.appendChild(readiness);
    section.appendChild(panelProvenance(doc, payload, 'waste', o));
    return section;
  }

  // -------------------------------------------------------------------------
  // Provider choice (catalog 9)

  function bandLayout(payload) {
    const p = (payload && payload.providers) || {};
    const w = (payload && payload.window) || {};
    const start = Date.parse(w.since);
    const end = Date.parse(w.as_of);
    if (!isFinite(start) || !isFinite(end) || end <= start) return [];
    return (p.bands || []).map(function (b) {
      const bs = b.since ? Date.parse(b.since) : start;
      const be = b.until ? Date.parse(b.until) : end;
      const left = Math.max(0, Math.min(100, ((bs - start) / (end - start)) * 100));
      const right = Math.max(0, Math.min(100, ((be - start) / (end - start)) * 100));
      return {
        slug: b.slug, label: b.label || b.slug,
        left: left, width: Math.max(0, right - left),
        since: b.since || '', until: b.until || '',
      };
    });
  }

  function scheduleExposureFor(payload, providerRow) {
    if (providerRow && providerRow.peak_schedule) return providerRow.peak_schedule;
    const list = (payload && payload.peak_schedule_exposures) || [];
    for (let i = 0; i < list.length; i++) {
      if (list[i].provider === (providerRow && providerRow.provider)) return list[i];
    }
    return null;
  }

  function renderScheduleBadge(doc, exp, opts) {
    if (!exp) return null;
    const label = exp.exposed
      ? 'peak trap · ' + (isNull(exp.peak_share_pct) ? UNKNOWN : Number(exp.peak_share_pct).toFixed(1) + '%') +
        ' (' + exp.peak_count + '/' + exp.total_timestamps + ')'
      : (exp.has_windowed_schedule ? 'off-peak · 0%' : 'flat 24/7');
    const cls = 'models-schedule-badge ' +
      (exp.exposed ? 'models-schedule-trap' : (exp.has_windowed_schedule ? 'models-schedule-offpeak' : 'models-schedule-flat'));
    const badge = el(doc, 'button', cls, label);
    badge.type = 'button';
    badge.setAttribute('data-schedule-provider', exp.provider || '');
    const ruleDesc = (exp.rule && exp.rule.description) || 'schedule';
    badge.title = (exp.provider || UNKNOWN) + ': ' + ruleDesc + ' · ' +
      exp.peak_count + '/' + exp.total_timestamps + ' in peak' +
      (exp.latest_peak_time ? ' · latest ' + exp.latest_peak_time : '');
    badge.addEventListener('click', function () {
      showExplain(doc, opts,
        'peak_share = peak_requests / total_timestamped_requests (' + ruleDesc + ')',
        { blended_usd: exp.peak_share_pct },
        exp.peak_share_pct === null || exp.peak_share_pct === undefined ? { blended: 'no_timestamps' } : {});
    });
    return badge;
  }

  function renderEndpointHealth(doc, payload, opts) {
    const o = opts || {};
    const eh = payload && payload.endpoint_health;
    if (!eh || (!eh.grain && !(eh.rows && eh.rows.length) && !eh.status)) return null;
    let open = o.healthOpen !== false;
    const wrap = el(doc, 'div', 'models-endpoint-health');
    wrap.setAttribute('data-models-endpoint-health', '');

    const bar = el(doc, 'div', 'models-health-bar');
    const toggle = el(doc, 'button', 'models-health-toggle', 'Endpoint health & queue-vs-decode');
    toggle.type = 'button';
    toggle.setAttribute('aria-pressed', open ? 'true' : 'false');
    bar.appendChild(toggle);
    bar.appendChild(el(doc, 'span', 'models-note',
      'grain ' + (eh.grain || UNKNOWN) + ' · one grain, never pooled'));
    wrap.appendChild(bar);

    const body = el(doc, 'div', 'models-health-body');
    function drawBody() {
      body.textContent = '';
      if (!open) return;
      if (eh.caveat || eh.reason) {
        body.appendChild(el(doc, 'p', 'models-note', eh.caveat || eh.reason));
      }
      const rows = eh.rows || [];
      if (!rows.length) {
        body.appendChild(el(doc, 'p', 'models-empty', 'No endpoint health rows on this grain.'));
        return;
      }
      const table = el(doc, 'table', 'data-table interactive models-health-table');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Model / Provider', 'Uptime', 'Queue stalls (TTFT >60s)', 'TTFT p50 / p90', 'Decode tok/s (base → deep)', 'Status'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      rows.forEach(function (r) {
        const tr = el(doc, 'tr', 'models-health-row');
        tr.setAttribute('data-health-provider', r.provider || '');
        const grain = r.grain || eh.grain || UNKNOWN;
        tr.title = 'grain=' + grain + ' · n=' + countText(r.n) + ' · timed=' + countText(r.n_timed) +
          ' · gen_ms/tok=' + (isNull(r.decode_gen_ms_per_tok_p50) ? UNKNOWN : Number(r.decode_gen_ms_per_tok_p50).toFixed(2)) +
          (r.deep_context_bin ? ' · deep_bin=' + r.deep_context_bin : '');
        tr.addEventListener('click', function () {
          showExplain(doc, o,
            'queue stall (TTFT >60s) separated from decode bandwidth on grain=' + grain,
            { blended_usd: r.ttft_p50_ms, actual_usd: r.baseline_tok_s, shadow_usd: r.deep_context_tok_s },
            r.insufficient_n ? { blended: 'insufficient_n' } : {});
        });
        tr.appendChild(el(doc, 'td', '', (r.model_family || UNKNOWN) + ' · ' + (r.provider || UNKNOWN)));
        tr.appendChild(el(doc, 'td', '', pctText(r.uptime_pct)));
        tr.appendChild(el(doc, 'td', '', r.queue_stall_count > 0
          ? r.queue_stall_count + ' (' + pctText(r.queue_stall_pct) + ')'
          : '0'));
        const ttftCell = (r.insufficient_n || isNull(r.ttft_p50_ms))
          ? 'timing n/a (' + grain + ')'
          : Number(r.ttft_p50_ms).toFixed(0) + ' / ' + (isNull(r.ttft_p90_ms) ? UNKNOWN : Number(r.ttft_p90_ms).toFixed(0)) + ' ms';
        tr.appendChild(el(doc, 'td', '', ttftCell));
        const decodeCell = (r.insufficient_n || isNull(r.baseline_tok_s))
          ? INSUFFICIENT
          : Number(r.baseline_tok_s).toFixed(1) + ' → ' +
            (isNull(r.deep_context_tok_s) ? UNKNOWN : Number(r.deep_context_tok_s).toFixed(1)) + ' tok/s' +
            (isNull(r.decode_ratio) ? '' : ' (' + Number(r.decode_ratio).toFixed(2) + '×)');
        tr.appendChild(el(doc, 'td', '', decodeCell));
        const status = r.decode_degraded ? 'decode degraded' : (r.queue_stall_count > 0 ? 'queue stall' : 'ok');
        tr.appendChild(el(doc, 'td', '', status));
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      body.appendChild(table);
    }

    toggle.addEventListener('click', function () {
      open = !open;
      toggle.setAttribute('aria-pressed', open ? 'true' : 'false');
      drawBody();
    });
    drawBody();
    wrap.appendChild(body);
    return wrap;
  }

  function renderProviders(doc, payload, opts) {
    const o = opts || {};
    const p = (payload && payload.providers) || {};
    const section = el(doc, 'section', 'models-card');
    section.id = 'models-providers-card';
    section.appendChild(el(doc, 'h3', 'models-card-title', 'Provider choice'));
    section.appendChild(el(doc, 'p', 'models-note',
      'share of generations and tokens (day precision) and the shadow-cost consequence of the choice'));

    const bands = bandLayout(payload);
    if (bands.length) {
      const strip = el(doc, 'div', 'models-bands');
      strip.setAttribute('role', 'group');
      strip.setAttribute('aria-label', 'Tag bands');
      bands.forEach(function (b) {
        const band = el(doc, 'button', 'models-band', b.label);
        band.type = 'button';
        band.style.left = b.left.toFixed(2) + '%';
        band.style.width = b.width.toFixed(2) + '%';
        band.title = 'tag ' + b.slug + (b.since ? ' · ' + b.since : '') + (b.until ? ' → ' + b.until : ' → open');
        band.addEventListener('click', function () { if (o.onTag) o.onTag(b.slug); });
        strip.appendChild(band);
      });
      section.appendChild(strip);
    }

    const rows = p.rows || [];
    const hasSchedules = rows.some(function (r) { return !!scheduleExposureFor(payload, r); });
    if (!rows.length) {
      const why = p.omitted ? ' (' + p.omitted + ')' : '';
      section.appendChild(el(doc, 'p', 'models-empty', 'No provider generations in window' + why + '.'));
    } else {
      const table = el(doc, 'table', 'data-table interactive models-providers');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      const cols = ['Provider', 'Share of generations', 'Share of tokens', 'Effective $/Mtok', 'Cost consequence', 'Floor adherence'];
      if (hasSchedules) cols.push('Schedule');
      cols.forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      rows.forEach(function (row) {
        const tr = el(doc, 'tr', 'models-provider-row');
        tr.setAttribute('data-provider', row.provider);
        tr.tabIndex = 0;
        const name = el(doc, 'td');
        const btn = el(doc, 'button', 'models-provider-link', row.provider);
        btn.type = 'button';
        btn.addEventListener('click', function () { if (o.onProvider) o.onProvider(row.provider); });
        name.appendChild(btn);
        tr.appendChild(name);
        tr.appendChild(el(doc, 'td', '', pctText(row.generation_share_pct) + ' · ' + countText(row.generations) + ' gens'));
        tr.appendChild(el(doc, 'td', '', pctText(row.token_share_pct) + ' · ' + countText(row.tokens) + ' tokens'));
        tr.appendChild(el(doc, 'td', isNull(row.effective && row.effective.per_mtok) ? 'models-unknown' : 'models-rate',
          rateText(row.effective)));
        tr.appendChild(el(doc, 'td', isNull(row.cost_consequence_usd) ? 'models-unknown' : 'models-cost',
          isNull(row.cost_consequence_usd) ? UNKNOWN + (row.null_reason ? ' (' + row.null_reason + ')' : '') : (o.formatCost || String)(row.cost_consequence_usd)));
        tr.appendChild(el(doc, 'td', '', isNull(row.adherence_rate) ? 'n/a · ' + countText(row.floor_requests) + ' floor requests'
          : Number(row.adherence_rate * 100).toFixed(1) + '% of ' + countText(row.floor_requests) + ' floor requests'));
        if (hasSchedules) {
          const schedCell = el(doc, 'td', 'models-col-schedule');
          const badge = renderScheduleBadge(doc, scheduleExposureFor(payload, row), o);
          if (badge) schedCell.appendChild(badge);
          tr.appendChild(schedCell);
        }
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      section.appendChild(table);
    }

    if (!rows.length && payload && payload.peak_schedule_exposures && payload.peak_schedule_exposures.length) {
      const schedWrap = el(doc, 'div', 'models-schedule-list');
      payload.peak_schedule_exposures.forEach(function (exp) {
        const b = renderScheduleBadge(doc, exp, o);
        if (b) schedWrap.appendChild(b);
      });
      section.appendChild(schedWrap);
    }

    const healthBox = renderEndpointHealth(doc, payload, o);
    if (healthBox) section.appendChild(healthBox);

    section.appendChild(el(doc, 'p', 'models-note',
      'adherence ' + (p.adherence_text || 'n/a') + (p.floor_requests ? '' : ' · n/a at zero floor requests, never 100%')));
    if (p.caveat) section.appendChild(el(doc, 'p', 'models-caveat', p.caveat));
    const cache = el(doc, 'a', 'models-link', 'switches and flapping → Cache');
    cache.href = o.UrlState ? o.UrlState.encodeScope('cache', o.scope || {}) : '#/cache';
    section.appendChild(cache);
    section.appendChild(panelProvenance(doc, payload, 'providers', o, p.caveat));
    return section;
  }

  // -------------------------------------------------------------------------
  // Readiness slot: a state, never a number, never a collapsible.

  function readinessText(payload) {
    const r = (payload && payload.readiness) || {};
    if (!r || r.claimable) {
      return { claimable: true, field: '', n: null, text: '', action: '', compare: '' };
    }
    return {
      claimable: false,
      field: r.field || UNKNOWN,
      n: isNull(r.n) ? null : r.n,
      text: r.text || ('No head-to-head: ' + (r.field || UNKNOWN)),
      action: r.action || '',
      compare: r.compare || '',
    };
  }

  function renderReadiness(doc, payload, opts) {
    const o = opts || {};
    const r = readinessText(payload);
    if (r.claimable) return null;
    const box = el(doc, 'div', 'models-readiness');
    box.setAttribute('role', 'note');
    box.setAttribute('data-models-readiness', r.field);
    box.appendChild(el(doc, 'p', 'models-readiness-text', r.text));
    if (r.compare) {
      const link = el(doc, 'div', 'agent-link');
      const code = el(doc, 'code', 'agent-link-cli', r.compare);
      link.appendChild(code);
      const copy = el(doc, 'button', 'agent-link-copy', 'copy');
      copy.type = 'button';
      copy.addEventListener('click', function () {
        if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(r.compare);
      });
      link.appendChild(copy);
      box.appendChild(link);
    }
    return box;
  }

  // -------------------------------------------------------------------------
  // Shared card footer: the R0 provenance line plus the panel's own command,
  // verbatim from payload.sources (the server built it; JS never invents one).

  function panelProvenance(doc, payload, panel, opts, note) {
    const o = opts || {};
    const wrap = el(doc, 'div', 'models-provenance');
    const Provenance = o.Provenance;
    if (Provenance) {
      wrap.appendChild(Provenance.line(o.envelope || { data: payload }, payload || {}, doc, o.now || new Date()));
    }
    if (note) wrap.appendChild(el(doc, 'span', 'models-note', ' · ' + note));
    const src = payload && payload.sources && payload.sources[panel];
    if (src && src.cli) {
      const code = el(doc, 'code', 'models-source', src.cli);
      code.title = src.endpoint || '';
      wrap.appendChild(code);
    }
    return wrap;
  }

  // render mounts the one page in the design's order: trend, ledger, waste,
  // providers. The readiness slot renders inside the ledger and below the
  // waste ranking, in the answer area, never as a banner.
  function render(container, payload, opts) {
    const o = opts || {};
    const doc = o.document || (typeof document !== 'undefined' ? document : null);
    if (!container || !doc) return;
    container.innerHTML = '';
    container.appendChild(renderTrend(doc, payload, o));
    container.appendChild(renderLedger(doc, payload, o));
    container.appendChild(renderWaste(doc, payload, o));
    container.appendChild(renderProviders(doc, payload, o));
  }

  return {
    EMPTY_LINE: EMPTY_LINE,
    UNKNOWN: UNKNOWN,
    INSUFFICIENT: INSUFFICIENT,
    LEDGER_COLUMNS: LEDGER_COLUMNS,
    CACHE_WRITE_LINE: CACHE_WRITE_LINE,
    trendModel: trendModel,
    pointTitle: pointTitle,
    stackScale: stackScale,
    renderTrend: renderTrend,
    ledgerValue: ledgerValue,
    ledgerModel: ledgerModel,
    rateText: rateText,
    speedText: speedText,
    renderLedger: renderLedger,
    wasteCaption: wasteCaption,
    renderWaste: renderWaste,
    bandLayout: bandLayout,
    renderProviders: renderProviders,
    readinessText: readinessText,
    renderReadiness: renderReadiness,
    render: render,
  };
});
