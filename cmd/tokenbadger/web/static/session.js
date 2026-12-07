// Session list and detail renderers (R5, S7's shared drill target). Every
// number comes from GET /api/v1/sessions (the list) and
// GET /api/v1/sessions/<key> (the detail): this file formats payload fields
// and never prices, sums or re-ranks anything.
//
// The detail is vitals only — no prompt, response, transcript, body or path —
// and the session identity is the payload's hashed key, carried in the URL as
// a path tail (#/sessions/<key>, PA-R5-1).
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in the node suites), so the shipped source is the tested
// source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.SessionView = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const LIST_EMPTY = 'No sessions in window.';
  const TIMELINE_EMPTY = 'No per-request vitals on this grain in window.';
  const UNKNOWN = 'unknown';
  const COST_UNKNOWN = 'cost unknown';

  function el(doc, tag, className, text) {
    const node = doc.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function isNull(v) { return v === null || v === undefined; }

  function countText(v) {
    return isNull(v) ? UNKNOWN : Number(v).toLocaleString('en-US');
  }

  function pctText(v) {
    return isNull(v) ? UNKNOWN : Number(v).toFixed(1) + '%';
  }

  function costText(cost, fmt) {
    const c = cost || {};
    if (!isNull(c.blended_usd)) return (fmt || String)(c.blended_usd);
    return c.null_reason ? COST_UNKNOWN + ' (' + c.null_reason + ')' : COST_UNKNOWN;
  }

  function tokenText(tokens) {
    const t = tokens || {};
    return 'in ' + countText(t.input) + ' · out ' + countText(t.output) +
      ' · cache r/w ' + countText(t.cache_read) + '/' + countText(t.cache_write) +
      ' · reasoning ' + countText(t.reasoning) +
      ' · total ' + countText(t.total);
  }

  function modelsText(models) {
    const list = (models || []).filter(Boolean);
    return list.length ? list.join(', ') : UNKNOWN;
  }

  function windowText(header) {
    const h = header || {};
    if (!h.started && !h.ended) return UNKNOWN;
    return (h.started || UNKNOWN) + ' – ' + (h.ended || UNKNOWN);
  }

  function clock(iso) {
    if (!iso) return UNKNOWN;
    const d = new Date(iso);
    if (isNaN(d.getTime())) return UNKNOWN;
    return String(iso).slice(11, 16) || UNKNOWN;
  }

  // detailHref is the one spelling of a session detail link: the key is the
  // path tail and the arrival scope is the page's own, so the detail renders
  // the window the outlier did.
  function detailHref(key, scope, UrlState, params) {
    if (!key || !UrlState) return '#/sessions';
    return UrlState.encodePage('sessions/' + key, scope || {}, params || {});
  }

  // listHref is the scope-only link (no key): the drill's middle step.
  function listHref(scope, UrlState, params) {
    if (!UrlState) return '#/sessions';
    return UrlState.encodePage('sessions', scope || {}, params || {});
  }

  // listRows is the list's rows: the payload already ranked them by blended
  // cost (unknown last), so this only formats.
  function listRows(payload, opts) {
    const o = opts || {};
    return ((payload && payload.rows) || []).map(function (row) {
      return {
        key: row.session_key || '',
        project: row.project || UNKNOWN,
        models: modelsText(row.models),
        started: row.started || UNKNOWN,
        tokens: isNull(row.tokens) ? null : Number(row.tokens),
        cost: isNull(row.cost && row.cost.blended_usd) ? null : Number(row.cost.blended_usd),
        outcome: row.outcome || UNKNOWN,
        text_project: row.project || UNKNOWN,
        text_models: modelsText(row.models),
        text_started: row.started || UNKNOWN,
        text_tokens: countText(row.tokens),
        text_cost: costText(row.cost, o.formatCost),
        text_outcome: row.outcome || UNKNOWN,
        href: detailHref(row.session_key, o.scope, o.UrlState, o.arrivalParams),
      };
    });
  }

  // sortList orders the rows the payload ranked. Cost pins unknown rows below
  // known ones; the payload's own order is the tie-break, never re-ranked.
  function sortList(rows, col, dir) {
    const copy = (rows || []).slice();
    const sign = dir === 'asc' ? 1 : -1;
    copy.sort(function (a, b) {
      if (col === 'project' || col === 'started' || col === 'outcome' || col === 'session') {
        const av = String(a[col === 'session' ? 'key' : col] || '');
        const bv = String(b[col === 'session' ? 'key' : col] || '');
        return av < bv ? -sign : av > bv ? sign : 0;
      }
      const av = a[col], bv = b[col];
      if (isNull(av) && isNull(bv)) return 0;
      if (isNull(av)) return 1;
      if (isNull(bv)) return -1;
      return av === bv ? 0 : (av < bv ? -sign : sign);
    });
    return copy;
  }

  function atChip(doc, payload) {
    const at = payload && payload.at;
    if (!at) return null;
    const chip = el(doc, 'span', 'session-at-chip', 'active at ' + clock(at));
    chip.setAttribute('data-session-at', at);
    const clear = el(doc, 'button', 'session-at-clear', '\u2715');
    clear.type = 'button';
    clear.setAttribute('aria-label', 'clear the at filter');
    chip.appendChild(clear);
    return chip;
  }

  function renderList(container, payload, opts) {
    const o = opts || {};
    const doc = o.document;
    if (!container || !doc) return;
    const p = payload || {};
    container.innerHTML = '';
    const head = el(doc, 'div', 'session-list-head');
    head.appendChild(el(doc, 'h3', 'session-section-title', 'Sessions'));
    head.appendChild(el(doc, 'p', 'session-section-desc', 'one row per session, ranked by blended cost; a row opens the session detail'));
    const chip = atChip(doc, p);
    if (chip) head.appendChild(chip);
    container.appendChild(head);
    const rows = listRows(p, o);
    if (!rows.length) {
      container.appendChild(el(doc, 'p', 'session-empty', LIST_EMPTY));
      return;
    }
    const table = el(doc, 'table', 'data-table interactive session-table');
    const thead = el(doc, 'thead');
    const hrow = el(doc, 'tr');
    [['session', 'Session'], ['project', 'Project'], ['models', 'Model(s)'], ['started', 'Started'], ['tokens', 'Tokens'], ['cost', 'Blended cost'], ['outcome', 'Outcome']].forEach(function (col) {
      const th = el(doc, 'th', 'sortable', col[1]);
      th.setAttribute('data-session-sort', col[0]);
      hrow.appendChild(th);
    });
    thead.appendChild(hrow);
    table.appendChild(thead);
    const tbody = el(doc, 'tbody');
    tbody.setAttribute('data-session-list-body', '');
    sortList(rows, o.sort || 'cost', o.dir || 'desc').forEach(function (row) {
      const tr = el(doc, 'tr', 'session-row');
      tr.setAttribute('data-session-key', row.key);
      const keyCell = el(doc, 'td');
      const link = el(doc, 'a', 'session-row-link', row.key);
      link.href = row.href;
      keyCell.appendChild(link);
      tr.appendChild(keyCell);
      [row.text_project, row.text_models, row.text_started, row.text_tokens, row.text_cost, row.text_outcome].forEach(function (v) {
        tr.appendChild(el(doc, 'td', '', v));
      });
      tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    container.appendChild(table);
    const omitted = Number(p.rows_without_session || 0);
    if (omitted > 0) {
      container.appendChild(el(doc, 'p', 'session-note', omitted + ' row(s) without a session key (excluded)'));
    }
    if (o.onSort) {
      Array.prototype.forEach.call(hrow.children, function (th) {
        th.addEventListener('click', function () { o.onSort(th.getAttribute('data-session-sort')); });
      });
    }
  }

  // headerCells is the detail's vitals line: project, model(s), window, tokens
  // by type, the one cache split, and the blended dollar with its two
  // labelled components.
  function headerCells(payload, opts) {
    const h = (payload && payload.header) || {};
    const cache = h.cache || {};
    const cells = [
      { key: 'project', label: 'Project', value: h.project || UNKNOWN },
      { key: 'models', label: 'Model(s)', value: modelsText(h.models) },
      { key: 'window', label: 'Window', value: windowText(h) },
      { key: 'tokens', label: 'Tokens', value: tokenText(h.tokens) },
      {
        key: 'cache',
        label: 'Cache split',
        value: 'cached ' + countText(cache.cached) + ' / input ' + countText(cache.input) +
          ' · rate ' + pctText(cache.pct),
        note: (cache.denominator || UNKNOWN) + ' · ' + Number(cache.units || 0) + ' observations' +
          (cache.null_reason ? ' · ' + cache.null_reason : ''),
      },
      {
        key: 'cost',
        label: 'Blended cost',
        value: costText(h.cost, (opts && opts.formatCost)),
        note: 'actual ' + costText({ blended_usd: (h.cost || {}).actual_usd }, (opts && opts.formatCost)) +
          ' + shadow ' + costText({ blended_usd: (h.cost || {}).shadow_usd }, (opts && opts.formatCost)) +
          ' · ' + (h.grain || UNKNOWN) + ' · ' + Number(h.rows || 0) + ' rows',
      },
    ];
    return cells;
  }

  // timelineGroups keeps one group per grain: two grains are two timing
  // boundaries and are never merged into one list. A row with no timing on
  // its grain prints `timing n/a (grain)` from its own payload reason.
  function timelineGroups(payload) {
    const rows = (payload && payload.requests) || [];
    const order = [];
    const groups = {};
    rows.forEach(function (row) {
      const grain = row.grain || UNKNOWN;
      if (!groups[grain]) {
        groups[grain] = [];
        order.push(grain);
      }
      groups[grain].push({
        time: row.time || '',
        model: row.model || UNKNOWN,
        provider: row.provider || UNKNOWN,
        tokens: isNull(row.tokens) ? null : Number(row.tokens),
        cache_read: isNull(row.cache_read) ? null : Number(row.cache_read),
        completed_ms: isNull(row.completed_ms) ? null : Number(row.completed_ms),
        grain: grain,
        timing_na_reason: row.timing_na_reason || '',
        ttft_ms: isNull(row.ttft_ms) ? null : Number(row.ttft_ms),
        decode_ms: isNull(row.decode_ms) ? null : Number(row.decode_ms),
        decode_rate_tok_s: isNull(row.decode_rate_tok_s) ? null : Number(row.decode_rate_tok_s),
        queue_stall: !!row.queue_stall,
        compaction_prefix_break: !!row.compaction_prefix_break,
        compaction_classification: row.compaction_classification || '',
        cold_prefill_tokens: isNull(row.cold_prefill_tokens) ? null : Number(row.cold_prefill_tokens),
        compaction_latency_cost_ms: isNull(row.compaction_latency_cost_ms) ? null : Number(row.compaction_latency_cost_ms),
        text_time: row.time || UNKNOWN,
        text_model: row.model || UNKNOWN,
        text_provider: row.provider || UNKNOWN,
        text_tokens: countText(row.tokens),
        text_cache: countText(row.cache_read),
        text_timing: isNull(row.completed_ms)
          ? 'timing n/a (' + (row.timing_na_reason || UNKNOWN) + ')'
          : Number(row.completed_ms).toFixed(0) + ' ms',
        text_vitals: (isNull(row.ttft_ms) && isNull(row.decode_ms))
          ? 'vitals n/a (' + (row.timing_na_reason || grain) + ')'
          : 'TTFT ' + (isNull(row.ttft_ms) ? UNKNOWN : Number(row.ttft_ms).toFixed(0) + ' ms') +
            (row.queue_stall ? ' [queue stall]' : '') +
            ' · decode ' + (isNull(row.decode_ms) ? UNKNOWN : Number(row.decode_ms).toFixed(0) + ' ms') +
            (isNull(row.decode_rate_tok_s) ? '' : ' (' + Number(row.decode_rate_tok_s).toFixed(1) + ' tok/s)'),
        text_warning: (function () {
          const w = [];
          if (row.queue_stall) w.push('queue stall (TTFT >60s)');
          if (row.compaction_prefix_break) {
            w.push('compaction cold prefill: ' + countText(row.cold_prefill_tokens) + ' tok (' +
              (row.compaction_classification || 'architectural_prefix_break') +
              (isNull(row.compaction_latency_cost_ms) ? '' : ', +' + Number(row.compaction_latency_cost_ms).toFixed(0) + ' ms') + ')');
          }
          return w.length ? w.join(' · ') : '—';
        })(),
      });
    });
    return order.map(function (grain) { return { grain: grain, rows: groups[grain] }; });
  }

  // laneTree is the workflow lane tree for this session, joined by session key
  // only (PA-R5-3). Unattributed lanes stay their own group with the literal
  // label the payload carries, never folded into the totals.
  function laneTree(payload, opts) {
    const o = opts || {};
    const lanes = ((payload && payload.lanes) || []).map(function (lane) {
      return {
        agent_key: lane.agent_key || '',
        agent_index: lane.agent_index,
        run_key: lane.run_key || '',
        model: lane.model || UNKNOWN,
        outcome: lane.outcome || UNKNOWN,
        attributed: !!lane.attributed,
        label: lane.label || '',
        text_agent: (isNull(lane.agent_index) ? '' : '#' + lane.agent_index + ' ') + (lane.agent_key || UNKNOWN),
        text_model: lane.model || UNKNOWN,
        text_tokens: tokenText(lane.tokens),
        text_cost: costText(lane.cost, o.formatCost),
        text_outcome: lane.outcome || UNKNOWN,
      };
    });
    const unattributed = ((payload && payload.unattributed_lanes) || []).map(function (lane) {
      return {
        agent_key: lane.agent_key || '',
        agent_index: lane.agent_index,
        run_key: lane.run_key || '',
        label: lane.label || UNKNOWN,
        text_agent: (isNull(lane.agent_index) ? '' : '#' + lane.agent_index + ' ') + (lane.agent_key || UNKNOWN),
        text_model: lane.model || UNKNOWN,
        text_tokens: tokenText(lane.tokens),
        text_cost: costText(lane.cost, o.formatCost),
        text_outcome: lane.outcome || UNKNOWN,
      };
    });
    return { lanes: lanes, unattributed: unattributed };
  }

  function laneTable(doc, rows, opts) {
    const table = el(doc, 'table', 'data-table session-lanes');
    const thead = el(doc, 'thead');
    const hrow = el(doc, 'tr');
    ['Agent', 'Model', 'Tokens', 'Blended cost', 'Outcome'].forEach(function (label) {
      hrow.appendChild(el(doc, 'th', '', label));
    });
    thead.appendChild(hrow);
    table.appendChild(thead);
    const tbody = el(doc, 'tbody');
    rows.forEach(function (lane) {
      const tr = el(doc, 'tr', 'session-lane-row');
      tr.setAttribute('data-session-lane', lane.agent_key);
      [lane.text_agent, lane.text_model, lane.text_tokens, lane.text_cost, lane.text_outcome].forEach(function (v) {
        tr.appendChild(el(doc, 'td', '', v));
      });
      tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    return table;
  }

  function renderDetail(container, payload, opts) {
    const o = opts || {};
    const doc = o.document;
    if (!container || !doc) return;
    const p = payload || {};
    container.innerHTML = '';

    const head = el(doc, 'div', 'session-detail-head');
    const back = el(doc, 'button', 'session-back', '\u2190 Back');
    back.type = 'button';
    back.setAttribute('data-session-back', '');
    if (o.onBack) back.addEventListener('click', o.onBack);
    head.appendChild(back);
    head.appendChild(el(doc, 'h3', 'session-section-title', 'Session ' + (p.header && p.header.session_key ? p.header.session_key : UNKNOWN)));
    const at = atChip(doc, p);
    if (at) head.appendChild(at);
    container.appendChild(head);

    const cells = el(doc, 'div', 'session-cells');
    headerCells(p, o).forEach(function (cell) {
      const node = el(doc, 'div', 'session-cell session-cell-' + cell.key);
      node.setAttribute('data-session-cell', cell.key);
      node.appendChild(el(doc, 'span', 'session-cell-label', cell.label));
      node.appendChild(el(doc, 'span', 'session-cell-value', cell.value));
      if (cell.note) node.appendChild(el(doc, 'span', 'session-cell-note', cell.note));
      cells.appendChild(node);
    });
    container.appendChild(cells);

    const groups = timelineGroups(p);
    const timeline = el(doc, 'section', 'session-timeline');
    timeline.setAttribute('data-session-timeline', '');
    timeline.appendChild(el(doc, 'h3', 'session-section-title', 'Requests'));
    const breaks = p.compaction_prefix_breaks || [];
    if (p.queue_stalls > 0 || breaks.length) {
      const notes = [];
      if (p.queue_stalls > 0) notes.push(p.queue_stalls + ' queue stall(s) (TTFT >60s)');
      if (breaks.length) {
        notes.push(breaks.length + ' compaction cold-prefill warning(s) (' +
          (breaks[0].classification || 'architectural_prefix_break') + ')');
      }
      const warn = el(doc, 'p', 'session-vitals-warning', notes.join(' · '));
      warn.setAttribute('data-session-vitals-warning', '');
      timeline.appendChild(warn);
    }
    if (!groups.length) {
      timeline.appendChild(el(doc, 'p', 'session-empty', TIMELINE_EMPTY));
    } else {
      groups.forEach(function (group) {
        const g = el(doc, 'div', 'session-grain-group');
        g.setAttribute('data-session-grain', group.grain);
        g.appendChild(el(doc, 'p', 'session-grain', 'grain ' + group.grain + ' · ' + group.rows.length + ' rows'));
        const table = el(doc, 'table', 'data-table session-requests');
        const thead = el(doc, 'thead');
        const hrow = el(doc, 'tr');
        ['Time', 'Model', 'Provider', 'Tokens', 'Cache read', 'Completed', 'TTFT / Decode', 'Warnings'].forEach(function (label) {
          hrow.appendChild(el(doc, 'th', '', label));
        });
        thead.appendChild(hrow);
        table.appendChild(thead);
        const tbody = el(doc, 'tbody');
        group.rows.forEach(function (row) {
          const tr = el(doc, 'tr', 'session-request-row');
          if (row.queue_stall) tr.setAttribute('data-queue-stall', 'true');
          if (row.compaction_prefix_break) tr.setAttribute('data-compaction-break', 'true');
          [row.text_time, row.text_model, row.text_provider, row.text_tokens, row.text_cache, row.text_timing, row.text_vitals, row.text_warning].forEach(function (v) {
            tr.appendChild(el(doc, 'td', '', v));
          });
          tbody.appendChild(tr);
        });
        table.appendChild(tbody);
        g.appendChild(table);
        timeline.appendChild(g);
      });
    }
    container.appendChild(timeline);

    const tree = laneTree(p, o);
    const laneSection = el(doc, 'section', 'session-lanes-section');
    laneSection.setAttribute('data-session-lanes', '');
    laneSection.appendChild(el(doc, 'h3', 'session-section-title', 'Lane tree'));
    if (!tree.lanes.length && !tree.unattributed.length) {
      laneSection.appendChild(el(doc, 'p', 'session-empty', 'No workflow lanes on this session.'));
    } else {
      if (tree.lanes.length) laneSection.appendChild(laneTable(doc, tree.lanes, o));
      if (tree.unattributed.length) {
        const group = el(doc, 'div', 'session-lane-group');
        group.setAttribute('data-session-lane-group', 'unattributed');
        group.appendChild(el(doc, 'p', 'session-grain', 'unattributed · ' + tree.unattributed.length + ' lanes (not summed into any run)'));
        group.appendChild(laneTable(doc, tree.unattributed, o));
        laneSection.appendChild(group);
      }
    }
    container.appendChild(laneSection);

    const runs = (p.workflow_runs || []).map(function (run) {
      return {
        run_key: run.run_key || '',
        project: run.project || UNKNOWN,
        agents: run.agents,
        text_agents: countText(run.agents),
        text_tokens: tokenText(run.tokens),
        text_cost: costText(run.cost, o.formatCost),
      };
    });
    if (runs.length) {
      const runSection = el(doc, 'section', 'session-runs-section');
      runSection.setAttribute('data-session-runs', '');
      runSection.appendChild(el(doc, 'h3', 'session-section-title', 'Runs'));
      const table = el(doc, 'table', 'data-table session-runs');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Run', 'Project', 'Agents', 'Tokens', 'Blended cost'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const tbody = el(doc, 'tbody');
      runs.forEach(function (run) {
        const tr = el(doc, 'tr', 'session-run-row');
        tr.setAttribute('data-session-run', run.run_key);
        [run.run_key, run.project, run.text_agents, run.text_tokens, run.text_cost].forEach(function (v) {
          tr.appendChild(el(doc, 'td', '', v));
        });
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      runSection.appendChild(table);
      container.appendChild(runSection);
    }

    const Provenance = o.Provenance;
    if (Provenance && o.envelope) {
      const prov = el(doc, 'div', 'session-provenance');
      prov.appendChild(Provenance.line(o.envelope, p.header || {}, doc, new Date()));
      container.appendChild(prov);
    }
  }

  return {
    LIST_EMPTY: LIST_EMPTY,
    TIMELINE_EMPTY: TIMELINE_EMPTY,
    UNKNOWN: UNKNOWN,
    costText: costText,
    tokenText: tokenText,
    modelsText: modelsText,
    windowText: windowText,
    detailHref: detailHref,
    listHref: listHref,
    listRows: listRows,
    sortList: sortList,
    headerCells: headerCells,
    timelineGroups: timelineGroups,
    laneTree: laneTree,
    renderList: renderList,
    renderDetail: renderDetail,
  };
});
