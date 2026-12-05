---
title: "Web dashboard contrast / WCAG audit"
status: accepted
date: 2026-10-16
summary: "Computed fg/bg contrast ratios for every dashboard text colour, WCAG AA verdicts, and a CDP failing-text-node count for Explore/Quota/Performance. One AA failure family (red text) found statically and fixed."
---

# Web dashboard contrast / WCAG audit

Scope: `cmd/tokenbadger/web/static/style.css`, text rendered by
`cmd/tokenbadger/web/static/app.js` (inline SVG `<text>` fills, ECharts
legend/axis text, scatter legend text) and `index.html` inline styles.
Base commit `1539bad`; the only code change from this audit is the red-text
fix described below.

## Regression gate (landed test)

`TestWebContrastAA` in `cmd/tokenbadger/contrast_test.go` is the executable
WCAG AA regression gate. It parses the `:root` custom properties and the
concrete selector pairings directly from
`cmd/tokenbadger/web/static/style.css` (no copied palette), composites
translucent badge/alert backgrounds over their surface, computes WCAG 2.x
relative-luminance ratios, and asserts 4.5:1 for normal text (3:1 only for
the two genuinely large-text pairings labelled below). A selector that
disappears or loses its `color` fails the test rather than being silently
skipped; a sub-threshold pairing passes only as a named pairing with a
non-empty justification string in the test. Current result: 63 pairings,
all pass, zero exceptions, and no stylesheet colour change was required
(the earlier red-text fix below is already landed in the stylesheet).

Run it with:

```bash
go test -count=1 ./cmd/tokenbadger/ -run 'TestWebContrastAA' -v
```

This test supersedes manual pair counting as the regression gate; the
historical method, full matrix and CDP results below are retained as the
audit record that produced the original findings.

### Pairing table (test output, 2026-10-16)

| Pairing | FG | BG | Ratio | Threshold | Class | Verdict |
|---|---|---|---:|---:|---|---|
| body text | \`#cbd5e1\` | \`#0a0e17\` | 13.00 | 4.5 | normal-text | pass |
| muted text (.text-muted on card-active) | \`#93a7bd\` | \`#1d2b47\` | 5.71 | 4.5 | normal-text | pass |
| footer muted text | \`#93a7bd\` | \`#101626\` | 7.30 | 4.5 | normal-text | pass |
| link | \`#7dd3fc\` | \`#0a0e17\` | 11.58 | 4.5 | normal-text | pass |
| link visited | \`#c4b5fd\` | \`#0a0e17\` | 10.45 | 4.5 | normal-text | pass |
| link hover | \`#bae6fd\` | \`#0a0e17\` | 14.54 | 4.5 | normal-text | pass |
| brand name | \`#f8fafc\` | \`#101626\` | 17.23 | 4.5 | normal-text | pass |
| header page title | \`#8e9fad\` | \`#101626\` | 6.62 | 4.5 | normal-text | pass |
| snapshot label | \`#8e9fad\` | \`#101626\` | 6.62 | 4.5 | normal-text | pass |
| form placeholder | \`#8e9fad\` | \`#172238\` | 5.83 | 4.5 | normal-text | pass |
| form input text | \`#f8fafc\` | \`#172238\` | 15.18 | 4.5 | normal-text | pass |
| ws status badge | \`#10b981\` | \`#10262f\` | 6.16 | 4.5 | normal-text | pass |
| ws status badge disconnected | \`#f59e0b\` | \`#272423\` | 7.20 | 4.5 | normal-text | pass |
| btn-secondary | \`#f8fafc\` | \`#172238\` | 15.18 | 4.5 | normal-text | pass |
| btn-secondary hover | \`#ffffff\` | \`#19253d\` | 15.29 | 4.5 | normal-text | pass |
| btn-primary (dark on accent) | \`#06111f\` | \`#38bdf8\` | 8.85 | 4.5 | normal-text | pass |
| nav tab | \`#8e9fad\` | \`#101626\` | 6.62 | 4.5 | normal-text | pass |
| nav tab active | \`#38bdf8\` | \`#121e31\` | 7.79 | 4.5 | normal-text | pass |
| nav group label | \`#8e9fad\` | \`#101626\` | 6.62 | 4.5 | normal-text | pass |
| nav tab badge | \`#8e9fad\` | \`#172238\` | 5.83 | 4.5 | normal-text | pass |
| table header | \`#8e9fad\` | \`#101626\` | 6.62 | 4.5 | normal-text | pass |
| table header sortable hover | \`#38bdf8\` | \`#172238\` | 7.41 | 4.5 | normal-text | pass |
| table cell | \`#cbd5e1\` | \`#121a2c\` | 11.69 | 4.5 | normal-text | pass |
| badge-success | \`#10b981\` | \`#123239\` | 5.38 | 4.5 | normal-text | pass |
| badge-warning | \`#f59e0b\` | \`#342e27\` | 6.25 | 4.5 | normal-text | pass |
| badge-danger | \`#fb7185\` | \`#342034\` | 5.59 | 4.5 | normal-text | pass |
| badge-info | \`#38bdf8\` | \`#18324b\` | 6.12 | 4.5 | normal-text | pass |
| badge-purple | \`#c084fc\` | \`#29234a\` | 5.55 | 4.5 | normal-text | pass |
| badge-subtle | \`#8e9fad\` | \`#172238\` | 5.83 | 4.5 | normal-text | pass |
| badge-coordinator | \`#f59e0b\` | \`#342e27\` | 6.25 | 4.5 | normal-text | pass |
| badge-worker | \`#10b981\` | \`#123239\` | 5.38 | 4.5 | normal-text | pass |
| chip | \`#8e9fad\` | \`#172238\` | 5.83 | 4.5 | normal-text | pass |
| ci-pill | \`#38bdf8\` | \`#162a40\` | 6.79 | 4.5 | normal-text | pass |
| ci-pill prior | \`#f59e0b\` | \`#292729\` | 6.90 | 4.5 | normal-text | pass |
| calibration provenance | \`#cbd5e1\` | \`#121a2c\` | 11.69 | 4.5 | normal-text | pass |
| calibration provenance prior | \`#f59e0b\` | \`#2d2a28\` | 6.64 | 4.5 | normal-text | pass |
| calibration provenance measured | \`#10b981\` | \`#122a35\` | 5.89 | 4.5 | normal-text | pass |
| source badge prior | \`#f59e0b\` | \`#342e27\` | 6.25 | 4.5 | normal-text | pass |
| source badge measured | \`#10b981\` | \`#122d36\` | 5.69 | 4.5 | normal-text | pass |
| source status active | \`#34d399\` | \`#17363c\` | 6.72 | 4.5 | normal-text | pass |
| source status past | \`#fbbf24\` | \`#2e2e2b\` | 8.18 | 4.5 | normal-text | pass |
| alert-danger | \`#fb7185\` | \`#291e31\` | 5.91 | 4.5 | normal-text | pass |
| alert-info | \`#7dd3fc\` | \`#15273c\` | 9.07 | 4.5 | normal-text | pass |
| highlight-red (worst solid surface) | \`#fb7185\` | \`#1d2b47\` | 5.24 | 4.5 | normal-text | pass |
| highlight-green (worst solid surface) | \`#10b981\` | \`#1d2b47\` | 5.56 | 4.5 | normal-text | pass |
| highlight-amber (worst solid surface) | \`#f59e0b\` | \`#1d2b47\` | 6.57 | 4.5 | normal-text | pass |
| highlight-purple (worst solid surface) | \`#c084fc\` | \`#1d2b47\` | 5.34 | 4.5 | normal-text | pass |
| chart legend item | \`#8e9fad\` | \`#0a0e17\` | 7.09 | 4.5 | normal-text | pass |
| chart provenance legend | \`#8e9fad\` | \`#0a0e17\` | 7.09 | 4.5 | normal-text | pass |
| card tag (chart-adjacent label) | \`#22d3ee\` | \`#121a2c\` | 9.60 | 4.5 | normal-text | pass |
| xp kpi label | \`#93a7bd\` | \`#121a2c\` | 7.03 | 4.5 | normal-text | pass |
| xp kpi value (22px bold, large) | \`#f8fafc\` | \`#121a2c\` | 16.59 | 3.0 | large-text | pass |
| xp stat (26px bold, large) | \`#f8fafc\` | \`#0a0e17\` | 18.45 | 3.0 | large-text | pass |
| xp status error | \`#f87171\` | \`#0a0e17\` | 6.98 | 4.5 | normal-text | pass |
| xp ratio | \`#f59e0b\` | \`#121a2c\` | 8.08 | 4.5 | normal-text | pass |
| pf insufficient cell | \`#8e9fad\` | \`#1e293b\` | 5.37 | 4.5 | normal-text | pass |
| pf plain text | \`#a5b4fc\` | \`#0a0e17\` | 9.68 | 4.5 | normal-text | pass |
| pf grain badge sdk | \`#38bdf8\` | \`#0a0e17\` | 9.01 | 4.5 | normal-text | pass |
| pf grain badge core | \`#c084fc\` | \`#0a0e17\` | 7.30 | 4.5 | normal-text | pass |
| pf grain badge all | \`#94a3b8\` | \`#0a0e17\` | 7.53 | 4.5 | normal-text | pass |
| pf grain option | \`#8e9fad\` | \`#121a2c\` | 6.38 | 4.5 | normal-text | pass |
| pf grain option name | \`#cbd5e1\` | \`#121a2c\` | 11.69 | 4.5 | normal-text | pass |
| pf toc chip (link on card) | \`#7dd3fc\` | \`#121a2c\` | 10.41 | 4.5 | normal-text | pass |

## Method

Ratios are computed, not estimated: sRGB relative luminance per WCAG 2.x
(`0.2126R + 0.7152G + 0.0722B` after the `c/12.92` /
`((c+0.055)/1.055)^2.4` linearisation), ratio `(L1+0.05)/(L2+0.05)`.
Translucent backgrounds (`rgba(...)` badges/alerts) are alpha-composited
over the solid surface they render on before the ratio is taken.
Reproduce the arithmetic with Node (available in-jail):

```bash
node -e '
const lum=h=>{h=h.replace("#","");const [r,g,b]=[0,2,4].map(i=>parseInt(h.slice(i,i+2),16)/255).map(x=>x<=0.03928?x/12.92:Math.pow((x+0.055)/1.055,2.4));return 0.2126*r+0.7152*g+0.0722*b};
const R=(a,b)=>{const x=lum(a),y=lum(b);return ((Math.max(x,y)+0.05)/(Math.min(x,y)+0.05)).toFixed(2)};
console.log(R("#8e9fad","#121a2c")); // -> 6.38 (text-secondary on card)'
```

WCAG AA thresholds: **4.5:1 normal text, 3:1 large text** (≥24px, or
≥18.66px bold). Every foreground below is used at normal size somewhere,
so the binding verdict is the 4.5:1 column outcome; no pair relies on the
large-text allowance to pass after the fix.

## Full pair matrix (solid surfaces)

Surfaces: primary `#0a0e17`, secondary `#101626`, tertiary `#172238`,
card `#121a2c`, card-hover `#19253d`, card-active `#1d2b47`
(`--bg-*` in style.css:3-9). 23 foregrounds × 6 surfaces = 138 computed
pairs. Minimum per row decides the verdict.

| Foreground | Use | primary | secondary | tertiary | card | card-hover | card-active |
|---|---|---:|---:|---:|---:|---:|---:|
| `--text-primary` `#cbd5e1` | body/table text | 13.00 | 12.14 | 10.70 | 11.69 | 10.30 | 9.50 |
| `--text-bright` `#f8fafc` | headings, values | 18.45 | 17.23 | 15.18 | 16.59 | 14.61 | 13.48 |
| `--text-secondary` `#8e9fad` | labels, placeholders | 7.09 | 6.62 | 5.83 | 6.38 | 5.62 | 5.18 |
| `--text-muted` `#93a7bd` | muted/SVG axis text (#93a7bd in app.js) | 7.81 | 7.30 | 6.43 | 7.03 | 6.19 | 5.71 |
| `--link` `#7dd3fc` | links, .alert-info | 11.58 | 10.81 | 9.52 | 10.41 | 9.17 | 8.46 |
| `--link-visited` `#c4b5fd` | visited links | 10.45 | 9.77 | 8.60 | 9.40 | 8.28 | 7.64 |
| `--link-hover` `#bae6fd` | hovered links | 14.54 | 13.59 | 11.97 | 13.08 | 11.52 | 10.63 |
| `--accent-blue` `#38bdf8` | info text, repo names | 9.01 | 8.42 | 7.41 | 8.10 | 7.14 | 6.58 |
| `--accent-cyan` `#22d3ee` | cyan text/code | 10.68 | 9.98 | 8.79 | 9.60 | 8.46 | 7.81 |
| `--accent-green` `#10b981` | success text | 7.61 | 7.11 | 6.26 | 6.84 | 6.03 | 5.56 |
| `--accent-amber` `#f59e0b` | warning text | 8.99 | 8.39 | 7.39 | 8.08 | 7.12 | 6.57 |
| `#c084fc` | purple text (lightened, style.css:960,1405) | 7.30 | 6.82 | 6.01 | 6.57 | 5.79 | 5.34 |
| `#34d399` | active source status | 10.04 | 9.38 | 8.26 | 9.03 | 7.95 | 7.34 |
| `#fbbf24` | past/empty status | 11.56 | 10.80 | 9.51 | 10.40 | 9.16 | 8.45 |
| `#f87171` | .xp-status.xp-error | 6.98 | 6.52 | 5.74 | 6.28 | 5.53 | 5.10 |
| `#94a3b8` | .pf-*/.snapshot-badge slate | 7.53 | 7.03 | 6.19 | 6.77 | 5.96 | 5.50 |
| `#a5b4fc` | .pf-plain | 9.68 | 9.04 | 7.97 | 8.71 | 7.67 | 7.08 |
| `#a78bfa` | chart legend text (app.js scatter) | 7.09 | 6.62 | 5.84 | 6.38 | 5.62 | 5.18 |
| `#f472b6` | chart legend text | 7.29 | 6.81 | 6.00 | 6.55 | 5.77 | 5.33 |
| `#fb923c` | chart stack/legend colour | 8.53 | 7.97 | 7.02 | 7.67 | 6.76 | 6.23 |
| `#ffffff` | .btn-secondary:hover, close hover | 19.30 | 18.03 | 15.88 | 17.36 | 15.29 | 14.11 |
| `--accent-red (before)` `#f43f5e` | badge-danger/.highlight-red/.alert-danger text, pre-fix | 5.26 | 4.91 | 4.33 | 4.73 | 4.16 | 3.84 |
| `#fb7185 (after)` | same three selectors, post-fix | 7.17 | 6.70 | 5.90 | 6.45 | 5.68 | 5.24 |

## Composite and accent-background pairs

Translucent backgrounds composited over the surface named; dark text on
solid accent fills listed separately. 17 further computed pairs.

| Pair | Effective bg | Ratio | AA normal |
|---|---|---:|---|
| badge-success #10b981 on rgba(16,185,129,.15)/card | rgb(18, 50, 57) | 5.37 | pass |
| badge-warning #f59e0b on rgba(245,158,11,.15)/card | rgb(52, 46, 39) | 6.24 | pass |
| badge-danger BEFORE #f43f5e on rgba(244,63,94,.15)/card | rgb(52, 32, 52) | 4.08 | **FAIL** |
| badge-danger AFTER #fb7185 on same bg | rgb(52, 32, 52) | 5.56 | pass |
| badge-info #38bdf8 on rgba(56,189,248,.15)/card | rgb(24, 50, 75) | 6.14 | pass |
| badge-purple #c084fc on rgba(168,85,247,.15)/card | rgb(41, 35, 74) | 5.54 | pass |
| badge-subtle #8e9fad on tertiary (solid) | rgb(23, 34, 56) | 5.83 | pass |
| ws-badge #10b981 on rgba(16,185,129,.1)/secondary | rgb(16, 38, 47) | 6.18 | pass |
| ws-badge.disconnected #f59e0b on rgba(245,158,11,.1)/secondary | rgb(39, 36, 35) | 7.17 | pass |
| alert-danger BEFORE #f43f5e on rgba(244,63,94,.1)/card | rgb(41, 30, 49) | 4.32 | **FAIL** |
| alert-danger AFTER #fb7185 on same bg | rgb(41, 30, 49) | 5.89 | pass |
| alert-info #7dd3fc on rgba(56,189,248,.08)/card | rgb(21, 39, 60) | 9.08 | pass |
| source-status-active #34d399 on rgba(52,211,153,.15)/card | rgb(23, 54, 60) | 6.70 | pass |
| source-status-past #fbbf24 on rgba(251,191,36,.12)/card | rgb(46, 46, 43) | 8.16 | pass |
| #06111f on --accent-blue #38bdf8 (btn-primary/time-slice.active) | rgb(56, 189, 248) | 8.85 | pass |
| #06111f on --accent-cyan #22d3ee (btn-primary:hover/inspect-hint active) | rgb(34, 211, 238) | 10.49 | pass |
| pf-insufficient #8e9fad on #1e293b | rgb(30, 41, 59) | 5.37 | pass |

## Findings and resolution

1. **FAIL (fixed): red text.** `--accent-red #f43f5e` as *text* failed AA
   at normal size in three selectors: `.badge-danger` (4.08 on its own
   tinted background), `.alert-danger` (4.32), and `.highlight-red`
   (4.33 on tertiary, 4.16 on card-hover). Fix, following the existing
   `#c084fc` precedent at style.css:960: those three selectors now use
   `#fb7185` for text (5.24–7.17 on every solid surface, 5.56/5.89 on
   their tinted backgrounds). `--accent-red` itself is unchanged where
   it is a border, fill or gauge stroke (non-text). No other selector
   changes.
2. **All other text pairs pass AA normal** on every surface they render
   on; the tightest passing rows are `--text-secondary` (min 5.18),
   `#a78bfa` chart legend text (5.18) and `#f87171` (5.10).
3. **Explicit non-text exclusions (not exceptions to AA text rules):**
   `--accent-indigo #6366f1` (3.16–4.32 as hypothetical text) and
   `--accent-purple #a855f7` are never text colours — indigo/purple
   appear only as gradient stops, bar fills and borders (style.css:1285,
   app.js output bar); purple *text* already uses lightened `#c084fc`.
   `#64748b` (`XP_OTHER_COLOR`, app.js) is a chart series fill only;
   ECharts legend text is `#8e9fad` and axis text `#93a7bd`, both in the
   matrix. Chart fills/strokes carry names via legend/tooltip text, so
   no information is colour-only.

## Explicit WCAG AA conformance statement

This section is the explicit exception record for the dashboard. It
lives here rather than in [`web-ux-qa.md`](./web-ux-qa.md) because this document holds
the computed pair data the statement is derived from; the live-count
record in [`web-ux-qa.md`](./web-ux-qa.md) section 4 points back here.

**Pairs below a threshold, pre-fix (all one family, all fixed):**
`--accent-red #f43f5e` used as normal-size text fell below 4.5:1 on
tertiary (4.33), card-hover (4.16) and card-active (3.84) in the solid
matrix, and on its own composited backgrounds as `.badge-danger`
(4.08) and `.alert-danger` (4.32). Each of those ratios is above
3:1, so the colour would have passed for large text only; it was
used at normal size, so no large-text justification was available
and none was claimed. Fix applied and landed: `.badge-danger`,
`.alert-danger` and `.highlight-red` text now uses `#fb7185`
(5.24 minimum on solid surfaces, 5.56/5.89 composited), as recorded
in Finding 1 above. No other computed pair — solid or composited —
was below 4.5:1, and none was below 3:1 except the non-text fills
named in Finding 3.

**Post-fix position — zero exceptions required:** after the red-text
fix, zero pairs fall below 4.5:1 for normal text and zero fall below
3:1 for large text, so no pair relies on the large-text allowance, a
disabled-state exemption, or any other justification. Count basis:
the 138 computed solid-surface pairs plus the 17 composited/accent
pairs above, cross-checked live by 168 rendered text nodes on the
audited UI (44 Explore + 85 Quota + 39 Performance, 0 failing, CDP
table below) and by 2,307 rendered text nodes across nine pages on
the redesigned UI (0 failing; [`web-ux-qa.md`](./web-ux-qa.md) section 4). The only
sub-threshold colours remaining in the codebase are the Finding 3
non-text exclusions — `--accent-indigo` and `--accent-purple` as
gradient stops, bar fills and borders, and `#64748b` as a chart
series fill — which are never text colours, carry their meaning via
legend/tooltip text that is itself in the passing matrix, and are
therefore outside the WCAG text-contrast thresholds rather than
exceptions to them. Canvas-internal ECharts rendering is likewise
outside both measurement methods (see Caveats below), not an
exception with a passing claim attached.

## CDP audit (live DOM)

Headless Chromium (CDP on 127.0.0.1:9222) against a locally built server,
per-view: click the nav tab, walk visible text nodes in the active panel,
compare computed `color` against the first opaque ancestor background,
AA threshold by computed size/weight. Adapted from
`/workspace/.yolo/durable/web-verify/contrast_audit.js` to iterate the
Explore/Quota/Performance tabs. Run after the fix (identical result
before the fix — the red selectors were not rendered on these three
views at audit time, which is exactly why the static audit above matters):

| View | Text elements checked | Failing text nodes |
|---|---:|---:|
| Explore (`tab-explore`) | 44 | **0** |
| Quota (`tab-quota`) | 85 | **0** |
| Performance (`tab-performance`) | 39 | **0** |

Caveats: the walker de-duplicates by parent element and skips hidden
panels, so counts are rendered-element counts for the live data present
at audit time, not a bound on all states. The in-page `effBg` walk takes
the first *opaque* ancestor, so translucent badge backgrounds are
audited exactly in the static composite table, not by CDP.

## Reproduce

Server + browser must live in one shell invocation in this jail
(background processes die between tool calls):

```bash
go build -o /tmp/tokenbadger-audit ./cmd/tokenbadger
/tmp/tokenbadger-audit web --port 18099 --host 127.0.0.1 --no-autosync &
chromium --headless=new --disable-gpu --no-sandbox \
  --remote-debugging-port=9222 --remote-debugging-address=127.0.0.1 about:blank &
curl -s http://127.0.0.1:18099/healthz   # {"status":"ok",...}
node /tmp/cdp_contrast.js http://127.0.0.1:18099/  # per-view checked/failCount JSON
kill %1 %2
```

(`/tmp/cdp_contrast.js` is the per-view adaptation of the durable
`contrast_audit.js` noted above; the static matrix needs only the Node
one-liner in Method plus the `:root` values at style.css:1-40.)

## Verification

```bash
go build ./...                                   # passed (static assets embedded)
go test ./cmd/tokenbadger/                       # FAIL: TestCurrentQuotaEndpoint only
uvx vantage-check check --strict docs/qa/contrast-audit.md
```

`TestCurrentQuotaEndpoint` ("openai-codex not found in current plans")
is the pre-existing, unrelated failure: this change touches only three
`color` declarations in embedded CSS and cannot affect the quota
endpoint's plan list.
