package derive

import (
	"sort"
	"time"

	"github.com/mschulkind-oss/tokenbadger/internal/local"
	"github.com/mschulkind-oss/tokenbadger/internal/pricing"
)

// Projects is catalog entry 2: the one project ranking. Both the web handler
// and `tokenbadger projects` call it; neither computes.
//
// The window total is pricing.Rollup over every matched row (exactly
// PriceRollup's blended), while each row is priced by the same repricer over
// its own rows. A row whose rollup is null is counted in UnknownRows and
// contributes nothing to KnownCost, which is the share denominator.
func Projects(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) ProjectRanking {
	rows, sessions, rowsWithoutSession := projectRows(res, f, card, subs)

	roll := PriceRollup(res, f, card, subs)
	total := roll.Blended

	known := 0.0
	unknown := 0
	for i := range rows {
		if rows[i].BlendedCost == nil {
			unknown++
			continue
		}
		known += *rows[i].BlendedCost
	}
	for i := range rows {
		if rows[i].BlendedCost != nil && known != 0 {
			share := *rows[i].BlendedCost / known * 100
			rows[i].SharePct = &share
		}
	}

	attachDelta(rows, res, f, card, subs)

	sortProjectRows(rows)

	return ProjectRanking{
		Window:             windowOf(f),
		TotalBlendedCost:   total,
		KnownCost:          known,
		UnknownRows:        unknown,
		Sessions:           sessions,
		RowsWithoutSession: rowsWithoutSession,
		DeltaBasis:         DeltaBasisPreviousEqualWindow,
		Rows:               rows,
		matched:            roll.Matched,
		grain:              roll.Grain,
	}
}

// DeltaBasisPreviousEqualWindow is the only delta basis this derivation
// states; the provenance line maps it through a one-entry table.
const DeltaBasisPreviousEqualWindow = "previous_equal_window"

// DeltaNullReason values name why a row has no delta instead of inventing
// one.
const (
	DeltaNullOpenWindow       = "open_window"
	DeltaNullNoPreviousRow    = "no_previous_row"
	DeltaNullUnknownCost      = "unknown_cost"
	DeltaNullZeroPreviousCost = "zero_previous_cost"
)

// Window is the effective window the ranking covered; an open bound is
// omitted rather than serialized as the zero time.
type Window struct {
	Since string `json:"since,omitempty"`
	AsOf  string `json:"as_of,omitempty"`
}

func windowOf(f Filter) Window {
	w := Window{}
	if !f.Since.IsZero() {
		w.Since = f.Since.UTC().Format(time.RFC3339)
	}
	if !f.AsOf.IsZero() {
		w.AsOf = f.AsOf.UTC().Format(time.RFC3339)
	}
	return w
}

// ProjectRanking is the payload both consumers serialize.
type ProjectRanking struct {
	Window             Window       `json:"window"`
	TotalBlendedCost   *float64     `json:"total_blended_cost"`
	KnownCost          float64      `json:"known_cost"`
	UnknownRows        int          `json:"unknown_rows"`
	Sessions           int          `json:"sessions"`
	RowsWithoutSession int          `json:"rows_without_session"`
	DeltaBasis         string       `json:"delta_basis"`
	Rows               []ProjectRow `json:"rows"`

	// matched and grain are the window rollup's evidence facts for the
	// envelope; they are not part of the ranking payload.
	matched int
	grain   string
}

// MatchedRows is the number of additive observations the window priced.
func (r ProjectRanking) MatchedRows() int { return r.matched }

// EvidenceGrain is the grain PriceRollup named for the same window.
func (r ProjectRanking) EvidenceGrain() string { return r.grain }

// ProjectRow is one repo's canonical totals. Token fields are null when any
// contributing row's value is unavailable: a partial sum is never presented
// as complete.
type ProjectRow struct {
	Repo               string           `json:"repo"`
	BlendedCost        *float64         `json:"blended_cost"`
	ActualCost         *float64         `json:"actual_cost"`
	ShadowCost         *float64         `json:"shadow_cost"`
	TokensIn           *int64           `json:"tokens_in"`
	TokensUncached     *int64           `json:"tokens_uncached"`
	TokensCached       *int64           `json:"tokens_cached"`
	TokensOut          *int64           `json:"tokens_out"`
	Sessions           int              `json:"sessions"`
	RowsWithoutSession int              `json:"rows_without_session"`
	SharePct           *float64         `json:"share_pct"`
	DeltaPct           *float64         `json:"delta_pct"`
	DeltaNullReason    string           `json:"delta_null_reason,omitempty"`
	DominantModel      *string          `json:"dominant_model"`
	Explain            *pricing.Explain `json:"explain,omitempty"`

	// cost keeps the priced components with their null reasons for the
	// consumer's explain block; it is never serialized.
	cost pricing.Cost
}

// Priced is the row's priced components with null reasons, so a consumer can
// attach the explain block without repricing.
func (r ProjectRow) Priced() pricing.Cost { return r.cost }

// projectRows groups the matched additive rows by repo and prices each group
// with the same repricer the window total uses. It also returns the window's
// distinct session count (counted over all matched rows, never summed across
// repos) and the count of rows with no session key.
func projectRows(res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) ([]ProjectRow, int, int) {
	type group struct {
		rows               []local.Observation
		mixes              []pricing.Mix
		sessions           map[string]struct{}
		rowsWithoutSession int
		input, cacheRead   *int64
		inputNil           bool
		cacheNil           bool
		output             *int64
		outputNil          bool
	}
	groups := map[string]*group{}
	var order []string
	sessionSet := map[string]struct{}{}
	rowsWithoutSession := 0

	for _, o := range res.Observations {
		if !f.matches(o) || o.Disposition == "ambiguous_identity" {
			continue
		}
		if o.Session == "" {
			rowsWithoutSession++
		} else {
			sessionSet[o.Session] = struct{}{}
		}
		g, ok := groups[o.Repo]
		if !ok {
			g = &group{sessions: map[string]struct{}{}}
			groups[o.Repo] = g
			order = append(order, o.Repo)
		}
		g.rows = append(g.rows, o)
		g.mixes = append(g.mixes, MixOf(o))
		if o.Session == "" {
			g.rowsWithoutSession++
		} else {
			g.sessions[o.Session] = struct{}{}
		}
		g.input, g.inputNil = addToken(g.input, o.Tokens.Input.Value, g.inputNil)
		g.cacheRead, g.cacheNil = addToken(g.cacheRead, o.Tokens.CacheRead.Value, g.cacheNil)
		g.output, g.outputNil = addToken(g.output, o.Tokens.Output.Value, g.outputNil)
	}

	rows := make([]ProjectRow, 0, len(order))
	for _, repo := range order {
		g := groups[repo]
		roll := rollupObservations(g.rows, card, subs)
		mixed := rowsHaveMixedGrains(g.rows)
		row := ProjectRow{
			Repo:               repo,
			BlendedCost:        roll.Blended,
			ActualCost:         roll.Actual,
			ShadowCost:         roll.Shadow,
			Sessions:           len(g.sessions),
			RowsWithoutSession: g.rowsWithoutSession,
			cost:               roll.Cost,
		}
		if !mixed {
			if !g.inputNil {
				row.TokensUncached = g.input
			}
			if !g.cacheNil {
				row.TokensCached = g.cacheRead
			}
			if !g.outputNil {
				row.TokensOut = g.output
			}
			if !g.inputNil && !g.cacheNil && g.input != nil && g.cacheRead != nil {
				in := *g.input + *g.cacheRead
				row.TokensIn = &in
			}
			row.DominantModel = dominantModel(g.mixes, card, subs)
		}
		rows = append(rows, row)
	}
	return rows, len(sessionSet), rowsWithoutSession
}

// addToken accumulates one token field, remembering whether any contributor
// was unavailable so the sum can be null instead of silently partial.
func addToken(sum *int64, v *int64, missing bool) (*int64, bool) {
	if v == nil || missing {
		return nil, true
	}
	if sum == nil {
		n := *v
		return &n, false
	}
	n := *sum + *v
	return &n, false
}

// dominantModel is the alias with the largest blended cost, priced by the
// same repricer. No token fallback: a cost-unknown row has no dominant model
// rather than a column ranked by a different metric.
func dominantModel(mixes []pricing.Mix, card *pricing.Card, subs []pricing.Subscription) *string {
	byModel := map[string][]pricing.Mix{}
	var models []string
	for _, m := range mixes {
		if _, ok := byModel[m.Model]; !ok {
			models = append(models, m.Model)
		}
		byModel[m.Model] = append(byModel[m.Model], m)
	}
	var best *string
	bestCost := 0.0
	for _, model := range models {
		blended := pricing.Rollup(byModel[model], card, subs).Blended
		if blended == nil {
			continue
		}
		if best == nil || *blended > bestCost || (*blended == bestCost && model < *best) {
			name := model
			best, bestCost = &name, *blended
		}
	}
	return best
}

// attachDelta compares each row with the previous equal-length window. An
// open window has no width to mirror, and a repo absent from the previous
// window has no delta, both named rather than guessed.
func attachDelta(rows []ProjectRow, res local.Result, f Filter, card *pricing.Card, subs []pricing.Subscription) {
	open := f.Since.IsZero() || f.AsOf.IsZero() || !f.Since.Before(f.AsOf)
	if open {
		for i := range rows {
			rows[i].DeltaNullReason = DeltaNullOpenWindow
		}
		return
	}
	width := f.AsOf.Sub(f.Since)
	prevFilter := Filter{
		Since:     f.Since.Add(-width),
		AsOf:      f.Since.Add(-time.Nanosecond),
		Projects:  f.Projects,
		Models:    f.Models,
		Providers: f.Providers,
		Agent:     f.Agent,
		Role:      f.Role,
		ModelType: f.ModelType,
	}
	prevRows, _, _ := projectRows(res, prevFilter, card, subs)
	prev := map[string]*float64{}
	for _, r := range prevRows {
		prev[r.Repo] = r.BlendedCost
	}
	for i := range rows {
		before, ok := prev[rows[i].Repo]
		switch {
		case !ok:
			rows[i].DeltaNullReason = DeltaNullNoPreviousRow
		case before == nil || rows[i].BlendedCost == nil:
			rows[i].DeltaNullReason = DeltaNullUnknownCost
		case *before == 0:
			rows[i].DeltaNullReason = DeltaNullZeroPreviousCost
		default:
			delta := (*rows[i].BlendedCost - *before) / *before * 100
			rows[i].DeltaPct = &delta
		}
	}
}

// sortProjectRows pins the presentation order the CLI and the table share:
// known-cost rows by blended desc, then unknown rows by tokens_in+tokens_out
// desc with null-token rows last, repo asc as every tie-break.
func sortProjectRows(rows []ProjectRow) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if (a.BlendedCost == nil) != (b.BlendedCost == nil) {
			return a.BlendedCost != nil
		}
		if a.BlendedCost != nil {
			if *a.BlendedCost != *b.BlendedCost {
				return *a.BlendedCost > *b.BlendedCost
			}
			return a.Repo < b.Repo
		}
		ta, oka := unknownTokenKey(a)
		tb, okb := unknownTokenKey(b)
		if oka != okb {
			return oka
		}
		if oka && ta != tb {
			return ta > tb
		}
		return a.Repo < b.Repo
	})
}

// unknownTokenKey is the unknown block's ordering key; false means the row
// has an unavailable token count, which sorts last (an unknown count is not
// a small one).
func unknownTokenKey(r ProjectRow) (int64, bool) {
	if r.TokensIn == nil || r.TokensOut == nil {
		return 0, false
	}
	return *r.TokensIn + *r.TokensOut, true
}
