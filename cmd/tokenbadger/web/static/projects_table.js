// Projects table helpers (pure, no DOM): sorting, the share bar's segments
// and the money formatter. The ranking's pinning rule is a property of the
// derivation; these helpers apply the same rule client-side over rows
// already in hand, and never price anything.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.ProjectsTable = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  const SHARE_TOP_N = 8;

  // formatCost renders a project cost: a measured zero is legal, an unknown
  // is "cost unknown", never $0.
  function formatCost(value) {
    if (value === null || value === undefined) return 'cost unknown';
    return '$' + Number(value).toFixed(2);
  }

  function rowKey(row) {
    return (row && row.repo) || '';
  }

  function costKnown(row) {
    return row && row.blended_cost !== null && row.blended_cost !== undefined;
  }

  // tokenKey is the unknown block's order: a null token count is not a small
  // one, so it sorts last.
  function tokenKey(row) {
    if (row.tokens_in === null || row.tokens_in === undefined) return null;
    if (row.tokens_out === null || row.tokens_out === undefined) return null;
    return row.tokens_in + row.tokens_out;
  }

  function valueOf(row, col) {
    switch (col) {
      case 'cost': return costKnown(row) ? row.blended_cost : null;
      case 'tokens': return tokenKey(row);
      case 'sessions': return row.sessions;
      case 'share': return row.share_pct;
      case 'delta': return row.delta_pct;
      case 'model': return row.dominant_model;
      default: return row.repo;
    }
  }

  // sortRows returns a sorted copy. Cost pins unknown rows below known rows
  // and orders the unknown block by tokens; every other column puts nulls
  // last and breaks ties by repo ascending.
  function sortRows(rows, col, dir) {
    const sign = dir === 'asc' ? 1 : -1;
    const copy = (rows || []).slice();
    copy.sort(function (a, b) {
      if (col === 'cost') {
        if (costKnown(a) !== costKnown(b)) return costKnown(a) ? -1 : 1;
        if (!costKnown(a)) {
          const ta = tokenKey(a);
          const tb = tokenKey(b);
          if ((ta === null) !== (tb === null)) return ta === null ? 1 : -1;
          if (ta !== tb) return tb - ta;
          return rowKey(a) < rowKey(b) ? -1 : rowKey(a) > rowKey(b) ? 1 : 0;
        }
      }
      const va = valueOf(a, col);
      const vb = valueOf(b, col);
      const na = va === null || va === undefined;
      const nb = vb === null || vb === undefined;
      if (na !== nb) return na ? 1 : -1;
      if (!na) {
        if (typeof va === 'string' || typeof vb === 'string') {
          const c = String(va).localeCompare(String(vb));
          if (c) return c * sign;
        } else if (va !== vb) {
          return (va - vb) * sign;
        }
      }
      return rowKey(a) < rowKey(b) ? -1 : rowKey(a) > rowKey(b) ? 1 : 0;
    });
    return copy;
  }

  // shareSegments folds the known-cost rows into top-N + Other, summing to
  // 100 over known cost only. Unknown-cost rows are a separate block sized
  // by tokens, outside the cost bar.
  function shareSegments(rows, topN) {
    const n = topN || SHARE_TOP_N;
    const known = (rows || []).filter(costKnown).slice()
      .sort(function (a, b) { return b.blended_cost - a.blended_cost || rowKey(a).localeCompare(rowKey(b)); });
    const knownCost = known.reduce(function (sum, r) { return sum + r.blended_cost; }, 0);
    const segments = [];
    if (knownCost > 0) {
      known.slice(0, n).forEach(function (r) {
        segments.push({ key: rowKey(r), pct: (r.blended_cost / knownCost) * 100, blended: r.blended_cost });
      });
      const rest = known.slice(n);
      if (rest.length) {
        const restCost = rest.reduce(function (sum, r) { return sum + r.blended_cost; }, 0);
        segments.push({ key: 'Other', pct: (restCost / knownCost) * 100, blended: restCost, count: rest.length });
      }
    }
    const unknownRows = (rows || []).filter(function (r) { return !costKnown(r); });
    const unknownTokens = unknownRows.reduce(function (sum, r) {
      const t = tokenKey(r);
      return t === null ? sum : sum + t;
    }, 0);
    const unknown = unknownRows.map(function (r) {
      const t = tokenKey(r);
      return { key: rowKey(r), tokens: t, pct: (t !== null && unknownTokens > 0) ? (t / unknownTokens) * 100 : null };
    });
    return { segments: segments, unknown: unknown, unknownTokens: unknownTokens, knownCost: knownCost };
  }

  // scopeAfterRowClick is the one row-click rule: a click selects that
  // project (single-select), a second click on the same row clears it.
  function scopeAfterRowClick(projects, repo) {
    const cur = projects || [];
    if (cur.length === 1 && cur[0] === repo) return [];
    return [repo];
  }

  return {
    SHARE_TOP_N: SHARE_TOP_N,
    scopeAfterRowClick: scopeAfterRowClick,
    formatCost: formatCost,
    rowKey: rowKey,
    sortRows: sortRows,
    shareSegments: shareSegments,
  };
});
