// Package price converts token counts to exact integer pico-dollar list-price
// estimates using the checked-in Bedrock catalog.
package price

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	bedrockspend "github.com/mschulkind-oss/bedrock-spend"
)

type Tokens struct{ Input, Output, CacheRead, CacheWrite5m, CacheWrite1h, CacheWriteUnsplit *int64 }

type Request struct {
	Model     string
	WireModel string
	Tier      string
	At        time.Time
	HasTime   bool
	Tokens    Tokens
	// UnsplitDuration is the cache write duration an unsplit count is priced at when the
	// rate row offers it; otherwise the row's shortest duration is used.
	UnsplitDuration string
}

type Result struct {
	Priced           bool
	CostPico         int64
	RateID           string
	Reason           string
	CatalogModel     string
	Route            string
	RouteAssumed     bool
	DurationInferred bool
	LongContext      bool
}

const picoPerUSD = 1_000_000_000_000

type rates struct {
	input, output, cacheRead int64
	writes                   map[string]int64
}

type row struct {
	model, route, tier string
	from, before       *time.Time
	base               rates
	longThreshold      *int64
	long               rates
	rateID             string
	durations          []string // sorted shortest first
}

type family struct {
	id      string
	family  string
	version []int
}

type Catalog struct {
	revision string
	rows     []row
	known    map[string]bool
	families []family
	// provider holds the provider_entries rows: rates a provider other than Bedrock publishes. They are priced
	// only by PriceRoute, by exact model id, and take no part in rows, known, families or Fingerprints, so
	// they cannot change how any Bedrock request resolves or is priced.
	provider []row
}

type rawCatalog struct {
	Revision        string   `json:"revision"`
	PerTokens       int64    `json:"per_tokens"`
	Entries         []rawRow `json:"entries"`
	ProviderEntries []rawRow `json:"provider_entries"`
}

type rawRow struct {
	Model           string            `json:"model"`
	Route           string            `json:"route"`
	Tier            string            `json:"tier"`
	EffectiveFrom   *string           `json:"effective_from"`
	EffectiveBefore *string           `json:"effective_before"`
	Input           string            `json:"input"`
	Output          string            `json:"output"`
	CacheRead       string            `json:"cache_read"`
	CacheWrite      map[string]string `json:"cache_write"`
	LongThreshold   *int64            `json:"long_context_threshold"`
	LongMultipliers map[string]string `json:"long_multipliers"`
	RateID          string            `json:"rate_id"`
}

var decimalRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

func parseDecimal(s string) (*big.Rat, error) {
	if !decimalRe.MatchString(s) {
		return nil, fmt.Errorf("invalid decimal %q", s)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("invalid decimal %q", s)
	}
	return r, nil
}

func picoPerToken(s string, perTokens int64) (int64, error) {
	r, err := parseDecimal(s)
	if err != nil {
		return 0, err
	}
	r.Mul(r, new(big.Rat).SetInt64(picoPerUSD))
	r.Quo(r, new(big.Rat).SetInt64(perTokens))
	return ratToInt64(r, s)
}

func ratToInt64(r *big.Rat, what string) (int64, error) {
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, fmt.Errorf("rate %q is not an exact integer number of pico-dollars per token", what)
	}
	return r.Num().Int64(), nil
}

func Load(b []byte) (*Catalog, error) {
	if len(b) == 0 {
		b = bedrockspend.Catalog
	}
	var raw rawCatalog
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("invalid catalog JSON: %w", err)
	}
	if raw.Revision == "" {
		return nil, errors.New("catalog has no revision")
	}
	if len(raw.Entries) == 0 {
		return nil, errors.New("catalog has no entries")
	}
	n := raw.PerTokens
	if n < 1 {
		return nil, errors.New("per_tokens must be a power of ten")
	}
	for n > 1 && n%10 == 0 {
		n /= 10
	}
	if n != 1 {
		return nil, errors.New("per_tokens must be a power of ten")
	}
	c := &Catalog{revision: raw.Revision, known: map[string]bool{}}
	for i, e := range raw.Entries {
		r, err := convertRow(e, raw.PerTokens)
		if err != nil {
			return nil, fmt.Errorf("entry %d (%s): %w", i, e.RateID, err)
		}
		c.rows = append(c.rows, r)
		c.known[r.model] = true
	}
	for i, e := range raw.ProviderEntries {
		r, err := convertRow(e, raw.PerTokens)
		if err != nil {
			return nil, fmt.Errorf("provider entry %d (%s): %w", i, e.RateID, err)
		}
		c.provider = append(c.provider, r)
	}
	seen := map[string]bool{}
	for m := range c.known {
		if f, ok := parseFamily(m); ok && !seen[m] {
			seen[m] = true
			c.families = append(c.families, f)
		}
	}
	sort.Slice(c.families, func(i, j int) bool { return c.families[i].id < c.families[j].id })
	return c, nil
}

func convertRow(e rawRow, perTokens int64) (row, error) {
	r := row{model: e.Model, route: e.Route, tier: e.Tier, longThreshold: e.LongThreshold, rateID: e.RateID}
	var err error
	if r.model == "" || r.route == "" || r.tier == "" {
		return r, errors.New("model, route and tier are required")
	}
	if r.from, err = effectiveTime(e.EffectiveFrom); err != nil {
		return r, err
	}
	if r.before, err = effectiveTime(e.EffectiveBefore); err != nil {
		return r, err
	}
	if r.base.input, err = picoPerToken(e.Input, perTokens); err != nil {
		return r, err
	}
	if r.base.output, err = picoPerToken(e.Output, perTokens); err != nil {
		return r, err
	}
	if r.base.cacheRead, err = picoPerToken(e.CacheRead, perTokens); err != nil {
		return r, err
	}
	r.base.writes = map[string]int64{}
	for d, s := range e.CacheWrite {
		if _, err := durationMinutes(d); err != nil {
			return r, err
		}
		if r.base.writes[d], err = picoPerToken(s, perTokens); err != nil {
			return r, err
		}
		r.durations = append(r.durations, d)
	}
	// Map order is random: equal durations spelled differently ("60m", "1h") tie-break by spelling, so the
	// shortest-duration choice and the model fingerprint are the same on every load.
	sort.SliceStable(r.durations, func(i, j int) bool {
		a, _ := durationMinutes(r.durations[i])
		b, _ := durationMinutes(r.durations[j])
		return a < b || (a == b && r.durations[i] < r.durations[j])
	})
	r.long = rates{input: r.base.input, output: r.base.output, cacheRead: r.base.cacheRead, writes: map[string]int64{}}
	for d, v := range r.base.writes {
		r.long.writes[d] = v
	}
	if r.longThreshold == nil {
		if len(e.LongMultipliers) > 0 {
			return r, errors.New("long_multipliers without long_context_threshold")
		}
		return r, nil
	}
	for k, s := range e.LongMultipliers {
		m, err := parseDecimal(s)
		if err != nil {
			return r, err
		}
		apply := func(base int64) (int64, error) {
			return ratToInt64(new(big.Rat).Mul(new(big.Rat).SetInt64(base), m), k+" multiplier "+s)
		}
		switch k {
		case "input":
			r.long.input, err = apply(r.base.input)
		case "output":
			r.long.output, err = apply(r.base.output)
		case "cache_read":
			r.long.cacheRead, err = apply(r.base.cacheRead)
		case "cache_write":
			for d, v := range r.base.writes {
				if r.long.writes[d], err = apply(v); err != nil {
					break
				}
			}
		default:
			err = fmt.Errorf("unknown long multiplier %q", k)
		}
		if err != nil {
			return r, err
		}
	}
	return r, nil
}

// effectiveTime reads an effective bound: a UTC day, which starts at midnight, or an RFC 3339 instant.
func effectiveTime(s *string) (*time.Time, error) {
	if s == nil {
		return nil, nil
	}
	t, err := time.Parse("2006-01-02", *s)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, *s); err != nil {
			return nil, fmt.Errorf("invalid effective bound %q", *s)
		}
	}
	t = t.UTC()
	return &t, nil
}

func durationMinutes(d string) (int64, error) {
	dur, err := time.ParseDuration(d)
	if err != nil || dur <= 0 {
		return 0, fmt.Errorf("invalid cache write duration %q", d)
	}
	return int64(dur / time.Minute), nil
}

func (c *Catalog) Revision() string { return c.revision }

// modelRoute extends the engine's modelRoute: it also drops Bedrock version
// (-v1, -v1:0) and date (-20251001) suffixes, and a route prefix counts only
// when the remainder is a catalog model id. A bare claude- id gains the anthropic.
// vendor prefix, and a bare gpt- id the openai. prefix when that is a catalog model.
func (c *Catalog) modelRoute(observed string) (model, route string) {
	return resolve(c.known, observed)
}

// resolve is modelRoute against a given set of catalog model ids; it reads nothing else from a catalog, which
// is what lets ResolvesSame compare two catalogs by their model id sets alone.
func resolve(known map[string]bool, observed string) (model, route string) {
	m := stripVersion(strings.TrimSuffix(observed, "[1m]"))
	for _, p := range [][2]string{{"global.", "global"}, {"us.", "us_geo"}, {"in.", "in_geo"}} {
		rest := strings.TrimPrefix(m, p[0])
		if strings.HasPrefix(m, p[0]) && known[rest] {
			m = rest
			route = p[1]
			break
		}
	}
	if strings.HasPrefix(m, "claude-") {
		m = "anthropic." + m
	} else if strings.HasPrefix(m, "gpt-") && known["openai."+m] {
		m = "openai." + m
	}
	return m, route
}

func stripVersion(m string) string {
	m = bedrockVersion.ReplaceAllString(m, "")
	return dateSuffix.ReplaceAllString(m, "")
}

func (c *Catalog) Price(r Request) Result {
	model, route := c.modelRoute(r.Model)
	res := Result{}
	if _, wireRoute := c.modelRoute(r.WireModel); wireRoute != "" {
		route = wireRoute
	}
	if route == "" {
		route = "global"
		res.RouteAssumed = true
	}
	return c.price(c.rows, res, model, route, r.Tier, r.At, r.HasTime, r.Tokens, r.UnsplitDuration)
}

// PriceRoute prices a request at a provider's published rates: the catalog's provider_entries rows on route
// whose model is exactly r.Model. No Bedrock resolution applies (no route prefix, vendor prefix or version
// suffix is read), r.WireModel is ignored, and the route is never assumed. Selection and arithmetic are
// Price's: tier, effective bounds, unsplit cache-write duration, long context and the same unpriced reasons.
//
// A provider row carries the one cache-write rate its provider publishes, so cache writes recorded by
// lifetime are added together and priced as a write of unrecorded lifetime, at that rate.
func (c *Catalog) PriceRoute(route string, r Request) Result {
	if t := &r.Tokens; t.CacheWrite5m != nil && t.CacheWrite1h != nil {
		sum := *t.CacheWrite5m + *t.CacheWrite1h
		if *t.CacheWrite5m >= 0 && *t.CacheWrite1h >= 0 {
			t.CacheWriteUnsplit, t.CacheWrite5m, t.CacheWrite1h = &sum, nil, nil
		}
	}
	return c.price(c.provider, Result{}, r.Model, route, r.Tier, r.At, r.HasTime, r.Tokens, r.UnsplitDuration)
}

func (c *Catalog) Scenario(model string, at time.Time, t Tokens) Result {
	return c.ScenarioWith(model, at, t, "")
}

// ScenarioWith is Scenario with Request.UnsplitDuration's preference for unsplit cache writes.
func (c *Catalog) ScenarioWith(model string, at time.Time, t Tokens, unsplitDuration string) Result {
	m, _ := c.modelRoute(model)
	return c.price(c.rows, Result{}, m, "global", "", at, true, t, unsplitDuration)
}

func (c *Catalog) price(rows []row, res Result, model, route, tier string, at time.Time, hasTime bool, t Tokens, prefer string) Result {
	res.Route = route
	if tier == "" {
		tier = "standard"
	}
	var byRoute []row
	for _, r := range rows {
		if r.model == model && r.route == route {
			byRoute = append(byRoute, r)
		}
	}
	// The engine has no route fallback: a known model without a row for the route is unpriced.
	if len(byRoute) == 0 {
		res.Reason = "model-not-in-catalog"
		return res
	}
	res.CatalogModel = model
	var byTier []row
	for _, r := range byRoute {
		if r.tier == tier {
			byTier = append(byTier, r)
		}
	}
	if len(byTier) == 0 {
		res.Reason = "tier-not-in-catalog"
		return res
	}
	if !hasTime {
		res.Reason = "timestamp-unknown"
		return res
	}
	var eff []row
	for _, r := range byTier {
		if (r.from == nil || !at.Before(*r.from)) && (r.before == nil || at.Before(*r.before)) {
			eff = append(eff, r)
		}
	}
	if len(eff) != 1 {
		if len(eff) == 0 {
			res.Reason = "effective-rate-unknown"
		} else {
			res.Reason = "effective-rate-ambiguous"
		}
		return res
	}
	row := eff[0]
	res.RateID = row.rateID
	if t.Input == nil || t.Output == nil || t.CacheRead == nil {
		res.Reason = "missing-token-count"
		return res
	}
	splitKnown := t.CacheWrite5m != nil && t.CacheWrite1h != nil
	if !splitKnown && t.CacheWriteUnsplit == nil {
		res.Reason = "missing-token-count"
		return res
	}
	counts := map[string]int64{}
	var unsplit int64
	w5, w1 := val(t.CacheWrite5m), val(t.CacheWrite1h)
	unsplit = val(t.CacheWriteUnsplit)
	for _, n := range []int64{*t.Input, *t.Output, *t.CacheRead, w5, w1, unsplit} {
		if n < 0 {
			res.Reason = "invalid-token-count"
			return res
		}
	}
	counts["5m"], counts["1h"] = w5, w1
	if unsplit > 0 {
		if len(row.durations) == 0 {
			res.Reason = "cache-duration-not-in-catalog"
			return res
		}
		// The engine only infers a single supported duration; the preferred-else-shortest rule is this ledger's.
		d := row.durations[0]
		if _, ok := row.base.writes[prefer]; ok {
			d = prefer
		}
		counts[d] += unsplit
		res.DurationInferred = true
	}
	for d, n := range counts {
		if _, ok := row.base.writes[d]; !ok && n > 0 {
			res.Reason = "cache-duration-not-in-catalog"
			return res
		}
	}
	prompt, ok := sum(*t.Input, *t.CacheRead, w5, w1, unsplit)
	if !ok {
		res.Reason = "cost-out-of-range"
		return res
	}
	rt := row.base
	if row.longThreshold != nil && prompt > *row.longThreshold {
		rt = row.long
		res.LongContext = true
	}
	total := int64(0)
	add := func(n, rate int64) bool {
		p, ok := mul(n, rate)
		if !ok {
			return false
		}
		total, ok = sum(total, p)
		return ok
	}
	okAll := add(*t.Input, rt.input) && add(*t.Output, rt.output) && add(*t.CacheRead, rt.cacheRead)
	for d, n := range counts {
		if n > 0 {
			okAll = okAll && add(n, rt.writes[d])
		}
	}
	if !okAll {
		res.Reason = "cost-out-of-range"
		res.LongContext = false
		return res
	}
	res.Priced, res.CostPico = true, total
	return res
}

func val(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func mul(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	c := a * b
	if c/b != a || c < 0 {
		return 0, false
	}
	return c, true
}

func sum(xs ...int64) (int64, bool) {
	var t int64
	for _, x := range xs {
		if t > math.MaxInt64-x {
			return 0, false
		}
		t += x
	}
	return t, true
}

var (
	dateSuffix     = regexp.MustCompile(`-\d{8}$`)
	versionSuffix  = regexp.MustCompile(`-v\d+:\d+$`)
	bedrockVersion = regexp.MustCompile(`-v\d+(:\d+)?$`)
)

func parseFamily(id string) (family, bool) {
	m := strings.TrimSuffix(id, "[1m]")
	for _, p := range []string{"global.", "us.", "in.", "eu.", "apac."} {
		if strings.HasPrefix(m, p) {
			m = strings.TrimPrefix(m, p)
			break
		}
	}
	m = strings.TrimPrefix(m, "anthropic.")
	if !strings.HasPrefix(m, "claude-") {
		return family{}, false
	}
	m = versionSuffix.ReplaceAllString(m, "")
	m = dateSuffix.ReplaceAllString(m, "")
	f := family{id: "anthropic." + m}
	for _, tok := range strings.Split(strings.TrimPrefix(m, "claude-"), "-") {
		if n, err := strconv.Atoi(tok); err == nil {
			f.version = append(f.version, n)
		} else if f.family == "" && tok != "" {
			f.family = tok
		} else {
			return family{}, false
		}
	}
	if f.family == "" || len(f.version) == 0 {
		return family{}, false
	}
	return f, true
}

func versionLess(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func (c *Catalog) NewerInFamily(observed string) (string, bool) {
	o, ok := parseFamily(observed)
	if !ok {
		return "", false
	}
	var best *family
	for i := range c.families {
		f := &c.families[i]
		if f.family != o.family || !versionLess(o.version, f.version) {
			continue
		}
		if best == nil || versionLess(best.version, f.version) {
			best = f
		}
	}
	if best == nil {
		return "", false
	}
	return strings.TrimPrefix(best.id, "anthropic."), true
}

func FormatUSD(pico int64) string {
	neg := pico < 0
	u := uint64(pico)
	if neg {
		u = -u
	}
	whole, frac := u/picoPerUSD, u%picoPerUSD
	s := strconv.FormatUint(whole, 10)
	if frac != 0 {
		f := strings.TrimRight(fmt.Sprintf("%012d", frac), "0")
		s += "." + f
	}
	if neg {
		s = "-" + s
	}
	return s
}
