# Vendored frontend dependency

- `echarts.min.js` — Apache ECharts 6.1.0, full UMD build, downloaded from
  https://cdn.jsdelivr.net/npm/echarts@6.1.0/dist/echarts.min.js
- `LICENSE.echarts` — Apache License 2.0 (also stamped in the dist header).

Why vendored instead of CDN: this dashboard is air-gapped by design
(see footer: "Air-gapped Read-only Architecture"), so no runtime CDN.

Used by: Explore bucket chart (`xp-chart` container, `app.js`
`xpRenderBucketChart`), SVG renderer, built-in `dark` theme with
dashboard palette overrides. Click a stack segment to drill into that
group; the table below keeps per-bucket links and full periods.
