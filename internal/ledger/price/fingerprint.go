package price

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// FingerprintVersion is part of every model fingerprint. Bump it whenever Price's model resolution (resolve),
// row selection or arithmetic changes, so a fingerprint taken by older code never matches one taken by newer
// code and every fact is re-priced under the new rules.
const FingerprintVersion = 1

// fpRow is every field of a converted catalog row that Price reads. Cosmetic catalog fields (source_url,
// checked_on, confidence, notes) never reach a row, so they cannot move a fingerprint.
type fpRow struct {
	Model, Route, Tier string
	From, Before       string // RFC 3339 with nanoseconds; "" unbounded
	Base, Long         fpRates
	LongThreshold      *int64
	RateID             string
	Durations          []string
}

type fpRates struct {
	Input, Output, CacheRead int64
	Writes                   map[string]int64 // JSON encodes map keys sorted
}

func fpTime(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// Fingerprints returns, for each catalog model id, a SHA-256 digest over all of that model's rows in a
// canonical order: route, tier, effective bounds, integer rates, cache write durations, the long-context
// threshold and the long-context rates the multipliers produce. Two catalogs whose fingerprints for a model
// are equal price any request that resolves to that model identically.
func (c *Catalog) Fingerprints() map[string]string {
	byModel := map[string][]string{}
	for _, r := range c.rows {
		b, err := json.Marshal(fpRow{Model: r.model, Route: r.route, Tier: r.tier, From: fpTime(r.from), Before: fpTime(r.before),
			Base:          fpRates{r.base.input, r.base.output, r.base.cacheRead, r.base.writes},
			Long:          fpRates{r.long.input, r.long.output, r.long.cacheRead, r.long.writes},
			LongThreshold: r.longThreshold, RateID: r.rateID, Durations: r.durations})
		if err != nil {
			panic(err) // only strings, integers and maps of them
		}
		byModel[r.model] = append(byModel[r.model], string(b))
	}
	out := make(map[string]string, len(byModel))
	for m, rows := range byModel {
		sort.Strings(rows)
		sum := sha256.Sum256([]byte("price-fingerprint-v" + strconv.Itoa(FingerprintVersion) + "\n" + strings.Join(rows, "\n")))
		out[m] = hex.EncodeToString(sum[:])
	}
	return out
}

// ResolvesSame returns the catalog model id that an observed model and wire model resolve to under c, and
// whether they resolve to the same model and the same route when the catalog's model ids are oldModels
// instead. Resolution reads only the set of model ids, so equal answers here and equal fingerprints for the
// model mean Price returns the same result under both catalogs for any request with these two ids.
func (c *Catalog) ResolvesSame(oldModels map[string]bool, model, wire string) (string, bool) {
	nm, nr := resolve(c.known, model)
	om, or := resolve(oldModels, model)
	_, nw := resolve(c.known, wire)
	_, ow := resolve(oldModels, wire)
	return nm, nm == om && nr == or && nw == ow
}

// RateIDs lists the rate ids of a catalog model's rows, sorted.
func (c *Catalog) RateIDs(model string) []string {
	var out []string
	for _, r := range c.rows {
		if r.model == model {
			out = append(out, r.rateID)
		}
	}
	sort.Strings(out)
	return out
}
