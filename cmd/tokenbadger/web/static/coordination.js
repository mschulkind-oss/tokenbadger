// Coordination surface renderers (R5, catalog entry 10). Every number comes
// from GET /api/v1/coordination/{rollups,runs,runs/{runKey}/lanes}: this file
// formats payload fields, orders rows the derivation already ranked, and never
// divides two numbers to invent a rate, a share or a dollar. Money is
// formatted by ProjectsTable.formatCost (the one money formatter), provenance
// by Provenance.line/freshness (the R0 component).
//
// Lane expansion is in place: a run row gains a sibling <tr class="coord-lanes">
// holding its lane rows and a second click removes it. There is no modal, no
// overlay and no route change (PA-R5-7: expansion is in-memory state).
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in the node suites), so the shipped source is the tested
// source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.CoordinationView = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const EMPTY_LINE = 'No coordinated runs in window.';
  const UNKNOWN = 'unknown';
  const COST_UNKNOWN = 'cost unknown';
  const NO_LANES = 'No lane rows in window.';
  // The words a quality score would use. The payload has no such field and
  // the strip renders none of these (design §1.1 check 4).
  const FORBIDDEN_WORDS = ['success rate', 'quality', 'effectiveness', 'health', 'grade'];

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

  function money(v, fmt) {
    return isNull(v) ? COST_UNKNOWN : (fmt || String)(v);
  }

  // costText is one row's blended dollar: the payload's null prints its own
  // reason instead of a zero (null-never-zero).
  function costText(cost, fmt) {
    const c = cost || {};
    if (!isNull(c.blended_usd)) return (fmt || String)(c.blended_usd);
    return c.null_reason ? COST_UNKNOWN + ' (' + c.null_reason + ')' : COST_UNKNOWN;
  }

  // tokenText prints the per-type sums one run or lane carries. A type the
  // rows did not report prints unknown: a partial sum is never shown as a
  // complete one.
  function tokenText(tokens) {
    const t = tokens || {};
    return 'in ' + countText(t.input) + ' · out ' + countText(t.output) +
      ' · cache r/w ' + countText(t.cache_read) + '/' + countText(t.cache_write) +
      ' · reasoning ' + countText(t.reasoning) +
      ' · total ' + countText(t.total);
  }

  function clock(iso) {
    if (!iso) return UNKNOWN;
    const d = new Date(iso);
    if (isNaN(d.getTime())) return UNKNOWN;
    return String(iso).slice(11, 16) || UNKNOWN;
  }

  // splitNote is the split cell's appended clause: role-unknown runs are
  // counted beside the two segments and enter neither (PA-R5-2).
  function splitNote(rollups) {
    const r = rollups || {};
    const parts = [];
    if (r.role_unknown_runs > 0) {
      parts.push('role unknown for ' + Number(r.role_unknown_runs) + '/' + Number(r.runs) + ' runs');
    }
    if (!isNull(r.role_unknown_tokens)) {
      parts.push('role unknown tokens ' + countText(r.role_unknown_tokens));
    }
    parts.push('split tokens ' + countText(r.split_tokens));
    parts.push(r.role_source || UNKNOWN);
    return parts.join(' · ');
  }

  // retryNote is the retry cell's denominator line: the rate, its own
  // numerator/denominator, the invocations whose relation the producer left
  // unidentified, and the two exclusion counts each named with its scope (the
  // conflicts are in-window; replays carry no instant, so they are all-time).
  function retryNote(rollups) {
    const r = rollups || {};
    const parts = [pctText(r.retry_rate_pct) +
      ' (' + Number(r.retries || 0) + '/' + Number(r.eligible_calls || 0) + ')'];
    if (Number(r.retry_unknown || 0) > 0) {
      parts.push('retry unknown for ' + Number(r.retry_unknown) + ' invocations');
    }
    parts.push('excl. ' + Number(r.excluded_conflicts || 0) + ' conflicts in window, ' +
      Number(r.excluded_replays || 0) + ' replays all-time');
    parts.push(r.denominator_retry || UNKNOWN);
    return parts.join(' · ');
  }

  // outcomeText is the mix cell: every figure printed straight from its
  // field. An unknown bucket appears only when it is non-zero, because an
  // empty bucket is not a zero verdict.
  function outcomeText(rollups) {
    const r = rollups || {};
    const parts = [
      'ok ' + Number(r.outcome_ok || 0) + ' (' + pctText(r.outcome_ok_pct) + ')',
      'error ' + Number(r.outcome_error || 0) + ' (' + pctText(r.outcome_error_pct) + ')',
      'abandoned ' + Number(r.outcome_abandoned || 0) + ' (' + pctText(r.outcome_abandoned_pct) + ')',
    ];
    if (Number(r.outcome_unknown || 0) > 0) {
      parts.push('unknown ' + Number(r.outcome_unknown) + ' (' + pctText(r.outcome_unknown_pct) + ')');
    }
    return parts.join(' · ');
  }

  // outcomeNote names the basis and the rows the percentages excluded.
  function outcomeNote(rollups) {
    const r = rollups || {};
    return 'basis ' + (r.outcome_basis || UNKNOWN) +
      ' · denominator ' + Number(r.outcome_denominator || 0) + ' (' + (r.denominator_outcome || UNKNOWN) + ')' +
      ' · open ' + Number(r.outcome_open || 0) + ' · close-only ' + Number(r.outcome_close_only || 0);
  }

  function agentsText(rollups) {
    const r = rollups || {};
    return 'median ' + (isNull(r.agents_median) ? UNKNOWN : Number(r.agents_median).toFixed(1)) +
      ' · p90 ' + (isNull(r.agents_p90) ? UNKNOWN : Number(r.agents_p90).toFixed(1)) +
      ' (n=' + countText(r.agents_n) + ')';
  }

  function peakText(rollups) {
    const r = rollups || {};
    return Number(r.peak || 0) + ' at ' + clock(r.peak_at);
  }

  // rollupCells is the strip: six cells, each with its own one-line
  // denominator. A cell's `href` is a link the caller wires; no cell invents
  // a number.
  function rollupCells(payload) {
    const p = payload || {};
    const r = p.rollups || {};
    const cells = [
      {
        key: 'runs',
        label: 'Runs',
        value: Number(r.runs || 0) + ' runs',
        note: r.denominator_runs || UNKNOWN,
      },
      {
        key: 'agents',
        label: 'Agents/run',
        value: agentsText(r),
        note: 'runs, not lanes',
      },
      {
        key: 'peak',
        label: 'Peak concurrency',
        value: peakText(r),
        note: r.peak_source || UNKNOWN,
        at: r.peak_at || '',
      },
      {
        key: 'split',
        label: 'Coordinator vs worker',
        value: pctText(r.coordinator_pct) + ' / ' + pctText(r.worker_pct),
        note: splitNote(r),
        split: true,
        coordinatorPct: isNull(r.coordinator_pct) ? null : Number(r.coordinator_pct),
        workerPct: isNull(r.worker_pct) ? null : Number(r.worker_pct),
        denominator: r.denominator_split || UNKNOWN,
      },
      {
        key: 'retry',
        label: 'Retry rate',
        value: retryNote(r),
        note: 'retries distinct per invocation · ' + (r.denominator_retry || UNKNOWN),
      },
      {
        key: 'outcome',
        label: 'Outcome mix',
        value: outcomeText(r),
        note: outcomeNote(r),
        title: r.outcome_basis || UNKNOWN,
      },
    ];
    return cells;
  }

  function isEmpty(payload) {
    const p = payload || {};
    return !!p.empty || !p.rollups || Number(p.rollups.runs || 0) === 0;
  }

  // shareRows is the per-project coordination-share table in payload order
  // (share desc, unknown cost last): the derivation sorted it.
  function shareRows(payload, fmt) {
    const p = payload || {};
    return (p.projects || []).map(function (share) {
      return {
        project: share.project || UNKNOWN,
        runs: countText(share.runs),
        tokens: countText(share.tokens),
        cost: costText({ blended_usd: share.blended_cost, null_reason: share.null_reason }, fmt),
        share: isNull(share.share_pct) ? (share.null_reason ? UNKNOWN + ' (' + share.null_reason + ')' : UNKNOWN) : Number(share.share_pct).toFixed(1) + '%',
        retry: pctText(share.retry_rate_pct),
        key: share.project || '',
      };
    });
  }

  function runText(run) {
    const r = run || {};
    return (r.project || UNKNOWN) + ' · ' + (r.started || UNKNOWN);
  }

  function outcomeOf(v) {
    return v || UNKNOWN;
  }

  // runRows is the per-run table: each row carries the payload's raw values
  // for ordering and the formatted strings for display, so the table sorts
  // on numbers it was given and never parses a formatted one back.
  function runRows(payload, fmt) {
    const p = payload || {};
    return (p.runs || []).map(function (run) {
      const cost = run.cost || {};
      return {
        key: run.run_key || '',
        run_key: run.run_key || '',
        project: run.project || '',
        started: run.started || '',
        agents: isNull(run.agents) ? null : Number(run.agents),
        tokens: isNull(run.tokens && run.tokens.total) ? null : Number(run.tokens.total),
        cost: isNull(cost.blended_usd) ? null : Number(cost.blended_usd),
        retries: isNull(run.retries) ? null : Number(run.retries),
        outcome: outcomeOf(run.outcome),
        partial: !!run.partial,
        unattributed: Number(run.unattributed_lanes || 0),
        text_run: runText(run),
        text_agents: countText(run.agents),
        text_tokens: tokenText(run.tokens),
        text_cost: costText(cost, fmt),
        text_retries: countText(run.retries),
        text_outcome: outcomeOf(run.outcome),
      };
    });
  }

  // laneRows is one run's expansion: agent, model, tokens, cost, outcome,
  // plus the SDK cross-check as its own labelled cell (never added in). The
  // payload's own fields are kept beside the formatted strings so nothing is
  // parsed back out of a rendered number.
  function laneRows(lanesPayload, fmt) {
    const p = lanesPayload || {};
    return (p.lanes || []).map(function (lane) {
      return {
        agent_key: lane.agent_key || '',
        agent_index: lane.agent_index,
        session_key: lane.session_key || '',
        model: lane.model || UNKNOWN,
        retries: lane.retries,
        outcome: outcomeOf(lane.outcome),
        sdk_crosscheck_tokens: lane.sdk_crosscheck_tokens,
        text_agent: (lane.agent_index === undefined || lane.agent_index === null ? '' : '#' + lane.agent_index + ' ') + (lane.agent_key || UNKNOWN),
        text_model: lane.model || UNKNOWN,
        text_tokens: tokenText(lane.tokens),
        text_cost: costText(lane.cost, fmt),
        text_retries: countText(lane.retries),
        text_outcome: outcomeOf(lane.outcome),
        text_sdk: isNull(lane.sdk_crosscheck_tokens) ? UNKNOWN : countText(lane.sdk_crosscheck_tokens),
      };
    });
  }

  // sortRuns orders the table by one column through the page's sort/dir. Cost
  // pins unknown rows below known ones; the payload's order is the tie-break.
  function sortRuns(rows, col, dir) {
    const copy = (rows || []).slice();
    const sign = dir === 'asc' ? 1 : -1;
    copy.sort(function (a, b) {
      if (col === 'run' || col === 'project' || col === 'outcome') {
        const av = String(a[col] || ''), bv = String(b[col] || '');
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

  function stripCell(doc, cell) {
    const node = el(doc, 'div', 'coord-cell coord-cell-' + cell.key);
    node.setAttribute('data-coord-cell', cell.key);
    node.appendChild(el(doc, 'span', 'coord-cell-label', cell.label));
    const value = el(doc, cell.href ? 'a' : 'span', 'coord-cell-value', cell.value);
    if (cell.href) value.href = cell.href;
    if (cell.title) value.title = cell.title;
    node.appendChild(value);
    if (cell.split) {
      const bar = el(doc, 'div', 'coord-split-bar');
      const coord = el(doc, 'span', 'coord-split-coordinator');
      coord.style.width = (cell.coordinatorPct === null ? 0 : cell.coordinatorPct) + '%';
      coord.title = 'coordinator ' + pctText(cell.coordinatorPct);
      const work = el(doc, 'span', 'coord-split-worker');
      work.style.width = (cell.workerPct === null ? 0 : cell.workerPct) + '%';
      work.title = 'worker ' + pctText(cell.workerPct);
      bar.appendChild(coord);
      bar.appendChild(work);
      node.appendChild(bar);
    }
    node.appendChild(el(doc, 'span', 'coord-cell-note', cell.note));
    return node;
  }

  function renderStrip(doc, payload, opts) {
    const section = el(doc, 'section', 'coord-strip');
    section.setAttribute('data-coord-strip', '');
    const head = el(doc, 'div', 'coord-section-head');
    head.appendChild(el(doc, 'h3', 'coord-section-title', 'Coordination'));
    head.appendChild(el(doc, 'p', 'coord-section-desc', 'workflow runs, lanes and paired SDK evidence — each number names its own base'));
    section.appendChild(head);
    if (isEmpty(payload)) {
      section.appendChild(el(doc, 'p', 'coord-empty', EMPTY_LINE));
      return section;
    }
    const cells = el(doc, 'div', 'coord-cells');
    rollupCells(payload).forEach(function (cell) {
      const shown = Object.assign({}, cell);
      // The peak cell is the one link out of the strip: it lands on the
      // session list narrowed to that instant, with the page's scope.
      if (cell.at && opts && opts.UrlState && opts.scope) {
        shown.href = opts.UrlState.encodePage('sessions', opts.scope, { at: cell.at });
      }
      cells.appendChild(stripCell(doc, shown));
    });
    section.appendChild(cells);
    return section;
  }

  function renderShareTable(doc, payload, opts) {
    const section = el(doc, 'section', 'coord-shares');
    section.setAttribute('data-coord-shares', '');
    section.appendChild(el(doc, 'h3', 'coord-section-title', 'Coordination share by project'));
    const rows = shareRows(payload, opts && opts.formatCost);
    if (!rows.length) {
      section.appendChild(el(doc, 'p', 'coord-empty', EMPTY_LINE));
      return section;
    }
    const table = el(doc, 'table', 'data-table interactive coord-share-table');
    const thead = el(doc, 'thead');
    const hrow = el(doc, 'tr');
    ['Project', 'Runs', 'Tokens', 'Blended cost', 'Share %', 'Retry rate'].forEach(function (label) {
      hrow.appendChild(el(doc, 'th', '', label));
    });
    thead.appendChild(hrow);
    table.appendChild(thead);
    const tbody = el(doc, 'tbody');
    rows.forEach(function (row) {
      const tr = el(doc, 'tr', 'coord-share-row');
      tr.setAttribute('data-coord-project', row.key);
      [row.project, row.runs, row.tokens, row.cost, row.share, row.retry].forEach(function (v) {
        tr.appendChild(el(doc, 'td', '', v));
      });
      tbody.appendChild(tr);
    });
    table.appendChild(tbody);
    section.appendChild(table);
    return section;
  }

  function renderRunTable(doc, payload, opts) {
    const o = opts || {};
    const section = el(doc, 'section', 'coord-runs');
    section.setAttribute('data-coord-runs', '');
    section.appendChild(el(doc, 'h3', 'coord-section-title', 'Runs'));
    const rows = runRows(payload, o.formatCost);
    if (!rows.length) {
      section.appendChild(el(doc, 'p', 'coord-empty', EMPTY_LINE));
      return section;
    }
    const table = el(doc, 'table', 'data-table interactive coord-run-table');
    const thead = el(doc, 'thead');
    const hrow = el(doc, 'tr');
    [['run', 'Run'], ['agents', 'Agents'], ['tokens', 'Tokens'], ['cost', 'Blended cost'], ['retries', 'Retries'], ['outcome', 'Outcome']].forEach(function (col) {
      const th = el(doc, 'th', 'sortable', col[1]);
      th.setAttribute('data-coord-sort', col[0]);
      hrow.appendChild(th);
    });
    thead.appendChild(hrow);
    table.appendChild(thead);
    const tbody = el(doc, 'tbody');
    tbody.setAttribute('data-coord-run-body', '');
    sortRuns(rows, o.sort || 'cost', o.dir || 'desc').forEach(function (row) {
      tbody.appendChild(runRowNode(doc, row));
    });
    table.appendChild(tbody);
    section.appendChild(table);
    if (o.onSort) {
      Array.prototype.forEach.call(hrow.children, function (th) {
        th.addEventListener('click', function () { o.onSort(th.getAttribute('data-coord-sort')); });
      });
    }
    return section;
  }

  function runRowNode(doc, row) {
    const tr = el(doc, 'tr', 'coord-run-row');
    tr.setAttribute('data-coord-run', row.key);
    tr.tabIndex = 0;
    const cells = [row.text_run, row.text_agents, row.text_tokens, row.text_cost, row.text_retries, row.text_outcome];
    cells.forEach(function (v) {
      tr.appendChild(el(doc, 'td', '', v));
    });
    if (row.unattributed > 0) {
      tr.appendChild(el(doc, 'td', 'coord-run-partial', 'partial — ' + row.unattributed + ' lanes unattributed'));
    }
    return tr;
  }

  // expandRow inserts the lane rows as a sibling row of the run row it
  // belongs to. It is the whole expansion: no node is moved and no overlay is
  // created, so the run row stays in the table while its lanes are open.
  function expandRow(doc, tbody, runKey, lanesPayload, opts) {
    if (!tbody) return null;
    if (findLanesRow(tbody, runKey)) return findLanesRow(tbody, runKey);
    const rows = laneRows(lanesPayload, opts && opts.formatCost);
    const holder = el(doc, 'tr', 'coord-lanes');
    holder.setAttribute('data-coord-lanes-for', runKey);
    const cell = el(doc, 'td', 'coord-lanes-cell');
    cell.setAttribute('colspan', '7');
    if (!rows.length) {
      cell.appendChild(el(doc, 'p', 'coord-empty', NO_LANES));
    } else {
      const table = el(doc, 'table', 'data-table coord-lane-table');
      const thead = el(doc, 'thead');
      const hrow = el(doc, 'tr');
      ['Agent', 'Model', 'Tokens', 'Blended cost', 'Retries', 'Outcome', 'SDK cross-check'].forEach(function (label) {
        hrow.appendChild(el(doc, 'th', '', label));
      });
      thead.appendChild(hrow);
      table.appendChild(thead);
      const laneBody = el(doc, 'tbody');
      rows.forEach(function (lane) {
        const tr = el(doc, 'tr', 'coord-lane-row');
        tr.setAttribute('data-coord-lane', lane.agent_key);
        [lane.text_agent, lane.text_model, lane.text_tokens, lane.text_cost, lane.text_retries, lane.text_outcome, lane.text_sdk].forEach(function (v) {
          tr.appendChild(el(doc, 'td', '', v));
        });
        laneBody.appendChild(tr);
      });
      table.appendChild(laneBody);
      cell.appendChild(table);
    }
    if (lanesPayload && Number(lanesPayload.unattributed_lanes || 0) > 0) {
      cell.appendChild(el(doc, 'p', 'coord-run-partial', 'partial — ' + Number(lanesPayload.unattributed_lanes) + ' lanes unattributed'));
    }
    holder.appendChild(cell);
    const at = indexOfRunRow(tbody, runKey);
    const children = tbody.children || [];
    if (at >= 0 && at + 1 < children.length) {
      tbody.insertBefore(holder, children[at + 1]);
    } else {
      tbody.appendChild(holder);
    }
    return holder;
  }

  function findLanesRow(tbody, runKey) {
    const children = (tbody && tbody.children) || [];
    for (let i = 0; i < children.length; i++) {
      const c = children[i];
      if (c.getAttribute && c.getAttribute('data-coord-lanes-for') === runKey) return c;
    }
    return null;
  }

  function indexOfRunRow(tbody, runKey) {
    const children = (tbody && tbody.children) || [];
    for (let i = 0; i < children.length; i++) {
      const c = children[i];
      if (c.getAttribute && c.getAttribute('data-coord-run') === runKey) return i;
    }
    return -1;
  }

  function collapseRow(tbody, runKey) {
    const holder = findLanesRow(tbody, runKey);
    if (!holder) return false;
    const children = tbody.children || [];
    const at = children.indexOf ? children.indexOf(holder) : -1;
    if (at >= 0 && tbody.removeChild) tbody.removeChild(holder);
    else if (holder.parentNode && holder.parentNode.removeChild) holder.parentNode.removeChild(holder);
    return true;
  }

  // render mounts the whole surface: strip, share table, run table. The
  // caller passes the two route payloads; nothing here refetches.
  function render(container, data, opts) {
    const doc = (opts && opts.document) || (typeof document !== 'undefined' ? document : null);
    if (!container || !doc) return;
    const d = data || {};
    container.innerHTML = '';
    const Provenance = opts && opts.Provenance;
    container.appendChild(renderStrip(doc, d.rollups || {}, opts));
    if (isEmpty(d.rollups || {})) return;
    container.appendChild(renderShareTable(doc, d.rollups || {}, opts));
    container.appendChild(renderRunTable(doc, d.runs || {}, opts));
    if (Provenance && d.runs) {
      const prov = el(doc, 'div', 'coord-provenance');
      prov.appendChild(Provenance.line((opts && opts.envelope) || { data: d.runs }, d.runs, doc, new Date()));
      container.appendChild(prov);
    }
  }

  return {
    EMPTY_LINE: EMPTY_LINE,
    NO_LANES: NO_LANES,
    COST_UNKNOWN: COST_UNKNOWN,
    FORBIDDEN_WORDS: FORBIDDEN_WORDS,
    costText: costText,
    tokenText: tokenText,
    splitNote: splitNote,
    retryNote: retryNote,
    outcomeText: outcomeText,
    outcomeNote: outcomeNote,
    agentsText: agentsText,
    peakText: peakText,
    rollupCells: rollupCells,
    isEmpty: isEmpty,
    shareRows: shareRows,
    runRows: runRows,
    laneRows: laneRows,
    sortRuns: sortRuns,
    renderStrip: renderStrip,
    renderShareTable: renderShareTable,
    renderRunTable: renderRunTable,
    expandRow: expandRow,
    collapseRow: collapseRow,
    findLanesRow: findLanesRow,
    render: render,
  };
});
