// Provenance and freshness renderers (design §4). They format envelope
// fields; they never compute a number. The freshness strip is chrome-level
// and always visible, the provenance line is one line per panel, and the
// agent link shows the server-built command that reproduces the view.
//
// No DOM dependency beyond the `doc` the caller passes (document in the
// browser, a stub in provenance.test.mjs), so the shipped source is the
// tested source.
(function (root, factory) {
  const api = factory();
  if (typeof module !== 'undefined' && module.exports) module.exports = api;
  root.Provenance = api;
})(typeof self !== 'undefined' ? self : globalThis, function () {
  'use strict';

  function el(doc, tag, className, text) {
    const node = doc.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined && text !== null) node.textContent = text;
    return node;
  }

  function clock(iso, now) {
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '';
    const hh = String(d.getHours()).padStart(2, '0');
    const mm = String(d.getMinutes()).padStart(2, '0');
    const today = now && !isNaN(now.getTime()) &&
      d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
    return today ? hh + ':' + mm : d.toISOString().slice(0, 10) + ' ' + hh + ':' + mm;
  }

  function coveragePct(envelope) {
    const rows = (envelope && envelope.coverage) || [];
    let known = 0;
    let total = 0;
    rows.forEach(function (c) {
      const units = Number(c.units);
      if (isFinite(units) && units > 0) {
        total += units;
        if (c.status === 'available') known += units;
      }
    });
    if (!total) return null;
    return Math.round((known / total) * 100);
  }

  // freshness renders the always-visible strip: as-of, coverage, partial,
  // and every stale source by name. A stale source is never rendered as a
  // zero reading (design §4.1).
  function freshness(envelope, doc, now) {
    const env = envelope || {};
    const parts = [];
    const at = clock(env.as_of, now);
    if (at) parts.push('as of ' + at);
    const pct = coveragePct(env);
    if (pct !== null) parts.push('coverage ' + pct + '%');
    if (env.partial) parts.push('partial');
    const stale = env.stale || [];
    stale.forEach(function (s) {
      const newest = s.newest ? ' (' + String(s.newest).slice(0, 10) + ')' : '';
      parts.push(s.source + ' log' + newest + ': stale');
    });
    const node = el(doc, 'div', 'freshness-strip', parts.join(' · '));
    node.setAttribute('role', 'status');
    const reason = (env.warnings || []).map(function (w) { return w.code || w; }).join(', ');
    if (reason) node.title = reason;
    return node;
  }

  function listOrAll(values) {
    return values && values.length ? values.join(',') : 'all';
  }

  // deltaBasis is the one-entry table that lets the payload state the
  // basis instead of the UI inventing a label.
  const DELTA_BASIS = { previous_equal_window: 'Δ vs prev equal window' };

  // line is the per-panel provenance line (design §4.2). Every segment reads
  // one named envelope/payload field and is omitted when that field is
  // absent; `now` is optional so existing three-argument callers keep their
  // exact text. An uncollectible join renders the readiness text.
  function line(envelope, data, doc, now) {
    const env = envelope || {};
    const scope = env.scope || {};
    const d = data || {};
    const parts = [];
    parts.push('last ' + (scope.range || '24h'));
    parts.push('tag ' + listOrAll(env.tag_scope));
    parts.push('client-observed completion (' + (env.grain || 'unknown') + ')');
    if (d.sessions !== null && d.sessions !== undefined) {
      parts.push('n=' + Number(d.sessions).toLocaleString('en-US') + ' sessions');
    } else if (env.n === null || env.n === undefined) {
      parts.push('n unavailable (uncollectible join)');
    } else {
      parts.push('n=' + Number(env.n).toLocaleString('en-US') + ' ' + (env.n_unit || 'rows'));
    }
    if (env.rate_card_version) parts.push('card ' + env.rate_card_version);
    if (env.subscription_model_version) parts.push('sub-model ' + env.subscription_model_version);
    if (d.delta_basis && DELTA_BASIS[d.delta_basis]) parts.push(DELTA_BASIS[d.delta_basis]);
    const pct = coveragePct(env);
    if (pct !== null) parts.push(pct + '% coverage');
    const at = clock(env.as_of, now);
    if (at) parts.push('as of ' + at);
    if (d.unknown_rows > 0) {
      parts.push('share of $' + Number(d.known_cost || 0).toFixed(2) + ' known cost (' + d.unknown_rows + ' rows unknown)');
    }
    return el(doc, 'div', 'provenance-line', parts.join(' · '));
  }

  // money formats a priced cost object. A null blended dollar renders
  // "cost unknown", never a zero dollar (null-never-zero).
  function money(cost) {
    if (!cost || cost.blended_usd === null || cost.blended_usd === undefined) return 'cost unknown';
    return '$' + Number(cost.blended_usd).toFixed(2);
  }

  // hoverLine explains a dollar with its disjoint split: the two operands
  // cover different usage, so the line never implies the same tokens were
  // counted twice; a null dollar names null_reasons.blended when it has one.
  function hoverLine(cost, nullReasons) {
    if (!cost || cost.blended_usd === null || cost.blended_usd === undefined) {
      const reasons = (nullReasons && nullReasons.blended) || (cost && cost.unknown && cost.unknown.length ? cost.unknown.join(', ') : 'reason unknown');
      return 'cost unknown (' + reasons + ')';
    }
    const part = function (v) {
      return v === null || v === undefined ? 'n/a' : '$' + Number(v).toFixed(2);
    };
    return 'blended $' + Number(cost.blended_usd).toFixed(2) +
      ' = ' + part(cost.actual_usd) + ' metered + ' + part(cost.shadow_usd) +
      ' subscription (fee ÷ capacity)';
  }

  // explainBlock is the click-through calculation view: formula, components
  // with their bases, versions, capacity entry and null reasons.
  function explainBlock(payload, doc) {
    const e = (payload && payload.explain) || payload || {};
    const parts = [e.formula || ''];
    const comps = e.components || {};
    parts.push('metered ' + (comps.actual_usd === null || comps.actual_usd === undefined ? 'unknown' : '$' + Number(comps.actual_usd).toFixed(2)));
    parts.push('subscription ' + (comps.shadow_usd === null || comps.shadow_usd === undefined ? 'unknown' : '$' + Number(comps.shadow_usd).toFixed(2)));
    parts.push('blended ' + (comps.blended_usd === null || comps.blended_usd === undefined ? 'unknown' : '$' + Number(comps.blended_usd).toFixed(2)));
    if (e.card_version) parts.push('card ' + e.card_version);
    if (e.subscription_model_version) parts.push('subscription model ' + e.subscription_model_version);
    if (e.capacity) {
      parts.push('capacity ' + e.capacity.route + ' $' + Number(e.capacity.fee_usd).toFixed(2) + ' / ' +
        Number(e.capacity.capacity_tokens).toLocaleString('en-US') + ' tokens');
    }
    const reasons = Object.keys(e.null_reasons || {});
    if (reasons.length) parts.push('null: ' + reasons.map(function (k) { return k + '=' + e.null_reasons[k]; }).join(', '));
    if (e.inputs) parts.push('inputs ' + e.inputs);
    const node = el(doc, 'div', 'explain-block', parts.filter(Boolean).join(' · '));
    if (e.inputs) {
      const a = el(doc, 'a', 'explain-inputs', 'reproduce');
      a.href = e.inputs;
      node.appendChild(a);
    }
    return node;
  }

  // bindExplain wires hover (one line) and click (the block) onto a number.
  function bindExplain(node, payload, doc) {
    if (!node || !payload || !payload.explain) return node;
    node.title = hoverLine(payload.explain.components, payload.explain.null_reasons);
    node.addEventListener('click', function () {
      const panel = doc.getElementById('explain-panel');
      if (panel) {
        panel.textContent = '';
        panel.appendChild(explainBlock(payload, doc));
      }
    });
    return node;
  }

  // agentLink is the copyable CLI/endpoint affordance. A route with no CLI
  // twin emits no agent_link, and the honest output is no affordance at all
  // rather than a link that errors.
  function agentLink(envelope, doc) {
    const link = envelope && envelope.agent_link;
    if (!link || (!link.cli && !link.endpoint)) return null;
    const wrap = el(doc, 'div', 'agent-link');
    const code = el(doc, 'code', 'agent-link-cli', link.cli || link.endpoint);
    code.title = link.endpoint || link.cli;
    wrap.appendChild(code);
    const copy = el(doc, 'button', 'agent-link-copy', 'copy');
    copy.type = 'button';
    copy.addEventListener('click', function () {
      if (typeof navigator !== 'undefined' && navigator.clipboard) navigator.clipboard.writeText(link.cli || link.endpoint);
    });
    wrap.appendChild(copy);
    return wrap;
  }

  return {
    freshness: freshness,
    line: line,
    money: money,
    hoverLine: hoverLine,
    explainBlock: explainBlock,
    bindExplain: bindExplain,
    agentLink: agentLink,
    coveragePct: coveragePct,
  };
});
