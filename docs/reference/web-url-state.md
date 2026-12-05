---
title: "Web URL state — the global scope grammar"
date: 2026-10-21
status: accepted
tags: [reference, web, url-state, scope, tags, last-seen]
summary: "The seven canonical URL parameters every dashboard tab reads, the six range presets, the precedence rules, and the client-only last-seen token. One grammar, defined in internal/uistate and mirrored in web/static/url_state.js against shared test vectors."
vantage:
  status-chip: true
---

# Web URL state — the global scope grammar

**Status:** CURRENT (R0). One grammar defines the global scope; the browser
hash and the API query are two encodings of it. The canonical implementation
is `internal/uistate` (`scope.go`), and `cmd/tokenbadger/web/static/url_state.js`
mirrors it. Both sides load `web/static/uistate_vectors.json` and must satisfy
every vector, so a behavior outside the vectors is outside the contract.

## 1. Parameters

The browser form is a hash route: `#/projects?range=8h&project=alpha,beta`.
The API form is a query string with the same names, except `project` is
`repo` on the API side — that is the only renamed pair.

| Param | Type | Encoding | Default | Empty semantics |
| :--- | :--- | :--- | :--- | :--- |
| `range` | preset token | `last-seen\|8h\|24h\|7d\|30d\|custom` | `24h` | absent = `24h` |
| `since` | RFC3339 | seconds precision | unset | open start; only legal with `range=custom` |
| `as_of` | RFC3339 | seconds precision | unset (= now) | with a preset it pins the evaluation instant |
| `project` (`repo` on the API) | multi | comma-separated; repeated keys also accepted | empty = all | empty = all |
| `model` | multi | same | empty = all | empty = all |
| `provider` | multi | same | empty = all | empty = all |
| `tag` | multi | same | empty = all | empty = all; unknown tag = 400 |

Page-local parameters (`sort`/`dir` on Projects and Coordination,
`grain`/`sense`/`hide`/`mode`/`panel` on Models, `at`/`sort`/`dir`/`grain` on
the session list and detail) are a separate layer. No key belongs to both
layers. `grain` is not a canonical key: the Models page and the session detail
carry a page-local one ([§6](#6-pages)).

## 2. Presets

`last-seen | 8h | 24h | 7d | 30d | custom`. The older Explore set
(`today`, `month`, `all`) is removed: every query is explicit about its window
and tag scope. `custom` requires both `since` and `as_of`; missing either, or
`since >= as_of`, fails closed with a chrome-level notice (the server answers
`400 {"error":"custom_range_incomplete"}`).

## 3. Precedence

1. `range=custom` requires both bounds; otherwise fail closed to `24h`.
2. `since` is ignored outside `custom`; `as_of` still pins a preset's instant.
   A CLI-style call that names `since` with no `range` at all is a custom
   window: there is no preset for the rule to protect.
3. `tag` intersects the window; it never extends it. An empty intersection
   renders the empty state, never unscoped rows.
4. Multiple tags are a union. A derivation that would emit one
   stability/aggregate number across tags emits per-tag numbers instead;
   ranking/total derivations may sum across tags with the tags named.
5. Dimensions AND across dimensions, OR within one. Unknown dimension values
   yield empty, not an error. An unknown `tag` is a `400`, never all data.
6. No surface-local range or filter except the grain selector and the
   Abs/% toggle.

## 4. `last-seen`

`last-seen` is a **client-only** token: the browser resolves it to concrete
`since`/`as_of` before any request, and the server rejects the token with
`400 {"error":"last_seen_client_only"}` so a pasted deep link fails loudly
instead of silently meaning something else.

- One timestamp per browser, `localStorage['tb.lastSeen']`; no server state.
- Resolve before update: `since = clamp(min(stored, now − 8h), now − 7d, now)` —
  the 8h floor is `derive.BriefFloor` (one Go definition, mirrored as
  `FLOOR_MS` in `web/static/lastseen.js`); with nothing stored, `since = now − 8h`
  and the notice `no previous visit recorded — showing last 8h`.
- Store on `visibilitychange` (hidden) and `unload` only, never on load.

## 5. Deep links

Every change writes the full scope into the hash. Preset and scope commits
push a history entry; slider and typing flows replace it. Defaults are omitted
from the serialized form, so a canonical hash is its own round-trip and two
tabs opened from the same URL decode to an identical scope. Unknown parameters
survive parse→build and are ignored on apply.

## 6. Pages

`PAGES` is exactly `['brief', 'projects', 'models', 'coordination', 'cache',
'sessions']`: the five nav surfaces plus the session drill route. The seven
retired measurement slugs (`explore`, `breakdown`, `performance`, `calibration`,
`quota`, `edges`, `sources`) are `LEGACY_REDIRECTS` sources, never `PAGES`
entries. A retired hash redirects **permanently** onto a live page
([the internal CLI reference](internal-cli.md#3-the-redirect-map-and-the-two-release-notice-window));
the notice and the client-side hit counter (`localStorage['tb.legacyHits']`)
go silent after two landed releases that touch `web/static`, and the map stays.
A hash that names no page and no redirect lands on `#/brief` with the "that view
moved" notice. `#/sessions/<key>` never redirects.

`#/brief` is the absent-hash default landing page and carries **no** page-local
parameter: its state is the canonical scope, and its surface default range is
`last-seen` (resolved in the browser to a concrete custom window; every other
surface keeps the global `24h`).

`#/models` (R3) is a page of this scheme. Its canonical scope is the seven
parameters; its page-local `SPECS` entry carries five selectors:
`grain` (a timing grain — `sdk|tokstats|legacy_tokrate|core|or-upstream`, empty
= the server's most-populated default), `sense` (`shadow|actual`, default
`shadow`, the waste ranking's cost sense), `hide` (a comma-separated list
of mix-trend series the legend has toggled off), `mode` (`pct|abs`, default
`pct`, the mix table's share form, the R3 review's P2-4) and
`panel` (`efficiency|providers`, a **scroll-only** selector: it scrolls the
named card into view and changes no data; unknown values are ignored like any
unknown param). `url_state.encodePage` is the
one serializer that writes both layers into one hash (canonical params first,
page-local second), so a scope change keeps the page's selectors and a deep
link reproduces them. The R2 first-seen event now links `#/models` (PA-15's
trigger fired).

`#/cache` (R4) is the Cache surface — hit-rate trend, total-vs-uncached split,
savings at the pinned card, flapping — and it carries **no** page-local
parameter: its state is the canonical scope alone. The retired Cache Lifetimes
panel took a `vendor` selector; `SPECS.cache` is now empty (PA-8), so a pre-R4
`#/cache?vendor=…` link still parses (unknown params are preserved) and the page
ignores it. A tag-band click writes the canonical `tag` key — one slug — through
the same serializer every page uses, and the chip's ✕ clears it; the server
intersects the window with that tag and answers `400 unknown_tag` for a slug that
resolves to no current record. With two or more tags the payload emits per-tag
aggregates and no single window rate, because differently-tagged regimes are
never blended.

`#/sessions` (R5) is the additive session list and `#/sessions/<key>` is one
session's detail, where `<key>` is the **path tail**, not a query key (PA-R5-1).
The key is `derive.SessionKey` = the collector's `session_key`, 24 lowercase hex
characters; a tail that is not that shape, or a tail on a page that owns no key,
is `route_invalid`. The list reads the page-local `at` (an RFC3339 instant set
by the peak-concurrency click, which keeps only the sessions active then) and
the detail reads `grain`; both also take `sort`/`dir`. Legacy
`#/sessions?repo=…` and `?q=…` links map onto the canonical `project` scope, and
`#/coordination` is a page whose state is the canonical scope plus `sort`/`dir`
— a run row's lane expansion is in-memory state, never a URL key.

The Coordination page (`#/coordination`, R5) is `coordination.js` over the two
route slices: the strip, the per-project share table and the per-run table.
Its `SPECS` entry carries `sort` (`project|runs|tokens|cost|retry|outcome`,
default `cost`) and `dir`; a run row's lane expansion is in-memory state
(`state.coordinationExpanded`), never a URL key (PA-R5-7), and the page adds no
filter beyond that ordering — range/tag/project/model/provider are the canonical
scope. `PAGES` carries `coordination`: a page missing from that list parses as
`page:''`, which would leave `sort`/`dir` inert (the silent failure this list
exists to prevent).

`#/sessions` renders `session.js`: the list (session, project, model(s),
started, tokens, blended cost, outcome) and the detail (`#/sessions/<key>`). The
detail keeps the arrival scope, so the window it shows is the window the outlier
did, and both hops are one `pushState` of one hash. `scroll_restore.js` keeps one
saved position per hash: `app.js` sets `history.scrollRestoration = 'manual'`,
saves `window.scrollY` under the outgoing hash, and restores it after the render
a `popstate` triggers. A hash with no saved entry restores nothing — never `0`,
which would jump a fresh view to the top.

`#/projects` is a page of this scheme: `sort` (`repo|cost|tokens|sessions|share|delta|model`)
and `dir` (`asc|desc`) live in its `SPECS` entry, and the global `project`
parameter is the page's scope. A table row click writes `project=<repo>` into
the hash (single-select); a second click on the same row clears it. The
`scoped: <repo> ✕` chip is chrome next to the range presets, rendered from
`parseScope(location.hash).scope.project` on every page, and ✕ clears it
everywhere. The deleted client-side cost sums are no longer a source of any
total: per-project dollars come from `/api/v1/projects/summary` only.

## 7. Endpoints

Every windowed `/api/v1/` derivation route (`/explore/*`, `/performance/*`,
`/costs/price`, `/projects/summary`, `/brief`, `/models`, `/cache`,
`/coordination/*`, `/sessions`, `/tags`) parses the canonical scope through the
same grammar as the browser hash, so a pasted scope means the same thing to a
browser and an agent. R6 retired the web surfaces, not these routes: the
retired pages' endpoints are now the agent JSON contract listed in
[the internal CLI reference](internal-cli.md#2-the-retained-endpoint-contract).

- The response is the one envelope (design [§6](../design/ui/r0-foundations.md#6-agent-contract)): `data` plus `coverage`,
  `warnings`, `matched`, `limited`, `sdk_limited`, `partial`, `as_of`,
  `scope`, `grain`, `n`, `n_unit`, `rate_card_version`,
  `subscription_model_version`, `tag_scope`, `stale` and `agent_link`.
  `grain` names one grain; an all-grains request is answered with the
  most-populated one (`PickGrain`), never `all`.
- `range=last-seen` is `400 {"error":"last_seen_client_only"}` on every route:
  the token is resolved in the browser ([§4](#4-last-seen)) and never reaches the server.
- An unknown `tag` is `400 {"error":"unknown_tag"}`, never all data.
- A named `range` scopes the window only where the caller names no bound:
  explicit `since`/`as_of` (or the explore routes' `until` alias) win, so a
  drilled period and a preset deep link both mean what they say. A call with neither
  a bound nor a named range keeps the pre-R0 open window (PA-12): no lower
  bound, and `as_of` is the snapshot instant the handler read — an open
  window reports a real collection time, never the zero time.
- The canonical `project` dimension is the API's `repo` filter, so
  `#/projects?project=alpha` asks the projects route for that project; the
  explore routes keep a page-local `repo` drilldown as the narrower filter.
- The `scope` block echoes what was parsed (range, dimensions, tag and a
  pinned `as_of`), and `agent_link.endpoint` reproduces the request.
- `/api/v1/coordination/{rollups,runs,runs/<runKey>/lanes}` are three slices of
  one `derive.Coordination` payload for one window: the rollup strip with the
  per-project share table, the per-run rows, and one run's lanes. `n`/`n_unit`
  are the run count and `runs`; `grain` is `workflow_agent`. An unknown run key
  is `404 {"error":"unknown_run"}`. `tokenbadger coordination --view
  rollups|runs|lanes [--run <runKey>]` emits byte-identical `data` for the same
  window, and `--view all` (the default) emits the whole payload.
- `/api/v1/sessions` is the ranked additive session list (`n`/`n_unit` =
  session count / `sessions`) and `/api/v1/sessions/<key>` is one session's
  vitals (`n`/`n_unit` = request rows / `requests`); both read the page-local
  `at` (list) and `grain` (detail) params. An unknown key is
  `404 {"error":"unknown_session"}` — never an empty payload. The literal
  legacy routes `/api/v1/sessions/{summary,query,repo,time-breakdown,
  time-increment-detail}` keep their own handlers: a literal pattern is more
  specific than the `<key>` wildcard, so none of them is swallowed.
  `tokenbadger session [--key <key>] [--grain <grain>] [--at <instant>]` emits
  the same `data` as the matching route.
- `/api/v1/models` additionally reads the page-local `grain` and `sense`
  query params (the same two the page's URL carries, PA-4); an unknown value
  is `400 {"error":"invalid_grain"}` / `invalid_sense`, and `grain=all`
  resolves to the most-populated grain rather than pooling.
